# trading_agent

A bot that trades forex automatically on an OANDA account through the OANDA v20 REST API.

It starts on the practice (demo) account. Real money needs two explicit switches.

## Setup

1. Get an API token. In the OANDA hub, open **Tools -> API** and generate a token. Do this for the practice account first.
2. Create the settings file and paste the token into it:

   ```bash
   cp .env.example .env
   ```

3. Check the connection:

   ```bash
   go run ./cmd/trading_agent account
   ```

## Commands

```bash
go run ./cmd/trading_agent account             # show the account
go run ./cmd/trading_agent backtest -days 365  # test the strategy on history
go run ./cmd/trading_agent compare             # test 10 fixed setups on a tune and a check period
go run ./cmd/trading_agent run -dry-run        # log the orders, send nothing
go run ./cmd/trading_agent run                 # trade
```

`backtest` flags: `-days`, `-balance`, `-spread` (pips), `-trades` (print every trade).

## How it trades

The bot checks each instrument once after every closed bar of the signal timeframe (default H1).

- **Entry.** The fast EMA (20) crosses the slow EMA (50), and the same two EMAs on the trend timeframe (default H4) point the same way.
- **Stop-loss.** 2 x ATR(14) from the entry. OANDA creates the stop in the same step as the fill, so a trade is never open without a stop.
- **Take-profit.** 2 x the stop distance.
- **Early exit.** The bot closes the trade when the fast EMA is back on the wrong side of the slow EMA.

`STRATEGY` selects the rules: `trend` (above), `meanrev` or `breakout`.

- **meanrev.** Entry when the close is outside the Bollinger band (20, 2) and the RSI(14) is below 30 (buy) or above 70 (sell). The bot closes the trade when the close is back at the middle of the band. It does not use the trend timeframe.
- **breakout.** Entry when the close breaks the range of the last 20 bars in the direction of the trend timeframe. The bot closes the trade when the close breaks the range of the last 10 bars the other way.

All three use the same ATR stop-loss and the same risk rules.

## Risk rules

| Rule | Default | Setting |
|------|---------|---------|
| Loss when a stop is hit | 2% of the account | `RISK_PER_TRADE` |
| Daily loss limit: no new trades until the next UTC day | 5% | `DAILY_LOSS_LIMIT` |
| Open trades at one time | 3 | `MAX_OPEN_TRADES` |
| Trades per instrument | 1 | fixed |
| Margin used by one trade | at most half of the free margin | fixed |
| Spread | at most 10% of the stop distance | `MAX_SPREAD_FRACTION` |

A stop-loss can fill at a worse price than its level when the market gaps, for example over a weekend. The loss is then larger than 2%.

The bot treats every open trade on its instruments as its own. Give it an account or sub-account that nothing else trades.

Stopping the bot (Ctrl+C) does not close open trades. They keep their stop-loss and take-profit at OANDA.

## Going live

1. Run a backtest and then run the bot on the practice account for some weeks.
2. Generate a token for the live account and set `OANDA_ENV=live` in `.env`.
3. Start with `go run ./cmd/trading_agent run -live`.

Forex trading with leverage can lose money quickly. A good backtest does not promise future profit.

## AI agent

The agent is a second way to trade the same account. An AI model decides: it reads candles and prices through tools, may open, close or adjust trades, and ends each run with a short report. One run is one decision cycle.

### More than one agent

`AGENTS` sets which agents run. Each agent is one model from one provider:

| Agent | Model setting | Key |
|-------|---------------|-----|
| `claude` | `AGENT_MODEL` (default `claude-opus-5-6`) | `ANTHROPIC_API_KEY` |
| `openai` | `OPENAI_MODEL` (default `gpt-6.3-astra`) | `OPENAI_API_KEY` |

With `AGENTS=claude,openai`, both agents run at the same time in every cycle, on the same account:

- **Each decides on its own.** They get the same instructions, tools and account state. They do not see each other's reasoning and do not vote.
- **The limits are shared.** The limits in the table below apply to the account, so a trade or a loss of one agent counts for the other. The steps that check a limit and then place an order run one agent at a time. If both want the same instrument in the same run, the first one gets the trade and the other is rejected.
- **Each manages its own trades.** A trade carries the name of the agent that opened it (stored at OANDA as the trade's tag). An agent can close or adjust only its own trades, and trades with no recorded owner.
- **Each has its own memory.** Run history and notes are kept per agent.
- **One failing does not stop the other.** If one provider is down, the other agent still runs, and the command ends with an error that names the failed agent.

The daily email shows the runs, the token use and the trade results per agent. Two agents use about twice the model tokens.

Each provider is an adapter under `clients/`. See Layout for how to add one.

### Memory

With `MEMORY_DB` set to a file path, the agent has a long-term memory in a SQLite database:

- **Run history.** Every run is recorded: the report, each trading action with the reason the agent gave, the result, and the account value. The agent sees its last 5 runs at the start of each run and can search the older ones.
- **Notes.** The agent can save, read and delete its own notes, for example a plan it is waiting on or a lesson from a closed trade. It sees all its notes at the start of each run. There are at most 40 notes of 800 characters.

Without `MEMORY_DB` or `DATABASE_URL`, the open and recently closed trades at OANDA are the agent's only state.

The memory can live in PostgreSQL instead of a file: set `DATABASE_URL`, and `MEMORY_DB` is no longer used. Create the tables with `trading_agent --migration` before the first run. To move an existing SQLite memory over, set both settings and run `trading_agent import-memory` once; it copies every run and note into the empty PostgreSQL database and keeps their numbers.

#### Database migrations

The PostgreSQL schema is changed only by the SQL files in `migrations/`, applied with [goose](https://github.com/pressly/goose). The files are built into the program, and goose records the ones it has applied in the table `goose_db_version`.

```bash
trading_agent --migration                      # apply every migration that is not applied yet
trading_agent --rollback-migration             # roll back the latest migration
trading_agent --rollback-migration <version>   # roll back every migration newer than <version>

make migrate-create name=add_x_to_runs         # new file in migrations/ (needs the goose command)
make migrate-status                            # which migrations are applied
```

A file has a `-- +goose Up` part and a `-- +goose Down` part. A rollback runs the Down part on the real data, so write it to succeed on a table that has rows, and say so in a comment when it deletes data. `deploy/deploy.sh` runs `--migration` on the server after it installs the program.

The SQLite memory does not use migrations; it creates its own tables.

#### The trades table

With PostgreSQL, the table `trades` holds a copy of the account's trades, one row per trade: agent, instrument, side, units, entry price, the current and the first stop-loss, take-profit, status and, once closed, exit price and result. At the end of every run the agent reads the open trades and the latest 50 closed trades from OANDA and updates the table, so a stop-loss hit between two runs shows up after the next run.

OANDA stays the source of truth. The agent never reads this table; it is there for you to query:

```sql
select opened_at, agent, instrument, side, entry_price, initial_stop_loss, stop_loss, take_profit, status, exit_price, realized_pl
from trades order by opened_at desc;
```

The SQLite memory has no trades table.

The database is one file. To read it yourself: `sqlite3 agent-memory.db "select time, summary from runs order by id desc limit 10"`. The memory needs a disk that persists.

Do not run the agent and the rule-based `run` command on the same account. Each treats every open trade as its own.

The model chooses the instrument, the direction, the stop-loss and the take-profit. The code enforces these limits, and the model cannot change them:

| Limit | Setting |
|-------|---------|
| Every trade has a stop-loss on the losing side | fixed |
| Size is calculated so a stop-loss hit costs 2% of the account | `RISK_PER_TRADE` |
| One trade is at most 5 times the account value | fixed |
| One trade per instrument, 3 open trades | `MAX_OPEN_TRADES` |
| 2 new trades per agent per run | `AGENT_MAX_NEW_TRADES` |
| No new trades after a 5% loss in one UTC day | `DAILY_LOSS_LIMIT` |
| No entry when the market is closed or the spread is too wide | `MAX_SPREAD_FRACTION` |
| A stop-loss moves only toward the price | fixed |
| Practice account only | `AGENT_ALLOW_LIVE=true` removes this |

Nothing shows that the agent is profitable. Its decisions cannot be backtested, so the practice account is the only evidence.

Run one cycle on your machine:

```bash
ant auth login                               # or set ANTHROPIC_API_KEY, ant CLI: https://platform.claude.com/docs/en/cli-sdks-libraries/cli/quickstart
go run ./cmd/trading_agent agent -dry-run        # the agent decides, nothing is sent
go run ./cmd/trading_agent agent                 # the agent trades
```

Each run costs model tokens at each provider; the report shows how many.

### Daily email

`trading_agent report` emails a summary of the UTC day: the account value and its change, open trades, trades closed that day, each run of the agent with its report and trading actions, the agent's notes, and the model tokens used. With more than one agent, it also shows the trade results per agent. `trading_agent report -print` shows it without sending.

It sends through any mail account that offers SMTP. Set `SMTP_HOST`, `SMTP_PORT`, `SMTP_USER`, `SMTP_PASSWORD` and `EMAIL_TO` (see `.env.example`). For Gmail, the password is an app password, not your normal one. The connection is always encrypted.

On the server, `trading_agent_report.timer` sends it Monday to Friday at 21:00 UTC:

```bash
systemctl enable --now trading_agent_report.timer    # turn the daily email on
systemctl start trading_agent_report.service         # send one now
```

### Deploy to a server (Hetzner or any Linux VPS)

A server has a disk, so the agent keeps its memory there. The files are in `deploy/`.

```bash
deploy/deploy.sh <server-ip>      # test, build for Linux, install the program and the systemd units
```

On the server:

| Path | What |
|------|------|
| `/usr/local/bin/trading_agent` | the program |
| `/etc/trading_agent/env` | settings and secrets, readable only by root and the bot user |
| `/var/lib/trading_agent/agent-memory.db` | the agent's memory |
| `trading_agent.service` | one decision cycle, run as the unprivileged user `trading_agent` |
| `trading_agent.timer` | the schedule: Monday to Friday at 06:05, 10:05, 14:05 and 18:05 UTC |

Useful commands on the server:

```bash
systemctl enable --now trading_agent.timer     # turn the schedule on
systemctl disable --now trading_agent.timer    # turn it off
systemctl start trading_agent.service          # run one cycle now
journalctl -u trading_agent.service -n 50      # read the last reports
systemctl list-timers trading_agent.timer      # next run time
```

`deploy.sh` does not change the settings file, the rows of the memory or whether the schedule is on. When `DATABASE_URL` is set on the server, it applies the database migrations that are not applied yet.

## Layout

The code is organised by domain. Business logic lives in `internal/`, each external system has an adapter in `clients/`, and the entry points in `cmd/` read the settings and wire the two together.

```
cmd/trading_agent                 command line
cmd/bootstrap                 reads the settings and wires adapters into services

clients/oanda                 adapter: OANDA v20 REST API (the broker)
clients/claude                adapter: a Claude model as a trading agent
clients/openai                adapter: an OpenAI model as a trading agent
clients/email                 adapter: SMTP email

internal/entities             domain types: candles, account, trades, agent runs and notes
internal/agent/services       the agent: prompts, trading tools, shared limits, RunAll
internal/agent/repositories   the agents' memory database (SQLite or PostgreSQL)
internal/report/services      the daily summary
internal/trading/services     rule-based live trading loop
internal/trading/strategies   strategy interface and the strategies
internal/trading/risk         position sizing and the daily loss limit
internal/trading/backtest     history replay

pkg/config                    settings from the environment and .env
pkg/migrations                runs the database migrations with goose

migrations                    SQL files that create and change the PostgreSQL schema
test/bdd                      behaviour scenarios (feature files) and the simulated market they run on
pkg/indicator                 EMA, ATR, RSI and other indicators
```

The rules that keep this shape:

- **Services depend on interfaces, not on adapters.** Each `services` package has an `interfaces.go` that lists what it needs (`Broker`, `Model`, `MemoryRepository`, `Mailer`). The adapters and the repository satisfy those interfaces without importing the services.
- **Adapters depend only on `internal/entities`.** They translate between an external API and the domain types.
- **Settings are read only in `cmd/`** and passed into constructors through a `Deps` struct.

To add a model provider, write an adapter in `clients/<name>` with the three methods of `agentservices.Model` (`Provider`, `Model`, `Think`; `clients/openai` is the shorter example), then add one case to `model` in `cmd/bootstrap/bootstrap.go` and allow the name in `AGENTS` in `pkg/config`. The agent service does not change.

To add a strategy, implement `strategies.Strategy` and return it from `newStrategy` in `cmd/trading_agent/main.go`.

## Tests

```bash
go test ./...
```

The tests run against fake OANDA, Claude and OpenAI servers. They do not need a token or an API key.

### Behaviour scenarios

The feature files in `test/bdd/features/` describe in plain English when the program enters and exits a trade, and which limits apply. `go test ./...` runs them with the other tests.

```bash
make test-bdd                                  # run the scenarios and print them
BDD_TAGS=@postgres go test ./test/bdd/ -v      # only the scenarios with a tag
```

| Feature file | What it describes |
|--------------|-------------------|
| `trend_strategy`, `mean_reversion_strategy`, `breakout_strategy` | when each strategy of the rule-based bot enters, and the three ways a trade ends: stop-loss, take-profit, exit signal |
| `bot_risk_limits`, `daily_loss_limit` | position size, and the signals the bot skips |
| `agent_entries`, `agent_exits` | what the system allows an AI agent to do, and what it rejects |
| `agent_memory` | what an agent is shown at the start of its next run |
| `trades_table` | the copy of the trades in PostgreSQL; skipped unless `TEST_DATABASE_URL` is set |

The scenarios run the real strategies, the real bot and the real agent service, with [godog](https://github.com/cucumber/godog). Two things are simulated:

- **The broker.** `test/bdd/market_test.go` is a market with hourly bars and its own clock. It fills orders at the bid or the ask and closes a trade when a bar reaches its stop-loss or take-profit. A sentence such as "the price falls to 1.1850 over 40 hours" adds 40 bars, and the bot checks the market after each one.
- **The AI model.** A scripted model makes the tool calls the scenario names. The scenarios test what the system does with a decision, not whether a real model decides well.

To add a scenario, write it in a feature file. A sentence that no step in `test/bdd/steps_test.go` matches fails the run and prints the code for the missing step.
