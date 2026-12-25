package tradingservices

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"trading_agent/clients/oanda"
	"trading_agent/internal/entities"
	"trading_agent/internal/trading/strategies"
	"trading_agent/pkg/config"
)

// fakeOANDA is a stand-in for the OANDA v20 API.
type fakeOANDA struct {
	mu      sync.Mutex
	ltf     []entities.Candle
	htf     []entities.Candle
	trades  []map[string]any
	bid     float64
	ask     float64
	nav     float64
	orders  []map[string]any // bodies of POST /orders
	closed  []string         // trade IDs closed
	headers http.Header
}

func candleJSON(cs []entities.Candle) []map[string]any {
	out := make([]map[string]any, len(cs))
	for i, c := range cs {
		out[i] = map[string]any{
			"complete": c.Complete, "volume": 100, "time": c.Time.Format("2006-01-02T15:04:05.000000000Z"),
			"mid": map[string]string{"o": f(c.Open), "h": f(c.High), "l": f(c.Low), "c": f(c.Close)},
		}
	}
	return out
}

func f(v float64) string { return fmt.Sprintf("%.5f", v) }

func (s *fakeOANDA) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.headers = r.Header.Clone()
	reply := func(status int, v any) {
		w.WriteHeader(status)
		json.NewEncoder(w).Encode(v)
	}
	p := r.URL.Path
	switch {
	case strings.HasSuffix(p, "/summary"):
		reply(200, map[string]any{"account": map[string]any{
			"id": "001", "currency": "USD", "balance": f(s.nav), "NAV": f(s.nav), "marginAvailable": f(s.nav), "openTradeCount": len(s.trades),
		}})
	case strings.HasSuffix(p, "/instruments"):
		reply(200, map[string]any{"instruments": []map[string]any{{
			"name": "EUR_USD", "displayPrecision": 5, "pipLocation": -4, "tradeUnitsPrecision": 0,
			"minimumTradeSize": "1", "marginRate": "0.02",
		}}})
	case strings.HasSuffix(p, "/candles"):
		cs := s.ltf
		if r.URL.Query().Get("granularity") == "H4" {
			cs = s.htf
		}
		reply(200, map[string]any{"candles": candleJSON(cs)})
	case strings.HasSuffix(p, "/openTrades"):
		reply(200, map[string]any{"trades": s.trades})
	case strings.HasSuffix(p, "/pricing"):
		reply(200, map[string]any{"prices": []map[string]any{{
			"instrument": "EUR_USD", "tradeable": true,
			"bids": []map[string]string{{"price": f(s.bid)}}, "asks": []map[string]string{{"price": f(s.ask)}},
		}}})
	case strings.HasSuffix(p, "/orders") && r.Method == http.MethodPost:
		var body struct {
			Order map[string]any `json:"order"`
		}
		data, _ := io.ReadAll(r.Body)
		json.Unmarshal(data, &body)
		s.orders = append(s.orders, body.Order)
		reply(201, map[string]any{"orderFillTransaction": map[string]any{
			"price": f(s.ask), "units": body.Order["units"], "tradeOpened": map[string]string{"tradeID": "77"},
		}})
	case strings.HasSuffix(p, "/close") && r.Method == http.MethodPut:
		parts := strings.Split(p, "/")
		s.closed = append(s.closed, parts[len(parts)-2])
		reply(200, map[string]any{"orderFillTransaction": map[string]any{"price": f(s.bid), "units": "-1000", "pl": "-12.5"}})
	default:
		reply(404, map[string]string{"errorMessage": "not found: " + p})
	}
}

var testStrategy = strategies.Trend{Fast: 5, Slow: 15, ATRPeriod: 14, StopMult: 2, RewardRisk: 2}

// crossingSeries returns hourly candles whose last bar is the first one on
// which the test strategy enters long, plus rising 4-hour candles.
func crossingSeries(t *testing.T) (ltf, htf []entities.Candle) {
	t.Helper()
	start := time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC)
	price := 1.2000
	for i := range 80 {
		open := price
		if i < 40 {
			price -= 0.0010
		} else {
			price += 0.0010
		}
		ltf = append(ltf, entities.Candle{
			Time: start.Add(time.Duration(i) * time.Hour), Open: open, Close: price,
			High: max(open, price) + 0.0005, Low: min(open, price) - 0.0005, Complete: true,
		})
	}
	for i := range 60 {
		c := 1.0000 + 0.0020*float64(i)
		htf = append(htf, entities.Candle{
			Time: start.Add(-time.Duration(60-i) * 4 * time.Hour), Open: c, High: c + 0.001, Low: c - 0.001, Close: c, Complete: true,
		})
	}
	for n := 1; n <= len(ltf); n++ {
		if testStrategy.Evaluate(ltf[:n], htf).Entry == strategies.Long {
			return ltf[:n], htf
		}
	}
	t.Fatal("test data never produced a long entry")
	return nil, nil
}

func newTestBot(t *testing.T, fake *fakeOANDA, dryRun bool) *TradingService {
	t.Helper()
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	cfg := config.Config{
		Instruments: []string{"EUR_USD"}, Granularity: "H1", TrendGranularity: "H4",
		RiskPerTrade: 0.02, DailyLossLimit: 0.05, MaxOpenTrades: 3, MaxSpreadFraction: 0.1,
		PollInterval: time.Second, Env: "practice",
	}
	b := NewTradingService(TradingServiceDeps{
		Config: cfg, Broker: oanda.NewWithBaseURL(srv.URL, "secret-token"), Strategy: testStrategy,
		AccountID: "001", DryRun: dryRun, Logger: slog.New(slog.DiscardHandler),
	})
	// The clock reads one minute after the last bar closed.
	b.now = func() time.Time { return fake.ltf[len(fake.ltf)-1].Time.Add(time.Hour + time.Minute) }
	if err := b.setup(context.Background()); err != nil {
		t.Fatal(err)
	}
	return b
}

func TestBotOpensTradeWithStopAndTarget(t *testing.T) {
	ltf, htf := crossingSeries(t)
	want := testStrategy.Evaluate(ltf, htf)
	fake := &fakeOANDA{ltf: ltf, htf: htf, bid: 1.17000, ask: 1.17010, nav: 10000}
	b := newTestBot(t, fake, false)

	b.Tick(context.Background())
	b.Tick(context.Background()) // same bar: must not order again

	if len(fake.orders) != 1 {
		t.Fatalf("want 1 order, got %d", len(fake.orders))
	}
	o := fake.orders[0]
	if o["type"] != "MARKET" || o["instrument"] != "EUR_USD" || o["timeInForce"] != "FOK" {
		t.Errorf("unexpected order: %v", o)
	}
	// 2% of 10,000 over the stop distance, rounded down to whole units.
	wantUnits := fmt.Sprintf("%d", int(200/want.StopDistance))
	if o["units"] != wantUnits {
		t.Errorf("units = %v, want %s", o["units"], wantUnits)
	}
	sl := o["stopLossOnFill"].(map[string]any)["price"]
	tp := o["takeProfitOnFill"].(map[string]any)["price"]
	if sl != f(1.17010-want.StopDistance) || tp != f(1.17010+2*want.StopDistance) {
		t.Errorf("stop %v target %v, want %s and %s", sl, tp, f(1.17010-want.StopDistance), f(1.17010+2*want.StopDistance))
	}
	if got := fake.headers.Get("Authorization"); got != "Bearer secret-token" {
		t.Errorf("Authorization header = %q", got)
	}
}

func TestBotSkipsEntryWhen(t *testing.T) {
	ltf, htf := crossingSeries(t)
	cases := map[string]func(*fakeOANDA, *TradingService){
		"dry run":            nil, // set below
		"spread is too wide": func(s *fakeOANDA, _ *TradingService) { s.ask = s.bid + 0.0100 },
		"a trade is already open": func(s *fakeOANDA, _ *TradingService) {
			s.trades = []map[string]any{{"id": "5", "instrument": "EUR_USD", "currentUnits": "1000", "price": "1.16"}}
		},
		"too many trades are open": func(s *fakeOANDA, b *TradingService) {
			b.cfg.MaxOpenTrades = 1
			s.trades = []map[string]any{{"id": "6", "instrument": "GBP_USD", "currentUnits": "1000", "price": "1.3"}}
		},
		"the bar is old": func(s *fakeOANDA, b *TradingService) {
			b.now = func() time.Time { return s.ltf[len(s.ltf)-1].Time.Add(50 * time.Hour) }
		},
		"the daily loss limit is hit": func(s *fakeOANDA, b *TradingService) {
			b.guard.Allow(b.now(), 10000) // the day started at 10,000
			s.nav = 9400
		},
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			fake := &fakeOANDA{ltf: ltf, htf: htf, bid: 1.17000, ask: 1.17010, nav: 10000}
			b := newTestBot(t, fake, name == "dry run")
			if change != nil {
				change(fake, b)
			}
			b.Tick(context.Background())
			if len(fake.orders) != 0 {
				t.Errorf("want no order, got %v", fake.orders)
			}
		})
	}
}

func TestBotClosesShortWhenTrendTurnsUpThenGoesLong(t *testing.T) {
	ltf, htf := crossingSeries(t)
	fake := &fakeOANDA{ltf: ltf, htf: htf, bid: 1.17000, ask: 1.17010, nav: 10000,
		trades: []map[string]any{{"id": "42", "instrument": "EUR_USD", "currentUnits": "-1000", "price": "1.18"}}}
	b := newTestBot(t, fake, false)

	b.Tick(context.Background())

	if len(fake.closed) != 1 || fake.closed[0] != "42" {
		t.Errorf("closed trades = %v, want [42]", fake.closed)
	}
	if len(fake.orders) != 1 {
		t.Errorf("want a new long order after the close, got %d orders", len(fake.orders))
	}
}
