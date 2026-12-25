package risk

import (
	"path/filepath"
	"testing"
	"time"
)

func TestSize(t *testing.T) {
	base := SizeInput{NAV: 10000, RiskFraction: 0.02, StopDistance: 0.0050, QuoteToHome: 1, MinUnits: 1}

	// 200 risked over a 50 pip stop on a USD-quoted pair: 40,000 units.
	if got, err := Size(base); err != nil || got != 40000 {
		t.Errorf("USD quote: got %v, %v; want 40000", got, err)
	}

	// USD_JPY at 150: one yen is 1/150 USD, stop 0.75 yen.
	jpy := base
	jpy.StopDistance, jpy.QuoteToHome = 0.75, 1.0/150
	if got, err := Size(jpy); err != nil || got != 40000 {
		t.Errorf("JPY quote: got %v, %v; want 40000", got, err)
	}

	// Margin cap: 2% margin at price 1.10 with 500 free margin.
	// Half of 500 is 250, and 250 / (1.10 x 0.02) = 11363.6 units.
	capped := base
	capped.Price, capped.MarginRate, capped.MarginAvailable = 1.10, 0.02, 500
	if got, err := Size(capped); err != nil || got != 11363 {
		t.Errorf("margin cap: got %v, %v; want 11363", got, err)
	}

	tiny := base
	tiny.NAV = 0.1
	if _, err := Size(tiny); err == nil {
		t.Error("want an error when the size is below the minimum")
	}
	bad := base
	bad.StopDistance = 0
	if _, err := Size(bad); err == nil {
		t.Error("want an error for a zero stop distance")
	}
}

func TestDailyGuard(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	day := time.Date(2026, 3, 2, 8, 0, 0, 0, time.UTC)
	g := &DailyGuard{Limit: 0.05, Path: path}

	if ok, start, err := g.Allow(day, 10000); err != nil || !ok || start != 10000 {
		t.Fatalf("first call: ok=%v start=%v err=%v", ok, start, err)
	}
	if ok, _, _ := g.Allow(day.Add(time.Hour), 9600); !ok {
		t.Error("a 4% loss must not stop trading")
	}
	if ok, _, _ := g.Allow(day.Add(2*time.Hour), 9500); ok {
		t.Error("a 5% loss must stop trading")
	}

	// A restart keeps the start value of the day.
	restarted := &DailyGuard{Limit: 0.05, Path: path}
	if ok, start, err := restarted.Allow(day.Add(3*time.Hour), 9500); err != nil || ok || start != 10000 {
		t.Errorf("after restart: ok=%v start=%v err=%v; want blocked with start 10000", ok, start, err)
	}

	// The next UTC day starts fresh.
	if ok, start, _ := restarted.Allow(day.Add(24*time.Hour), 9500); !ok || start != 9500 {
		t.Errorf("next day: ok=%v start=%v; want allowed with start 9500", ok, start)
	}
}
