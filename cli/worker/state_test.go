package worker

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"csgclaw/cli/command"
	"csgclaw/internal/agentengine"
	"csgclaw/internal/agentengine/agents"
	"csgclaw/internal/app"
	"csgclaw/internal/app/runtimewiring"
	"csgclaw/internal/config"
	"csgclaw/internal/localstore"
	"csgclaw/internal/participant"
)

func workerHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	return filepath.Join(home, config.AppDirName)
}

func TestWorkerAndServeUseTheSameRegistry(t *testing.T) {
	root := workerHome(t)
	path := filepath.Join(root, config.StateFileName)
	if err := localstore.WriteSection(path, "participants", map[string]string{"owner": "retained"}); err != nil {
		t.Fatal(err)
	}

	ctrl, err := runtimewiring.NewLocalController(config.Config{}, "", agents.WithPreservedModelDefaults())
	if err != nil {
		t.Fatal(err)
	}
	defer ctrl.Close()
	home, err := ctrl.RuntimeHost().AgentHome("managed_test")
	if err != nil || home != filepath.Join(root, "agents", "agent-managed_test") {
		t.Fatalf("Agent home %q: %v", home, err)
	}

	if _, err := ctrl.Models().SetCreationDefault(agents.CreationModelDefaultRequest{Kind: "agent"}); err != nil {
		t.Fatal(err)
	}
	var initial map[string]json.RawMessage
	if ok, err := localstore.ReadSection(path, "agents", &initial); err != nil || !ok || initial["items"] == nil {
		t.Fatalf("first write did not create root agents.items: %v", err)
	}
	if err := localstore.WriteSection(path, "agents", json.RawMessage(`{"items":[{"id":"agent-managed_test","name":"managed_test","role":"worker","runtime":{"kind":"codex","state":"stopped"}}]}`)); err != nil {
		t.Fatal(err)
	}
	if err := ctrl.Reload(); err != nil {
		t.Fatal(err)
	}
	if _, err := ctrl.SetDesiredState("managed_test", agents.DesiredStateRunning, false); err != nil {
		t.Fatal(err)
	}
	var state struct {
		Version int
		Agents  struct {
			Items []struct {
				ID      string
				Runtime map[string]any
			}
		}
		Participants map[string]string
		Runtimes     json.RawMessage
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &state); err != nil {
		t.Fatal(err)
	}
	if state.Version != 1 || state.Participants["owner"] != "retained" || state.Runtimes != nil || len(state.Agents.Items) != 1 ||
		state.Agents.Items[0].ID != "agent-managed_test" || state.Agents.Items[0].Runtime["kind"] != "codex" {
		t.Fatalf("unexpected state: %s", data)
	}
	if reason, ok := localstore.DetectOutdatedStore(root); ok {
		t.Fatal(reason)
	}
	if notice, err := localstore.ResetOutdatedStore(root, nil); err != nil || notice != nil {
		t.Fatalf("reset on serve: %+v, %v", notice, err)
	}
	serve, err := runtimewiring.NewLocalController(config.Config{}, "")
	if err != nil {
		t.Fatal(err)
	}
	defer serve.Close()
	if got, ok := serve.Agent("managed_test"); !ok || got.DesiredState != agents.DesiredStateRunning || got.RuntimeID != "rt-agent-managed_test" {
		t.Fatalf("serve could not reload Agent: %+v", got)
	}
}

func TestWorkerAndServeExcludeConcurrentWriters(t *testing.T) {
	workerHome(t)
	lock, err := app.AcquireInstanceLock()
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	t.Setenv("AGENT_WORKER_TOKEN", "fixture")
	err = NewCmd().Run(t.Context(), &command.Context{Stderr: io.Discard}, []string{"--computer", "computer_test", "--url", "ws://127.0.0.1:1"}, command.GlobalOptions{})
	if !errors.Is(err, app.ErrAlreadyRunning) {
		t.Fatalf("second writer got %v", err)
	}
}

func TestWorkerRejectsManagerAndLocalNameCollisions(t *testing.T) {
	root := workerHome(t)
	path := filepath.Join(root, config.StateFileName)
	if err := localstore.WriteSection(path, "agents", json.RawMessage(`{"items":[{"id":"agent-local","name":"managed_test","role":"worker","instructions":"unchanged","runtime":{"kind":"codex"}}]}`)); err != nil {
		t.Fatal(err)
	}
	ctrl, err := runtimewiring.NewLocalController(config.Config{}, "", agents.WithPreservedModelDefaults())
	if err != nil {
		t.Fatal(err)
	}
	defer ctrl.Close()
	exec := executor{engine: agentengine.New(ctrl)}
	for _, id := range []string{"manager", "agent-manager", "u-manager", "managed_test", ".", "..", "agent-a/b"} {
		if err := exec.apply(t.Context(), agentSpec{ID: id, Adapter: "codex", Instructions: "unexpected"}); err == nil {
			t.Errorf("accepted %q", id)
		}
	}
	if got, ok := ctrl.Agent("local"); !ok || got.Instructions != "unchanged" {
		t.Fatal("local Agent was changed")
	}
}

func TestWorkerModelAfterServeSavedTheProviderCatalog(t *testing.T) {
	root := workerHome(t)
	path := filepath.Join(root, config.StateFileName)
	catalog := config.LLMConfig{Providers: map[string]config.ProviderConfig{
		"local":   {BaseURL: "http://localhost:9900/v1", Models: []string{"chat", "other"}, APIKey: "fixture"},
		"gateway": {BaseURL: "http://localhost:9910/v1", Models: []string{"deployed"}, APIKey: "fixture"},
	}}
	if err := config.SaveModels(path, catalog); err != nil {
		t.Fatal(err)
	}
	if err := localstore.WriteSection(path, "agents", json.RawMessage(`{"model_defaults":{"model_provider_id":"local","model_id":"chat"},"items":[]}`)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, config.ConfigFileName), []byte("[server]\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadDefault()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ selector, want string }{
		{"", "local.chat"},
		{"gateway.deployed", "gateway.deployed"},
		{"gateway.missing", ""},
	} {
		cfg.Models.Default = tc.selector
		ctrl, err := runtimewiring.NewLocalController(cfg, "", agents.WithPreservedModelDefaults())
		if err != nil {
			t.Fatal(err)
		}
		got, _, err := ctrl.Models().DefaultModel()
		ctrl.Close()
		if (tc.want == "") != (err != nil) || got != tc.want {
			t.Errorf("selector %q got %q, %v, want %q", tc.selector, got, err, tc.want)
		}
	}
}

func TestWorkerResumesServerTemplateByCanonicalID(t *testing.T) {
	root := workerHome(t)
	id, _ := participant.TemplateBootstrapIDs("builtin.codex-worker")
	state := map[string]any{"items": []map[string]any{{
		"id": id, "name": "codex-worker", "role": "worker", "source_template_ref": "builtin.codex-worker",
		"runtime": map[string]string{"kind": "codex"}, "instructions": "retained",
	}}}
	if err := localstore.WriteSection(filepath.Join(root, config.StateFileName), "agents", state); err != nil {
		t.Fatal(err)
	}
	ctrl, err := runtimewiring.NewLocalController(config.Config{}, "", agents.WithPreservedModelDefaults())
	if err != nil {
		t.Fatal(err)
	}
	defer ctrl.Close()
	exec := executor{engine: agentengine.New(ctrl)}
	if err := exec.apply(t.Context(), agentSpec{ID: id, Adapter: "codex", Instructions: "retained"}); err != nil {
		t.Fatal(err)
	}
	if got, ok := ctrl.Agent(id); !ok || got.SourceTemplateRef != "builtin.codex-worker" || got.Instructions != "retained" {
		t.Fatal("template agent was not preserved")
	}
}
