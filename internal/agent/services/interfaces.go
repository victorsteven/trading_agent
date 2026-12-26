package agentservices

import (
	"context"
	"time"

	"trading_agent/internal/entities"
)

// Model is a model that can run one decision cycle: it reads the request,
// calls tools through call until it is done, and returns its report. An
// adapter must call tools only when the model asked for them in a complete
// reply, and must stop after req.MaxTurns requests.
//
// To add a provider, write an adapter under clients/ with these methods.
type Model interface {
	// Provider is the short name of the agent, for example "claude". It labels
	// the agent's trades, runs and notes.
	Provider() string
	Model() string
	Think(ctx context.Context, req entities.ModelRequest, call entities.ToolFunc) (entities.ModelOutcome, error)
}

// Broker is the trading account, as the agent uses it.
type Broker interface {
	Summary(ctx context.Context, accountID string) (entities.Account, error)
	Instruments(ctx context.Context, accountID string, names []string) (map[string]entities.Instrument, error)
	Candles(ctx context.Context, instrument, granularity string, count int) ([]entities.Candle, error)
	Pricing(ctx context.Context, accountID string, instruments []string) (map[string]entities.Price, error)
	QuoteToHome(ctx context.Context, accountID, home string, p entities.Price) (float64, error)
	OpenTrades(ctx context.Context, accountID string) ([]entities.Trade, error)
	ClosedTrades(ctx context.Context, accountID string, count int) ([]entities.Trade, error)
	MarketOrder(ctx context.Context, accountID string, o entities.OrderRequest) (entities.Fill, error)
	CloseTrade(ctx context.Context, accountID, tradeID string) (entities.Fill, error)
	SetStopLoss(ctx context.Context, accountID, tradeID string, price float64, pricePrecision int) error
}

// MemoryRepository is the long-term memory of the agents. Every run and note
// belongs to one agent, by name.
type MemoryRepository interface {
	SaveRun(ctx context.Context, run entities.AgentRun) error
	RecentRuns(ctx context.Context, agent string, n int) ([]entities.AgentRun, error)
	SearchRuns(ctx context.Context, agent, text string, limit int) ([]entities.AgentRun, error)
	// AddNote returns entities.ErrNoteLimit when the agent has no room left.
	AddNote(ctx context.Context, agent string, at time.Time, topic, text string) (int64, error)
	Notes(ctx context.Context, agent string) ([]entities.Note, error)
	DeleteNote(ctx context.Context, agent string, id int64) (bool, error)
}

// TradeRepository keeps a copy of the account's trades, to read with SQL.
// The broker stays the source of truth: the agent never reads this copy.
type TradeRepository interface {
	// SaveTrades adds the trades it does not hold and updates the ones that
	// were still open.
	SaveTrades(ctx context.Context, accountID string, trades []entities.Trade) error
}
