package entities

import (
	"encoding/json"
	"errors"
	"time"
)

const (
	// MaxNotes is the most notes one agent keeps. The agent must delete an
	// old note before it adds one more, so its memory stays short enough to
	// read in full at the start of every run.
	MaxNotes = 40
	// MaxNoteLength is the longest note text, in characters.
	MaxNoteLength = 800
)

// ErrNoteLimit means an agent already holds MaxNotes notes.
var ErrNoteLimit = errors.New("the note limit is reached")

// AgentAction is one trading action a model asked for, and what happened.
type AgentAction struct {
	Tool     string          `json:"tool"`
	Input    json.RawMessage `json:"input"`
	Result   string          `json:"result"`
	Rejected bool            `json:"rejected"`
}

// Reason returns the reason the model gave for the action, if any.
func (a AgentAction) Reason() string {
	var in struct {
		Reason string `json:"reason"`
	}
	_ = json.Unmarshal(a.Input, &in)
	return in.Reason
}

// AgentReport is the outcome of one run of one agent.
type AgentReport struct {
	Agent        string        `json:"agent"`
	Time         time.Time     `json:"time"`
	Model        string        `json:"model"`
	DryRun       bool          `json:"dry_run"`
	Summary      string        `json:"summary"`
	Actions      []AgentAction `json:"actions"`
	ToolCalls    int           `json:"tool_calls"`
	StopReason   string        `json:"stop_reason"`
	InputTokens  int64         `json:"input_tokens"`
	OutputTokens int64         `json:"output_tokens"`
}

// AgentRun is the stored record of one run.
type AgentRun struct {
	ID           int64
	Agent        string // the agent that ran, for example "claude"
	Time         time.Time
	Model        string
	DryRun       bool
	NAV          float64 // account value at the start of the run
	Summary      string
	StopReason   string
	Actions      json.RawMessage // the trading actions and their results, as JSON
	InputTokens  int64
	OutputTokens int64
}

// ParsedActions returns the run's trading actions.
func (r AgentRun) ParsedActions() []AgentAction {
	var out []AgentAction
	_ = json.Unmarshal(r.Actions, &out)
	return out
}

// Note is something an agent chose to remember.
type Note struct {
	ID    int64
	Agent string
	Time  time.Time
	Topic string
	Text  string
}
