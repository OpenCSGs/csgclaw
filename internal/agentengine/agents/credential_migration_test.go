package agents

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"csgclaw/internal/config"
	agentruntime "csgclaw/internal/runtime"
	"csgclaw/internal/runtime/codex"
	hub "csgclaw/internal/template"
)

type migrationTestRuntime struct {
	fakeAgentRuntime
	agentruntime.CredentialMigrationCleaner
}

func TestCredentialMigrationResumesAfterReload(t *testing.T) {
	t.Run("existing workspace", func(t *testing.T) { retryCredentialMigrationAfterReload(t, false) })
	t.Run("removed workspace", func(t *testing.T) { retryCredentialMigrationAfterReload(t, true) })
}

func retryCredentialMigrationAfterReload(t *testing.T, removeWorkspace bool) {
	t.Setenv("HOME", t.TempDir())
	const id = "agent-migrate"
	home, oldWorkspace := t.TempDir(), t.TempDir()
	real := codex.New(codex.Dependencies{AgentHome: func(string) (string, error) { return home, nil }})
	rt := migrationTestRuntime{fakeAgentRuntime{kind: RuntimeKindCodex, provision: real.Provision}, real}
	state := filepath.Join(t.TempDir(), "agents.json")
	open := func() *Controller {
		t.Helper()
		svc, err := NewController(testModelConfig(), config.ServerConfig{}, "", state, WithRuntime(rt))
		if err != nil {
			t.Fatal(err)
		}
		return svc
	}
	svc := open()
	legacy := Agent{ID: id, Name: "migration", Role: RoleWorker, RuntimeKind: RuntimeKindCodex, RuntimeOptions: map[string]any{"local_workspace_dir": oldWorkspace}}
	legacy.SetRuntimeProvision(map[string]string{"a-managed": "first", "b-edited": "original", "0-dir/token": "last"}, "")
	svc.putAgentLocked(id, legacy)
	if err := svc.saveLocked(); err != nil {
		t.Fatal(err)
	}
	write := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	check := func(path, want string) {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil || string(data) != want {
			t.Fatalf("unexpected contents for %s, read error = %v", path, err)
		}
	}
	write(filepath.Join(oldWorkspace, "a-managed"), "first")
	write(filepath.Join(oldWorkspace, "b-edited"), "user edit")
	blocker := filepath.Join(oldWorkspace, "0-dir")
	write(blocker, "parent temporarily unavailable")
	defaultDir := t.TempDir()
	update, err := svc.templateRefreshConfig(t.Context(), legacy, "local.template", hub.WorkerOverlay{RuntimeOptions: map[string]any{"local_workspace_dir": defaultDir}})
	if err != nil {
		t.Fatal(err)
	}
	if update.RuntimeOptions != nil {
		t.Fatal("refresh should only record the default while the worker has an override")
	}
	// An unsuccessful private initialization must preserve the old files and state.
	failingScript := "exit 1"
	failed := update
	failed.RuntimeInitShell = &failingScript
	failed.FieldMask = append(append([]string(nil), update.FieldMask...), "runtime_init_shell")
	if _, err := svc.UpdateRecord(t.Context(), id, failed); err == nil {
		t.Fatal("expected private initialization to fail")
	}
	check(filepath.Join(oldWorkspace, "a-managed"), "first")
	if unchanged, _ := svc.Agent(id); unchanged.workspaceSource != "" || unchanged.credentialMigration != nil {
		t.Fatal("failed private provisioning committed the workspace change")
	}
	if _, err := svc.UpdateRecord(t.Context(), id, update); err == nil {
		t.Fatal("expected cleanup of unavailable parent to fail")
	}
	check(filepath.Join(home, ".codex", "runtime-credentials", "0-dir", "token"), "last")
	if _, err := os.Stat(filepath.Join(oldWorkspace, "a-managed")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("managed legacy file: %v", err)
	}
	check(filepath.Join(oldWorkspace, "b-edited"), "user edit")
	svc = open()
	item, _ := svc.Agent(id)
	if item.credentialMigration == nil || len(item.credentialMigration.FileDigests) != 1 || item.credentialMigration.FileDigests["0-dir/token"] == "" || item.templateWorkspaceDir != defaultDir {
		t.Fatal("reload lost migration progress or the masked template default")
	}
	if removeWorkspace {
		if err := os.RemoveAll(oldWorkspace); err != nil {
			t.Fatal(err)
		}
	} else {
		if err := os.Remove(blocker); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(blocker, 0700); err != nil {
			t.Fatal(err)
		}
		write(filepath.Join(blocker, "token"), "last")
		write(filepath.Join(oldWorkspace, "a-managed"), "recreated by user")
	}
	// Another worker update retries the remaining cleanup using the old directory.
	empty := map[string]any{}
	item, err = svc.UpdateRecord(t.Context(), id, UpdateRequest{RuntimeOptions: &empty})
	if err != nil || item.RuntimeOptions["local_workspace_dir"] != defaultDir {
		t.Fatalf("clear override after reload: %v, %v", item.RuntimeOptions, err)
	}
	if _, err := os.Stat(filepath.Join(blocker, "token")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("retry left the managed file: %v", err)
	}
	if !removeWorkspace {
		check(filepath.Join(oldWorkspace, "b-edited"), "user edit")
		check(filepath.Join(oldWorkspace, "a-managed"), "recreated by user")
	}
	svc = open()
	item, found := svc.Agent(id)
	if !found {
		t.Fatal("worker missing after cleanup and reload")
	}
	if item.credentialMigration != nil {
		t.Fatal("successful cleanup left migration pending")
	}
	check(filepath.Join(home, ".codex", "runtime-credentials", "0-dir", "token"), "last")
}
