package bdd

import (
	"fmt"
	"math"
	"time"

	"trading_agent/internal/entities"
	"trading_agent/internal/trading/strategies"
	"trading_agent/pkg/indicator"
)

// The checks in this file look at the price history the way a person would
// read a chart, to confirm that the bot acted at the moment the scenario
// names. n is always a number of closed hourly bars: the bot that acted after
// n bars saw the bars [0, n).

// theTrade returns the trade opened last in the scenario, open or closed.
func (w *world) theTrade() (entities.Trade, error) {
	if w.market.lastID == "" {
		return entities.Trade{}, fmt.Errorf("no trade was opened")
	}
	t, _ := w.market.trade(w.market.lastID)
	return t, nil
}

// higherTimeframe returns the four-hour bars that had closed after n hourly
// bars.
func (w *world) higherTimeframe(instrument string, n int) []entities.Candle {
	hourly := w.market.bars[instrument][:n]
	length, _ := entities.Duration(w.cfg.TrendGranularity)
	cutoff := hourly[n-1].Time.Add(time.Hour)
	var out []entities.Candle
	for _, b := range hourly {
		start := b.Time.Truncate(length)
		if k := len(out); k > 0 && out[k-1].Time.Equal(start) {
			out[k-1].High, out[k-1].Low, out[k-1].Close = math.Max(out[k-1].High, b.High), math.Min(out[k-1].Low, b.Low), b.Close
			continue
		}
		b.Time = start
		out = append(out, b)
	}
	return entities.CompletedBefore(out, cutoff, length)
}

// averages returns the fast and the slow average of the closes after n bars,
// and the same one bar earlier.
func (w *world) averages(bars []entities.Candle) (fast, slow, fastBefore, slowBefore float64) {
	closes := indicator.Closes(bars)
	f, s := indicator.EMA(closes, w.cfg.FastEMA), indicator.EMA(closes, w.cfg.SlowEMA)
	i := len(bars) - 1
	return f[i], s[i], f[i-1], s[i-1]
}

func (w *world) crossed(instrument string, n int, up bool) bool {
	fast, slow, fastBefore, slowBefore := w.averages(w.market.bars[instrument][:n])
	if up {
		return fastBefore <= slowBefore && fast > slow
	}
	return fastBefore >= slowBefore && fast < slow
}

// trendUp reports whether the higher timeframe trend pointed up after n
// hourly bars.
func (w *world) trendUp(instrument string, n int) bool {
	fast, slow, _, _ := w.averages(w.higherTimeframe(instrument, n))
	return fast > slow
}

// band returns the middle of the Bollinger band, its lower and upper edge and
// the RSI after n bars.
func (w *world) band(instrument string, n int) (mid, lower, upper, rsi float64) {
	closes := indicator.Closes(w.market.bars[instrument][:n])
	mid, std := indicator.MeanStd(closes[n-w.cfg.ChannelPeriod:])
	return mid, mid - w.cfg.BandMult*std, mid + w.cfg.BandMult*std, indicator.RSI(closes, w.cfg.RSIPeriod)[n-1]
}

// rangeBefore returns the highest high and the lowest low of the given number
// of bars before the last of n bars.
func (w *world) rangeBefore(instrument string, n, hours int) (high, low float64) {
	return indicator.Range(w.market.bars[instrument][n-1-hours : n-1])
}

// decision returns what the strategy decided after n bars.
func (w *world) decision(instrument string, n int) (strategies.Decision, error) {
	strat, err := w.strategy()
	if err != nil {
		return strategies.Decision{}, err
	}
	return strat.Evaluate(w.market.bars[instrument][:n], w.higherTimeframe(instrument, n)), nil
}

// watched calls check for every number of bars the bot acted on, and reports
// whether check held at least once and whether it held every time.
func (w *world) watched(check func(instrument string, n int) bool) (once, always bool) {
	instrument := w.cfg.Instruments[0]
	always = true
	for n := w.watchStart + 1; n <= len(w.market.bars[instrument]); n++ {
		if check(instrument, n) {
			once = true
		} else {
			always = false
		}
	}
	return once, always
}

func near(got, want, tolerance float64) bool { return math.Abs(got-want) <= tolerance }

// stopCost is what a stop-loss hit costs, in the account currency.
func stopCost(t entities.Trade) float64 { return math.Abs(t.Price-t.StopLoss) * math.Abs(t.Units) }

// indicatorATR is the average true range after the last of the bars.
func indicatorATR(bars []entities.Candle, period int) float64 {
	return indicator.ATR(bars, period)[len(bars)-1]
}
