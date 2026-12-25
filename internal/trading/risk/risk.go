// Package risk sizes positions and enforces the daily loss limit.
package risk

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"time"
)

// SizeInput is everything needed to size one trade.
type SizeInput struct {
	NAV             float64 // account value in the home currency
	RiskFraction    float64 // share of NAV lost if the stop is hit, e.g. 0.02
	StopDistance    float64 // stop distance in price units
	QuoteToHome     float64 // home-currency value of one unit of the quote currency
	Price           float64 // current price, for the margin check
	MarginRate      float64 // e.g. 0.02 for 50:1
	MarginAvailable float64 // in the home currency
	UnitsPrecision  int     // decimal places allowed in the unit count
	MinUnits        float64 // smallest order the broker accepts
}

// marginUse is the largest share of the free margin one trade may take.
const marginUse = 0.5

// Size returns the number of units so that a stop-loss hit costs
// NAV x RiskFraction. The result is rounded down and capped so that the trade
// uses at most half of the free margin.
func Size(in SizeInput) (float64, error) {
	if in.NAV <= 0 || in.RiskFraction <= 0 || in.StopDistance <= 0 || in.QuoteToHome <= 0 {
		return 0, errors.New("size: NAV, risk, stop distance and conversion rate must be positive")
	}
	units := in.NAV * in.RiskFraction / (in.StopDistance * in.QuoteToHome)
	if in.MarginRate > 0 && in.Price > 0 {
		marginPerUnit := in.Price * in.QuoteToHome * in.MarginRate
		units = math.Min(units, in.MarginAvailable*marginUse/marginPerUnit)
	}
	scale := math.Pow(10, float64(in.UnitsPrecision))
	units = math.Floor(units*scale) / scale
	if units <= 0 || units < in.MinUnits {
		return 0, fmt.Errorf("size: %.4f units is below the minimum of %.4f", units, in.MinUnits)
	}
	return units, nil
}

// DailyGuard blocks new trades after the account lost more than Limit of the
// value it had at the start of the UTC day. The start value is kept in a file
// so that a restart does not reset the limit.
type DailyGuard struct {
	Limit float64 // e.g. 0.05
	Path  string  // state file, empty to keep the state in memory only

	loaded bool
	state  guardState
}

type guardState struct {
	Date     string  `json:"date"`
	StartNAV float64 `json:"start_nav"`
}

// Allow reports whether new trades are allowed, and the NAV at the start of
// the day.
func (g *DailyGuard) Allow(now time.Time, nav float64) (bool, float64, error) {
	if !g.loaded {
		g.loaded = true
		if g.Path != "" {
			data, err := os.ReadFile(g.Path)
			if err == nil {
				err = json.Unmarshal(data, &g.state)
			}
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return false, 0, fmt.Errorf("read daily state: %w", err)
			}
		}
	}
	today := now.UTC().Format(time.DateOnly)
	if g.state.Date != today || g.state.StartNAV <= 0 {
		g.state = guardState{Date: today, StartNAV: nav}
		if g.Path != "" {
			data, _ := json.Marshal(g.state)
			if err := os.WriteFile(g.Path, data, 0o600); err != nil {
				return false, 0, fmt.Errorf("write daily state: %w", err)
			}
		}
	}
	return nav > g.state.StartNAV*(1-g.Limit), g.state.StartNAV, nil
}
