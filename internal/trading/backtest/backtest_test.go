package backtest

import (
	"math"
	"testing"
	"time"

	"trading_agent/internal/entities"
	"trading_agent/internal/trading/strategies"
)

// scripted enters long after the bar with index enterAt and never exits.
type scripted struct {
	enterAt int
	stop    float64
	target  float64
}

func (scripted) Name() string       { return "scripted" }
func (scripted) Warmup() (int, int) { return 1000, 1000 }
func (s scripted) Evaluate(ltf, _ []entities.Candle) strategies.Decision {
	if len(ltf)-1 == s.enterAt {
		return strategies.Decision{Entry: strategies.Long, StopDistance: s.stop, TakeProfitDistance: s.target}
	}
	return strategies.Decision{}
}

func bars(ohlc ...[4]float64) []entities.Candle {
	start := time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC)
	out := make([]entities.Candle, len(ohlc))
	for i, b := range ohlc {
		out[i] = entities.Candle{Time: start.Add(time.Duration(i) * time.Hour), Open: b[0], High: b[1], Low: b[2], Close: b[3], Complete: true}
	}
	return out
}

func run(ltf []entities.Candle, spread float64) Result {
	return Run(ltf, nil, Params{
		Strategy: scripted{enterAt: 0, stop: 0.0050, target: 0.0100}, LTFDuration: time.Hour, HTFDuration: 4 * time.Hour,
		StartBalance: 10000, RiskFraction: 0.02, Spread: spread,
	})
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-6 }

func TestTakeProfit(t *testing.T) {
	// Signal on bar 0, fill at the open of bar 1 (1.1000), target 1.1100 hit on bar 2.
	res := run(bars(
		[4]float64{1.0990, 1.1000, 1.0980, 1.1000},
		[4]float64{1.1000, 1.1040, 1.0990, 1.1030},
		[4]float64{1.1030, 1.1120, 1.1020, 1.1110},
	), 0)
	if len(res.Trades) != 1 {
		t.Fatalf("want 1 trade, got %d", len(res.Trades))
	}
	tr := res.Trades[0]
	if !near(tr.Entry, 1.1000) || !near(tr.Exit, 1.1100) || !near(tr.R, 2) || tr.ExitReason != "take-profit" {
		t.Errorf("unexpected trade: %+v", tr)
	}
	if !near(res.FinalBalance, 10400) {
		t.Errorf("final balance %v, want 10400 (2R on 2%% risk)", res.FinalBalance)
	}
}

func TestStopLossWinsWhenBothLevelsAreTouched(t *testing.T) {
	res := run(bars(
		[4]float64{1.0990, 1.1000, 1.0980, 1.1000},
		[4]float64{1.1000, 1.1150, 1.0940, 1.1100}, // touches target and stop
	), 0)
	tr := res.Trades[0]
	if tr.ExitReason != "stop-loss" || !near(tr.R, -1) || !near(res.FinalBalance, 9800) {
		t.Errorf("unexpected trade: %+v, balance %v", tr, res.FinalBalance)
	}
	if !near(res.MaxDrawdown, 0.02) {
		t.Errorf("max drawdown %v, want 0.02", res.MaxDrawdown)
	}
}

func TestGapThroughStopFillsAtOpen(t *testing.T) {
	res := run(bars(
		[4]float64{1.0990, 1.1000, 1.0980, 1.1000},
		[4]float64{1.1000, 1.1010, 1.0990, 1.1000},
		[4]float64{1.0900, 1.0910, 1.0890, 1.0900}, // opens 100 pips lower, stop was 1.0950
	), 0)
	if tr := res.Trades[0]; !near(tr.Exit, 1.0900) || !near(tr.R, -2) {
		t.Errorf("unexpected trade: %+v", tr)
	}
}

func TestSpreadIsCharged(t *testing.T) {
	res := run(bars(
		[4]float64{1.0990, 1.1000, 1.0980, 1.1000},
		[4]float64{1.1000, 1.1120, 1.0990, 1.1110},
	), 0.0002)
	// 100 pips gained minus 2 pips spread over a 50 pip stop.
	if tr := res.Trades[0]; !near(tr.R, 1.96) {
		t.Errorf("R = %v, want 1.96", tr.R)
	}
}

func TestOpenTradeIsClosedAtEndOfData(t *testing.T) {
	res := run(bars(
		[4]float64{1.0990, 1.1000, 1.0980, 1.1000},
		[4]float64{1.1000, 1.1030, 1.0990, 1.1025},
	), 0)
	if tr := res.Trades[0]; tr.ExitReason != "end of data" || !near(tr.R, 0.5) {
		t.Errorf("unexpected trade: %+v", tr)
	}
}
