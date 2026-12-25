package agentservices

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"trading_agent/internal/entities"
	"trading_agent/internal/trading/risk"
	"trading_agent/pkg/indicator"
)

const (
	// maxLeverage caps the size of one trade at this multiple of the account
	// value. A very tight stop would otherwise allow a very large position,
	// and a price gap through the stop would then cost far more than planned.
	maxLeverage = 5.0
	// maxStopFraction is the widest stop allowed, as a share of the price.
	maxStopFraction = 0.05
	maxCandles      = 300
)

var granularities = []string{"M15", "H1", "H4", "D"}

func toolDefinitions(instruments []string, withMemory bool) []entities.Tool {
	instrument := map[string]any{"type": "string", "enum": instruments}
	reason := map[string]any{"type": "string", "description": "One or two sentences: why this action, now."}
	tool := func(name, description string, properties map[string]any, required ...string) entities.Tool {
		return entities.Tool{Name: name, Description: description, Properties: properties, Required: required}
	}
	tools := []entities.Tool{
		tool("get_candles",
			"Read price history for one instrument. Returns mid-price candles, oldest first, as CSV (UTC start time, open, high, low, close), then the bar that is still forming, then EMA 20, EMA 50, ATR 14 and RSI 14 at the last closed bar.",
			map[string]any{
				"instrument":  instrument,
				"granularity": map[string]any{"type": "string", "enum": granularities, "description": "Bar length: 15 minutes, 1 hour, 4 hours or 1 day."},
				"count":       map[string]any{"type": "integer", "description": fmt.Sprintf("Number of closed bars, 20 to %d. Use at least 60 so the indicators are meaningful.", maxCandles)},
			}, "instrument", "granularity", "count"),
		tool("get_price",
			"Read the current bid and ask of one instrument, the spread, and whether it can be traded now.",
			map[string]any{"instrument": instrument}, "instrument"),
		tool("open_trade",
			"Open a trade at the market price with a stop-loss. The size is calculated from the stop distance so that a stop-loss hit costs the configured share of the account. Returns the fill, or the limit that rejected the trade.",
			map[string]any{
				"instrument":  instrument,
				"side":        map[string]any{"type": "string", "enum": []string{"long", "short"}},
				"stop_loss":   map[string]any{"type": "number", "description": "Stop-loss price. Below the current price for a long trade, above it for a short trade."},
				"take_profit": map[string]any{"type": "number", "description": "Optional take-profit price, on the other side of the entry. Leave out to manage the exit in later runs."},
				"risk_scale":  map[string]any{"type": "number", "description": "Optional, 0.1 to 1. Share of the normal risk per trade to use. Default 1."},
				"reason":      reason,
			}, "instrument", "side", "stop_loss", "reason"),
		tool("close_trade",
			"Close one of your open trades completely at the market price.",
			map[string]any{"trade_id": map[string]any{"type": "string"}, "reason": reason}, "trade_id", "reason"),
		tool("move_stop_loss",
			"Move the stop-loss of one of your open trades closer to the current price to reduce risk or protect profit. A move away from the price is rejected.",
			map[string]any{
				"trade_id":  map[string]any{"type": "string"},
				"stop_loss": map[string]any{"type": "number", "description": "New stop-loss price."},
				"reason":    reason,
			}, "trade_id", "stop_loss", "reason"),
	}
	if withMemory {
		tools = append(tools,
			tool("save_note",
				fmt.Sprintf("Save a note to your long-term memory. Every later run sees it in the first message until you delete it. At most %d notes of %d characters.", entities.MaxNotes, entities.MaxNoteLength),
				map[string]any{
					"topic": map[string]any{"type": "string", "description": "A short label, for example an instrument name or \"lesson\"."},
					"text":  map[string]any{"type": "string", "description": "The note. Write it so it makes sense on its own in a later run."},
				}, "topic", "text"),
			tool("delete_note",
				"Delete one of your notes by its number, when it is used up or no longer true.",
				map[string]any{"note_id": map[string]any{"type": "integer"}}, "note_id"),
			tool("search_memory",
				"Search the record of all your earlier runs for a word or phrase (an instrument name, for example). Returns the matching runs, newest first, with their reports and trading actions.",
				map[string]any{"query": map[string]any{"type": "string"}}, "query"),
		)
	}
	return tools
}

// rejection is a tool error that the model caused or a limit that applied. Its
// text goes back to the model.
type rejection struct{ msg string }

func (r rejection) Error() string { return r.msg }

func reject(format string, args ...any) error { return rejection{fmt.Sprintf(format, args...)} }

// callTool runs one tool call and returns the text for the model and whether
// the call failed.
func (a *AgentService) callTool(ctx context.Context, name string, input json.RawMessage) (string, bool) {
	a.report.ToolCalls++
	var out string
	var err error
	trading := true
	switch name {
	case "open_trade", "close_trade", "move_stop_loss":
		// One agent at a time: each of these checks the account and then
		// acts on what it saw.
		a.trading.Lock()
		defer a.trading.Unlock()
	}
	switch name {
	case "get_candles":
		trading = false
		out, err = a.getCandles(ctx, input)
	case "get_price":
		trading = false
		out, err = a.getPrice(ctx, input)
	case "open_trade":
		out, err = a.openTrade(ctx, input)
	case "close_trade":
		out, err = a.closeTrade(ctx, input)
	case "move_stop_loss":
		out, err = a.moveStopLoss(ctx, input)
	case "save_note", "delete_note", "search_memory":
		trading = false
		out, err = a.memoryTool(ctx, name, input)
	default:
		trading = false
		err = reject("unknown tool %q", name)
	}
	if err != nil {
		var r rejection
		if errors.As(err, &r) {
			out = "Rejected: " + r.msg
		} else {
			out = "Failed: " + err.Error()
		}
	}
	if trading {
		a.report.Actions = append(a.report.Actions, entities.AgentAction{Tool: name, Input: input, Result: out, Rejected: err != nil})
		a.log.Info("agent action", "tool", name, "input", string(input), "result", out, "rejected", err != nil)
	} else {
		a.log.Debug("agent read", "tool", name, "input", string(input), "failed", err != nil)
	}
	return out, err != nil
}

func parse(input json.RawMessage, v any) error {
	if err := json.Unmarshal(input, v); err != nil {
		return reject("the tool input is not valid: %v", err)
	}
	return nil
}

func (a *AgentService) allowed(instrument string) error {
	if !slices.Contains(a.cfg.Instruments, instrument) {
		return reject("instrument %q is not allowed; use one of %s", instrument, strings.Join(a.cfg.Instruments, ", "))
	}
	return nil
}

func (a *AgentService) getCandles(ctx context.Context, input json.RawMessage) (string, error) {
	var in struct {
		Instrument  string `json:"instrument"`
		Granularity string `json:"granularity"`
		Count       int    `json:"count"`
	}
	if err := parse(input, &in); err != nil {
		return "", err
	}
	if err := a.allowed(in.Instrument); err != nil {
		return "", err
	}
	if !slices.Contains(granularities, in.Granularity) {
		return "", reject("granularity must be one of %s", strings.Join(granularities, ", "))
	}
	count := min(max(in.Count, 20), maxCandles)
	raw, err := a.broker.Candles(ctx, in.Instrument, in.Granularity, count+1)
	if err != nil {
		return "", err
	}
	closed := entities.Completed(raw)
	if len(closed) == 0 {
		return "", reject("no candles returned")
	}
	prec := a.specs[in.Instrument].PricePrecision
	var b strings.Builder
	b.WriteString("time_utc,open,high,low,close\n")
	row := func(c entities.Candle) {
		fmt.Fprintf(&b, "%s,%.*f,%.*f,%.*f,%.*f\n", c.Time.UTC().Format("2006-01-02 15:04"), prec, c.Open, prec, c.High, prec, c.Low, prec, c.Close)
	}
	for _, c := range closed {
		row(c)
	}
	if last := raw[len(raw)-1]; !last.Complete {
		b.WriteString("still forming:\n")
		row(last)
	}
	closes := indicator.Closes(closed)
	i := len(closed) - 1
	value := func(series []float64, decimals int) string {
		if math.IsNaN(series[i]) {
			return "n/a (too few bars)"
		}
		return fmt.Sprintf("%.*f", decimals, series[i])
	}
	fmt.Fprintf(&b, "at the last closed bar: EMA20 %s, EMA50 %s, ATR14 %s, RSI14 %s\n",
		value(indicator.EMA(closes, 20), prec), value(indicator.EMA(closes, 50), prec),
		value(indicator.ATR(closed, 14), prec), value(indicator.RSI(closes, 14), 1))
	return b.String(), nil
}

func (a *AgentService) price(ctx context.Context, instrument string) (entities.Price, error) {
	prices, err := a.broker.Pricing(ctx, a.account, []string{instrument})
	if err != nil {
		return entities.Price{}, err
	}
	p, ok := prices[instrument]
	if !ok || p.Bid <= 0 || p.Ask <= 0 {
		return entities.Price{}, reject("no price for %s", instrument)
	}
	return p, nil
}

func (a *AgentService) getPrice(ctx context.Context, input json.RawMessage) (string, error) {
	var in struct {
		Instrument string `json:"instrument"`
	}
	if err := parse(input, &in); err != nil {
		return "", err
	}
	if err := a.allowed(in.Instrument); err != nil {
		return "", err
	}
	p, err := a.price(ctx, in.Instrument)
	if err != nil {
		return "", err
	}
	spec := a.specs[in.Instrument]
	pip := math.Pow(10, float64(spec.PipLocation))
	return fmt.Sprintf("%s: bid %.*f, ask %.*f, spread %.1f pips, tradeable now: %t",
		in.Instrument, spec.PricePrecision, p.Bid, spec.PricePrecision, p.Ask, (p.Ask-p.Bid)/pip, p.Tradeable), nil
}

// dayLoss returns today's loss as a share of the balance at the start of the
// UTC day. The function keeps no state between runs, so it rebuilds the
// figure from the broker: the trades closed today plus the open profit or
// loss.
func dayLoss(acct entities.Account, closed []entities.Trade, now time.Time) float64 {
	midnight := now.UTC().Truncate(24 * time.Hour)
	realized := 0.0
	for _, t := range closed {
		if !t.CloseTime.Before(midnight) {
			realized += t.RealizedPL
		}
	}
	start := acct.Balance - realized
	if start <= 0 {
		return 1
	}
	return -(realized + acct.UnrealizedPL) / start
}

func (a *AgentService) openTrade(ctx context.Context, input json.RawMessage) (string, error) {
	var in struct {
		Instrument string   `json:"instrument"`
		Side       string   `json:"side"`
		StopLoss   float64  `json:"stop_loss"`
		TakeProfit float64  `json:"take_profit"`
		RiskScale  *float64 `json:"risk_scale"`
	}
	if err := parse(input, &in); err != nil {
		return "", err
	}
	if err := a.allowed(in.Instrument); err != nil {
		return "", err
	}
	dir := 1.0
	switch in.Side {
	case "long":
	case "short":
		dir = -1
	default:
		return "", reject("side must be long or short")
	}
	if a.opened >= a.cfg.AgentMaxNewTrades {
		return "", reject("this run already opened %d trades, the limit per run", a.opened)
	}

	trades, err := a.broker.OpenTrades(ctx, a.account)
	if err != nil {
		return "", err
	}
	if len(trades) >= a.cfg.MaxOpenTrades {
		return "", reject("%d trades are open, the limit", len(trades))
	}
	for _, t := range trades {
		if t.Instrument == in.Instrument {
			if !a.mine(t) {
				return "", reject("trade %s of the agent %s is already open on %s; one trade per instrument on this account", t.ID, t.Tag, in.Instrument)
			}
			return "", reject("trade %s is already open on %s; one trade per instrument", t.ID, in.Instrument)
		}
	}
	acct, err := a.broker.Summary(ctx, a.account)
	if err != nil {
		return "", err
	}
	closed, err := a.broker.ClosedTrades(ctx, a.account, 50)
	if err != nil {
		return "", err
	}
	if loss := dayLoss(acct, closed, a.now()); loss >= a.cfg.DailyLossLimit {
		return "", reject("the daily loss limit is reached (%.1f%% lost today, limit %.1f%%); no new trades until the next UTC day", loss*100, a.cfg.DailyLossLimit*100)
	}

	p, err := a.price(ctx, in.Instrument)
	if err != nil {
		return "", err
	}
	if !p.Tradeable {
		return "", reject("%s is not tradeable now (market closed or halted)", in.Instrument)
	}
	spec := a.specs[in.Instrument]
	entry := p.Ask
	if dir < 0 {
		entry = p.Bid
	}
	stopDist := dir * (entry - in.StopLoss)
	if in.StopLoss <= 0 || stopDist <= 0 {
		return "", reject("the stop-loss %g is on the wrong side of the entry price %.*f for a %s trade", in.StopLoss, spec.PricePrecision, entry, in.Side)
	}
	if stopDist > maxStopFraction*entry {
		return "", reject("the stop-loss is more than %.0f%% away from the price", maxStopFraction*100)
	}
	if spread := p.Ask - p.Bid; spread > a.cfg.MaxSpreadFraction*stopDist {
		return "", reject("the spread (%.*f) is more than %.0f%% of the stop distance (%.*f); use a wider stop or wait for a tighter spread",
			spec.PricePrecision, spread, a.cfg.MaxSpreadFraction*100, spec.PricePrecision, stopDist)
	}
	if in.TakeProfit != 0 && dir*(in.TakeProfit-entry) <= 0 {
		return "", reject("the take-profit %g is on the wrong side of the entry price %.*f for a %s trade", in.TakeProfit, spec.PricePrecision, entry, in.Side)
	}
	scale := 1.0
	if in.RiskScale != nil {
		scale = min(max(*in.RiskScale, 0.1), 1)
	}
	quoteToHome, err := a.broker.QuoteToHome(ctx, a.account, a.home, p)
	if err != nil {
		return "", err
	}
	units, err := risk.Size(risk.SizeInput{
		NAV: acct.NAV, RiskFraction: a.cfg.RiskPerTrade * scale, StopDistance: stopDist,
		QuoteToHome: quoteToHome, Price: entry, MarginRate: spec.MarginRate,
		MarginAvailable: acct.MarginAvailable, UnitsPrecision: spec.UnitsPrecision, MinUnits: spec.MinUnits,
	})
	if err != nil {
		return "", reject("%v", err)
	}
	// Leverage cap, rounded down to the allowed unit precision.
	unitScale := math.Pow(10, float64(spec.UnitsPrecision))
	if capUnits := math.Floor(maxLeverage*acct.NAV/(entry*quoteToHome)*unitScale) / unitScale; units > capUnits {
		units = capUnits
	}
	if units < spec.MinUnits || units <= 0 {
		return "", reject("the calculated size is below the broker minimum")
	}

	order := entities.OrderRequest{
		Instrument: in.Instrument, Units: dir * units, StopLoss: in.StopLoss, TakeProfit: in.TakeProfit,
		UnitsPrecision: spec.UnitsPrecision, PricePrecision: spec.PricePrecision, Tag: a.name,
	}
	riskAmount := units * stopDist * quoteToHome
	if a.dryRun {
		a.opened++
		return fmt.Sprintf("Dry run: would open %s %s, %.*f units at about %.*f, stop-loss %.*f, take-profit %s, risking about %.2f %s. Nothing was sent.",
			in.Side, in.Instrument, spec.UnitsPrecision, units, spec.PricePrecision, entry, spec.PricePrecision, in.StopLoss,
			priceOrNone(in.TakeProfit), riskAmount, a.home), nil
	}
	fill, err := a.broker.MarketOrder(ctx, a.account, order)
	if err != nil {
		return "", err
	}
	a.opened++
	return fmt.Sprintf("Opened trade %s: %s %s, %.*f units at %.*f, stop-loss %.*f, take-profit %s, risking about %.2f %s.",
		fill.TradeID, in.Side, in.Instrument, spec.UnitsPrecision, units, spec.PricePrecision, fill.Price, spec.PricePrecision, in.StopLoss,
		priceOrNone(in.TakeProfit), riskAmount, a.home), nil
}

// findTrade returns the open trade with the given ID, if this agent may
// manage it.
func (a *AgentService) findTrade(ctx context.Context, id string) (entities.Trade, error) {
	trades, err := a.broker.OpenTrades(ctx, a.account)
	if err != nil {
		return entities.Trade{}, err
	}
	for _, t := range trades {
		if t.ID == id {
			if !a.mine(t) {
				return entities.Trade{}, reject("trade %s was opened by the agent %s; you can change only your own trades", id, t.Tag)
			}
			return t, nil
		}
	}
	return entities.Trade{}, reject("no open trade has id %q", id)
}

func (a *AgentService) closeTrade(ctx context.Context, input json.RawMessage) (string, error) {
	var in struct {
		TradeID string `json:"trade_id"`
	}
	if err := parse(input, &in); err != nil {
		return "", err
	}
	t, err := a.findTrade(ctx, in.TradeID)
	if err != nil {
		return "", err
	}
	if a.dryRun {
		return fmt.Sprintf("Dry run: would close trade %s (%s %s, unrealized %+.2f %s). Nothing was sent.", t.ID, side(t.Units), t.Instrument, t.UnrealizedPL, a.home), nil
	}
	fill, err := a.broker.CloseTrade(ctx, a.account, t.ID)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("Closed trade %s (%s %s) at %g, result %+.2f %s.", t.ID, side(t.Units), t.Instrument, fill.Price, fill.PL, a.home), nil
}

func (a *AgentService) moveStopLoss(ctx context.Context, input json.RawMessage) (string, error) {
	var in struct {
		TradeID  string  `json:"trade_id"`
		StopLoss float64 `json:"stop_loss"`
	}
	if err := parse(input, &in); err != nil {
		return "", err
	}
	t, err := a.findTrade(ctx, in.TradeID)
	if err != nil {
		return "", err
	}
	spec, ok := a.specs[t.Instrument]
	if !ok {
		return "", reject("trade %s is on %s, which this agent does not manage", t.ID, t.Instrument)
	}
	p, err := a.price(ctx, t.Instrument)
	if err != nil {
		return "", err
	}
	long := t.Units > 0
	switch {
	case in.StopLoss <= 0:
		return "", reject("stop_loss must be a positive price")
	case long && in.StopLoss >= p.Bid, !long && in.StopLoss <= p.Ask:
		return "", reject("the new stop-loss %g is on the wrong side of the current price (bid %g, ask %g); to exit now, close the trade", in.StopLoss, p.Bid, p.Ask)
	case t.StopLoss != 0 && long && in.StopLoss <= t.StopLoss, t.StopLoss != 0 && !long && in.StopLoss >= t.StopLoss:
		return "", reject("the new stop-loss %g does not reduce the risk of the current one (%g); a stop-loss can only move toward the price", in.StopLoss, t.StopLoss)
	}
	if a.dryRun {
		return fmt.Sprintf("Dry run: would move the stop-loss of trade %s from %s to %.*f. Nothing was sent.", t.ID, priceOrNone(t.StopLoss), spec.PricePrecision, in.StopLoss), nil
	}
	if err := a.broker.SetStopLoss(ctx, a.account, t.ID, in.StopLoss, spec.PricePrecision); err != nil {
		return "", err
	}
	return fmt.Sprintf("Moved the stop-loss of trade %s from %s to %.*f.", t.ID, priceOrNone(t.StopLoss), spec.PricePrecision, in.StopLoss), nil
}

func (a *AgentService) memoryTool(ctx context.Context, name string, input json.RawMessage) (string, error) {
	if a.memory == nil {
		return "", reject("this agent runs without a memory")
	}
	var in struct {
		Topic  string `json:"topic"`
		Text   string `json:"text"`
		NoteID int64  `json:"note_id"`
		Query  string `json:"query"`
	}
	if err := parse(input, &in); err != nil {
		return "", err
	}
	switch name {
	case "save_note":
		id, err := a.memory.AddNote(ctx, a.name, a.now(), in.Topic, in.Text)
		if errors.Is(err, entities.ErrNoteLimit) {
			return "", reject("you already have %d notes, the limit; delete one that is no longer needed first", entities.MaxNotes)
		}
		if err != nil {
			return "", reject("%v", err)
		}
		a.log.Info("agent saved a note", "note", id, "topic", in.Topic, "text", in.Text)
		return fmt.Sprintf("Saved as note %d.", id), nil
	case "delete_note":
		found, err := a.memory.DeleteNote(ctx, a.name, in.NoteID)
		if err != nil {
			return "", err
		}
		if !found {
			return "", reject("there is no note %d", in.NoteID)
		}
		a.log.Info("agent deleted a note", "note", in.NoteID)
		return fmt.Sprintf("Deleted note %d.", in.NoteID), nil
	default: // search_memory
		if strings.TrimSpace(in.Query) == "" {
			return "", reject("query is empty")
		}
		runs, err := a.memory.SearchRuns(ctx, a.name, strings.TrimSpace(in.Query), 10)
		if err != nil {
			return "", err
		}
		if len(runs) == 0 {
			return fmt.Sprintf("No earlier run mentions %q.", in.Query), nil
		}
		var b strings.Builder
		fmt.Fprintf(&b, "%d runs mention %q, newest first:\n", len(runs), in.Query)
		for _, r := range runs {
			b.WriteString(formatRun(r))
		}
		return b.String(), nil
	}
}
