// Package openai is the adapter that lets an OpenAI model act as a trading
// agent, through the Responses API.
package openai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"trading_agent/internal/entities"
)

// Provider is the name of this adapter's agent. It labels the agent's
// trades, runs and notes.
const Provider = "openai"

const defaultBaseURL = "https://api.openai.com/v1"

// Client talks to one OpenAI model.
type Client struct {
	baseURL string
	key     string
	model   string
	http    *http.Client
}

// ClientConfig holds the settings of the adapter.
type ClientConfig struct {
	BaseURL string // empty for the OpenAI API
	APIKey  string
	Model   string
}

// NewClient returns the adapter for the given OpenAI model.
func NewClient(cfg ClientConfig) *Client {
	base := cfg.BaseURL
	if base == "" {
		base = defaultBaseURL
	}
	return &Client{baseURL: strings.TrimRight(base, "/"), key: cfg.APIKey, model: cfg.Model, http: &http.Client{Timeout: 4 * time.Minute}}
}

func (o *Client) Provider() string { return Provider }
func (o *Client) Model() string    { return o.model }

type request struct {
	Model           string            `json:"model"`
	Input           []json.RawMessage `json:"input"`
	Tools           []tool            `json:"tools"`
	Reasoning       map[string]string `json:"reasoning"`
	MaxOutputTokens int               `json:"max_output_tokens"`
	Store           bool              `json:"store"`
}

type tool struct {
	Type        string         `json:"type"`
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
	Strict      bool           `json:"strict"`
}

type response struct {
	Status            string `json:"status"`
	IncompleteDetails *struct {
		Reason string `json:"reason"`
	} `json:"incomplete_details"`
	Output []json.RawMessage `json:"output"`
	Usage  struct {
		InputTokens  int64 `json:"input_tokens"`
		OutputTokens int64 `json:"output_tokens"`
	} `json:"usage"`
}

// item is the part of an output item that the loop reads.
type item struct {
	Type      string `json:"type"`
	CallID    string `json:"call_id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
	Content   []struct {
		Type    string `json:"type"`
		Text    string `json:"text"`
		Refusal string `json:"refusal"`
	} `json:"content"`
}

// strictTool converts a tool to the form that makes the model follow the
// schema exactly: every field is listed as required, and a field that is
// optional for us may be null instead.
func strictTool(t entities.Tool) tool {
	props := make(map[string]any, len(t.Properties))
	for name, schema := range t.Properties {
		if s, ok := schema.(map[string]any); ok && !slices.Contains(t.Required, name) {
			s = maps.Clone(s)
			if typ, ok := s["type"].(string); ok {
				s["type"] = []string{typ, "null"}
			}
			schema = s
		}
		props[name] = schema
	}
	return tool{
		Type: "function", Name: t.Name, Description: t.Description, Strict: true,
		Parameters: map[string]any{
			"type": "object", "properties": props,
			"required": slices.Sorted(maps.Keys(props)), "additionalProperties": false,
		},
	}
}

func rawItem(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

// Think sends the conversation to the model and runs its tool calls until the
// model finishes. Nothing is stored at OpenAI: every request carries the whole
// conversation, with the model's own output items returned unchanged.
func (o *Client) Think(ctx context.Context, in entities.ModelRequest, call entities.ToolFunc) (entities.ModelOutcome, error) {
	req := request{
		Model: o.model,
		Input: []json.RawMessage{
			rawItem(map[string]string{"role": "developer", "content": in.System}),
			rawItem(map[string]string{"role": "user", "content": in.Prompt}),
		},
		Reasoning:       map[string]string{"effort": "medium"},
		MaxOutputTokens: 25000, // covers the model's reasoning and its reply
	}
	for _, t := range in.Tools {
		req.Tools = append(req.Tools, strictTool(t))
	}

	var out entities.ModelOutcome
	for turn := 1; ; turn++ {
		resp, err := o.send(ctx, req)
		if err != nil {
			out.StopReason = entities.StopError
			return out, fmt.Errorf("openai request: %w", err)
		}
		out.InputTokens += resp.Usage.InputTokens
		out.OutputTokens += resp.Usage.OutputTokens

		var text, refusals []string
		var calls []item
		for _, raw := range resp.Output {
			var it item
			if err := json.Unmarshal(raw, &it); err != nil {
				continue
			}
			switch it.Type {
			case "function_call":
				calls = append(calls, it)
			case "message":
				for _, part := range it.Content {
					switch part.Type {
					case "output_text":
						text = append(text, part.Text)
					case "refusal":
						refusals = append(refusals, part.Refusal)
					}
				}
			}
		}
		out.Text = strings.TrimSpace(strings.Join(text, "\n"))

		// A reply that was cut off or declined must not run tools. Open
		// trades keep their stops at the broker.
		if resp.Status != "completed" {
			out.StopReason = resp.Status
			if resp.IncompleteDetails != nil && resp.IncompleteDetails.Reason != "" {
				out.StopReason = resp.IncompleteDetails.Reason
			}
			if out.StopReason == "" {
				out.StopReason = "unknown"
			}
			return out, nil
		}
		if len(refusals) > 0 {
			out.StopReason = "refusal"
			if out.Text == "" {
				out.Text = "The model declined: " + strings.Join(refusals, " ")
			}
			return out, nil
		}
		if len(calls) == 0 {
			out.StopReason = entities.StopEnd
			return out, nil
		}
		if turn >= in.MaxTurns {
			out.StopReason = entities.StopTurnLimit
			return out, nil
		}
		req.Input = append(req.Input, resp.Output...)
		for _, c := range calls {
			res, _ := call(ctx, c.Name, json.RawMessage(c.Arguments))
			req.Input = append(req.Input, rawItem(map[string]string{"type": "function_call_output", "call_id": c.CallID, "output": res}))
		}
	}
}

// send posts one request. A request to the model changes nothing at the
// broker, so a busy or failing server is tried again.
func (o *Client) send(ctx context.Context, req request) (*response, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	var last error
	for attempt := range 3 {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(time.Duration(attempt) * 2 * time.Second):
			}
		}
		resp, retry, err := o.post(ctx, body)
		if err == nil {
			return resp, nil
		}
		last = err
		if !retry {
			break
		}
	}
	return nil, last
}

func (o *Client) post(ctx context.Context, body []byte) (resp *response, retry bool, err error) {
	if o.key == "" {
		return nil, false, errors.New("OPENAI_API_KEY is not set")
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, o.baseURL+"/responses", bytes.NewReader(body))
	if err != nil {
		return nil, false, err
	}
	httpReq.Header.Set("Authorization", "Bearer "+o.key)
	httpReq.Header.Set("Content-Type", "application/json")
	res, err := o.http.Do(httpReq)
	if err != nil {
		return nil, ctx.Err() == nil, err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if err != nil {
		return nil, ctx.Err() == nil, err
	}
	if res.StatusCode != http.StatusOK {
		var e struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		_ = json.Unmarshal(data, &e)
		msg := e.Error.Message
		if msg == "" {
			msg = strings.TrimSpace(string(data[:min(len(data), 300)]))
		}
		return nil, res.StatusCode == http.StatusTooManyRequests || res.StatusCode >= 500, fmt.Errorf("status %d: %s", res.StatusCode, msg)
	}
	var parsed response
	if err := json.Unmarshal(data, &parsed); err != nil {
		return nil, false, fmt.Errorf("unreadable reply: %w", err)
	}
	return &parsed, false, nil
}
