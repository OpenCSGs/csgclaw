package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/config"
	"csgclaw/internal/llm"
	runtimecodex "csgclaw/internal/runtime/codex"
)

const (
	routeS1      = "ses_11111111111111111111111111111111"
	routeS2      = "ses_22222222222222222222222222222222"
	routeT1      = "turn_11111111111111111111111111111111"
	routeT2      = "turn_22222222222222222222222222222222"
	routeSession = "CSG-Router-Session-Id"
	routeTurn    = "CSG-Router-Turn-Id"
	routeTier    = "CSG-Router-Auto-Profile"
)

type routeStep struct {
	input, want, reply, call string
	fixed, truncate          bool
	entered, release         chan struct{}
}

// Only symbolic IDs and allowlisted labels appear in comparisons.
func routeLabel(h http.Header, key string) string {
	values := h.Values(key)
	if len(values) == 0 {
		return "-"
	}
	if len(values) == 1 {
		switch values[0] {
		case routeS1:
			return "S1"
		case routeS2:
			return "S2"
		case routeT1:
			return "T1"
		case routeT2:
			return "T2"
		case "quality", "balanced", "economy":
			return values[0]
		}
	}
	return "unexpected"
}

type routeItem struct {
	Type      string          `json:"type,omitempty"`
	Role      string          `json:"role,omitempty"`
	Content   json.RawMessage `json:"content,omitempty"`
	Name      string          `json:"name,omitempty"`
	Arguments string          `json:"arguments,omitempty"`
	CallID    string          `json:"call_id,omitempty"`
	Output    string          `json:"output,omitempty"`
}

func routeGateway(t *testing.T, role, tier string, stream bool, steps []routeStep) agent.AgentProfile {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CODEX_HOME", t.TempDir())
	var count atomic.Int32
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := int(count.Add(1))
		if n > len(steps) {
			t.Errorf("%s step=%d want=end got=request", role, n)
			w.WriteHeader(400)
			return
		}
		step := steps[n-1]
		var body struct {
			Model  string
			Stream *bool
			Input  []routeItem
			Tools  []struct{ Type, Name string }
		}
		if r.Method != "POST" || r.URL.Path != "/v1/responses" || json.NewDecoder(r.Body).Decode(&body) != nil || len(body.Input) == 0 || body.Stream == nil {
			t.Errorf("%s step=%d want=Responses POST with input and stream got=invalid", role, n)
			w.WriteHeader(400)
			return
		}
		model, profile := "auto", tier
		if step.fixed {
			model, profile = "fixed", "-"
		}
		input := body.Input[len(body.Input)-1]
		kind := "unexpected"
		tool := strings.HasPrefix(step.input, "call")
		if !tool && input.Role == "user" && string(input.Content) == fmt.Sprintf("%q", step.input) {
			kind = step.input
		}
		if tool && input.Type == "function_call_output" && input.CallID == step.input && input.Output == "read-only goal" && len(body.Input) >= 2 {
			prev := body.Input[len(body.Input)-2]
			if prev.Type == "function_call" && prev.Name == "get_goal" && prev.CallID == input.CallID {
				kind = step.input
			}
		}
		actualModel := body.Model
		if actualModel != "auto" && actualModel != "fixed" {
			actualModel = "unexpected"
		}
		want := fmt.Sprintf("%s %s %s stream=%t %s", step.want, model, profile, stream, step.input)
		got := fmt.Sprintf("%s/%s %s %s stream=%t %s", routeLabel(r.Header, routeSession), routeLabel(r.Header, routeTurn), actualModel, routeLabel(r.Header, routeTier), *body.Stream, kind)
		t.Logf("%s step=%d want=[%s] got=[%s]", role, n, want, got)
		if got != want || len(body.Tools) != 1 || body.Tools[0].Name != "get_goal" || body.Tools[0].Type != "function" {
			t.Errorf("%s step=%d request or get_goal mismatch", role, n)
			w.WriteHeader(400)
			return
		}
		if step.entered != nil {
			close(step.entered)
			select {
			case <-step.release:
			case <-r.Context().Done():
				return
			}
		}
		session, turn, _ := strings.Cut(step.reply, "/")
		ids := map[string]string{"S1": routeS1, "S2": routeS2, "T1": routeT1, "T2": routeT2, "bad": "bad"}
		w.Header().Set(routeSession, ids[session])
		w.Header().Set(routeTurn, ids[turn])
		item := routeItem{Type: "message", Role: "assistant", Content: json.RawMessage(`[{"type":"output_text","text":"done"}]`)}
		if step.call != "" {
			item = routeItem{Type: "function_call", Name: "get_goal", Arguments: "{}", CallID: step.call}
		}
		payload, _ := json.Marshal(map[string]any{
			"id": fmt.Sprintf("resp_%d", n), "status": "completed",
			"model": model, "routed_model": "mock-v2",
			"usage":  map[string]int{"input_tokens": 10, "output_tokens": 2},
			"output": []routeItem{item},
		})
		if stream {
			w.Header().Set("Content-Type", "text/event-stream")
			if step.truncate {
				w.Header().Set("Content-Length", "4096")
				io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"x\"}\n\n")
				return
			}
			fmt.Fprintf(w, "data: {\"type\":\"response.completed\",\"response\":%s}\n\n", payload)
		} else {
			w.Header().Set("Content-Type", "application/json")
			w.Write(payload)
		}
	}))
	t.Cleanup(func() {
		gateway.Close()
		if n := int(count.Load()); n != len(steps) {
			t.Errorf("%s want=%d requests got=%d", role, len(steps), n)
		}
	})
	base := gateway.URL + "/v1"
	t.Setenv("CSGHUB_AIGATEWAY_BASE_URL", base)
	return agent.AgentProfile{Provider: agent.ProviderAPI, ModelID: "auto", AutoProfile: tier, BaseURL: base, APIKey: "synthetic-only"}
}

func routeBody(input []routeItem, stream bool) []byte {
	raw, _ := json.Marshal(map[string]any{"input": input, "stream": stream, "tools": []any{map[string]any{"type": "function", "name": "get_goal", "parameters": map[string]string{"type": "object"}}}})
	return raw
}

func routeUser(prompt string) routeItem {
	raw, _ := json.Marshal(prompt)
	return routeItem{Role: "user", Content: raw}
}

// Offline entry point for local and CI runs (POSIX shell and Go required):
// go test ./internal/api -run AutoRoute -count=3 -v
func TestAutoRouteToolLoop(t *testing.T) {
	for role, id := range map[string]string{"manager": agent.ManagerUserID, "worker": "agent-worker"} {
		for _, stream := range []bool{false, true} {
			for _, tier := range []string{"economy", "balanced", "quality"} {
				t.Run(fmt.Sprintf("%s/stream=%t/%s", role, stream, tier), func(t *testing.T) {
					runRouteToolLoop(t, role, id, tier, stream)
				})
			}
		}
	}
}

func runRouteToolLoop(t *testing.T, role, id, tier string, stream bool) {
	steps := []routeStep{
		{input: "first", want: "-/-", reply: "S1/T1", call: "call1"},
		{input: "call1", want: "S1/T1", reply: "S1/T1", call: "call2"},
		{input: "call2", want: "S1/T1", reply: "S1/T1"},
		{input: "next", want: "S1/-", reply: "S1/T2", call: "call3"},
		{input: "call3", want: "S1/T2", reply: "S1/T2"},
	}
	profile := routeGateway(t, role, tier, stream, steps)
	completed := make(chan struct{}, 1)
	rt := startRouteRuntime(t, id, completed)
	h := Handler{svc: roomScopeRuntimeRecords{runtime: rt}, llm: llm.NewService(config.ModelConfig{}, nil)}
	ctx, stop := context.WithTimeout(t.Context(), 15*time.Second)
	defer stop()
	thread, err := rt.EnsureSession(ctx, "runtime", "room")
	if err != nil {
		t.Fatal("session startup failed")
	}
	var logs routeLogs
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(old)
	var history []routeItem
	for i, prompt := range []string{"first", "next"} {
		turn := []string{"turn", "followup"}[i]
		history = append(history, routeUser(prompt))
		runClient := func() error {
			for range 3 {
				req := httptest.NewRequestWithContext(llm.WithTaskProfile(ctx, profile), "POST", "/responses", bytes.NewReader(routeBody(history, stream)))
				req.Header.Set("X-Codex-Turn-Metadata", fmt.Sprintf(`{"thread_id":%q,"turn_id":%q}`, thread, turn))
				rec := httptest.NewRecorder()
				h.handleBotLLMResponses(rec, req, id)
				if rec.Code != 200 {
					return fmt.Errorf("want=200 got=%d", rec.Code)
				}
				raw := rec.Body.Bytes()
				if stream {
					var event struct {
						Type     string
						Response json.RawMessage
					}
					if json.Unmarshal(bytes.TrimSpace(bytes.TrimPrefix(raw, []byte("data: "))), &event) != nil || event.Type != "response.completed" {
						return errors.New("expected completed SSE event")
					}
					raw = event.Response
				}
				var response struct{ Output []routeItem }
				if json.Unmarshal(raw, &response) != nil || len(response.Output) != 1 {
					return errors.New("expected one output")
				}
				item := response.Output[0]
				history = append(history, item)
				if item.Type == "message" && item.Role == "assistant" && string(item.Content) == `[{"type":"output_text","text":"done"}]` {
					return nil
				}
				if item.Type != "function_call" || item.Name != "get_goal" || item.Arguments != "{}" || item.CallID == "" {
					return errors.New("expected get_goal or final answer")
				}
				// The simulated client supplies the deterministic get_goal result.
				history = append(history, routeItem{Type: "function_call_output", CallID: item.CallID, Output: "read-only goal"})
			}
			return errors.New("missing final answer")
		}
		var clientErr error
		err := rt.PromptTurn(ctx, "runtime", runtimecodex.PromptRequest{
			SessionID: thread,
			Prompt:    []runtimecodex.PromptContentBlock{runtimecodex.TextBlock(prompt)},
			OnAccepted: func() {
				// PromptTurn calls this synchronously before waiting for turn/completed.
				// Always release the fixture, even on the first protocol mismatch.
				defer func() { completed <- struct{}{} }()
				clientErr = runClient()
			}})
		if clientErr != nil {
			t.Fatalf("%s %s: %v", role, turn, clientErr)
		}
		if err != nil {
			t.Fatalf("%s %s native turn did not stop cleanly", role, turn)
		}
	}
	checkRouteUsage(t, &logs, role, tier, len(steps))
}

type routeLogs struct {
	mu   sync.Mutex
	data bytes.Buffer
}

func (l *routeLogs) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.data.Write(p)
}
func (l *routeLogs) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.data.String()
}

func checkRouteUsage(t *testing.T, logs *routeLogs, role, tier string, want int) {
	t.Helper()
	n := 0
	for line := range strings.Lines(logs.String()) {
		var row struct {
			Msg         string
			Observation map[string]any
		}
		if json.Unmarshal([]byte(line), &row) != nil || row.Msg != "model.usage" {
			continue
		}
		n++
		for key, value := range map[string]any{"role": role, "tier": tier, "request_model": "auto", "reported_model": "auto", "routed_model": "mock-v2", "status": "completed", "input_total": float64(10)} {
			if row.Observation[key] != value {
				t.Fatalf("%s step=%d simulated %s want=%v got=missing or different", role, n, key, value)
			}
		}
	}
	if n != want {
		t.Fatalf("%s simulated observations want=%d got=%d", role, want, n)
	}
}

// Exercise recovery on one shared service. A delivered stream may only be
// replayed explicitly by its caller, never silently by the transport.
func TestAutoRouteRecovery(t *testing.T) {
	for role, id := range map[string]string{"manager": agent.ManagerUserID, "worker": "agent-worker"} {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/stream=%t", role, stream), func(t *testing.T) {
				runRouteRecovery(t, role, id, stream)
			})
		}
	}
}

func runRouteRecovery(t *testing.T, role, id string, stream bool) {
	entered, release := make(chan struct{}), make(chan struct{})
	steps := []routeStep{
		{input: "interrupt", want: "-/-", reply: "S1/T1", truncate: stream},
		{input: "interrupt", want: "S1/T1", reply: "bad/T2"},
		{input: "bad-turn", want: "S1/T1", reply: "S1/bad"},
		{input: "fixed", want: "-/-", fixed: true, reply: "S2/T2"},
		{input: "after-fixed", want: "S1/T1", reply: "S1/T1"},
		{input: "late", want: "S1/T1", reply: "S1/T1", entered: entered, release: release},
		{input: "other", want: "-/-", reply: "S2/T2"},
		{input: "winner", want: "S1/T1", reply: "S1/T2"},
		{input: "after-late", want: "S1/T2", reply: "S1/T2"},
		{input: "other-again", want: "S2/T2", reply: "S2/T2"},
		{input: "reset", want: "-/-", reply: "S2/T2"},
		{input: "after-reset", want: "S2/T2", reply: "S2/T2"},
	}
	if !stream {
		steps[0].input = "seed"
		steps[1].input = "bad-session"
	}
	profile := routeGateway(t, role, "balanced", stream, steps)
	svc := llm.NewService(config.ModelConfig{}, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	binding, reset := context.WithCancel(ctx)
	defer reset()
	send := func(thread, prompt string) error {
		p := profile
		if prompt == "fixed" {
			p.ModelID = "fixed"
		}
		req := llm.WithNativeRequestMetadata(ctx, thread, "turn")
		req = llm.WithAutoRouteScope(req, ctx, "room", binding)
		resp, err := svc.Responses(llm.WithTaskProfile(req, p), id, routeBody([]routeItem{routeUser(prompt)}, stream))
		if err != nil {
			return errors.New("request failed")
		}
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		if resp.StatusCode != 200 {
			return fmt.Errorf("status %d", resp.StatusCode)
		}
		if !stream {
			var response struct{ Status string }
			if err != nil || json.Unmarshal(data, &response) != nil || response.Status != "completed" {
				return errors.New("missing completed response")
			}
			return nil
		}
		if prompt == "interrupt" && err != nil && bytes.Contains(data, []byte("response.output_text.delta")) {
			return io.ErrUnexpectedEOF
		}
		if err != nil || !bytes.Contains(data, []byte("response.completed")) {
			return errors.New("missing completed stream")
		}
		return nil
	}
	complete := func(thread, prompt string) {
		t.Helper()
		if err := send(thread, prompt); err != nil {
			t.Fatalf("%s %s want=completed got=%v", role, prompt, err)
		}
	}
	if !stream {
		complete("a", "seed")
	} else if err := send("a", "interrupt"); err != io.ErrUnexpectedEOF {
		t.Fatalf("%s interrupt want=truncated stream after delta got=%v", role, err)
	}
	for _, prompt := range []string{steps[1].input, "bad-turn", "fixed", "after-fixed"} {
		complete("a", prompt)
	}
	late := make(chan error, 1)
	go func() { late <- send("a", "late") }()
	select {
	case <-entered:
	case err := <-late:
		t.Fatalf("%s late missing barrier: %v", role, err)
	case <-ctx.Done():
		t.Fatalf("%s late barrier timeout", role)
	}
	complete("b", "other")
	complete("a", "winner")
	close(release)
	if err := <-late; err != nil {
		t.Fatalf("%s late response: %v", role, err)
	}
	complete("a", "after-late")
	complete("b", "other-again")
	reset()
	// The new binding has a distinct Done channel. The service checks it
	// under lock on dispatch even if the old cancellation callback is pending.
	binding, cancelNew := context.WithCancel(ctx)
	defer cancelNew()
	complete("a", "reset")
	complete("a", "after-reset")
}
