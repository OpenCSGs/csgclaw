package dsh

import (
	"context"
	"strings"
	"time"

	"csgclaw/internal/agentengine/contract"
	"csgclaw/internal/dshcli"
	"csgclaw/internal/modelpreset"
	agentruntime "csgclaw/internal/runtime"
	"csgclaw/internal/runtime/conversationconfig"
	"csgclaw/internal/taskconfig"
	"encoding/json"

	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestRoomConfigurationDSHPersistsAndIsolatesPermissionAndDirectory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX helper")
	}
	root := t.TempDir()
	launcher := filepath.Join(root, "dsh-test")
	_ = os.WriteFile(launcher, []byte("#!/bin/sh\nexec \"$DSH_TEST_BINARY\" -test.run=TestDSHHelperProcess\n"), 0755)
	t.Setenv("GO_WANT_DSH_HELPER_PROCESS", "1")
	t.Setenv("DSH_TEST_UNIQUE_SESSIONS", "1")
	t.Setenv("DSH_TEST_BINARY", os.Args[0])
	record := filepath.Join(root, "record.json")
	t.Setenv("DSH_TEST_SESSION_RECORD", record)
	profile := agentruntime.Profile{BaseURL: "https://gateway.example/v1", APIKey: "test-key", ModelID: "test-model", ReasoningEffort: "auto"}
	ref := AgentRef{ID: "agent-test", Name: "test", RuntimeID: "rt-agent-test", Profile: profile}
	home := filepath.Join(root, "agent")
	rt := New(Dependencies{ResolveBinary: func(context.Context) (dshcli.Info, error) { return dshcli.Info{Path: launcher}, nil }, ResolveAgent: func(agentruntime.Handle) (AgentRef, error) { return ref, nil }, AgentHome: func(string) (string, error) { return home, nil }, ResolveRoomProfile: func(string, string, taskconfig.Config) (agentruntime.Profile, error) { return profile, nil }})
	t.Cleanup(func() { _ = rt.Close() })
	first := filepath.Join(root, "first")
	second := filepath.Join(root, "second")
	for _, dir := range []string{first, second} {
		_ = os.MkdirAll(dir, 0700)
		_ = os.WriteFile(filepath.Join(dir, "index.html"), []byte("hello"), 0600)
	}
	identities := map[string]string{}
	run := func(key, dir, mode, wantMethod string) {
		request := contract.TurnRequest{ID: "turn", ConversationKey: contract.ConversationKey(key), Input: []contract.InputPart{{Kind: contract.InputPartText, Text: "hello"}}, RoomConfiguration: &contract.RoomConfiguration{RoomID: key, Configuration: taskconfig.Config{WorkspaceDir: dir, ExecutionMode: mode}}}
		result := rt.Conversation(ref.RuntimeID).Run(context.Background(), request, contract.EventSinkFunc(func(context.Context, contract.TurnEvent) error { return nil }))
		for _, file := range result.RuntimeFiles {
			file.Cleanup()
		}
		if result.Status != contract.TurnSucceeded {
			t.Fatalf("%s: %+v", key, result)
		}
		data, _ := os.ReadFile(record)
		var call struct {
			Method string
			Params struct {
				CWD string `json:"cwd"`
			}
		}
		_ = json.Unmarshal(data, &call)
		if call.Method != wantMethod || call.Params.CWD != dir {
			t.Fatalf("wrong resume/workspace: %s", data)
		}
		meta, err := readMetadata(filepath.Join(home, hostStateDirName))
		if err != nil {
			t.Fatal(err)
		}
		expectedMode := mode
		if expectedMode == "" {
			expectedMode = PermissionModeDangerFullAccess
		}
		proc, err := rt.process(ref.RuntimeID)
		if err != nil {
			t.Fatal(err)
		}
		if got := environmentMap(proc.environment)[permissionModeEnvName]; got != expectedMode {
			t.Fatalf("process permission mode = %q, want %q", got, expectedMode)
		}
		if meta.PermissionMode != expectedMode || meta.Sessions[key] == "" {
			t.Fatalf("settings/history: %+v", meta)
		}
		if previous := identities[key]; previous != "" && previous != meta.Sessions[key] {
			t.Fatal("native session was replaced")
		}
		identities[key] = meta.Sessions[key]
	}
	run("default", first, "", "session/new")
	run("one", first, "read-only", "session/new")
	before, _ := rt.process(ref.RuntimeID)
	run("one", first, "read-only", "session/new")
	after, _ := rt.process(ref.RuntimeID)
	if before != after {
		t.Fatal("unchanged configuration restarted the process")
	}
	run("two", second, "workspace-write", "session/new")
	run("one", first, "workspace-write", "session/resume")
	if identities["one"] == identities["two"] {
		t.Fatal("rooms share native session")
	}
	if _, err := rt.Stop(context.Background(), agentruntime.Handle{RuntimeID: ref.RuntimeID}); err != nil {
		t.Fatal(err)
	}
	rt = New(rt.deps)
	run("one", first, "workspace-write", "session/resume")
	if _, err := os.Stat(filepath.Join(home, "task-sessions")); !os.IsNotExist(err) {
		t.Fatal("created a second conversation store")
	}
	if ref.RuntimeOptions != nil || ref.Profile.ModelID != "test-model" {
		t.Fatal("changed agent defaults")
	}
}

func TestRoomProfileResponsesOverrideIsRejectedBeforeRestart(t *testing.T) {
	root := t.TempDir()
	agentProfile := agentruntime.Profile{Provider: "custom", BaseURL: "https://gateway.example/v1", APIKey: "test-key", ModelID: "chat-model", APIProtocol: modelpreset.ChatCompletions}
	roomProfile := agentProfile
	roomProfile.ModelID = "responses-model"
	roomProfile.APIProtocol = modelpreset.Responses
	ref := AgentRef{ID: "agent-test", Name: "test", RuntimeID: "rt-agent-test", Profile: agentProfile}
	rt := New(Dependencies{
		ResolveBinary: func(context.Context) (dshcli.Info, error) {
			return dshcli.Info{Path: filepath.Join(root, "dsh"), Version: "0.2.2-rc.5"}, nil
		},
		ResolveAgent: func(agentruntime.Handle) (AgentRef, error) { return ref, nil },
		AgentHome:    func(string) (string, error) { return filepath.Join(root, "home"), nil },
		ResolveRoomProfile: func(string, string, taskconfig.Config) (agentruntime.Profile, error) {
			return roomProfile, nil
		},
	})
	t.Cleanup(func() { _ = rt.Close() })
	running := &process{done: make(chan struct{})}
	rt.mu.Lock()
	rt.processes[ref.RuntimeID] = running
	rt.mu.Unlock()
	t.Cleanup(func() {
		// Drop the stub so the runtime cleanup does not try to stop it.
		rt.mu.Lock()
		delete(rt.processes, ref.RuntimeID)
		rt.mu.Unlock()
	})
	adapter, ok := rt.Conversation(ref.RuntimeID).(*conversationconfig.Adapter)
	if !ok {
		t.Fatal("room-aware conversation adapter was not installed")
	}
	request := contract.TurnRequest{RoomConfiguration: &contract.RoomConfiguration{RoomID: "room-four"}}
	err := adapter.Prepare(context.Background(), request)
	if err == nil || !strings.Contains(err.Error(), modelpreset.Responses) || !strings.Contains(err.Error(), "Anthropic Messages") {
		t.Fatalf("room override error = %v, want a readable protocol rejection", err)
	}
	rt.mu.Lock()
	kept := rt.processes[ref.RuntimeID] == running
	rt.mu.Unlock()
	if !kept {
		t.Fatal("the running process was stopped before the override was validated")
	}
	if _, applied := rt.conversationState(ref.RuntimeID).Current(); applied {
		t.Fatal("the incompatible room profile was applied")
	}
}

func TestStartRejectsResponsesProfileFromConversationState(t *testing.T) {
	root := t.TempDir()
	profile := agentruntime.Profile{Provider: "custom", BaseURL: "https://gateway.example/v1", APIKey: "test-key", ModelID: "responses-model", APIProtocol: modelpreset.Responses}
	ref := AgentRef{ID: "agent-test", Name: "test", RuntimeID: "rt-agent-test", Profile: profile}
	rt := New(Dependencies{
		ResolveBinary: func(context.Context) (dshcli.Info, error) {
			return dshcli.Info{Path: filepath.Join(root, "dsh"), Version: "0.2.2-rc.5"}, nil
		},
		ResolveAgent: func(agentruntime.Handle) (AgentRef, error) { return ref, nil },
		AgentHome:    func(string) (string, error) { return filepath.Join(root, "home"), nil },
	})
	t.Cleanup(func() { _ = rt.Close() })
	rt.conversationState(ref.RuntimeID).Set(conversationconfig.Settings{Profile: profile})
	_, err := rt.Start(context.Background(), agentruntime.Handle{RuntimeID: ref.RuntimeID})
	if err == nil || !strings.Contains(err.Error(), modelpreset.Responses) {
		t.Fatalf("Start error = %v, want a protocol rejection", err)
	}
	rt.mu.Lock()
	launched := rt.processes[ref.RuntimeID] != nil
	rt.mu.Unlock()
	if launched {
		t.Fatal("Start launched a process for an incompatible profile")
	}
}

func TestWorkerDSHCrashResumesSavedACPSession(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX helper")
	}
	root := t.TempDir()
	launcher := filepath.Join(root, "dsh-test")
	if err := os.WriteFile(launcher, []byte("#!/bin/sh\nexec \"$DSH_TEST_BINARY\" -test.run=TestDSHHelperProcess\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GO_WANT_DSH_HELPER_PROCESS", "1")
	t.Setenv("DSH_TEST_BINARY", os.Args[0])
	t.Setenv("DSH_TEST_UNIQUE_SESSIONS", "1")
	t.Setenv("DSH_TEST_HANG_PROMPT", "1")
	profile := agentruntime.Profile{BaseURL: "https://gateway.example/v1", APIKey: "test-key", ModelID: "test-model", ReasoningEffort: "auto"}
	ref := AgentRef{ID: "agent-worker", Name: "worker", RuntimeID: "rt-worker", Profile: profile}
	rt := New(Dependencies{
		ResolveBinary:      func(context.Context) (dshcli.Info, error) { return dshcli.Info{Path: launcher}, nil },
		ResolveAgent:       func(agentruntime.Handle) (AgentRef, error) { return ref, nil },
		AgentHome:          func(string) (string, error) { return filepath.Join(root, "agent"), nil },
		ResolveRoomProfile: func(string, string, taskconfig.Config) (agentruntime.Profile, error) { return profile, nil },
	})
	defer rt.Close()
	dir := filepath.Join(root, "work")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("done"), 0600); err != nil {
		t.Fatal(err)
	}
	var session string
	req := contract.TurnRequest{ID: "worker", ConversationKey: "room:task:1", Worker: &contract.WorkerDispatch{}, Input: []contract.InputPart{{Kind: contract.InputPartText, Text: "original"}},
		RoomConfiguration: &contract.RoomConfiguration{RoomID: "room", Configuration: taskconfig.Config{WorkspaceDir: dir}},
		BeforePrompt: func(id string) *contract.TurnError {
			if session != "" && session != id {
				t.Errorf("new session %q replaced %q", id, session)
			}
			session = id
			return nil
		},
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	adapter := rt.Conversation(ref.RuntimeID)
	result := adapter.Run(ctx, req, contract.EventSinkFunc(func(_ context.Context, event contract.TurnEvent) error {
		if event.Kind == contract.TurnEventThoughtDelta {
			proc, err := rt.process(ref.RuntimeID)
			if err != nil {
				return err
			}
			return proc.cmd.Process.Kill()
		}
		return nil
	}))
	if !result.Dispatched || result.Error == nil || result.Error.Code != contract.ErrorRuntimeExited || session == "" {
		t.Fatalf("exit not recognized: %+v %v", result, result.Error)
	}
	t.Setenv("DSH_TEST_HANG_PROMPT", "0")
	req.Input[0].Text = "continue"
	req.Continuation = contract.ContinuationRequireExisting
	result = adapter.Run(ctx, req, nil)
	for _, file := range result.RuntimeFiles {
		file.Cleanup()
	}
	if result.Status != contract.TurnSucceeded {
		t.Fatalf("resume: %+v %v", result, result.Error)
	}
}
