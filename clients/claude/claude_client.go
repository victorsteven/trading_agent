// Package claude is the adapter that lets a Claude model act as a trading
// agent, through the Anthropic Messages API.
package claude

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/anthropics/anthropic-sdk-go/v2"

	"trading_agent/internal/entities"
)

// Provider is the name of this adapter's agent. It labels the agent's
// trades, runs and notes.
const Provider = "claude"

// Client talks to one Claude model.
type Client struct {
	client anthropic.Client
	model  string
}

// ClientConfig holds the settings of the adapter.
type ClientConfig struct {
	// API is the Anthropic client. Its zero configuration reads
	// ANTHROPIC_API_KEY, or an "ant auth login" sign-in.
	API   anthropic.Client
	Model string
}

// NewClient returns the adapter for the given Claude model.
func NewClient(cfg ClientConfig) *Client {
	return &Client{client: cfg.API, model: cfg.Model}
}

func (c *Client) Provider() string { return Provider }
func (c *Client) Model() string    { return c.model }

// Think sends the conversation to the model and runs its tool calls until the
// model finishes.
func (c *Client) Think(ctx context.Context, req entities.ModelRequest, call entities.ToolFunc) (entities.ModelOutcome, error) {
	params := anthropic.BetaMessageNewParams{
		Model:        c.model,
		MaxTokens:    16000,
		System:       []anthropic.BetaTextBlockParam{{Text: req.System}},
		Messages:     []anthropic.BetaMessageParam{anthropic.NewBetaUserMessage(anthropic.NewBetaTextBlock(req.Prompt))},
		OutputConfig: anthropic.BetaOutputConfigParam{Effort: anthropic.BetaOutputConfigEffortMedium},
		// The conversation grows by one turn per request: cache the part
		// that was already sent.
		CacheControl: anthropic.NewBetaCacheControlEphemeralParam(),
	}
	for _, t := range req.Tools {
		params.Tools = append(params.Tools, anthropic.BetaToolUnionParam{OfTool: &anthropic.BetaToolParam{
			Name:        t.Name,
			Description: anthropic.String(t.Description),
			InputSchema: anthropic.BetaToolInputSchemaParam{Properties: t.Properties, Required: t.Required},
		}})
	}
	if supportsFallback(c.model) {
		// If a safety classifier declines a request, another model answers
		// it inside the same call.
		params.Betas = []anthropic.AnthropicBeta{anthropic.AnthropicBetaServerSideFallback2026_07_01}
		params.Fallbacks = anthropic.BetaFallbacksParamOfDefault()
	}

	var out entities.ModelOutcome
	for turn := 1; ; turn++ {
		resp, err := c.client.Beta.Messages.New(ctx, params)
		if err != nil {
			out.StopReason = entities.StopError
			return out, fmt.Errorf("claude request: %w", err)
		}
		out.InputTokens += resp.Usage.InputTokens + resp.Usage.CacheReadInputTokens + resp.Usage.CacheCreationInputTokens
		out.OutputTokens += resp.Usage.OutputTokens
		out.StopReason = string(resp.StopReason)
		params.Messages = append(params.Messages, resp.ToParam())

		var text []string
		var calls []anthropic.BetaToolUseBlock
		for _, block := range resp.Content {
			switch b := block.AsAny().(type) {
			case anthropic.BetaTextBlock:
				text = append(text, b.Text)
			case anthropic.BetaToolUseBlock:
				calls = append(calls, b)
			}
		}

		switch resp.StopReason {
		case anthropic.BetaStopReasonToolUse:
			if turn >= req.MaxTurns {
				out.StopReason = entities.StopTurnLimit
				return out, nil
			}
			results := make([]anthropic.BetaContentBlockParamUnion, 0, len(calls))
			for _, tc := range calls {
				res, failed := call(ctx, tc.Name, json.RawMessage(tc.JSON.Input.Raw()))
				results = append(results, anthropic.NewBetaToolResultBlock(tc.ID, res, failed))
			}
			params.Messages = append(params.Messages, anthropic.NewBetaUserMessage(results...))
		case anthropic.BetaStopReasonPauseTurn:
			if turn >= req.MaxTurns {
				out.StopReason = entities.StopTurnLimit
				return out, nil
			}
			// The server paused a long turn: send the conversation again.
		default:
			// end_turn, or a stop that must not run tools (max_tokens,
			// refusal). Open trades keep their stops at the broker.
			out.Text = strings.TrimSpace(strings.Join(text, "\n"))
			return out, nil
		}
	}
}

// supportsFallback reports whether the model accepts the server-side refusal
// fallback parameter.
func supportsFallback(model string) bool {
	for _, prefix := range []string{"claude-opus-5", "claude-fable-5", "claude-sonnet-5-5", "claude-sonnet-5-6"} {
		if strings.HasPrefix(model, prefix) {
			return true
		}
	}
	return false
}
