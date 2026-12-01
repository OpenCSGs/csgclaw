package agents

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"csgclaw/internal/config"
	agentruntime "csgclaw/internal/runtime"
	skilllocal "csgclaw/internal/skill/local"
)

func TestBootstrapDefersConfiguredManagerUntilServing(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	statePath := filepath.Join(t.TempDir(), "agents.json")
	serving, starts := false, 0
	rt := fakeAgentRuntime{
		kind: RuntimeKindCodex,
		new: func(_ context.Context, spec agentruntime.Spec) (agentruntime.Handle, error) {
			if !serving {
				t.Fatal("Manager started before its required platform MCP endpoint was available")
			}
			starts++
			return agentruntime.Handle{RuntimeID: spec.RuntimeID, HandleID: "manager-runtime"}, nil
		},
		info: func(context.Context, agentruntime.Handle) (agentruntime.Info, error) {
			state := agentruntime.StateStopped
			if starts > 0 {
				state = agentruntime.StateRunning
			}
			return agentruntime.Info{State: state}, nil
		},
	}
	bootstrap, err := NewController(testModelConfig(), config.ServerConfig{}, "manager:test", statePath,
		WithRuntime(rt), WithDeferredManagerRuntimeStart(), WithDeferredBundledSkills())
	if err != nil {
		t.Fatal(err)
	}
	manager, err := bootstrap.EnsureManager(context.Background(), false)
	if err != nil {
		_ = bootstrap.Close()
		t.Fatal(err)
	}
	if starts != 0 || !manager.ProfileComplete || manager.DesiredState != DesiredStateRunning || manager.BoxID != "" {
		t.Fatalf("unexpected bootstrap state: starts=%d complete=%v desired=%s handle=%s", starts, manager.ProfileComplete, manager.DesiredState, manager.BoxID)
	}
	skillsRoot, err := skilllocal.SkillsRoot()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(skillsRoot, "pdf", "SKILL.md")); !os.IsNotExist(err) {
		t.Fatalf("initial desktop bootstrap installed bundled skills: %v", err)
	}
	if err := bootstrap.Close(); err != nil {
		t.Fatal(err)
	}
	serving = true
	service, err := NewController(testModelConfig(), config.ServerConfig{}, "manager:test", statePath, WithRuntime(rt))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = service.Close() }()
	manager, err = service.EnsureManager(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	managerSkills, err := service.agentSkillsRoot(ManagerUserID, RuntimeKindCodex)
	if err != nil {
		t.Fatal(err)
	}
	for _, root := range []string{skillsRoot, managerSkills} {
		if _, err := os.Stat(filepath.Join(root, "pdf", "SKILL.md")); err != nil {
			t.Fatalf("serving Manager did not install bundled skills under %s: %v", root, err)
		}
	}
	if starts != 1 || manager.Status != string(agentruntime.StateRunning) || manager.AgentProfile.ModelID != testModelConfig().ModelID {
		t.Fatalf("Manager not started after serving: starts=%d status=%s model=%s", starts, manager.Status, manager.AgentProfile.ModelID)
	}
}

func TestManagerStartupUsesConnectedCatalogWithoutGlobalDefault(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	svc, err := NewControllerWithLLM(config.LLMConfig{Providers: map[string]config.ProviderConfig{
		ModelProviderIDOpenCSG: {Status: ModelProviderStatusConnected, Models: []string{"chat", "auto", "image"}, ImageModels: []string{"image"}},
		"unavailable":          {Status: ModelProviderStatusFailed, Models: []string{"stale"}},
	}}, config.ServerConfig{}, "manager:test", filepath.Join(t.TempDir(), "agents.json"), WithDeferredManagerRuntimeStart())
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	manager, err := svc.EnsureManager(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	if !manager.ProfileComplete || manager.AgentProfile.ModelProviderID != ModelProviderIDOpenCSG || manager.AgentProfile.ModelID != "auto" {
		t.Fatalf("manager bootstrap ignored connected catalog: complete=%v provider=%s model=%s", manager.ProfileComplete, manager.AgentProfile.ModelProviderID, manager.AgentProfile.ModelID)
	}
}
