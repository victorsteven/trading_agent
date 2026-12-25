package reportservices

import (
	"context"
	"time"

	"trading_agent/internal/entities"
)

// Broker is the trading account, as the report reads it.
type Broker interface {
	Summary(ctx context.Context, accountID string) (entities.Account, error)
	OpenTrades(ctx context.Context, accountID string) ([]entities.Trade, error)
	ClosedTrades(ctx context.Context, accountID string, count int) ([]entities.Trade, error)
}

// MemoryRepository is the record of the agents' runs and notes.
type MemoryRepository interface {
	RunsBetween(ctx context.Context, from, to time.Time) ([]entities.AgentRun, error)
	AllNotes(ctx context.Context) ([]entities.Note, error)
}

// Mailer delivers the report.
type Mailer interface {
	// Validate reports settings that are missing.
	Validate() error
	Send(subject, body string) error
}
