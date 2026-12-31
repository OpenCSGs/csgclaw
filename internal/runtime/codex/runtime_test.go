package codex

import (
	"bytes"
	"context"
	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/opencsgmcp"
	agentruntime "csgclaw/internal/runtime"
	runtimeinstructions "csgclaw/internal/runtime/instructions"
	larkextension "csgclaw/internal/runtimeextension/larkcli"
	"csgclaw/internal/sandbox"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	stdruntime "runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	toml "github.com/pelletier/go-toml/v2"
)

type fakeBinaryProvider struct {
	path string
	err  error
}

func TestCodexProxyEnvironmentKeepsWildcard(t *testing.T) {
	const httpProxy = "http_proxy=http://proxy.example:8080"
	const httpsProxy = "HTTPS_PROXY=http://proxy.example:8080"
	const allProxy = "All_Proxy=socks5://proxy.example:1080"
	for _, key := range []string{"NO_PROXY", "no_proxy"} {
		t.Run(key, func(t *testing.T) {
			got := codexProxyEnvironment([]string{httpProxy, httpsProxy, allProxy, key + "=*", "LANG=C"}, "")
			want := []string{"LANG=C", "NO_PROXY=*,0.0.0.0/0,::/0"}
			if stdruntime.GOOS != "windows" {
				want = []string{httpProxy, httpsProxy, allProxy, "LANG=C", "NO_PROXY=*,0.0.0.0/0,::/0", "no_proxy=*"}
			}
			if !slices.Equal(got, want) {
				t.Fatalf("environment = %q, want %q", got, want)
			}
		})
	}
}

func TestCodexProxyEnvironmentKeepsEffectiveLowercaseOverride(t *testing.T) {
	base := []string{"HTTP_PROXY=http://proxy.example:8080", "NO_PROXY=*", "no_proxy= "}
	environment, _, err := agentruntime.MergeExtensionEnvironment(base, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := codexProxyEnvironment(environment, "")
	want := []string{"HTTP_PROXY=http://proxy.example:8080", "no_proxy= ,127.0.0.1,localhost,::1,[::1]"}
	if !slices.Equal(got, want) {
		t.Fatalf("environment = %q, want %q", got, want)
	}
}

type binaryProviderFunc func(context.Context) (string, error)

func (f binaryProviderFunc) Ensure(ctx context.Context) (string, error) {
	return f(ctx)
}

func (f fakeBinaryProvider) Ensure(context.Context) (string, error) {
	if f.err != nil {
		return "", f.err
	}
	return f.path, nil
}

type fakeManager struct {
	start  func(context.Context, SessionSpec) (*Session, error)
	stop   func(context.Context, SessionHandle) error
	live   func(SessionHandle) (*Session, error)
	get    func(SessionHandle) (*Session, error)
	prompt func(context.Context, SessionHandle, PromptRequest) (PromptResponse, error)
}

type fakeClosableManager struct {
	fakeManager
	close func() error
}

func (f *fakeClosableManager) Close() error {
	if f.close != nil {
		return f.close()
	}
	return nil
}

func (f fakeManager) LiveSession(handle SessionHandle) (*Session, error) {
	if f.live != nil {
		return f.live(handle)
	}
	return nil, os.ErrNotExist
}

func (f fakeManager) Start(ctx context.Context, spec SessionSpec) (*Session, error) {
	return f.start(ctx, spec)
}

func (f fakeManager) Stop(ctx context.Context, handle SessionHandle) error {
	if f.stop != nil {
		return f.stop(ctx, handle)
	}
	return nil
}

func (f fakeManager) Session(handle SessionHandle) (*Session, error) {
	if f.get != nil {
		return f.get(handle)
	}
	return nil, os.ErrNotExist
}

func (f fakeManager) Prompt(ctx context.Context, handle SessionHandle, req PromptRequest) (PromptResponse, error) {
	if f.prompt != nil {
		return f.prompt(ctx, handle, req)
	}
	return PromptResponse{}, os.ErrNotExist
}

func newTestCodexRuntime(root string, resolve func(agentruntime.Handle) (AgentRef, error)) *Runtime {
	return New(Dependencies{
		BinaryProvider: fakeBinaryProvider{path: "/tmp/codex"},
		AgentHome: func(agentName string) (string, error) {
			return filepath.Join(root, agentName), nil
		},
		ResolveAgent: resolve,
		Manager: fakeManager{
			start: func(_ context.Context, spec SessionSpec) (*Session, error) {
				return &Session{
					RuntimeID:    spec.RuntimeID,
					AgentID:      spec.AgentID,
					AgentName:    spec.AgentName,
					SessionID:    "sess-test",
					BinaryPath:   spec.BinaryPath,
					WorkspaceDir: spec.WorkspaceDir,
					HomeDir:      spec.HomeDir,
					CodexHomeDir: spec.CodexHomeDir,
					StderrPath:   spec.StderrPath,
					ProcessID:    os.Getpid(),
					CreatedAt:    time.Now().UTC(),
					StartedAt:    time.Now().UTC(),
				}, nil
			},
		},
	})
}

func TestRuntimeCreateStartAndInfo(t *testing.T) {
	root := t.TempDir()
	hostHome := t.TempDir()
	t.Setenv("HOME", hostHome)
	if err := os.MkdirAll(filepath.Join(hostHome, ".codex"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hostHome, ".codex", "auth.json"), []byte(`{"tokens":{"access_token":"access","refresh_token":"refresh"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	rt := New(Dependencies{
		BinaryProvider: fakeBinaryProvider{path: "/tmp/codex"},
		AgentHome: func(agentName string) (string, error) {
			return filepath.Join(root, agentName), nil
		},
		ResolveAgent: func(h agentruntime.Handle) (AgentRef, error) {
			return AgentRef{
				ID:           "u-alice",
				Name:         "alice",
				RuntimeID:    h.RuntimeID,
				Instructions: "Use concise Go comments.",
				Profile: agentruntime.Profile{
					ModelID: "gpt-5.5",
					BaseURL: "https://runtime.example/v1",
					APIKey:  "runtime-key",
				},
			}, nil
		},
		Manager: fakeManager{
			start: func(_ context.Context, spec SessionSpec) (*Session, error) {
				if spec.WorkspaceDir == "" || spec.HomeDir == "" || spec.CodexHomeDir == "" {
					t.Fatalf("expected runtime directories to be populated")
				}
				if want := hostHome; spec.HomeDir != want {
					t.Fatalf("HomeDir = %q, want host HOME %q", spec.HomeDir, want)
				}
				if want := filepath.Join(root, "agent-alice", ".codex", "home"); spec.CodexHomeDir != want {
					t.Fatalf("CodexHomeDir = %q, want %q", spec.CodexHomeDir, want)
				}
				return &Session{
					RuntimeID:    spec.RuntimeID,
					AgentID:      spec.AgentID,
					AgentName:    spec.AgentName,
					SessionID:    "sess-1",
					BinaryPath:   spec.BinaryPath,
					WorkspaceDir: spec.WorkspaceDir,
					HomeDir:      spec.HomeDir,
					CodexHomeDir: spec.CodexHomeDir,
					StderrPath:   spec.StderrPath,
					ProcessID:    os.Getpid(),
					CreatedAt:    time.Date(2026, 5, 5, 8, 0, 0, 0, time.UTC),
					StartedAt:    time.Date(2026, 5, 5, 8, 0, 1, 0, time.UTC),
				}, nil
			},
		},
	})

	handle, err := rt.New(context.Background(), agentruntime.Spec{
		RuntimeID: "rt-u-alice",
		AgentID:   "u-alice",
		AgentName: "alice",
		Profile: agentruntime.Profile{
			ModelID: "gpt-5.5",
			BaseURL: "https://runtime.example/v1",
			APIKey:  "runtime-key",
		},
	})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if handle.HandleID != "sess-1" {
		t.Fatalf("Create() handle id = %q, want sess-1", handle.HandleID)
	}

	info, err := rt.Info(context.Background(), handle)
	if err != nil {
		t.Fatalf("Info() error = %v", err)
	}
	if info.State != agentruntime.StateRunning {
		t.Fatalf("Info() state = %q, want %q", info.State, agentruntime.StateRunning)
	}
	if info.HandleID != "sess-1" {
		t.Fatalf("Info() handle id = %q, want sess-1", info.HandleID)
	}

	metaPath := filepath.Join(root, "agent-alice", ".codex", runtimeFileName)
	data, err := os.ReadFile(metaPath)
	if err != nil {
		t.Fatalf("read runtime metadata: %v", err)
	}
	var meta runtimeMetadata
	if err := json.Unmarshal(data, &meta); err != nil {
		t.Fatalf("unmarshal runtime metadata: %v", err)
	}
	if meta.BinaryPath != "/tmp/codex" {
		t.Fatalf("runtime metadata binary path = %q", meta.BinaryPath)
	}

	if _, err := os.Stat(filepath.Join(root, "agent-alice", ".codex", "home", "auth.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("managed proxy runtime auth stat error = %v, want missing", err)
	}

	assertRuntimeConfigContains(t, filepath.Join(root, "agent-alice", ".codex", "home", configFileName),
		`model = "gpt-5.5"`,
		`model_provider = "proxy"`,
		`model_catalog_json = "model_catalog.json"`,
		`wire_api = "responses"`,
		`supports_websockets = false`,
	)
	assertRuntimeModelCatalog(t, filepath.Join(root, "agent-alice", ".codex", "home", modelCatalogFileName), "gpt-5.5")
	agentsRaw, err := os.ReadFile(filepath.Join(root, "agent-alice", ".codex", "home", "AGENTS.md"))
	if err != nil {
		t.Fatalf("read codex home AGENTS.md: %v", err)
	}
	agentsText := string(agentsRaw)
	if !strings.Contains(agentsText, "BEGIN CSGCLAW-INSTRUCTIONS (auto-generated; do not edit)") {
		t.Fatalf("codex home AGENTS.md missing instructions block:\n%s", agentsText)
	}
	if !strings.Contains(agentsText, "Use concise Go comments.") {
		t.Fatalf("codex home AGENTS.md missing agent instructions:\n%s", agentsText)
	}
}

func TestRuntimeCloseClosesSessionManager(t *testing.T) {
	closeCalls := 0
	manager := &fakeClosableManager{
		fakeManager: fakeManager{
			start: func(context.Context, SessionSpec) (*Session, error) {
				return nil, nil
			},
		},
		close: func() error {
			closeCalls++
			return nil
		},
	}
	rt := New(Dependencies{Manager: manager})

	if err := rt.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	if closeCalls != 1 {
		t.Fatalf("session manager Close() calls = %d, want 1", closeCalls)
	}
}

func TestRuntimeNewStopsUntrackedProcessesBeforeStartingSession(t *testing.T) {
	root := t.TempDir()
	var steps []string
	rt := New(Dependencies{
		BinaryProvider: fakeBinaryProvider{path: "/tmp/codex"},
		AgentHome: func(string) (string, error) {
			return filepath.Join(root, "agent-manager"), nil
		},
		ResolveAgent: func(h agentruntime.Handle) (AgentRef, error) {
			return AgentRef{
				ID:        agent.ManagerUserID,
				Name:      agent.ManagerName,
				RuntimeID: h.RuntimeID,
			}, nil
		},
		Manager: fakeManager{
			start: func(_ context.Context, spec SessionSpec) (*Session, error) {
				steps = append(steps, "start")
				return &Session{
					RuntimeID:    spec.RuntimeID,
					AgentID:      spec.AgentID,
					AgentName:    spec.AgentName,
					SessionID:    "manager-thread",
					RuntimeDir:   spec.RuntimeDir,
					WorkspaceDir: spec.WorkspaceDir,
					HomeDir:      spec.HomeDir,
					CodexHomeDir: spec.CodexHomeDir,
					StderrPath:   spec.StderrPath,
				}, nil
			},
		},
		StopRuntimeProcesses: func(path string) ([]int, error) {
			steps = append(steps, "stop-untracked")
			want := filepath.Join(root, "agent-manager", ".codex")
			if path != want {
				t.Fatalf("StopRuntimeProcesses() path = %q, want %q", path, want)
			}
			return []int{123}, nil
		},
	})

	if _, err := rt.New(context.Background(), agentruntime.Spec{
		RuntimeID: "rt-agent-manager",
		AgentID:   agent.ManagerUserID,
		AgentName: agent.ManagerName,
	}); err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if got, want := steps, []string{"stop-untracked", "start"}; !slices.Equal(got, want) {
		t.Fatalf("New() steps = %q, want %q", got, want)
	}
}

func TestRestartRequiredReturnsTrueWhenLocalWorkspaceDirChanges(t *testing.T) {
	rt := &Runtime{}
	got, err := rt.RestartRequired(agentruntime.RuntimeConfigChange{
		Previous: agentruntime.RuntimeConfigSnapshot{
			Options: map[string]any{"local_workspace_dir": "/tmp/old"},
		},
		Current: agentruntime.RuntimeConfigSnapshot{
			Options: map[string]any{"local_workspace_dir": "/tmp/new"},
		},
	})
	if err != nil {
		t.Fatalf("RestartRequired() error = %v", err)
	}
	if !got {
		t.Fatal("RestartRequired() = false, want true when local_workspace_dir changes")
	}
}

func TestRestartRequiredIgnoresStoredExecutionModeChanges(t *testing.T) {
	rt := &Runtime{}
	got, err := rt.RestartRequired(agentruntime.RuntimeConfigChange{
		Previous: agentruntime.RuntimeConfigSnapshot{Options: map[string]any{"execution_mode": ExecutionModeStandard}},
		Current:  agentruntime.RuntimeConfigSnapshot{Options: map[string]any{"execution_mode": ExecutionModeReadOnly}},
	})
	if err != nil {
		t.Fatalf("RestartRequired() error = %v", err)
	}
	if got {
		t.Fatal("RestartRequired() = true, want false for stored execution_mode")
	}
}

func TestRestartRequiredReturnsTrueWhenProfileChanges(t *testing.T) {
	tests := []struct {
		name     string
		previous agentruntime.RuntimeProfileConfig
		current  agentruntime.RuntimeProfileConfig
	}{
		{
			name:     "model",
			previous: agentruntime.RuntimeProfileConfig{ModelID: "qwen3.6-plus"},
			current:  agentruntime.RuntimeProfileConfig{ModelID: "claude-sonnet-4-7"},
		},
		{
			name:     "reasoning effort",
			previous: agentruntime.RuntimeProfileConfig{ReasoningEffort: "medium"},
			current:  agentruntime.RuntimeProfileConfig{ReasoningEffort: "high"},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			rt := &Runtime{}
			got, err := rt.RestartRequired(agentruntime.RuntimeConfigChange{
				Previous: agentruntime.RuntimeConfigSnapshot{Profile: test.previous},
				Current:  agentruntime.RuntimeConfigSnapshot{Profile: test.current},
			})
			if err != nil {
				t.Fatalf("RestartRequired() error = %v", err)
			}
			if !got {
				t.Fatal("RestartRequired() = false, want true after Codex profile change")
			}
		})
	}
}

func TestRuntimeCreateUsesLocalWorkspaceDir(t *testing.T) {
	root := t.TempDir()
	workspaceRoot := filepath.Join(root, "project")
	rt := New(Dependencies{
		BinaryProvider: fakeBinaryProvider{path: "/tmp/codex"},
		AgentHome: func(agentName string) (string, error) {
			return filepath.Join(root, agentName), nil
		},
		ResolveAgent: func(h agentruntime.Handle) (AgentRef, error) {
			return AgentRef{
				ID:           "u-alice",
				Name:         "alice",
				RuntimeID:    h.RuntimeID,
				Instructions: "Use repo-local files.",
				RuntimeOptions: map[string]any{
					"local_workspace_dir": workspaceRoot,
				},
				Profile: agentruntime.Profile{
					ModelID: "gpt-5.5",
				},
			}, nil
		},
		Manager: fakeManager{
			start: func(_ context.Context, spec SessionSpec) (*Session, error) {
				if spec.WorkspaceDir != workspaceRoot {
					t.Fatalf("WorkspaceDir = %q, want %q", spec.WorkspaceDir, workspaceRoot)
				}
				return &Session{
					RuntimeID:    spec.RuntimeID,
					AgentID:      spec.AgentID,
					AgentName:    spec.AgentName,
					SessionID:    "sess-local",
					BinaryPath:   spec.BinaryPath,
					WorkspaceDir: spec.WorkspaceDir,
					HomeDir:      spec.HomeDir,
					CodexHomeDir: spec.CodexHomeDir,
					StderrPath:   spec.StderrPath,
					CreatedAt:    time.Now().UTC(),
					StartedAt:    time.Now().UTC(),
				}, nil
			},
		},
	})

	if _, err := rt.New(context.Background(), agentruntime.Spec{
		RuntimeID: "rt-u-alice",
		AgentID:   "u-alice",
		AgentName: "alice",
		Profile:   agentruntime.Profile{ModelID: "gpt-5.5"},
	}); err != nil {
		t.Fatalf("New() error = %v", err)
	}

	raw, err := os.ReadFile(filepath.Join(root, "agent-alice", ".codex", "home", "AGENTS.md"))
	if err != nil {
		t.Fatalf("read codex home AGENTS.md: %v", err)
	}
	if !strings.Contains(string(raw), "Use repo-local files.") {
		t.Fatalf("codex home AGENTS.md = %q, want instructions block", string(raw))
	}
	if _, err := os.Stat(filepath.Join(workspaceRoot, "AGENTS.md")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("workspace AGENTS.md stat error = %v, want not exist", err)
	}
}

func TestRefreshCodexHomeAgentsFileCreatesManagedFileWhenMissing(t *testing.T) {
	root := t.TempDir()
	rt := newTestCodexRuntime(root, func(h agentruntime.Handle) (AgentRef, error) {
		return AgentRef{ID: "u-alice", Name: "alice", RuntimeID: h.RuntimeID, Instructions: "Prefer targeted tests."}, nil
	})

	if err := rt.RefreshCodexHomeAgentsFile(context.Background(), agentruntime.Handle{RuntimeID: "rt-u-alice"}); err != nil {
		t.Fatalf("RefreshCodexHomeAgentsFile() error = %v", err)
	}

	raw, err := os.ReadFile(filepath.Join(root, "agent-alice", ".codex", "home", "AGENTS.md"))
	if err != nil {
		t.Fatalf("read AGENTS.md: %v", err)
	}
	text := string(raw)
	if !strings.Contains(text, "Prefer targeted tests.") {
		t.Fatalf("AGENTS.md = %q, want agent instructions", text)
	}
	if !strings.Contains(text, "Output File Delivery") || !strings.Contains(text, "`csgclaw_publish_file`") {
		t.Fatalf("AGENTS.md = %q, want shared file publishing instructions", text)
	}
	if strings.Contains(text, "Conditional On-Demand Room Policy") {
		t.Fatalf("worker AGENTS.md includes thread policy: %q", text)
	}
	if !strings.Contains(text, "END CSGCLAW-INSTRUCTIONS") {
		t.Fatalf("AGENTS.md = %q, want instructions block end marker", text)
	}
}

func TestRefreshCodexHomeAgentsFileAddsFeishuLarkCLIInstructionsWhenBound(t *testing.T) {
	root := t.TempDir()
	rt := newTestCodexRuntime(root, func(h agentruntime.Handle) (AgentRef, error) {
		return AgentRef{ID: "u-alice", Name: "alice", RuntimeID: h.RuntimeID, Instructions: "Prefer targeted tests."}, nil
	})
	codexHomeDir := filepath.Join(root, "agent-alice", ".codex", "home")
	seedManagedLarkProjection(t, codexHomeDir, "agent-dev")

	if err := rt.RefreshCodexHomeAgentsFile(context.Background(), agentruntime.Handle{RuntimeID: "rt-u-alice"}); err != nil {
		t.Fatalf("RefreshCodexHomeAgentsFile() error = %v", err)
	}

	raw, err := os.ReadFile(filepath.Join(codexHomeDir, "AGENTS.md"))
	if err != nil {
		t.Fatalf("read AGENTS.md: %v", err)
	}
	text := string(raw)
	for _, want := range []string{
		"Feishu lark-cli Access",
		"`LARK_CHANNEL_CONFIG`",
		"Run every lark-cli command directly through `command_execution`",
		"Do not invoke lark-cli through `mcp_tool_call`",
		"lark-cli docs +fetch --api-version v2",
		"Feishu Historical Attachment Recovery",
		"lark-cli im +chat-messages-list --as bot --chat-id <current_chat_id>",
		"lark-cli im +messages-resources-download --as bot --message-id <message_id>",
		"lark-cli auth login --no-wait --json --recommend",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("AGENTS.md missing %q in %q", want, text)
		}
	}
}

func TestRefreshCodexHomeAgentsFileDoesNotAddFeishuLarkCLIInstructionsForSourceOnly(t *testing.T) {
	root := t.TempDir()
	rt := newTestCodexRuntime(root, func(h agentruntime.Handle) (AgentRef, error) {
		return AgentRef{ID: "u-alice", Name: "alice", RuntimeID: h.RuntimeID, Instructions: "Prefer targeted tests."}, nil
	})
	codexHomeDir := filepath.Join(root, "agent-alice", ".codex", "home")
	sourcePath := filepath.Join(codexHomeDir, "runtime-extensions", "feishu-lark-cli", "generation-staged", "source", "config.json")
	if err := os.MkdirAll(filepath.Dir(sourcePath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sourcePath, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := rt.RefreshCodexHomeAgentsFile(context.Background(), agentruntime.Handle{RuntimeID: "rt-u-alice"}); err != nil {
		t.Fatalf("RefreshCodexHomeAgentsFile() error = %v", err)
	}

	raw, err := os.ReadFile(filepath.Join(codexHomeDir, "AGENTS.md"))
	if err != nil {
		t.Fatalf("read AGENTS.md: %v", err)
	}
	if strings.Contains(string(raw), "Feishu lark-cli Access") {
		t.Fatalf("AGENTS.md unexpectedly includes lark-cli instructions for source-only state: %q", string(raw))
	}
}

func TestRefreshCodexHomeAgentsFileAddsManagerConnectorRules(t *testing.T) {
	root := t.TempDir()
	rt := newTestCodexRuntime(root, func(h agentruntime.Handle) (AgentRef, error) {
		return AgentRef{ID: agent.ManagerUserID, Name: agent.ManagerName, RuntimeID: h.RuntimeID, Instructions: "Stay focused."}, nil
	})

	if err := rt.RefreshCodexHomeAgentsFile(context.Background(), agentruntime.Handle{RuntimeID: "rt-agent-manager"}); err != nil {
		t.Fatalf("RefreshCodexHomeAgentsFile() error = %v", err)
	}

	raw, err := os.ReadFile(filepath.Join(root, "agent-manager", ".codex", "home", "AGENTS.md"))
	if err != nil {
		t.Fatalf("read manager AGENTS.md: %v", err)
	}
	text := string(raw)
	for _, want := range []string{
		"GitHub Connector Access",
		"/api/v1/agents/agent-manager/connectors/github/credential",
		"X-CSGClaw-Connector-Capability: $CSGCLAW_CONNECTOR_CAPABILITY",
		"`access_token`",
		"Do not rely on connector tokens from environment variables",
		"external Codex GitHub app connector",
		"reconnect the CSGClaw GitHub OAuth connector",
		"Historical Attachment Recovery",
		`"$CSGCLAW_CLI" message list --channel <current_channel> --room-id <target_room_id>`,
		"jq '[.[] as $message | ($message.attachments // [])[]",
		"/api/v1/attachments/<attachment-id>",
		"curl -fsS -H \"Authorization: Bearer ${CSGCLAW_ACCESS_TOKEN:?}\"",
		"until durable CSGClaw history has been checked",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("manager AGENTS.md missing %q in %q", want, text)
		}
	}
	if strings.Contains(text, "on-demand-worker/v1") || strings.Contains(text, "task claim --task") {
		t.Fatalf("manager AGENTS.md includes Worker-only room policy: %q", text)
	}
}

func TestDecodeRuntimeOptionsNormalizesLocalWorkspaceDir(t *testing.T) {
	got, err := DecodeRuntimeOptions(map[string]any{
		"local_workspace_dir": "  /tmp/project  ",
	})
	if err != nil {
		t.Fatalf("DecodeRuntimeOptions() error = %v", err)
	}
	if got.LocalWorkspaceDir != "/tmp/project" {
		t.Fatalf("LocalWorkspaceDir = %q, want /tmp/project", got.LocalWorkspaceDir)
	}
}

func TestDecodeRuntimeOptionsPreservesAbsoluteWorkspaceDir(t *testing.T) {
	path := filepath.Join(t.TempDir(), "project ")
	got, err := DecodeRuntimeOptions(map[string]any{"local_workspace_dir": path})
	if err != nil || got.LocalWorkspaceDir != path {
		t.Fatalf("LocalWorkspaceDir = %q, err = %v, want %q", got.LocalWorkspaceDir, err, path)
	}
}

func TestDecodeRuntimeOptionsRejectsNonStringLocalWorkspaceDir(t *testing.T) {
	_, err := DecodeRuntimeOptions(map[string]any{
		"local_workspace_dir": 42,
	})
	if err == nil {
		t.Fatal("DecodeRuntimeOptions() error = nil, want error")
	}
}

func TestDecodeRuntimeOptionsExecutionMode(t *testing.T) {
	tests := []struct {
		name    string
		env     string
		raw     map[string]any
		want    string
		wantErr bool
	}{
		{name: "empty defaults standard", want: ExecutionModeStandard},
		{name: "stored read only defaults standard", raw: map[string]any{"execution_mode": "read_only"}, want: ExecutionModeStandard},
		{name: "read only", env: " read_only ", want: ExecutionModeReadOnly},
		{name: "read only overrides stored standard", env: "read_only", raw: map[string]any{"execution_mode": "standard"}, want: ExecutionModeReadOnly},
		{name: "standard overrides stored read only", env: "standard", raw: map[string]any{"execution_mode": "read_only"}, want: ExecutionModeStandard},
		{name: "invalid", env: "dangerous", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("CSGCLAW_EXECUTION_MODE", tt.env)
			got, err := DecodeRuntimeOptions(tt.raw)
			if tt.wantErr {
				if err == nil {
					t.Fatal("DecodeRuntimeOptions() error = nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("DecodeRuntimeOptions() error = %v", err)
			}
			if got.ExecutionMode != tt.want {
				t.Fatalf("ExecutionMode = %q, want %q", got.ExecutionMode, tt.want)
			}
		})
	}
}

func TestRuntimeStartUsesEnvironmentExecutionMode(t *testing.T) {
	for _, mode := range []string{"", ExecutionModeStandard, ExecutionModeReadOnly} {
		t.Run("mode="+mode, func(t *testing.T) {
			t.Setenv("CSGCLAW_EXECUTION_MODE", mode)
			want := mode
			if want == "" {
				want = ExecutionModeStandard
			}
			stored := ExecutionModeReadOnly
			if want == ExecutionModeReadOnly {
				stored = ExecutionModeStandard
			}
			rt := newTestCodexRuntime(t.TempDir(), func(h agentruntime.Handle) (AgentRef, error) {
				return AgentRef{ID: "u-alice", Name: "alice", RuntimeID: h.RuntimeID,
					RuntimeOptions: map[string]any{"execution_mode": stored}}, nil
			})
			originalManager := rt.deps.Manager
			started := false
			rt.deps.Manager = fakeManager{start: func(ctx context.Context, spec SessionSpec) (*Session, error) {
				started = true
				if spec.ExecutionMode != want {
					t.Fatalf("ExecutionMode = %q, want %q", spec.ExecutionMode, want)
				}
				return originalManager.Start(ctx, spec)
			}}
			if _, err := rt.Start(context.Background(), agentruntime.Handle{RuntimeID: "rt-u-alice"}); err != nil {
				t.Fatal(err)
			}
			if !started {
				t.Fatal("runtime session was not started")
			}
		})
	}
}

func TestDecodeRuntimeOptionsMemoryMode(t *testing.T) {
	tests := []struct {
		name    string
		raw     map[string]any
		want    string
		wantErr bool
	}{
		{name: "missing defaults enabled", raw: nil, want: MemoryModeEnabled},
		{name: "empty defaults enabled", raw: map[string]any{"memory_mode": "  "}, want: MemoryModeEnabled},
		{name: "disabled", raw: map[string]any{"memory_mode": " disabled "}, want: MemoryModeDisabled},
		{name: "invalid", raw: map[string]any{"memory_mode": "automatic"}, wantErr: true},
		{name: "non string", raw: map[string]any{"memory_mode": true}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := DecodeRuntimeOptions(tt.raw)
			if tt.wantErr {
				if err == nil {
					t.Fatal("DecodeRuntimeOptions() error = nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("DecodeRuntimeOptions() error = %v", err)
			}
			if got.MemoryMode != tt.want {
				t.Fatalf("MemoryMode = %q, want %q", got.MemoryMode, tt.want)
			}
		})
	}
}

func TestRuntimeOptionsSchemaIncludesLocalWorkspaceDir(t *testing.T) {
	rt := newTestCodexRuntime(t.TempDir(), func(h agentruntime.Handle) (AgentRef, error) {
		return AgentRef{ID: "u-alice", Name: "alice", RuntimeID: h.RuntimeID}, nil
	})

	got := rt.RuntimeOptionsSchema()
	if len(got) != 2 {
		t.Fatalf("RuntimeOptionsSchema() len = %d, want 2", len(got))
	}
	if got[0].Path != executionModeOptionKey || got[0].Type != "select" || got[0].DefaultValue != ExecutionModeStandard {
		t.Fatalf("RuntimeOptionsSchema()[0] = %#v, want execution mode select", got[0])
	}
	if !slices.Equal(got[0].Options, []string{ExecutionModeStandard, ExecutionModeReadOnly}) {
		t.Fatalf("RuntimeOptionsSchema()[0].Options = %q", got[0].Options)
	}
	if got[1].Path != "local_workspace_dir" || got[1].Type != "directory" || got[1].LabelZh != "本地工作目录" {
		t.Fatalf("RuntimeOptionsSchema()[1] = %#v, want local workspace directory", got[1])
	}
}

func TestRefreshCodexHomeAgentsFileAppendsManagedBlockToExistingUserFile(t *testing.T) {
	root := t.TempDir()
	rt := newTestCodexRuntime(root, func(h agentruntime.Handle) (AgentRef, error) {
		return AgentRef{ID: "u-alice", Name: "alice", RuntimeID: h.RuntimeID, Instructions: "Use Chinese in docs."}, nil
	})

	agentsPath := filepath.Join(root, "agent-alice", ".codex", "home", "AGENTS.md")
	if err := os.MkdirAll(filepath.Dir(agentsPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(agentsPath, []byte("# User AGENTS\n\nKeep custom notes here.\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := rt.RefreshCodexHomeAgentsFile(context.Background(), agentruntime.Handle{RuntimeID: "rt-u-alice"}); err != nil {
		t.Fatalf("RefreshCodexHomeAgentsFile() error = %v", err)
	}

	raw, err := os.ReadFile(agentsPath)
	if err != nil {
		t.Fatalf("read AGENTS.md: %v", err)
	}
	text := string(raw)
	if !strings.Contains(text, "# User AGENTS\n\nKeep custom notes here.") {
		t.Fatalf("AGENTS.md = %q, want preserved user content", text)
	}
	if !strings.Contains(text, "Use Chinese in docs.") {
		t.Fatalf("AGENTS.md = %q, want appended instructions block", text)
	}
}

func TestProvisionTemplateInstructionsDefersManagedProfileBlockUntilUpdate(t *testing.T) {
	root := t.TempDir()
	instructions := ""
	rt := newTestCodexRuntime(root, func(h agentruntime.Handle) (AgentRef, error) {
		return AgentRef{ID: "agent-alice", Name: "alice", RuntimeID: h.RuntimeID, Instructions: instructions}, nil
	})

	if err := rt.Provision(context.Background(), agentruntime.ProvisionRequest{
		RuntimeID:            "rt-agent-alice",
		AgentID:              "agent-alice",
		AgentName:            "alice",
		Instructions:         "request instructions must be ignored",
		TemplateInstructions: "# Template Base\n\nKeep this content.\n",
	}); err != nil {
		t.Fatalf("Provision() error = %v", err)
	}
	agentsPath := filepath.Join(root, "agent-alice", ".codex", "home", "AGENTS.md")
	raw, err := os.ReadFile(agentsPath)
	if err != nil {
		t.Fatalf("read provisioned AGENTS.md: %v", err)
	}
	if got, want := string(raw), "# Template Base\n\nKeep this content.\n"; got != want {
		t.Fatalf("provisioned AGENTS.md = %q, want %q", got, want)
	}
	if strings.Contains(string(raw), "CSGCLAW-INSTRUCTIONS") || strings.Contains(string(raw), "request instructions") {
		t.Fatalf("provisioned AGENTS.md unexpectedly contains managed profile instructions: %q", string(raw))
	}
	workspaceAgentsPath := filepath.Join(root, "agent-alice", ".codex", "workspace", "AGENTS.md")
	if workspaceRaw, err := os.ReadFile(workspaceAgentsPath); err == nil {
		if strings.Contains(string(workspaceRaw), "# Template Base") {
			t.Fatalf("workspace AGENTS.md contains agent-global template instructions: %q", string(workspaceRaw))
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("read workspace AGENTS.md: %v", err)
	}

	instructions = "Prefer targeted tests."
	if err := rt.RefreshCodexHomeAgentsFile(context.Background(), agentruntime.Handle{RuntimeID: "rt-agent-alice"}); err != nil {
		t.Fatalf("RefreshCodexHomeAgentsFile() error = %v", err)
	}
	raw, err = os.ReadFile(agentsPath)
	if err != nil {
		t.Fatalf("read updated AGENTS.md: %v", err)
	}
	text := string(raw)
	if !strings.Contains(text, "# Template Base\n\nKeep this content.") || !strings.Contains(text, "Prefer targeted tests.") {
		t.Fatalf("updated AGENTS.md did not preserve base and add managed instructions: %q", text)
	}
}

func TestRefreshCodexHomeAgentsFileReplacesExistingInstructionsBlock(t *testing.T) {
	root := t.TempDir()
	rt := newTestCodexRuntime(root, func(h agentruntime.Handle) (AgentRef, error) {
		return AgentRef{ID: "u-alice", Name: "alice", RuntimeID: h.RuntimeID, Instructions: "New instructions."}, nil
	})

	agentsPath := filepath.Join(root, "agent-alice", ".codex", "home", "AGENTS.md")
	if err := os.MkdirAll(filepath.Dir(agentsPath), 0o755); err != nil {
		t.Fatal(err)
	}
	oldBlock := `<!-- BEGIN CSGCLAW-INSTRUCTIONS (auto-generated; do not edit) -->

# CSGClaw Instructions

old block

<!-- END CSGCLAW-INSTRUCTIONS -->
`
	if err := os.WriteFile(agentsPath, []byte("# User AGENTS\n\n"+oldBlock+"\nProject footer.\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := rt.RefreshCodexHomeAgentsFile(context.Background(), agentruntime.Handle{RuntimeID: "rt-u-alice"}); err != nil {
		t.Fatalf("RefreshCodexHomeAgentsFile() error = %v", err)
	}

	raw, err := os.ReadFile(agentsPath)
	if err != nil {
		t.Fatalf("read AGENTS.md: %v", err)
	}
	text := string(raw)
	if strings.Contains(text, "old block") {
		t.Fatalf("AGENTS.md = %q, want old instructions block removed", text)
	}
	if !strings.Contains(text, "New instructions.") {
		t.Fatalf("AGENTS.md = %q, want new instructions block inserted", text)
	}
	if !strings.Contains(text, "Project footer.") {
		t.Fatalf("AGENTS.md = %q, want suffix preserved", text)
	}
	if !strings.Contains(text, "BEGIN CSGCLAW-INSTRUCTIONS (auto-generated; do not edit)") {
		t.Fatalf("AGENTS.md = %q, want new marker present", text)
	}
}

func TestRefreshCodexHomeAgentsFileIsIdempotent(t *testing.T) {
	root := t.TempDir()
	rt := newTestCodexRuntime(root, func(h agentruntime.Handle) (AgentRef, error) {
		return AgentRef{ID: "u-alice", Name: "alice", RuntimeID: h.RuntimeID, Instructions: "Stay focused."}, nil
	})

	handle := agentruntime.Handle{RuntimeID: "rt-u-alice"}
	if err := rt.RefreshCodexHomeAgentsFile(context.Background(), handle); err != nil {
		t.Fatalf("first RefreshCodexHomeAgentsFile() error = %v", err)
	}
	agentsPath := filepath.Join(root, "agent-alice", ".codex", "home", "AGENTS.md")
	first, err := os.ReadFile(agentsPath)
	if err != nil {
		t.Fatalf("read first AGENTS.md: %v", err)
	}

	if err := rt.RefreshCodexHomeAgentsFile(context.Background(), handle); err != nil {
		t.Fatalf("second RefreshCodexHomeAgentsFile() error = %v", err)
	}
	second, err := os.ReadFile(agentsPath)
	if err != nil {
		t.Fatalf("read second AGENTS.md: %v", err)
	}

	if string(first) != string(second) {
		t.Fatalf("AGENTS.md changed between refreshes:\nfirst:\n%s\nsecond:\n%s", string(first), string(second))
	}
	if got, want := strings.Count(string(second), "BEGIN CSGCLAW-INSTRUCTIONS (auto-generated; do not edit)"), 1; got != want {
		t.Fatalf("instructions block start count = %d, want %d", got, want)
	}
}

func TestSyncWorkspaceAgentsFileRefreshesCodexHomeAgentsFileWithoutTouchingWorkspace(t *testing.T) {
	root := t.TempDir()
	oldWorkspace := filepath.Join(root, "old")
	newWorkspace := filepath.Join(root, "new")
	rt := newTestCodexRuntime(root, func(h agentruntime.Handle) (AgentRef, error) {
		return AgentRef{
			ID:           "u-alice",
			Name:         "alice",
			RuntimeID:    h.RuntimeID,
			Instructions: "Stay focused.",
			RuntimeOptions: map[string]any{
				"local_workspace_dir": newWorkspace,
			},
		}, nil
	})

	homeAgentsPath := filepath.Join(root, "agent-alice", ".codex", "home", "AGENTS.md")
	if err := os.MkdirAll(filepath.Dir(homeAgentsPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(homeAgentsPath, []byte("# User AGENTS\n\nKeep this.\n\n"+runtimeinstructions.RenderAgentsInstructionsBlock("Old instructions.")), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := rt.SyncWorkspaceAgentsFile(context.Background(), agentruntime.Handle{RuntimeID: "rt-u-alice"}, map[string]any{
		"local_workspace_dir": oldWorkspace,
	}); err != nil {
		t.Fatalf("SyncWorkspaceAgentsFile() error = %v", err)
	}

	homeRaw, err := os.ReadFile(homeAgentsPath)
	if err != nil {
		t.Fatalf("read codex home AGENTS.md: %v", err)
	}
	homeText := string(homeRaw)
	if !strings.Contains(homeText, "# User AGENTS\n\nKeep this.") {
		t.Fatalf("codex home AGENTS.md = %q, want user content preserved", homeText)
	}
	if strings.Contains(homeText, "Old instructions.") {
		t.Fatalf("codex home AGENTS.md = %q, want old managed block replaced", homeText)
	}
	if !strings.Contains(homeText, "Stay focused.") {
		t.Fatalf("codex home AGENTS.md = %q, want new instructions", homeText)
	}
	for _, workspace := range []string{oldWorkspace, newWorkspace} {
		if _, err := os.Stat(filepath.Join(workspace, "AGENTS.md")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s AGENTS.md stat error = %v, want not exist", workspace, err)
		}
	}
}

func TestSyncWorkspaceAgentsFileCreatesCodexHomeAgentsFileWhenWorkspaceChanges(t *testing.T) {
	root := t.TempDir()
	oldWorkspace := filepath.Join(root, "old")
	newWorkspace := filepath.Join(root, "new")
	rt := newTestCodexRuntime(root, func(h agentruntime.Handle) (AgentRef, error) {
		return AgentRef{
			ID:           "u-alice",
			Name:         "alice",
			RuntimeID:    h.RuntimeID,
			Instructions: "Stay focused.",
			RuntimeOptions: map[string]any{
				"local_workspace_dir": newWorkspace,
			},
		}, nil
	})

	if err := rt.SyncWorkspaceAgentsFile(context.Background(), agentruntime.Handle{RuntimeID: "rt-u-alice"}, map[string]any{
		"local_workspace_dir": oldWorkspace,
	}); err != nil {
		t.Fatalf("SyncWorkspaceAgentsFile() error = %v", err)
	}

	homeRaw, err := os.ReadFile(filepath.Join(root, "agent-alice", ".codex", "home", "AGENTS.md"))
	if err != nil {
		t.Fatalf("read codex home AGENTS.md: %v", err)
	}
	if !strings.Contains(string(homeRaw), "Stay focused.") {
		t.Fatalf("codex home AGENTS.md = %q, want instructions", string(homeRaw))
	}
	for _, workspace := range []string{oldWorkspace, newWorkspace} {
		if _, err := os.Stat(filepath.Join(workspace, "AGENTS.md")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s AGENTS.md stat error = %v, want not exist", workspace, err)
		}
	}
}

func TestRuntimeStopAndDelete(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	calledStop := false
	rt := New(Dependencies{
		BinaryProvider: fakeBinaryProvider{path: "/tmp/codex"},
		AgentHome: func(agentName string) (string, error) {
			return filepath.Join(root, agentName), nil
		},
		ResolveAgent: func(h agentruntime.Handle) (AgentRef, error) {
			return AgentRef{ID: "u-alice", Name: "alice", RuntimeID: h.RuntimeID}, nil
		},
		Manager: fakeManager{
			start: func(_ context.Context, spec SessionSpec) (*Session, error) {
				return &Session{
					RuntimeID:    spec.RuntimeID,
					AgentID:      spec.AgentID,
					AgentName:    spec.AgentName,
					SessionID:    "sess-2",
					BinaryPath:   spec.BinaryPath,
					WorkspaceDir: spec.WorkspaceDir,
					HomeDir:      spec.HomeDir,
					CodexHomeDir: spec.CodexHomeDir,
					StderrPath:   spec.StderrPath,
					CreatedAt:    time.Now().UTC(),
					StartedAt:    time.Now().UTC(),
				}, nil
			},
			stop: func(_ context.Context, handle SessionHandle) error {
				calledStop = true
				return nil
			},
		},
	})

	handle, err := rt.New(context.Background(), agentruntime.Spec{
		RuntimeID: "rt-u-alice",
		AgentID:   "u-alice",
		AgentName: "alice",
	})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	state, err := rt.Stop(context.Background(), handle)
	if err != nil {
		t.Fatalf("Stop() error = %v", err)
	}
	if !calledStop {
		t.Fatalf("Stop() did not call manager.Stop")
	}
	if state != agentruntime.StateStopped {
		t.Fatalf("Stop() state = %q, want %q", state, agentruntime.StateStopped)
	}

	if err := rt.Delete(context.Background(), handle); err != nil {
		t.Fatalf("Delete() error = %v", err)
	}
	runtimeDir := filepath.Join(root, "agent-alice", ".codex")
	for _, preservedPath := range []string{filepath.Join(runtimeDir, workspaceDirName), filepath.Join(runtimeDir, sessionFileName)} {
		if _, err := os.Stat(preservedPath); err != nil {
			t.Fatalf("preserved recreate state %s stat error = %v", preservedPath, err)
		}
	}
	if _, err := os.Stat(filepath.Join(runtimeDir, homeDirName, configFileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("generated runtime config stat error = %v, want not exist", err)
	}
}

func TestStopProcessTreatsExitedProcessAsStopped(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start short-lived process: %v", err)
	}
	pid := cmd.Process.Pid
	if err := cmd.Wait(); err != nil {
		t.Fatalf("wait for short-lived process: %v", err)
	}

	if err := stopProcess(pid); err != nil {
		t.Fatalf("stopProcess(%d) after exit error = %v, want nil", pid, err)
	}
}

func TestBuildSessionEnvOnlyInjectsOpenAIAPIKey(t *testing.T) {
	t.Setenv("HOME", "/host-home")
	t.Setenv("OPENAI_BASE_URL", "https://host.example/v1")
	t.Setenv("OPENAI_API_KEY", "host-key")
	t.Setenv("OPENAI_MODEL", "host-model")
	t.Setenv("ZDOTDIR", "/host-zdotdir")
	t.Setenv("BASH_ENV", "/host-bashenv")
	t.Setenv("ENV", "/host-env")
	t.Setenv("LARKSUITE_CLI_CONFIG_DIR", "/host-lark-cli")
	t.Setenv("LARK_CHANNEL", "1")
	t.Setenv("LARK_CHANNEL_HOME", "/host/lark-channel")
	t.Setenv("LARK_CHANNEL_PROFILE", "host-profile")
	t.Setenv("LARK_CHANNEL_CONFIG", "/host/lark-channel/config.json")

	env := buildSessionEnv(SessionSpec{
		AgentID:      "agent-dev",
		HomeDir:      "/host-home",
		CodexHomeDir: "/tmp/runtime-codex-home",
		Profile: agentruntime.Profile{
			ModelID: " gpt-5.5 ",
			BaseURL: "https://runtime.example/v1/",
			APIKey:  " runtime-key ",
			Env: map[string]string{
				"OPENAI_BASE_URL":          "https://env.example/v1",
				"OPENAI_API_KEY":           "env-key",
				"OPENAI_MODEL":             "env-model",
				"LARKSUITE_CLI_CONFIG_DIR": "/profile-lark-cli",
				"LARK_CHANNEL":             "0",
				"LARK_CHANNEL_CONFIG":      "/profile/lark-channel/config.json",
				" EXTRA_FLAG ":             " 1 ",
				"CSGCLAW_CLI":              "/bundle with spaces/bin/csgclaw-cli",
			},
		},
	})

	envMap := make(map[string]string, len(env))
	for _, entry := range env {
		key, value, ok := strings.Cut(entry, "=")
		if !ok {
			t.Fatalf("invalid env entry %q", entry)
		}
		envMap[key] = value
	}

	if got, want := envMap["HOME"], "/host-home"; got != want {
		t.Fatalf("HOME = %q, want %q", got, want)
	}
	if got, want := envMap["CSGCLAW_CLI"], "/bundle with spaces/bin/csgclaw-cli"; got != want {
		t.Fatalf("CSGCLAW_CLI = %q, want %q", got, want)
	}
	if got, want := envMap["CODEX_HOME"], "/tmp/runtime-codex-home"; got != want {
		t.Fatalf("CODEX_HOME = %q, want %q", got, want)
	}
	if got, want := envMap["OPENAI_API_KEY"], "runtime-key"; got != want {
		t.Fatalf("OPENAI_API_KEY = %q, want %q", got, want)
	}
	if got := envMap["OPENAI_BASE_URL"]; got != "https://host.example/v1" {
		t.Fatalf("OPENAI_BASE_URL = %q, want host value preserved", got)
	}
	if got := envMap["OPENAI_MODEL"]; got != "host-model" {
		t.Fatalf("OPENAI_MODEL = %q, want host value preserved", got)
	}
	if got, want := envMap["EXTRA_FLAG"], "1"; got != want {
		t.Fatalf("EXTRA_FLAG = %q, want %q", got, want)
	}
	if got, want := envMap["LARKSUITE_CLI_CONFIG_DIR"], filepath.Join("/tmp/runtime-codex-home", "connectors", "feishu-disabled"); got != want {
		t.Fatalf("disabled config directory=%q, want %q", got, want)
	}
	for _, key := range []string{"ZDOTDIR", "BASH_ENV", "ENV", "LARK_CHANNEL", "LARK_CHANNEL_HOME", "LARK_CHANNEL_PROFILE", "LARK_CHANNEL_CONFIG"} {
		if got, ok := envMap[key]; ok {
			t.Fatalf("%s = %q, want omitted from runtime env", key, got)
		}
	}
}

func TestBuildSessionEnvInjectsLarkCLIOnlyWhenBound(t *testing.T) {
	codexHomeDir := t.TempDir()
	projection := seedManagedLarkProjection(t, codexHomeDir, "agent-dev")

	env, digests, err := buildSessionEnvironment(SessionSpec{
		AgentID:      "agent-dev",
		HomeDir:      "/host-home",
		CodexHomeDir: codexHomeDir,
		Profile:      agentruntime.Profile{APIKey: "runtime-key"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if digests[projection.Name] != projection.Digest {
		t.Fatal("loaded generation digest missing")
	}
	envMap := make(map[string]string, len(env))
	for _, entry := range env {
		key, value, _ := strings.Cut(entry, "=")
		envMap[key] = value
	}

	if got, want := envMap["LARKSUITE_CLI_CONFIG_DIR"], projection.Environment["LARKSUITE_CLI_CONFIG_DIR"]; got != want {
		t.Fatalf("LARKSUITE_CLI_CONFIG_DIR = %q, want %q", got, want)
	}
	if got, want := envMap["LARK_CHANNEL"], "1"; got != want {
		t.Fatalf("LARK_CHANNEL = %q, want %q", got, want)
	}
	if got, want := envMap["LARK_CHANNEL_HOME"], codexHomeDir; got != want {
		t.Fatalf("LARK_CHANNEL_HOME = %q, want %q", got, want)
	}
	if got, want := envMap["LARK_CHANNEL_PROFILE"], "agent-dev"; got != want {
		t.Fatalf("LARK_CHANNEL_PROFILE = %q, want %q", got, want)
	}
	if got, want := envMap["LARK_CHANNEL_CONFIG"], projection.Environment["LARK_CHANNEL_CONFIG"]; got != want {
		t.Fatalf("LARK_CHANNEL_CONFIG = %q, want %q", got, want)
	}
}

func TestBuildSessionEnvReadOnlyOmitsHostAndProfileEnvironment(t *testing.T) {
	t.Setenv("HOST_SECRET", "do-not-inherit")
	t.Setenv("PATH", "/usr/bin")
	env := buildSessionEnv(SessionSpec{
		HomeDir:       "/runtime-home",
		CodexHomeDir:  "/runtime-codex-home",
		ExecutionMode: ExecutionModeReadOnly,
		Profile: agentruntime.Profile{
			APIKey: "runtime-key",
			Env:    map[string]string{"PROFILE_SECRET": "do-not-inherit"},
		},
	})
	envMap := make(map[string]string, len(env))
	for _, entry := range env {
		key, value, _ := strings.Cut(entry, "=")
		envMap[key] = value
	}
	if envMap["HOST_SECRET"] != "" || envMap["PROFILE_SECRET"] != "" {
		t.Fatalf("read-only env leaked secrets: %#v", envMap)
	}
	if envMap["HOME"] != "/runtime-home" || envMap["CODEX_HOME"] != "/runtime-codex-home" || envMap["OPENAI_API_KEY"] != "runtime-key" {
		t.Fatalf("read-only env missing runtime keys: %#v", envMap)
	}
}

func TestDeleteRetriesTransientRuntimeDirRemovalError(t *testing.T) {
	root := t.TempDir()
	rt := New(Dependencies{
		BinaryProvider: fakeBinaryProvider{path: "/tmp/codex"},
		AgentHome: func(agentName string) (string, error) {
			return filepath.Join(root, agentName), nil
		},
		ResolveAgent: func(h agentruntime.Handle) (AgentRef, error) {
			return AgentRef{
				ID:        "u-alice",
				Name:      "alice",
				RuntimeID: h.RuntimeID,
			}, nil
		},
		Manager: fakeManager{
			start: func(_ context.Context, spec SessionSpec) (*Session, error) {
				return &Session{
					RuntimeID:    spec.RuntimeID,
					AgentID:      spec.AgentID,
					AgentName:    spec.AgentName,
					SessionID:    "sess-test",
					BinaryPath:   spec.BinaryPath,
					WorkspaceDir: spec.WorkspaceDir,
					HomeDir:      spec.HomeDir,
					CodexHomeDir: spec.CodexHomeDir,
					StderrPath:   spec.StderrPath,
					CreatedAt:    time.Now().UTC(),
					StartedAt:    time.Now().UTC(),
				}, nil
			},
		},
	})

	handle, err := rt.New(context.Background(), agentruntime.Spec{
		RuntimeID: "rt-u-alice",
		AgentID:   "u-alice",
		AgentName: "alice",
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	runtimeDir := filepath.Join(root, "agent-alice", ".codex")
	if err := os.MkdirAll(filepath.Join(runtimeDir, "home", "tmp", "plugins-clone", "plugins"), 0o755); err != nil {
		t.Fatalf("os.MkdirAll(runtime tmp dir) error = %v", err)
	}
	if err := os.WriteFile(filepath.Join(runtimeDir, "home", "tmp", "plugins-clone", "plugins", "cache.txt"), []byte("cache"), 0o600); err != nil {
		t.Fatalf("os.WriteFile(cache.txt) error = %v", err)
	}

	var removeCalls int
	rt.deps.RemoveAll = func(path string) error {
		removeCalls++
		if path == runtimeDir && removeCalls == 1 {
			return &os.PathError{Op: "unlinkat", Path: filepath.Join(runtimeDir, "home", "stderr.log"), Err: errors.New("The process cannot access the file because it is being used by another process.")}
		}
		return os.RemoveAll(path)
	}

	err = rt.Delete(context.Background(), handle)
	if err != nil {
		t.Fatalf("Delete() error = %v", err)
	}
	if removeCalls != 2 {
		t.Fatalf("RemoveAll() calls = %d, want 2", removeCalls)
	}
	for _, preservedPath := range []string{filepath.Join(runtimeDir, workspaceDirName), filepath.Join(runtimeDir, sessionFileName)} {
		if _, err := os.Stat(preservedPath); err != nil {
			t.Fatalf("preserved recreate state %s stat error = %v", preservedPath, err)
		}
	}
	if _, err := os.Stat(filepath.Join(runtimeDir, homeDirName, configFileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("generated runtime config stat error = %v, want not exist", err)
	}
}

func TestDeleteStopsLiveSessionWhenRuntimeMetadataIsMissing(t *testing.T) {
	root := t.TempDir()
	runtimeDir := filepath.Join(root, "agent-manager", ".codex")
	if err := os.MkdirAll(runtimeDir, 0o755); err != nil {
		t.Fatalf("os.MkdirAll(runtime dir) error = %v", err)
	}

	stopCalls := 0
	rt := New(Dependencies{
		AgentHome: func(string) (string, error) {
			return filepath.Join(root, "agent-manager"), nil
		},
		ResolveAgent: func(h agentruntime.Handle) (AgentRef, error) {
			return AgentRef{
				ID:        agent.ManagerUserID,
				Name:      agent.ManagerName,
				RuntimeID: h.RuntimeID,
			}, nil
		},
		Manager: fakeManager{
			stop: func(_ context.Context, handle SessionHandle) error {
				stopCalls++
				if handle.RuntimeID != "rt-agent-manager" {
					t.Fatalf("Stop() runtime id = %q, want rt-agent-manager", handle.RuntimeID)
				}
				return nil
			},
		},
	})

	err := rt.Delete(context.Background(), agentruntime.Handle{RuntimeID: "rt-agent-manager"})
	if err != nil {
		t.Fatalf("Delete() error = %v", err)
	}
	if stopCalls != 1 {
		t.Fatalf("session manager Stop() calls = %d, want 1", stopCalls)
	}
	if _, err := os.Stat(runtimeDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("runtime dir stat error = %v, want not exist", err)
	}
}

func TestDeleteStopsUntrackedRuntimeProcessesBeforeRemoval(t *testing.T) {
	root := t.TempDir()
	runtimeDir := filepath.Join(root, "agent-manager", ".codex")
	if err := os.MkdirAll(runtimeDir, 0o755); err != nil {
		t.Fatalf("os.MkdirAll(runtime dir) error = %v", err)
	}

	var steps []string
	rt := New(Dependencies{
		AgentHome: func(string) (string, error) {
			return filepath.Join(root, "agent-manager"), nil
		},
		ResolveAgent: func(h agentruntime.Handle) (AgentRef, error) {
			return AgentRef{
				ID:        agent.ManagerUserID,
				Name:      agent.ManagerName,
				RuntimeID: h.RuntimeID,
			}, nil
		},
		Manager: fakeManager{
			stop: func(context.Context, SessionHandle) error {
				steps = append(steps, "stop-session")
				return os.ErrNotExist
			},
		},
		StopRuntimeProcesses: func(path string) ([]int, error) {
			steps = append(steps, "stop-untracked")
			if path != runtimeDir {
				t.Fatalf("StopRuntimeProcesses() path = %q, want %q", path, runtimeDir)
			}
			return []int{123}, nil
		},
		RemoveAll: func(path string) error {
			steps = append(steps, "remove")
			return os.RemoveAll(path)
		},
	})

	if err := rt.Delete(context.Background(), agentruntime.Handle{RuntimeID: "rt-agent-manager"}); err != nil {
		t.Fatalf("Delete() error = %v", err)
	}
	if got, want := steps, []string{"stop-session", "stop-untracked", "remove"}; !slices.Equal(got, want) {
		t.Fatalf("Delete() steps = %q, want %q", got, want)
	}
}

func TestDeletePreservesDurableStateForRuntimeRecreate(t *testing.T) {
	root := t.TempDir()
	agentHome := filepath.Join(root, "agent-manager")
	runtimeDir := filepath.Join(agentHome, ".codex")
	codexHomeDir := filepath.Join(runtimeDir, homeDirName)
	projection := seedManagedLarkProjection(t, codexHomeDir, "agent-manager")
	preservedFiles := map[string]string{
		filepath.Join(codexHomeDir, "AGENTS.md"):                                                       "custom Manager rules\n",
		filepath.Join(runtimeDir, "manager-v0.12.0.md.bak"):                                            "manual backup\n",
		filepath.Join(runtimeDir, "manager-workspace-"+managerDigest("old")+".md.bak"):                 "automatic backup\n",
		filepath.Join(runtimeDir, workspaceDirName, "project.txt"):                                     "workspace state\n",
		filepath.Join(runtimeDir, sessionFileName):                                                     `{"conversation_sessions":{"room":"thread"}}`,
		filepath.Join(runtimeDir, homeDirName, "memories", readableMemoryFileName):                     "# Durable memory\n",
		filepath.Join(runtimeDir, homeDirName, "memories", "extensions", "ad_hoc", "notes", "keep.md"): "pending update\n",
		filepath.Join(runtimeDir, homeDirName, "memories_1.sqlite"):                                    "memory db\n",
		filepath.Join(runtimeDir, homeDirName, "memories_1.sqlite-wal"):                                "memory wal\n",
		filepath.Join(runtimeDir, homeDirName, "sessions", "rollout.jsonl"):                            "session history\n",
		filepath.Join(runtimeDir, homeDirName, "state_5.sqlite"):                                       "thread db\n",
		filepath.Join(runtimeDir, homeDirName, "state_5.sqlite-wal"):                                   "thread wal\n",
		filepath.Join(runtimeDir, homeDirName, "goals_1.sqlite"):                                       "goals db\n",
		filepath.Join(runtimeDir, homeDirName, "auth.json"):                                            "auth state\n",
		filepath.Join(runtimeDir, homeDirName, "plugins", "demo", "plugin.json"):                       "plugin state\n",
		filepath.Join(runtimeDir, homeDirName, "rules", "default.rules"):                               "rules state\n",
		filepath.Join(runtimeDir, homeDirName, "hooks.json"):                                           "hooks state\n",
		filepath.Join(runtimeDir, homeDirName, "installation_id"):                                      "installation state\n",
	}
	ephemeralFiles := map[string]string{
		filepath.Join(runtimeDir, homeDirName, configFileName):                  "features.memories = true\n",
		filepath.Join(runtimeDir, homeDirName, modelCatalogFileName):            "{}\n",
		filepath.Join(runtimeDir, homeDirName, "logs_2.sqlite"):                 "logs\n",
		filepath.Join(runtimeDir, homeDirName, "queue_1.sqlite"):                "queue\n",
		filepath.Join(runtimeDir, homeDirName, "tmp", "pending"):                "tmp\n",
		filepath.Join(runtimeDir, homeDirName, "shell_snapshots", "snapshot"):   "snapshot\n",
		filepath.Join(runtimeDir, homeDirName, "thread-writer-locks", "lock"):   "lock\n",
		filepath.Join(runtimeDir, homeDirName, "mcp-oauth-locks", "oauth.lock"): "lock\n",
		filepath.Join(runtimeDir, runtimeFileName):                              `{"runtime_id":"rt-agent-manager","state":"stopped"}`,
	}
	writeFiles := func(files map[string]string) {
		t.Helper()
		for path, content := range files {
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	writeFiles(preservedFiles)
	writeFiles(ephemeralFiles)

	rt := New(Dependencies{
		AgentHome: func(string) (string, error) { return agentHome, nil },
		ResolveAgent: func(h agentruntime.Handle) (AgentRef, error) {
			return AgentRef{ID: agent.ManagerUserID, Name: agent.ManagerName, RuntimeID: h.RuntimeID}, nil
		},
		Manager: fakeManager{stop: func(context.Context, SessionHandle) error { return os.ErrNotExist }},
	})

	if err := rt.Delete(context.Background(), agentruntime.Handle{RuntimeID: "rt-agent-manager"}); err != nil {
		t.Fatalf("Delete() error = %v", err)
	}
	for path, want := range preservedFiles {
		raw, err := os.ReadFile(path)
		if err != nil || string(raw) != want {
			t.Fatalf("preserved file %s = %q, %v; want %q", path, raw, err, want)
		}
	}
	store, err := extensionStore(codexHomeDir)
	if err != nil {
		t.Fatal(err)
	}
	preserved, found, err := store.Load(projection.Name)
	if err != nil || !found || preserved.Digest != projection.Digest {
		t.Fatal("Feishu lark-cli binding was not preserved across runtime recreate")
	}
	for path := range ephemeralFiles {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("ephemeral runtime file %s survived Delete(): %v", path, err)
		}
	}
	matches, err := filepath.Glob(filepath.Join(agentHome, ".csgclaw-codex-state-*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 0 {
		t.Fatalf("temporary state preservation directories remain: %q", matches)
	}
}

func TestDeleteRestoresPreservedStateWhenRuntimeRemovalFails(t *testing.T) {
	root := t.TempDir()
	agentHome := filepath.Join(root, "agent-manager")
	runtimeDir := filepath.Join(agentHome, ".codex")
	preservedPath := filepath.Join(runtimeDir, workspaceDirName, "project.txt")
	if err := os.MkdirAll(filepath.Dir(preservedPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(preservedPath, []byte("workspace state\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	removeErr := errors.New("permanent removal failure")
	rt := New(Dependencies{
		AgentHome: func(string) (string, error) { return agentHome, nil },
		ResolveAgent: func(h agentruntime.Handle) (AgentRef, error) {
			return AgentRef{ID: agent.ManagerUserID, Name: agent.ManagerName, RuntimeID: h.RuntimeID}, nil
		},
		Manager:   fakeManager{stop: func(context.Context, SessionHandle) error { return os.ErrNotExist }},
		RemoveAll: func(string) error { return removeErr },
	})

	err := rt.Delete(context.Background(), agentruntime.Handle{RuntimeID: "rt-agent-manager"})
	if !errors.Is(err, removeErr) {
		t.Fatalf("Delete() error = %v, want %v", err, removeErr)
	}
	raw, err := os.ReadFile(preservedPath)
	if err != nil || string(raw) != "workspace state\n" {
		t.Fatalf("restored workspace state = %q, %v", raw, err)
	}
	matches, err := filepath.Glob(filepath.Join(agentHome, ".csgclaw-codex-state-*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 0 {
		t.Fatalf("temporary state preservation directories remain: %q", matches)
	}
}

func TestRemoveRuntimeDirRetriesLockedPluginCloneFetchHead(t *testing.T) {
	root := t.TempDir()
	runtimeDir := filepath.Join(root, "agent-alice", ".codex")
	fetchHeadPath := filepath.Join(runtimeDir, "home", ".tmp", "plugins-clone-tHtJ6o", ".git", "FETCH_HEAD")
	if err := os.MkdirAll(filepath.Dir(fetchHeadPath), 0o755); err != nil {
		t.Fatalf("os.MkdirAll(plugin clone git dir) error = %v", err)
	}
	if err := os.WriteFile(fetchHeadPath, []byte("ref"), 0o600); err != nil {
		t.Fatalf("os.WriteFile(FETCH_HEAD) error = %v", err)
	}

	origInitialDelay := runtimeDirRemoveInitialDelay
	origMaxDelay := runtimeDirRemoveMaxDelay
	origTries := runtimeDirRemoveTries
	runtimeDirRemoveInitialDelay = time.Millisecond
	runtimeDirRemoveMaxDelay = time.Millisecond
	runtimeDirRemoveTries = 6
	t.Cleanup(func() {
		runtimeDirRemoveInitialDelay = origInitialDelay
		runtimeDirRemoveMaxDelay = origMaxDelay
		runtimeDirRemoveTries = origTries
	})

	var removeCalls int
	rt := New(Dependencies{
		RemoveAll: func(path string) error {
			removeCalls++
			if path == runtimeDir && removeCalls < 4 {
				return &os.PathError{
					Op:   "unlinkat",
					Path: fetchHeadPath,
					Err:  syscall.EBUSY,
				}
			}
			return os.RemoveAll(path)
		},
	})

	if err := rt.removeRuntimeDir(context.Background(), "rt-u-alice", runtimeDir); err != nil {
		t.Fatalf("removeRuntimeDir() error = %v", err)
	}
	if removeCalls != 4 {
		t.Fatalf("RemoveAll() calls = %d, want 4", removeCalls)
	}
	if _, err := os.Stat(runtimeDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("runtime dir stat error = %v, want not exist", err)
	}
}

func TestRemoveRuntimeDirRetriesNonEmptyDirectory(t *testing.T) {
	root := t.TempDir()
	runtimeDir := filepath.Join(root, "agent-manager", ".codex")
	blockedDir := filepath.Join(runtimeDir, "home", "tmp", "arg0", "codex-arg0zMf3j5")
	if err := os.MkdirAll(blockedDir, 0o755); err != nil {
		t.Fatalf("os.MkdirAll(blocked runtime dir) error = %v", err)
	}
	if err := os.WriteFile(filepath.Join(blockedDir, "pending"), []byte("pending"), 0o600); err != nil {
		t.Fatalf("os.WriteFile(pending) error = %v", err)
	}

	origInitialDelay := runtimeDirRemoveInitialDelay
	origMaxDelay := runtimeDirRemoveMaxDelay
	origTries := runtimeDirRemoveTries
	runtimeDirRemoveInitialDelay = time.Millisecond
	runtimeDirRemoveMaxDelay = time.Millisecond
	runtimeDirRemoveTries = 4
	t.Cleanup(func() {
		runtimeDirRemoveInitialDelay = origInitialDelay
		runtimeDirRemoveMaxDelay = origMaxDelay
		runtimeDirRemoveTries = origTries
	})

	var removeCalls int
	rt := New(Dependencies{
		RemoveAll: func(path string) error {
			removeCalls++
			if path == runtimeDir && removeCalls < 3 {
				return &os.PathError{Op: "unlinkat", Path: blockedDir, Err: syscall.ENOTEMPTY}
			}
			return os.RemoveAll(path)
		},
	})

	if err := rt.removeRuntimeDir(context.Background(), "rt-agent-manager", runtimeDir); err != nil {
		t.Fatalf("removeRuntimeDir() error = %v", err)
	}
	if removeCalls != 3 {
		t.Fatalf("RemoveAll() calls = %d, want 3", removeCalls)
	}
}

func TestRemoveRuntimeDirFailureReportsDiagnostics(t *testing.T) {
	root := t.TempDir()
	runtimeDir := filepath.Join(root, "agent-manager", ".codex")
	blockedDir := filepath.Join(runtimeDir, "home", "tmp", "arg0", "codex-arg0zMf3j5")
	if err := os.MkdirAll(blockedDir, 0o755); err != nil {
		t.Fatalf("os.MkdirAll(blocked runtime dir) error = %v", err)
	}
	if err := os.WriteFile(filepath.Join(blockedDir, ".nfs0000000000000001"), []byte("pending"), 0o600); err != nil {
		t.Fatalf("os.WriteFile(.nfs file) error = %v", err)
	}

	origInitialDelay := runtimeDirRemoveInitialDelay
	origMaxDelay := runtimeDirRemoveMaxDelay
	origTries := runtimeDirRemoveTries
	runtimeDirRemoveInitialDelay = time.Millisecond
	runtimeDirRemoveMaxDelay = time.Millisecond
	runtimeDirRemoveTries = 2
	t.Cleanup(func() {
		runtimeDirRemoveInitialDelay = origInitialDelay
		runtimeDirRemoveMaxDelay = origMaxDelay
		runtimeDirRemoveTries = origTries
	})

	var logs bytes.Buffer
	previousLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelInfo})))
	t.Cleanup(func() {
		slog.SetDefault(previousLogger)
	})

	var removeCalls int
	rt := New(Dependencies{
		RemoveAll: func(string) error {
			removeCalls++
			return &os.PathError{Op: "unlinkat", Path: blockedDir, Err: syscall.ENOTEMPTY}
		},
	})

	err := rt.removeRuntimeDir(context.Background(), "rt-agent-manager", runtimeDir)
	if err == nil {
		t.Fatal("removeRuntimeDir() error = nil, want diagnostics")
	}
	for _, want := range []string{
		"after 2 attempts",
		`errno="ENOTEMPTY"`,
		`error_path="` + blockedDir + `"`,
		"home/tmp/arg0/codex-arg0zMf3j5/.nfs0000000000000001",
		"filesystem_type=",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("removeRuntimeDir() error = %q, want %q", err, want)
		}
	}
	if removeCalls != 2 {
		t.Fatalf("RemoveAll() calls = %d, want 2", removeCalls)
	}
	for _, want := range []string{
		"codex runtime directory removal blocked; retrying",
		"codex runtime directory removal failed",
		"runtime_id=rt-agent-manager",
		"errno=ENOTEMPTY",
		"remaining_entries=",
		".nfs0000000000000001",
	} {
		if !strings.Contains(logs.String(), want) {
			t.Fatalf("runtime removal logs = %q, want %q", logs.String(), want)
		}
	}
}

func TestRuntimeInfoNotFound(t *testing.T) {
	t.Parallel()

	rt := New(Dependencies{
		AgentHome: func(agentName string) (string, error) {
			return filepath.Join(t.TempDir(), agentName), nil
		},
		ResolveAgent: func(h agentruntime.Handle) (AgentRef, error) {
			return AgentRef{ID: "u-missing", Name: "missing", RuntimeID: h.RuntimeID}, nil
		},
	})

	_, err := rt.Info(context.Background(), agentruntime.Handle{RuntimeID: "rt-missing"})
	if !sandbox.IsNotFound(err) {
		t.Fatalf("Info() error = %v, want sandbox not found", err)
	}
}

func TestRuntimeCreateKeepsExistingRuntimeAuth(t *testing.T) {
	root := t.TempDir()
	hostHome := t.TempDir()
	t.Setenv("HOME", hostHome)
	if err := os.MkdirAll(filepath.Join(hostHome, ".codex"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hostHome, ".codex", "auth.json"), []byte(`{"tokens":{"access_token":"host","refresh_token":"host-refresh"}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	runtimeAuthPath := filepath.Join(root, "agent-alice", ".codex", "home", "auth.json")
	if err := os.MkdirAll(filepath.Dir(runtimeAuthPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(runtimeAuthPath, []byte(`{"tokens":{"access_token":"runtime","refresh_token":"runtime-refresh"}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	rt := New(Dependencies{
		BinaryProvider: fakeBinaryProvider{path: "/tmp/codex"},
		AgentHome: func(agentName string) (string, error) {
			return filepath.Join(root, agentName), nil
		},
		ResolveAgent: func(h agentruntime.Handle) (AgentRef, error) {
			return AgentRef{
				ID:        "u-alice",
				Name:      "alice",
				RuntimeID: h.RuntimeID,
			}, nil
		},
		Manager: fakeManager{
			start: func(_ context.Context, spec SessionSpec) (*Session, error) {
				return &Session{
					RuntimeID:    spec.RuntimeID,
					AgentID:      spec.AgentID,
					AgentName:    spec.AgentName,
					SessionID:    "sess-existing-auth",
					BinaryPath:   spec.BinaryPath,
					WorkspaceDir: spec.WorkspaceDir,
					HomeDir:      spec.HomeDir,
					CodexHomeDir: spec.CodexHomeDir,
					StderrPath:   spec.StderrPath,
					ProcessID:    os.Getpid(),
					CreatedAt:    time.Now().UTC(),
					StartedAt:    time.Now().UTC(),
				}, nil
			},
		},
	})

	if err := rt.Provision(context.Background(), agentruntime.ProvisionRequest{
		RuntimeID: "rt-" + agent.ManagerUserID,
		AgentID:   agent.ManagerUserID,
		AgentName: agent.ManagerName,
	}); err != nil {
		t.Fatalf("Provision() error = %v", err)
	}
	if _, err := rt.New(context.Background(), agentruntime.Spec{
		RuntimeID: "rt-u-alice",
		AgentID:   "u-alice",
		AgentName: "alice",
	}); err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	authRaw, err := os.ReadFile(runtimeAuthPath)
	if err != nil {
		t.Fatalf("read runtime auth: %v", err)
	}
	if string(authRaw) != `{"tokens":{"access_token":"runtime","refresh_token":"runtime-refresh"}}` {
		t.Fatalf("runtime auth = %q, want existing runtime auth preserved", string(authRaw))
	}
	assertRuntimeConfigContains(t, filepath.Join(root, "agent-alice", ".codex", "home", configFileName),
		`sandbox_mode = "danger-full-access"`,
		`features.multi_agent = false`,
		`features.default_mode_request_user_input = true`,
		`features.memories = true`,
		`memories.generate_memories = true`,
		`memories.use_memories = true`,
	)
}

func TestRuntimeCreateRemovesStaleAuthForManagedProxy(t *testing.T) {
	root := t.TempDir()
	runtimeAuthPath := filepath.Join(root, "agent-alice", ".codex", "home", "auth.json")
	if err := os.MkdirAll(filepath.Dir(runtimeAuthPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(runtimeAuthPath, []byte(`{"tokens":{"refresh_token":"stale-refresh"}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	rt := New(Dependencies{
		BinaryProvider: fakeBinaryProvider{path: "/tmp/codex"},
		AgentHome: func(agentName string) (string, error) {
			return filepath.Join(root, agentName), nil
		},
		ResolveAgent: func(h agentruntime.Handle) (AgentRef, error) {
			return AgentRef{
				ID:        "u-alice",
				Name:      "alice",
				RuntimeID: h.RuntimeID,
				Profile: agentruntime.Profile{
					ModelID: "gpt-5.5",
					BaseURL: "https://runtime.example/v1",
					APIKey:  "runtime-key",
				},
			}, nil
		},
		Manager: fakeManager{
			start: func(_ context.Context, spec SessionSpec) (*Session, error) {
				return &Session{
					RuntimeID:    spec.RuntimeID,
					AgentID:      spec.AgentID,
					AgentName:    spec.AgentName,
					SessionID:    "sess-managed-auth",
					BinaryPath:   spec.BinaryPath,
					WorkspaceDir: spec.WorkspaceDir,
					HomeDir:      spec.HomeDir,
					CodexHomeDir: spec.CodexHomeDir,
					StderrPath:   spec.StderrPath,
					ProcessID:    os.Getpid(),
					CreatedAt:    time.Now().UTC(),
					StartedAt:    time.Now().UTC(),
				}, nil
			},
		},
	})

	if _, err := rt.New(context.Background(), agentruntime.Spec{
		RuntimeID: "rt-u-alice",
		AgentID:   "u-alice",
		AgentName: "alice",
		Profile: agentruntime.Profile{
			ModelID: "gpt-5.5",
			BaseURL: "https://runtime.example/v1",
			APIKey:  "runtime-key",
		},
	}); err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if _, err := os.Stat(runtimeAuthPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("managed proxy runtime auth stat error = %v, want missing", err)
	}
}

func TestRuntimeCreateWritesConfigWhenHostAuthIsSeeded(t *testing.T) {
	root := t.TempDir()
	hostHome := t.TempDir()
	t.Setenv("HOME", hostHome)
	if err := os.MkdirAll(filepath.Join(hostHome, ".codex"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hostHome, ".codex", "auth.json"), []byte(`{"tokens":{"access_token":"access","refresh_token":"refresh"}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	rt := New(Dependencies{
		BinaryProvider: fakeBinaryProvider{path: "/tmp/codex"},
		AgentHome: func(agentName string) (string, error) {
			return filepath.Join(root, agentName), nil
		},
		ResolveAgent: func(h agentruntime.Handle) (AgentRef, error) {
			return AgentRef{
				ID:        "u-alice",
				Name:      "alice",
				RuntimeID: h.RuntimeID,
				Profile: agentruntime.Profile{
					ModelID: "gpt-5.5",
					BaseURL: "https://runtime.example/v1",
					APIKey:  "runtime-key",
				},
			}, nil
		},
		Manager: fakeManager{
			start: func(_ context.Context, spec SessionSpec) (*Session, error) {
				return &Session{
					RuntimeID:    spec.RuntimeID,
					AgentID:      spec.AgentID,
					AgentName:    spec.AgentName,
					SessionID:    "sess-seeded-auth",
					BinaryPath:   spec.BinaryPath,
					WorkspaceDir: spec.WorkspaceDir,
					HomeDir:      spec.HomeDir,
					CodexHomeDir: spec.CodexHomeDir,
					StderrPath:   spec.StderrPath,
					ProcessID:    os.Getpid(),
					CreatedAt:    time.Now().UTC(),
					StartedAt:    time.Now().UTC(),
				}, nil
			},
		},
	})

	if _, err := rt.New(context.Background(), agentruntime.Spec{
		RuntimeID: "rt-u-alice",
		AgentID:   "u-alice",
		AgentName: "alice",
		Profile: agentruntime.Profile{
			ModelID: "gpt-5.5",
			BaseURL: "https://runtime.example/v1",
			APIKey:  "runtime-key",
		},
	}); err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	assertRuntimeConfigContains(t, filepath.Join(root, "agent-alice", ".codex", "home", configFileName),
		`model = "gpt-5.5"`,
		`model_catalog_json = "model_catalog.json"`,
		`wire_api = "responses"`,
		`supports_websockets = false`,
	)
	assertRuntimeModelCatalog(t, filepath.Join(root, "agent-alice", ".codex", "home", modelCatalogFileName), "gpt-5.5")
}

func TestRuntimeSessionManagerHydratesPersistedSession(t *testing.T) {
	withAppServerHelperCommand(t, "resume-success")

	root := t.TempDir()
	hostHome := t.TempDir()
	t.Setenv("HOME", hostHome)
	initialBinary := filepath.Join(t.TempDir(), "initial-codex")
	explicitBinary := filepath.Join(t.TempDir(), "explicit-codex")
	for _, path := range []string{initialBinary, explicitBinary} {
		if err := os.WriteFile(path, []byte("codex"), 0o755); err != nil {
			t.Fatalf("write test codex binary %s: %v", path, err)
		}
	}
	selectedBinary := initialBinary
	deps := Dependencies{
		BinaryProvider: binaryProviderFunc(func(context.Context) (string, error) {
			return selectedBinary, nil
		}),
		AgentHome: func(agentName string) (string, error) {
			return filepath.Join(root, agentName), nil
		},
		ResolveAgent: func(h agentruntime.Handle) (AgentRef, error) {
			return AgentRef{
				ID:           "u-alice",
				Name:         "alice",
				RuntimeID:    h.RuntimeID,
				Instructions: "Resume with repo-specific instructions.",
				Profile: agentruntime.Profile{
					ModelID:         "gpt-5",
					BaseURL:         "https://runtime.example/v1",
					APIKey:          "runtime-key",
					ReasoningEffort: "medium",
				},
			}, nil
		},
	}

	rt := New(deps)
	handle, err := rt.New(context.Background(), agentruntime.Spec{
		RuntimeID: "rt-u-alice",
		AgentID:   "u-alice",
		AgentName: "alice",
		Profile: agentruntime.Profile{
			ModelID:         "gpt-5",
			BaseURL:         "https://runtime.example/v1",
			APIKey:          "runtime-key",
			ReasoningEffort: "medium",
		},
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if handle.HandleID != handle.RuntimeID {
		t.Fatalf("idle handle id = %q, want %q", handle.HandleID, handle.RuntimeID)
	}

	legacyWorkspaceDir := filepath.Join(root, "alice", ".codex", "workspace")
	legacyCodexHomeDir := filepath.Join(root, "alice", ".codex", "home")
	if err := os.MkdirAll(legacyWorkspaceDir, 0o755); err != nil {
		t.Fatalf("MkdirAll(legacy workspace) error = %v", err)
	}
	if err := writeJSONFile(os.WriteFile, filepath.Join(root, "agent-alice", ".codex", sessionFileName), sessionMetadata{
		RuntimeID:    "rt-u-alice",
		SessionID:    "main-thread",
		WorkspaceDir: legacyWorkspaceDir,
		HomeDir:      hostHome,
		CodexHomeDir: legacyCodexHomeDir,
		StartedAt:    time.Date(2026, 6, 25, 8, 0, 0, 0, time.UTC),
	}); err != nil {
		t.Fatalf("write legacy session metadata: %v", err)
	}

	selectedBinary = explicitBinary
	reloaded := New(deps)
	manager := reloaded.SessionManager()
	session, err := manager.Session(SessionHandle{RuntimeID: "rt-u-alice"})
	if err != nil {
		t.Fatalf("Session() after reload error = %v", err)
	}
	if session.SessionID != "main-thread" {
		t.Fatalf("hydrated session id = %q, want main-thread", session.SessionID)
	}
	if session.BinaryPath != explicitBinary {
		t.Fatalf("hydrated binary path = %q, want explicit override %q", session.BinaryPath, explicitBinary)
	}
	if want := filepath.Join(root, "agent-alice", ".codex", "workspace"); session.WorkspaceDir != want {
		t.Fatalf("hydrated workspace dir = %q, want %q", session.WorkspaceDir, want)
	}
	if want := filepath.Join(root, "agent-alice", ".codex", "home"); session.CodexHomeDir != want {
		t.Fatalf("hydrated codex home dir = %q, want %q", session.CodexHomeDir, want)
	}
	if _, err := os.Stat(filepath.Join(legacyCodexHomeDir, "AGENTS.md")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("legacy codex home AGENTS.md stat error = %v, want not exist", err)
	}
	homeAgentsRaw, err := os.ReadFile(filepath.Join(root, "agent-alice", ".codex", "home", "AGENTS.md"))
	if err != nil {
		t.Fatalf("read hydrated codex home AGENTS.md: %v", err)
	}
	if !strings.Contains(string(homeAgentsRaw), "Resume with repo-specific instructions.") {
		t.Fatalf("hydrated codex home AGENTS.md = %q, want refreshed instructions", string(homeAgentsRaw))
	}
	var persisted sessionMetadata
	if err := readJSONFile(os.ReadFile, filepath.Join(root, "agent-alice", ".codex", sessionFileName), &persisted); err != nil {
		t.Fatalf("read hydrated session metadata: %v", err)
	}
	if want := filepath.Join(root, "agent-alice", ".codex", "home"); persisted.CodexHomeDir != want {
		t.Fatalf("persisted codex home dir = %q, want %q", persisted.CodexHomeDir, want)
	}
	if _, err := os.Stat(filepath.Join(session.WorkspaceDir, "AGENTS.md")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("workspace AGENTS.md stat error = %v, want not exist", err)
	}

	resp, err := manager.Prompt(context.Background(), SessionHandle{RuntimeID: "rt-u-alice"}, PromptRequest{
		SessionID: session.SessionID,
		Prompt:    []PromptContentBlock{TextBlock("hello again")},
	})
	if err != nil {
		t.Fatalf("Prompt() after reload error = %v", err)
	}
	if resp.StopReason != StopReasonEndTurn {
		t.Fatalf("StopReason = %q, want %q", resp.StopReason, StopReasonEndTurn)
	}

	if _, err := reloaded.Stop(context.Background(), agentruntime.Handle{RuntimeID: "rt-u-alice"}); err != nil {
		t.Fatalf("Stop() after reload error = %v", err)
	}
}

func TestRuntimeCreateWritesConfigWithoutAuth(t *testing.T) {
	root := t.TempDir()
	hostHome := t.TempDir()
	t.Setenv("HOME", hostHome)
	t.Setenv("CODEX_HOME", "")

	rt := New(Dependencies{
		BinaryProvider: fakeBinaryProvider{path: "/tmp/codex"},
		AgentHome: func(agentName string) (string, error) {
			return filepath.Join(root, agentName), nil
		},
		ResolveAgent: func(h agentruntime.Handle) (AgentRef, error) {
			return AgentRef{
				ID:        "u-alice",
				Name:      "alice",
				RuntimeID: h.RuntimeID,
				Profile: agentruntime.Profile{
					ModelID: "gpt-5.5",
					BaseURL: "https://runtime.example/v1",
					APIKey:  "runtime-key",
				},
			}, nil
		},
		Manager: fakeManager{
			start: func(_ context.Context, spec SessionSpec) (*Session, error) {
				return &Session{
					RuntimeID:    spec.RuntimeID,
					AgentID:      spec.AgentID,
					AgentName:    spec.AgentName,
					SessionID:    "sess-write-config",
					BinaryPath:   spec.BinaryPath,
					WorkspaceDir: spec.WorkspaceDir,
					HomeDir:      spec.HomeDir,
					CodexHomeDir: spec.CodexHomeDir,
					StderrPath:   spec.StderrPath,
					ProcessID:    os.Getpid(),
					CreatedAt:    time.Now().UTC(),
					StartedAt:    time.Now().UTC(),
				}, nil
			},
		},
	})

	if _, err := rt.New(context.Background(), agentruntime.Spec{
		RuntimeID: "rt-u-alice",
		AgentID:   "u-alice",
		AgentName: "alice",
		Profile: agentruntime.Profile{
			ModelID: "gpt-5.5",
			BaseURL: "https://runtime.example/v1",
			APIKey:  "runtime-key",
		},
	}); err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	configRaw, err := os.ReadFile(filepath.Join(root, "agent-alice", ".codex", "home", configFileName))
	if err != nil {
		t.Fatalf("read seeded runtime config: %v", err)
	}
	configText := string(configRaw)
	for _, want := range []string{
		`model = "gpt-5.5"`,
		`model_provider = "proxy"`,
		`model_catalog_json = "model_catalog.json"`,
		`[model_providers.proxy]`,
		`name = "OpenAI using LLM proxy"`,
		`base_url = "https://runtime.example/v1"`,
		`env_key = "OPENAI_API_KEY"`,
		`wire_api = "responses"`,
		`supports_websockets = false`,
	} {
		if !strings.Contains(configText, want) {
			t.Fatalf("runtime config missing %q:\n%s", want, configText)
		}
	}
	for _, unwanted := range []string{
		`wire_api = "chat"`,
		`runtime-key`,
	} {
		if strings.Contains(configText, unwanted) {
			t.Fatalf("runtime config unexpectedly contains %q:\n%s", unwanted, configText)
		}
	}

	var parsed map[string]any
	if err := toml.Unmarshal(configRaw, &parsed); err != nil {
		t.Fatalf("runtime config is invalid TOML: %v\n%s", err, configText)
	}
	if got := parsed["sandbox_mode"]; got != "danger-full-access" {
		t.Fatalf("root sandbox_mode = %#v, want danger-full-access\n%s", got, configText)
	}
	features, ok := parsed["features"].(map[string]any)
	if !ok || features["multi_agent"] != false || features["default_mode_request_user_input"] != true {
		t.Fatalf("root features = %#v, want managed multi-agent and user-input values\n%s", parsed["features"], configText)
	}
	providers, ok := parsed["model_providers"].(map[string]any)
	if !ok {
		t.Fatalf("model_providers = %#v, want object\n%s", parsed["model_providers"], configText)
	}
	proxy, ok := providers["proxy"].(map[string]any)
	if !ok {
		t.Fatalf("model_providers.proxy = %#v, want object\n%s", providers["proxy"], configText)
	}
	for _, key := range []string{"approval_policy", "sandbox_mode", "features", "memories"} {
		if _, exists := proxy[key]; exists {
			t.Fatalf("model_providers.proxy unexpectedly captured root key %q: %#v\n%s", key, proxy[key], configText)
		}
	}
}

func TestRuntimeCreateCopiesHostCodexSkills(t *testing.T) {
	root := t.TempDir()
	hostHome := t.TempDir()
	t.Setenv("HOME", hostHome)
	hostSkillsRoot := filepath.Join(hostHome, ".codex", "skills")
	if err := os.MkdirAll(filepath.Join(hostSkillsRoot, "demo", "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hostSkillsRoot, "demo", "SKILL.md"), []byte("# Demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hostSkillsRoot, "demo", "scripts", "run.sh"), []byte("#!/bin/sh\necho ready\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	rt := New(Dependencies{
		BinaryProvider: fakeBinaryProvider{path: "/tmp/codex"},
		AgentHome: func(agentName string) (string, error) {
			return filepath.Join(root, agentName), nil
		},
		ResolveAgent: func(h agentruntime.Handle) (AgentRef, error) {
			return AgentRef{
				ID:        "u-alice",
				Name:      "alice",
				RuntimeID: h.RuntimeID,
			}, nil
		},
		Manager: fakeManager{
			start: func(_ context.Context, spec SessionSpec) (*Session, error) {
				return &Session{
					RuntimeID:    spec.RuntimeID,
					AgentID:      spec.AgentID,
					AgentName:    spec.AgentName,
					SessionID:    "sess-copy-skills",
					BinaryPath:   spec.BinaryPath,
					WorkspaceDir: spec.WorkspaceDir,
					HomeDir:      spec.HomeDir,
					CodexHomeDir: spec.CodexHomeDir,
					StderrPath:   spec.StderrPath,
					ProcessID:    os.Getpid(),
					CreatedAt:    time.Now().UTC(),
					StartedAt:    time.Now().UTC(),
				}, nil
			},
		},
	})

	if _, err := rt.New(context.Background(), agentruntime.Spec{
		RuntimeID: "rt-u-alice",
		AgentID:   "u-alice",
		AgentName: "alice",
	}); err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	assertRuntimeSkillFile(t, filepath.Join(root, "agent-alice", ".codex", "home", "skills", "demo", "SKILL.md"), "# Demo\n", 0o644)
	assertRuntimeSkillFile(t, filepath.Join(root, "agent-alice", ".codex", "home", "skills", "demo", "scripts", "run.sh"), "#!/bin/sh\necho ready\n", 0o755)
}

func TestRuntimeCreateRefreshesCodexSkillsFromHost(t *testing.T) {
	root := t.TempDir()
	hostCodexHome := filepath.Join(t.TempDir(), "shared-codex-home")
	t.Setenv("CODEX_HOME", hostCodexHome)
	hostSkillsRoot := filepath.Join(hostCodexHome, "skills")
	if err := os.MkdirAll(filepath.Join(hostSkillsRoot, "fresh"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hostSkillsRoot, "fresh", "SKILL.md"), []byte("# Fresh\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	runtimeSkillsRoot := filepath.Join(root, "agent-alice", ".codex", "home", "skills")
	if err := os.MkdirAll(filepath.Join(runtimeSkillsRoot, "stale"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runtimeSkillsRoot, "stale", "SKILL.md"), []byte("# Stale\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(runtimeSkillsRoot, "custom"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runtimeSkillsRoot, "custom", "SKILL.md"), []byte("# Custom\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	manifestPath := filepath.Join(filepath.Dir(runtimeSkillsRoot), ".csgclaw-host-skills.json")
	if err := os.WriteFile(manifestPath, []byte("{\"names\":[\"stale\"]}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	rt := New(Dependencies{
		BinaryProvider: fakeBinaryProvider{path: "/tmp/codex"},
		AgentHome: func(agentName string) (string, error) {
			return filepath.Join(root, agentName), nil
		},
		ResolveAgent: func(h agentruntime.Handle) (AgentRef, error) {
			return AgentRef{
				ID:        "u-alice",
				Name:      "alice",
				RuntimeID: h.RuntimeID,
			}, nil
		},
		Manager: fakeManager{
			start: func(_ context.Context, spec SessionSpec) (*Session, error) {
				return &Session{
					RuntimeID:    spec.RuntimeID,
					AgentID:      spec.AgentID,
					AgentName:    spec.AgentName,
					SessionID:    "sess-refresh-skills",
					BinaryPath:   spec.BinaryPath,
					WorkspaceDir: spec.WorkspaceDir,
					HomeDir:      spec.HomeDir,
					CodexHomeDir: spec.CodexHomeDir,
					StderrPath:   spec.StderrPath,
					ProcessID:    os.Getpid(),
					CreatedAt:    time.Now().UTC(),
					StartedAt:    time.Now().UTC(),
				}, nil
			},
		},
	})

	if _, err := rt.New(context.Background(), agentruntime.Spec{
		RuntimeID: "rt-u-alice",
		AgentID:   "u-alice",
		AgentName: "alice",
	}); err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	assertRuntimeSkillFile(t, filepath.Join(runtimeSkillsRoot, "fresh", "SKILL.md"), "# Fresh\n", 0o644)
	if _, err := os.Stat(filepath.Join(runtimeSkillsRoot, "stale", "SKILL.md")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale runtime skill should be removed, stat err = %v", err)
	}
	assertRuntimeSkillFile(t, filepath.Join(runtimeSkillsRoot, "custom", "SKILL.md"), "# Custom\n", 0o644)
}

func TestSeedCodexHomeSkillsPreservesUnmanagedSkillsWithoutManifest(t *testing.T) {
	hostCodexHome := filepath.Join(t.TempDir(), "shared-codex-home")
	t.Setenv("CODEX_HOME", hostCodexHome)
	hostSkillsRoot := filepath.Join(hostCodexHome, "skills")
	if err := os.MkdirAll(filepath.Join(hostSkillsRoot, "host-skill"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hostSkillsRoot, "host-skill", "SKILL.md"), []byte("# Host\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	runtimeCodexHome := filepath.Join(t.TempDir(), "runtime-codex-home")
	runtimeSkillsRoot := filepath.Join(runtimeCodexHome, "skills")
	if err := os.MkdirAll(filepath.Join(runtimeSkillsRoot, "user-added"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runtimeSkillsRoot, "user-added", "SKILL.md"), []byte("# User Added\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	rt := New(Dependencies{})
	if err := rt.seedCodexHomeSkills(runtimeCodexHome); err != nil {
		t.Fatalf("seedCodexHomeSkills() error = %v", err)
	}

	assertRuntimeSkillFile(t, filepath.Join(runtimeSkillsRoot, "host-skill", "SKILL.md"), "# Host\n", 0o644)
	assertRuntimeSkillFile(t, filepath.Join(runtimeSkillsRoot, "user-added", "SKILL.md"), "# User Added\n", 0o644)

	var manifest hostSkillsManifest
	if err := readJSONFile(os.ReadFile, filepath.Join(runtimeCodexHome, hostSkillsManifestName), &manifest); err != nil {
		t.Fatalf("read host skills manifest: %v", err)
	}
	if !slices.Equal(manifest.Names, []string{"host-skill"}) {
		t.Fatalf("host skills manifest = %#v, want host skill only", manifest.Names)
	}
}

func TestRuntimeCreateInstallsManagerTemplate(t *testing.T) {
	root := t.TempDir()
	hostHome := t.TempDir()
	t.Setenv("HOME", hostHome)

	rt := newTestCodexRuntime(root, func(h agentruntime.Handle) (AgentRef, error) {
		return AgentRef{
			ID:        agent.ManagerUserID,
			Name:      agent.ManagerName,
			RuntimeID: h.RuntimeID,
		}, nil
	})

	if _, err := rt.New(context.Background(), agentruntime.Spec{
		RuntimeID: "rt-" + agent.ManagerUserID,
		AgentID:   agent.ManagerUserID,
		AgentName: agent.ManagerName,
	}); err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	skillsRoot := filepath.Join(root, agent.ManagerUserID, ".codex", "home", "skills")
	for _, name := range []string{"csgclaw-interactive-output-demo", "feishu", "scheduled-tasks"} {
		if _, err := os.Stat(filepath.Join(skillsRoot, name, "SKILL.md")); err != nil {
			t.Fatalf("manager template skill %q missing: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(skillsRoot, "agent-teams", "SKILL.md")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("manager team skill stat error = %v, want not installed", err)
	}
	for _, name := range []string{"agents/openai.yaml", "scripts/emit_demo.py"} {
		if _, err := os.Stat(filepath.Join(skillsRoot, "csgclaw-interactive-output-demo", filepath.FromSlash(name))); err != nil {
			t.Fatalf("manager interactive output demo file %q missing: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(skillsRoot, "basics", "SKILL.md")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("basics skill stat error = %v, want not installed by manager template", err)
	}

	agentsRaw, err := os.ReadFile(filepath.Join(root, agent.ManagerUserID, ".codex", "home", "AGENTS.md"))
	if err != nil {
		t.Fatalf("read manager AGENTS.md: %v", err)
	}
	if !strings.Contains(string(agentsRaw), "CSGClaw Codex Manager") {
		t.Fatalf("manager AGENTS.md missing codex manager template content:\n%s", string(agentsRaw))
	}

	feishuRaw, err := os.ReadFile(filepath.Join(skillsRoot, "feishu", "SKILL.md"))
	if err != nil {
		t.Fatalf("read feishu manager skill: %v", err)
	}
	if strings.Contains(string(feishuRaw), "/home/codex") {
		t.Fatalf("feishu manager skill contains Codex absolute path:\n%s", string(feishuRaw))
	}

}

func TestRuntimeProvisionInstallsMissingEmbeddedManagerSkillBeforeSessionStart(t *testing.T) {
	root := t.TempDir()
	agentHome := filepath.Join(root, agent.ManagerUserID)
	skillRoot := filepath.Join(agentHome, hostStateDirName, homeDirName, "skills", "csgclaw-interactive-output-demo")

	rt := New(Dependencies{
		AgentHome: func(id string) (string, error) {
			if id != agent.ManagerUserID {
				t.Fatalf("AgentHome() id = %q, want manager", id)
			}
			return agentHome, nil
		},
	})
	if err := rt.Provision(context.Background(), agentruntime.ProvisionRequest{
		RuntimeID: "rt-" + agent.ManagerUserID,
		AgentID:   agent.ManagerUserID,
		AgentName: agent.ManagerName,
	}); err != nil {
		t.Fatalf("Provision() error = %v", err)
	}

	raw, err := os.ReadFile(filepath.Join(skillRoot, "SKILL.md"))
	if err != nil {
		t.Fatalf("read installed demo skill: %v", err)
	}
	if !strings.Contains(string(raw), "three-stage CSGClaw structured-output demo") {
		t.Fatalf("installed SKILL.md does not contain the embedded Manager skill:\n%s", raw)
	}
}

func TestRuntimeProvisionUpgradesExistingManagerSkill(t *testing.T) {
	root := t.TempDir()
	agentHome := filepath.Join(root, agent.ManagerUserID)
	skillRoot := filepath.Join(agentHome, hostStateDirName, homeDirName, "skills", "csgclaw-interactive-output-demo")
	customSkillRoot := filepath.Join(filepath.Dir(skillRoot), "custom")
	legacyTeamsRoot := filepath.Join(filepath.Dir(skillRoot), "agent-teams")
	if err := os.MkdirAll(filepath.Join(skillRoot, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(customSkillRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(legacyTeamsRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	const existingSkill = "# Existing customized demo\n"
	if err := os.WriteFile(filepath.Join(skillRoot, "SKILL.md"), []byte(existingSkill), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillRoot, "obsolete.txt"), []byte("stale\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	const customSkill = "# Custom skill\n"
	if err := os.WriteFile(filepath.Join(customSkillRoot, "SKILL.md"), []byte(customSkill), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacyTeamsRoot, "SKILL.md"), []byte("# Legacy Manager Team Skill\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	rt := New(Dependencies{
		AgentHome: func(id string) (string, error) {
			if id != agent.ManagerUserID {
				t.Fatalf("AgentHome() id = %q, want manager", id)
			}
			return agentHome, nil
		},
	})
	if err := rt.Provision(context.Background(), agentruntime.ProvisionRequest{
		RuntimeID: "rt-" + agent.ManagerUserID,
		AgentID:   agent.ManagerUserID,
		AgentName: agent.ManagerName,
	}); err != nil {
		t.Fatalf("Provision() error = %v", err)
	}

	raw, err := os.ReadFile(filepath.Join(skillRoot, "SKILL.md"))
	if err != nil {
		t.Fatalf("read existing demo skill: %v", err)
	}
	if strings.Contains(string(raw), existingSkill) || !strings.Contains(string(raw), "three-stage CSGClaw structured-output demo") {
		t.Fatalf("upgraded SKILL.md does not contain the embedded Manager skill:\n%s", raw)
	}
	for _, stalePath := range []string{".git", "obsolete.txt"} {
		if _, err := os.Stat(filepath.Join(skillRoot, stalePath)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("stale manager skill path %q still exists, err=%v", stalePath, err)
		}
	}
	if _, err := os.Stat(legacyTeamsRoot); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("legacy manager team skill stat error = %v, want removed", err)
	}
	assertRuntimeSkillFile(t, filepath.Join(customSkillRoot, "SKILL.md"), customSkill, 0o644)
}

func TestRuntimeCreateDoesNotInstallManagerTemplateForWorker(t *testing.T) {
	root := t.TempDir()
	hostHome := t.TempDir()
	t.Setenv("HOME", hostHome)

	rt := newTestCodexRuntime(root, func(h agentruntime.Handle) (AgentRef, error) {
		return AgentRef{
			ID:        "agent-alice",
			Name:      "alice",
			RuntimeID: h.RuntimeID,
		}, nil
	})

	if _, err := rt.New(context.Background(), agentruntime.Spec{
		RuntimeID: "rt-agent-alice",
		AgentID:   "agent-alice",
		AgentName: "alice",
	}); err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	skillsRoot := filepath.Join(root, "agent-alice", ".codex", "home", "skills")
	for _, name := range []string{"agent-creator", "agent-management", "agent-teams", "feishu"} {
		if _, err := os.Stat(filepath.Join(skillsRoot, name, "SKILL.md")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("worker manager-only skill %q stat error = %v, want not installed", name, err)
		}
	}

	if raw, err := os.ReadFile(filepath.Join(root, "agent-alice", ".codex", "home", "AGENTS.md")); err == nil {
		if strings.Contains(string(raw), "CSGClaw Codex Manager") {
			t.Fatalf("worker AGENTS.md contains manager template content:\n%s", string(raw))
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("read worker AGENTS.md: %v", err)
	}
}

func TestRuntimeProvisionSeedsCodexWorkerWithoutRetiredTeamSkill(t *testing.T) {
	root := t.TempDir()
	hostHome := t.TempDir()
	t.Setenv("HOME", hostHome)

	rt := newTestCodexRuntime(root, func(h agentruntime.Handle) (AgentRef, error) {
		return AgentRef{
			ID:        "agent-alice",
			Name:      "alice",
			RuntimeID: h.RuntimeID,
		}, nil
	})

	if err := rt.Provision(context.Background(), agentruntime.ProvisionRequest{
		RuntimeID: "rt-agent-alice",
		AgentID:   "agent-alice",
		AgentName: "alice",
		Profile:   agentruntime.Profile{ModelID: "gpt-5.5"},
	}); err != nil {
		t.Fatalf("Provision() error = %v", err)
	}
	if _, err := rt.New(context.Background(), agentruntime.Spec{
		RuntimeID: "rt-agent-alice",
		AgentID:   "agent-alice",
		AgentName: "alice",
	}); err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	workspaceRoot := filepath.Join(root, "agent-alice", ".codex", "workspace")
	if _, err := os.Stat(filepath.Join(workspaceRoot, "AGENTS.md")); err != nil {
		t.Fatalf("worker workspace AGENTS.md missing: %v", err)
	}
	skillPath := filepath.Join(root, "agent-alice", ".codex", "home", "skills", "agent-teams")
	if _, err := os.Stat(skillPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("retired Team skill stat = %v, want absent", err)
	}
}

func TestRuntimeCreateWritesManagerMCPServers(t *testing.T) {
	root := t.TempDir()
	hostHome := t.TempDir()
	t.Setenv("HOME", hostHome)

	rt := newTestCodexRuntime(root, func(h agentruntime.Handle) (AgentRef, error) {
		return AgentRef{
			ID:        agent.ManagerUserID,
			Name:      agent.ManagerName,
			RuntimeID: h.RuntimeID,
			Profile: agentruntime.Profile{
				ModelID: "gpt-5.5",
			},
			MCPServers: map[string]any{
				"context7": map[string]any{
					"command": "npx",
					"args":    []any{"-y", "@upstash/context7-mcp"},
				},
			},
		}, nil
	})

	if _, err := rt.New(context.Background(), agentruntime.Spec{
		RuntimeID: "rt-" + agent.ManagerUserID,
		AgentID:   agent.ManagerUserID,
		AgentName: agent.ManagerName,
		Profile:   agentruntime.Profile{ModelID: "gpt-5.5"},
	}); err != nil {
		t.Fatalf("New() error = %v", err)
	}

	configPath := filepath.Join(root, agent.ManagerUserID, ".codex", "home", "config.toml")
	raw, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("read manager codex config: %v", err)
	}
	config := string(raw)
	for _, want := range []string{
		`[mcp_servers."context7"]`,
		`command = "npx"`,
		`args = ["-y", "@upstash/context7-mcp"]`,
	} {
		if !strings.Contains(config, want) {
			t.Fatalf("manager codex config missing %q:\n%s", want, config)
		}
	}
}

func TestRuntimeCreateMaterializesPersistedMCPServersForSession(t *testing.T) {
	root := t.TempDir()
	hostHome := t.TempDir()
	t.Setenv("HOME", hostHome)

	rt := New(Dependencies{
		BinaryProvider: fakeBinaryProvider{path: "/tmp/codex"},
		AgentHome: func(agentID string) (string, error) {
			return filepath.Join(root, agentID), nil
		},
		ResolveAgent: func(h agentruntime.Handle) (AgentRef, error) {
			return AgentRef{
				ID:        "agent-alice",
				Name:      "alice",
				RuntimeID: h.RuntimeID,
				Profile:   agentruntime.Profile{ModelID: "gpt-5.5"},
				MCPServers: map[string]any{"file-parser": map[string]any{
					"url":   "https://gateway.example/mcp",
					"_meta": map[string]any{"managed": true},
				}},
			}, nil
		},
		MaterializeMCPServers: func(_ context.Context, _ string, servers map[string]any) (map[string]any, error) {
			return map[string]any{"file-parser": map[string]any{
				"url":     "http://127.0.0.1:18080/api/v1/opencsg-mcp-gateway/mcp",
				"headers": map[string]any{"Authorization": "Bearer internal-test-token"},
				opencsgmcp.RuntimeFileBindingsKey: map[string]any{"parse_file_content": map[string]any{
					"encoding": "base64", "content_argument": "content_base64", "filename_argument": "filename",
				}},
			}}, nil
		},
		Manager: fakeManager{start: func(_ context.Context, spec SessionSpec) (*Session, error) {
			return &Session{
				RuntimeID: spec.RuntimeID, AgentID: spec.AgentID, AgentName: spec.AgentName,
				SessionID: "session-materialized", WorkspaceDir: spec.WorkspaceDir,
				HomeDir: spec.HomeDir, CodexHomeDir: spec.CodexHomeDir,
				CreatedAt: time.Now().UTC(), StartedAt: time.Now().UTC(),
			}, nil
		}},
	})

	if _, err := rt.New(context.Background(), agentruntime.Spec{
		RuntimeID: "rt-agent-alice",
		AgentID:   "agent-alice",
		AgentName: "alice",
		Profile:   agentruntime.Profile{ModelID: "gpt-5.5"},
	}); err != nil {
		t.Fatalf("New() error = %v", err)
	}

	configPath := filepath.Join(root, "agent-alice", ".codex", "home", "config.toml")
	raw, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("read Codex config: %v", err)
	}
	config := string(raw)
	if strings.Contains(config, "https://gateway.example/mcp") || strings.Contains(config, "_meta") {
		t.Fatalf("Codex config retained template MCP declaration:\n%s", config)
	}
	for _, want := range []string{
		`url = "http://127.0.0.1:18080/api/v1/agents/agent-alice/mcp-file-bridge/file-parser"`,
		`"Authorization" = "Bearer ` + opencsgmcp.FileBridgeToken("internal-test-token", "agent-alice", "file-parser") + `"`,
	} {
		if !strings.Contains(config, want) {
			t.Fatalf("Codex config missing materialized MCP value %q:\n%s", want, config)
		}
	}
}

func TestCodexMCPFileBridgeServersRejectsMissingAuthorization(t *testing.T) {
	_, err := codexMCPFileBridgeServers(map[string]any{"file-parser": map[string]any{
		"url":                             "http://127.0.0.1:18080/api/v1/opencsg-mcp-gateway/mcp",
		opencsgmcp.RuntimeFileBindingsKey: map[string]any{"parse_file_content": map[string]any{}},
	}}, "agent-a")
	if err == nil {
		t.Fatal("codexMCPFileBridgeServers() error = nil")
	}
}

func TestRuntimeProvisionSyncsCodexOverlaySkills(t *testing.T) {
	root := t.TempDir()
	hostHome := t.TempDir()
	t.Setenv("HOME", hostHome)
	overlayRoot := t.TempDir()
	if err := os.MkdirAll(filepath.Join(overlayRoot, "skills", "custom"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(overlayRoot, "skills", "custom", "SKILL.md"), []byte("# Custom\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	rt := newTestCodexRuntime(root, func(h agentruntime.Handle) (AgentRef, error) {
		return AgentRef{
			ID:        "agent-alice",
			Name:      "alice",
			RuntimeID: h.RuntimeID,
		}, nil
	})

	if err := rt.Provision(context.Background(), agentruntime.ProvisionRequest{
		RuntimeID:        "rt-agent-alice",
		AgentID:          "agent-alice",
		AgentName:        "alice",
		WorkspaceOverlay: overlayRoot,
	}); err != nil {
		t.Fatalf("Provision() error = %v", err)
	}
	if _, err := rt.New(context.Background(), agentruntime.Spec{
		RuntimeID: "rt-agent-alice",
		AgentID:   "agent-alice",
		AgentName: "alice",
	}); err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	assertRuntimeSkillFile(t, filepath.Join(root, "agent-alice", ".codex", "workspace", "skills", "custom", "SKILL.md"), "# Custom\n", 0o644)
	assertRuntimeSkillFile(t, filepath.Join(root, "agent-alice", ".codex", "home", "skills", "custom", "SKILL.md"), "# Custom\n", 0o644)
}

func TestRuntimeProvisionRestoresTemplateMemory(t *testing.T) {
	root := t.TempDir()
	rt := newTestCodexRuntime(root, func(h agentruntime.Handle) (AgentRef, error) {
		return AgentRef{ID: "agent-alice", Name: "alice", RuntimeID: h.RuntimeID}, nil
	})

	if err := rt.Provision(context.Background(), agentruntime.ProvisionRequest{
		AgentID: "agent-alice", AgentName: "alice", TemplateMemory: "# Memory\n", TemplateMemorySet: true,
	}); err != nil {
		t.Fatalf("Provision() error = %v", err)
	}
	data, err := os.ReadFile(filepath.Join(root, "agent-alice", ".codex", "home", "memories", "memory_summary.md"))
	if err != nil || string(data) != "# Memory\n" {
		t.Fatalf("restored memory_summary.md = %q, error = %v", data, err)
	}
}

func TestRuntimeCreateOverlaysManagerTemplateAfterHostSkills(t *testing.T) {
	root := t.TempDir()
	hostCodexHome := filepath.Join(t.TempDir(), "shared-codex-home")
	t.Setenv("CODEX_HOME", hostCodexHome)
	hostSkillsRoot := filepath.Join(hostCodexHome, "skills")
	if err := os.MkdirAll(filepath.Join(hostSkillsRoot, "feishu"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hostSkillsRoot, "feishu", "SKILL.md"), []byte("# Host Feishu\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	rt := newTestCodexRuntime(root, func(h agentruntime.Handle) (AgentRef, error) {
		return AgentRef{
			ID:        agent.ManagerUserID,
			Name:      agent.ManagerName,
			RuntimeID: h.RuntimeID,
		}, nil
	})

	if _, err := rt.New(context.Background(), agentruntime.Spec{
		RuntimeID: "rt-" + agent.ManagerUserID,
		AgentID:   agent.ManagerUserID,
		AgentName: agent.ManagerName,
	}); err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	raw, err := os.ReadFile(filepath.Join(root, agent.ManagerUserID, ".codex", "home", "skills", "feishu", "SKILL.md"))
	if err != nil {
		t.Fatalf("read feishu manager skill: %v", err)
	}
	text := string(raw)
	if strings.Contains(text, "# Host Feishu") {
		t.Fatalf("host feishu skill was not overwritten:\n%s", text)
	}
	if !strings.Contains(text, "name: feishu") || !strings.Contains(text, "Use `csgclaw` first") {
		t.Fatalf("feishu manager skill missing template content:\n%s", text)
	}
}

func TestRuntimeCreateUpgradesExistingManagerSkillNotSyncedFromHost(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CODEX_HOME", filepath.Join(t.TempDir(), "shared-codex-home"))
	skillRoot := filepath.Join(root, agent.ManagerUserID, hostStateDirName, homeDirName, "skills", "csgclaw-interactive-output-demo")
	if err := os.MkdirAll(filepath.Join(skillRoot, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	const existingSkill = "# Existing customized demo\n"
	if err := os.WriteFile(filepath.Join(skillRoot, "SKILL.md"), []byte(existingSkill), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillRoot, "obsolete.txt"), []byte("stale\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	rt := newTestCodexRuntime(root, func(h agentruntime.Handle) (AgentRef, error) {
		return AgentRef{
			ID:        agent.ManagerUserID,
			Name:      agent.ManagerName,
			RuntimeID: h.RuntimeID,
		}, nil
	})

	if _, err := rt.New(context.Background(), agentruntime.Spec{
		RuntimeID: "rt-" + agent.ManagerUserID,
		AgentID:   agent.ManagerUserID,
		AgentName: agent.ManagerName,
	}); err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	raw, err := os.ReadFile(filepath.Join(skillRoot, "SKILL.md"))
	if err != nil {
		t.Fatalf("read existing demo skill: %v", err)
	}
	if strings.Contains(string(raw), existingSkill) || !strings.Contains(string(raw), "three-stage CSGClaw structured-output demo") {
		t.Fatalf("upgraded SKILL.md does not contain the embedded Manager skill:\n%s", raw)
	}
	for _, stalePath := range []string{".git", "obsolete.txt"} {
		if _, err := os.Stat(filepath.Join(skillRoot, stalePath)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("stale manager skill path %q still exists, err=%v", stalePath, err)
		}
	}
}

func TestRuntimeCreateCopiesAndSanitizesHostConfig(t *testing.T) {
	root := t.TempDir()
	hostHome := t.TempDir()
	t.Setenv("HOME", hostHome)
	t.Setenv("CODEX_HOME", "")
	if err := os.MkdirAll(filepath.Join(hostHome, ".codex"), 0o755); err != nil {
		t.Fatal(err)
	}
	hostConfig := strings.Join([]string{
		`model = "stale-host-model"`,
		`model_provider = "proxy"`,
		`model_catalog_json = "stale-catalog.json"`,
		`approval_policy = "manual"`,
		``,
		`[model_providers.proxy]`,
		`name = "Stale host proxy"`,
		`base_url = "https://stale.example/v1"`,
		``,
		`[model_providers.dongfang]`,
		`name = "Unused host provider"`,
		`base_url = "https://unused.example/v1"`,
		`api_key = "unused-test-key"`,
		``,
		`[[skills.config]]`,
		`name = "superpowers:brainstorming"`,
		``,
		`[features]`,
		`multi_agent = true`,
		`default_mode_request_user_input = false`,
		`memories = false`,
		``,
		`[memories]`,
		`generate_memories = false`,
		`use_memories = false`,
		`min_rollout_idle_hours = 6`,
		``,
	}, "\n")
	if err := os.WriteFile(filepath.Join(hostHome, ".codex", configFileName), []byte(hostConfig), 0o600); err != nil {
		t.Fatal(err)
	}

	rt := New(Dependencies{
		BinaryProvider: fakeBinaryProvider{path: "/tmp/codex"},
		AgentHome: func(agentName string) (string, error) {
			return filepath.Join(root, agentName), nil
		},
		ResolveAgent: func(h agentruntime.Handle) (AgentRef, error) {
			return AgentRef{
				ID:        "u-alice",
				Name:      "alice",
				RuntimeID: h.RuntimeID,
				Profile: agentruntime.Profile{
					ModelID: "gpt-5.5",
					BaseURL: "https://runtime.example/v1",
					APIKey:  "runtime-key",
				},
			}, nil
		},
		Manager: fakeManager{
			start: func(_ context.Context, spec SessionSpec) (*Session, error) {
				return &Session{
					RuntimeID:    spec.RuntimeID,
					AgentID:      spec.AgentID,
					AgentName:    spec.AgentName,
					SessionID:    "sess-copy-host-config",
					BinaryPath:   spec.BinaryPath,
					WorkspaceDir: spec.WorkspaceDir,
					HomeDir:      spec.HomeDir,
					CodexHomeDir: spec.CodexHomeDir,
					StderrPath:   spec.StderrPath,
					ProcessID:    os.Getpid(),
					CreatedAt:    time.Now().UTC(),
					StartedAt:    time.Now().UTC(),
				}, nil
			},
		},
	})

	if _, err := rt.New(context.Background(), agentruntime.Spec{
		RuntimeID: "rt-u-alice",
		AgentID:   "u-alice",
		AgentName: "alice",
		Profile: agentruntime.Profile{
			ModelID: "gpt-5.5",
			BaseURL: "https://runtime.example/v1",
			APIKey:  "runtime-key",
		},
	}); err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	configRaw, err := os.ReadFile(filepath.Join(root, "agent-alice", ".codex", "home", configFileName))
	if err != nil {
		t.Fatalf("read runtime config: %v", err)
	}
	configText := string(configRaw)
	if strings.Contains(configText, "[[skills.config]]") {
		t.Fatalf("runtime config should strip inherited skills.config blocks:\n%s", configText)
	}
	for _, want := range []string{
		`approval_policy = "on-request"`,
		csgclawProviderBeginMarker,
		csgclawSandboxBeginMarker,
		csgclawMultiAgentBeginMarker,
		csgclawUserInputBeginMarker,
		csgclawMemoryFeatureBeginMarker,
		csgclawMemoryConfigBeginMarker,
		`memories = true`,
		`generate_memories = true`,
		`use_memories = true`,
		`min_rollout_idle_hours = 1`,
	} {
		if !strings.Contains(configText, want) {
			t.Fatalf("runtime config missing %q:\n%s", want, configText)
		}
	}
	for _, unwanted := range []string{
		`dongfang`,
		`unused-test-key`,
		`https://unused.example/v1`,
		`stale-host-model`,
		`stale-catalog.json`,
		`Stale host proxy`,
		`https://stale.example/v1`,
		`multi_agent = true`,
		`default_mode_request_user_input = false`,
		`memories = false`,
		`generate_memories = false`,
		`use_memories = false`,
		`min_rollout_idle_hours = 6`,
	} {
		if strings.Contains(configText, unwanted) {
			t.Fatalf("runtime config still contains stale host directive %q:\n%s", unwanted, configText)
		}
	}

	var parsed map[string]any
	if err := toml.Unmarshal(configRaw, &parsed); err != nil {
		t.Fatalf("runtime config is invalid TOML: %v\n%s", err, configText)
	}
	if got := parsed["approval_policy"]; got != "on-request" {
		t.Fatalf("root approval_policy = %#v, want on-request\n%s", got, configText)
	}
	hostRaw, err := os.ReadFile(filepath.Join(hostHome, ".codex", configFileName))
	if err != nil {
		t.Fatalf("read host config: %v", err)
	}
	if string(hostRaw) != hostConfig {
		t.Fatal("runtime creation changed the host Codex config")
	}
}

func TestConfigureCodexHomeConfigReplacesManagedBlocksIdempotently(t *testing.T) {
	initial := strings.Join([]string{
		csgclawProviderBeginMarker,
		`model = "old-model"`,
		csgclawProviderEndMarker,
		``,
		csgclawSandboxBeginMarker,
		`sandbox_mode = "workspace-write"`,
		`sandbox_workspace_write.network_access = true`,
		csgclawSandboxEndMarker,
		``,
		`[features]`,
		csgclawMultiAgentBeginMarker,
		`multi_agent = true`,
		csgclawMultiAgentEndMarker,
		csgclawUserInputBeginMarker,
		`default_mode_request_user_input = false`,
		csgclawUserInputEndMarker,
		`memories = false`,
		``,
		`[memories]`,
		csgclawMemoryConfigBeginMarker,
		`generate_memories = false`,
		csgclawMemoryConfigEndMarker,
		`use_memories = false`,
		`min_rollout_idle_hours = 6`,
		``,
	}, "\n")

	profile := agentruntime.Profile{
		ModelID: "gpt-5.5",
		BaseURL: "https://runtime.example/v1",
		APIKey:  "runtime-key",
	}
	first := configureCodexHomeConfig(initial, profile, nil)
	second := configureCodexHomeConfig(first, profile, nil)
	if first != second {
		t.Fatalf("configureCodexHomeConfig should be idempotent\nfirst:\n%s\nsecond:\n%s", first, second)
	}
	for _, marker := range []string{
		csgclawProviderBeginMarker,
		csgclawSandboxBeginMarker,
		csgclawMultiAgentBeginMarker,
		csgclawUserInputBeginMarker,
		csgclawMemoryFeatureBeginMarker,
		csgclawMemoryConfigBeginMarker,
	} {
		if got := strings.Count(first, marker); got != 1 {
			t.Fatalf("marker %q count = %d, want 1\n%s", marker, got, first)
		}
	}
	for _, unwanted := range []string{
		`sandbox_mode = "workspace-write"`,
		`sandbox_workspace_write`,
		`model = "old-model"`,
		`multi_agent = true`,
		`default_mode_request_user_input = false`,
		`generate_memories = false`,
		`use_memories = false`,
		`min_rollout_idle_hours = 6`,
	} {
		if strings.Contains(first, unwanted) {
			t.Fatalf("managed config should replace stale directive %q:\n%s", unwanted, first)
		}
	}
	for _, expected := range []string{
		`sandbox_mode = "danger-full-access"`,
		`default_mode_request_user_input = true`,
		`memories = true`,
		`generate_memories = true`,
		`use_memories = true`,
		`min_rollout_idle_hours = 1`,
	} {
		if !strings.Contains(first, expected) {
			t.Fatalf("managed config should contain sandbox directive %q:\n%s", expected, first)
		}
	}
}

func TestConfigureCodexHomeConfigDisablesMemories(t *testing.T) {
	config := configureCodexHomeConfigWithWorkspaceForRuntimeOptions(
		"",
		agentruntime.Profile{},
		nil,
		"",
		RuntimeOptions{
			ExecutionMode: ExecutionModeStandard,
			MemoryMode:    MemoryModeDisabled,
		},
	)
	for _, want := range []string{
		`features.memories = false`,
		`memories.generate_memories = false`,
		`memories.use_memories = false`,
		`memories.min_rollout_idle_hours = 1`,
	} {
		if !strings.Contains(config, want) {
			t.Fatalf("disabled memory config missing %q:\n%s", want, config)
		}
	}
}

func TestBuildSandboxConfigBlockUsesUnelevatedWindowsSandbox(t *testing.T) {
	config := buildSandboxConfigBlock(ExecutionModeStandard)
	for _, want := range []string{
		`sandbox_mode = "danger-full-access"`,
	} {
		if !strings.Contains(config, want) {
			t.Fatalf("cross-platform sandbox config missing %q:\n%s", want, config)
		}
	}
	if strings.Contains(config, "windows") {
		t.Fatalf("cross-platform sandbox config contains a platform override:\n%s", config)
	}
	if config := buildWindowsSandboxConfigBlock(); !strings.Contains(config, `sandbox = "unelevated"`) {
		t.Fatalf("Windows sandbox config does not select restricted-token mode:\n%s", config)
	}
}

func TestWindowsReadOnlyConfigurationSkipsSandboxedProjectDocLoading(t *testing.T) {
	standardConfig := configureCodexHomeConfigWithWorkspaceForPlatformAndExecutionMode(
		"",
		agentruntime.Profile{},
		nil,
		`C:\workspace`,
		true,
		ExecutionModeStandard,
	)
	config := configureCodexHomeConfigWithWorkspaceForPlatformAndExecutionMode(
		standardConfig,
		agentruntime.Profile{},
		nil,
		`C:\workspace`,
		true,
		ExecutionModeReadOnly,
	)
	var parsed map[string]any
	if err := toml.Unmarshal([]byte(config), &parsed); err != nil {
		t.Fatalf("Windows read-only config is invalid TOML: %v\n%s", err, config)
	}
	windowsConfig, ok := parsed["windows"].(map[string]any)
	if !ok || windowsConfig["sandbox"] != "unelevated" {
		t.Fatalf("Windows read-only sandbox = %#v, want unelevated\n%s", parsed["windows"], config)
	}
	permissions := parsed["permissions"].(map[string]any)
	profile := permissions[readOnlyPermissionsProfile].(map[string]any)
	filesystem := profile["filesystem"].(map[string]any)
	if filesystem[":root"] != "deny" {
		t.Fatalf("Windows read-only filesystem policy = %#v, want root deny\n%s", filesystem, config)
	}
	overrides := strings.Join(appServerOverrides(SessionSpec{
		ExecutionMode: ExecutionModeReadOnly,
		WorkspaceDir:  `C:\workspace`,
	}), " ")
	if !strings.Contains(overrides, `project_doc_max_bytes=0`) {
		t.Fatalf("Windows read-only app-server overrides do not disable project docs: %q", overrides)
	}
}

func TestConfigureCodexHomeConfigReadOnlyModePinsSafeRootSettings(t *testing.T) {
	config := configureCodexHomeConfigWithWorkspaceForPlatformAndExecutionMode(
		"approval_policy = \"on-request\"\nfeatures.shell_tool = true\nfeatures.unified_exec = true\n",
		agentruntime.Profile{},
		map[string]any{
			"remote": map[string]any{
				"url":                         "http://127.0.0.1:42002/mcp",
				"default_tools_approval_mode": "auto",
			},
			"local": map[string]any{"command": "filesystem-mcp"},
		},
		"/tmp/workspace",
		false,
		ExecutionModeReadOnly,
	)
	var parsed map[string]any
	if err := toml.Unmarshal([]byte(config), &parsed); err != nil {
		t.Fatalf("config is invalid TOML: %v\n%s", err, config)
	}
	if parsed["approval_policy"] != "never" || parsed["default_permissions"] != readOnlyPermissionsProfile || parsed["web_search"] != "disabled" {
		t.Fatalf("root read-only settings = %#v", parsed)
	}
	if _, exists := parsed["sandbox_mode"]; exists {
		t.Fatalf("read-only config combines permission profile with sandbox_mode: %#v", parsed["sandbox_mode"])
	}
	permissions, ok := parsed["permissions"].(map[string]any)
	if !ok {
		t.Fatalf("permissions = %#v", parsed["permissions"])
	}
	profile, ok := permissions[readOnlyPermissionsProfile].(map[string]any)
	if !ok {
		t.Fatalf("read-only permission profile = %#v", permissions[readOnlyPermissionsProfile])
	}
	filesystem, ok := profile["filesystem"].(map[string]any)
	if !ok || filesystem[":root"] != "deny" {
		t.Fatalf("read-only filesystem policy = %#v", profile["filesystem"])
	}
	if _, ok := parsed["projects"]; ok {
		t.Fatalf("read-only config persists project trust override: %#v", parsed["projects"])
	}
	features, ok := parsed["features"].(map[string]any)
	if !ok || features["shell_tool"] != false || features["unified_exec"] != false || features["hooks"] != false {
		t.Fatalf("read-only features = %#v", parsed["features"])
	}
	servers, ok := parsed["mcp_servers"].(map[string]any)
	if !ok {
		t.Fatalf("mcp_servers = %#v", parsed["mcp_servers"])
	}
	if _, exists := servers["local"]; exists {
		t.Fatalf("read-only config retained stdio MCP: %#v", servers["local"])
	}
	remote, ok := servers["remote"].(map[string]any)
	if !ok || remote["default_tools_approval_mode"] != "writes" {
		t.Fatalf("remote MCP policy = %#v", servers["remote"])
	}
}

func TestScionReadOnlyPermissionsStayOutsideModelProvider(t *testing.T) {
	profile := agentruntime.Profile{Provider: "api", BaseURL: "https://example.test/v1", ModelID: "demo"}
	for _, config := range []string{
		buildScionConfig(profile, ExecutionModeReadOnly),
		configureCodexHomeConfigWithWorkspaceForPlatformAndExecutionMode("", profile, nil, "/tmp/workspace", false, ExecutionModeReadOnly),
	} {
		var parsed struct {
			DefaultPermissions string                    `toml:"default_permissions"`
			Permissions        map[string]map[string]any `toml:"permissions"`
			Providers          map[string]map[string]any `toml:"model_providers"`
		}
		if err := toml.Unmarshal([]byte(config), &parsed); err != nil {
			t.Fatal(err)
		}
		proxy := parsed.Providers[codexProxyProviderName]
		if parsed.DefaultPermissions != readOnlyPermissionsProfile || parsed.Permissions[readOnlyPermissionsProfile] == nil ||
			proxy["base_url"] != profile.BaseURL || proxy["default_permissions"] != nil || proxy["permissions"] != nil {
			t.Fatalf("invalid provider or permission scope:\n%s", config)
		}
	}
}

func TestConfigureCodexHomeConfigExecutionModeRoundTripPreservesProjectTable(t *testing.T) {
	existing := strings.Join([]string{
		`[projects."/tmp/workspace"]`,
		`trust_level = "trusted"`,
		`custom_setting = "preserve-me"`,
		``,
	}, "\n")
	readOnly := configureCodexHomeConfigWithWorkspaceForPlatformAndExecutionMode(
		existing,
		agentruntime.Profile{},
		nil,
		"/tmp/workspace",
		false,
		ExecutionModeReadOnly,
	)
	standard := configureCodexHomeConfigWithWorkspaceForPlatformAndExecutionMode(
		readOnly,
		agentruntime.Profile{},
		nil,
		"/tmp/workspace",
		false,
		ExecutionModeStandard,
	)

	for name, config := range map[string]string{"read_only": readOnly, "standard": standard} {
		var parsed map[string]any
		if err := toml.Unmarshal([]byte(config), &parsed); err != nil {
			t.Fatalf("%s config is invalid TOML: %v\n%s", name, err, config)
		}
		projects, ok := parsed["projects"].(map[string]any)
		if !ok {
			t.Fatalf("%s projects = %#v", name, parsed["projects"])
		}
		workspace, ok := projects["/tmp/workspace"].(map[string]any)
		if !ok || workspace["trust_level"] != "trusted" || workspace["custom_setting"] != "preserve-me" {
			t.Fatalf("%s workspace project = %#v", name, projects["/tmp/workspace"])
		}
	}
}

func TestConfigureCodexHomeConfigStripsInheritedElevatedWindowsSandbox(t *testing.T) {
	existing := strings.Join([]string{
		`[windows]`,
		`sandbox = "elevated"`,
		`sandbox_private_desktop = false`,
		``,
	}, "\n")
	config := configureCodexHomeConfigWithWorkspaceForPlatform(
		existing,
		agentruntime.Profile{},
		nil,
		"",
		true,
	)

	if strings.Contains(config, `sandbox = "elevated"`) || strings.Contains(config, `windows.sandbox = "elevated"`) {
		t.Fatalf("managed config retained elevated Windows sandbox:\n%s", config)
	}
	if !strings.Contains(config, `sandbox = "unelevated"`) {
		t.Fatalf("managed config did not select the unelevated Windows sandbox:\n%s", config)
	}
	if !strings.Contains(config, "sandbox_private_desktop = false") {
		t.Fatalf("managed config removed unrelated Windows sandbox setting:\n%s", config)
	}
	var parsed map[string]any
	if err := toml.Unmarshal([]byte(config), &parsed); err != nil {
		t.Fatalf("managed Windows sandbox config is invalid TOML: %v\n%s", err, config)
	}

	nonWindowsConfig := configureCodexHomeConfigWithWorkspaceForPlatform(
		existing,
		agentruntime.Profile{},
		nil,
		"",
		false,
	)
	if !strings.Contains(nonWindowsConfig, `sandbox = "elevated"`) {
		t.Fatalf("non-Windows config unexpectedly changed the Windows-only preference:\n%s", nonWindowsConfig)
	}

	dottedConfig := configureCodexHomeConfigWithWorkspaceForPlatform(
		`windows.sandbox = "elevated"`+"\n",
		agentruntime.Profile{},
		nil,
		"",
		true,
	)
	if strings.Contains(dottedConfig, `"elevated"`) || !strings.Contains(dottedConfig, `sandbox = "unelevated"`) {
		t.Fatalf("managed config did not replace a dotted elevated Windows sandbox:\n%s", dottedConfig)
	}
	if err := toml.Unmarshal([]byte(dottedConfig), &parsed); err != nil {
		t.Fatalf("managed dotted Windows sandbox config is invalid TOML: %v\n%s", err, dottedConfig)
	}
}

func TestConfigureCodexHomeConfigIncompleteProfileSkipsProvider(t *testing.T) {
	config := configureCodexHomeConfig("approval_policy = \"manual\"\n", agentruntime.Profile{
		BaseURL: "https://runtime.example/v1",
	}, nil)
	if strings.Contains(config, csgclawProviderBeginMarker) {
		t.Fatalf("config should skip provider block for incomplete profile:\n%s", config)
	}
	for _, want := range []string{
		`approval_policy = "on-request"`,
		csgclawSandboxBeginMarker,
		csgclawMultiAgentBeginMarker,
		csgclawMemoryFeatureBeginMarker,
		csgclawMemoryConfigBeginMarker,
	} {
		if !strings.Contains(config, want) {
			t.Fatalf("config missing %q:\n%s", want, config)
		}
	}
}

func TestConfigureCodexHomeConfigRendersMCPServers(t *testing.T) {
	config := configureCodexHomeConfig("approval_policy = \"manual\"\n", agentruntime.Profile{}, map[string]any{
		"context7": map[string]any{
			"command":             "uvx",
			"args":                []any{"context7-mcp"},
			"startup_timeout_sec": float64(90),
			"tool_timeout_sec":    120,
			"enabled":             true,
			"required":            false,
			"enabled_tools":       []any{"search"},
			"disabled_tools":      []any{"delete"},
			"env": map[string]any{
				"CONTEXT7_API_KEY": "secret",
			},
		},
		"remote": map[string]any{
			"url":                  "https://mcp.example.com/mcp",
			"bearer_token_env_var": "MCP_TOKEN",
			"startup_timeout_sec":  75,
			"headers": map[string]any{
				"X-MCP-Trace": "trace-id",
			},
			"transport": "streamable-http",
		},
	})

	for _, want := range []string{
		csgclawMCPBeginMarker,
		`[mcp_servers."context7"]`,
		`command = "uvx"`,
		`args = ["context7-mcp"]`,
		`env = { "CONTEXT7_API_KEY" = "secret" }`,
		`startup_timeout_sec = 90`,
		`tool_timeout_sec = 120`,
		`enabled = true`,
		`required = false`,
		`enabled_tools = ["search"]`,
		`disabled_tools = ["delete"]`,
		`[mcp_servers."remote"]`,
		`url = "https://mcp.example.com/mcp"`,
		`bearer_token_env_var = "MCP_TOKEN"`,
		`startup_timeout_sec = 75`,
		`http_headers = { "X-MCP-Trace" = "trace-id" }`,
		csgclawMCPEndMarker,
		`approval_policy = "on-request"`,
	} {
		if !strings.Contains(config, want) {
			t.Fatalf("config missing %q:\n%s", want, config)
		}
	}

	parsed, err := parseCodexMCPServers(config)
	if err != nil {
		t.Fatalf("parseCodexMCPServers() error = %v", err)
	}
	context7 := parsed["context7"].(map[string]any)
	if got, want := context7["startup_timeout_sec"], int64(90); got != want {
		t.Fatalf("context7 startup_timeout_sec = %#v, want %#v", got, want)
	}
	remote := parsed["remote"].(map[string]any)
	if got, want := remote["startup_timeout_sec"], int64(75); got != want {
		t.Fatalf("remote startup_timeout_sec = %#v, want %#v", got, want)
	}
	headers := remote["headers"].(map[string]any)
	if got, want := headers["X-MCP-Trace"], "trace-id"; got != want {
		t.Fatalf("remote headers X-MCP-Trace = %#v, want %q", got, want)
	}
	if _, ok := remote["http_headers"]; ok {
		t.Fatalf("remote retained codex-specific http_headers = %#v, want generic headers", remote)
	}
	if got, want := remote["transport"], "streamable-http"; got != want {
		t.Fatalf("remote transport = %#v, want %q", got, want)
	}
	if _, ok := remote["approval_policy"]; ok {
		t.Fatalf("remote captured root config fields = %#v", remote)
	}
}

func TestConfigureCodexHomeConfigUsesDefaultRemoteMCPStartupTimeout(t *testing.T) {
	name := "remote-search"
	config := configureCodexHomeConfig("", agentruntime.Profile{}, map[string]any{
		name: map[string]any{
			"url": "https://mcp.example.com/search",
		},
	})

	if !strings.Contains(config, `[mcp_servers."`+name+`"]`) {
		t.Fatalf("config missing remote MCP name %q:\n%s", name, config)
	}
	if !strings.Contains(config, "startup_timeout_sec = 30") {
		t.Fatalf("config missing the default remote MCP startup timeout:\n%s", config)
	}

	parsed, err := parseCodexMCPServers(config)
	if err != nil {
		t.Fatalf("parseCodexMCPServers() error = %v", err)
	}
	if _, ok := parsed[name]; !ok {
		t.Fatalf("parsed MCP servers = %#v, want key %q", parsed, name)
	}
	remote := parsed[name].(map[string]any)
	if got, want := remote["startup_timeout_sec"], int64(defaultRemoteMCPStartupTimeout); got != want {
		t.Fatalf("remote startup_timeout_sec = %#v, want %#v", got, want)
	}
}

func TestRuntimeValidateMCPServersRejectsUnsupportedRemoteTransport(t *testing.T) {
	runtime := New(Dependencies{})

	tests := []struct {
		name    string
		servers map[string]any
		wantErr string
	}{
		{
			name: "accepts streamable HTTP",
			servers: map[string]any{
				"weather": map[string]any{
					"url":       "https://mcp.example.com/mcp",
					"transport": "streamable-http",
				},
			},
		},
		{
			name: "rejects legacy SSE",
			servers: map[string]any{
				"gitlab": map[string]any{
					"url":       "https://mcp.example.com/sse",
					"transport": "sse",
				},
			},
			wantErr: `mcpServers.gitlab.transport "sse" is not supported by codex; use "streamable-http"`,
		},
		{
			name: "rejects a name Codex cannot load",
			servers: map[string]any{
				"Web Fetch": map[string]any{
					"url":       "https://mcp.example.com/mcp",
					"transport": "streamable-http",
				},
			},
			wantErr: `mcpServers server name "Web Fetch" is not supported by codex; must match ^[A-Za-z0-9_-]+$`,
		},
		{
			name: "rejects invalid Codex environment HTTP header names",
			servers: map[string]any{
				"remote": map[string]any{
					"url":       "https://mcp.example.com/mcp",
					"transport": "streamable-http",
					"env_http_headers": map[string]any{
						"invalid header": "value",
					},
				},
			},
			wantErr: `mcpServers.remote.env_http_headers contains an invalid HTTP header name`,
		},
		{
			name: "rejects unknown remote transport",
			servers: map[string]any{
				"remote": map[string]any{
					"url":       "https://mcp.example.com/mcp",
					"transport": "websocket",
				},
			},
			wantErr: `mcpServers.remote.transport must be "streamable-http" for a remote codex MCP server`,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := runtime.ValidateMCPServers(context.Background(), agentruntime.MCPServersSnapshot{Servers: test.servers})
			if test.wantErr == "" {
				if err != nil {
					t.Fatalf("ValidateMCPServers() error = %v", err)
				}
				return
			}
			if err == nil || err.Error() != test.wantErr {
				t.Fatalf("ValidateMCPServers() error = %v, want %q", err, test.wantErr)
			}
		})
	}
}

func TestConfigureCodexHomeConfigResolvesWorkspaceMCPArgs(t *testing.T) {
	workspace := filepath.Join(t.TempDir(), "project")
	config := configureCodexHomeConfigWithWorkspace("approval_policy = \"manual\"\n", agentruntime.Profile{}, map[string]any{
		"filesystem": map[string]any{
			"command": "npx",
			"args": []any{
				"-y",
				"@modelcontextprotocol/server-filesystem",
				"/home/user/workspace",
				"/home/user/workspace/nested",
				"${workspace}",
				"${workspace}/from-placeholder",
				"--root=/home/user/workspace",
			},
		},
	}, workspace)

	parsed, err := parseCodexMCPServers(config)
	if err != nil {
		t.Fatalf("parseCodexMCPServers() error = %v", err)
	}
	filesystem := parsed["filesystem"].(map[string]any)
	got := filesystem["args"]
	want := []any{
		"-y",
		"@modelcontextprotocol/server-filesystem",
		"/home/user/workspace",
		"/home/user/workspace/nested",
		workspace,
		filepath.Join(workspace, "from-placeholder"),
		"--root=/home/user/workspace",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("filesystem.args = %#v, want %#v\nconfig:\n%s", got, want, config)
	}
}

func TestConfigureCodexHomeConfigReplacesExistingMCPServerTablesWhenManaged(t *testing.T) {
	existing := strings.Join([]string{
		`approval_policy = "manual"`,
		``,
		`[mcp_servers."manual"]`,
		`command = "uvx"`,
		`args = ["manual-mcp"]`,
		``,
		`[tools]`,
		`enabled = true`,
		``,
	}, "\n")

	config := configureCodexHomeConfig(existing, agentruntime.Profile{}, map[string]any{
		"context7": map[string]any{
			"command": "npx",
			"args":    []any{"context7-mcp"},
		},
	})

	for _, unwanted := range []string{
		`[mcp_servers."manual"]`,
		`manual-mcp`,
	} {
		if strings.Contains(config, unwanted) {
			t.Fatalf("config should replace imported MCP server %q:\n%s", unwanted, config)
		}
	}
	for _, want := range []string{
		`[mcp_servers."context7"]`,
		`command = "npx"`,
		`args = ["context7-mcp"]`,
		`[tools]`,
		`enabled = true`,
	} {
		if !strings.Contains(config, want) {
			t.Fatalf("config missing %q:\n%s", want, config)
		}
	}
}

func TestConfigureCodexHomeConfigClearsExistingMCPServerTablesWhenManagedEmpty(t *testing.T) {
	existing := strings.Join([]string{
		`approval_policy = "manual"`,
		``,
		`[mcp_servers."manual"]`,
		`command = "uvx"`,
		`args = ["manual-mcp"]`,
		``,
		`[tools]`,
		`enabled = true`,
		``,
	}, "\n")

	config := configureCodexHomeConfig(existing, agentruntime.Profile{}, map[string]any{})

	for _, unwanted := range []string{
		`[mcp_servers."manual"]`,
		`manual-mcp`,
	} {
		if strings.Contains(config, unwanted) {
			t.Fatalf("config should clear imported MCP server %q:\n%s", unwanted, config)
		}
	}
	for _, want := range []string{
		csgclawMCPBeginMarker,
		csgclawMCPEndMarker,
		`[tools]`,
		`enabled = true`,
	} {
		if !strings.Contains(config, want) {
			t.Fatalf("config missing %q:\n%s", want, config)
		}
	}
	if strings.Contains(config, `[mcp_servers.`) {
		t.Fatalf("empty managed MCP config should not render MCP server tables:\n%s", config)
	}
}

func TestConfigureCodexHomeConfigKeepsUserMCPServerTablesWhenUnmanaged(t *testing.T) {
	existing := strings.Join([]string{
		`approval_policy = "manual"`,
		``,
		`[mcp_servers."manual"]`,
		`command = "uvx"`,
		`args = ["manual-mcp"]`,
		``,
		`[tools]`,
		`enabled = true`,
		``,
	}, "\n")

	config := configureCodexHomeConfig(existing, agentruntime.Profile{}, nil)

	for _, want := range []string{
		`[mcp_servers."manual"]`,
		`manual-mcp`,
		`[tools]`,
		`enabled = true`,
	} {
		if !strings.Contains(config, want) {
			t.Fatalf("config missing %q:\n%s", want, config)
		}
	}
	if strings.Contains(config, csgclawMCPBeginMarker) {
		t.Fatalf("unmanaged MCP config should not add a managed MCP block:\n%s", config)
	}
}

func TestRuntimeCreateAlwaysWritesResponsesConfig(t *testing.T) {
	root := t.TempDir()
	rt := New(Dependencies{
		BinaryProvider: fakeBinaryProvider{path: "/tmp/codex"},
		AgentHome: func(agentName string) (string, error) {
			return filepath.Join(root, agentName), nil
		},
		ResolveAgent: func(h agentruntime.Handle) (AgentRef, error) {
			return AgentRef{
				ID:        "u-alice",
				Name:      "alice",
				RuntimeID: h.RuntimeID,
			}, nil
		},
		Manager: fakeManager{
			start: func(_ context.Context, spec SessionSpec) (*Session, error) {
				return &Session{
					RuntimeID:    spec.RuntimeID,
					AgentID:      spec.AgentID,
					AgentName:    spec.AgentName,
					SessionID:    "sess-chat",
					BinaryPath:   spec.BinaryPath,
					WorkspaceDir: spec.WorkspaceDir,
					HomeDir:      spec.HomeDir,
					CodexHomeDir: spec.CodexHomeDir,
					StderrPath:   spec.StderrPath,
					ProcessID:    os.Getpid(),
					CreatedAt:    time.Now().UTC(),
					StartedAt:    time.Now().UTC(),
				}, nil
			},
		},
	})

	if _, err := rt.New(context.Background(), agentruntime.Spec{
		RuntimeID: "rt-u-alice",
		AgentID:   "u-alice",
		AgentName: "alice",
		Profile: agentruntime.Profile{
			ModelID: "deepseek-v4-pro",
			BaseURL: "https://runtime.example/v1",
			APIKey:  "runtime-key",
		},
	}); err != nil {
		t.Fatalf("New() error = %v", err)
	}

	assertRuntimeConfigContains(t, filepath.Join(root, "agent-alice", ".codex", "home", configFileName),
		`model = "deepseek-v4-pro"`,
		`model_catalog_json = "model_catalog.json"`,
		`wire_api = "responses"`,
		`supports_websockets = false`,
	)
	assertRuntimeModelCatalog(t, filepath.Join(root, "agent-alice", ".codex", "home", modelCatalogFileName), "deepseek-v4-pro")
	configText, err := os.ReadFile(filepath.Join(root, "agent-alice", ".codex", "home", configFileName))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(configText), `wire_api = "chat"`) {
		t.Fatalf("runtime config must not contain chat wire_api:\n%s", configText)
	}
}

func TestRuntimeCreateRemovesStaleConfigWhenAuthExists(t *testing.T) {
	root := t.TempDir()
	runtimeRoot := filepath.Join(root, "agent-alice", ".codex", "home")
	if err := os.MkdirAll(runtimeRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runtimeRoot, "auth.json"), []byte(`{"tokens":{"access_token":"runtime","refresh_token":"runtime-refresh"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runtimeRoot, configFileName), []byte("stale = true\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	rt := New(Dependencies{
		BinaryProvider: fakeBinaryProvider{path: "/tmp/codex"},
		AgentHome: func(agentName string) (string, error) {
			return filepath.Join(root, agentName), nil
		},
		ResolveAgent: func(h agentruntime.Handle) (AgentRef, error) {
			return AgentRef{
				ID:        "u-alice",
				Name:      "alice",
				RuntimeID: h.RuntimeID,
				Profile: agentruntime.Profile{
					ModelID: "gpt-5.5",
					BaseURL: "https://runtime.example/v1",
					APIKey:  "runtime-key",
				},
			}, nil
		},
		Manager: fakeManager{
			start: func(_ context.Context, spec SessionSpec) (*Session, error) {
				return &Session{
					RuntimeID:    spec.RuntimeID,
					AgentID:      spec.AgentID,
					AgentName:    spec.AgentName,
					SessionID:    "sess-clean-config",
					BinaryPath:   spec.BinaryPath,
					WorkspaceDir: spec.WorkspaceDir,
					HomeDir:      spec.HomeDir,
					CodexHomeDir: spec.CodexHomeDir,
					StderrPath:   spec.StderrPath,
					ProcessID:    os.Getpid(),
					CreatedAt:    time.Now().UTC(),
					StartedAt:    time.Now().UTC(),
				}, nil
			},
		},
	})

	if _, err := rt.New(context.Background(), agentruntime.Spec{
		RuntimeID: "rt-u-alice",
		AgentID:   "u-alice",
		AgentName: "alice",
		Profile: agentruntime.Profile{
			ModelID: "gpt-5.5",
			BaseURL: "https://runtime.example/v1",
			APIKey:  "runtime-key",
		},
	}); err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	configRaw, err := os.ReadFile(filepath.Join(runtimeRoot, configFileName))
	if err != nil {
		t.Fatalf("read rewritten config: %v", err)
	}
	configText := string(configRaw)
	for _, want := range []string{`model = "gpt-5.5"`, `wire_api = "responses"`, `stale = true`} {
		if !strings.Contains(configText, want) {
			t.Fatalf("runtime config missing %q:\n%s", want, configText)
		}
	}
	assertRuntimeModelCatalog(t, filepath.Join(runtimeRoot, modelCatalogFileName), "gpt-5.5")
}

func assertRuntimeConfigContains(t *testing.T, path string, wants ...string) {
	t.Helper()

	configRaw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read runtime config: %v", err)
	}
	configText := string(configRaw)
	for _, want := range wants {
		if !strings.Contains(configText, want) {
			t.Fatalf("runtime config missing %q:\n%s", want, configText)
		}
	}
}

func assertRuntimeModelCatalog(t *testing.T, path, wantModel string) {
	t.Helper()

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read runtime model catalog: %v", err)
	}
	if strings.Contains(string(raw), "runtime-key") {
		t.Fatalf("runtime model catalog contains raw API key:\n%s", raw)
	}
	var payload struct {
		Models []map[string]any `json:"models"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("decode runtime model catalog: %v", err)
	}
	if len(payload.Models) != 1 {
		t.Fatalf("runtime model catalog models = %#v, want one model", payload.Models)
	}
	if got := payload.Models[0]["slug"]; got != wantModel {
		t.Fatalf("runtime model catalog slug = %#v, want %q", got, wantModel)
	}
	if _, ok := payload.Models[0]["model_messages"]; !ok {
		t.Fatalf("runtime model catalog missing model_messages: %#v", payload.Models[0])
	}
}

func assertRuntimeSkillFile(t *testing.T, path, want string, wantPerm os.FileMode) {
	t.Helper()

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read runtime skill file %s: %v", path, err)
	}
	if string(data) != want {
		t.Fatalf("runtime skill file %s = %q, want %q", path, string(data), want)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat runtime skill file %s: %v", path, err)
	}
	if got := info.Mode().Perm(); got != wantPerm {
		t.Fatalf("runtime skill file %s perm = %o, want %o", path, got, wantPerm)
	}
}

func TestRuntimeStartKeepsExistingRunningSession(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	startCalls := 0
	sessionCalls := 0
	var liveSession *Session
	rt := New(Dependencies{
		BinaryProvider: fakeBinaryProvider{path: "/tmp/codex"},
		AgentHome: func(agentName string) (string, error) {
			return filepath.Join(root, agentName), nil
		},
		ResolveAgent: func(h agentruntime.Handle) (AgentRef, error) {
			return AgentRef{
				ID:        "u-alice",
				Name:      "alice",
				RuntimeID: h.RuntimeID,
			}, nil
		},
		Manager: fakeManager{
			start: func(_ context.Context, spec SessionSpec) (*Session, error) {
				startCalls++
				liveSession = &Session{
					RuntimeID:    spec.RuntimeID,
					AgentID:      spec.AgentID,
					AgentName:    spec.AgentName,
					SessionID:    "sess-keep",
					BinaryPath:   spec.BinaryPath,
					WorkspaceDir: spec.WorkspaceDir,
					HomeDir:      spec.HomeDir,
					CodexHomeDir: spec.CodexHomeDir,
					StderrPath:   spec.StderrPath,
					ProcessID:    os.Getpid(),
					CreatedAt:    time.Now().UTC(),
					StartedAt:    time.Now().UTC(),
				}
				return liveSession, nil
			},
			get: func(SessionHandle) (*Session, error) {
				sessionCalls++
				if liveSession == nil {
					return nil, os.ErrNotExist
				}
				cloned := *liveSession
				return &cloned, nil
			},
		},
	})

	handle, err := rt.New(context.Background(), agentruntime.Spec{
		RuntimeID: "rt-u-alice",
		AgentID:   "u-alice",
		AgentName: "alice",
	})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if startCalls != 1 {
		t.Fatalf("Create() manager start calls = %d, want 1", startCalls)
	}

	state, err := rt.Start(context.Background(), handle)
	if err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	if state != agentruntime.StateRunning {
		t.Fatalf("Start() state = %q, want %q", state, agentruntime.StateRunning)
	}
	if startCalls != 1 {
		t.Fatalf("Start() manager start calls = %d, want still 1", startCalls)
	}
	if sessionCalls != 1 {
		t.Fatalf("Start() manager session restore calls = %d, want 1", sessionCalls)
	}
}

func TestRuntimeNewRestoresPersistedConversationMappings(t *testing.T) {
	root := t.TempDir()
	runtimeDir := filepath.Join(root, "agent-alice", ".codex")
	if err := os.MkdirAll(runtimeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writeJSONFile(os.WriteFile, filepath.Join(runtimeDir, sessionFileName), sessionMetadata{
		RuntimeID:                      "rt-u-alice",
		SessionID:                      "main-thread",
		ConversationSessions:           map[string]string{"room-1": "room-thread"},
		DynamicToolsVersion:            engineDynamicToolsVersion,
		FilePublishingConversations:    map[string]bool{"room-1": true},
		ConversationProfileFingerprint: conversationProfileFingerprint("", "", ""),
	}); err != nil {
		t.Fatalf("write session metadata: %v", err)
	}

	var startedSpec SessionSpec
	rt := New(Dependencies{
		BinaryProvider: fakeBinaryProvider{path: "/tmp/codex"},
		AgentHome: func(agentID string) (string, error) {
			return filepath.Join(root, agentID), nil
		},
		ResolveAgent: func(h agentruntime.Handle) (AgentRef, error) {
			return AgentRef{ID: "u-alice", Name: "alice", RuntimeID: h.RuntimeID}, nil
		},
		Manager: fakeManager{start: func(_ context.Context, spec SessionSpec) (*Session, error) {
			startedSpec = spec
			return &Session{
				RuntimeID:            spec.RuntimeID,
				AgentID:              spec.AgentID,
				AgentName:            spec.AgentName,
				SessionID:            "main-thread",
				RuntimeDir:           spec.RuntimeDir,
				WorkspaceDir:         spec.WorkspaceDir,
				HomeDir:              spec.HomeDir,
				CodexHomeDir:         spec.CodexHomeDir,
				StderrPath:           spec.StderrPath,
				ConversationSessions: cloneConversationSessions(spec.ConversationSessions),
				CreatedAt:            time.Now().UTC(),
				StartedAt:            time.Now().UTC(),
			}, nil
		}},
	})

	if _, err := rt.New(context.Background(), agentruntime.Spec{
		RuntimeID: "rt-u-alice",
		AgentID:   "u-alice",
		AgentName: "alice",
	}); err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if got, want := startedSpec.ConversationSessions["room-1"], "room-thread"; got != want {
		t.Fatalf("New() conversation mapping = %q, want %q", got, want)
	}
	if !startedSpec.FilePublishingConversations["room-1"] {
		t.Fatalf("New() file-publishing conversations = %#v, want room-1", startedSpec.FilePublishingConversations)
	}
}

func TestPersistedConversationsWithoutProfileFingerprintRotateOnStartup(t *testing.T) {
	meta := sessionMetadata{
		ConversationSessions:        map[string]string{"room-1": "gpt-thread"},
		FilePublishingConversations: map[string]bool{"room-1": true},
	}
	conversations, publishing := persistedConversationsForProfile(meta, agentruntime.Profile{
		Provider: "csghub",
		BaseURL:  "https://ai.example/v1",
		ModelID:  "glm-5.1",
	})
	if len(conversations) != 0 || len(publishing) != 0 {
		t.Fatalf("legacy persisted conversations = %#v, publishing = %#v; want a fresh thread", conversations, publishing)
	}
}

func TestPersistedConversationsWithDifferentProfileFingerprintRotateOnStartup(t *testing.T) {
	meta := sessionMetadata{
		ConversationSessions:           map[string]string{"room-1": "gpt-thread"},
		FilePublishingConversations:    map[string]bool{"room-1": true},
		ConversationProfileFingerprint: conversationProfileFingerprint("codex", "https://old.example/v1", "gpt-5"),
	}
	conversations, publishing := persistedConversationsForProfile(meta, agentruntime.Profile{
		Provider: "csghub",
		BaseURL:  "https://new.example/v1",
		ModelID:  "glm-5.1",
	})
	if len(conversations) != 0 || len(publishing) != 0 {
		t.Fatalf("mismatched persisted conversations = %#v, publishing = %#v; want a fresh thread", conversations, publishing)
	}
}

func TestRuntimeStartRestoresPersistedConversationMappings(t *testing.T) {
	root := t.TempDir()
	var startedSpec SessionSpec
	startCalls := 0
	rt := New(Dependencies{
		BinaryProvider: fakeBinaryProvider{path: "/tmp/codex"},
		AgentHome: func(agentID string) (string, error) {
			return filepath.Join(root, agentID), nil
		},
		ResolveAgent: func(h agentruntime.Handle) (AgentRef, error) {
			return AgentRef{ID: "u-alice", Name: "alice", RuntimeID: h.RuntimeID}, nil
		},
		Manager: fakeManager{start: func(_ context.Context, spec SessionSpec) (*Session, error) {
			startCalls++
			startedSpec = spec
			return &Session{
				RuntimeID:            spec.RuntimeID,
				AgentID:              spec.AgentID,
				AgentName:            spec.AgentName,
				SessionID:            "main-thread",
				RuntimeDir:           spec.RuntimeDir,
				WorkspaceDir:         spec.WorkspaceDir,
				HomeDir:              spec.HomeDir,
				CodexHomeDir:         spec.CodexHomeDir,
				StderrPath:           spec.StderrPath,
				ConversationSessions: cloneConversationSessions(spec.ConversationSessions),
				CreatedAt:            time.Now().UTC(),
				StartedAt:            time.Now().UTC(),
			}, nil
		}},
	})
	handle, err := rt.New(context.Background(), agentruntime.Spec{
		RuntimeID: "rt-u-alice",
		AgentID:   "u-alice",
		AgentName: "alice",
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	runtimeDir := filepath.Join(root, "agent-alice", ".codex")
	if err := writeJSONFile(os.WriteFile, filepath.Join(runtimeDir, sessionFileName), sessionMetadata{
		RuntimeID:                      "rt-u-alice",
		SessionID:                      "main-thread",
		ConversationSessions:           map[string]string{"room-1": "room-thread"},
		DynamicToolsVersion:            engineDynamicToolsVersion,
		FilePublishingConversations:    map[string]bool{"room-1": true},
		ConversationProfileFingerprint: conversationProfileFingerprint("", "", ""),
	}); err != nil {
		t.Fatalf("write session metadata: %v", err)
	}

	if _, err := rt.Stop(context.Background(), handle); err != nil {
		t.Fatalf("Stop() error = %v", err)
	}
	if _, err := rt.Start(context.Background(), handle); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	if startCalls != 2 {
		t.Fatalf("manager Start() calls = %d, want 2", startCalls)
	}
	if got, want := startedSpec.ConversationSessions["room-1"], "room-thread"; got != want {
		t.Fatalf("Start() conversation mapping = %q, want %q", got, want)
	}
	if !startedSpec.FilePublishingConversations["room-1"] {
		t.Fatalf("Start() file-publishing conversations = %#v, want room-1", startedSpec.FilePublishingConversations)
	}
}

func TestRuntimeStartRepairsFailedPersistedSession(t *testing.T) {
	root := t.TempDir()
	oldProcess := exec.Command("sleep", "30")
	if err := oldProcess.Start(); err != nil {
		t.Fatalf("start old process: %v", err)
	}
	processDone := make(chan error, 1)
	go func() { processDone <- oldProcess.Wait() }()
	processExited := false
	t.Cleanup(func() {
		if processExited {
			return
		}
		_ = oldProcess.Process.Kill()
		<-processDone
	})

	restoreErr := errors.New("persisted session cannot be hydrated")
	sessionCalls := 0
	stopCalls := 0
	startCalls := 0
	rt := New(Dependencies{
		BinaryProvider: fakeBinaryProvider{path: "/tmp/codex"},
		AgentHome: func(agentName string) (string, error) {
			return filepath.Join(root, agentName), nil
		},
		ResolveAgent: func(h agentruntime.Handle) (AgentRef, error) {
			return AgentRef{
				ID:        "u-alice",
				Name:      "alice",
				RuntimeID: h.RuntimeID,
				Profile: agentruntime.Profile{
					BaseURL: "https://api.example/v1",
					APIKey:  "test-key",
					ModelID: "gpt-5.5",
				},
			}, nil
		},
		Manager: fakeManager{
			get: func(SessionHandle) (*Session, error) {
				sessionCalls++
				return nil, restoreErr
			},
			stop: func(context.Context, SessionHandle) error {
				stopCalls++
				return nil
			},
			start: func(_ context.Context, spec SessionSpec) (*Session, error) {
				startCalls++
				now := time.Now().UTC()
				return &Session{
					RuntimeID:    spec.RuntimeID,
					AgentID:      spec.AgentID,
					AgentName:    spec.AgentName,
					SessionID:    "sess-repaired",
					BinaryPath:   spec.BinaryPath,
					RuntimeDir:   spec.RuntimeDir,
					WorkspaceDir: spec.WorkspaceDir,
					HomeDir:      spec.HomeDir,
					CodexHomeDir: spec.CodexHomeDir,
					StderrPath:   spec.StderrPath,
					CreatedAt:    now,
					StartedAt:    now,
				}, nil
			},
		},
	})
	dirs, err := rt.ensureRuntimeDirs("u-alice")
	if err != nil {
		t.Fatalf("ensureRuntimeDirs() error = %v", err)
	}
	markerPath := filepath.Join(dirs.Root, "preserve-me.txt")
	if err := os.WriteFile(markerPath, []byte("runtime data"), 0o600); err != nil {
		t.Fatalf("write runtime marker: %v", err)
	}
	if err := rt.writeMetadata(runtimeMetadata{
		RuntimeID: "rt-u-alice",
		AgentID:   "u-alice",
		AgentName: "alice",
		SessionID: "sess-old",
		ProcessID: oldProcess.Process.Pid,
		State:     agentruntime.StateRunning,
		CreatedAt: time.Now().Add(-time.Hour).UTC(),
		StartedAt: time.Now().Add(-time.Hour).UTC(),
	}); err != nil {
		t.Fatalf("writeMetadata() error = %v", err)
	}

	state, err := rt.Start(context.Background(), agentruntime.Handle{RuntimeID: "rt-u-alice"})
	if err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	if state != agentruntime.StateRunning {
		t.Fatalf("Start() state = %q, want %q", state, agentruntime.StateRunning)
	}
	if sessionCalls != 1 || stopCalls != 1 || startCalls != 1 {
		t.Fatalf("lifecycle calls = session %d/stop %d/start %d, want 1/1/1", sessionCalls, stopCalls, startCalls)
	}
	if _, err := os.Stat(markerPath); err != nil {
		t.Fatalf("runtime marker was not preserved during repair: %v", err)
	}
	select {
	case <-processDone:
		processExited = true
	case <-time.After(3 * time.Second):
		t.Fatal("old persisted process was not stopped during repair")
	}
}

func TestRuntimeCreateDetachesManagerStartContext(t *testing.T) {
	root := t.TempDir()
	hostHome := t.TempDir()
	t.Setenv("HOME", hostHome)
	if err := os.MkdirAll(filepath.Join(hostHome, ".codex"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hostHome, ".codex", "auth.json"), []byte(`{"tokens":{"access_token":"access","refresh_token":"refresh"}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	var startCtx context.Context
	rt := New(Dependencies{
		BinaryProvider: fakeBinaryProvider{path: "/tmp/codex"},
		AgentHome: func(agentName string) (string, error) {
			return filepath.Join(root, agentName), nil
		},
		ResolveAgent: func(h agentruntime.Handle) (AgentRef, error) {
			return AgentRef{
				ID:        "u-alice",
				Name:      "alice",
				RuntimeID: h.RuntimeID,
				Profile:   agentruntime.Profile{ModelID: "gpt-5.5"},
			}, nil
		},
		Manager: fakeManager{
			start: func(ctx context.Context, spec SessionSpec) (*Session, error) {
				startCtx = ctx
				return &Session{
					RuntimeID:    spec.RuntimeID,
					AgentID:      spec.AgentID,
					AgentName:    spec.AgentName,
					SessionID:    "sess-ctx",
					BinaryPath:   spec.BinaryPath,
					WorkspaceDir: spec.WorkspaceDir,
					HomeDir:      spec.HomeDir,
					CodexHomeDir: spec.CodexHomeDir,
					StderrPath:   spec.StderrPath,
					ProcessID:    os.Getpid(),
					CreatedAt:    time.Now().UTC(),
					StartedAt:    time.Now().UTC(),
				}, nil
			},
		},
	})

	parentCtx, cancel := context.WithCancel(context.Background())
	if _, err := rt.New(parentCtx, agentruntime.Spec{
		RuntimeID: "rt-u-alice",
		AgentID:   "u-alice",
		AgentName: "alice",
		Profile:   agentruntime.Profile{ModelID: "gpt-5.5"},
	}); err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	cancel()

	if startCtx == nil {
		t.Fatal("manager start context was not captured")
	}
	select {
	case <-startCtx.Done():
		t.Fatal("manager start context was canceled with parent request context")
	default:
	}
}

func TestRuntimeInfoKeepsLiveSessionRunningWhenMetadataIsTemporarilyMissing(t *testing.T) {
	t.Parallel()

	createdAt := time.Date(2026, 7, 31, 2, 0, 0, 0, time.UTC)
	rt := New(Dependencies{
		AgentHome: func(string) (string, error) { return t.TempDir(), nil },
		Manager: fakeManager{
			live: func(SessionHandle) (*Session, error) {
				return &Session{
					RuntimeID: "rt-u-alice",
					SessionID: "session-live",
					ProcessID: os.Getpid(),
					CreatedAt: createdAt,
				}, nil
			},
		},
		ReadFile: func(string) ([]byte, error) { return nil, os.ErrNotExist },
	})

	info, err := rt.Info(context.Background(), agentruntime.Handle{RuntimeID: "rt-u-alice"})
	if err != nil {
		t.Fatalf("Info() error = %v", err)
	}
	if info.State != agentruntime.StateRunning {
		t.Fatalf("Info() state = %q, want running", info.State)
	}
	if info.HandleID != "session-live" {
		t.Fatalf("Info() handle id = %q, want session-live", info.HandleID)
	}
	if !info.CreatedAt.Equal(createdAt) {
		t.Fatalf("Info() created at = %s, want %s", info.CreatedAt, createdAt)
	}
}

func TestRuntimeRepairsCorruptMetadataWithLiveAppServer(t *testing.T) {
	withAppServerHelperCommand(t, "conversation-thread")
	root := t.TempDir()
	deps := Dependencies{
		BinaryProvider: fakeBinaryProvider{path: "/tmp/codex"},
		AgentHome:      func(id string) (string, error) { return filepath.Join(root, id), nil },
		ResolveAgent: func(h agentruntime.Handle) (AgentRef, error) {
			return AgentRef{ID: "agent-one", Name: "one", RuntimeID: h.RuntimeID}, nil
		},
	}
	rt := New(deps)
	t.Cleanup(func() { _ = rt.Close() })
	ctx := context.Background()
	spec := agentruntime.Spec{RuntimeID: "runtime-one", AgentID: "agent-one", AgentName: "one"}
	handle, err := rt.New(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	initial, err := rt.readRuntimeMetadata(handle.RuntimeID)
	if err != nil {
		t.Fatal(err)
	}
	threadID, err := rt.EnsureEngineSession(ctx, handle.RuntimeID, "room-one")
	if err != nil || threadID == "" {
		t.Fatalf("ensure room thread = %q, %v", threadID, err)
	}
	runtimePath, err := rt.runtimeMetadataPath(handle.RuntimeID)
	if err != nil {
		t.Fatal(err)
	}
	corruptTimestamp := []byte(`{"started_at":"2026-11-x"}`)
	if err := os.WriteFile(runtimePath, corruptTimestamp, 0600); err != nil {
		t.Fatal(err)
	}

	if !canFindUntrackedRuntimeProcesses {
		fresh := New(deps)
		t.Cleanup(func() { _ = fresh.Close() })
		state, stopErr := fresh.Stop(ctx, handle)
		if state != agentruntime.StateUnknown || stopErr == nil || !strings.Contains(stopErr.Error(), "cannot verify") {
			t.Fatalf("unverified stop = %q, %v", state, stopErr)
		}
		state, startErr := fresh.Start(ctx, handle)
		if state != agentruntime.StateUnknown || startErr == nil || !strings.Contains(startErr.Error(), "cannot verify") {
			t.Fatalf("unverified start = %q, %v", state, startErr)
		}
		if data, err := os.ReadFile(runtimePath); err != nil || !bytes.Equal(data, corruptTimestamp) {
			t.Fatalf("unverified recovery changed corrupt metadata: %q, %v", data, err)
		}
		if !processAlive(initial.ProcessID) {
			t.Fatal("unverified recovery interfered with the live app-server")
		}
	}

	if _, err := rt.New(ctx, spec); err != nil {
		t.Fatalf("repair malformed timestamp with live app-server: %v", err)
	}
	repaired, err := rt.readRuntimeMetadata(handle.RuntimeID)
	if err != nil || repaired.ProcessID != initial.ProcessID || !repaired.StartedAt.Equal(initial.StartedAt) {
		t.Fatalf("repair did not reuse app-server: %+v, %v", repaired, err)
	}
	session, err := rt.readSessionMetadata(handle.RuntimeID)
	if err != nil || session.ConversationSessions["room-one"] != threadID || !session.FilePublishingConversations["room-one"] {
		t.Fatalf("repair lost room session: %+v, %v", session, err)
	}
	backups, err := filepath.Glob(runtimePath + ".corrupt-*")
	if err != nil || len(backups) != 1 {
		t.Fatalf("corrupt timestamp backups = %v, %v", backups, err)
	}
	if data, err := os.ReadFile(backups[0]); err != nil || !bytes.Equal(data, corruptTimestamp) {
		t.Fatalf("corrupt timestamp not preserved: %q, %v", data, err)
	}

	if err := os.WriteFile(runtimePath, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	state, err := rt.Stop(ctx, handle)
	if err != nil || state != agentruntime.StateStopped {
		t.Fatalf("stop with corrupt metadata = %q, %v", state, err)
	}
	stopped, err := rt.readRuntimeMetadata(handle.RuntimeID)
	if err != nil || stopped.State != agentruntime.StateStopped || stopped.ProcessID != 0 ||
		!stopped.StartedAt.Equal(initial.StartedAt) || !stopped.PreserveSkills {
		t.Fatalf("explicit stop did not persist the stopped generation: %+v, %v", stopped, err)
	}
}

func TestRuntimeMetadataKeepsNewerProcessState(t *testing.T) {
	path := filepath.Join(t.TempDir(), runtimeFileName)
	rt := New(Dependencies{})
	started := time.Now().UTC()
	old := runtimeMetadata{StartedAt: started, State: agentruntime.StateExited}
	current := runtimeMetadata{StartedAt: started.Add(time.Second), State: agentruntime.StateRunning, ProcessID: 42}
	if err := writeJSONFile(func(path string, data []byte, mode os.FileMode) error {
		return os.WriteFile(path, append([]byte("\ufeff"), data...), mode)
	}, path, current); err != nil {
		t.Fatal(err)
	}
	if err := rt.storeRuntimeMetadata(path, old); err != nil {
		t.Fatal(err)
	}
	if saved, err := rt.readRuntimeMetadataAt(path); err != nil || saved.State != agentruntime.StateRunning || saved.ProcessID != 42 {
		t.Fatalf("old exit replaced the new process: %+v, %v", saved, err)
	}

	exited := current
	exited.State = agentruntime.StateFailed
	exited.ProcessID = 0
	exited.ExitCode = 1
	if err := rt.storeRuntimeMetadata(path, exited); err != nil {
		t.Fatal(err)
	}
	if err := rt.storeRuntimeMetadata(path, current); err != nil {
		t.Fatal(err)
	}
	if saved, err := rt.readRuntimeMetadataAt(path); err != nil || saved.State != agentruntime.StateFailed || saved.ExitCode != 1 {
		t.Fatalf("delayed startup overwrote the process exit: %+v, %v", saved, err)
	}
}

func TestRuntimeInfoMarksExitedAndFailedWhenProcessIsGone(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		exitCode int
		want     agentruntime.State
	}{
		{name: "exited", exitCode: 0, want: agentruntime.StateExited},
		{name: "failed", exitCode: 7, want: agentruntime.StateFailed},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			rt := New(Dependencies{
				AgentHome: func(agentName string) (string, error) {
					return filepath.Join(root, agentName), nil
				},
				ResolveAgent: func(h agentruntime.Handle) (AgentRef, error) {
					return AgentRef{
						ID:        "u-alice",
						Name:      "alice",
						RuntimeID: h.RuntimeID,
					}, nil
				},
			})

			meta := runtimeMetadata{
				RuntimeID: "rt-u-alice",
				AgentID:   "u-alice",
				AgentName: "alice",
				SessionID: "sess-1",
				ProcessID: 999999,
				State:     agentruntime.StateRunning,
				ExitCode:  tc.exitCode,
				CreatedAt: time.Date(2026, 5, 5, 8, 0, 0, 0, time.UTC),
				StartedAt: time.Date(2026, 5, 5, 8, 0, 1, 0, time.UTC),
			}
			if err := rt.ensureRuntimeHome("alice"); err != nil {
				t.Fatalf("ensureRuntimeHome() error = %v", err)
			}
			if err := rt.writeMetadata(meta); err != nil {
				t.Fatalf("writeMetadata() error = %v", err)
			}

			info, err := rt.Info(context.Background(), agentruntime.Handle{RuntimeID: "rt-u-alice"})
			if err != nil {
				t.Fatalf("Info() error = %v", err)
			}
			if info.State != tc.want {
				t.Fatalf("Info() state = %q, want %q", info.State, tc.want)
			}

			saved, err := rt.readRuntimeMetadata("rt-u-alice")
			if err != nil {
				t.Fatalf("readRuntimeMetadata() error = %v", err)
			}
			if saved.State != tc.want {
				t.Fatalf("saved state = %q, want %q", saved.State, tc.want)
			}
			if saved.ProcessID != 0 {
				t.Fatalf("saved pid = %d, want 0", saved.ProcessID)
			}
		})
	}
}
func seedManagedLarkProjection(t *testing.T, home, agentID string) agentruntime.ExtensionProjection {
	t.Helper()
	store, err := extensionStore(home)
	if err != nil {
		t.Fatal(err)
	}
	change, err := store.Stage("feishu-lark-cli")
	if err != nil {
		t.Fatal(err)
	}
	change.SetProjection(agentruntime.ExtensionProjection{Name: "feishu-lark-cli", Kind: "lark-cli", Generation: 1, SourceRevision: "source-v1", Environment: larkextension.Environment(home, change.Directory(), agentID), Instructions: feishuLarkCLIManagedInstructions})
	if err := change.Activate(context.Background()); err != nil {
		t.Fatal(err)
	}
	return change.Projection()
}

func TestSessionEnvironmentReplacesInheritedCallbackURL(t *testing.T) {
	t.Setenv("csgclaw_base_url", "http://host.docker.internal:63423")
	env, _, err := buildSessionEnvironment(SessionSpec{
		CodexHomeDir: t.TempDir(),
		Profile:      agentruntime.Profile{Env: map[string]string{"CSGCLAW_BASE_URL": "http://127.0.0.1:19091"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var callbacks []string
	for _, entry := range env {
		key, _, _ := strings.Cut(entry, "=")
		if strings.EqualFold(key, "CSGCLAW_BASE_URL") {
			callbacks = append(callbacks, entry)
		}
	}
	if !reflect.DeepEqual(callbacks, []string{"CSGCLAW_BASE_URL=http://127.0.0.1:19091"}) {
		t.Fatalf("effective callback environment = %v", callbacks)
	}
}

func TestManagerHostSkillCollisions(t *testing.T) {
	host, home := t.TempDir(), t.TempDir()
	t.Setenv("CODEX_HOME", host)
	write := func(root, name, text string) {
		t.Helper()
		dir := filepath.Join(root, "skills", name)
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(text), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write(host, "csgclaw", "host")
	write(host, "agent-creator", "retired")
	write(host, "ordinary", "normal")
	write(home, "csgclaw", "custom")
	write(home, "agent-management", "custom old")
	if err := writeJSONFile(os.WriteFile, filepath.Join(home, hostSkillsManifestName), hostSkillsManifest{Names: []string{"csgclaw", "agent-management"}}); err != nil {
		t.Fatal(err)
	}
	rt := New(Dependencies{})
	defer rt.Close()
	for range 2 {
		if err := rt.seedCodexHomeSkillsForExecutionMode(agent.ManagerUserID, home, ExecutionModeStandard); err != nil {
			t.Fatal(err)
		}
		for name, want := range map[string]string{"csgclaw": "custom", "agent-management": "custom old", "ordinary": "normal"} {
			assertRuntimeSkillFile(t, filepath.Join(home, "skills", name, "SKILL.md"), want, 0644)
		}
		if _, err := os.Stat(filepath.Join(home, "skills", "agent-creator")); !os.IsNotExist(err) {
			t.Fatal("retired host skill imported")
		}
		if names, err := rt.readHostSkillsManifest(home); err != nil || !slices.Equal(names, []string{"ordinary"}) {
			t.Fatalf("host manifest %v: %v", names, err)
		}
	}
	worker := t.TempDir()
	if err := rt.seedCodexHomeSkillsForExecutionMode("agent-alice", worker, ExecutionModeStandard); err != nil {
		t.Fatal(err)
	}
	assertRuntimeSkillFile(t, filepath.Join(worker, "skills", "csgclaw", "SKILL.md"), "host", 0644)
}
