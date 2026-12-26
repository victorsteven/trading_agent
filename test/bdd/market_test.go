package bdd

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"trading_agent/internal/entities"
)

const (
	pip = 0.0001
	// wick is how far the high and the low of a simulated bar reach beyond
	// its open and close.
	wick = 5 * pip
	// accountID is the account of the simulated broker.
	accountID = "001"
)

// Reasons a simulated trade closed.
const (
	closedByStopLoss   = "stop-loss"
	closedByTakeProfit = "take-profit"
	closedByTrader     = "trader" // the bot or an agent closed it
)

// market is a simulated broker with its own price history and clock. It
// stands in for OANDA: it keeps the account, fills market orders at the bid
// or the ask, and closes a trade when a new bar reaches its stop-loss or
// take-profit, the way the real broker does between two runs of the program.
//
// The market moves in bars of one hour. It implements the Broker interfaces
// of the rule-based trading service and of the agent service.
type market struct {
	mu          sync.Mutex
	now         time.Time // the moment the last bar closed
	bars        map[string][]entities.Candle
	instruments []string
	spread      float64
	tradeable   bool
	balance     float64
	open        []entities.Trade
	closed      []entities.Trade // oldest first
	closeReason map[string]string
	entryBar    map[string]int     // trade ID -> number of closed bars when it was opened
	closeBar    map[string]int     // trade ID -> number of closed bars when it was closed
	navAtEntry  map[string]float64 // trade ID -> account value when it was opened
	lastID      string             // the trade opened last
	ids         []string           // every trade opened by an order, oldest first
	orders      []entities.OrderRequest
	nextID      int
	current     string // the instrument the scenario last spoke about
}

func newMarket() *market {
	return &market{
		now:         time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC),
		bars:        map[string][]entities.Candle{},
		spread:      1 * pip,
		tradeable:   true,
		balance:     10000,
		closeReason: map[string]string{},
		entryBar:    map[string]int{},
		closeBar:    map[string]int{},
		navAtEntry:  map[string]float64{},
		nextID:      100,
	}
}

// add makes the instrument known, with a flat history at the given price.
func (m *market) add(instrument string, price float64, hours int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.bars[instrument]; ok {
		return
	}
	m.instruments = append(m.instruments, instrument)
	bars := make([]entities.Candle, hours)
	for i := range bars {
		bars[i] = bar(m.now.Add(time.Duration(i-hours)*time.Hour), price, price)
	}
	m.bars[instrument] = bars
}

func bar(start time.Time, open, close float64) entities.Candle {
	return entities.Candle{
		Time: start, Open: open, Close: close, High: math.Max(open, close) + wick, Low: math.Min(open, close) - wick,
		Volume: 100, Complete: true,
	}
}

func (m *market) last(instrument string) float64 {
	bars := m.bars[instrument]
	return bars[len(bars)-1].Close
}

// step moves the clock one hour: the instrument closes a bar at the given
// price, every other instrument closes a flat bar, and the broker then works
// the stop-loss and take-profit orders against the new bars.
func (m *market) step(instrument string, close float64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, name := range m.instruments {
		prev := m.last(name)
		next := prev
		if name == instrument {
			next = close
		}
		m.bars[name] = append(m.bars[name], bar(m.now, prev, next))
	}
	m.now = m.now.Add(time.Hour)
	for _, t := range append([]entities.Trade(nil), m.open...) {
		bars := m.bars[t.Instrument]
		b := bars[len(bars)-1]
		long := t.Units > 0
		switch {
		case t.StopLoss != 0 && long && b.Low <= t.StopLoss:
			m.closeAt(t.ID, math.Min(b.Open, t.StopLoss), closedByStopLoss)
		case t.StopLoss != 0 && !long && b.High >= t.StopLoss:
			m.closeAt(t.ID, math.Max(b.Open, t.StopLoss), closedByStopLoss)
		case t.TakeProfit != 0 && long && b.High >= t.TakeProfit:
			m.closeAt(t.ID, math.Max(b.Open, t.TakeProfit), closedByTakeProfit)
		case t.TakeProfit != 0 && !long && b.Low <= t.TakeProfit:
			m.closeAt(t.ID, math.Min(b.Open, t.TakeProfit), closedByTakeProfit)
		}
	}
}

// closeAt closes an open trade at a price. The caller holds the lock.
func (m *market) closeAt(id string, price float64, reason string) (entities.Trade, bool) {
	for i, t := range m.open {
		if t.ID != id {
			continue
		}
		t.ClosePrice, t.CloseTime = price, m.now
		t.RealizedPL = (price - t.Price) * t.Units
		t.UnrealizedPL = 0
		m.balance += t.RealizedPL
		m.open = append(m.open[:i], m.open[i+1:]...)
		m.closed = append(m.closed, t)
		m.closeReason[id] = reason
		m.closeBar[id] = len(m.bars[t.Instrument])
		return t, true
	}
	return entities.Trade{}, false
}

func (m *market) bidAsk(instrument string) (bid, ask float64) {
	mid := m.last(instrument)
	return mid - m.spread/2, mid + m.spread/2
}

func (m *market) unrealized(t entities.Trade) float64 {
	bid, ask := m.bidAsk(t.Instrument)
	if t.Units > 0 {
		return (bid - t.Price) * t.Units
	}
	return (ask - t.Price) * t.Units
}

// trade returns a trade of the account, open or closed, by ID.
func (m *market) trade(id string) (entities.Trade, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range append(append([]entities.Trade(nil), m.open...), m.closed...) {
		if t.ID == id {
			return t, true
		}
	}
	return entities.Trade{}, false
}

// The Broker interfaces.

// nav is the balance plus the open profit or loss. The caller holds the lock.
func (m *market) nav() (nav, unrealized float64) {
	for _, t := range m.open {
		unrealized += m.unrealized(t)
	}
	return m.balance + unrealized, unrealized
}

func (m *market) Summary(context.Context, string) (entities.Account, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	nav, unrealized := m.nav()
	return entities.Account{
		ID: accountID, Currency: "USD", Balance: m.balance, NAV: nav, UnrealizedPL: unrealized,
		MarginAvailable: nav, OpenTradeCount: len(m.open),
	}, nil
}

func (m *market) Instruments(_ context.Context, _ string, names []string) (map[string]entities.Instrument, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string]entities.Instrument{}
	for _, name := range names {
		if _, ok := m.bars[name]; ok {
			out[name] = entities.Instrument{Name: name, PricePrecision: 5, PipLocation: -4, UnitsPrecision: 0, MinUnits: 1, MarginRate: 0.02}
		}
	}
	return out, nil
}

// Candles returns the last closed bars and, like the real broker, the bar
// that is still forming as the last, incomplete one.
func (m *market) Candles(_ context.Context, instrument, granularity string, count int) ([]entities.Candle, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	hourly, ok := m.bars[instrument]
	if !ok {
		return nil, fmt.Errorf("unknown instrument %s", instrument)
	}
	length, err := entities.Duration(granularity)
	if err != nil {
		return nil, err
	}
	if length < time.Hour || length%time.Hour != 0 {
		return nil, fmt.Errorf("the simulated market has bars of whole hours only, not %s", granularity)
	}
	var out []entities.Candle
	for _, b := range hourly {
		start := b.Time.Truncate(length)
		if n := len(out); n > 0 && out[n-1].Time.Equal(start) {
			out[n-1].High, out[n-1].Low = math.Max(out[n-1].High, b.High), math.Min(out[n-1].Low, b.Low)
			out[n-1].Close = b.Close
			out[n-1].Volume += b.Volume
			continue
		}
		b.Time = start
		out = append(out, b)
	}
	lastClose := m.last(instrument)
	if n := len(out); out[n-1].Time.Add(length).After(m.now) {
		out[n-1].Complete = false
	} else {
		out = append(out, entities.Candle{Time: m.now.Truncate(length), Open: lastClose, High: lastClose, Low: lastClose, Close: lastClose})
	}
	if len(out) > count {
		out = out[len(out)-count:]
	}
	return out, nil
}

func (m *market) Pricing(_ context.Context, _ string, instruments []string) (map[string]entities.Price, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string]entities.Price{}
	for _, name := range instruments {
		if _, ok := m.bars[name]; !ok {
			continue
		}
		bid, ask := m.bidAsk(name)
		out[name] = entities.Price{Instrument: name, Bid: bid, Ask: ask, Tradeable: m.tradeable, QuoteToHome: 1}
	}
	return out, nil
}

// QuoteToHome is 1: the account is in USD and every simulated instrument is
// quoted in USD.
func (m *market) QuoteToHome(_ context.Context, _, _ string, p entities.Price) (float64, error) {
	if !strings.HasSuffix(p.Instrument, "_USD") {
		return 0, fmt.Errorf("the simulated market has only instruments quoted in USD, not %s", p.Instrument)
	}
	return 1, nil
}

func (m *market) OpenTrades(context.Context, string) ([]entities.Trade, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]entities.Trade, len(m.open))
	for i, t := range m.open {
		t.UnrealizedPL = m.unrealized(t)
		out[i] = t
	}
	return out, nil
}

// ClosedTrades returns the latest closed trades, newest first.
func (m *market) ClosedTrades(_ context.Context, _ string, count int) ([]entities.Trade, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []entities.Trade
	for i := len(m.closed) - 1; i >= 0 && len(out) < count; i-- {
		out = append(out, m.closed[i])
	}
	return out, nil
}

func (m *market) MarketOrder(_ context.Context, _ string, o entities.OrderRequest) (entities.Fill, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.bars[o.Instrument]; !ok {
		return entities.Fill{}, fmt.Errorf("unknown instrument %s", o.Instrument)
	}
	if !m.tradeable {
		return entities.Fill{}, fmt.Errorf("order cancelled: MARKET_HALTED")
	}
	m.orders = append(m.orders, o)
	bid, ask := m.bidAsk(o.Instrument)
	price := ask
	if o.Units < 0 {
		price = bid
	}
	m.nextID++
	t := entities.Trade{
		ID: strconv.Itoa(m.nextID), Instrument: o.Instrument, Units: o.Units, Price: price,
		StopLoss: o.StopLoss, TakeProfit: o.TakeProfit, OpenTime: m.now, Tag: o.Tag,
	}
	m.navAtEntry[t.ID], _ = m.nav()
	m.open = append(m.open, t)
	m.entryBar[t.ID] = len(m.bars[o.Instrument])
	m.lastID = t.ID
	m.ids = append(m.ids, t.ID)
	return entities.Fill{TradeID: t.ID, Price: price, Units: o.Units}, nil
}

func (m *market) CloseTrade(_ context.Context, _, tradeID string) (entities.Fill, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range m.open {
		if t.ID == tradeID {
			bid, ask := m.bidAsk(t.Instrument)
			price := bid
			if t.Units < 0 {
				price = ask
			}
			closed, _ := m.closeAt(tradeID, price, closedByTrader)
			return entities.Fill{TradeID: tradeID, Price: price, Units: -t.Units, PL: closed.RealizedPL}, nil
		}
	}
	return entities.Fill{}, fmt.Errorf("trade %s is not open", tradeID)
}

func (m *market) SetStopLoss(_ context.Context, _, tradeID string, price float64, _ int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.open {
		if m.open[i].ID == tradeID {
			m.open[i].StopLoss = price
			return nil
		}
	}
	return fmt.Errorf("trade %s is not open", tradeID)
}

// seed puts a trade on the account that nobody in the scenario opened.
func (m *market) seed(instrument string, units float64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextID++
	m.open = append(m.open, entities.Trade{ID: strconv.Itoa(m.nextID), Instrument: instrument, Units: units, Price: m.last(instrument), OpenTime: m.now})
}

// lose records a trade that closed with a loss at the given time.
func (m *market) lose(instrument string, amount float64, at time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextID++
	price := m.last(instrument)
	m.closed = append(m.closed, entities.Trade{
		ID: strconv.Itoa(m.nextID), Instrument: instrument, Units: 1000, Price: price, OpenTime: at.Add(-time.Hour),
		RealizedPL: -amount, ClosePrice: price - amount/1000, CloseTime: at,
	})
	m.balance -= amount
}
