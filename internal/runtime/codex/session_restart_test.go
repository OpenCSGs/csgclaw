package codex

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	agentruntime "csgclaw/internal/runtime"
	"csgclaw/internal/taskconfig"
)

func TestCodexDefaultThreadAcrossRestart(t *testing.T) {
	withAppServerHelperCommand(t, "room-configuration")
	t.Setenv("CODEX_HOME", t.TempDir())
	root := t.TempDir()
	spec := agentruntime.Spec{AgentID: "agent-alice", AgentName: "alice", RuntimeID: "rt-agent-alice"}
	deps := Dependencies{
		ResolveAgent: func(h agentruntime.Handle) (AgentRef, error) {
			return AgentRef{ID: spec.AgentID, Name: spec.AgentName, RuntimeID: h.RuntimeID}, nil
		},
		ResolveRoomProfile: func(string, string, taskconfig.Config) (agentruntime.Profile, error) {
			return agentruntime.Profile{}, nil
		},
		BinaryProvider: fakeBinaryProvider{path: "/tmp/codex"},
		AgentHome:      func(id string) (string, error) { return filepath.Join(root, id), nil },
	}
	start := func() (*Runtime, agentruntime.Handle) {
		t.Helper()
		rt := New(deps)
		t.Cleanup(func() { _ = rt.Close() })
		h, err := rt.New(t.Context(), spec)
		if err != nil {
			t.Fatal(err)
		}
		return rt, h
	}
	// Simulate a beta runtime stopped after creating an unused default thread.
	stateDir := filepath.Join(root, spec.AgentID, hostStateDirName)
	if err := os.MkdirAll(stateDir, 0700); err != nil {
		t.Fatal(err)
	}
	statePath := filepath.Join(stateDir, sessionFileName)
	const invalid = `{"workspace_dir":"C:\Users\sample"}`
	if err := os.WriteFile(statePath, []byte(invalid), 0600); err != nil {
		t.Fatal(err)
	}
	failed := New(deps)
	t.Cleanup(func() { _ = failed.Close() })
	_, err := failed.New(t.Context(), spec)
	if err == nil || !strings.Contains(err.Error(), "read persisted codex conversations: decode session.json:") {
		t.Fatalf("start with malformed session metadata = %v", err)
	}
	if data, err := os.ReadFile(statePath); err != nil || string(data) != invalid {
		t.Fatalf("failed start changed session metadata: %q, %v", data, err)
	}
	legacy := []byte("\ufeff" + `{"empty_threads":{"unused":true,"idle-room":true},"conversation_sessions":{"new":"idle-room","used":"history"}}`)
	if err := os.WriteFile(statePath, legacy, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, runtimeFileName), []byte("\ufeff"+`{"session_id":"unused","binary_path":"C:\\Users\\sample\\codex.exe"}`), 0600); err != nil {
		t.Fatal(err)
	}

	first, h := start()
	if h.HandleID != "unused" {
		t.Fatalf("idle handle = %q", h.HandleID)
	}
	data, err := os.ReadFile(statePath)
	if err != nil || strings.Contains(string(data), "empty_threads") {
		t.Fatalf("unexpected migrated session metadata: %s, %v", data, err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	second, h := start()
	idle, err := second.readSessionMetadata(spec.RuntimeID)
	if err != nil || idle.SessionID != "unused" || idle.ConversationSessions["new"] != "idle-room" || idle.ConversationSessions["used"] != "history" {
		t.Fatalf("idle session after restart = %q, %v", idle.SessionID, err)
	}
	if err := second.Prompt(t.Context(), spec.RuntimeID, h.HandleID, "hello"); err != nil {
		t.Fatal(err)
	}
	used, err := second.readSessionMetadata(spec.RuntimeID)
	if err != nil || used.SessionID == "" || used.SessionID == "unused" {
		t.Fatalf("saved default = %q, %v", used.SessionID, err)
	}
	room, err := second.EnsureSession(t.Context(), spec.RuntimeID, "new")
	if err != nil || room == "" || room == "idle-room" {
		t.Fatalf("new room = %q, %v", room, err)
	}
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
	third, _ := start()
	if id, ok, err := third.ExistingEngineSession(t.Context(), spec.RuntimeID, ""); err != nil || !ok || id != used.SessionID {
		t.Fatalf("existing default after restart = %q, %v, %v", id, ok, err)
	}
	if err := third.Prompt(t.Context(), spec.RuntimeID, "", "again"); err != nil {
		t.Fatal(err)
	}
	meta, err := third.readSessionMetadata(spec.RuntimeID)
	if err != nil || meta.SessionID != used.SessionID {
		t.Fatalf("resumed default = %q, want %q, error %v", meta.SessionID, used.SessionID, err)
	}
}

func TestFirstTurnRequiresDurableHistoryState(t *testing.T) {
	withAppServerHelperCommand(t, "room-configuration")
	spec := testAppServerSessionSpec(t.TempDir())
	deps := testAppServerManagerDeps()
	deps.SaveSessionMetadata = func(_ string, meta sessionMetadata) error { return errors.New("write failed") }
	manager := newAppServerManager(deps)
	session, err := manager.Start(t.Context(), spec)
	if err != nil {
		t.Fatal(err)
	}
	handle := SessionHandle{RuntimeID: spec.RuntimeID}
	t.Cleanup(func() { _ = manager.Stop(context.Background(), handle) })
	_, err = manager.Prompt(t.Context(), handle, PromptRequest{SessionID: session.SessionID, Prompt: []PromptContentBlock{TextBlock("message")}})
	if err == nil || !strings.Contains(err.Error(), "write failed") {
		t.Fatalf("Prompt() error = %v", err)
	}
	if current, err := manager.LiveSession(handle); err != nil || current.SessionID != "" {
		t.Fatalf("failed write published a thread: %v, %v", current, err)
	}
	log, err := os.ReadFile(spec.StderrPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(log), "method=initialize") || !strings.Contains(string(log), "duration_ms=") {
		t.Fatal("missing startup RPC timing")
	}
}

func TestRestartRetainsRuntimeIDWhenSessionFileIsMissing(t *testing.T) {
	withAppServerHelperCommand(t, "resume-success")
	spec := testAppServerSessionSpec(t.TempDir())
	if err := os.WriteFile(filepath.Join(spec.RuntimeDir, runtimeFileName), []byte(`{"session_id":"original"}`), 0600); err != nil {
		t.Fatal(err)
	}
	manager := newAppServerManager(testAppServerManagerDeps())
	session, err := manager.Start(t.Context(), spec)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = manager.Stop(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}) })
	if session.SessionID != "original" {
		t.Fatalf("restored %q, want original", session.SessionID)
	}
}

func TestColdRoomRejectsDifferentResumedID(t *testing.T) {
	withAppServerHelperCommand(t, "resume-mismatched-id")
	spec := testAppServerSessionSpec(t.TempDir())
	spec.ConversationSessions = map[string]string{"room": "original"}
	deps := testAppServerManagerDeps()
	deps.SaveSessionMetadata = func(string, sessionMetadata) error { t.Fatal("rewrote room binding after failed restore"); return nil }
	manager := newAppServerManager(deps)
	if _, err := manager.Start(t.Context(), spec); err != nil {
		t.Fatal(err)
	}
	handle := SessionHandle{RuntimeID: spec.RuntimeID}
	t.Cleanup(func() { _ = manager.Stop(context.Background(), handle) })
	if _, err := manager.EnsureSession(t.Context(), handle, "room"); err == nil {
		t.Fatal("accepted a different thread ID")
	}
	live := manager.liveSession(spec.RuntimeID)
	live.mu.Lock()
	defer live.mu.Unlock()
	if live.conversationSessions["room"] != "original" || live.loadedConversations["room"] {
		t.Fatalf("lost saved room binding: %v", live.conversationSessions)
	}
}

func TestEngineConversationAcrossDynamicToolUpgrade(t *testing.T) {
	withAppServerHelperCommand(t, "engine-tool-upgrade")
	t.Setenv("CODEX_HOME", t.TempDir())
	home := t.TempDir()
	spec := agentruntime.Spec{AgentID: "agent-alice", AgentName: "alice", RuntimeID: "rt-agent-alice"}
	stateDir := filepath.Join(home, hostStateDirName)
	if err := os.MkdirAll(stateDir, 0700); err != nil {
		t.Fatal(err)
	}
	// This is the on-disk representation from v0.11.0, after a completed turn.
	legacy := `{"dynamic_tools_version":7,"conversation_sessions":{"existing":"saved-thread"},"file_publishing_conversations":{"existing":true}}`
	if err := os.WriteFile(filepath.Join(stateDir, sessionFileName), []byte(legacy), 0600); err != nil {
		t.Fatal(err)
	}
	var newThread string
	for range 2 {
		rt := New(Dependencies{
			AgentHome: func(string) (string, error) { return home, nil },
			ResolveAgent: func(agentruntime.Handle) (AgentRef, error) {
				return AgentRef{ID: spec.AgentID, Name: spec.AgentName, RuntimeID: spec.RuntimeID}, nil
			},
			ResolveRoomProfile: func(string, string, taskconfig.Config) (agentruntime.Profile, error) {
				return agentruntime.Profile{}, nil
			},
			BinaryProvider:      fakeBinaryProvider{path: "/tmp/codex"},
			DisableNativeMemory: true,
		})
		t.Cleanup(func() { _ = rt.Close() })
		if _, err := rt.New(t.Context(), spec); err != nil {
			t.Fatal(err)
		}
		send := func(room string) string {
			t.Helper()
			id, err := rt.EnsureEngineSession(t.Context(), spec.RuntimeID, room)
			if err != nil {
				t.Fatal(err)
			}
			if err := rt.Prompt(t.Context(), spec.RuntimeID, id, "follow-up"); err != nil {
				t.Fatal(err)
			}
			return id
		}
		if id := send("existing"); id != "saved-thread" {
			t.Fatalf("resumed thread = %q", id)
		}
		id := send("new")
		if id == "" || id == "saved-thread" || (newThread != "" && id != newThread) {
			t.Fatalf("new room thread = %q, previous = %q", id, newThread)
		}
		newThread = id
		meta, err := rt.readSessionMetadata(spec.RuntimeID)
		if err != nil || !meta.FilePublishingConversations["existing"] || !meta.FilePublishingConversations["new"] {
			t.Fatalf("saved file-publishing capabilities = %v, error = %v", meta.FilePublishingConversations, err)
		}
		if err := rt.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestColdRoomRetainsUnknownThreadWhenToolSetChanges(t *testing.T) {
	withAppServerHelperCommand(t, "room-configuration")
	spec := testAppServerSessionSpec(t.TempDir())
	spec.ConversationSessions = map[string]string{"room": "original"}
	manager := newAppServerManager(testAppServerManagerDeps())
	if _, err := manager.Start(t.Context(), spec); err != nil {
		t.Fatal(err)
	}
	handle := SessionHandle{RuntimeID: spec.RuntimeID}
	t.Cleanup(func() { _ = manager.Stop(context.Background(), handle) })
	for range 2 { // Cold resume, followed by an already loaded thread.
		if id, err := manager.EnsureEngineSession(t.Context(), handle, "room"); err != nil || id != "original" {
			t.Fatalf("saved thread = %q, %v", id, err)
		}
	}
	meta := manager.liveSession(spec.RuntimeID).currentMetadata()
	if meta.FilePublishingConversations["room"] {
		t.Fatal("resuming a saved thread granted file publishing")
	}
}

func TestRestartAfterLegacyRoomImportKeepsPrimaryAndRoomIDs(t *testing.T) {
	withAppServerHelperCommand(t, "room-configuration")
	t.Setenv("CODEX_HOME", t.TempDir())
	home := t.TempDir()
	legacy := filepath.Join(home, "task-sessions", "room", hostStateDirName)
	current := filepath.Join(home, hostStateDirName)
	for _, dir := range []string{legacy, current} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := writeJSONFile(os.WriteFile, filepath.Join(legacy, sessionFileName), sessionMetadata{
		ConversationSessions: map[string]string{"room": "old-room"},
	}); err != nil {
		t.Fatal(err)
	}
	const runtimeID = "rt-agent-alice"
	if err := writeJSONFile(os.WriteFile, filepath.Join(current, runtimeFileName), runtimeMetadata{
		RuntimeID: runtimeID, SessionID: "old-primary", State: agentruntime.StateStopped,
	}); err != nil {
		t.Fatal(err)
	}
	rt := New(Dependencies{
		AgentHome:      func(string) (string, error) { return home, nil },
		BinaryProvider: fakeBinaryProvider{path: "/tmp/codex"},
		ResolveAgent: func(h agentruntime.Handle) (AgentRef, error) {
			return AgentRef{ID: "agent-alice", Name: "alice", RuntimeID: h.RuntimeID}, nil
		},
		ResolveRoomProfile: func(string, string, taskconfig.Config) (agentruntime.Profile, error) {
			return agentruntime.Profile{}, nil
		},
	})
	t.Cleanup(func() { _ = rt.Close() })
	if _, err := rt.Start(t.Context(), agentruntime.Handle{RuntimeID: runtimeID}); err != nil {
		t.Fatal(err)
	}
	meta, err := rt.readSessionMetadata(runtimeID)
	if err != nil || meta.SessionID != "old-primary" || meta.ConversationSessions["room"] != "old-room" {
		t.Fatalf("after import: primary=%q room=%q err=%v", meta.SessionID, meta.ConversationSessions["room"], err)
	}
}

func TestActiveRoomCanSendDuringColdRoomRestore(t *testing.T) {
	for _, scenario := range []string{"resume", "reset_during_resume"} {
		t.Run(scenario, func(t *testing.T) {
			withAppServerHelperCommand(t, "resume-during-turn")
			spec := testAppServerSessionSpec(t.TempDir())
			spec.ConversationSessions = map[string]string{"cold": "cold-thread"}
			manager := newAppServerManager(testAppServerManagerDeps())
			if _, err := manager.Start(t.Context(), spec); err != nil {
				t.Fatal(err)
			}
			h := SessionHandle{RuntimeID: spec.RuntimeID}
			t.Cleanup(func() { _ = manager.Stop(context.Background(), h) })
			send := func() error {
				id, err := manager.EnsureEngineSession(t.Context(), h, "active")
				if err != nil {
					return err
				}
				_, err = manager.Prompt(t.Context(), h, PromptRequest{SessionID: id, Prompt: []PromptContentBlock{TextBlock("message")}})
				return err
			}
			if err := send(); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			done := make(chan error, 1)
			go func() {
				_, err := manager.EnsureSession(ctx, h, "cold")
				done <- err
			}()
			waitForRuntime(t, func() bool {
				log, _ := os.ReadFile(spec.StderrPath)
				return strings.Contains(string(log), "waiting for active turn before resuming cold thread")
			})
			if scenario == "reset_during_resume" {
				if err := manager.ResetConversationHistory(ctx, h, "cold"); err != nil {
					t.Fatal(err)
				}
			}
			// The helper replies to the pending resume only when it receives the active room's next turn.
			if err := send(); err != nil {
				t.Fatal(err)
			}
			err := <-done
			if scenario == "reset_during_resume" {
				if err == nil || !strings.Contains(err.Error(), "changed during restore") {
					t.Fatalf("restore after reset returned %v", err)
				}
				if _, bound, err := manager.ExistingSession(ctx, h, "cold"); err != nil || bound {
					t.Fatalf("stale binding after reset: bound=%v err=%v", bound, err)
				}
			} else if err != nil {
				t.Fatalf("cold restore did not complete during the active turn: %v", err)
			}
		})
	}
}

func TestConcurrentFirstCodexMessagesShareThread(t *testing.T) {
	for _, tc := range []struct {
		name, room, saved string
		starts, resumes   int
	}{
		{"new_default", "", "", 1, 0}, {"saved_default", "", "old-default", 0, 1},
		{"new_room", "room", "", 1, 0}, {"saved_room", "room", "old-room", 0, 1},
		{"missing_default", "", "missing-native-id", 1, 1}, {"missing_room", "room", "legacy-thread", 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withAppServerHelperCommand(t, "room-configuration")
			spec := testAppServerSessionSpec(t.TempDir())
			if tc.saved != "" {
				meta := sessionMetadata{SessionID: tc.saved}
				if tc.room != "" {
					meta.SessionID = ""
					spec.ConversationSessions = map[string]string{tc.room: tc.saved}
					meta.ConversationSessions = spec.ConversationSessions
				}
				if err := writeJSONFile(os.WriteFile, filepath.Join(spec.RuntimeDir, sessionFileName), meta); err != nil {
					t.Fatal(err)
				}
			}
			m := newAppServerManager(testAppServerManagerDeps())
			h := SessionHandle{RuntimeID: spec.RuntimeID}
			if _, err := m.Start(t.Context(), spec); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = m.Stop(context.Background(), h) })
			readLog := func() string {
				t.Helper()
				data, err := os.ReadFile(spec.StderrPath)
				if err != nil {
					t.Fatal(err)
				}
				return string(data)
			}
			if strings.Contains(readLog(), "method=thread/") {
				t.Fatal("startup sent a thread RPC")
			}

			const callers = 8
			var ready sync.WaitGroup
			ready.Add(callers)
			start := make(chan struct{})
			results := make(chan error, callers)
			for range callers {
				go func() {
					ready.Done()
					<-start
					var id string
					var err error
					if tc.room != "" {
						id, err = m.EnsureSession(t.Context(), h, tc.room)
					}
					if err == nil {
						_, err = m.Prompt(t.Context(), h, PromptRequest{SessionID: id, Prompt: []PromptContentBlock{TextBlock("hello")}})
					}
					results <- err
				}()
			}
			ready.Wait()
			close(start)
			var completed int
			for range callers {
				err := <-results
				if err == nil {
					completed++
				} else if !strings.Contains(err.Error(), "turn already in progress") {
					t.Fatal(err)
				}
			}
			if completed == 0 {
				t.Fatal("no first message completed")
			}
			log := readLog()
			countRPC := func(method string) int {
				return strings.Count(log, `"Codex session RPC started" method=`+method+" ")
			}
			starts, resumes := countRPC("thread/start"), countRPC("thread/resume")
			if starts != tc.starts || resumes != tc.resumes {
				t.Fatalf("thread/start = %d, thread/resume = %d for saved %q", starts, resumes, tc.saved)
			}
		})
	}
}

func TestRestartBetweenBindingAndFirstSend(t *testing.T) {
	for _, key := range []string{"", "room"} {
		t.Run("key="+key, func(t *testing.T) {
			withAppServerHelperCommand(t, "missing-rollout")
			spec := testAppServerSessionSpec(t.TempDir())
			path := filepath.Join(spec.RuntimeDir, sessionFileName)
			h := SessionHandle{RuntimeID: spec.RuntimeID}
			start := func() *appServerManager {
				t.Helper()
				deps := testAppServerManagerDeps()
				deps.SaveSessionMetadata = func(_ string, meta sessionMetadata) error { return writeJSONFile(os.WriteFile, path, meta) }
				meta, err := readSavedThreads(os.ReadFile, spec.RuntimeDir)
				if err != nil && !errors.Is(err, os.ErrNotExist) {
					t.Fatal(err)
				}
				spec.ConversationSessions = meta.ConversationSessions
				m := newAppServerManager(deps)
				if _, err := m.Start(t.Context(), spec); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = m.Stop(context.Background(), h) })
				return m
			}
			first := start()
			unused, err := first.EnsureSession(t.Context(), h, key)
			if err != nil || unused == "" {
				t.Fatalf("first binding: %q %v", unused, err)
			}
			if err := first.Stop(t.Context(), h); err != nil {
				t.Fatal(err)
			}
			second := start()
			replacement, err := second.EnsureSession(t.Context(), h, key)
			if err != nil || replacement == "" || replacement == unused {
				t.Fatalf("replacement: %q %v", replacement, err)
			}
			if _, err := second.Prompt(t.Context(), h, PromptRequest{SessionID: replacement, Prompt: []PromptContentBlock{TextBlock("hello")}}); err != nil {
				t.Fatal(err)
			}
			if err := second.Stop(t.Context(), h); err != nil {
				t.Fatal(err)
			}
			third := start()
			next, err := third.EnsureEngineSession(t.Context(), h, key)
			if err != nil || next == "" || next == replacement {
				t.Fatalf("replacement for used thread = %q, %v", next, err)
			}
			req := PromptRequest{SessionID: next, Prompt: []PromptContentBlock{TextBlock("continue")}}
			if _, err := third.Prompt(t.Context(), h, req); err != nil {
				t.Fatal(err)
			}
			saved, err := readSavedThreads(os.ReadFile, spec.RuntimeDir)
			if err != nil {
				t.Fatal(err)
			}
			id := saved.SessionID
			if key != "" {
				id = saved.ConversationSessions[key]
			}
			if id != next {
				t.Fatalf("saved binding = %q, want %q", id, next)
			}
		})
	}
}
