// Package reportservices builds the daily summary of the agents' work and
// hands it to a mailer.
package reportservices

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"trading_agent/internal/entities"
)

// DailyReportService gathers one day of the account and of the agents' runs
// and sends the summary.
type DailyReportService struct {
	broker  Broker
	memory  MemoryRepository // nil when the agents run without a memory
	mailer  Mailer
	account string
	env     string
}

// DailyReportServiceDeps is what the service needs.
type DailyReportServiceDeps struct {
	Broker    Broker
	Memory    MemoryRepository // optional
	Mailer    Mailer
	AccountID string
	Env       string // "practice" or "live"
}

// NewDailyReportService returns the service.
func NewDailyReportService(deps DailyReportServiceDeps) *DailyReportService {
	return &DailyReportService{broker: deps.Broker, memory: deps.Memory, mailer: deps.Mailer, account: deps.AccountID, env: deps.Env}
}

// Preview returns the summary of the UTC day that contains day, without
// sending it.
func (s *DailyReportService) Preview(ctx context.Context, day time.Time) (subject, body string, err error) {
	data := Data{Day: day, Env: s.env}
	if data.Account, err = s.broker.Summary(ctx, s.account); err != nil {
		return "", "", err
	}
	if data.Open, err = s.broker.OpenTrades(ctx, s.account); err != nil {
		return "", "", err
	}
	if data.Closed, err = s.broker.ClosedTrades(ctx, s.account, 100); err != nil {
		return "", "", err
	}
	if s.memory != nil {
		start := day.UTC().Truncate(24 * time.Hour)
		if data.Runs, err = s.memory.RunsBetween(ctx, start, start.Add(24*time.Hour)); err != nil {
			return "", "", err
		}
		if data.Notes, err = s.memory.AllNotes(ctx); err != nil {
			return "", "", err
		}
	}
	subject, body = Build(data)
	return subject, body, nil
}

// Send emails the summary of the UTC day that contains day and returns its
// subject. It fails before any work if the email cannot be sent.
func (s *DailyReportService) Send(ctx context.Context, day time.Time) (string, error) {
	if err := s.mailer.Validate(); err != nil {
		return "", err
	}
	subject, body, err := s.Preview(ctx, day)
	if err != nil {
		return "", err
	}
	return subject, s.mailer.Send(subject, body)
}

// Data is everything the daily summary shows.
type Data struct {
	Day     time.Time // any time inside the UTC day the report covers
	Env     string    // "practice" or "live"
	Account entities.Account
	Open    []entities.Trade
	Closed  []entities.Trade    // recently closed trades; Build keeps the ones closed on Day
	Runs    []entities.AgentRun // the runs of all agents on Day, oldest first
	Notes   []entities.Note     // the notes of all agents
}

// Build returns the subject and the plain-text body of the daily summary.
func Build(d Data) (subject, body string) {
	start := d.Day.UTC().Truncate(24 * time.Hour)
	end := start.Add(24 * time.Hour)
	cur := d.Account.Currency

	var closed []entities.Trade
	realized := 0.0
	for _, t := range d.Closed {
		if !t.CloseTime.Before(start) && t.CloseTime.Before(end) {
			closed = append(closed, t)
			realized += t.RealizedPL
		}
	}
	// Per agent: its runs and tokens, and the results of the trades it opened.
	stats := map[string]*agentStats{}
	var names []string
	stat := func(name string) *agentStats {
		if name == "" {
			name = "no recorded owner"
		}
		if stats[name] == nil {
			stats[name] = &agentStats{}
			names = append(names, name)
		}
		return stats[name]
	}
	opened := 0
	for _, r := range d.Runs {
		st := stat(r.Agent)
		st.model = r.Model
		st.runs++
		st.inTok += r.InputTokens
		st.outTok += r.OutputTokens
		if r.DryRun {
			st.dry++
			continue
		}
		for _, a := range r.ParsedActions() {
			if a.Tool == "open_trade" && !a.Rejected {
				opened++
				st.opened++
			}
		}
	}
	for _, t := range closed {
		st := stat(t.Tag)
		st.closed++
		st.realized += t.RealizedPL
	}
	for _, t := range d.Open {
		st := stat(t.Tag)
		st.open++
		st.unrealized += t.UnrealizedPL
	}
	slices.Sort(names)

	// Change of the account value since the first run of the day.
	change := ""
	if len(d.Runs) > 0 && d.Runs[0].NAV > 0 {
		diff := d.Account.NAV - d.Runs[0].NAV
		change = fmt.Sprintf(" (%+.2f, %+.2f%% since the first run today)", diff, 100*diff/d.Runs[0].NAV)
	}

	subject = fmt.Sprintf("Trading agent %s: %.2f %s, %s opened, %s closed",
		start.Format("2006-01-02"), d.Account.NAV, cur, count(opened, "trade"), count(len(closed), "trade"))

	var b strings.Builder
	fmt.Fprintf(&b, "Daily summary for %s (UTC), %s account\n\n", start.Format("Monday 2 January 2006"), d.Env)

	b.WriteString("ACCOUNT\n")
	fmt.Fprintf(&b, "  Account value:   %.2f %s%s\n", d.Account.NAV, cur, change)
	fmt.Fprintf(&b, "  Balance:         %.2f %s\n", d.Account.Balance, cur)
	fmt.Fprintf(&b, "  Open profit/loss: %+.2f %s\n", d.Account.UnrealizedPL, cur)
	fmt.Fprintf(&b, "  Closed today:    %+.2f %s from %s\n", realized, cur, count(len(closed), "trade"))

	if len(names) > 0 {
		b.WriteString("\nBY AGENT (trades are counted for the agent that opened them)\n")
		for _, name := range names {
			st := stats[name]
			fmt.Fprintf(&b, "  %s: opened %d today, closed %d for %+.2f %s, %d open now at %+.2f %s\n",
				name, st.opened, st.closed, st.realized, cur, st.open, st.unrealized, cur)
		}
	}

	fmt.Fprintf(&b, "\nOPEN TRADES (%d)\n", len(d.Open))
	for _, t := range d.Open {
		fmt.Fprintf(&b, "  %s %s, %.0f units, entry %g, stop-loss %s, take-profit %s, now %+.2f %s%s\n",
			side(t.Units), t.Instrument, abs(t.Units), t.Price, price(t.StopLoss), price(t.TakeProfit), t.UnrealizedPL, cur, by(t))
	}
	if len(d.Open) == 0 {
		b.WriteString("  none\n")
	}

	fmt.Fprintf(&b, "\nTRADES CLOSED TODAY (%d)\n", len(closed))
	for _, t := range closed {
		fmt.Fprintf(&b, "  %s %s, entry %g, exit %g, result %+.2f %s, closed %s%s\n",
			side(t.Units), t.Instrument, t.Price, t.ClosePrice, t.RealizedPL, cur, t.CloseTime.UTC().Format("15:04"), by(t))
	}
	if len(closed) == 0 {
		b.WriteString("  none\n")
	}

	fmt.Fprintf(&b, "\nAGENT RUNS TODAY (%d)\n", len(d.Runs))
	if len(d.Runs) == 0 {
		b.WriteString("  No agent ran today. If one should have, check the schedule on the server.\n")
	}
	for _, r := range d.Runs {
		label := ""
		if r.DryRun {
			label = " (dry run, nothing was sent)"
		}
		fmt.Fprintf(&b, "\n  %s %s%s\n", r.Time.UTC().Format("15:04"), r.Agent, label)
		if r.StopReason != "end_turn" {
			fmt.Fprintf(&b, "  This run did not finish normally (%s).\n", r.StopReason)
		}
		for _, line := range strings.Split(strings.TrimSpace(r.Summary), "\n") {
			fmt.Fprintf(&b, "    %s\n", line)
		}
		for _, a := range r.ParsedActions() {
			status := "done"
			if a.Rejected {
				status = "rejected"
			}
			fmt.Fprintf(&b, "    * %s, %s: %s\n", a.Tool, status, a.Result)
			if a.Reason() != "" {
				fmt.Fprintf(&b, "      Reason given: %s\n", a.Reason())
			}
		}
	}

	fmt.Fprintf(&b, "\nAGENT NOTES (%d)\n", len(d.Notes))
	for _, n := range d.Notes {
		fmt.Fprintf(&b, "  [%s] %s, %s: %s\n", n.Time.Format("2006-01-02"), n.Agent, n.Topic, n.Text)
	}
	if len(d.Notes) == 0 {
		b.WriteString("  none\n")
	}

	b.WriteString("\nMODEL USAGE TODAY\n")
	for _, name := range names {
		if st := stats[name]; st.runs > 0 {
			fmt.Fprintf(&b, "  %s (%s): %s (%d real, %d dry), %d input tokens, %d output tokens\n",
				name, st.model, count(st.runs, "run"), st.runs-st.dry, st.dry, st.inTok, st.outTok)
		}
	}
	if len(d.Runs) == 0 {
		b.WriteString("  none\n")
	}
	return subject, b.String()
}

type agentStats struct {
	model         string
	runs, dry     int
	inTok, outTok int64
	opened        int // trades opened today
	closed        int // trades closed today
	realized      float64
	open          int
	unrealized    float64
}

// by names the agent that opened a trade, when it is recorded.
func by(t entities.Trade) string {
	if t.Tag == "" {
		return ""
	}
	return ", opened by " + t.Tag
}

func count(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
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

func price(p float64) string {
	if p == 0 {
		return "none"
	}
	return fmt.Sprintf("%g", p)
}
