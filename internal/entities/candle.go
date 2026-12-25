// Package entities holds the domain types shared by every part of the
// program: candles, the account and its trades, and the agents' requests,
// reports and memory. It depends on nothing else in the module; the services
// and the adapters under clients/ all speak in these types.
package entities

import (
	"fmt"
	"time"
)

// Candle is one price bar built from mid prices.
type Candle struct {
	Time     time.Time // start of the bar
	Open     float64
	High     float64
	Low      float64
	Close    float64
	Volume   int
	Complete bool
}

var durations = map[string]time.Duration{
	"M1":  time.Minute,
	"M5":  5 * time.Minute,
	"M15": 15 * time.Minute,
	"M30": 30 * time.Minute,
	"H1":  time.Hour,
	"H2":  2 * time.Hour,
	"H4":  4 * time.Hour,
	"H8":  8 * time.Hour,
	"D":   24 * time.Hour,
}

// Duration returns the length of one bar of an OANDA granularity such as "H1".
func Duration(granularity string) (time.Duration, error) {
	d, ok := durations[granularity]
	if !ok {
		return 0, fmt.Errorf("unsupported granularity %q (use M1, M5, M15, M30, H1, H2, H4, H8 or D)", granularity)
	}
	return d, nil
}

// Completed returns only the finished bars.
func Completed(candles []Candle) []Candle {
	out := make([]Candle, 0, len(candles))
	for _, c := range candles {
		if c.Complete {
			out = append(out, c)
		}
	}
	return out
}

// CompletedBefore returns the leading bars that had already closed at cutoff.
// The candles must be in time order. It keeps the strategy from seeing a
// higher-timeframe bar that was still forming when the signal bar closed.
func CompletedBefore(candles []Candle, cutoff time.Time, barLength time.Duration) []Candle {
	n := 0
	for n < len(candles) && !candles[n].Time.Add(barLength).After(cutoff) {
		n++
	}
	return candles[:n]
}
