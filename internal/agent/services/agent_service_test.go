package agentservices

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"

	"trading_agent/clients/claude"
	"trading_agent/clients/oanda"
	agentrepositories "trading_agent/internal/agent/repositories"
	"trading_agent/internal/entities"
	"trading_agent/pkg/config"
)

var testNow = time.Date(2026, 3, 4, 12, 0, 0, 0, time.UTC)

// fakeBroker is a stand-in for the OANDA v20 API.
type fakeBroker struct {
	mu         sync.Mutex
	bid, ask   float64
	nav        float64
	unrealized float64
	tradeable  bool
	open       []map[string]any
	closed     []map[string]any
	orders     []map[string]any
	closedIDs  []string
	stopMoves  []string
	track      bool // a filled order becomes an open trade
}

func (s *fakeBroker) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	reply := func(status int, v any) {
		w.WriteHeader(status)
		json.NewEncoder(w).Encode(v)
	}
	p := r.URL.Path
	f := func(v float64) string { return fmt.Sprintf("%.5f", v) }
	switch {
	case strings.HasSuffix(p, "/summary"):
		reply(200, map[string]any{"account": map[string]any{
			"id": "001", "currency": "USD", "balance": f(s.nav - s.unrealized), "NAV": f(s.nav),
			"unrealizedPL": f(s.unrealized), "marginAvailable": f(s.nav),
		}})
	case strings.HasSuffix(p, "/instruments"):
		reply(200, map[string]any{"instruments": []map[string]any{{
			"name": "EUR_USD", "displayPrecision": 5, "pipLocation": -4, "tradeUnitsPrecision": 0,
			"minimumTradeSize": "1", "marginRate": "0.02",
		}}})
	case strings.HasSuffix(p, "/candles"):
		var candles []map[string]any
		for i := range 80 {
			c := 1.1600 + 0.0001*float64(i)
			candles = append(candles, map[string]any{
				"complete": i < 79, "volume": 10, "time": testNow.Add(time.Duration(i-80) * time.Hour).Format(time.RFC3339),
				"mid": map[string]string{"o": f(c), "h": f(c + 0.0005), "l": f(c - 0.0005), "c": f(c)},
			})
		}
		reply(200, map[string]any{"candles": candles})
	case strings.HasSuffix(p, "/openTrades"):
		reply(200, map[string]any{"trades": s.open})
	case strings.HasSuffix(p, "/trades") && r.URL.Query().Get("state") == "CLOSED":
		reply(200, map[string]any{"trades": s.closed})
	case strings.HasSuffix(p, "/pricing"):
		reply(200, map[string]any{"prices": []map[string]any{{
			"instrument": "EUR_USD", "tradeable": s.tradeable,
			"bids": []map[string]string{{"price": f(s.bid)}}, "asks": []map[string]string{{"price": f(s.ask)}},
		}}})
	case strings.HasSuffix(p, "/orders") && r.Method == http.MethodPost:
		var body struct {
			Order map[string]any `json:"order"`
		}
		data, _ := io.ReadAll(r.Body)
		json.Unmarshal(data, &body)
		s.orders = append(s.orders, body.Order)
		if s.track {
			s.open = append(s.open, map[string]any{
				"id": "77", "instrument": body.Order["instrument"], "currentUnits": body.Order["units"], "price": f(s.ask),
				"clientExtensions": body.Order["tradeClientExtensions"],
			})
		}
		reply(201, map[string]any{"orderFillTransaction": map[string]any{
			"price": f(s.ask), "units": body.Order["units"], "tradeOpened": map[string]string{"tradeID": "77"},
		}})
	case strings.HasSuffix(p, "/close") && r.Method == http.MethodPut:
		parts := strings.Split(p, "/")
		s.closedIDs = append(s.closedIDs, parts[len(parts)-2])
		reply(200, map[string]any{"orderFillTransaction": map[string]any{"price": f(s.bid), "units": "-1000", "pl": "12.5"}})
	case strings.HasSuffix(p, "/orders") && r.Method == http.MethodPut:
		data, _ := io.ReadAll(r.Body)
		s.stopMoves = append(s.stopMoves, string(data))
		reply(200, map[string]any{})
	default:
		reply(404, map[string]string{"errorMessage": "not found: " + p})
	}
}

// fakeClaude answers each Messages request with the next scripted reply and
// keeps the request bodies.
type fakeClaude struct {
	mu       sync.Mutex
	replies  []string
	requests []string
}

func toolUse(name, input string) string {
	return fmt.Sprintf(`{"id":"msg_1","type":"message","role":"assistant","model":"claude-opus-5-6","stop_reason":"tool_use","stop_sequence":null,
		"content":[{"type":"tool_use","id":"toolu_%s","name":%q,"input":%s}],"usage":{"input_tokens":100,"output_tokens":20}}`, name, name, input)
}

func finalText(text, stopReason string) string {
	return fmt.Sprintf(`{"id":"msg_2","type":"message","role":"assistant","model":"claude-opus-5-6","stop_reason":%q,"stop_sequence":null,
		"content":[{"type":"text","text":%q}],"usage":{"input_tokens":150,"output_tokens":30}}`, stopReason, text)
}

func (s *fakeClaude) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	data, _ := io.ReadAll(r.Body)
	s.requests = append(s.requests, string(data))
	w.Header().Set("Content-Type", "application/json")
	if len(s.requests) > len(s.replies) {
		w.Write([]byte(finalText("out of script", "end_turn")))
		return
	}
	w.Write([]byte(s.replies[len(s.requests)-1]))
}

func setup(t *testing.T, broker *fakeBroker, dryRun bool, replies ...string) (*AgentService, *fakeClaude) {
	t.Helper()
	fake := &fakeClaude{replies: replies}
	brokerSrv, claudeSrv := httptest.NewServer(broker), httptest.NewServer(fake)
	t.Cleanup(brokerSrv.Close)
	t.Cleanup(claudeSrv.Close)
	cfg := config.Config{
		Env: "practice", Instruments: []string{"EUR_USD"}, RiskPerTrade: 0.02, DailyLossLimit: 0.05,
		MaxOpenTrades: 3, MaxSpreadFraction: 0.1, AgentModel: "claude-opus-5-6", AgentMaxNewTrades: 2,
	}
	client := anthropic.NewClient(option.WithBaseURL(claudeSrv.URL), option.WithAPIKey("test-key"), option.WithMaxRetries(0))
	a := NewAgentService(AgentServiceDeps{
		Config: cfg, Broker: oanda.NewWithBaseURL(brokerSrv.URL, "t"), AccountID: "001", DryRun: dryRun,
		Model:  claude.NewClient(claude.ClientConfig{API: client, Model: cfg.AgentModel}),
		Logger: slog.New(slog.DiscardHandler),
	})
	a.now = func() time.Time { return testNow }
	return a, fake
}

func newBroker() *fakeBroker {
	return &fakeBroker{bid: 1.17000, ask: 1.17010, nav: 10000, tradeable: true}
}

const goodOrder = `{"instrument":"EUR_USD","side":"long","stop_loss":1.1651,"take_profit":1.1801,"reason":"test"}`

func TestAgentOpensTradeAndReports(t *testing.T) {
	broker := newBroker()
	a, claude := setup(t, broker, false,
		toolUse("get_candles", `{"instrument":"EUR_USD","granularity":"H1","count":60}`),
		toolUse("open_trade", goodOrder),
		finalText("Opened one long EUR_USD trade.", "end_turn"),
	)
	report, err := a.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(broker.orders) != 1 {
		t.Fatalf("want 1 order, got %d", len(broker.orders))
	}
	o := broker.orders[0]
	// 2% of 10,000 = 200 over a 50 pip stop (1.17010 - 1.16510) = 40,000 units.
	if o["units"] != "40000" || o["instrument"] != "EUR_USD" {
		t.Errorf("unexpected order: %v", o)
	}
	if sl := o["stopLossOnFill"].(map[string]any)["price"]; sl != "1.16510" {
		t.Errorf("stop-loss = %v", sl)
	}
	if tp := o["takeProfitOnFill"].(map[string]any)["price"]; tp != "1.18010" {
		t.Errorf("take-profit = %v", tp)
	}
	if report.Summary != "Opened one long EUR_USD trade." || report.ToolCalls != 2 || report.StopReason != "end_turn" {
		t.Errorf("unexpected report: %+v", report)
	}
	if len(report.Actions) != 1 || report.Actions[0].Rejected || !strings.Contains(report.Actions[0].Result, "Opened trade 77") {
		t.Errorf("unexpected actions: %+v", report.Actions)
	}
	if report.InputTokens != 350 || report.OutputTokens != 70 {
		t.Errorf("tokens = %d in, %d out", report.InputTokens, report.OutputTokens)
	}

	// The model got the account state first, then each tool result.
	if len(claude.requests) != 3 {
		t.Fatalf("want 3 requests to the model, got %d", len(claude.requests))
	}
	if !strings.Contains(claude.requests[0], "net asset value 10000.00") || !strings.Contains(claude.requests[0], `"effort":"medium"`) {
		t.Errorf("first request lacks the account state or the effort setting")
	}
	if !strings.Contains(claude.requests[1], "time_utc,open,high,low,close") || !strings.Contains(claude.requests[1], "EMA20") {
		t.Errorf("second request lacks the candle data")
	}
	if !strings.Contains(claude.requests[2], "Opened trade 77") {
		t.Errorf("third request lacks the order result")
	}
}

func TestAgentLimits(t *testing.T) {
	order := func(change string) string { return toolUse("open_trade", change) }
	cases := []struct {
		name   string
		broker func(*fakeBroker)
		agent  func(*AgentService)
		call   string
		want   string // part of the rejection sent back to the model
	}{
		{name: "stop-loss on the wrong side",
			call: order(`{"instrument":"EUR_USD","side":"long","stop_loss":1.1800,"reason":"x"}`), want: "wrong side"},
		{name: "no stop-loss",
			call: order(`{"instrument":"EUR_USD","side":"short","reason":"x"}`), want: "wrong side"},
		{name: "take-profit on the wrong side",
			call: order(`{"instrument":"EUR_USD","side":"long","stop_loss":1.1651,"take_profit":1.1600,"reason":"x"}`), want: "take-profit"},
		{name: "instrument outside the list",
			call: order(`{"instrument":"XAU_USD","side":"long","stop_loss":1.0,"reason":"x"}`), want: "not allowed"},
		{name: "stop too tight for the spread",
			call: order(`{"instrument":"EUR_USD","side":"long","stop_loss":1.1698,"reason":"x"}`), want: "spread"},
		{name: "stop too far away",
			call: order(`{"instrument":"EUR_USD","side":"long","stop_loss":1.0500,"reason":"x"}`), want: "5% away"},
		{name: "market closed", broker: func(b *fakeBroker) { b.tradeable = false },
			call: order(goodOrder), want: "not tradeable"},
		{name: "a trade is already open on the instrument",
			broker: func(b *fakeBroker) {
				b.open = []map[string]any{{"id": "5", "instrument": "EUR_USD", "currentUnits": "1000", "price": "1.16"}}
			},
			call: order(goodOrder), want: "already open"},
		{name: "too many open trades",
			broker: func(b *fakeBroker) {
				b.open = []map[string]any{{"id": "6", "instrument": "GBP_USD", "currentUnits": "1000", "price": "1.3"}}
			},
			agent: func(a *AgentService) { a.cfg.MaxOpenTrades = 1 },
			call:  order(goodOrder), want: "the limit"},
		{name: "daily loss limit reached by closed trades",
			broker: func(b *fakeBroker) {
				b.closed = []map[string]any{{"id": "3", "instrument": "EUR_USD", "initialUnits": "1000", "price": "1.2",
					"realizedPL": "-600", "closeTime": testNow.Add(-2 * time.Hour).Format(time.RFC3339)}}
			},
			call: order(goodOrder), want: "daily loss limit"},
		{name: "daily loss limit reached by open losses", broker: func(b *fakeBroker) { b.unrealized = -700 },
			call: order(goodOrder), want: "daily loss limit"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			broker := newBroker()
			if tc.broker != nil {
				tc.broker(broker)
			}
			a, claude := setup(t, broker, false, tc.call, finalText("done", "end_turn"))
			if tc.agent != nil {
				tc.agent(a)
			}
			report, err := a.Run(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if len(broker.orders) != 0 {
				t.Errorf("an order reached the broker: %v", broker.orders)
			}
			if len(report.Actions) != 1 || !report.Actions[0].Rejected || !strings.Contains(report.Actions[0].Result, tc.want) {
				t.Errorf("want a rejection containing %q, got %+v", tc.want, report.Actions)
			}
			// The model is told, as a tool error.
			if !strings.Contains(claude.requests[1], `"is_error":true`) || !strings.Contains(claude.requests[1], tc.want) {
				t.Errorf("the rejection was not sent back to the model")
			}
		})
	}
}

func TestYesterdaysLossDoesNotCountToday(t *testing.T) {
	broker := newBroker()
	broker.closed = []map[string]any{{"id": "3", "instrument": "EUR_USD", "initialUnits": "1000", "price": "1.2",
		"realizedPL": "-600", "closeTime": testNow.Add(-20 * time.Hour).Format(time.RFC3339)}}
	a, _ := setup(t, broker, false, toolUse("open_trade", goodOrder), finalText("done", "end_turn"))
	if _, err := a.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(broker.orders) != 1 {
		t.Errorf("want the order to pass, got %d orders", len(broker.orders))
	}
}

func TestNewTradesPerRunAreCapped(t *testing.T) {
	broker := newBroker()
	a, _ := setup(t, broker, false, toolUse("open_trade", goodOrder), toolUse("open_trade", goodOrder), finalText("done", "end_turn"))
	a.cfg.AgentMaxNewTrades = 1
	report, err := a.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(broker.orders) != 1 || len(report.Actions) != 2 || !report.Actions[1].Rejected {
		t.Errorf("orders = %d, actions = %+v", len(broker.orders), report.Actions)
	}
}

func TestLeverageCap(t *testing.T) {
	broker := newBroker()
	a, _ := setup(t, broker, false,
		// A 12 pip stop would size 2% risk at 166,666 units, about 19x the account.
		toolUse("open_trade", `{"instrument":"EUR_USD","side":"long","stop_loss":1.1689,"reason":"x"}`),
		finalText("done", "end_turn"))
	if _, err := a.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	// 5 x 10,000 / 1.17010 = 42,731 units.
	if len(broker.orders) != 1 || broker.orders[0]["units"] != "42731" {
		t.Errorf("orders = %v", broker.orders)
	}
}

func TestStopLossMovesOnlyTowardThePrice(t *testing.T) {
	long := []map[string]any{{"id": "9", "instrument": "EUR_USD", "currentUnits": "1000", "price": "1.1600",
		"stopLossOrder": map[string]string{"price": "1.1550"}}}
	for _, tc := range []struct {
		stop  string
		moved bool
	}{{"1.1500", false}, {"1.1550", false}, {"1.1650", true}, {"1.1750", false}} {
		broker := newBroker()
		broker.open = long
		a, _ := setup(t, broker, false,
			toolUse("move_stop_loss", `{"trade_id":"9","stop_loss":`+tc.stop+`,"reason":"x"}`), finalText("done", "end_turn"))
		if _, err := a.Run(context.Background()); err != nil {
			t.Fatal(err)
		}
		if got := len(broker.stopMoves) == 1; got != tc.moved {
			t.Errorf("stop %s: moved = %v, want %v", tc.stop, got, tc.moved)
		}
		if tc.moved && !strings.Contains(broker.stopMoves[0], `"price":"1.16500"`) {
			t.Errorf("unexpected request: %s", broker.stopMoves[0])
		}
	}
}

func TestCloseTrade(t *testing.T) {
	broker := newBroker()
	broker.open = []map[string]any{{"id": "9", "instrument": "EUR_USD", "currentUnits": "1000", "price": "1.1600"}}
	a, _ := setup(t, broker, false,
		toolUse("close_trade", `{"trade_id":"9","reason":"x"}`),
		toolUse("close_trade", `{"trade_id":"12345","reason":"x"}`),
		finalText("done", "end_turn"))
	report, err := a.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(broker.closedIDs) != 1 || broker.closedIDs[0] != "9" || !report.Actions[1].Rejected {
		t.Errorf("closed = %v, actions = %+v", broker.closedIDs, report.Actions)
	}
}

func TestDryRunSendsNothing(t *testing.T) {
	broker := newBroker()
	broker.open = []map[string]any{{"id": "9", "instrument": "GBP_USD", "currentUnits": "1000", "price": "1.3"}}
	a, _ := setup(t, broker, true,
		toolUse("open_trade", goodOrder), toolUse("close_trade", `{"trade_id":"9","reason":"x"}`), finalText("done", "end_turn"))
	report, err := a.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(broker.orders)+len(broker.closedIDs) != 0 {
		t.Errorf("a dry run reached the broker")
	}
	if len(report.Actions) != 2 || !strings.Contains(report.Actions[0].Result, "Dry run: would open long EUR_USD, 40000 units") {
		t.Errorf("unexpected actions: %+v", report.Actions)
	}
}

func TestToolsDoNotRunWhenTheModelWasCutOff(t *testing.T) {
	broker := newBroker()
	cutOff := strings.Replace(toolUse("open_trade", goodOrder), `"stop_reason":"tool_use"`, `"stop_reason":"max_tokens"`, 1)
	a, claude := setup(t, broker, false, cutOff)
	report, err := a.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(broker.orders) != 0 || len(claude.requests) != 1 || report.StopReason != "max_tokens" {
		t.Errorf("orders = %d, requests = %d, stop = %s", len(broker.orders), len(claude.requests), report.StopReason)
	}
}

func TestRunStopsAtTheTurnLimit(t *testing.T) {
	var replies []string
	for range maxTurns + 5 {
		replies = append(replies, toolUse("get_price", `{"instrument":"EUR_USD"}`))
	}
	a, claude := setup(t, newBroker(), false, replies...)
	report, err := a.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(claude.requests) != maxTurns || report.StopReason != "turn_limit" {
		t.Errorf("requests = %d, stop = %s", len(claude.requests), report.StopReason)
	}
}

func TestLiveAccountIsRefused(t *testing.T) {
	a, claude := setup(t, newBroker(), false)
	a.cfg.Env = "live"
	if _, err := a.Run(context.Background()); err == nil || len(claude.requests) != 0 {
		t.Errorf("want a refusal before any request, got err=%v requests=%d", err, len(claude.requests))
	}
	a.cfg.AgentAllowLive = true
	if _, err := a.Run(context.Background()); err != nil {
		t.Errorf("with AGENT_ALLOW_LIVE the run must start: %v", err)
	}
}

func TestMemoryCarriesOverToTheNextRun(t *testing.T) {
	store, err := agentrepositories.NewMemoryRepository(filepath.Join(t.TempDir(), "memory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	// Run 1: the agent saves a note and opens a trade.
	broker := newBroker()
	first, claude1 := setup(t, broker, false,
		toolUse("save_note", `{"topic":"EUR_USD","text":"Long only after a daily close above 1.18."}`),
		toolUse("open_trade", `{"instrument":"EUR_USD","side":"long","stop_loss":1.1651,"reason":"pullback to the 50 EMA"}`),
		finalText("Opened a long EUR_USD trade.", "end_turn"))
	first.memory = store
	if _, err := first.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(claude1.requests[0], "this is your first run") || !strings.Contains(claude1.requests[0], `"name":"save_note"`) {
		t.Errorf("the first request must show an empty memory and offer the memory tools")
	}
	if !strings.Contains(claude1.requests[1], "Saved as note 1.") {
		t.Errorf("the note result was not sent back to the model")
	}

	// Run 2, a new agent on the same database: it sees the note and run 1.
	second, claude2 := setup(t, newBroker(), false,
		toolUse("search_memory", `{"query":"eur_usd"}`),
		toolUse("delete_note", `{"note_id":1}`),
		finalText("Nothing to do.", "end_turn"))
	second.memory = store
	second.now = func() time.Time { return testNow.Add(24 * time.Hour) }
	if _, err := second.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	opening := claude2.requests[0]
	for _, want := range []string{
		"note 1, 2026-03-04", "Long only after a daily close above 1.18.",
		"2026-03-04 12:00, account value 10000.00: Opened a long EUR_USD trade.",
		"open_trade: Opened trade 77", "Reason given: pullback to the 50 EMA",
	} {
		if !strings.Contains(opening, want) {
			t.Errorf("the second run does not see %q from the first run", want)
		}
	}
	if !strings.Contains(claude2.requests[1], "1 runs mention") || !strings.Contains(claude2.requests[2], "Deleted note 1.") {
		t.Errorf("search or delete result missing from the conversation")
	}
	notes, _ := store.Notes(context.Background(), "claude")
	runs, _ := store.RecentRuns(context.Background(), "claude", 10)
	if len(notes) != 0 || len(runs) != 2 || runs[0].Summary != "Nothing to do." {
		t.Errorf("notes = %d, runs = %+v", len(notes), runs)
	}
}

func TestWithoutMemoryTheToolsAreNotOffered(t *testing.T) {
	a, claude := setup(t, newBroker(), false, finalText("Nothing to do.", "end_turn"))
	if _, err := a.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(claude.requests[0], "save_note") || !strings.Contains(claude.requests[0], "You have no memory between runs") {
		t.Errorf("a run without memory must not mention the memory tools")
	}
}

// fakeTrades keeps what the agent recorded.
type fakeTrades struct {
	account string
	saved   [][]entities.Trade
	err     error
}

func (f *fakeTrades) SaveTrades(_ context.Context, accountID string, trades []entities.Trade) error {
	f.account = accountID
	f.saved = append(f.saved, trades)
	return f.err
}

func TestAgentRecordsTheTradesOfTheAccountAfterARun(t *testing.T) {
	broker := newBroker()
	broker.track = true
	broker.closed = []map[string]any{{
		"id": "70", "instrument": "EUR_USD", "initialUnits": "-500", "price": "1.18000", "state": "CLOSED",
		"averageClosePrice": "1.17500", "realizedPL": "2.5", "openTime": "2026-03-03T10:00:00Z", "closeTime": "2026-03-03T15:00:00Z",
	}}
	a, _ := setup(t, broker, false, toolUse("open_trade", goodOrder), finalText("Opened one trade.", "end_turn"))
	trades := &fakeTrades{}
	a.trades = trades
	if _, err := a.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(trades.saved) != 1 || trades.account != "001" {
		t.Fatalf("trades were saved %d times for account %q; want once for 001", len(trades.saved), trades.account)
	}
	byID := map[string]entities.Trade{}
	for _, tr := range trades.saved[0] {
		byID[tr.ID] = tr
	}
	if tr, ok := byID["77"]; !ok || tr.Units != 40000 || tr.Tag != "claude" || !tr.CloseTime.IsZero() {
		t.Errorf("the trade opened in this run was not recorded as open: %+v", byID)
	}
	if tr, ok := byID["70"]; !ok || tr.CloseTime.IsZero() || tr.RealizedPL != 2.5 {
		t.Errorf("the closed trade was not recorded: %+v", byID)
	}

	// A failure to record does not fail the run.
	b, _ := setup(t, newBroker(), false, finalText("Did nothing.", "end_turn"))
	b.trades = &fakeTrades{err: errors.New("database is down")}
	if report, err := b.Run(context.Background()); err != nil || report.Summary != "Did nothing." {
		t.Errorf("report = %+v, err = %v; want the run to succeed", report, err)
	}
}
