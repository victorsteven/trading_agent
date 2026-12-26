package bdd

import (
	"context"
	"encoding/json"
	"fmt"

	agentservices "trading_agent/internal/agent/services"
	"trading_agent/internal/entities"
)

// toolCall is one tool call a scripted model makes.
type toolCall struct {
	name  string
	input map[string]any
}

// scriptedModel stands in for an AI model. In a run it makes the tool calls
// the scenario gave it, in order, and then reports. It keeps what the system
// showed it and what the tools answered.
type scriptedModel struct {
	name    string
	script  []toolCall
	prompts []string // the first message of every run
	results []string // the answer to every tool call of the last run
}

func (m *scriptedModel) Provider() string { return m.name }
func (m *scriptedModel) Model() string    { return "scripted" }

func (m *scriptedModel) Think(ctx context.Context, req entities.ModelRequest, call entities.ToolFunc) (entities.ModelOutcome, error) {
	m.prompts = append(m.prompts, req.Prompt)
	m.results = nil
	for _, c := range m.script {
		input, err := json.Marshal(c.input)
		if err != nil {
			return entities.ModelOutcome{StopReason: entities.StopError}, err
		}
		out, _ := call(ctx, c.name, input)
		m.results = append(m.results, out)
	}
	m.script = nil
	return entities.ModelOutcome{Text: "Scripted run finished.", StopReason: entities.StopEnd}, nil
}

// agent returns the named agent, and creates it on first use. An agent
// trades every instrument the market has at that moment.
func (w *world) agent(name string) (*agentservices.AgentService, *scriptedModel) {
	if a, ok := w.agents[name]; ok {
		return a, w.models[name]
	}
	cfg := w.cfg
	cfg.Instruments = append([]string(nil), w.market.instruments...)
	model := &scriptedModel{name: name}
	deps := agentservices.AgentServiceDeps{
		Config: cfg, Broker: w.market, Model: model, AccountID: w.account, DryRun: w.dryRun, Logger: w.log, Now: w.now,
		Trades: w.trades,
	}
	if w.memory != nil {
		deps.Memory = w.memory
	}
	a := agentservices.NewAgentService(deps)
	w.agents[name], w.models[name] = a, model
	return a, model
}

// run performs one decision cycle of the agent, in which the model makes the
// given tool calls.
func (w *world) run(name string, calls ...toolCall) {
	a, model := w.agent(name)
	model.script = calls
	w.lastAgent = name
	w.lastReport, w.lastErr = a.Run(context.Background())
}

// lastAction returns the last trading action of the last run.
func (w *world) lastAction() (entities.AgentAction, error) {
	if w.lastErr != nil {
		return entities.AgentAction{}, fmt.Errorf("the run failed: %w", w.lastErr)
	}
	if w.lastReport == nil || len(w.lastReport.Actions) == 0 {
		return entities.AgentAction{}, fmt.Errorf("the last run has no trading action")
	}
	return w.lastReport.Actions[len(w.lastReport.Actions)-1], nil
}

// tradeOf returns the open trade the agent opened.
func (w *world) tradeOf(agent string) (entities.Trade, error) {
	for _, t := range w.market.open {
		if t.Tag == agent {
			return t, nil
		}
	}
	return entities.Trade{}, fmt.Errorf("the agent %s has no open trade", agent)
}
