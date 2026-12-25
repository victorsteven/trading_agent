package main

import (
	"context"
	"flag"
	"fmt"
	"math"
	"os"
	"sort"
	"text/tabwriter"
	"time"

	"trading_agent/internal/entities"
	"trading_agent/internal/trading/backtest"
	"trading_agent/internal/trading/strategies"
)

// variant is one strategy setup to compare.
type variant struct {
	name  string
	ltf   string // signal timeframe
	htf   string // trend timeframe
	strat strategies.Strategy
}

// variants is a fixed list, chosen before looking at any result. It is small
// on purpose: the more setups are tried, the more likely one looks good by
// luck.
func variants() []variant {
	trend := func(rr float64) strategies.Strategy {
		return strategies.Trend{Fast: 20, Slow: 50, ATRPeriod: 14, StopMult: 2, RewardRisk: rr}
	}
	breakout := func(rr float64) strategies.Strategy {
		return strategies.Breakout{Period: 20, ExitPeriod: 10, Fast: 20, Slow: 50, ATRPeriod: 14, StopMult: 2, RewardRisk: rr}
	}
	meanRev := func(rr float64) strategies.Strategy {
		return strategies.MeanReversion{Period: 20, BandMult: 2, RSIPeriod: 14, RSILow: 30, RSIHigh: 70, ATRPeriod: 14, StopMult: 2, RewardRisk: rr}
	}
	return []variant{
		{"1 trend H1, filter H4, target 2R (current)", "H1", "H4", trend(2)},
		{"2 trend H1, filter D, target 2R", "H1", "D", trend(2)},
		{"3 trend H1, filter H4, no target", "H1", "H4", trend(0)},
		{"4 trend H4, filter D, target 2R", "H4", "D", trend(2)},
		{"5 trend H4, filter D, no target", "H4", "D", trend(0)},
		{"6 breakout H1, filter H4, target 2R", "H1", "H4", breakout(2)},
		{"7 breakout H1, filter H4, no target", "H1", "H4", breakout(0)},
		{"8 breakout H4, filter D, no target", "H4", "D", breakout(0)},
		{"9 mean reversion H1, exit at mid band", "H1", "H4", meanRev(0)},
		{"10 mean reversion H4, exit at mid band", "H4", "D", meanRev(0)},
	}
}

// stats summarizes trades in R, the multiple of the amount risked per trade.
// R does not depend on the account size or on compounding.
type stats struct {
	n     int
	wins  int
	total float64
	gain  float64
	loss  float64
	maxDD float64 // largest fall of the running total, in R
}

func summarize(trades []backtest.Trade) stats {
	sort.Slice(trades, func(i, j int) bool { return trades[i].ExitTime.Before(trades[j].ExitTime) })
	var s stats
	peak := 0.0
	for _, t := range trades {
		s.n++
		s.total += t.R
		if t.R > 0 {
			s.wins++
			s.gain += t.R
		} else {
			s.loss -= t.R
		}
		peak = math.Max(peak, s.total)
		s.maxDD = math.Max(s.maxDD, peak-s.total)
	}
	return s
}

func (s stats) cells() string {
	if s.n == 0 {
		return "0\t-\t-\t-\t-\t-"
	}
	pf := "inf"
	if s.loss > 0 {
		pf = fmt.Sprintf("%.2f", s.gain/s.loss)
	}
	return fmt.Sprintf("%d\t%.0f%%\t%s\t%+.1f\t%+.2f\t%.1f",
		s.n, 100*float64(s.wins)/float64(s.n), pf, s.total, s.total/float64(s.n), s.maxDD)
}

func compareCmd(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("compare", flag.ExitOnError)
	days := fs.Int("days", 730, "days of history")
	testShare := fs.Float64("test-share", 0.3, "share of the history, at the end, kept as the check period")
	spreadPips := fs.Float64("spread", 1.5, "bid-ask spread in pips, paid on every trade")
	fs.Parse(args)

	cfg, api, accountID, err := connect(ctx)
	if err != nil {
		return err
	}
	specs, err := api.Instruments(ctx, accountID, cfg.Instruments)
	if err != nil {
		return err
	}
	to := time.Now().UTC()
	from := to.AddDate(0, 0, -*days)
	split := to.Add(-time.Duration(float64(to.Sub(from)) * *testShare))
	// Earlier bars so that the trend filter is ready on the first day.
	warmFrom := map[string]time.Time{
		"H1": from,
		"H4": from.AddDate(0, 0, -70),
		"D":  from.AddDate(0, 0, -400),
	}

	type key struct{ inst, gran string }
	data := map[key][]entities.Candle{}
	for _, inst := range cfg.Instruments {
		if _, ok := specs[inst]; !ok {
			return fmt.Errorf("instrument %s is not available on account %s", inst, accountID)
		}
		for gran, start := range warmFrom {
			if data[key{inst, gran}], err = api.History(ctx, inst, gran, start, to); err != nil {
				return fmt.Errorf("%s %s history: %w", inst, gran, err)
			}
		}
	}

	fmt.Printf("History %s to %s. Tune period: before %s. Check period: after.\n",
		from.Format(time.DateOnly), to.Format(time.DateOnly), split.Format(time.DateOnly))
	fmt.Printf("Instruments %v pooled, spread %.1f pips. R = result as a multiple of the amount risked per trade.\n\n", cfg.Instruments, *spreadPips)

	header := "Trades\tWin\tPF\tTotal R\tAvg R\tMax DD R"
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintf(w, "Variant\t| TUNE: %s\t| CHECK: %s\t\n", header, header)
	perPair := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprint(perPair, "Variant")
	for _, inst := range cfg.Instruments {
		fmt.Fprintf(perPair, "\t%s tune / check", inst)
	}
	fmt.Fprintln(perPair)

	for _, v := range variants() {
		ltfDur, _ := entities.Duration(v.ltf)
		htfDur, _ := entities.Duration(v.htf)
		var tune, check []backtest.Trade
		fmt.Fprint(perPair, v.name)
		for _, inst := range cfg.Instruments {
			ltf := data[key{inst, v.ltf}]
			for len(ltf) > 0 && ltf[0].Time.Before(from) {
				ltf = ltf[1:]
			}
			res := backtest.Run(ltf, data[key{inst, v.htf}], backtest.Params{
				Strategy: v.strat, LTFDuration: ltfDur, HTFDuration: htfDur,
				StartBalance: 10000, RiskFraction: 0.01,
				Spread: *spreadPips * math.Pow(10, float64(specs[inst].PipLocation)),
			})
			var a, b []backtest.Trade
			for _, t := range res.Trades {
				if t.EntryTime.Before(split) {
					a = append(a, t)
				} else {
					b = append(b, t)
				}
			}
			fmt.Fprintf(perPair, "\t%+.1f / %+.1f", summarize(a).total, summarize(b).total)
			tune, check = append(tune, a...), append(check, b...)
		}
		fmt.Fprintln(perPair)
		fmt.Fprintf(w, "%s\t| %s\t| %s\t\n", v.name, summarize(tune).cells(), summarize(check).cells())
	}
	w.Flush()
	fmt.Println("\nTotal R per instrument:")
	perPair.Flush()
	return nil
}
