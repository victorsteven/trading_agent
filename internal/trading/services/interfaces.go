package tradingservices

import (
	"context"

	"trading_agent/internal/entities"
)

// Broker is the trading account, as the rule-based service uses it.
type Broker interface {
	Summary(ctx context.Context, accountID string) (entities.Account, error)
	Instruments(ctx context.Context, accountID string, names []string) (map[string]entities.Instrument, error)
	Candles(ctx context.Context, instrument, granularity string, count int) ([]entities.Candle, error)
	Pricing(ctx context.Context, accountID string, instruments []string) (map[string]entities.Price, error)
	QuoteToHome(ctx context.Context, accountID, home string, p entities.Price) (float64, error)
	OpenTrades(ctx context.Context, accountID string) ([]entities.Trade, error)
	MarketOrder(ctx context.Context, accountID string, o entities.OrderRequest) (entities.Fill, error)
	CloseTrade(ctx context.Context, accountID, tradeID string) (entities.Fill, error)
}
