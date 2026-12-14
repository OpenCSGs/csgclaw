package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/config"
	"csgclaw/internal/llm"
	agentruntime "csgclaw/internal/runtime"
	runtimecodex "csgclaw/internal/runtime/codex"
)

func TestAutoRouteAPIScope(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	const session = "CSG-Router-Session-Id"
	const id = "ses_11111111111111111111111111111111"
	const turn = "CSG-Router-Turn-Id"
	const tid = "turn_22222222222222222222222222222222"
	seen := make(chan [2]string, 1)
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen <- [2]string{r.Header.Get(session), r.Header.Get(turn)}
		w.Header().Set(turn, tid)
		w.Header().Set(session, id)
		io.WriteString(w, "{}")
	}))
	defer gateway.Close()
	t.Setenv("CSGHUB_AIGATEWAY_BASE_URL", gateway.URL+"/v1")
	profile := agent.AgentProfile{Provider: agent.ProviderAPI, ModelID: "auto", AutoProfile: "quality", BaseURL: gateway.URL + "/v1", APIKey: "fixture"}
	svc := llm.NewService(config.ModelConfig{}, nil)
	h := Handler{}
	send := func(t *testing.T, ctx context.Context, want string) {
		t.Helper()
		resp, err := svc.Responses(llm.WithTaskProfile(ctx, profile), "agent-route", []byte(`{"input":"hello"}`))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		expected := [2]string{}
		if want != "" {
			expected = [2]string{want, tid}
		}
		if got := <-seen; got != expected {
			t.Fatalf("route=%q, want %q", got, expected)
		}
	}
	req := httptest.NewRequestWithContext(t.Context(), "POST", "/responses", nil)
	req.Header.Set("X-Codex-Turn-Metadata", `{"thread_id":"thread","turn_id":"turn"}`)
	for range 2 {
		send(t, h.withLLMDiagnostic(req, "agent-route").Context(), "")
	}
	binding, reset := context.WithCancel(t.Context())
	defer reset()
	lookup := func(a, thread, turn string) (context.Context, string, context.Context) {
		if a != "agent-route" || thread != "thread" || turn != "turn" {
			t.Fatal("wrong native binding")
		}
		return t.Context(), "room", binding
	}
	ctx := llm.WithNativeRequestMetadata(t.Context(), "thread", "turn")
	scope := func() context.Context { return h.withAutoRouteScope(ctx, "agent-route", "thread", "turn", lookup) }
	send(t, scope(), "")
	send(t, scope(), id)
	// Identical external IDs on a replacement runtime must start clean.
	original := binding
	replacement, stop := context.WithCancel(t.Context())
	defer stop()
	binding = replacement
	send(t, scope(), "")
	reset()
	send(t, scope(), id)
	binding = original
	send(t, scope(), "")
	binding = nil
	send(t, scope(), "")
	binding = replacement
	send(t, scope(), id)

	t.Run("runtime without file tools", func(t *testing.T) {
		rt := startRouteRuntime(t, "agent-route", nil)
		h := Handler{svc: roomScopeRuntimeRecords{runtime: rt}}
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		thread, err := rt.EnsureSession(ctx, "runtime", "room")
		if err != nil {
			t.Fatal(err)
		}
		err = rt.PromptTurn(ctx, "runtime", runtimecodex.PromptRequest{
			SessionID: thread,
			Prompt:    []runtimecodex.PromptContentBlock{runtimecodex.TextBlock("hello")},
			OnAccepted: func() {
				defer cancel()
				send(t, h.withLLMDiagnostic(req, "agent-route").Context(), "")
				send(t, h.withLLMDiagnostic(req, "other").Context(), "")
				wrong := req.Clone(req.Context())
				wrong.Header.Set("X-Codex-Turn-Metadata", `{"thread_id":"thread","turn_id":"other"}`)
				send(t, h.withLLMDiagnostic(wrong, "agent-route").Context(), "")
				send(t, h.withLLMDiagnostic(req, "agent-route").Context(), id)
			},
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("prompt cancellation: %v", err)
		}
		send(t, h.withLLMDiagnostic(req, "agent-route").Context(), "")
	})
}

// Keep the real manager, Agent lookup and turn lifecycle. Only the native
// app-server process is replaced with a local JSON-RPC fixture.
func startRouteRuntime(t *testing.T, agentID string, completed <-chan struct{}) *runtimecodex.Runtime {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("app-server fixture requires a POSIX shell")
	}
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("app-server fixture requires /bin/sh")
	}
	dir := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(exe, filepath.Join(dir, "helper")); err != nil {
		t.Fatal(err)
	}
	// The subprocess waits for the simulated client to consume the final
	// answer before reporting completion. Cancellation tests omit this barrier.
	endpoint := "-"
	if completed != nil {
		barrier := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-completed:
				w.WriteHeader(http.StatusNoContent)
			case <-r.Context().Done():
			}
		}))
		t.Cleanup(barrier.Close)
		endpoint = barrier.URL
	}
	binary := filepath.Join(dir, "app-server")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\nexec ./helper -test.run=^TestAutoRouteServerProcess$ -- "+endpoint+" route-server\n"), 0700); err != nil {
		t.Fatal(err)
	}
	rt := runtimecodex.New(runtimecodex.Dependencies{})
	t.Cleanup(func() { rt.Close() })
	_, err = rt.SessionManager().Start(t.Context(), runtimecodex.SessionSpec{
		RuntimeID: "runtime", AgentID: agentID, BinaryPath: binary,
		RuntimeDir: dir, WorkspaceDir: dir, HomeDir: dir, StderrPath: filepath.Join(dir, "stderr"),
		Profile: agentruntime.Profile{ModelID: "auto"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return rt
}

func TestAutoRouteServerProcess(t *testing.T) {
	if os.Args[len(os.Args)-1] != "route-server" {
		return
	}
	endpoint := os.Args[len(os.Args)-2]
	turn := "turn"
	dec, enc := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout)
	for {
		var msg struct {
			ID     json.RawMessage
			Method string
		}
		if err := dec.Decode(&msg); err != nil {
			return
		}
		if msg.ID == nil {
			continue
		}
		result := map[string]any{}
		switch msg.Method {
		case "thread/start":
			result["threadId"] = "thread"
		case "turn/start":
			result["turnId"] = turn
		case "turn/interrupt":
			io.WriteString(os.Stdout, `{"jsonrpc":"2.0","method":"turn/completed","params":{"threadId":"thread","turn":{"id":"`+turn+`","status":"interrupted"}}}`+"\n")
		}
		if err := enc.Encode(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": result}); err != nil {
			t.Fatal(err)
		}
		if msg.Method == "turn/start" && endpoint != "-" {
			client := http.Client{Timeout: 10 * time.Second}
			resp, err := client.Get(endpoint)
			if err != nil {
				return
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusNoContent {
				return
			}
			io.WriteString(os.Stdout, `{"jsonrpc":"2.0","method":"turn/completed","params":{"threadId":"thread","turn":{"id":"`+turn+`","status":"completed"}}}`+"\n")
			turn = "followup"
		}
	}
}
