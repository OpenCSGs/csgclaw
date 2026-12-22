package serve

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/auth"
	"csgclaw/internal/config"
	"csgclaw/internal/llm"
	agentruntime "csgclaw/internal/runtime"
	"csgclaw/internal/runtime/codex"
)

// Keep the real Codex model validation, but don't launch a native process.
type sandboxWorkerRuntime struct{ *codex.Runtime }

func (sandboxWorkerRuntime) CheckAvailability(context.Context) error { return nil }
func (sandboxWorkerRuntime) Provision(context.Context, agentruntime.ProvisionRequest) error {
	return nil
}

func (sandboxWorkerRuntime) New(_ context.Context, spec agentruntime.Spec) (agentruntime.Handle, error) {
	return agentruntime.Handle{RuntimeID: spec.RuntimeID, HandleID: spec.RuntimeID}, nil
}

func TestSandboxEgressWorkerChat(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	const placeholder = "csghub-egress-injected"
	var probes, chats atomic.Int32
	var reject atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+placeholder {
			t.Errorf("wrong sandbox authorization for %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/models":
			fmt.Fprint(w, `{"data":[{"id":"worker-model"}]}`)
		case "/v1/responses":
			probes.Add(1)
			fmt.Fprint(w, `{"id":"reply","object":"response","status":"completed","output":[]}`)
		case "/v1/chat/completions":
			chats.Add(1)
			if reject.Load() {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"hello"}}]}`)
		default:
			t.Errorf("unexpected platform request to %s", r.URL.Path)
			w.WriteHeader(http.StatusForbidden)
		}
	}))
	defer server.Close()
	t.Setenv("OPENCSG_SANDBOX_TYPE", "csgclaw")
	t.Setenv("CSGHUB_API_BASE_URL", server.URL)
	t.Setenv("CSGHUB_BASE_URL", server.URL)
	t.Setenv("CSGHUB_USER_TOKEN", placeholder)
	t.Setenv("CSGHUB_USER_NAME", "alice")
	t.Setenv("CSGHUB_USER_UUID", "id-1")
	t.Setenv("CSGCLAW_LLM_BASE_URL", server.URL+"/v1")
	t.Setenv("CSGCLAW_LLM_API_KEY", placeholder)

	cfg := config.Config{Server: config.ServerConfig{DeploymentMode: "csghub", ListenAddr: "127.0.0.1:18080", AccessToken: "local-test"}}
	svc, err := agent.NewControllerWithLLM(cfg.Models, cfg.Server, "", "", agent.WithRuntime(sandboxWorkerRuntime{codex.New(codex.Dependencies{})}))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, ".csgclaw", "config.toml")
	cfg, _, err = refreshStartupModelProviders(t.Context(), cfg, path, svc)
	if err != nil {
		t.Fatal(err)
	}
	status, err := auth.Default().Status(t.Context())
	if err != nil || !status.Authenticated || status.UserID != "alice" || status.UserUUID != "id-1" || status.AIGatewayBaseURL != server.URL+"/v1" {
		t.Fatalf("sandbox status = %+v, err = %v", status, err)
	}
	if p := cfg.Models.Providers["opencsg"]; p.Status != agent.ModelProviderStatusConnected || !slices.Contains(p.Models, "worker-model") {
		t.Fatalf("model catalog = %v, status = %q", p.Models, p.Status)
	}
	worker, err := svc.CreateWorker(t.Context(), agent.CreateAgentSpec{
		Name: "alice-worker", RuntimeKind: agent.RuntimeKindCodex,
		AgentProfile: agent.AgentProfile{Provider: agent.ProviderCSGHub, ModelProviderID: "opencsg", ModelID: "worker-model", ProfileComplete: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if probes.Load() != 1 {
		t.Fatalf("Worker model probes = %d", probes.Load())
	}
	service, err := newLLMService(cfg, svc)
	if err != nil {
		t.Fatal(err)
	}
	chat := func(ctx context.Context, want int) {
		t.Helper()
		body, code, _, err := service.ChatCompletions(ctx, worker.ID, []byte(`{"messages":[{"role":"user","content":"hi"}]}`))
		if err != nil || code != want || (want == http.StatusOK && !strings.Contains(string(body), "hello")) {
			t.Fatalf("chat status = %d, want %d, err = %v", code, want, err)
		}
	}
	chat(t.Context(), http.StatusOK)
	remote := llm.WithTaskProfile(t.Context(), agent.AgentProfile{
		Provider: agent.ProviderAPI, ModelProviderID: "remote", ModelID: "worker-model",
		BaseURL: server.URL + "/v1", APIKey: "stale-key",
	})
	chat(remote, http.StatusOK)
	reject.Store(true)
	chat(t.Context(), http.StatusUnauthorized)
	chat(remote, http.StatusUnauthorized)
	if chats.Load() != 4 {
		t.Fatalf("chat attempts = %d, want 4", chats.Load())
	}
	state, err := auth.DefaultPath()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(state)
	if err != nil || strings.Contains(string(data), placeholder) {
		t.Fatalf("expected state without sandbox credentials, err = %v", err)
	}
}
