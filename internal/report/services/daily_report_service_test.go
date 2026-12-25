package reportservices

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"trading_agent/internal/entities"
)

var day = time.Date(2026, 3, 4, 21, 0, 0, 0, time.UTC)

func sample() Data {
	at := func(h int) time.Time { return time.Date(2026, 3, 4, h, 5, 0, 0, time.UTC) }
	return Data{
		Day: day, Env: "practice",
		Account: entities.Account{Currency: "GBP", NAV: 100350, Balance: 100200, UnrealizedPL: 150},
		Open:    []entities.Trade{{ID: "77", Tag: "claude", Instrument: "EUR_USD", Units: 40000, Price: 1.1701, StopLoss: 1.1651, UnrealizedPL: 150}},
		Closed: []entities.Trade{
			{Tag: "openai", Instrument: "GBP_USD", Units: -20000, Price: 1.29, ClosePrice: 1.285, RealizedPL: 200, CloseTime: at(15)},
			{Instrument: "USD_JPY", Units: 1000, Price: 160, ClosePrice: 159, RealizedPL: -999, CloseTime: at(15).Add(-24 * time.Hour)}, // yesterday
		},
		Runs: []entities.AgentRun{
			{Agent: "claude", Model: "claude-opus-5-6", Time: at(6), NAV: 100000, Summary: "Did nothing.\nSpreads were wide.", StopReason: "end_turn", Actions: json.RawMessage(`[]`), InputTokens: 30000, OutputTokens: 1500},
			{Agent: "claude", Model: "claude-opus-5-6", Time: at(10), NAV: 100100, Summary: "Opened a long EUR_USD trade.", StopReason: "end_turn", InputTokens: 50000, OutputTokens: 3000,
				Actions: json.RawMessage(`[
					{"tool":"open_trade","input":{"instrument":"EUR_USD","reason":"pullback to the 50 EMA held"},"result":"Opened trade 77: long EUR_USD.","rejected":false},
					{"tool":"open_trade","input":{"instrument":"GBP_USD","reason":"same idea"},"result":"Rejected: the spread is too wide","rejected":true}]`)},
			{Agent: "openai", Model: "gpt-6.3-astra", Time: at(14), NAV: 100300, DryRun: true, Summary: "Test.", StopReason: "max_tokens", Actions: json.RawMessage(`[]`), InputTokens: 1000, OutputTokens: 100},
		},
		Notes: []entities.Note{{ID: 2, Agent: "claude", Time: day, Topic: "EUR_USD", Text: "Long only above 1.18."}},
	}
}

func TestBuild(t *testing.T) {
	subject, body := Build(sample())
	if subject != "Trading agent 2026-03-04: 100350.00 GBP, 1 trade opened, 1 trade closed" {
		t.Errorf("subject = %q", subject)
	}
	for _, want := range []string{
		"Daily summary for Wednesday 4 March 2026 (UTC), practice account",
		"Account value:   100350.00 GBP (+350.00, +0.35% since the first run today)",
		"Closed today:    +200.00 GBP from 1 trade",
		"long EUR_USD, 40000 units, entry 1.1701, stop-loss 1.1651, take-profit none, now +150.00 GBP, opened by claude",
		"claude: opened 1 today, closed 0 for +0.00 GBP, 1 open now at +150.00 GBP",
		"openai: opened 0 today, closed 1 for +200.00 GBP, 0 open now at +0.00 GBP",
		"10:05 claude\n",
		"short GBP_USD, entry 1.29, exit 1.285, result +200.00 GBP, closed 15:05, opened by openai",
		"AGENT RUNS TODAY (3)",
		"    Did nothing.\n    Spreads were wide.",
		"* open_trade, done: Opened trade 77: long EUR_USD.",
		"Reason given: pullback to the 50 EMA held",
		"* open_trade, rejected: Rejected: the spread is too wide",
		"14:05 openai (dry run, nothing was sent)",
		"This run did not finish normally (max_tokens).",
		"[2026-03-04] claude, EUR_USD: Long only above 1.18.",
		"claude (claude-opus-5-6): 2 runs (2 real, 0 dry), 80000 input tokens, 4500 output tokens",
		"openai (gpt-6.3-astra): 1 run (0 real, 1 dry), 1000 input tokens, 100 output tokens",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("body lacks %q\n%s", want, body)
		}
	}
	if strings.Contains(body, "USD_JPY") {
		t.Error("a trade closed yesterday must not be in today's report")
	}
}

func TestBuildOnADayWithoutRuns(t *testing.T) {
	subject, body := Build(Data{Day: day, Env: "practice", Account: entities.Account{Currency: "GBP", NAV: 100000, Balance: 100000}})
	if !strings.Contains(subject, "0 trades opened, 0 trades closed") || !strings.Contains(body, "No agent ran today") {
		t.Errorf("subject = %q\n%s", subject, body)
	}
}

type fakeBroker struct{ data Data }

func (f fakeBroker) Summary(context.Context, string) (entities.Account, error) {
	return f.data.Account, nil
}
func (f fakeBroker) OpenTrades(context.Context, string) ([]entities.Trade, error) {
	return f.data.Open, nil
}
func (f fakeBroker) ClosedTrades(context.Context, string, int) ([]entities.Trade, error) {
	return f.data.Closed, nil
}

type fakeMemory struct {
	data     Data
	from, to time.Time
}

func (f *fakeMemory) RunsBetween(_ context.Context, from, to time.Time) ([]entities.AgentRun, error) {
	f.from, f.to = from, to
	return f.data.Runs, nil
}
func (f *fakeMemory) AllNotes(context.Context) ([]entities.Note, error) { return f.data.Notes, nil }

type fakeMailer struct {
	invalid       error
	subject, body string
}

func (f *fakeMailer) Validate() error { return f.invalid }
func (f *fakeMailer) Send(subject, body string) error {
	f.subject, f.body = subject, body
	return nil
}

func TestServiceGathersTheDayAndSendsIt(t *testing.T) {
	data := sample()
	memory, mailer := &fakeMemory{data: data}, &fakeMailer{}
	svc := NewDailyReportService(DailyReportServiceDeps{Broker: fakeBroker{data}, Memory: memory, Mailer: mailer, AccountID: "001", Env: "practice"})

	subject, err := svc.Send(context.Background(), day)
	if err != nil {
		t.Fatal(err)
	}
	wantSubject, wantBody := Build(data)
	if subject != wantSubject || mailer.subject != wantSubject || mailer.body != wantBody {
		t.Errorf("sent %q; want %q", mailer.subject, wantSubject)
	}
	start := time.Date(2026, 3, 4, 0, 0, 0, 0, time.UTC)
	if !memory.from.Equal(start) || !memory.to.Equal(start.Add(24*time.Hour)) {
		t.Errorf("runs were read for %s to %s; want the whole UTC day", memory.from, memory.to)
	}
}

func TestServiceDoesNotSendWhenEmailIsNotSetUp(t *testing.T) {
	mailer := &fakeMailer{invalid: errors.New("email is not set up")}
	svc := NewDailyReportService(DailyReportServiceDeps{Broker: fakeBroker{sample()}, Mailer: mailer})
	if _, err := svc.Send(context.Background(), day); err == nil || mailer.subject != "" {
		t.Errorf("err = %v, sent %q; want an error and nothing sent", err, mailer.subject)
	}
	// Without a memory the preview still works.
	if _, body, err := svc.Preview(context.Background(), day); err != nil || !strings.Contains(body, "No agent ran today") {
		t.Errorf("preview: err = %v", err)
	}
}
