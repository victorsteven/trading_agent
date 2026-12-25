// Package backtest replays history through a strategy.
package backtest

import (
	"math"
	"time"

	"trading_agent/internal/entities"
	"trading_agent/internal/trading/strategies"
)

// Params configures one backtest run.
type Params struct {
	Strategy       strategies.Strategy
	LTFDuration    time.Duration // bar length of the signal timeframe
	HTFDuration    time.Duration // bar length of the trend timeframe
	StartBalance   float64
	RiskFraction   float64 // share of the balance risked per trade
	DailyLossLimit float64 // 0 turns the limit off
	Spread         float64 // full bid-ask spread in price units, paid once per trade
}

// Trade is one simulated trade.
type Trade struct {
	Side       strategies.Side
	EntryTime  time.Time
	ExitTime   time.Time
	Entry      float64
	Exit       float64
	R          float64 // result in multiples of the risked amount, after spread
	PnL        float64 // result in account currency
	ExitReason string
}

// Result is the outcome of a backtest.
type Result struct {
	Trades       []Trade
	StartBalance float64
	FinalBalance float64
	MaxDrawdown  float64 // largest peak-to-valley fall of the balance, as a fraction
	Wins         int
	GrossProfit  float64
	GrossLoss    float64 // positive number
}

// WinRate is the share of trades that made money.
func (r Result) WinRate() float64 {
	if len(r.Trades) == 0 {
		return 0
	}
	return float64(r.Wins) / float64(len(r.Trades))
}

// ProfitFactor is gross profit divided by gross loss.
func (r Result) ProfitFactor() float64 {
	if r.GrossLoss == 0 {
		return math.Inf(1)
	}
	return r.GrossProfit / r.GrossLoss
}

// Return is the total return as a fraction of the start balance.
func (r Result) Return() float64 {
	return r.FinalBalance/r.StartBalance - 1
}

// AvgR is the mean result per trade in multiples of the risked amount.
func (r Result) AvgR() float64 {
	if len(r.Trades) == 0 {
		return 0
	}
	sum := 0.0
	for _, t := range r.Trades {
		sum += t.R
	}
	return sum / float64(len(r.Trades))
}

type position struct {
	side     strategies.Side
	entry    float64
	stop     float64
	target   float64 // 0 for none
	stopDist float64
	risked   float64
	time     time.Time
}

// Run replays ltf bar by bar. The strategy decides on the close of a bar and
// the order fills at the open of the next bar, as in live trading. When a bar
// touches both the stop-loss and the take-profit, the stop-loss counts: the
// result is never better than what could have happened.
func Run(ltf, htf []entities.Candle, p Params) Result {
	res := Result{StartBalance: p.StartBalance, FinalBalance: p.StartBalance}
	ltfWarm, htfWarm := p.Strategy.Warmup()
	balance, peak := p.StartBalance, p.StartBalance
	var pos *position
	var pending strategies.Decision
	pendingExit := false
	day, dayStart := "", balance
	htfN := 0

	closePos := func(price float64, at time.Time, reason string) {
		dir := float64(pos.side)
		r := (dir*(price-pos.entry) - p.Spread) / pos.stopDist
		pnl := r * pos.risked
		balance += pnl
		res.Trades = append(res.Trades, Trade{
			Side: pos.side, EntryTime: pos.time, ExitTime: at, Entry: pos.entry, Exit: price,
			R: r, PnL: pnl, ExitReason: reason,
		})
		if pnl > 0 {
			res.Wins++
			res.GrossProfit += pnl
		} else {
			res.GrossLoss -= pnl
		}
		peak = math.Max(peak, balance)
		res.MaxDrawdown = math.Max(res.MaxDrawdown, 1-balance/peak)
		pos = nil
	}

	for i, bar := range ltf {
		if d := bar.Time.UTC().Format(time.DateOnly); d != day {
			day, dayStart = d, balance
		}

		// Orders decided on the previous close fill at this open.
		if pos != nil && pendingExit {
			closePos(bar.Open, bar.Time, "exit signal")
		}
		pendingExit = false
		lossLimitHit := p.DailyLossLimit > 0 && balance <= dayStart*(1-p.DailyLossLimit)
		if pos == nil && pending.Entry != strategies.Flat && !lossLimitHit && balance > 0 {
			dir := float64(pending.Entry)
			pos = &position{
				side: pending.Entry, entry: bar.Open, stopDist: pending.StopDistance,
				stop: bar.Open - dir*pending.StopDistance, risked: balance * p.RiskFraction, time: bar.Time,
			}
			if pending.TakeProfitDistance > 0 {
				pos.target = bar.Open + dir*pending.TakeProfitDistance
			}
		}
		pending = strategies.Decision{}

		// Stop-loss and take-profit inside this bar. A gap through the level
		// fills at the open.
		if pos != nil {
			switch {
			case pos.side == strategies.Long && bar.Low <= pos.stop:
				closePos(math.Min(pos.stop, bar.Open), bar.Time, "stop-loss")
			case pos.side == strategies.Short && bar.High >= pos.stop:
				closePos(math.Max(pos.stop, bar.Open), bar.Time, "stop-loss")
			case pos.side == strategies.Long && pos.target > 0 && bar.High >= pos.target:
				closePos(math.Max(pos.target, bar.Open), bar.Time, "take-profit")
			case pos.side == strategies.Short && pos.target > 0 && bar.Low <= pos.target:
				closePos(math.Min(pos.target, bar.Open), bar.Time, "take-profit")
			}
		}

		// Decide on the close of this bar, with the same window the live bot uses.
		closeTime := bar.Time.Add(p.LTFDuration)
		for htfN < len(htf) && !htf[htfN].Time.Add(p.HTFDuration).After(closeTime) {
			htfN++
		}
		d := p.Strategy.Evaluate(ltf[max(0, i+1-ltfWarm):i+1], htf[max(0, htfN-htfWarm):htfN])
		if pos != nil {
			pendingExit = (pos.side == strategies.Long && d.ExitLong) || (pos.side == strategies.Short && d.ExitShort)
		}
		if pos == nil || pendingExit {
			pending = d
		}
	}
	if pos != nil {
		last := ltf[len(ltf)-1]
		closePos(last.Close, last.Time, "end of data")
	}
	res.FinalBalance = balance
	return res
}
