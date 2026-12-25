package strategies

import (
	"fmt"

	"trading_agent/internal/entities"
	"trading_agent/pkg/indicator"
)

// MeanReversion buys a stretched fall and sells a stretched rise.
//
// Entry: the close is outside the Bollinger band (Period, BandMult) and the
// RSI confirms it (below RSILow to buy, above RSIHigh to sell).
// Exit: the close is back at the middle of the band, the stop-loss at
// StopMult x ATR, or the take-profit at RewardRisk x the stop.
// It does not use the higher timeframe.
type MeanReversion struct {
	Period     int
	BandMult   float64
	RSIPeriod  int
	RSILow     float64
	RSIHigh    float64
	ATRPeriod  int
	StopMult   float64
	RewardRisk float64 // 0 means no take-profit
}

func (m MeanReversion) Name() string {
	return fmt.Sprintf("mean reversion BB %d / RSI %d", m.Period, m.RSIPeriod)
}

func (m MeanReversion) Warmup() (int, int) {
	return 10 * max(m.Period, m.RSIPeriod, m.ATRPeriod), 0
}

func (m MeanReversion) Evaluate(ltf, _ []entities.Candle) Decision {
	var d Decision
	i := len(ltf) - 1
	if i < m.Period || i <= m.RSIPeriod || i < m.ATRPeriod {
		return d
	}
	closes := indicator.Closes(ltf)
	mid, std := indicator.MeanStd(closes[i+1-m.Period:])
	rsi := indicator.RSI(closes, m.RSIPeriod)[i]
	atr := indicator.ATR(ltf, m.ATRPeriod)[i]
	c := closes[i]

	d.ExitLong = c >= mid
	d.ExitShort = c <= mid
	switch {
	case atr <= 0:
		return d
	case c < mid-m.BandMult*std && rsi < m.RSILow:
		d.Entry = Long
		d.Reason = "close below the lower band with a low RSI"
	case c > mid+m.BandMult*std && rsi > m.RSIHigh:
		d.Entry = Short
		d.Reason = "close above the upper band with a high RSI"
	}
	if d.Entry != Flat {
		d.StopDistance = atr * m.StopMult
		d.TakeProfitDistance = d.StopDistance * m.RewardRisk
	}
	return d
}

// Breakout trades a close outside the range of the last Period bars.
//
// Entry: the close breaks the highest high (or lowest low) of the previous
// Period bars, the bar before did not, and the Fast and Slow EMAs on the
// higher timeframe point the same way.
// Exit: the close breaks the range of the previous ExitPeriod bars the other
// way, the stop-loss at StopMult x ATR, or the take-profit.
type Breakout struct {
	Period     int
	ExitPeriod int
	Fast       int // higher-timeframe trend filter
	Slow       int
	ATRPeriod  int
	StopMult   float64
	RewardRisk float64 // 0 means no take-profit
}

func (b Breakout) Name() string {
	return fmt.Sprintf("breakout %d bars", b.Period)
}

func (b Breakout) Warmup() (int, int) {
	return 10 * max(b.Period, b.ATRPeriod), 5 * b.Slow
}

func (b Breakout) Evaluate(ltf, htf []entities.Candle) Decision {
	var d Decision
	i := len(ltf) - 1
	if i < b.Period+1 || i < b.ExitPeriod || i < b.ATRPeriod || len(htf) < b.Slow {
		return d
	}
	c, prev := ltf[i].Close, ltf[i-1].Close
	high, low := indicator.Range(ltf[i-b.Period : i])
	prevHigh, prevLow := indicator.Range(ltf[i-1-b.Period : i-1])
	exitHigh, exitLow := indicator.Range(ltf[i-b.ExitPeriod : i])
	atr := indicator.ATR(ltf, b.ATRPeriod)[i]

	d.ExitLong = c < exitLow
	d.ExitShort = c > exitHigh

	hc := indicator.Closes(htf)
	j := len(htf) - 1
	htfFast := indicator.EMA(hc, b.Fast)[j]
	htfSlow := indicator.EMA(hc, b.Slow)[j]

	switch {
	case atr <= 0:
		return d
	case c > high && prev <= prevHigh && htfFast > htfSlow:
		d.Entry = Long
		d.Reason = "close above the recent range, higher timeframe trend is up"
	case c < low && prev >= prevLow && htfFast < htfSlow:
		d.Entry = Short
		d.Reason = "close below the recent range, higher timeframe trend is down"
	}
	if d.Entry != Flat {
		d.StopDistance = atr * b.StopMult
		d.TakeProfitDistance = d.StopDistance * b.RewardRisk
	}
	return d
}
