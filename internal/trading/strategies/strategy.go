// Package strategies turns candles into trade decisions. The live bot and the
// backtester call the same code, so a backtest exercises the live logic.
package strategies

import (
	"fmt"

	"trading_agent/internal/entities"
	"trading_agent/pkg/indicator"
)

// Side is a trade direction.
type Side int

const (
	Short Side = -1
	Flat  Side = 0
	Long  Side = 1
)

func (s Side) String() string {
	switch s {
	case Long:
		return "long"
	case Short:
		return "short"
	}
	return "flat"
}

// Decision is what a strategy wants to do after the latest closed bar.
type Decision struct {
	Entry              Side    // open a trade in this direction, or Flat
	ExitLong           bool    // close an open long trade
	ExitShort          bool    // close an open short trade
	StopDistance       float64 // stop-loss distance from entry, in price units
	TakeProfitDistance float64 // take-profit distance from entry, 0 for none
	Reason             string
}

// Strategy decides on the last bar of ltf. Both slices hold closed bars only,
// oldest first. htf is the higher timeframe used as a trend filter.
type Strategy interface {
	Name() string
	// Warmup is how many bars of each timeframe Evaluate needs.
	Warmup() (ltf, htf int)
	Evaluate(ltf, htf []entities.Candle) Decision
}

// Trend is an EMA crossover strategy.
//
// Entry: the fast EMA crosses the slow EMA on the signal timeframe, and the
// same two EMAs on the higher timeframe point the same way.
// Exit: stop-loss at StopMult x ATR, take-profit at RewardRisk x the stop, or
// the fast EMA is back on the wrong side of the slow EMA.
type Trend struct {
	Fast       int
	Slow       int
	ATRPeriod  int
	StopMult   float64
	RewardRisk float64 // 0 means no take-profit
}

func (t Trend) Name() string {
	return fmt.Sprintf("trend EMA %d/%d", t.Fast, t.Slow)
}

func (t Trend) Warmup() (int, int) {
	// Five times the slow period lets the EMA settle so that live and
	// backtest values agree.
	n := 5 * t.Slow
	return n, n
}

func (t Trend) Evaluate(ltf, htf []entities.Candle) Decision {
	var d Decision
	i := len(ltf) - 1
	if i < t.Slow || i < t.ATRPeriod || len(htf) < t.Slow {
		return d
	}
	closes := indicator.Closes(ltf)
	fast := indicator.EMA(closes, t.Fast)
	slow := indicator.EMA(closes, t.Slow)
	atr := indicator.ATR(ltf, t.ATRPeriod)[i]

	d.ExitLong = fast[i] < slow[i]
	d.ExitShort = fast[i] > slow[i]

	hc := indicator.Closes(htf)
	j := len(htf) - 1
	htfFast := indicator.EMA(hc, t.Fast)[j]
	htfSlow := indicator.EMA(hc, t.Slow)[j]

	crossUp := fast[i-1] <= slow[i-1] && fast[i] > slow[i]
	crossDown := fast[i-1] >= slow[i-1] && fast[i] < slow[i]

	switch {
	case atr <= 0:
		return d
	case crossUp && htfFast > htfSlow:
		d.Entry = Long
		d.Reason = "fast EMA crossed above slow EMA, higher timeframe trend is up"
	case crossDown && htfFast < htfSlow:
		d.Entry = Short
		d.Reason = "fast EMA crossed below slow EMA, higher timeframe trend is down"
	}
	if d.Entry != Flat {
		d.StopDistance = atr * t.StopMult
		d.TakeProfitDistance = d.StopDistance * t.RewardRisk
	}
	return d
}
