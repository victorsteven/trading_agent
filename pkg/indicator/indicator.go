// Package indicator implements the technical indicators the strategies use.
package indicator

import (
	"math"

	"trading_agent/internal/entities"
)

// EMA returns the exponential moving average of values. The result has the
// same length as values. Entries before index period-1 are NaN. The first
// value is seeded with a simple average.
func EMA(values []float64, period int) []float64 {
	out := make([]float64, len(values))
	for i := range out {
		out[i] = math.NaN()
	}
	if period <= 0 || len(values) < period {
		return out
	}
	sum := 0.0
	for _, v := range values[:period] {
		sum += v
	}
	out[period-1] = sum / float64(period)
	k := 2.0 / float64(period+1)
	for i := period; i < len(values); i++ {
		out[i] = values[i]*k + out[i-1]*(1-k)
	}
	return out
}

// ATR returns the average true range with Wilder smoothing. Entries before
// index period-1 are NaN.
func ATR(candles []entities.Candle, period int) []float64 {
	out := make([]float64, len(candles))
	for i := range out {
		out[i] = math.NaN()
	}
	if period <= 0 || len(candles) < period {
		return out
	}
	tr := make([]float64, len(candles))
	for i, c := range candles {
		tr[i] = c.High - c.Low
		if i > 0 {
			prev := candles[i-1].Close
			tr[i] = math.Max(tr[i], math.Max(math.Abs(c.High-prev), math.Abs(c.Low-prev)))
		}
	}
	sum := 0.0
	for _, v := range tr[:period] {
		sum += v
	}
	out[period-1] = sum / float64(period)
	for i := period; i < len(candles); i++ {
		out[i] = (out[i-1]*float64(period-1) + tr[i]) / float64(period)
	}
	return out
}

// Closes returns the close price of every candle.
func Closes(candles []entities.Candle) []float64 {
	out := make([]float64, len(candles))
	for i, c := range candles {
		out[i] = c.Close
	}
	return out
}

// RSI returns the relative strength index with Wilder smoothing. Entries
// before index period are NaN.
func RSI(values []float64, period int) []float64 {
	out := make([]float64, len(values))
	for i := range out {
		out[i] = math.NaN()
	}
	if period <= 0 || len(values) <= period {
		return out
	}
	gain, loss := 0.0, 0.0
	rsi := func() float64 {
		if loss == 0 {
			return 100
		}
		return 100 - 100/(1+gain/loss)
	}
	for i := 1; i <= period; i++ {
		ch := values[i] - values[i-1]
		gain += math.Max(ch, 0) / float64(period)
		loss += math.Max(-ch, 0) / float64(period)
	}
	out[period] = rsi()
	for i := period + 1; i < len(values); i++ {
		ch := values[i] - values[i-1]
		gain = (gain*float64(period-1) + math.Max(ch, 0)) / float64(period)
		loss = (loss*float64(period-1) + math.Max(-ch, 0)) / float64(period)
		out[i] = rsi()
	}
	return out
}

// MeanStd returns the mean and the standard deviation of values.
func MeanStd(values []float64) (mean, std float64) {
	if len(values) == 0 {
		return 0, 0
	}
	for _, v := range values {
		mean += v
	}
	mean /= float64(len(values))
	for _, v := range values {
		std += (v - mean) * (v - mean)
	}
	return mean, math.Sqrt(std / float64(len(values)))
}

// Range returns the highest high and the lowest low of the candles.
func Range(candles []entities.Candle) (high, low float64) {
	high, low = math.Inf(-1), math.Inf(1)
	for _, c := range candles {
		high = math.Max(high, c.High)
		low = math.Min(low, c.Low)
	}
	return high, low
}
