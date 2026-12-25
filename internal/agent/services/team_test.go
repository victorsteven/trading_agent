package agentservices

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"trading_agent/clients/openai"

	agentrepositories "trading_agent/internal/agent/repositories"
)

// fakeOpenAI answers each Responses request with the next scripted reply and
// keeps the request bodies.
type fakeOpenAI struct {
	mu       sync.Mutex
	replies  []string
	requests []string
	auth     string
	status   int // when set, every request fails with this status
}

func oaCall(name, args string) string {
	return fmt.Sprintf(`{"status":"completed","output":[
		{"id":"rs_1","type":"reasoning","summary":[],"encrypted_content":"secret-%s"},
		{"id":"fc_1","type":"function_call","call_id":"call_%s","name":%q,"arguments":%q}],
		"usage":{"input_tokens":100,"output_tokens":20}}`, name, name, name, args)
}

func oaText(text string) string {
	return fmt.Sprintf(`{"status":"completed","output":[{"id":"msg_1","type":"message","role":"assistant",
		"content":[{"type":"output_text","text":%q,"annotations":[]}]}],"usage":{"input_tokens":150,"output_tokens":30}}`, text)
}

func (s *fakeOpenAI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	data, _ := io.ReadAll(r.Body)
	s.requests = append(s.requests, string(data))
	s.auth = r.Header.Get("Authorization")
	w.Header().Set("Content-Type", "application/json")
	if s.status != 0 {
		w.WriteHeader(s.status)
		w.Write([]byte(`{"error":{"message":"bad key"}}`))
		return
	}
	if r.URL.Path != "/responses" {
		w.WriteHeader(404)
		return
	}
	if len(s.requests) > len(s.replies) {
		w.Write([]byte(oaText("out of script")))
		return
	}
	w.Write([]byte(s.replies[len(s.requests)-1]))
}

// openAIAgent returns an agent with an OpenAI brain on the same broker and
// settings as the Claude agent from setup.
func openAIAgent(t *testing.T, like *AgentService, replies ...string) (*AgentService, *fakeOpenAI) {
	t.Helper()
	fake := &fakeOpenAI{replies: replies}
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	a := NewAgentService(AgentServiceDeps{
		Config: like.cfg, Broker: like.broker, AccountID: like.account, DryRun: like.dryRun,
		Model:  openai.NewClient(openai.ClientConfig{BaseURL: srv.URL, APIKey: "oa-key", Model: "gpt-test"}),
		Logger: slog.New(slog.DiscardHandler),
	})
	a.now = like.now
	return a, fake
}

func TestOpenAIAgentOpensTradeAndReports(t *testing.T) {
	broker := newBroker()
	claude, _ := setup(t, broker, false)
	a, fake := openAIAgent(t, claude,
		oaCall("get_price", `{"instrument":"EUR_USD"}`),
		// take_profit and risk_scale are optional: the strict schema sends null.
		oaCall("open_trade", `{"instrument":"EUR_USD","side":"long","stop_loss":1.1651,"take_profit":null,"risk_scale":null,"reason":"test"}`),
		oaText("Opened one long trade."))

	rep, err := a.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if rep.Agent != "openai" || rep.Model != "gpt-test" || rep.StopReason != "end_turn" || rep.Summary != "Opened one long trade." {
		t.Errorf("report = %+v", rep)
	}
	if rep.ToolCalls != 2 || len(rep.Actions) != 1 || rep.Actions[0].Rejected || rep.InputTokens != 350 || rep.OutputTokens != 70 {
		t.Errorf("report = %+v", rep)
	}
	if len(broker.orders) != 1 {
		t.Fatalf("orders = %d; want 1", len(broker.orders))
	}
	if tag, _ := broker.orders[0]["tradeClientExtensions"].(map[string]any); tag["tag"] != "openai" {
		t.Errorf("the order must carry the agent's name, got %v", broker.orders[0]["tradeClientExtensions"])
	}
	if _, has := broker.orders[0]["takeProfitOnFill"]; has {
		t.Error("a null take_profit must mean no take-profit")
	}
	if fake.auth != "Bearer oa-key" {
		t.Errorf("Authorization = %q", fake.auth)
	}

	var first struct {
		Model string `json:"model"`
		Store *bool  `json:"store"`
		Input []struct {
			Role string `json:"role"`
		} `json:"input"`
		Tools []struct {
			Type, Name string
			Strict     bool
			Parameters struct {
				Properties           map[string]map[string]any `json:"properties"`
				Required             []string                  `json:"required"`
				AdditionalProperties *bool                     `json:"additionalProperties"`
			}
		} `json:"tools"`
	}
	if err := json.Unmarshal([]byte(fake.requests[0]), &first); err != nil {
		t.Fatal(err)
	}
	if first.Model != "gpt-test" || first.Store == nil || *first.Store || len(first.Input) != 2 || first.Input[0].Role != "developer" || first.Input[1].Role != "user" {
		t.Errorf("first request: %s", fake.requests[0][:300])
	}
	for _, tool := range first.Tools {
		p := tool.Parameters
		if tool.Type != "function" || !tool.Strict || p.AdditionalProperties == nil || *p.AdditionalProperties || len(p.Required) != len(p.Properties) {
			t.Errorf("tool %s is not a strict function: %+v", tool.Name, tool)
		}
		if tool.Name == "open_trade" {
			if got := fmt.Sprint(p.Properties["take_profit"]["type"]); got != "[number null]" {
				t.Errorf("optional take_profit type = %s; want number or null", got)
			}
			if got := fmt.Sprint(p.Properties["stop_loss"]["type"]); got != "number" {
				t.Errorf("required stop_loss type = %s", got)
			}
		}
	}
	// The second request returns the model's own items unchanged, then the result.
	second := fake.requests[1]
	for _, want := range []string{`"encrypted_content":"secret-get_price"`, `"type":"function_call"`, `"type":"function_call_output"`, `"call_id":"call_get_price"`, "tradeable now: true"} {
		if !strings.Contains(second, want) {
			t.Errorf("second request lacks %s", want)
		}
	}
}

func TestOpenAIToolsDoNotRunWhenTheReplyWasCutOff(t *testing.T) {
	broker := newBroker()
	claude, _ := setup(t, broker, false)
	cut := strings.Replace(oaCall("open_trade", goodOrder), `"status":"completed"`, `"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"}`, 1)
	a, _ := openAIAgent(t, claude, cut)
	rep, err := a.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(broker.orders) != 0 || rep.ToolCalls != 0 || rep.StopReason != "max_output_tokens" || !strings.Contains(rep.Summary, "without a report") {
		t.Errorf("orders = %d, report = %+v", len(broker.orders), rep)
	}
}

func TestOpenAIRefusalStopsTheRun(t *testing.T) {
	claude, _ := setup(t, newBroker(), false)
	a, _ := openAIAgent(t, claude, `{"status":"completed","output":[{"type":"message","content":[{"type":"refusal","refusal":"I cannot help."}]}],"usage":{}}`)
	rep, _ := a.Run(context.Background())
	if rep.StopReason != "refusal" || !strings.Contains(rep.Summary, "I cannot help.") {
		t.Errorf("report = %+v", rep)
	}
}

func TestOpenAIRunStopsAtTheTurnLimit(t *testing.T) {
	claude, _ := setup(t, newBroker(), false)
	var replies []string
	for range maxTurns + 5 {
		replies = append(replies, oaCall("get_price", `{"instrument":"EUR_USD"}`))
	}
	a, fake := openAIAgent(t, claude, replies...)
	rep, err := a.Run(context.Background())
	if err != nil || rep.StopReason != "turn_limit" || len(fake.requests) != maxTurns {
		t.Errorf("err = %v, requests = %d, report = %+v", err, len(fake.requests), rep)
	}
}

func TestTwoAgentsShareTheLimits(t *testing.T) {
	broker := newBroker()
	broker.track = true
	store, err := agentrepositories.NewMemoryRepository(filepath.Join(t.TempDir(), "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	claude, fakeClaude := setup(t, broker, false, toolUse("open_trade", goodOrder), finalText("Claude is done.", "end_turn"))
	openai, fakeOA := openAIAgent(t, claude, oaCall("open_trade", goodOrder), oaText("OpenAI is done."))
	claude.memory = store
	openai.memory = store

	reports, err := RunAll(context.Background(), claude, openai)
	if err != nil {
		t.Fatal(err)
	}
	if len(reports) != 2 || reports[0].Agent != "claude" || reports[1].Agent != "openai" {
		t.Fatalf("reports = %+v", reports)
	}
	// Both asked for the same instrument at the same time: one trade only.
	if len(broker.orders) != 1 {
		t.Fatalf("orders = %d; want exactly 1 with one trade per instrument", len(broker.orders))
	}
	rejected := 0
	for _, r := range reports {
		if len(r.Actions) != 1 {
			t.Fatalf("%s actions = %+v", r.Agent, r.Actions)
		}
		if r.Actions[0].Rejected {
			rejected++
			if !strings.Contains(r.Actions[0].Result, "one trade per instrument") {
				t.Errorf("%s: %s", r.Agent, r.Actions[0].Result)
			}
		}
	}
	if rejected != 1 {
		t.Errorf("%d agents were rejected; want 1", rejected)
	}
	// Each agent is told about the other, and has its own record.
	if !strings.Contains(fakeClaude.requests[0], "another AI agent (openai)") || !strings.Contains(fakeOA.requests[0], "another AI agent (claude)") {
		t.Error("each agent's instructions must name the other agent")
	}
	for _, name := range []string{"claude", "openai"} {
		runs, _ := store.RecentRuns(context.Background(), name, 5)
		if len(runs) != 1 || runs[0].Agent != name {
			t.Errorf("%s runs in memory = %+v", name, runs)
		}
	}
}

func TestAnAgentManagesOnlyItsOwnTrades(t *testing.T) {
	broker := newBroker()
	trade := func(id, tag string) map[string]any {
		m := map[string]any{"id": id, "instrument": "EUR_USD", "currentUnits": "1000", "price": "1.16000",
			"stopLossOrder": map[string]string{"price": "1.15000"}}
		if tag != "" {
			m["clientExtensions"] = map[string]string{"tag": tag}
		}
		return m
	}
	broker.open = []map[string]any{trade("5", "claude"), trade("6", "openai"), trade("7", "")}
	claude, _ := setup(t, broker, false)
	a, fake := openAIAgent(t, claude,
		oaCall("close_trade", `{"trade_id":"5","reason":"not mine"}`),
		oaCall("move_stop_loss", `{"trade_id":"5","stop_loss":1.165,"reason":"not mine"}`),
		oaCall("close_trade", `{"trade_id":"6","reason":"mine"}`),
		oaCall("close_trade", `{"trade_id":"7","reason":"no owner"}`),
		oaText("done"))
	rep, err := a.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(broker.closedIDs, ","); got != "6,7" || len(broker.stopMoves) != 0 {
		t.Errorf("closed = %q, stop moves = %d; want only 6 and 7 closed", got, len(broker.stopMoves))
	}
	if !rep.Actions[0].Rejected || !rep.Actions[1].Rejected || !strings.Contains(rep.Actions[0].Result, "opened by the agent claude") {
		t.Errorf("actions = %+v", rep.Actions)
	}
	first := fake.requests[0]
	for _, want := range []string{"id 5:", "opened by claude", "opened by you", "no recorded owner"} {
		if !strings.Contains(first, want) {
			t.Errorf("the first message lacks %q", want)
		}
	}
}

func TestOneAgentFailingDoesNotStopTheOther(t *testing.T) {
	broker := newBroker()
	claude, _ := setup(t, broker, false, toolUse("open_trade", goodOrder), finalText("Claude is done.", "end_turn"))
	openai, fake := openAIAgent(t, claude)
	fake.status = 401

	reports, err := RunAll(context.Background(), claude, openai)
	if err == nil || !strings.Contains(err.Error(), "openai:") || !strings.Contains(err.Error(), "bad key") {
		t.Errorf("err = %v; want the openai failure", err)
	}
	if len(broker.orders) != 1 || reports[0].Summary != "Claude is done." {
		t.Errorf("claude must still trade: orders = %d, report = %+v", len(broker.orders), reports[0])
	}
	if reports[1] == nil || reports[1].StopReason != "error" || len(fake.requests) != 1 {
		t.Errorf("openai report = %+v, requests = %d (a bad key must not be retried)", reports[1], len(fake.requests))
	}
}
