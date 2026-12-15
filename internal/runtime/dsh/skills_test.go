package dsh

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"csgclaw/internal/dshcli"
	agentruntime "csgclaw/internal/runtime"
	skill "csgclaw/internal/skill/state"
)

func TestRestartPreservesTemplateSkillSelection(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a shell launcher for the DSH fixture")
	}
	root := t.TempDir()
	launcher := filepath.Join(root, "dsh-test")
	if err := os.WriteFile(launcher, []byte("#!/bin/sh\nexec \"$DSH_TEST_BINARY\" -test.run=TestDSHHelperProcess\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GO_WANT_DSH_HELPER_PROCESS", "1")
	t.Setenv("DSH_TEST_BINARY", os.Args[0])
	home := filepath.Join(root, "agent")
	overlay := filepath.Join(root, "template")
	profile := agentruntime.Profile{BaseURL: "https://gateway.example/v1", APIKey: "fixture-key", ModelID: "test-model"}
	states := map[string]skill.State{}
	rt := New(Dependencies{
		ResolveBinary: func(context.Context) (dshcli.Info, error) {
			return dshcli.Info{Path: launcher, Version: "0.1.5-rc.2"}, nil
		},
		ResolveAgent: func(agentruntime.Handle) (AgentRef, error) {
			return AgentRef{ID: "agent-test", RuntimeID: "rt-agent-test", Profile: profile, SkillStates: states}, nil
		},
		AgentHome: func(string) (string, error) { return home, nil },
	})
	t.Cleanup(func() { _ = rt.Close() })
	for _, name := range []string{"removed", "disabled"} {
		dir := filepath.Join(overlay, "skills", name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("template original\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	req := agentruntime.ProvisionRequest{AgentID: "agent-test", RuntimeID: "rt-agent-test", Profile: profile, WorkspaceOverlay: overlay}
	if err := rt.Provision(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	handle, err := rt.New(t.Context(), agentruntime.Spec{AgentID: req.AgentID, RuntimeID: req.RuntimeID, Profile: profile})
	if err != nil {
		t.Fatal(err)
	}
	layout := rt.Layout(home)
	for _, name := range []string{"removed", "disabled"} {
		if status, err := rt.SkillDiskSync(layout, name, true, nil); err != nil || status != "in_sync" {
			t.Fatalf("initial template skill %q: %s, %v", name, status, err)
		}
	}
	if _, err := rt.Stop(t.Context(), handle); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(layout.SkillsRoot, "removed")); err != nil {
		t.Fatal(err)
	}
	disabledFile := filepath.Join(layout.SkillsRoot, "disabled", "SKILL.md")
	if err := os.WriteFile(disabledFile, []byte("agent edit\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	states["disabled"] = skill.State{Enabled: false}
	req.WorkspaceOverlay = ""
	if err := rt.Provision(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	if _, err := rt.Start(t.Context(), handle); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(layout.SkillsRoot, "removed")); !os.IsNotExist(err) {
		t.Fatalf("removed skill reappeared after restart: %v", err)
	}
	if data, err := os.ReadFile(disabledFile); err != nil || string(data) != "agent edit\n" {
		t.Fatalf("disabled skill contents after restart: %q, %v", data, err)
	}
	for _, name := range []string{"removed", "disabled"} {
		if status, err := rt.SkillDiskSync(layout, name, false, nil); err != nil || status != "in_sync" {
			t.Fatalf("skill %q after restart: %s, %v", name, status, err)
		}
	}
}

func TestSkillProjectionPreservesFilesAndPermissions(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "home", "skills")
	for _, name := range []string{"reviewer", "writer", "team/reviewer", "user/reviewer"} {
		dir := filepath.Join(source, name, "scripts")
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(source, name, "SKILL.md"), []byte("说明"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "run.sh"), []byte("#!/bin/sh\n"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	for _, enabled := range []bool{false, true, false} {
		if err := writeRuntimePatch(filepath.Join(root, patchFileName), agentruntime.Profile{}, nil, "", "", ""); err != nil {
			t.Fatal(err)
		}
		if err := projectSkills(root, source, map[string]skill.State{"reviewer": {Enabled: enabled}, "team/reviewer": {Enabled: enabled}}); err != nil {
			t.Fatal(err)
		}
		_, err := os.Stat(filepath.Join(root, "skill-view", "skills", "reviewer"))
		if enabled && err != nil || !enabled && !os.IsNotExist(err) {
			t.Fatalf("启用状态 %v：%v", enabled, err)
		}
		for _, id := range []string{"team/reviewer", "user/reviewer"} {
			_, err := os.Stat(filepath.Join(root, "skill-view", "skills", id, "SKILL.md"))
			want := id == "user/reviewer" || enabled
			if want && err != nil || !want && !os.IsNotExist(err) {
				t.Fatalf("projected %s: %v", id, err)
			}
		}
		for _, base := range []string{source, filepath.Join(root, "skill-view", "skills")} {
			info, err := os.Stat(filepath.Join(base, "writer", "scripts", "run.sh"))
			if err != nil {
				t.Fatal(err)
			}
			if info.Mode().Perm() != 0755 {
				t.Fatalf("执行权限改变：%v", info.Mode())
			}
		}
		if _, err := os.Stat(filepath.Join(source, "reviewer", "scripts", "run.sh")); err != nil {
			t.Fatal(err)
		}
		patch, err := os.ReadFile(filepath.Join(root, contextPatchFileName))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Count(string(patch), "id: skill-filesystem") != 1 || !strings.Contains(string(patch), filepath.Join(root, "skill-view")) {
			t.Fatalf("Skill 目录配置错误：%s", patch)
		}
	}
}

func TestDisabledMCPExcludedFromACPSessions(t *testing.T) {
	servers, err := buildACPMCPServers(map[string]any{
		"disabled": map[string]any{"command": "relative-command", "enabled": false},
		"active":   map[string]any{"url": "https://example.com/mcp"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(servers) != 1 || servers[0].Name != "active" {
		t.Fatalf("ACP 使用了禁用的 MCP：%v", servers)
	}
}
