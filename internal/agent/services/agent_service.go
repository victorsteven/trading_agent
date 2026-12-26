// Package agentservices lets AI models trade the account. One call to Run is
// one decision cycle of one agent: its model reads the market through tools,
// may open, close or adjust trades, and ends with a short report. RunAll runs
// several agents, each with its own model, on the same account at the same
// time.
//
// The models decide. The code in tools.go enforces the risk limits, which
// are shared by all agents, and no model can change them or trade around
// them.
//
// The service knows no provider and no broker: a model, the broker and the
// memory come in as the interfaces of interfaces.go, and the adapters under
// clients/ and the repository implement them.
package agentservices

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"trading_agent/internal/entities"
	"trading_agent/pkg/config"
)

// maxTurns is the most requests to a model in one run.
const maxTurns = 14

// AgentService runs the decision cycles of one agent on one account.
type AgentService struct {
	cfg     config.Config
	broker  Broker
	model   Model
	name    string // the model's provider name; labels trades, runs and notes
	account string
	dryRun  bool
	log     *slog.Logger
	now     func() time.Time
	memory  MemoryRepository // long-term memory, nil when the agent runs without one
	trades  TradeRepository  // copy of the account's trades, nil for none

	// trading serializes the tools that check a limit and then act on it, so
	// that agents running together cannot both pass the same check. RunAll
	// gives all its agents the same lock.
	trading *sync.Mutex
	peers   []string // names of the other agents that trade the account in this run

	// State of the current run.
	home   string
	specs  map[string]entities.Instrument
	opened int
	report *entities.AgentReport
	nav    float64 // account value at the start of the run
}

// AgentServiceDeps is what an agent needs.
type AgentServiceDeps struct {
	Config    config.Config
	Broker    Broker
	Model     Model            // the adapter of the model that decides
	Memory    MemoryRepository // optional: nil runs the agent without a memory
	Trades    TradeRepository  // optional: nil keeps no copy of the trades
	AccountID string
	// DryRun lets the agent read everything, while its trading tools only
	// report what they would do.
	DryRun bool
	Logger *slog.Logger
	Now    func() time.Time // optional: the clock, time.Now when nil
}

// NewAgentService returns an agent.
func NewAgentService(deps AgentServiceDeps) *AgentService {
	name := deps.Model.Provider()
	if deps.Now == nil {
		deps.Now = time.Now
	}
	return &AgentService{
		cfg: deps.Config, broker: deps.Broker, model: deps.Model, name: name, account: deps.AccountID,
		dryRun: deps.DryRun, memory: deps.Memory, trades: deps.Trades, log: deps.Logger.With("agent", name), now: deps.Now,
		trading: &sync.Mutex{},
	}
}

// Name returns the agent's name, for example "claude".
func (a *AgentService) Name() string { return a.name }

// RunAll runs one decision cycle of every agent at the same time on the same
// account. Each agent decides on its own; the risk limits are shared. One
// agent's failure does not stop the others. The reports are in the order of
// the agents, with nil for an agent that could not start.
func RunAll(ctx context.Context, agents ...*AgentService) ([]*entities.AgentReport, error) {
	lock := &sync.Mutex{}
	for _, a := range agents {
		a.trading = lock
		a.peers = nil
		for _, other := range agents {
			if other != a {
				a.peers = append(a.peers, other.name)
			}
		}
	}
	reports := make([]*entities.AgentReport, len(agents))
	errs := make([]error, len(agents))
	var wg sync.WaitGroup
	for i, a := range agents {
		wg.Go(func() {
			var err error
			if reports[i], err = a.Run(ctx); err != nil {
				errs[i] = fmt.Errorf("%s: %w", a.name, err)
			}
		})
	}
	wg.Wait()
	return reports, errors.Join(errs...)
}

const promptIntro = `You manage a small forex trading account at OANDA. Each run is one decision cycle: look at the account and the market, decide whether to open, close or adjust trades, act with the tools, and finish with a short report.

How you work:
`

const promptNoMemory = `- You have no memory between runs. The account state in the first message (open trades with their stops and targets, and the recently closed trades) is everything that carries over. A run happens on a fixed schedule, so the next chance to act is the next run. Stop-loss and take-profit orders work at the broker in between.
`

const promptMemory = `- A run happens on a fixed schedule, so the next chance to act is the next run. Stop-loss and take-profit orders work at the broker in between.
- You have a long-term memory. The first message shows your notes and the reports of your recent runs; search_memory finds older runs. Every run is recorded for you: its report, each trading action with the reason you gave, and the result. Do not copy that into notes.
- Use save_note for what a future run needs and the record will not show: a plan you are waiting on ("EUR_USD: long only after a daily close above 1.18"), a lesson from a closed trade, a pattern you want to check again. Write each note so it makes sense on its own, weeks later. Delete a note when it is used up or proved wrong; the number of notes is limited.
- Treat your notes as your own earlier view, not as fact: check them against this run's data before you act on them.
`

const promptTeam = `- You are not alone on this account: %s also trade%s it, in the same run, independently of you. You do not coordinate. The limits below are shared by all agents, so a trade or a loss of another agent counts against them. The first message marks who opened each trade. You can close or adjust only the trades you opened; leave the others alone.
`

const promptRest = `- Doing nothing is a normal, good outcome. Earlier backtests on this account's instruments showed that common indicator rules (moving average crossovers, range breakouts, band reversals) did not beat the spread. Open a trade only when you can state a specific reason that this setup is better than a coin flip after costs. Do not trade to be active.
- Look before you act: read candles on more than one timeframe and the current price for any instrument you consider. Base every number in your reasoning on tool results from this run.
- You choose the instrument, the direction, the stop-loss price and the optional take-profit price. The position size is calculated for you from the stop distance, so that a stop-loss hit costs a fixed share of the account.

Limits enforced by the system (a rejected tool call tells you which one applied; do not retry the same call):
- every trade needs a stop-loss on the losing side of the entry
- one open trade per instrument, a cap on open trades, and a cap on new trades per run
- no new trades after the daily loss limit is reached
- no entry when the market is closed or the spread is too wide for the stop distance
- a stop-loss can be moved only toward the price (to reduce risk), never away from it

Finish with a plain-text report of at most 150 words: what you looked at, what you did and why, and what you would watch for next run. Say plainly if you did nothing.`

// Run performs one decision cycle.
func (a *AgentService) Run(ctx context.Context) (*entities.AgentReport, error) {
	if a.cfg.Env == "live" && !a.cfg.AgentAllowLive && !a.dryRun {
		return nil, ErrLiveAccountRefused
	}
	a.opened = 0
	a.report = &entities.AgentReport{Agent: a.name, Time: a.now().UTC(), Model: a.model.Model(), DryRun: a.dryRun, Actions: []entities.AgentAction{}}

	snapshot, err := a.snapshot(ctx)
	if err != nil {
		return nil, err
	}
	out, err := a.model.Think(ctx, entities.ModelRequest{
		System: a.systemPrompt(), Prompt: snapshot, MaxTurns: maxTurns,
		Tools: toolDefinitions(a.cfg.Instruments, a.memory != nil),
	}, a.callTool)
	a.report.InputTokens, a.report.OutputTokens = out.InputTokens, out.OutputTokens
	a.report.StopReason = out.StopReason
	a.report.Summary = out.Text
	switch {
	case err != nil:
		a.report.Summary = "The run failed before the model finished: " + err.Error()
	case out.StopReason == entities.StopTurnLimit:
		a.report.Summary = "Stopped: the run reached its limit of requests before the model finished."
	case out.Text == "":
		a.report.Summary = "The model stopped without a report (" + out.StopReason + "). No further action was taken."
	}
	a.remember(ctx)
	a.recordTrades(ctx)
	return a.report, err
}

func (a *AgentService) systemPrompt() string {
	p := promptIntro + promptNoMemory
	if a.memory != nil {
		p = promptIntro + promptMemory
	}
	if len(a.peers) > 0 {
		verb := "s"
		if len(a.peers) > 1 {
			verb = ""
		}
		p += fmt.Sprintf(promptTeam, "another AI agent ("+strings.Join(a.peers, ", ")+")", verb)
	}
	return p + promptRest
}

// remember records the run in the long-term memory. A failure is logged and
// does not fail the run: the trades are already at the broker.
func (a *AgentService) remember(ctx context.Context) {
	if a.memory == nil {
		return
	}
	actions, _ := json.Marshal(a.report.Actions)
	// The run's context may be past its deadline; the record still matters.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	err := a.memory.SaveRun(ctx, entities.AgentRun{
		Agent: a.name, Time: a.report.Time, Model: a.report.Model, DryRun: a.report.DryRun, NAV: a.nav,
		Summary: a.report.Summary, StopReason: a.report.StopReason, Actions: actions,
		InputTokens: a.report.InputTokens, OutputTokens: a.report.OutputTokens,
	})
	if err != nil {
		a.log.Error("could not record the run in memory", "err", err)
	}
}

// recordedClosedTrades is how many closed trades each run copies. It must
// cover the trades that closed since the run before.
const recordedClosedTrades = 50

// recordTrades copies the account's trades, as the broker has them at the
// end of the run, into the trade repository. That covers what this run did
// and what the broker did since the last run, such as a stop-loss hit. A
// failure is logged and does not fail the run.
func (a *AgentService) recordTrades(ctx context.Context) {
	if a.trades == nil {
		return
	}
	// The run's context may be past its deadline; the copy still matters.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	open, err := a.broker.OpenTrades(ctx, a.account)
	if err != nil {
		a.log.Error("could not read the open trades to record them", "err", err)
		return
	}
	closed, err := a.broker.ClosedTrades(ctx, a.account, recordedClosedTrades)
	if err != nil {
		a.log.Error("could not read the closed trades to record them", "err", err)
		return
	}
	if err := a.trades.SaveTrades(ctx, a.account, append(closed, open...)); err != nil {
		a.log.Error("could not record the trades", "err", err)
	}
}

// snapshot builds the first message: the account state and the rules.
func (a *AgentService) snapshot(ctx context.Context) (string, error) {
	acct, err := a.broker.Summary(ctx, a.account)
	if err != nil {
		return "", fmt.Errorf("account summary: %w", err)
	}
	a.home = acct.Currency
	a.nav = acct.NAV
	if a.specs, err = a.broker.Instruments(ctx, a.account, a.cfg.Instruments); err != nil {
		return "", fmt.Errorf("instruments: %w", err)
	}
	for _, name := range a.cfg.Instruments {
		if _, ok := a.specs[name]; !ok {
			return "", fmt.Errorf("instrument %s is not available on account %s", name, a.account)
		}
	}
	open, err := a.broker.OpenTrades(ctx, a.account)
	if err != nil {
		return "", fmt.Errorf("open trades: %w", err)
	}
	closed, err := a.broker.ClosedTrades(ctx, a.account, 20)
	if err != nil {
		return "", fmt.Errorf("closed trades: %w", err)
	}

	var b strings.Builder
	now := a.now().UTC()
	fmt.Fprintf(&b, "Time now: %s (%s), UTC. You are the agent %q.\n", now.Format("2006-01-02 15:04"), now.Weekday(), a.name)
	if a.dryRun {
		b.WriteString("This is a dry run: the trading tools report what they would do and send nothing to the broker.\n")
	}
	fmt.Fprintf(&b, "\nAccount (%s, currency %s): balance %.2f, net asset value %.2f, unrealized profit/loss %+.2f, free margin %.2f.\n",
		a.cfg.Env, acct.Currency, acct.Balance, acct.NAV, acct.UnrealizedPL, acct.MarginAvailable)
	fmt.Fprintf(&b, "\nRules: instruments %s. Risk per trade %.1f%% of the account. At most %d open trades, %d new trades per agent per run. Daily loss limit %.1f%%.\n",
		strings.Join(a.cfg.Instruments, ", "), a.cfg.RiskPerTrade*100, a.cfg.MaxOpenTrades, a.cfg.AgentMaxNewTrades, a.cfg.DailyLossLimit*100)

	fmt.Fprintf(&b, "\nOpen trades (%d):\n", len(open))
	for _, t := range open {
		fmt.Fprintf(&b, "- id %s: %s %s %.0f units, entry %g, stop-loss %s, take-profit %s, unrealized %+.2f, opened %s, %s\n",
			t.ID, side(t.Units), t.Instrument, abs(t.Units), t.Price, priceOrNone(t.StopLoss), priceOrNone(t.TakeProfit),
			t.UnrealizedPL, t.OpenTime.UTC().Format("2006-01-02 15:04"), a.owner(t))
	}
	if len(open) == 0 {
		b.WriteString("- none\n")
	}
	fmt.Fprintf(&b, "\nRecently closed trades, newest first (%d):\n", len(closed))
	for _, t := range closed {
		fmt.Fprintf(&b, "- %s %s, entry %g, exit %g, result %+.2f %s, opened %s, closed %s, %s\n",
			side(t.Units), t.Instrument, t.Price, t.ClosePrice, t.RealizedPL, acct.Currency,
			t.OpenTime.UTC().Format("2006-01-02 15:04"), t.CloseTime.UTC().Format("2006-01-02 15:04"), a.owner(t))
	}
	if len(closed) == 0 {
		b.WriteString("- none\n")
	}
	if a.memory != nil {
		if err := a.writeMemory(ctx, &b); err != nil {
			return "", err
		}
	}
	b.WriteString("\nRun your decision cycle now.")
	return b.String(), nil
}

// mine reports whether this agent may manage the trade: it opened it, or
// nobody is recorded as its owner.
func (a *AgentService) mine(t entities.Trade) bool { return t.Tag == "" || t.Tag == a.name }

// owner describes who opened a trade, for the model.
func (a *AgentService) owner(t entities.Trade) string {
	switch {
	case t.Tag == a.name:
		return "opened by you"
	case t.Tag == "":
		return "no recorded owner"
	default:
		return "opened by " + t.Tag
	}
}

// recentRuns is how many earlier runs the first message shows in full.
const recentRuns = 5

// writeMemory adds the agent's notes and its recent runs to the first message.
func (a *AgentService) writeMemory(ctx context.Context, b *strings.Builder) error {
	notes, err := a.memory.Notes(ctx, a.name)
	if err != nil {
		return fmt.Errorf("read notes: %w", err)
	}
	runs, err := a.memory.RecentRuns(ctx, a.name, recentRuns)
	if err != nil {
		return fmt.Errorf("read run history: %w", err)
	}
	fmt.Fprintf(b, "\nYour notes (%d of at most %d), newest first:\n", len(notes), entities.MaxNotes)
	for _, n := range notes {
		fmt.Fprintf(b, "- note %d, %s, topic %q: %s\n", n.ID, n.Time.Format("2006-01-02"), n.Topic, n.Text)
	}
	if len(notes) == 0 {
		b.WriteString("- none\n")
	}
	fmt.Fprintf(b, "\nYour last %d runs, newest first:\n", len(runs))
	for _, r := range runs {
		b.WriteString(formatRun(r))
	}
	if len(runs) == 0 {
		b.WriteString("- none: this is your first run\n")
	}
	return nil
}

// formatRun renders one recorded run for the model.
func formatRun(r entities.AgentRun) string {
	var b strings.Builder
	label := ""
	if r.DryRun {
		label = " (dry run, nothing was sent)"
	}
	fmt.Fprintf(&b, "- %s%s, account value %.2f: %s\n", r.Time.Format("2006-01-02 15:04"), label, r.NAV, strings.Join(strings.Fields(r.Summary), " "))
	for _, act := range r.ParsedActions() {
		fmt.Fprintf(&b, "    %s: %s", act.Tool, act.Result)
		if reason := act.Reason(); reason != "" {
			fmt.Fprintf(&b, " Reason given: %s", reason)
		}
		b.WriteString("\n")
	}
	return b.String()
}

func side(units float64) string {
	if units < 0 {
		return "short"
	}
	return "long"
}

func abs(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}

func priceOrNone(p float64) string {
	if p == 0 {
		return "none"
	}
	return fmt.Sprintf("%g", p)
}
