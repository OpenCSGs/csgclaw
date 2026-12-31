package codex

import (
	"context"
	"csgclaw/internal/agentengine/contract"
	"csgclaw/internal/modelcap"
	agentruntime "csgclaw/internal/runtime"
	"csgclaw/internal/runtime/conversationconfig"
	skill "csgclaw/internal/skill/state"
	"csgclaw/internal/taskconfig"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestScionTextChatDisablesFileTools(t *testing.T) {
	spec := SessionSpec{ScionWorkspace: true, ExecutionMode: ExecutionModeReadOnly, WorkspaceDir: t.TempDir()}
	thread := appServerThreadStartParams(spec, true)
	turn := appServerTurnStartParams(spec, "thread", "hello")
	if thread["permissions"] != readOnlyPermissionsProfile || thread["dynamicTools"] != nil ||
		turn["permissions"] != readOnlyPermissionsProfile || turn["sandboxPolicy"] != nil {
		t.Fatal("a Scion chat received file access")
	}
	opts := strings.Join(appServerOverrides(spec), " ")
	if !strings.Contains(opts, "--disable shell_tool") || !strings.Contains(opts, "--disable unified_exec") ||
		strings.Contains(opts, "workspace-write") || !strings.Contains(threadDeveloperInstructions(spec), "no repository") {
		t.Fatal("a Scion chat received repository task settings")
	}
}

func TestScionConversationUsesWritableSandbox(t *testing.T) {
	t.Setenv("SCION_TASK_TOKEN", "private")
	spec := SessionSpec{ScionWorkspace: true, WorkspaceDir: t.TempDir(), HomeDir: t.TempDir(), Profile: agentruntime.Profile{Env: map[string]string{agentAccessTokenEnv: "private"}}}
	env := strings.Join(buildSessionEnv(spec), " ")
	if strings.Contains(env, "private") || strings.Contains(env, "SCION_TASK_TOKEN") {
		t.Fatal("task inherited credentials")
	}
	params := appServerThreadStartParams(spec, true)
	if params["sandbox"] != "workspace-write" || params["approvalPolicy"] != "never" || params["dynamicTools"] != nil {
		t.Fatal("incorrect Scion thread permissions")
	}
	turn := appServerTurnStartParams(spec, "thread", "check")
	policy := turn["sandboxPolicy"].(map[string]any)
	if policy["type"] != "workspaceWrite" || policy["networkAccess"] != false || policy["writableRoots"].([]string)[0] != spec.WorkspaceDir {
		t.Fatal("incorrect Scion turn permissions")
	}
	opts := strings.Join(appServerOverrides(spec), " ")
	if strings.Contains(opts, "danger-full-access") || strings.Contains(opts, "--disable shell_tool") || !strings.Contains(opts, "sandbox_workspace_write.exclude_slash_tmp=true") {
		t.Fatal("incorrect Scion process policy")
	}
}

func TestRoomConfigurationCodexKeepsHistoryWhenModelChanges(t *testing.T) {
	rt := New(Dependencies{ResolveRoomProfile: func(string, string, taskconfig.Config) (agentruntime.Profile, error) {
		return agentruntime.Profile{}, nil
	}})
	meta := sessionMetadata{ConversationProfileFingerprint: "old-model", ConversationSessions: map[string]string{"room": "native-thread"}, FilePublishingConversations: map[string]bool{"room": true}}
	threads, files := rt.persistedRoomConversations(meta, agentruntime.Profile{ModelID: "new-model"})
	if threads["room"] != "native-thread" || !files["room"] {
		t.Fatal("model change discarded native history")
	}
	threads["room"] = "changed"
	if meta.ConversationSessions["room"] != "native-thread" {
		t.Fatal("mutated persistent snapshot")
	}
	rt.deps.ResolveRoomProfile = nil
	threads, _ = rt.persistedRoomConversations(meta, agentruntime.Profile{ModelID: "new-model"})
	if len(threads) != 0 {
		t.Fatal("changed existing global reset behavior")
	}
}

func TestRoomConfigurationCodexCannotElevateServerReadOnlyMode(t *testing.T) {
	t.Setenv("CSGCLAW_EXECUTION_MODE", "read_only")

	opts, err := conversationRuntimeOptions(nil)
	if err != nil || opts.ExecutionMode != "read_only" {
		t.Fatal("elevated server policy")
	}
	t.Setenv("CSGCLAW_EXECUTION_MODE", "standard")

	opts, err = conversationRuntimeOptions(map[string]any{conversationReadOnlyOption: true})
	if err != nil || opts.ExecutionMode != "read_only" {
		t.Fatal("did not apply room read-only mode")
	}
}

func TestRoomConfigurationReusesProcessAndNativeMappings(t *testing.T) {
	withAppServerHelperCommand(t, "room-configuration")
	t.Setenv("CSGCLAW_EXECUTION_MODE", "standard")
	root := t.TempDir()
	assignedSkill := filepath.Join(root, "agent-one", hostStateDirName, homeDirName, "skills", "assigned", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(assignedSkill), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(assignedSkill, []byte("# Assigned skill"), 0600); err != nil {
		t.Fatal(err)
	}
	profile := agentruntime.Profile{ModelID: "first-model", BaseURL: "https://gateway.example/v1", APIKey: "test-key"}
	deps := Dependencies{BinaryProvider: fakeBinaryProvider{path: "/tmp/codex"}, EventSink: NewEventSink(), AgentHome: func(id string) (string, error) { return filepath.Join(root, id), nil }, ResolveAgent: func(h agentruntime.Handle) (AgentRef, error) {
		return AgentRef{ID: h.RuntimeID, Name: h.RuntimeID, RuntimeID: h.RuntimeID, Profile: profile, RuntimeOptions: map[string]any{memoryModeOptionKey: MemoryModeDisabled}}, nil
	}, ResolveRoomProfile: func(_, _ string, cfg taskconfig.Config) (agentruntime.Profile, error) {
		p := profile
		p.ModelID = cfg.ModelID
		return p, nil
	}}
	rt := New(deps)
	t.Cleanup(func() { _ = rt.Close() })
	ids := map[string]string{}
	run := func(agent, room, model string, modes ...string) int {
		mode := ExecutionModeReadOnly
		if len(modes) > 0 {
			mode = modes[0]
		}
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		req := contract.TurnRequest{ID: "turn", ConversationKey: contract.ConversationKey(room), Input: []contract.InputPart{{Kind: contract.InputPartText, Text: "hello"}}, RoomConfiguration: &contract.RoomConfiguration{RoomID: room, Configuration: taskconfig.Config{ModelID: model, ExecutionMode: mode}}}
		result := rt.Conversation(agent).Run(ctx, req, contract.EventSinkFunc(func(context.Context, contract.TurnEvent) error { return nil }))
		if result.Status != contract.TurnSucceeded {
			t.Fatalf("run %s/%s: %+v", agent, room, result)
		}
		meta, err := rt.readSessionMetadata(agent)
		if err != nil {
			t.Fatal(err)
		}
		key := agent + ":" + room
		if old := ids[key]; old != "" && old != meta.ConversationSessions[room] {
			t.Fatal("replaced native history", old, meta.ConversationSessions[room])
		}
		ids[key] = meta.ConversationSessions[room]
		live := rt.sessionManager().(*appServerManager).liveSession(agent)
		if live.spec.Profile.ModelID != model || live.spec.ExecutionMode != mode {
			t.Fatal("incorrect process settings")
		}
		if !live.spec.UseProfileModelContext {
			t.Fatal("room Profile context settings missing")
		}
		return live.cmd.Process.Pid
	}
	first := run("agent-one", "room-shared", "model-a")
	if next := run("agent-one", "room-shared", "model-a"); first != next {
		t.Fatal("unchanged settings restarted runtime")
	}
	if next := run("agent-one", "room-shared", "model-b"); first == next {
		t.Fatal("process configuration was not refreshed")
	}
	standard := run("agent-one", "room-shared", "model-b", ExecutionModeStandard)
	if readonly := run("agent-one", "room-shared", "model-b"); standard == readonly {
		t.Fatal("mode change did not restart the process")
	}
	run("agent-one", "room-shared", "model-b", ExecutionModeStandard)
	run("agent-one", "room-other", "model-c")
	run("agent-one", "room-shared", "model-a")
	run("agent-two", "room-shared", "model-a")
	if ids["agent-one:room-shared"] == ids["agent-two:room-shared"] || ids["agent-one:room-shared"] == ids["agent-one:room-other"] {
		t.Fatal("shared native identity across agents or rooms")
	}
	roomPID := run("agent-one", "room-shared", profile.ModelID, ExecutionModeStandard)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	result := rt.Conversation("agent-one").Run(ctx, contract.TurnRequest{ID: "direct", ConversationKey: "session:direct", Input: []contract.InputPart{{Kind: contract.InputPartText, Text: "hello"}}}, contract.EventSinkFunc(func(context.Context, contract.TurnEvent) error { return nil }))
	if result.Status != contract.TurnSucceeded {
		t.Fatalf("direct session: %+v", result)
	}
	live := rt.sessionManager().(*appServerManager).liveSession("agent-one")
	if live.spec.UseProfileModelContext || live.cmd.Process.Pid == roomPID {
		t.Fatal("direct session retained room Profile context settings")
	}
	if err := rt.Close(); err != nil {
		t.Fatal(err)
	}
	runtimePath := filepath.Join(root, "agent-one", hostStateDirName, runtimeFileName)
	metadata, err := os.ReadFile(runtimePath)
	if err != nil {
		t.Fatal(err)
	}
	corrupt := string(metadata) + "1"
	if err := os.WriteFile(runtimePath, []byte(corrupt), 0600); err != nil {
		t.Fatal(err)
	}
	if !canFindUntrackedRuntimeProcesses {
		// The previous manager was closed above, so there is no process to stop.
		deps.StopRuntimeProcesses = func(string) ([]int, error) { return nil, nil }
	}
	rt = New(deps)
	run("agent-one", "room-shared", "model-b")
	if _, err := rt.readRuntimeMetadata("agent-one"); err != nil {
		t.Fatalf("runtime metadata was not rebuilt: %v", err)
	}
	backups, err := filepath.Glob(runtimePath + ".corrupt-*")
	if err != nil || len(backups) != 1 {
		t.Fatalf("corrupt metadata backups = %v, err = %v", backups, err)
	}
	if data, err := os.ReadFile(backups[0]); err != nil || string(data) != corrupt {
		t.Fatalf("corrupt runtime metadata was not preserved: %v", err)
	}
	if data, err := os.ReadFile(assignedSkill); err != nil || string(data) != "# Assigned skill" {
		t.Fatal("runtime startup removed assigned skills", err)
	}
	if _, err := os.Stat(filepath.Join(root, "agent-one", "task-sessions")); !os.IsNotExist(err) {
		t.Fatal("created another conversation store")
	}
}

func TestContextWindowReloadWaitsForActiveTurns(t *testing.T) {
	withAppServerHelperCommand(t, "room-configuration")
	spec := testAppServerSessionSpec(t.TempDir())
	manager := newAppServerManager(testAppServerManagerDeps())
	session, err := manager.Start(context.Background(), spec)
	if err != nil {
		t.Fatal(err)
	}
	handle := SessionHandle{RuntimeID: spec.RuntimeID}
	t.Cleanup(func() { _ = manager.Stop(context.Background(), handle) })
	rt := New(Dependencies{Manager: manager})
	h := agentruntime.Handle{RuntimeID: spec.RuntimeID}
	state := rt.conversationState(h.RuntimeID)
	settings := conversationconfig.Settings{Profile: spec.Profile}
	state.Set(settings)
	release, err := rt.prepareConversation(context.Background(), h, state, settings, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	updated := contract.TurnModel{ModelID: "added-model", Metadata: modelcap.Resolved{ContextWindow: 32000, ContextSource: "user"}}
	if done, err := rt.prepareConversation(ctx, h, state, settings, true, &updated); err == nil {
		done()
		t.Fatal("granted a conflicting context window during an active turn")
	} else if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("waiting for a catalog reload: %v", err)
	}
	if live, err := manager.LiveSession(handle); err != nil || live.ProcessID != session.ProcessID {
		t.Fatalf("active App Server changed: session=%+v error=%v", live, err)
	}
}

func TestConversationThreadContextUsesRoomProfile(t *testing.T) {
	profile := agentruntime.Profile{ModelID: "room-model", ModelMetadata: modelcap.Resolved{ContextWindow: 64000, ContextSource: "user"}}
	for _, room := range []bool{false, true} {
		spec := SessionSpec{Profile: profile, UseProfileModelContext: room}
		for _, params := range []map[string]any{appServerThreadStartParams(spec, false), appServerThreadResumeParams(spec, "thread")} {
			values := params["config"].(map[string]any)
			for key, want := range map[string]int64{"model_context_window": 64000, "model_auto_compact_token_limit": profile.ModelMetadata.CompactThreshold()} {
				value, exists := values[key]
				if exists != room || (room && value != want) {
					t.Fatalf("room=%t: %s = %v, want present=%t value=%d", room, key, value, room, want)
				}
			}
		}
	}
}

func TestRoomReadOnlyPreservesAgentSkills(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "skills", "team", "assigned", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("# Assigned skill"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "skills", "pending"), 0700); err != nil {
		t.Fatal(err)
	}
	original := map[string]skill.State{"team/assigned": {Enabled: true}}
	rt := New(Dependencies{ResolveRoomProfile: func(string, string, taskconfig.Config) (agentruntime.Profile, error) {
		return agentruntime.Profile{}, nil
	}})
	restricted, err := rt.conversationSkillStates(root, ExecutionModeReadOnly, original)
	if err != nil || skill.Enabled(restricted, "team/assigned") || skill.Enabled(restricted, "pending") {
		t.Fatal("read-only skill restriction missing", err)
	}
	if !original["team/assigned"].Enabled {
		t.Fatal("changed saved Agent skill state")
	}
	restored, err := rt.conversationSkillStates(root, ExecutionModeStandard, original)
	if err != nil || !restored["team/assigned"].Enabled {
		t.Fatal("skill did not restore after mode change", err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "# Assigned skill" {
		t.Fatal("removed skill content", err)
	}
}

func TestMemoryToggleAfterReconcile(t *testing.T) {
	withAppServerHelperCommand(t, "memory-toggle")
	root := t.TempDir()
	mode := MemoryModeEnabled
	rt := New(Dependencies{
		BinaryProvider: fakeBinaryProvider{path: "/tmp/codex"}, EventSink: NewEventSink(),
		AgentHome: func(id string) (string, error) { return filepath.Join(root, id), nil },
		ResolveAgent: func(h agentruntime.Handle) (AgentRef, error) {
			return AgentRef{ID: h.RuntimeID, Name: "Example", RuntimeID: h.RuntimeID, RuntimeOptions: map[string]any{memoryModeOptionKey: mode}}, nil
		},
		ResolveRoomProfile: func(_, _ string, _ taskconfig.Config) (agentruntime.Profile, error) {
			return agentruntime.Profile{}, nil
		},
	})
	t.Cleanup(func() { _ = rt.Close() })
	const id = "agent-example"
	conversation := rt.Conversation(id)
	run := func(turn contract.TurnID) *liveSession {
		t.Helper()
		result := conversation.Run(t.Context(), contract.TurnRequest{ID: turn, ConversationKey: "same", Input: []contract.InputPart{{Kind: contract.InputPartText, Text: "hello"}}}, contract.EventSinkFunc(func(context.Context, contract.TurnEvent) error { return nil }))
		if result.Status != contract.TurnSucceeded {
			t.Fatalf("%s: %+v", turn, result)
		}
		return rt.liveAppServer(id)
	}
	first := run("one")
	mode = MemoryModeDisabled
	if err := rt.ReconcileConfig(t.Context(), agentruntime.Handle{RuntimeID: id}, agentruntime.RuntimeConfigChange{}); err != nil {
		t.Fatal(err)
	}
	second := run("two")
	if first == second || !first.spec.MemoryEnabled || second.spec.MemoryEnabled {
		t.Fatal("stale process after memory change")
	}
}

func TestReadOnlyWithoutRoomProfilePreservesSkills(t *testing.T) {
	home := t.TempDir()
	rt := New(Dependencies{})
	defer rt.Close()
	root := filepath.Join(home, "skills")
	for _, name := range []string{"custom", "team/assigned", "disabled"} {
		dir := filepath.Join(root, name)
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("local content"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	saved := map[string]skill.State{"disabled": {Enabled: false}}
	for _, mode := range []string{ExecutionModeReadOnly, ExecutionModeReadOnly, ExecutionModeStandard} {
		if mode == ExecutionModeReadOnly {
			if err := rt.seedCodexHomeSkillsForExecutionMode("agent-manager", home, mode); err != nil {
				t.Fatal(err)
			}
		}
		states, err := rt.conversationSkillStates(home, mode, saved)
		if err != nil {
			t.Fatal(err)
		}
		if err := rt.writeSkillStates(home, states); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"custom", "team/assigned", "disabled"} {
			enabled := mode == ExecutionModeStandard && name != "disabled"
			status, err := rt.SkillDiskSync(agentruntime.Layout{SkillsRoot: root}, name, enabled, nil)
			if err != nil || status != "in_sync" {
				t.Fatalf("%s %s: %s %v", mode, name, status, err)
			}
			data, err := os.ReadFile(filepath.Join(root, name, "SKILL.md"))
			if err != nil || string(data) != "local content" {
				t.Fatalf("changed %s: %v", name, err)
			}
		}
	}
}
