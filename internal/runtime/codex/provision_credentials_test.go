package codex

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	agentruntime "csgclaw/internal/runtime"
)

func TestProvisionMaterializesCredentialsBeforeInitShell(t *testing.T) {
	root := t.TempDir()
	runtimeImpl := newTestCodexRuntime(root, func(agentruntime.Handle) (AgentRef, error) { return AgentRef{}, nil })
	err := runtimeImpl.Provision(context.Background(), agentruntime.ProvisionRequest{
		AgentID: "agent-alice", AgentName: "alice",
		Profile: agentruntime.Profile{APIKey: "init-api-key", Env: map[string]string{"CONTRACT_INIT": "ready"}},
		Credentials: map[string]string{
			"secrets/token.txt":  "token-value",
			"config/service.ini": "enabled=true\n",
		},
		InitShell: `test "$(cat secrets/token.txt)" = "token-value"
test "$(cat config/service.ini)" = "enabled=true"
test "$CONTRACT_INIT" = "ready"
test "$OPENAI_API_KEY" = "init-api-key"
test -n "$HOME"
test -n "$CODEX_HOME"
printf initialized > init-complete
printf %s "$HOME" > init-home
printf %s "$CODEX_HOME" > init-codex-home`,
	})
	if err != nil {
		t.Fatalf("Provision() error = %v", err)
	}
	workspace := filepath.Join(root, "agent-alice", ".codex", "workspace")
	for name, want := range map[string]string{
		"secrets/token.txt":  "token-value",
		"config/service.ini": "enabled=true\n",
		"init-complete":      "initialized",
	} {
		path := filepath.Join(workspace, filepath.FromSlash(name))
		data, err := os.ReadFile(path)
		if err != nil || string(data) != want {
			t.Fatalf("credential %q = %q, %v", name, data, err)
		}
		if name != "init-complete" {
			info, err := os.Stat(path)
			if err != nil {
				t.Fatalf("stat credential %q: %v", name, err)
			}
			if info.Mode().Perm() != 0o600 {
				t.Fatalf("credential %q mode = %v", name, info.Mode().Perm())
			}
		}
	}
	homeRaw, err := os.ReadFile(filepath.Join(workspace, "init-home"))
	if err != nil || string(homeRaw) != runtimeImpl.hostSessionHomeDir(filepath.Join(root, "agent-alice", ".codex", "home")) {
		t.Fatalf("initShell HOME = %q, %v", homeRaw, err)
	}
	codexHomeRaw, err := os.ReadFile(filepath.Join(workspace, "init-codex-home"))
	if err != nil || string(codexHomeRaw) != filepath.Join(root, "agent-alice", ".codex", "home") {
		t.Fatalf("initShell CODEX_HOME = %q, %v", codexHomeRaw, err)
	}
}

func TestProvisionReplacesManagedCredentialsAndRollsBackInitFailure(t *testing.T) {
	root := t.TempDir()
	runtimeImpl := newTestCodexRuntime(root, func(agentruntime.Handle) (AgentRef, error) { return AgentRef{}, nil })
	initial := agentruntime.ProvisionRequest{
		AgentID: "agent-alice", AgentName: "alice",
		Credentials: map[string]string{"secrets/keep": "old", "secrets/remove": "remove"},
	}
	if err := runtimeImpl.Provision(context.Background(), initial); err != nil {
		t.Fatal(err)
	}
	runtimeImpl.deps.RunInitShell = func(_ context.Context, workspace, _ string, environment []string) error {
		env := testEnvironmentMap(environment)
		if env["HOME"] != runtimeImpl.hostSessionHomeDir(filepath.Join(root, "agent-alice", ".codex", "home")) || env["CODEX_HOME"] != filepath.Join(root, "agent-alice", ".codex", "home") {
			t.Fatalf("initShell environment HOME=%q CODEX_HOME=%q", env["HOME"], env["CODEX_HOME"])
		}
		if data, err := os.ReadFile(filepath.Join(workspace, "secrets", "keep")); err != nil || string(data) != "new" {
			t.Fatalf("initShell keep credential = %q, %v", data, err)
		}
		if _, err := os.Stat(filepath.Join(workspace, "secrets", "remove")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("removed credential still exists: %v", err)
		}
		if data, err := os.ReadFile(filepath.Join(workspace, "secrets", "added")); err != nil || string(data) != "added" {
			t.Fatalf("initShell added credential = %q, %v", data, err)
		}
		return errors.New("initialization failed")
	}
	err := runtimeImpl.Provision(context.Background(), agentruntime.ProvisionRequest{
		AgentID: "agent-alice", AgentName: "alice",
		PreviousCredentials: []string{"secrets/keep", "secrets/remove"},
		Credentials:         map[string]string{"secrets/keep": "new", "secrets/added": "added"},
		InitShell:           "initialize",
	})
	if err == nil || !strings.Contains(err.Error(), "initShell failed") {
		t.Fatalf("Provision() error = %v", err)
	}
	workspace := filepath.Join(root, "agent-alice", ".codex", "workspace", "secrets")
	for name, want := range map[string]string{"keep": "old", "remove": "remove"} {
		data, err := os.ReadFile(filepath.Join(workspace, name))
		if err != nil || string(data) != want {
			t.Fatalf("rolled back credential %q = %q, %v", name, data, err)
		}
	}
	if _, err := os.Stat(filepath.Join(workspace, "added")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("new credential survived rollback: %v", err)
	}
}

func testEnvironmentMap(environment []string) map[string]string {
	out := make(map[string]string, len(environment))
	for _, entry := range environment {
		key, value, ok := strings.Cut(entry, "=")
		if ok {
			out[key] = value
		}
	}
	return out
}

func TestProvisionRejectsCredentialPathsOutsideWorkspaceAndSymlinks(t *testing.T) {
	root := t.TempDir()
	runtimeImpl := newTestCodexRuntime(root, func(agentruntime.Handle) (AgentRef, error) { return AgentRef{}, nil })
	for _, name := range []string{"", ".", "../secret", "/absolute", " leading", `windows\\path`} {
		err := runtimeImpl.Provision(context.Background(), agentruntime.ProvisionRequest{
			AgentID: "agent-alice", AgentName: "alice", Credentials: map[string]string{name: "value"},
		})
		if err == nil {
			t.Fatalf("credential path %q was accepted", name)
		}
	}

	workspace := filepath.Join(root, "agent-alice", ".codex", "workspace")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(root, "outside")
	if err := os.WriteFile(outside, []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(workspace, "credential")); err != nil {
		t.Fatal(err)
	}
	err := runtimeImpl.Provision(context.Background(), agentruntime.ProvisionRequest{
		AgentID: "agent-alice", AgentName: "alice", Credentials: map[string]string{"credential": "replacement"},
	})
	if err == nil || !strings.Contains(err.Error(), "regular file") {
		t.Fatalf("symlink Provision() error = %v", err)
	}
	data, err := os.ReadFile(outside)
	if err != nil || string(data) != "outside" {
		t.Fatalf("outside file changed: %q, %v", data, err)
	}
}

func TestProvisionWithoutCredentialsOrInitShellSkipsCredentialWorkspace(t *testing.T) {
	root := t.TempDir()
	runtimeImpl := newTestCodexRuntime(root, func(agentruntime.Handle) (AgentRef, error) { return AgentRef{}, nil })
	err := runtimeImpl.Provision(context.Background(), agentruntime.ProvisionRequest{
		AgentID: "agent-alice", AgentName: "alice",
		RuntimeOptions: map[string]any{localWorkspaceDirOptionKey: "invalid\x00workspace"},
	})
	if err != nil {
		t.Fatalf("empty Runtime provisioning touched credential workspace: %v", err)
	}
}

func TestTemplateWorkspaceKeepsRuntimeCredentialsPrivate(t *testing.T) {
	root, workspace := t.TempDir(), t.TempDir()
	rt := newTestCodexRuntime(root, func(agentruntime.Handle) (AgentRef, error) { return AgentRef{}, nil })
	rt.deps.RunInitShell = func(_ context.Context, dir, _ string, _ []string) error {
		data, err := os.ReadFile(filepath.Join(dir, "token"))
		if dir == workspace || err != nil || string(data) != "test-token" {
			t.Fatalf("initShell credential in %s: %q, %v", dir, data, err)
		}
		return nil
	}
	err := rt.Provision(t.Context(), agentruntime.ProvisionRequest{
		AgentID: "agent-review", AgentName: "review",
		RuntimeOptions: map[string]any{localWorkspaceDirOptionKey: workspace},
		Credentials:    map[string]string{"token": "test-token"},
		InitShell:      "initialize", PrivateCredentials: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(workspace, "token")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("credential in shared workspace: %v", err)
	}
}

func TestPrivateInitShellWorkspaceAcrossCredentialUpdates(t *testing.T) {
	t.Setenv("CSGCLAW_WORKSPACE_DIR", "inherited-value")
	root, workspace := t.TempDir(), filepath.Join(t.TempDir(), "new-project")
	rt := newTestCodexRuntime(root, func(agentruntime.Handle) (AgentRef, error) { return AgentRef{}, nil })
	private := privateCredentialDir(filepath.Join(root, "agent-review"))
	calls := 0
	rt.deps.RunInitShell = func(_ context.Context, dir, _ string, env []string) error {
		calls++
		if dir != private || testEnvironmentMap(env)["CSGCLAW_WORKSPACE_DIR"] != workspace {
			t.Fatalf("initShell directory = %q, workspace = %q", dir, testEnvironmentMap(env)["CSGCLAW_WORKSPACE_DIR"])
		}
		return os.WriteFile(filepath.Join(workspace, "initialized"), []byte("ready"), 0600)
	}
	req := agentruntime.ProvisionRequest{AgentID: "agent-review", RuntimeOptions: map[string]any{localWorkspaceDirOptionKey: workspace}, PrivateCredentials: true, InitShell: "initialize"}
	for _, credentials := range []map[string]string{nil, {"token": "test"}, nil, nil} {
		req.Credentials = credentials
		if err := rt.Provision(t.Context(), req); err != nil {
			t.Fatal(err)
		}
		req.PreviousCredentials = nil
		for name := range credentials {
			req.PreviousCredentials = append(req.PreviousCredentials, name)
		}
	}
	if calls != 4 {
		t.Fatalf("initializations = %d, want 4", calls)
	}
	if _, err := os.Stat(filepath.Join(private, "token")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("removed credential still present: %v", err)
	}
}

func TestCredentialCleanupResumesStagedFile(t *testing.T) {
	const file = "token"
	const managed = "managed contents"
	for _, tt := range []struct{ name, staged, replacement, want string }{
		{"managed", managed, "", ""},
		{"edited", "changed contents", "", "changed contents"},
		{"recreated", managed, "new contents", "new contents"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			workspace, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			root, err := os.OpenRoot(workspace)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			staged := stagedCredentialName("migration", file)
			if err := root.WriteFile(staged, []byte(tt.staged), 0600); err != nil {
				t.Fatal(err)
			}
			if tt.replacement != "" {
				if err := root.WriteFile(file, []byte(tt.replacement), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if err := cleanMigratedFile(t.Context(), root, t.TempDir(), file, fmt.Sprintf("%x", sha256.Sum256([]byte(managed))), "migration"); err != nil {
				t.Fatal(err)
			}
			if _, err := root.Stat(staged); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("staged file after retry: %v", err)
			}
			data, err := root.ReadFile(file)
			if tt.want == "" && !errors.Is(err, os.ErrNotExist) || tt.want != "" && (err != nil || string(data) != tt.want) {
				t.Fatalf("unexpected original file after retry, read error = %v", err)
			}
		})
	}
}
