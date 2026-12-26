// Package bootstrap holds the start-up steps shared by the entry points: it
// reads the settings and wires the adapters (broker, models, email, memory)
// into the services. Settings and environment variables are read only here
// and in the commands, never inside internal/.
package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"

	"trading_agent/clients/claude"
	"trading_agent/clients/email"
	"trading_agent/clients/oanda"
	"trading_agent/clients/openai"
	agentrepositories "trading_agent/internal/agent/repositories"
	agentservices "trading_agent/internal/agent/services"
	reportservices "trading_agent/internal/report/services"
	"trading_agent/pkg/config"
)

// Deps is what every entry point starts from.
type Deps struct {
	Config    config.Config
	Broker    *oanda.Client
	AccountID string
}

// Connect loads the settings, creates the OANDA client and picks the account.
func Connect(ctx context.Context) (Deps, error) {
	cfg, err := config.Load()
	if err != nil {
		return Deps{}, err
	}
	broker, err := oanda.New(cfg.Env, cfg.Token)
	if err != nil {
		return Deps{}, err
	}
	deps := Deps{Config: cfg, Broker: broker, AccountID: cfg.AccountID}
	if deps.AccountID != "" {
		return deps, nil
	}
	ids, err := broker.AccountIDs(ctx)
	if err != nil {
		return Deps{}, fmt.Errorf("list accounts: %w", err)
	}
	if len(ids) != 1 {
		return Deps{}, fmt.Errorf("the token has %d accounts %v: set OANDA_ACCOUNT_ID", len(ids), ids)
	}
	deps.AccountID = ids[0]
	return deps, nil
}

// Memory is the agents' memory as the entry points use it: both the agent
// and the report read it, and it is closed at the end.
type Memory interface {
	agentservices.MemoryRepository
	reportservices.MemoryRepository
	Close() error
}

// Memory opens the agents' memory: the PostgreSQL database at DATABASE_URL
// when that is set, otherwise the SQLite file at MEMORY_DB. It returns nil
// when neither is configured.
func (d Deps) Memory(ctx context.Context) (Memory, error) {
	switch {
	case d.Config.DatabaseURL != "":
		return agentrepositories.NewPostgresMemoryRepository(ctx, d.Config.DatabaseURL)
	case d.Config.MemoryDB != "":
		return agentrepositories.NewMemoryRepository(d.Config.MemoryDB)
	}
	return nil, nil
}

// ImportMemory copies the runs and notes of the SQLite file at MEMORY_DB into
// the PostgreSQL database at DATABASE_URL, which must be empty. It returns
// how many runs and notes it copied.
func (d Deps) ImportMemory(ctx context.Context) (runs, notes int, err error) {
	if d.Config.DatabaseURL == "" || d.Config.MemoryDB == "" {
		return 0, 0, errors.New("set both MEMORY_DB (the SQLite file to copy from) and DATABASE_URL (the PostgreSQL database to copy to)")
	}
	source, err := agentrepositories.NewMemoryRepository(d.Config.MemoryDB)
	if err != nil {
		return 0, 0, err
	}
	defer source.Close()
	target, err := agentrepositories.NewPostgresMemoryRepository(ctx, d.Config.DatabaseURL)
	if err != nil {
		return 0, 0, err
	}
	defer target.Close()
	empty, err := target.Empty(ctx)
	if err != nil {
		return 0, 0, err
	}
	if !empty {
		return 0, 0, errors.New("the PostgreSQL database already holds runs or notes; nothing was copied")
	}
	allRuns, err := source.RunsBetween(ctx, time.Time{}, time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		return 0, 0, err
	}
	allNotes, err := source.AllNotes(ctx)
	if err != nil {
		return 0, 0, err
	}
	return len(allRuns), len(allNotes), target.Import(ctx, allRuns, allNotes)
}

// model returns the adapter of one named agent.
func (d Deps) model(name string) (agentservices.Model, error) {
	switch name {
	case claude.Provider:
		// The Anthropic client reads ANTHROPIC_API_KEY, or an "ant auth login" sign-in.
		return claude.NewClient(claude.ClientConfig{API: anthropic.NewClient(), Model: d.Config.AgentModel}), nil
	case openai.Provider:
		if d.Config.OpenAIKey == "" {
			return nil, errors.New("AGENTS includes openai, but OPENAI_API_KEY is not set")
		}
		return openai.NewClient(openai.ClientConfig{APIKey: d.Config.OpenAIKey, Model: d.Config.OpenAIModel}), nil
	default:
		return nil, fmt.Errorf("unknown agent %q", name)
	}
}

// Agents builds the agents named in the AGENTS setting: one service per
// model adapter, all on the same account. memory may be nil.
func (d Deps) Agents(memory Memory, dryRun bool, log *slog.Logger) ([]*agentservices.AgentService, error) {
	out := make([]*agentservices.AgentService, 0, len(d.Config.Agents))
	for _, name := range d.Config.Agents {
		model, err := d.model(name)
		if err != nil {
			return nil, err
		}
		deps := agentservices.AgentServiceDeps{
			Config: d.Config, Broker: d.Broker, Model: model, AccountID: d.AccountID, DryRun: dryRun, Logger: log,
		}
		if memory != nil {
			deps.Memory = memory
		}
		// Only the PostgreSQL memory has a trades table.
		if trades, ok := memory.(agentservices.TradeRepository); ok {
			deps.Trades = trades
		}
		out = append(out, agentservices.NewAgentService(deps))
	}
	return out, nil
}

// DailyReport builds the service that emails the daily summary. memory may be
// nil.
func (d Deps) DailyReport(memory Memory) *reportservices.DailyReportService {
	deps := reportservices.DailyReportServiceDeps{
		Broker: d.Broker, AccountID: d.AccountID, Env: d.Config.Env,
		Mailer: email.NewClient(email.ClientConfig{
			Host: d.Config.SMTPHost, Port: d.Config.SMTPPort, User: d.Config.SMTPUser, Password: d.Config.SMTPPassword,
			From: d.Config.EmailFrom, To: d.Config.EmailTo,
		}),
	}
	if memory != nil {
		deps.Memory = memory
	}
	return reportservices.NewDailyReportService(deps)
}
