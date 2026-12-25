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

// Memory opens the agents' memory database. It returns nil when no database
// is configured.
func (d Deps) Memory() (*agentrepositories.MemoryRepository, error) {
	if d.Config.MemoryDB == "" {
		return nil, nil
	}
	return agentrepositories.NewMemoryRepository(d.Config.MemoryDB)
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
func (d Deps) Agents(memory *agentrepositories.MemoryRepository, dryRun bool, log *slog.Logger) ([]*agentservices.AgentService, error) {
	out := make([]*agentservices.AgentService, 0, len(d.Config.Agents))
	for _, name := range d.Config.Agents {
		model, err := d.model(name)
		if err != nil {
			return nil, err
		}
		deps := agentservices.AgentServiceDeps{
			Config: d.Config, Broker: d.Broker, Model: model, AccountID: d.AccountID, DryRun: dryRun, Logger: log,
		}
		// A nil pointer inside the interface would not compare equal to nil.
		if memory != nil {
			deps.Memory = memory
		}
		out = append(out, agentservices.NewAgentService(deps))
	}
	return out, nil
}

// DailyReport builds the service that emails the daily summary. memory may be
// nil.
func (d Deps) DailyReport(memory *agentrepositories.MemoryRepository) *reportservices.DailyReportService {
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
