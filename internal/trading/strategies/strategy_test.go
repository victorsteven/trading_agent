package strategies

import (
	"math"
	"testing"
	"time"

	"trading_agent/internal/entities"
)

// series builds hourly candles from close prices.
func series(closes []float64) []entities.Candle {
	start := time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC)
	out := make([]entities.Candle, len(closes))
	for i, c := range closes {
		open := c
		if i > 0 {
			open = closes[i-1]
		}
		out[i] = entities.Candle{
			Time: start.Add(time.Duration(i) * time.Hour), Open: open, Close: c,
			High: math.Max(open, c) + 0.0005, Low: math.Min(open, c) - 0.0005, Complete: true,
		}
	}
	return out
}

func ramp(from, step float64, n int) []float64 {
	out := make([]float64, n)
	for i := range out {
		out[i] = from + step*float64(i)
	}
	return out
}

var trend = Trend{Fast: 5, Slow: 15, ATRPeriod: 14, StopMult: 2, RewardRisk: 2}

// entries evaluates every prefix of ltf and returns the entries by bar index.
func entries(ltf, htf []entities.Candle) map[int]Decision {
	out := map[int]Decision{}
	for i := 1; i <= len(ltf); i++ {
		if d := trend.Evaluate(ltf[:i], htf); d.Entry != Flat {
			out[i-1] = d
		}
	}
	return out
}

func TestTrendEntersLongOnCrossWithTheTrend(t *testing.T) {
	// Price falls, then rises: one upward cross.
	ltf := series(append(ramp(1.2000, -0.0010, 40), ramp(1.1610, 0.0010, 40)...))
	up := series(ramp(1.0000, 0.0020, 60))
	down := series(ramp(1.3000, -0.0020, 60))

	got := entries(ltf, up)
	if len(got) != 1 {
		t.Fatalf("want exactly one entry with the trend, got %d", len(got))
	}
	for i, d := range got {
		if d.Entry != Long {
			t.Errorf("bar %d: want long, got %s", i, d.Entry)
		}
		if i < 40 {
			t.Errorf("entry at bar %d, before price turned up", i)
		}
		if d.StopDistance <= 0 || math.Abs(d.TakeProfitDistance-2*d.StopDistance) > 1e-12 {
			t.Errorf("bad distances: stop %v, target %v", d.StopDistance, d.TakeProfitDistance)
		}
	}
	if got := entries(ltf, down); len(got) != 0 {
		t.Errorf("want no long entry against a falling higher timeframe, got %d", len(got))
	}
}

func TestTrendExitFlagsFollowTheEMAs(t *testing.T) {
	htf := series(ramp(1.0000, 0.0020, 60))
	rising := trend.Evaluate(series(ramp(1.1000, 0.0010, 60)), htf)
	if rising.ExitLong || !rising.ExitShort {
		t.Errorf("rising market: want ExitShort only, got %+v", rising)
	}
	falling := trend.Evaluate(series(ramp(1.2000, -0.0010, 60)), htf)
	if !falling.ExitLong || falling.ExitShort {
		t.Errorf("falling market: want ExitLong only, got %+v", falling)
	}
}

func TestTrendNeedsEnoughData(t *testing.T) {
	d := trend.Evaluate(series(ramp(1.1, 0.001, 10)), series(ramp(1.1, 0.001, 10)))
	if d != (Decision{}) {
		t.Errorf("want an empty decision with too little data, got %+v", d)
	}
}
