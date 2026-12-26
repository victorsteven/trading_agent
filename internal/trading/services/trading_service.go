// Package tradingservices runs the rule-based live trading loop: a strategy
// decides, and the service sizes, places and closes the trades.
package tradingservices

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"time"

	"trading_agent/internal/entities"
	"trading_agent/internal/trading/risk"
	"trading_agent/internal/trading/strategies"
	"trading_agent/pkg/config"
)

// TradingService trades one account. After every closed bar of the signal
// timeframe it asks the strategy for a decision and acts on it.
//
// The service treats every open trade of the account on its instruments as
// its own, so give it an account (or sub-account) that nothing else trades.
type TradingService struct {
	cfg     config.Config
	broker  Broker
	strat   strategies.Strategy
	account string
	dryRun  bool
	log     *slog.Logger
	guard   *risk.DailyGuard
	now     func() time.Time

	home   string // home currency of the account
	specs  map[string]entities.Instrument
	ltfDur time.Duration
	htfDur time.Duration
	done   map[string]time.Time // start time of the last bar handled, per instrument
}

// TradingServiceDeps is what the service needs.
type TradingServiceDeps struct {
	Config    config.Config
	Broker    Broker
	Strategy  strategies.Strategy
	AccountID string
	DryRun    bool // log orders and do not send them
	Logger    *slog.Logger
	Now       func() time.Time // optional: the clock, time.Now when nil
}

// NewTradingService returns the service.
func NewTradingService(deps TradingServiceDeps) *TradingService {
	if deps.Now == nil {
		deps.Now = time.Now
	}
	return &TradingService{
		cfg: deps.Config, broker: deps.Broker, strat: deps.Strategy, account: deps.AccountID,
		dryRun: deps.DryRun, log: deps.Logger,
		guard: &risk.DailyGuard{Limit: deps.Config.DailyLossLimit, Path: deps.Config.StateFile},
		now:   deps.Now,
		done:  map[string]time.Time{},
	}
}

// Run trades until ctx is cancelled.
func (b *TradingService) Run(ctx context.Context) error {
	if err := b.Setup(ctx); err != nil {
		return err
	}
	ticker := time.NewTicker(b.cfg.PollInterval)
	defer ticker.Stop()
	for {
		b.Tick(ctx)
		select {
		case <-ctx.Done():
			b.log.Info("stopped; open trades keep their stop-loss and take-profit at OANDA")
			return nil
		case <-ticker.C:
		}
	}
}

// Setup reads the account and the instruments. Run calls it; call it once
// before Tick when driving the service bar by bar.
func (b *TradingService) Setup(ctx context.Context) error {
	var err error
	if b.ltfDur, err = entities.Duration(b.cfg.Granularity); err != nil {
		return err
	}
	if b.htfDur, err = entities.Duration(b.cfg.TrendGranularity); err != nil {
		return err
	}
	acct, err := b.broker.Summary(ctx, b.account)
	if err != nil {
		return fmt.Errorf("account summary: %w", err)
	}
	b.home = acct.Currency
	if b.specs, err = b.broker.Instruments(ctx, b.account, b.cfg.Instruments); err != nil {
		return fmt.Errorf("instruments: %w", err)
	}
	for _, name := range b.cfg.Instruments {
		if _, ok := b.specs[name]; !ok {
			return fmt.Errorf("instrument %s is not available on account %s", name, b.account)
		}
	}
	b.log.Info("bot started",
		"env", b.cfg.Env, "account", b.account, "nav", acct.NAV, "currency", b.home,
		"strategy", b.strat.Name(), "instruments", b.cfg.Instruments,
		"timeframe", b.cfg.Granularity, "trend_timeframe", b.cfg.TrendGranularity,
		"risk_per_trade", b.cfg.RiskPerTrade, "dry_run", b.dryRun)
	return nil
}

// Tick checks every instrument once. An error on one instrument is logged and
// retried on the next tick.
func (b *TradingService) Tick(ctx context.Context) {
	for _, inst := range b.cfg.Instruments {
		if ctx.Err() != nil {
			return
		}
		if err := b.process(ctx, inst); err != nil {
			b.log.Error("instrument check failed, will retry", "instrument", inst, "err", err)
		}
	}
}

func (b *TradingService) process(ctx context.Context, inst string) error {
	ltfWarm, htfWarm := b.strat.Warmup()
	raw, err := b.broker.Candles(ctx, inst, b.cfg.Granularity, ltfWarm+1)
	if err != nil {
		return fmt.Errorf("candles: %w", err)
	}
	ltf := entities.Completed(raw)
	if len(ltf) == 0 {
		return nil
	}
	latest := ltf[len(ltf)-1]
	if latest.Time.Equal(b.done[inst]) {
		return nil // no new closed bar
	}
	closeTime := latest.Time.Add(b.ltfDur)
	if b.now().Sub(closeTime) > b.ltfDur {
		// The bar is old: the bot just started in a quiet market or the
		// market is closed. Do not act on old information.
		b.done[inst] = latest.Time
		return nil
	}

	rawHTF, err := b.broker.Candles(ctx, inst, b.cfg.TrendGranularity, htfWarm+2)
	if err != nil {
		return fmt.Errorf("trend candles: %w", err)
	}
	htf := entities.CompletedBefore(entities.Completed(rawHTF), closeTime, b.htfDur)
	d := b.strat.Evaluate(ltf, htf)

	trades, err := b.broker.OpenTrades(ctx, b.account)
	if err != nil {
		return fmt.Errorf("open trades: %w", err)
	}
	open, held := len(trades), false
	for _, t := range trades {
		if t.Instrument != inst {
			continue
		}
		if (t.Units > 0 && d.ExitLong) || (t.Units < 0 && d.ExitShort) {
			if err := b.closeTrade(ctx, t); err != nil {
				return err
			}
			open--
			continue
		}
		held = true
	}
	if d.Entry != strategies.Flat && !held {
		if err := b.enter(ctx, inst, d, open); err != nil {
			return err
		}
	}
	b.done[inst] = latest.Time
	return nil
}

func (b *TradingService) closeTrade(ctx context.Context, t entities.Trade) error {
	if b.dryRun {
		b.log.Info("dry run: would close trade", "instrument", t.Instrument, "trade", t.ID, "units", t.Units, "unrealized_pl", t.UnrealizedPL)
		return nil
	}
	fill, err := b.broker.CloseTrade(ctx, b.account, t.ID)
	if err != nil {
		return fmt.Errorf("close trade %s: %w", t.ID, err)
	}
	b.log.Info("closed trade: strategy exit signal", "instrument", t.Instrument, "trade", t.ID, "price", fill.Price, "pl", fill.PL)
	return nil
}

// enter opens a trade if every risk check passes. A failed check is logged
// and is not an error.
func (b *TradingService) enter(ctx context.Context, inst string, d strategies.Decision, openTrades int) error {
	log := b.log.With("instrument", inst, "side", d.Entry.String())
	if openTrades >= b.cfg.MaxOpenTrades {
		log.Info("signal skipped: maximum number of open trades reached", "open", openTrades)
		return nil
	}
	acct, err := b.broker.Summary(ctx, b.account)
	if err != nil {
		return fmt.Errorf("account summary: %w", err)
	}
	ok, startNAV, err := b.guard.Allow(b.now(), acct.NAV)
	if err != nil {
		return err
	}
	if !ok {
		log.Warn("signal skipped: daily loss limit reached, no new trades until the next UTC day", "day_start_nav", startNAV, "nav", acct.NAV)
		return nil
	}
	prices, err := b.broker.Pricing(ctx, b.account, []string{inst})
	if err != nil {
		return fmt.Errorf("pricing: %w", err)
	}
	p, found := prices[inst]
	if !found || !p.Tradeable || p.Bid <= 0 || p.Ask <= 0 {
		log.Info("signal skipped: instrument is not tradeable now")
		return nil
	}
	if spread := p.Ask - p.Bid; spread > b.cfg.MaxSpreadFraction*d.StopDistance {
		log.Info("signal skipped: spread too wide", "spread", spread, "stop_distance", d.StopDistance)
		return nil
	}
	quoteToHome, err := b.broker.QuoteToHome(ctx, b.account, b.home, p)
	if err != nil {
		return err
	}

	spec := b.specs[inst]
	dir := float64(d.Entry)
	entry := p.Ask
	if d.Entry == strategies.Short {
		entry = p.Bid
	}
	units, err := risk.Size(risk.SizeInput{
		NAV: acct.NAV, RiskFraction: b.cfg.RiskPerTrade, StopDistance: d.StopDistance,
		QuoteToHome: quoteToHome, Price: entry, MarginRate: spec.MarginRate,
		MarginAvailable: acct.MarginAvailable, UnitsPrecision: spec.UnitsPrecision, MinUnits: spec.MinUnits,
	})
	if err != nil {
		log.Info("signal skipped", "reason", err.Error())
		return nil
	}
	order := entities.OrderRequest{
		Instrument: inst, Units: dir * units,
		StopLoss:       entry - dir*d.StopDistance,
		UnitsPrecision: spec.UnitsPrecision, PricePrecision: spec.PricePrecision,
	}
	if d.TakeProfitDistance > 0 {
		order.TakeProfit = entry + dir*d.TakeProfitDistance
	}
	log = log.With("units", order.Units, "stop_loss", round(order.StopLoss, spec.PricePrecision),
		"take_profit", round(order.TakeProfit, spec.PricePrecision), "reason", d.Reason)
	if b.dryRun {
		log.Info("dry run: would open trade", "price", entry)
		return nil
	}
	fill, err := b.broker.MarketOrder(ctx, b.account, order)
	if err != nil {
		return fmt.Errorf("market order: %w", err)
	}
	log.Info("opened trade", "trade", fill.TradeID, "price", fill.Price)
	return nil
}

func round(v float64, precision int) float64 {
	scale := math.Pow(10, float64(precision))
	return math.Round(v*scale) / scale
}
