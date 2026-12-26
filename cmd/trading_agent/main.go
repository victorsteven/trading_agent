// Command trading_agent trades forex on an OANDA account.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"math"
	"os"
	"os/signal"
	"syscall"
	"text/tabwriter"
	"time"

	tradingagent "trading_agent"
	"trading_agent/clients/oanda"
	"trading_agent/cmd/bootstrap"
	agentservices "trading_agent/internal/agent/services"
	"trading_agent/internal/entities"
	"trading_agent/internal/trading/backtest"
	tradingservices "trading_agent/internal/trading/services"
	"trading_agent/internal/trading/strategies"
	"trading_agent/pkg/config"
	"trading_agent/pkg/migrations"
)

const usage = `Usage: trading_agent <command> [flags]

Commands:
  account    Check the API token and show the account
  backtest   Test the strategy on OANDA price history
  compare    Test a fixed list of strategy setups on a tune and a check period
  run        Trade automatically by the fixed rules of STRATEGY
  agent      Run one decision cycle of the AI agents (see AGENTS)
  report     Email the daily summary of the agent's work
  import-memory  Copy the SQLite memory (MEMORY_DB) into PostgreSQL (DATABASE_URL), once

Database migrations (PostgreSQL, DATABASE_URL):
  --migration                     Apply the migrations that are not applied yet
  --rollback-migration [version]  Roll back the latest migration, or every one newer than version

Settings come from the environment or a .env file. See .env.example.
Run "trading_agent <command> -h" for the flags of a command.`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var err error
	switch os.Args[1] {
	case migrations.UpCommand, migrations.DownCommand:
		err = migrationCmd(ctx, os.Args[1:])
	case "account":
		err = accountCmd(ctx)
	case "backtest":
		err = backtestCmd(ctx, os.Args[2:])
	case "compare":
		err = compareCmd(ctx, os.Args[2:])
	case "run":
		err = runCmd(ctx, os.Args[2:])
	case "agent":
		err = agentCmd(ctx, os.Args[2:])
	case "report":
		err = reportCmd(ctx, os.Args[2:])
	case "import-memory":
		err = importMemoryCmd(ctx)
	default:
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

// connect loads the settings and picks the account.
func connect(ctx context.Context) (config.Config, *oanda.Client, string, error) {
	deps, err := bootstrap.Connect(ctx)
	return deps.Config, deps.Broker, deps.AccountID, err
}

func newStrategy(cfg config.Config) strategies.Strategy {
	switch cfg.Strategy {
	case "meanrev":
		return strategies.MeanReversion{
			Period: cfg.ChannelPeriod, BandMult: cfg.BandMult, RSIPeriod: cfg.RSIPeriod,
			RSILow: cfg.RSILow, RSIHigh: cfg.RSIHigh, ATRPeriod: cfg.ATRPeriod,
			StopMult: cfg.ATRStopMult, RewardRisk: cfg.RewardRisk,
		}
	case "breakout":
		return strategies.Breakout{
			Period: cfg.ChannelPeriod, ExitPeriod: cfg.ExitPeriod, Fast: cfg.FastEMA, Slow: cfg.SlowEMA,
			ATRPeriod: cfg.ATRPeriod, StopMult: cfg.ATRStopMult, RewardRisk: cfg.RewardRisk,
		}
	}
	return strategies.Trend{
		Fast: cfg.FastEMA, Slow: cfg.SlowEMA, ATRPeriod: cfg.ATRPeriod,
		StopMult: cfg.ATRStopMult, RewardRisk: cfg.RewardRisk,
	}
}

// agentCmd runs one decision cycle of every configured AI agent, at the same
// time, and prints their reports.
func agentCmd(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("agent", flag.ExitOnError)
	dryRun := fs.Bool("dry-run", false, "let the agents decide, but send no orders")
	fs.Parse(args)

	deps, err := bootstrap.Connect(ctx)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	memory, err := deps.Memory(ctx)
	if err != nil {
		return err
	}
	if memory != nil {
		defer memory.Close()
	}
	agents, err := deps.Agents(memory, *dryRun, slog.New(slog.NewTextHandler(os.Stderr, nil)))
	if err != nil {
		return err
	}
	reports, err := agentservices.RunAll(ctx, agents...)
	out, _ := json.MarshalIndent(reports, "", "  ")
	fmt.Println(string(out))
	return err
}

// migrationCmd applies or rolls back the migrations of the PostgreSQL
// database. The SQL files are built into the program.
func migrationCmd(ctx context.Context, args []string) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	return migrations.Process(ctx, tradingagent.Migrations, cfg.DatabaseURL, args)
}

// importMemoryCmd moves an existing SQLite memory into an empty PostgreSQL
// database.
func importMemoryCmd(ctx context.Context) error {
	deps, err := bootstrap.Connect(ctx)
	if err != nil {
		return err
	}
	runs, notes, err := deps.ImportMemory(ctx)
	if err != nil {
		return err
	}
	fmt.Printf("copied %d runs and %d notes into PostgreSQL\n", runs, notes)
	return nil
}

// reportCmd builds the daily summary and emails it.
func reportCmd(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("report", flag.ExitOnError)
	printOnly := fs.Bool("print", false, "print the report and do not send it")
	date := fs.String("date", "", "UTC day to report, as 2006-01-02 (default: today)")
	fs.Parse(args)

	deps, err := bootstrap.Connect(ctx)
	if err != nil {
		return err
	}
	day := time.Now().UTC()
	if *date != "" {
		if day, err = time.Parse(time.DateOnly, *date); err != nil {
			return fmt.Errorf("-date: %w", err)
		}
	}
	memory, err := deps.Memory(ctx)
	if err != nil {
		return err
	}
	if memory != nil {
		defer memory.Close()
	}
	service := deps.DailyReport(memory)
	if *printOnly {
		subject, body, err := service.Preview(ctx, day)
		if err != nil {
			return err
		}
		fmt.Printf("Subject: %s\n\n%s", subject, body)
		return nil
	}
	subject, err := service.Send(ctx, day)
	if err != nil {
		return err
	}
	fmt.Printf("report sent to %d recipient(s): %s\n", len(deps.Config.EmailTo), subject)
	return nil
}

func accountCmd(ctx context.Context) error {
	cfg, api, accountID, err := connect(ctx)
	if err != nil {
		return err
	}
	a, err := api.Summary(ctx, accountID)
	if err != nil {
		return err
	}
	fmt.Printf("Environment:      %s\n", cfg.Env)
	fmt.Printf("Account:          %s\n", a.ID)
	fmt.Printf("Balance:          %.2f %s\n", a.Balance, a.Currency)
	fmt.Printf("Net asset value:  %.2f %s\n", a.NAV, a.Currency)
	fmt.Printf("Margin available: %.2f %s\n", a.MarginAvailable, a.Currency)
	fmt.Printf("Open trades:      %d\n", a.OpenTradeCount)
	return nil
}

func runCmd(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	dryRun := fs.Bool("dry-run", false, "log the orders but do not send them")
	live := fs.Bool("live", false, "confirm trading with real money (needed when OANDA_ENV=live)")
	fs.Parse(args)

	cfg, api, accountID, err := connect(ctx)
	if err != nil {
		return err
	}
	if cfg.Env == "live" && !*live && !*dryRun {
		return errors.New("OANDA_ENV=live trades real money: add the -live flag to confirm, or -dry-run to only log orders")
	}
	log := slog.New(slog.NewTextHandler(os.Stdout, nil))
	return tradingservices.NewTradingService(tradingservices.TradingServiceDeps{
		Config: cfg, Broker: api, Strategy: newStrategy(cfg), AccountID: accountID, DryRun: *dryRun, Logger: log,
	}).Run(ctx)
}

func backtestCmd(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("backtest", flag.ExitOnError)
	days := fs.Int("days", 365, "days of history to test")
	balance := fs.Float64("balance", 10000, "start balance")
	spreadPips := fs.Float64("spread", 1.5, "bid-ask spread in pips, paid on every trade")
	showTrades := fs.Bool("trades", false, "print every trade")
	fs.Parse(args)

	cfg, api, accountID, err := connect(ctx)
	if err != nil {
		return err
	}
	strat := newStrategy(cfg)
	ltfDur, _ := entities.Duration(cfg.Granularity)
	htfDur, _ := entities.Duration(cfg.TrendGranularity)
	specs, err := api.Instruments(ctx, accountID, cfg.Instruments)
	if err != nil {
		return err
	}
	to := time.Now().UTC()
	from := to.AddDate(0, 0, -*days)
	// The trend timeframe needs earlier bars so its EMAs are ready at the
	// start. The factor 3/2 covers weekends.
	_, htfWarm := strat.Warmup()
	htfFrom := from.Add(-time.Duration(htfWarm) * htfDur * 3 / 2)

	fmt.Printf("Strategy %s on %s (trend filter %s), %d days, risk %.1f%% per trade, spread %.1f pips\n\n",
		strat.Name(), cfg.Granularity, cfg.TrendGranularity, *days, cfg.RiskPerTrade*100, *spreadPips)
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', tabwriter.AlignRight)
	fmt.Fprintln(w, "Instrument\tBars\tTrades\tWin rate\tProfit factor\tAvg R\tReturn\tMax drawdown\tFinal balance\t")
	var all []struct {
		name string
		res  backtest.Result
	}
	for _, inst := range cfg.Instruments {
		spec, ok := specs[inst]
		if !ok {
			return fmt.Errorf("instrument %s is not available on account %s", inst, accountID)
		}
		ltf, err := api.History(ctx, inst, cfg.Granularity, from, to)
		if err != nil {
			return fmt.Errorf("%s history: %w", inst, err)
		}
		htf, err := api.History(ctx, inst, cfg.TrendGranularity, htfFrom, to)
		if err != nil {
			return fmt.Errorf("%s trend history: %w", inst, err)
		}
		res := backtest.Run(ltf, htf, backtest.Params{
			Strategy: strat, LTFDuration: ltfDur, HTFDuration: htfDur,
			StartBalance: *balance, RiskFraction: cfg.RiskPerTrade, DailyLossLimit: cfg.DailyLossLimit,
			Spread: *spreadPips * math.Pow(10, float64(spec.PipLocation)),
		})
		fmt.Fprintf(w, "%s\t%d\t%d\t%.0f%%\t%.2f\t%+.2f\t%+.1f%%\t%.1f%%\t%.2f\t\n",
			inst, len(ltf), len(res.Trades), res.WinRate()*100, res.ProfitFactor(), res.AvgR(),
			res.Return()*100, res.MaxDrawdown*100, res.FinalBalance)
		all = append(all, struct {
			name string
			res  backtest.Result
		}{inst, res})
	}
	w.Flush()
	fmt.Println("\nEach instrument is tested alone with its own start balance.")
	fmt.Println("Past results do not predict future results.")

	if *showTrades {
		for _, r := range all {
			fmt.Printf("\n%s\n", r.name)
			tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
			fmt.Fprintln(tw, "Entry time\tSide\tEntry\tExit\tR\tPnL\tExit reason")
			for _, t := range r.res.Trades {
				fmt.Fprintf(tw, "%s\t%s\t%.5f\t%.5f\t%+.2f\t%+.2f\t%s\n",
					t.EntryTime.Format("2006-01-02 15:04"), t.Side, t.Entry, t.Exit, t.R, t.PnL, t.ExitReason)
			}
			tw.Flush()
		}
	}
	return nil
}
