package bdd

import (
	"context"
	"fmt"
	"log/slog"
	"path/filepath"
	"time"

	agentrepositories "trading_agent/internal/agent/repositories"
	agentservices "trading_agent/internal/agent/services"
	"trading_agent/internal/entities"
	tradingservices "trading_agent/internal/trading/services"
	"trading_agent/internal/trading/strategies"
	"trading_agent/pkg/config"
)

// world is the state of one scenario: a simulated market and the program
// parts that trade on it.
type world struct {
	market *market
	cfg    config.Config
	dir    string // a folder of this scenario, for state files
	log    *slog.Logger

	account      string  // the account ID the program trades
	startBalance float64 // the account value the scenario started with
	dryRun       bool

	// The rule-based bot.
	bot        *tradingservices.TradingService
	botMode    bool // the scenario is about the bot: it watches every market move
	watchStart int  // number of closed bars when the bot started to watch

	// The AI agents.
	agents     map[string]*agentservices.AgentService
	models     map[string]*scriptedModel
	memory     *agentrepositories.MemoryRepository
	trades     agentservices.TradeRepository
	lastAgent  string
	lastReport *entities.AgentReport
	lastErr    error
	cleanup    []func()
}

func newWorld(dir string) *world {
	return &world{
		market:       newMarket(),
		account:      accountID,
		startBalance: 10000,
		dir:          dir,
		log:          slog.New(slog.DiscardHandler),
		agents:       map[string]*agentservices.AgentService{},
		models:       map[string]*scriptedModel{},
		// The settings of .env.example.
		cfg: config.Config{
			Env: "practice", Granularity: "H1", TrendGranularity: "H4", Strategy: "trend",
			FastEMA: 20, SlowEMA: 50, ATRPeriod: 14, ATRStopMult: 2, RewardRisk: 2,
			ChannelPeriod: 20, BandMult: 2, RSIPeriod: 14, RSILow: 30, RSIHigh: 70, ExitPeriod: 10,
			RiskPerTrade: 0.02, DailyLossLimit: 0.05, MaxOpenTrades: 3, MaxSpreadFraction: 0.1,
			AgentMaxNewTrades: 2, AgentModel: "scripted", StateFile: filepath.Join(dir, "bot-state.json"),
		},
	}
}

func (w *world) now() time.Time { return w.market.now }

// strategy returns the strategy of the STRATEGY setting, built like the
// command line builds it.
func (w *world) strategy() (strategies.Strategy, error) {
	c := w.cfg
	switch c.Strategy {
	case "trend":
		return strategies.Trend{Fast: c.FastEMA, Slow: c.SlowEMA, ATRPeriod: c.ATRPeriod, StopMult: c.ATRStopMult, RewardRisk: c.RewardRisk}, nil
	case "meanrev":
		return strategies.MeanReversion{
			Period: c.ChannelPeriod, BandMult: c.BandMult, RSIPeriod: c.RSIPeriod, RSILow: c.RSILow, RSIHigh: c.RSIHigh,
			ATRPeriod: c.ATRPeriod, StopMult: c.ATRStopMult, RewardRisk: c.RewardRisk,
		}, nil
	case "breakout":
		return strategies.Breakout{
			Period: c.ChannelPeriod, ExitPeriod: c.ExitPeriod, Fast: c.FastEMA, Slow: c.SlowEMA,
			ATRPeriod: c.ATRPeriod, StopMult: c.ATRStopMult, RewardRisk: c.RewardRisk,
		}, nil
	}
	return nil, fmt.Errorf("unknown strategy %q; use trend, meanrev or breakout", c.Strategy)
}

// startBot starts the rule-based bot on the market as it is now. It is
// started when the scenario first moves the market with the bot watching, so
// that the Given steps before it can still change the settings.
func (w *world) startBot() error {
	if w.bot != nil {
		return nil
	}
	if len(w.cfg.Instruments) == 0 {
		return fmt.Errorf("the scenario did not say what the bot trades")
	}
	strat, err := w.strategy()
	if err != nil {
		return err
	}
	w.bot = tradingservices.NewTradingService(tradingservices.TradingServiceDeps{
		Config: w.cfg, Broker: w.market, Strategy: strat, AccountID: w.account, DryRun: w.dryRun, Logger: w.log, Now: w.now,
	})
	w.watchStart = len(w.market.bars[w.cfg.Instruments[0]])
	return w.bot.Setup(context.Background())
}

// move takes the instrument from its last price to the target in the given
// number of hourly bars. With watch set, the bot checks the market after
// every bar, as it does live. With untilTrade set, the move stops after the
// bar on which the bot opened a trade.
func (w *world) move(instrument string, target float64, hours int, watch bool) error {
	return w.moveUntil(instrument, target, hours, watch, false)
}

func (w *world) moveUntil(instrument string, target float64, hours int, watch, untilTrade bool) error {
	if _, ok := w.market.bars[instrument]; !ok {
		return fmt.Errorf("the scenario has no price history for %s yet", instrument)
	}
	w.market.current = instrument
	if watch {
		if err := w.startBot(); err != nil {
			return err
		}
	}
	start, orders := w.market.last(instrument), len(w.market.orders)
	for i := 1; i <= hours; i++ {
		w.market.step(instrument, start+(target-start)*float64(i)/float64(hours))
		if watch {
			w.bot.Tick(context.Background())
		}
		if untilTrade && len(w.market.orders) > orders {
			return nil
		}
	}
	if untilTrade {
		return fmt.Errorf("the bot opened no trade during the move of %s to %g", instrument, target)
	}
	return nil
}

// swing moves the instrument up and down between two prices in a wave of
// eight hours, starting and ending in the middle.
func (w *world) swing(instrument string, low, high float64, hours int, watch bool) error {
	if hours%8 != 0 {
		return fmt.Errorf("a price range needs a number of hours that 8 divides, not %d", hours)
	}
	mid, half := (low+high)/2, (high-low)/2
	wave := []float64{0.5, 1, 0.5, 0, -0.5, -1, -0.5, 0}
	for i := range hours {
		if err := w.move(instrument, mid+half*wave[i%8], 1, watch); err != nil {
			return err
		}
	}
	return nil
}
