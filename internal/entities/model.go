package entities

import (
	"context"
	"encoding/json"
)

// Stop reasons that mean the same for every model provider.
const (
	StopEnd       = "end_turn"   // the model finished and wrote its report
	StopTurnLimit = "turn_limit" // the run reached its limit of requests
	StopError     = "error"      // a request to the model failed
)

// Tool describes one tool in a form every model provider can use.
type Tool struct {
	Name        string
	Description string
	Properties  map[string]any // JSON schema of each input field
	Required    []string
}

// ToolFunc runs one tool call. It returns the text for the model and whether
// the call failed.
type ToolFunc func(ctx context.Context, name string, input json.RawMessage) (out string, failed bool)

// ModelRequest is one decision cycle handed to a model.
type ModelRequest struct {
	System   string // the standing instructions
	Prompt   string // the first message: the state of the account
	Tools    []Tool
	MaxTurns int // the most requests to the model in this cycle
}

// ModelOutcome is what a model produced in one decision cycle.
type ModelOutcome struct {
	Text         string // the final report
	StopReason   string
	InputTokens  int64
	OutputTokens int64
}
