package codex

import (
	"bufio"
	"context"
	"csgclaw/internal/agentengine/contract"
	"csgclaw/internal/modelprovider"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"csgclaw/internal/activity"
	agentruntime "csgclaw/internal/runtime"
)

func TestAppServerManagerStartFailureIncludesRedactedStderrTail(t *testing.T) {
	const providerKey = "opaque-provider-test-value"
	if os.Getenv("CSGCLAW_TEST_START_FAILURE") == "" {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestAppServerManagerStartFailureIncludesRedactedStderrTail$")
		cmd.Env = append(os.Environ(), "CSGCLAW_TEST_START_FAILURE=1")
		stdout, err := cmd.Output()
		if err != nil {
			t.Fatalf("startup test process: %v\n%s", err, stdout)
		}
		output := string(stdout)
		if strings.Contains(output, "sk-secret") || strings.Contains(output, providerKey) {
			t.Fatal("worker startup diagnostics exposed a credential on stdout")
		}
		if !strings.Contains(output, `msg="login failed"`) || !strings.Contains(output, `msg="provider rejected [redacted]"`) {
			t.Fatal("missing redacted worker startup diagnostics on stdout")
		}
		return
	}
	withAppServerHelperCommand(t, "fail-before-handshake")
	dir := t.TempDir()
	manager := newAppServerManager(testAppServerManagerDeps())
	spec := testAppServerSessionSpec(dir)
	spec.Profile.APIKey = providerKey

	_, err := manager.Start(context.Background(), spec)
	if err == nil {
		t.Fatal("Start() error = nil, want startup error")
	}
	if !strings.Contains(err.Error(), "stderr tail") || !strings.Contains(err.Error(), "login failed") {
		t.Fatalf("Start() error = %q, want stderr tail", err.Error())
	}
	if strings.Contains(err.Error(), "sk-secret") || strings.Contains(err.Error(), providerKey) {
		t.Fatalf("Start() error leaked API key: %q", err.Error())
	}
}

func TestRestartPreservesThreadOnPermissionError(t *testing.T) {
	withAppServerHelperCommand(t, "resume-inaccessible")
	spec := testAppServerSessionSpec(t.TempDir())
	path := filepath.Join(spec.RuntimeDir, sessionFileName)
	legacy := []byte(`{"session_id":"old-thread"}`)
	if err := os.WriteFile(path, legacy, 0o600); err != nil {
		t.Fatal(err)
	}
	manager := newAppServerManager(testAppServerManagerDeps())
	h := SessionHandle{RuntimeID: spec.RuntimeID}
	if _, err := manager.Start(t.Context(), spec); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = manager.Stop(context.Background(), h) })
	if _, err := manager.Prompt(t.Context(), h, PromptRequest{Prompt: []PromptContentBlock{TextBlock("hello")}}); err == nil || !strings.Contains(err.Error(), "old-thread") {
		t.Fatalf("Prompt() error = %v, want failed restore of old-thread", err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != string(legacy) {
		t.Fatalf("saved session = %s, %v", data, err)
	}
	log, err := os.ReadFile(spec.StderrPath)
	if err != nil || strings.Contains(string(log), "method=thread/start") {
		t.Fatalf("unexpected replacement request: %s, %v", log, err)
	}
	if id, err := manager.EnsureSession(t.Context(), h, "unrelated-room"); err != nil || id == "" {
		t.Fatalf("new room after failed default restore = %q, %v", id, err)
	}
}

func TestAppServerManagerEnsureSessionCreatesConversationThread(t *testing.T) {
	withAppServerHelperCommand(t, "conversation-thread")
	dir := t.TempDir()
	spec := testAppServerSessionSpec(dir)
	var persisted []map[string]string
	deps := testAppServerManagerDeps()
	deps.SaveSessionMetadata = func(_ string, meta sessionMetadata) error {
		persisted = append(persisted, cloneConversationSessions(meta.ConversationSessions))
		return nil
	}
	manager := newAppServerManager(deps)
	session, err := manager.Start(context.Background(), spec)
	if err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	t.Cleanup(func() { _ = manager.Stop(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}) })

	mainThread, err := manager.EnsureSession(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}, "")
	if err != nil {
		t.Fatalf("EnsureSession(main) error = %v", err)
	}
	if mainThread == "" || session.SessionID != "" {
		t.Fatalf("idle default = %q, first resolved default = %q", session.SessionID, mainThread)
	}

	thread, err := manager.EnsureSession(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}, "room-1")
	if err != nil {
		t.Fatalf("EnsureSession(conversation) error = %v", err)
	}
	if thread != "conversation-thread-2" {
		t.Fatalf("conversation thread = %q, want conversation-thread-2", thread)
	}
	again, err := manager.EnsureSession(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}, "room-1")
	if err != nil {
		t.Fatalf("EnsureSession(conversation again) error = %v", err)
	}
	if again != thread {
		t.Fatalf("conversation thread after cache = %q, want %q", again, thread)
	}

	if err := manager.ResetConversationHistory(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}, "room-1"); err != nil {
		t.Fatalf("ResetConversationHistory() error = %v", err)
	}
	threadAfterReset, err := manager.EnsureSession(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}, "room-1")
	if err != nil {
		t.Fatalf("EnsureSession(after reset) error = %v", err)
	}
	if threadAfterReset == thread {
		t.Fatalf("conversation thread after reset = %q, want a new thread", threadAfterReset)
	}
	if len(persisted) != 4 || len(persisted[0]) != 0 {
		t.Fatalf("persisted conversation snapshots = %#v, want default/create/reset/recreate", persisted)
	}
	if got := persisted[1]["room-1"]; got != thread {
		t.Fatalf("first persisted room thread = %q, want %q", got, thread)
	}
	if len(persisted[2]) != 0 {
		t.Fatalf("reset persisted conversations = %#v, want empty", persisted[2])
	}
	if got := persisted[3]["room-1"]; got != threadAfterReset {
		t.Fatalf("recreated persisted room thread = %q, want %q", got, threadAfterReset)
	}
}

func TestAppServerManagerEnsureEngineSessionReplacesLoadedLegacyThread(t *testing.T) {
	withAppServerHelperCommand(t, "conversation-thread")
	spec := testAppServerSessionSpec(t.TempDir())
	var persistedFilePublishing map[string]bool
	deps := testAppServerManagerDeps()
	deps.SaveSessionMetadata = func(_ string, meta sessionMetadata) error {
		persistedFilePublishing = cloneFilePublishingConversations(meta.FilePublishingConversations)
		return nil
	}
	manager := newAppServerManager(deps)
	if _, err := manager.Start(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = manager.Stop(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}) })

	legacyThread, err := manager.EnsureSession(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}, "room-1")
	if err != nil {
		t.Fatalf("EnsureSession() error = %v", err)
	}
	engineThread, err := manager.EnsureEngineSession(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}, "room-1")
	if err != nil {
		t.Fatalf("EnsureEngineSession() error = %v", err)
	}
	if engineThread == legacyThread {
		t.Fatalf("EnsureEngineSession() reused legacy thread %q without the publish-file tool", engineThread)
	}
	if !persistedFilePublishing["room-1"] {
		t.Fatalf("persisted file-publishing capabilities = %#v, want room-1", persistedFilePublishing)
	}
	live := manager.liveSession(spec.RuntimeID)
	live.mu.Lock()
	filePublishing := live.filePublishingThreads[engineThread]
	live.mu.Unlock()
	if !filePublishing {
		t.Fatalf("replacement Engine thread %q was not marked file-capable", engineThread)
	}
}

func TestAppServerManagerRestoresConversationThreadMapping(t *testing.T) {
	withAppServerHelperCommand(t, "resume-success")
	dir := t.TempDir()
	spec := testAppServerSessionSpec(dir)
	spec.ConversationSessions = map[string]string{"room-1": "persisted-room-thread"}
	manager := newAppServerManager(testAppServerManagerDeps())
	if _, err := manager.Start(context.Background(), spec); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	t.Cleanup(func() { _ = manager.Stop(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}) })

	thread, err := manager.EnsureSession(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}, "room-1")
	if err != nil {
		t.Fatalf("EnsureSession() error = %v", err)
	}
	if got, want := thread, "persisted-room-thread"; got != want {
		t.Fatalf("EnsureSession() = %q, want restored %q", got, want)
	}
	resp, err := manager.Prompt(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}, PromptRequest{
		SessionID: thread,
		Prompt:    []PromptContentBlock{TextBlock("continue")},
	})
	if err != nil {
		t.Fatalf("Prompt(restored conversation) error = %v", err)
	}
	if resp.StopReason != StopReasonEndTurn {
		t.Fatalf("Prompt(restored conversation) stop reason = %q, want %q", resp.StopReason, StopReasonEndTurn)
	}
}

func TestAppServerManagerRestoresColdEngineConversationFileDelivery(t *testing.T) {
	withAppServerHelperCommand(t, "resume-success")
	spec := testAppServerSessionSpec(t.TempDir())
	spec.ConversationSessions = map[string]string{"conversation-1": "cold-thread"}
	spec.FilePublishingConversations = map[string]bool{"conversation-1": true}
	var persisted map[string]string
	var persistedFilePublishing map[string]bool
	sink := newFilePublicationTestSink(t, spec.WorkspaceDir, "generated-file.txt")
	deps := testAppServerManagerDepsWithSink(sink)
	deps.SaveSessionMetadata = func(_ string, meta sessionMetadata) error {
		persisted = cloneConversationSessions(meta.ConversationSessions)
		persistedFilePublishing = cloneFilePublishingConversations(meta.FilePublishingConversations)
		return nil
	}
	manager := newAppServerManager(deps)
	if _, err := manager.Start(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = manager.Stop(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}) })
	threadID, err := manager.EnsureEngineSession(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}, "conversation-1")
	if err != nil {
		t.Fatalf("cold EnsureEngineSession error=%v", err)
	}
	if threadID != "cold-thread" || persisted["conversation-1"] != threadID {
		t.Fatalf("resumed Engine thread=%q persisted=%v", threadID, persisted)
	}
	if !persistedFilePublishing["conversation-1"] {
		t.Fatalf("persisted file-publishing capabilities = %#v, want conversation-1", persistedFilePublishing)
	}
	if got, ok, err := manager.ExistingEngineSession(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}, "conversation-1"); err != nil || !ok || got != threadID {
		t.Fatalf("loaded ExistingEngineSession=%q ok=%v err=%v", got, ok, err)
	}
	live := manager.liveSession(spec.RuntimeID)
	live.mu.Lock()
	filePublishing := live.filePublishingThreads[threadID]
	live.mu.Unlock()
	if !filePublishing {
		t.Fatal("cold resumed Engine thread was not marked file-capable")
	}
	activateFilePublicationTestTurn(t, live, threadID, "turn-cold-file")
	response, err := manager.handleAppServerServerRequest(spec.RuntimeID, live, appServerServerRequest{
		Method: "item/tool/call",
		Params: mustJSONRaw(t, map[string]any{
			"threadId": threadID,
			"turnId":   "turn-cold-file",
			"callId":   "call-cold-file",
			"tool":     appServerPublishFileToolName,
			"arguments": map[string]any{
				"path": "generated-file.txt", "mimeType": "text/plain",
			},
		}),
	})
	if err != nil {
		t.Fatalf("cold resumed file tool error = %v", err)
	}
	result, _ := response.(map[string]any)
	if result["success"] != true {
		t.Fatalf("cold resumed file tool response = %#v", response)
	}
	events := withoutContextUsage(sink.snapshot())
	if len(events) != 1 || events[0].Kind != activity.RuntimeEventFileOutput || events[0].SessionID != threadID {
		t.Fatalf("cold resumed file events = %#v", events)
	}
}

func TestAppServerManagerReplacesEmptyColdConversationWithoutFilePublishingProvenance(t *testing.T) {
	withAppServerHelperCommand(t, "room-configuration")
	spec := testAppServerSessionSpec(t.TempDir())
	path := filepath.Join(spec.RuntimeDir, sessionFileName)
	if err := os.WriteFile(path, []byte(`{"session_id":"unused-default","conversation_sessions":{"conversation-1":"legacy-thread","active":"keep"},"empty_threads":{"legacy-thread":true,"unused-default":true}}`), 0600); err != nil {
		t.Fatal(err)
	}
	saved, err := readSavedThreads(os.ReadFile, spec.RuntimeDir)
	if err != nil || saved.SessionID != "unused-default" || saved.ConversationSessions["active"] != "keep" || saved.ConversationSessions["conversation-1"] != "legacy-thread" {
		t.Fatalf("migrated bindings = %+v, %v", saved, err)
	}
	spec.ConversationSessions = saved.ConversationSessions
	manager := newAppServerManager(testAppServerManagerDeps())
	if _, err := manager.Start(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = manager.Stop(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}) })

	threadID, err := manager.EnsureEngineSession(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}, "conversation-1")
	if err != nil {
		t.Fatalf("EnsureEngineSession() error = %v", err)
	}
	if threadID == "legacy-thread" {
		t.Fatalf("EnsureEngineSession() reused persisted thread %q without capability provenance", threadID)
	}
}

func TestAppServerManagerSerializesConversationPersistence(t *testing.T) {
	withAppServerHelperCommand(t, "conversation-thread")
	dir := t.TempDir()
	spec := testAppServerSessionSpec(dir)
	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	deps := testAppServerManagerDeps()
	deps.SaveSessionMetadata = func(_ string, meta sessionMetadata) error {
		entered <- struct{}{}
		<-release
		return nil
	}
	manager := newAppServerManager(deps)
	if _, err := manager.Start(context.Background(), spec); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	t.Cleanup(func() { _ = manager.Stop(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}) })

	errCh := make(chan error, 2)
	go func() {
		_, err := manager.EnsureSession(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}, "room-1")
		errCh <- err
	}()
	<-entered
	go func() {
		_, err := manager.EnsureSession(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}, "room-2")
		errCh <- err
	}()
	select {
	case <-entered:
		t.Fatal("conversation persistence callbacks overlapped")
	case <-time.After(50 * time.Millisecond):
	}
	release <- struct{}{}
	<-entered
	release <- struct{}{}
	for range 2 {
		if err := <-errCh; err != nil {
			t.Fatalf("EnsureSession() error = %v", err)
		}
	}
}

func TestAppServerManagerEnsureSessionHandlesThreadNotificationBeforeResponse(t *testing.T) {
	withAppServerHelperCommand(t, "conversation-thread-notification-before-result")
	dir := t.TempDir()
	spec := testAppServerSessionSpec(dir)
	manager := newAppServerManager(testAppServerManagerDeps())
	if _, err := manager.Start(context.Background(), spec); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	t.Cleanup(func() { _ = manager.Stop(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}) })

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	thread, err := manager.EnsureSession(ctx, SessionHandle{RuntimeID: spec.RuntimeID}, "room-1")
	if err != nil {
		t.Fatalf("EnsureSession(conversation) error = %v", err)
	}
	if thread != "conversation-thread-1" {
		t.Fatalf("conversation thread = %q, want conversation-thread-1", thread)
	}
}

func TestAppServerManagerStopClosesPendingRequests(t *testing.T) {
	withAppServerHelperCommand(t, "pending")
	dir := t.TempDir()
	spec := testAppServerSessionSpec(dir)
	manager := newAppServerManager(testAppServerManagerDeps())
	if _, err := manager.Start(context.Background(), spec); err != nil {
		t.Fatalf("Start() error = %v", err)
	}

	manager.mu.RLock()
	live := manager.sessions[spec.RuntimeID]
	manager.mu.RUnlock()
	if live == nil || live.appClient == nil {
		t.Fatal("live app-server client is nil")
	}

	errCh := make(chan error, 1)
	go func() {
		_, err := live.appClient.request(context.Background(), "turn/start", map[string]any{"threadId": "main-thread", "input": "hi"})
		errCh <- err
	}()

	waitForAppServerPending(t, live.appClient, 1)
	if err := manager.Stop(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}); err != nil {
		t.Fatalf("Stop() error = %v", err)
	}

	err := <-errCh
	if err == nil || !strings.Contains(err.Error(), "stopping") {
		t.Fatalf("pending request error = %v, want stopping", err)
	}
	if got := appServerPendingLen(live.appClient); got != 0 {
		t.Fatalf("pending len = %d, want 0", got)
	}
}

func TestAppServerManagerStaleExitDoesNotDetachReplacement(t *testing.T) {
	manager := newAppServerManager(testAppServerManagerDeps())
	stale := &liveSession{}
	replacement := &liveSession{}
	manager.sessions["runtime-1"] = replacement

	if manager.detachSession("runtime-1", stale) {
		t.Fatal("detachSession() = true for stale session, want false")
	}
	if got := manager.sessions["runtime-1"]; got != replacement {
		t.Fatalf("sessions[runtime-1] = %p, want replacement %p", got, replacement)
	}
	if !manager.detachSession("runtime-1", replacement) {
		t.Fatal("detachSession() = false for current session, want true")
	}
	if _, ok := manager.sessions["runtime-1"]; ok {
		t.Fatal("current session still registered after detach")
	}
}

func TestAppServerManagerCloseStopsAllSessions(t *testing.T) {
	withAppServerHelperCommand(t, "pending")
	manager := newAppServerManager(testAppServerManagerDeps())
	var pids []int
	for _, runtimeID := range []string{"runtime-1", "runtime-2"} {
		spec := testAppServerSessionSpec(filepath.Join(t.TempDir(), runtimeID))
		spec.RuntimeID = runtimeID
		session, err := manager.Start(context.Background(), spec)
		if err != nil {
			t.Fatalf("Start(%s) error = %v", runtimeID, err)
		}
		pids = append(pids, session.ProcessID)
	}

	if err := manager.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	manager.mu.RLock()
	remaining := len(manager.sessions)
	manager.mu.RUnlock()
	if remaining != 0 {
		t.Fatalf("live sessions after Close() = %d, want 0", remaining)
	}
	for _, pid := range pids {
		if processAlive(pid) {
			t.Fatalf("codex app-server process %d is still alive after Close()", pid)
		}
	}
}

func TestAppServerManagerPromptCompletesTurn(t *testing.T) {
	withAppServerHelperCommand(t, "prompt-complete")
	dir := t.TempDir()
	spec := testAppServerSessionSpec(dir)
	sink := &recordingSink{}
	manager := newAppServerManager(testAppServerManagerDepsWithSink(sink))
	session, err := manager.Start(context.Background(), spec)
	if err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	t.Cleanup(func() { _ = manager.Stop(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}) })

	resp, err := manager.Prompt(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}, PromptRequest{
		SessionID: session.SessionID,
		Prompt:    []PromptContentBlock{TextBlock("hello codex")},
	})
	if err != nil {
		t.Fatalf("Prompt() error = %v", err)
	}
	if resp.StopReason != StopReasonEndTurn {
		t.Fatalf("StopReason = %q, want %q", resp.StopReason, StopReasonEndTurn)
	}

	waitForRuntime(t, func() bool { return len(sink.snapshot()) >= 2 })
	events := withoutContextUsage(sink.snapshot())
	if len(events) != 2 ||
		events[0].Kind != SessionEventTextDelta ||
		events[1].Kind != SessionEventPromptCompleted ||
		events[1].SessionID != "main-thread" {
		t.Fatalf("events = %#v, want text delta then prompt completed event", events)
	}
}

func TestAppServerManagerCheckpointsMemoryWithoutPublishingMaintenanceOutput(t *testing.T) {
	withAppServerHelperCommand(t, "memory-checkpoint")
	originalIdle := appServerMemoryCheckpointIdleTime
	originalTimeout := appServerMemoryMaintenanceTimeout
	originalDedup := appServerMemoryMaintenanceDedup
	originalCleanup := appServerMemoryCheckpointCleanup
	appServerMemoryCheckpointIdleTime = 20 * time.Millisecond
	appServerMemoryMaintenanceTimeout = 2 * time.Second
	appServerMemoryMaintenanceDedup = time.Second
	appServerMemoryCheckpointCleanup = 20 * time.Millisecond
	t.Cleanup(func() {
		appServerMemoryCheckpointIdleTime = originalIdle
		appServerMemoryMaintenanceTimeout = originalTimeout
		appServerMemoryMaintenanceDedup = originalDedup
		appServerMemoryCheckpointCleanup = originalCleanup
	})
	deleteMarker := filepath.Join(t.TempDir(), "checkpoint-deleted")
	t.Setenv("CSGCLAW_MEMORY_CHECKPOINT_DELETE_MARKER", deleteMarker)

	sink := &recordingSink{}
	manager := newAppServerManager(testAppServerManagerDepsWithSink(sink))
	spec := testAppServerSessionSpec(t.TempDir())
	spec.MemoryEnabled = true
	if _, err := manager.Start(context.Background(), spec); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	t.Cleanup(func() { _ = manager.Stop(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}) })

	roomThread, err := manager.EnsureEngineSession(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}, "room-1")
	if err != nil {
		t.Fatalf("EnsureEngineSession() error = %v", err)
	}
	if roomThread != "room-thread" {
		t.Fatalf("room thread = %q, want room-thread", roomThread)
	}
	if _, err := manager.Prompt(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}, PromptRequest{
		SessionID: roomThread,
		Prompt:    []PromptContentBlock{TextBlock("remember my preference")},
	}); err != nil {
		t.Fatalf("Prompt() error = %v", err)
	}

	live := manager.liveSession(spec.RuntimeID)
	waitForRuntime(t, func() bool {
		live.memoryCheckpointMu.Lock()
		defer live.memoryCheckpointMu.Unlock()
		return !live.memoryLastMaintenance.IsZero() && live.memoryMaintenanceID == ""
	})
	waitForRuntime(t, func() bool {
		_, err := os.Stat(deleteMarker)
		return err == nil
	})
	if _, err := manager.Prompt(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}, PromptRequest{
		SessionID: roomThread,
		Prompt:    []PromptContentBlock{TextBlock("second preference")},
	}); err != nil {
		t.Fatalf("second Prompt() error = %v", err)
	}
	for _, event := range sink.snapshot() {
		if event.SessionID == "main-thread" {
			t.Fatalf("hidden maintenance event leaked to runtime sink: %#v", event)
		}
	}
}

func TestAppServerManagerKeepsThreadBusyWhileMemoryForkIsInFlight(t *testing.T) {
	withAppServerHelperCommand(t, "memory-checkpoint")
	forkEntered := filepath.Join(t.TempDir(), "fork-entered")
	forkRelease := filepath.Join(t.TempDir(), "fork-release")
	t.Setenv("CSGCLAW_MEMORY_CHECKPOINT_FORK_ENTERED", forkEntered)
	t.Setenv("CSGCLAW_MEMORY_CHECKPOINT_FORK_RELEASE", forkRelease)

	manager := newAppServerManager(testAppServerManagerDeps())
	spec := testAppServerSessionSpec(t.TempDir())
	spec.MemoryEnabled = true
	if _, err := manager.Start(context.Background(), spec); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	t.Cleanup(func() { _ = manager.Stop(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}) })
	roomThread, err := manager.EnsureEngineSession(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}, "room-1")
	if err != nil {
		t.Fatalf("EnsureEngineSession() error = %v", err)
	}

	firstDone := make(chan error, 1)
	go func() {
		_, err := manager.Prompt(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}, PromptRequest{
			SessionID: roomThread,
			Prompt:    []PromptContentBlock{TextBlock("remember my preference")},
		})
		firstDone <- err
	}()
	waitForRuntime(t, func() bool {
		_, err := os.Stat(forkEntered)
		return err == nil
	})
	_, secondErr := manager.Prompt(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}, PromptRequest{
		SessionID: roomThread,
		Prompt:    []PromptContentBlock{TextBlock("second preference")},
	})
	if secondErr == nil || !strings.Contains(secondErr.Error(), "turn already in progress") {
		t.Fatalf("second Prompt() error = %v, want in-progress rejection while fork is blocked", secondErr)
	}
	if err := os.WriteFile(forkRelease, []byte("release"), 0o600); err != nil {
		t.Fatalf("release blocked fork: %v", err)
	}
	if err := <-firstDone; err != nil {
		t.Fatalf("first Prompt() error = %v", err)
	}
}

func TestAppServerManagerThrottlesFailedMemoryForks(t *testing.T) {
	withAppServerHelperCommand(t, "memory-checkpoint")
	t.Setenv("CSGCLAW_MEMORY_CHECKPOINT_FORK_ERROR", "1")
	manager := newAppServerManager(testAppServerManagerDeps())
	spec := testAppServerSessionSpec(t.TempDir())
	spec.MemoryEnabled = true
	if _, err := manager.Start(context.Background(), spec); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	t.Cleanup(func() { _ = manager.Stop(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}) })
	roomThread, err := manager.EnsureEngineSession(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}, "room-1")
	if err != nil {
		t.Fatalf("EnsureEngineSession() error = %v", err)
	}
	for _, prompt := range []string{"remember my preference", "second preference"} {
		if _, err := manager.Prompt(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}, PromptRequest{
			SessionID: roomThread,
			Prompt:    []PromptContentBlock{TextBlock(prompt)},
		}); err != nil {
			t.Fatalf("Prompt(%q) error = %v", prompt, err)
		}
	}
}

func TestAppServerManagerPublishFileDynamicToolEndToEnd(t *testing.T) {
	withAppServerHelperCommand(t, "prompt-publish-file")
	dir := t.TempDir()
	spec := testAppServerSessionSpec(dir)
	sink := newFilePublicationTestSink(t, spec.WorkspaceDir, "reports/result.pdf")
	manager := newAppServerManager(testAppServerManagerDepsWithSink(sink))
	_, err := manager.Start(context.Background(), spec)
	if err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	t.Cleanup(func() { _ = manager.Stop(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}) })
	engineThread, err := manager.EnsureEngineSession(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}, "engine-files")
	if err != nil {
		t.Fatalf("EnsureEngineSession() error = %v", err)
	}

	resp, err := manager.Prompt(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}, PromptRequest{
		SessionID: engineThread,
		Prompt:    []PromptContentBlock{TextBlock("publish the report")},
	})
	if err != nil {
		t.Fatalf("Prompt() error = %v", err)
	}
	if resp.StopReason != StopReasonEndTurn {
		t.Fatalf("StopReason = %q, want %q", resp.StopReason, StopReasonEndTurn)
	}

	waitForRuntime(t, func() bool { return len(sink.snapshot()) >= 3 })
	events := withoutContextUsage(sink.snapshot())
	if len(events) != 3 || events[0].Kind != SessionEventFileOutput || events[1].Kind != SessionEventTextDelta || events[2].Kind != SessionEventPromptCompleted {
		t.Fatalf("events = %#v, want file output, text, and prompt completion", events)
	}
	file, ok := events[0].Payload.(activity.RuntimeFile)
	if !ok || file.Path != filepath.Join("reports", "result.pdf") || file.Name != "result.pdf" || file.MIMEType != "application/pdf" {
		t.Fatalf("file output = %#v", events[0])
	}
}

func TestAppServerManagerVideoConfirmationContinuesAppServerTurn(t *testing.T) {
	withAppServerHelperCommand(t, "prompt-video-confirm")
	spec := testAppServerSessionSpec(t.TempDir())
	sink := &recordingSink{}
	broker := NewUserInputBroker(sink)
	deps := testAppServerManagerDepsWithSink(sink)
	deps.UserInput = broker
	manager := newAppServerManager(deps)
	if _, err := manager.Start(context.Background(), spec); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	t.Cleanup(func() { _ = manager.Stop(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}) })
	thread, err := manager.EnsureEngineSession(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}, "engine-video")
	if err != nil {
		t.Fatalf("EnsureEngineSession() error = %v", err)
	}
	generated := 0
	ctx := contract.WithVideoGenerationHandler(context.Background(), func(_ context.Context, id, prompt string, options modelprovider.VideoGenerationOptions, references ...int) error {
		generated++
		if id != "call-video" || prompt != "kitten in a bath" || options.Seconds != 6 || !options.ParametersConfirmed || len(references) != 0 {
			t.Fatalf("video request = id:%q prompt:%q options:%+v refs:%v", id, prompt, options, references)
		}
		return nil
	})
	promptResult := make(chan struct {
		response PromptResponse
		err      error
	}, 1)
	go func() {
		response, err := manager.Prompt(ctx, SessionHandle{RuntimeID: spec.RuntimeID}, PromptRequest{SessionID: thread, Prompt: []PromptContentBlock{TextBlock("create a video")}})
		promptResult <- struct {
			response PromptResponse
			err      error
		}{response, err}
	}()
	requestID := waitForUserInputRequest(t, sink)
	if _, err := respondUserInputForTest(broker, context.Background(), activity.UserInputResponseRequest{Channel: "csgclaw", ActivityID: requestID, RoomID: "room-1", ResponderID: "u-admin", Response: activity.RequestUserInputResponse{Answers: map[string]activity.RequestUserInputAnswer{mediaGenerationConfirmationQuestionID: {Answers: []string{mediaGenerationConfirmationTextFor("en", "video").confirm}}}}}); err != nil {
		t.Fatalf("confirm video: %v", err)
	}
	select {
	case result := <-promptResult:
		if result.err != nil || result.response.StopReason != StopReasonEndTurn {
			t.Fatalf("Prompt() = %+v, %v", result.response, result.err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("prompt did not resume after video confirmation")
	}
	if generated != 1 {
		t.Fatalf("generated = %d, want one", generated)
	}
	waitForRuntime(t, func() bool {
		for _, event := range sink.snapshot() {
			if event.Kind == SessionEventTextDelta && event.Text == "video submitted" {
				return true
			}
		}
		return false
	})
}

func TestAppServerManagerVideoRevisionThenConfirmationContinuesAppServerTurn(t *testing.T) {
	withAppServerHelperCommand(t, "prompt-video-revise-confirm")
	spec := testAppServerSessionSpec(t.TempDir())
	sink := &recordingSink{}
	broker := NewUserInputBroker(sink)
	deps := testAppServerManagerDepsWithSink(sink)
	deps.UserInput = broker
	manager := newAppServerManager(deps)
	if _, err := manager.Start(context.Background(), spec); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	t.Cleanup(func() { _ = manager.Stop(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}) })
	thread, err := manager.EnsureEngineSession(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}, "engine-video-revision")
	if err != nil {
		t.Fatalf("EnsureEngineSession() error = %v", err)
	}
	generated := 0
	ctx := contract.WithVideoGenerationHandler(context.Background(), func(_ context.Context, _ string, prompt string, _ modelprovider.VideoGenerationOptions, _ ...int) error {
		generated++
		if prompt != "golden retriever in a bath" {
			t.Fatalf("revised video prompt = %q", prompt)
		}
		return nil
	})
	promptResult := make(chan error, 1)
	go func() {
		_, err := manager.Prompt(ctx, SessionHandle{RuntimeID: spec.RuntimeID}, PromptRequest{SessionID: thread, Prompt: []PromptContentBlock{TextBlock("create a video")}})
		promptResult <- err
	}()
	firstRequestID := waitForUserInputRequest(t, sink)
	if _, err := respondUserInputForTest(broker, context.Background(), activity.UserInputResponseRequest{Channel: "csgclaw", ActivityID: firstRequestID, RoomID: "room-1", ResponderID: "u-admin", Response: activity.RequestUserInputResponse{Answers: map[string]activity.RequestUserInputAnswer{mediaGenerationConfirmationQuestionID: {Answers: []string{"user_note: 改成金毛犬"}}}}}); err != nil {
		t.Fatalf("submit revision: %v", err)
	}
	var secondRequestID string
	waitForRuntime(t, func() bool {
		for _, event := range sink.snapshot() {
			if event.Kind != activity.RuntimeEventUserInputRequest || event.UserInputID == "" || event.UserInputID == firstRequestID {
				continue
			}
			snapshot, ok := broker.Get(event.UserInputID)
			if ok && snapshot.Status == activity.UserInputStatusPending {
				secondRequestID = event.UserInputID
				return true
			}
		}
		return false
	})
	if _, err := respondUserInputForTest(broker, context.Background(), activity.UserInputResponseRequest{Channel: "csgclaw", ActivityID: secondRequestID, RoomID: "room-1", ResponderID: "u-admin", Response: activity.RequestUserInputResponse{Answers: map[string]activity.RequestUserInputAnswer{mediaGenerationConfirmationQuestionID: {Answers: []string{mediaGenerationConfirmationTextFor("en", "video").confirm}}}}}); err != nil {
		t.Fatalf("confirm revised video: %v", err)
	}
	select {
	case err := <-promptResult:
		if err != nil {
			t.Fatalf("Prompt() error = %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("prompt did not resume after confirming revised video")
	}
	if generated != 1 {
		t.Fatalf("generated = %d, want one", generated)
	}
}

func TestAppServerManagerQuestionRoundTripForManagerAndWorker(t *testing.T) {
	for _, tc := range []struct {
		name      string
		runtimeID string
		agentID   string
		agentName string
	}{
		{name: "manager", runtimeID: "runtime-manager", agentID: "manager", agentName: "manager"},
		{name: "worker", runtimeID: "runtime-worker", agentID: "worker-1", agentName: "alice"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withAppServerHelperCommand(t, "prompt-user-input-complete")
			dir := t.TempDir()
			spec := testAppServerSessionSpec(dir)
			spec.RuntimeID = tc.runtimeID
			spec.AgentID = tc.agentID
			spec.AgentName = tc.agentName
			sink := &recordingSink{}
			broker := NewUserInputBroker(sink)
			deps := testAppServerManagerDepsWithSink(sink)
			deps.UserInput = broker
			manager := newAppServerManager(deps)
			session, err := manager.Start(context.Background(), spec)
			if err != nil {
				t.Fatalf("Start() error = %v", err)
			}
			t.Cleanup(func() { _ = manager.Stop(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}) })

			promptResult := make(chan error, 1)
			go func() {
				_, err := manager.Prompt(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}, PromptRequest{
					SessionID: session.SessionID,
					Prompt:    []PromptContentBlock{TextBlock("ask me")},
				})
				promptResult <- err
			}()

			requestID := waitForUserInputRequest(t, sink)
			var requestEvent activity.RuntimeEvent
			for _, event := range sink.snapshot() {
				if event.Kind == activity.RuntimeEventUserInputRequest && event.UserInputID == requestID {
					requestEvent = event
					break
				}
			}
			if requestEvent.RuntimeID != tc.runtimeID || requestEvent.SessionID != "main-thread" || requestEvent.TurnID != "turn-question" || requestEvent.ToolCallID != "item-question" {
				t.Fatalf("question execution linkage = %+v", requestEvent)
			}
			request, ok := broker.Get(requestID)
			if !ok || len(request.Questions) != 1 || request.Questions[0].ID != "color" {
				t.Fatalf("request snapshot = %+v", request)
			}
			if _, err := respondUserInputForTest(broker, context.Background(), activity.UserInputResponseRequest{
				Channel: "csgclaw", ActivityID: requestID, RoomID: "room-1", ResponderID: "u-admin",
				Response: activity.RequestUserInputResponse{Answers: map[string]activity.RequestUserInputAnswer{
					"color": {Answers: []string{"Green", "user_note: deep shade"}},
				}},
			}); err != nil {
				t.Fatalf("Respond() error = %v", err)
			}
			select {
			case err := <-promptResult:
				if err != nil {
					t.Fatalf("Prompt() error = %v", err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("prompt did not continue after answer")
			}
			waitForRuntime(t, func() bool {
				var continued, completed bool
				for _, event := range sink.snapshot() {
					continued = continued || event.Kind == SessionEventTextDelta && event.Text == "continued with Green"
					completed = completed || event.Kind == SessionEventPromptCompleted
				}
				return continued && completed
			})
		})
	}
}

func TestAppServerManagerKeepsTurnOpenWhileWaitingForUser(t *testing.T) {
	withAppServerHelperCommand(t, "prompt-user-input-complete")

	spec := testAppServerSessionSpec(t.TempDir())
	sink := &recordingSink{}
	broker := NewUserInputBroker(sink)
	deps := testAppServerManagerDepsWithSink(sink)
	deps.UserInput = broker
	manager := newAppServerManager(deps)
	session, err := manager.Start(context.Background(), spec)
	if err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	t.Cleanup(func() { _ = manager.Stop(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}) })

	promptResult := make(chan error, 1)
	go func() {
		_, err := manager.Prompt(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}, PromptRequest{
			SessionID: session.SessionID,
			Prompt:    []PromptContentBlock{TextBlock("ask me")},
		})
		promptResult <- err
	}()
	requestID := waitForUserInputRequest(t, sink)
	time.Sleep(75 * time.Millisecond)
	select {
	case err := <-promptResult:
		t.Fatalf("prompt ended while waiting for user input: %v", err)
	default:
	}
	_, err = respondUserInputForTest(broker, context.Background(), activity.UserInputResponseRequest{
		Channel: "csgclaw", ActivityID: requestID, RoomID: "room-1", ResponderID: "u-admin",
		Response: activity.RequestUserInputResponse{Answers: map[string]activity.RequestUserInputAnswer{
			"color": {Answers: []string{"Green", "user_note: deep shade"}},
		}},
	})
	if err != nil {
		t.Fatalf("Respond() error = %v", err)
	}
	select {
	case err := <-promptResult:
		if err != nil {
			t.Fatalf("Prompt() error after answer = %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("prompt did not finish after answer")
	}
}

func TestAppServerManagerKeepsTurnOpenWhenAgentMessagePrecedesQuestion(t *testing.T) {
	withAppServerHelperCommand(t, "prompt-agent-message-before-user-input")
	dir := t.TempDir()
	spec := testAppServerSessionSpec(dir)
	sink := &recordingSink{}
	broker := NewUserInputBroker(sink)
	deps := testAppServerManagerDepsWithSink(sink)
	deps.UserInput = broker
	manager := newAppServerManager(deps)
	session, err := manager.Start(context.Background(), spec)
	if err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	t.Cleanup(func() { _ = manager.Stop(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}) })

	promptResult := make(chan error, 1)
	go func() {
		_, err := manager.Prompt(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}, PromptRequest{
			SessionID: session.SessionID,
			Prompt:    []PromptContentBlock{TextBlock("report then ask me")},
		})
		promptResult <- err
	}()

	requestID := waitForUserInputRequest(t, sink)
	select {
	case err := <-promptResult:
		t.Fatalf("prompt ended before the user-input request was answered: %v", err)
	default:
	}
	if _, err := respondUserInputForTest(broker, context.Background(), activity.UserInputResponseRequest{
		Channel: "csgclaw", ActivityID: requestID, RoomID: "room-1", ResponderID: "u-admin",
		Response: activity.RequestUserInputResponse{Answers: map[string]activity.RequestUserInputAnswer{
			"next": {Answers: []string{"Continue"}},
		}},
	}); err != nil {
		t.Fatalf("Respond() error = %v", err)
	}
	select {
	case err := <-promptResult:
		if err != nil {
			t.Fatalf("Prompt() error after answer = %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("prompt did not continue after answer")
	}
}

func TestAppServerManagerPromptReplaysLegacyRolloutResponseItems(t *testing.T) {
	withAppServerHelperCommand(t, "prompt-legacy-rollout-complete")
	dir := t.TempDir()
	spec := testAppServerSessionSpec(dir)
	sink := &recordingSink{}
	manager := newAppServerManager(testAppServerManagerDepsWithSink(sink))
	session, err := manager.Start(context.Background(), spec)
	if err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	t.Cleanup(func() { _ = manager.Stop(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}) })

	resp, err := manager.Prompt(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}, PromptRequest{
		SessionID: session.SessionID,
		Prompt:    []PromptContentBlock{TextBlock("put it in a file")},
	})
	if err != nil {
		t.Fatalf("Prompt() error = %v", err)
	}
	if resp.StopReason != StopReasonEndTurn {
		t.Fatalf("StopReason = %q, want %q", resp.StopReason, StopReasonEndTurn)
	}

	waitForRuntime(t, func() bool { return len(sink.snapshot()) >= 4 })
	events := withoutContextUsage(sink.snapshot())
	kinds := make([]SessionEventKind, 0, len(events))
	for _, event := range events {
		kinds = append(kinds, event.Kind)
	}
	want := []SessionEventKind{
		SessionEventTextDelta,
		SessionEventToolCallStart,
		SessionEventToolCallUpdate,
		SessionEventTextDelta,
		SessionEventPromptCompleted,
	}
	if fmt.Sprint(kinds) != fmt.Sprint(want) {
		t.Fatalf("event kinds = %#v, want %#v; events=%#v", kinds, want, events)
	}
	if events[0].Text != "checking workspace" || events[3].Text != "已经放到文件里了" {
		t.Fatalf("events = %#v, want commentary then final text", events)
	}
	if events[0].Payload.(map[string]any)["phase"] != "commentary" || events[3].Payload.(map[string]any)["phase"] != "final_answer" {
		t.Fatalf("payload phases = %#v / %#v, want commentary/final_answer", events[0].Payload, events[3].Payload)
	}
}

func TestAppServerManagerPromptHandlesLargeCommandOutput(t *testing.T) {
	withAppServerHelperCommand(t, "prompt-large-command-output")
	dir := t.TempDir()
	spec := testAppServerSessionSpec(dir)
	sink := &recordingSink{}
	manager := newAppServerManager(testAppServerManagerDepsWithSink(sink))
	session, err := manager.Start(context.Background(), spec)
	if err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	t.Cleanup(func() { _ = manager.Stop(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}) })

	resp, err := manager.Prompt(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}, PromptRequest{
		SessionID: session.SessionID,
		Prompt:    []PromptContentBlock{TextBlock("hello large output")},
	})
	if err != nil {
		t.Fatalf("Prompt() error = %v", err)
	}
	if resp.StopReason != StopReasonEndTurn {
		t.Fatalf("StopReason = %q, want %q", resp.StopReason, StopReasonEndTurn)
	}

	waitForRuntime(t, func() bool { return len(sink.snapshot()) >= 4 })
	events := withoutContextUsage(sink.snapshot())
	if len(events) < 4 {
		t.Fatalf("events len = %d, want at least 4: %#v", len(events), events)
	}
	if events[0].Kind != SessionEventToolCallStart || events[0].ToolCallID != "call-large" {
		t.Fatalf("first event = %#v, want tool start for call-large", events[0])
	}
	if events[1].Kind != SessionEventToolCallUpdate || events[1].ToolStatus != "completed" {
		t.Fatalf("second event = %#v, want completed tool update", events[1])
	}
	if events[2].Kind != SessionEventTextDelta || events[2].Text != "done" {
		t.Fatalf("third event = %#v, want agent text delta", events[2])
	}
	if events[len(events)-1].Kind != SessionEventPromptCompleted {
		t.Fatalf("last event = %#v, want prompt completed", events[len(events)-1])
	}
}

func TestAppServerManagerPromptPublishesStructuredDeltaBeforeCompletion(t *testing.T) {
	withAppServerHelperCommand(t, "prompt-command-output-delta")
	spec := testAppServerSessionSpec(t.TempDir())
	sink := &recordingSink{}
	manager := newAppServerManager(testAppServerManagerDepsWithSink(sink))
	session, err := manager.Start(context.Background(), spec)
	if err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	t.Cleanup(func() { _ = manager.Stop(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}) })

	resp, err := manager.Prompt(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}, PromptRequest{
		SessionID: session.SessionID,
		Prompt:    []PromptContentBlock{TextBlock("run structured delta")},
	})
	if err != nil {
		t.Fatalf("Prompt() error = %v", err)
	}
	if resp.StopReason != StopReasonEndTurn {
		t.Fatalf("StopReason = %q, want %q", resp.StopReason, StopReasonEndTurn)
	}

	events := withoutContextUsage(sink.snapshot())
	if len(events) <= 1 || events[1].Kind != SessionEventToolCallUpdate || events[1].ToolStatus != "running" {
		t.Fatalf("missing live output preview")
	}
	if output, _ := events[1].Payload.(map[string]any)["output"].(string); output == "" || strings.Contains(output, structuredOutputPrefix) {
		t.Fatalf("invalid live output preview: %q", output)
	}
	events = append(events[:1], events[2:]...)
	want := []SessionEventKind{
		SessionEventToolCallStart,
		SessionEventStructuredOutput,
		SessionEventToolCallUpdate,
		SessionEventPromptCompleted,
	}
	if len(events) != len(want) {
		t.Fatalf("events = %#v, want kinds %#v", events, want)
	}
	for index, kind := range want {
		if events[index].Kind != kind {
			t.Fatalf("events[%d] = %#v, want kind %s", index, events[index], kind)
		}
	}
	artifact := events[1].Payload.(activity.StructuredOutputArtifact)
	if artifact.RequestUserInput == nil || artifact.RequestUserInput.Questions[0].ID != "step_two" {
		t.Fatalf("artifact = %#v, want step_two question", artifact)
	}
	if events[1].Text != "ordinary" {
		t.Fatalf("structured fallback = %q, want cleaned ordinary stdout", events[1].Text)
	}
	if strings.Contains(events[2].ToolOutputSummary, structuredOutputPrefix) || !strings.Contains(events[2].ToolOutputSummary, "ordinary") {
		t.Fatalf("tool output summary = %q, want cleaned ordinary output", events[2].ToolOutputSummary)
	}
}

func TestConversationStructuredQuestionPolicy(t *testing.T) {
	for _, tc := range []struct {
		name, mode, modelText, wantText string
		policy                          contract.InteractionPolicy
		wantForms                       int
	}{
		{"text only command continues", "prompt-command-output-delta", "The model continued.", "The model continued.", contract.InteractionTextOnly, 0},
		{"text only assistant question", "prompt-assistant-question", "", "Choose step two.\n- Continue", contract.InteractionTextOnly, 0},
		{"text only assistant preamble and private question", "prompt-private-question", "", "I need one more detail.\n\nA private answer requires a secure question form.", contract.InteractionTextOnly, 0},
		{"opted in response", "prompt-command-output-delta", "", "", contract.InteractionUserInputOnly, 1},
		{"room", "prompt-assistant-question", "", "", contract.InteractionResolve, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withAppServerHelperCommand(t, tc.mode)
			spec := testAppServerSessionSpec(t.TempDir())
			bus := NewEventSink()
			manager := newAppServerManager(testAppServerManagerDepsWithSink(bus))
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			session, err := manager.Start(ctx, spec)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = manager.Stop(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}) })
			nativeEvents, unsubscribe := bus.SubscribeSession(spec.RuntimeID, session.SessionID)
			defer unsubscribe()
			adapter := NewConversationAdapter(spec.RuntimeID, New(Dependencies{Manager: manager, EventSink: bus}))
			done := make(chan contract.TurnResult, 1)
			forms := 0
			go func() {
				done <- adapter.Run(ctx, contract.TurnRequest{
					ID: "question-turn", Input: []contract.InputPart{{Kind: contract.InputPartText, Text: "Ask a question"}}, Interaction: tc.policy,
				}, contract.EventSinkFunc(func(_ context.Context, event contract.TurnEvent) error {
					if event.Output != nil && event.Output.Kind == contract.OutputItemRequestUserInput {
						forms++
					}
					return nil
				}))
			}()
			if tc.wantForms == 0 {
				// Let the fixture finish naturally only after the structured record reaches the runtime.
				for {
					select {
					case event := <-nativeEvents:
						if event.Kind != SessionEventStructuredOutput {
							continue
						}
					case <-ctx.Done():
						t.Fatal("runtime did not receive a question")
					}
					break
				}
				live := manager.liveSession(spec.RuntimeID)
				waiter := live.appServerTurnWaiter("main-thread")
				if waiter == nil {
					t.Fatal("question finished the turn before the model completed")
				}
				if _, err := live.appClient.request(ctx, "test/complete", map[string]any{"text": tc.modelText}); err != nil {
					t.Fatal(err)
				}
				if waiter.hasStructuredOutputBoundary() {
					t.Fatal("question triggered a turn interrupt")
				}
			}
			select {
			case result := <-done:
				if result.Status != contract.TurnSucceeded || result.Output != tc.wantText || forms != tc.wantForms {
					t.Fatalf("result = %+v, forms = %d", result, forms)
				}
			case <-ctx.Done():
				t.Fatal("turn did not complete")
			}
		})
	}
}

func TestAppServerManagerPromptCancellationReturnsConfirmedStop(t *testing.T) {
	withAppServerHelperCommand(t, "prompt-cancel-confirmed")
	spec := testAppServerSessionSpec(t.TempDir())
	manager := newAppServerManager(testAppServerManagerDeps())
	session, err := manager.Start(context.Background(), spec)
	if err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	t.Cleanup(func() { _ = manager.Stop(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}) })

	ctx, cancel := context.WithCancel(context.Background())
	type promptResult struct {
		response PromptResponse
		err      error
	}
	promptDone := make(chan promptResult, 1)
	go func() {
		response, promptErr := manager.Prompt(ctx, SessionHandle{RuntimeID: spec.RuntimeID}, PromptRequest{
			SessionID: session.SessionID,
			Prompt:    []PromptContentBlock{TextBlock("keep working")},
		})
		promptDone <- promptResult{response: response, err: promptErr}
	}()
	waitForRuntime(t, func() bool {
		live := manager.liveSession(spec.RuntimeID)
		if live == nil {
			return false
		}
		waiter := live.appServerTurnWaiter("main-thread")
		return waiter != nil && waiter.currentTurnID() == "turn-cancel"
	})
	cancel()

	select {
	case result := <-promptDone:
		if result.response.StopReason != StopReasonInterrupted || !errors.Is(result.err, context.Canceled) {
			t.Fatalf("Prompt() result = %#v, error = %v; want interrupted response with context cancellation", result.response, result.err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Prompt() did not return after confirmed runtime stop")
	}
}

func TestAppServerManagerPromptCancellationPreservesRuntimeOnWriteFailure(t *testing.T) {
	manager := newAppServerManager(testAppServerManagerDeps())
	live := &liveSession{
		spec:      SessionSpec{RuntimeID: "runtime-1"},
		done:      make(chan struct{}),
		appClient: newAppServerClient(appServerFailingWriter{}, nil),
	}
	manager.sessions[live.spec.RuntimeID] = live
	waiter := &appServerTurnWaiter{
		threadID: "thread-1",
		turnID:   "turn-1",
		ch:       make(chan appServerTurnResult, 1),
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	response, err := manager.stopCanceledAppServerTurn(ctx, live, waiter, "prompt context canceled")
	if response.StopReason != "" || err == nil || !strings.Contains(err.Error(), "worker preserved") {
		t.Fatalf("stopCanceledAppServerTurn() response = %#v, error = %v; want unconfirmed cancellation with worker preserved", response, err)
	}
	if !errors.Is(err, context.Canceled) || manager.sessions[live.spec.RuntimeID] != live {
		t.Fatalf("cancellation lost context or detached runtime: %v", err)
	}
}

func TestAppServerManagerPromptFailedTurnPublishesFailure(t *testing.T) {
	if os.Getenv("CSGCLAW_TEST_PROTOCOL_ERROR_STDOUT") == "" {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestAppServerManagerPromptFailedTurnPublishesFailure$")
		cmd.Env = append(os.Environ(), "CSGCLAW_TEST_PROTOCOL_ERROR_STDOUT=1")
		stdout, err := cmd.Output()
		if err != nil {
			t.Fatalf("failed turn test process: %v\n%s", err, stdout)
		}
		var records []string
		for line := range strings.Lines(string(stdout)) {
			if strings.HasPrefix(line, "source=worker.stderr runtime=codex ") && strings.Contains(line, "codex app-server protocol error") {
				records = append(records, line)
			}
		}
		if len(records) != 2 {
			t.Fatalf("expected retry and failure on stdout, got %q", records)
		}
		for i, fields := range [][]string{
			{"level=WARN", "method=error", "will_retry=true", "retrying connection"},
			{"level=ERROR", "method=turn/completed", "model failed", "provider unavailable", "[redacted]"},
		} {
			for _, field := range append(fields, "thread_id=main-thread", "turn_id=turn-failed") {
				if !strings.Contains(records[i], field) {
					t.Fatalf("stdout record missing %q: %s", field, records[i])
				}
			}
		}
		if strings.Contains(string(stdout), "private-example") {
			t.Fatal("stdout exposed a credential from the protocol error")
		}
		return
	}
	withAppServerHelperCommand(t, "prompt-failed")
	dir := t.TempDir()
	spec := testAppServerSessionSpec(dir)
	sink := &recordingSink{}
	manager := newAppServerManager(testAppServerManagerDepsWithSink(sink))
	session, err := manager.Start(context.Background(), spec)
	if err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	t.Cleanup(func() { _ = manager.Stop(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}) })

	_, err = manager.Prompt(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}, PromptRequest{
		SessionID: session.SessionID,
		Prompt:    []PromptContentBlock{TextBlock("fail please")},
	})
	if err == nil || !strings.Contains(err.Error(), "model failed") {
		t.Fatalf("Prompt() error = %v, want model failed", err)
	}
	events := withoutContextUsage(sink.snapshot())
	if len(events) != 1 || events[0].Kind != SessionEventPromptFailed || !strings.Contains(events[0].Error, "model failed") {
		t.Fatalf("events = %#v, want one prompt failed event", events)
	}
}

func TestAppServerManagerSilentTurnWaitsForCallerCancellation(t *testing.T) {
	for _, mode := range []string{"prompt-no-progress", "prompt-mcp-progress-hangs"} {
		t.Run(mode, func(t *testing.T) {
			withAppServerHelperCommand(t, mode)
			spec := testAppServerSessionSpec(t.TempDir())
			sink := &recordingSink{}
			manager := newAppServerManager(testAppServerManagerDepsWithSink(sink))
			session, err := manager.Start(context.Background(), spec)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = manager.Stop(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}) })
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			promptDone := make(chan error, 1)
			go func() {
				_, err := manager.Prompt(ctx, SessionHandle{RuntimeID: spec.RuntimeID}, PromptRequest{SessionID: session.SessionID, Prompt: []PromptContentBlock{TextBlock("wait quietly")}})
				promptDone <- err
			}()
			waitForRuntime(t, func() bool {
				waiter := manager.liveSession(spec.RuntimeID).appServerTurnWaiter("main-thread")
				return waiter != nil && waiter.currentTurnID() != ""
			})
			select {
			case err := <-promptDone:
				t.Fatalf("silent turn ended before caller cancellation: %v", err)
			default:
			}
			cancel()
			select {
			case err := <-promptDone:
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("Prompt() = %v, want caller cancellation", err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("silent turn did not cancel")
			}
			if manager.liveSession(spec.RuntimeID).appServerTurnWaiter("main-thread") != nil {
				t.Fatal("canceled turn retained waiter")
			}
		})
	}
}

func TestAppServerManagerDelayedReasoningCompletes(t *testing.T) {
	withAppServerHelperCommand(t, "prompt-delayed-reasoning")

	dir := t.TempDir()
	spec := testAppServerSessionSpec(dir)
	manager := newAppServerManager(testAppServerManagerDeps())
	session, err := manager.Start(context.Background(), spec)
	if err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	t.Cleanup(func() { _ = manager.Stop(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}) })

	resp, err := manager.Prompt(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}, PromptRequest{
		SessionID: session.SessionID,
		Prompt:    []PromptContentBlock{TextBlock("think before answering")},
	})
	if err != nil {
		t.Fatalf("Prompt() error = %v", err)
	}
	if resp.StopReason != StopReasonEndTurn {
		t.Fatalf("StopReason = %q, want %q", resp.StopReason, StopReasonEndTurn)
	}
}

func TestAppServerItemIsProgressIncludesInteractiveToolItems(t *testing.T) {
	for _, itemType := range []string{
		"agentMessage",
		"commandExecution",
		"fileChange",
		"mcpToolCall",
		"dynamicToolCall",
		"webSearch",
		"reasoning",
		"contextCompaction",
	} {
		if !appServerItemIsProgress(itemType) {
			t.Fatalf("appServerItemIsProgress(%q) = false, want true", itemType)
		}
	}

}

func TestAppServerManagerAutoAcceptsCommandApproval(t *testing.T) {
	withAppServerHelperCommand(t, "approval-command")
	dir := t.TempDir()
	spec := testAppServerSessionSpec(dir)
	manager := newAppServerManager(testAppServerManagerDeps())
	if _, err := manager.Start(context.Background(), spec); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	t.Cleanup(func() { _ = manager.Stop(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}) })
}

func TestAppServerManagerAutoAcceptsFileApproval(t *testing.T) {
	withAppServerHelperCommand(t, "approval-file")
	dir := t.TempDir()
	spec := testAppServerSessionSpec(dir)
	manager := newAppServerManager(testAppServerManagerDeps())
	if _, err := manager.Start(context.Background(), spec); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	t.Cleanup(func() { _ = manager.Stop(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}) })
}

func TestAppServerManagerAutoAcceptsMCPElicitation(t *testing.T) {
	withAppServerHelperCommand(t, "approval-elicitation")
	dir := t.TempDir()
	spec := testAppServerSessionSpec(dir)
	manager := newAppServerManager(testAppServerManagerDeps())
	if _, err := manager.Start(context.Background(), spec); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	t.Cleanup(func() { _ = manager.Stop(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}) })
}

func TestAppServerManagerPromptAutoAcceptDoesNotBlockLifecycle(t *testing.T) {
	withAppServerHelperCommand(t, "prompt-approval-complete")
	dir := t.TempDir()
	spec := testAppServerSessionSpec(dir)
	sink := &recordingSink{}
	manager := newAppServerManager(testAppServerManagerDepsWithSink(sink))
	session, err := manager.Start(context.Background(), spec)
	if err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	t.Cleanup(func() { _ = manager.Stop(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}) })

	resp, err := manager.Prompt(context.Background(), SessionHandle{RuntimeID: spec.RuntimeID}, PromptRequest{
		SessionID: session.SessionID,
		Prompt:    []PromptContentBlock{TextBlock("hello with approval")},
	})
	if err != nil {
		t.Fatalf("Prompt() error = %v", err)
	}
	if resp.StopReason != StopReasonEndTurn {
		t.Fatalf("StopReason = %q, want %q", resp.StopReason, StopReasonEndTurn)
	}

	waitForRuntime(t, func() bool { return len(sink.snapshot()) >= 2 })
	events := withoutContextUsage(sink.snapshot())
	if len(events) != 2 ||
		events[0].Kind != SessionEventTextDelta ||
		events[1].Kind != SessionEventPromptCompleted {
		t.Fatalf("events = %#v, want text delta then prompt completed", events)
	}
}

func TestAppServerEventAdapterRawTextAndToolEvents(t *testing.T) {
	manager, live, sink := testAppServerEventAdapter(t)

	manager.handleAppServerNotification("runtime-1", live, appServerNotification{
		Method: "item/started",
		Params: mustJSONRaw(t, map[string]any{
			"threadId": "main-thread",
			"item": map[string]any{
				"id":      "tool-1",
				"type":    "commandExecution",
				"command": "echo sk-secret",
			},
		}),
	})
	manager.handleAppServerNotification("runtime-1", live, appServerNotification{
		Method: "item/completed",
		Params: mustJSONRaw(t, map[string]any{
			"threadId": "main-thread",
			"item": map[string]any{
				"id":               "tool-1",
				"type":             "commandExecution",
				"aggregatedOutput": "token=abc\nok",
			},
		}),
	})
	manager.handleAppServerNotification("runtime-1", live, appServerNotification{
		Method: "item/completed",
		Params: mustJSONRaw(t, map[string]any{
			"threadId": "main-thread",
			"item": map[string]any{
				"id":   "msg-1",
				"type": "agentMessage",
				"text": "hello",
			},
		}),
	})

	events := withoutContextUsage(sink.snapshot())
	if len(events) != 3 {
		t.Fatalf("events len = %d, want 3: %#v", len(events), events)
	}
	if events[0].Kind != SessionEventToolCallStart ||
		events[0].ToolCallID != "tool-1" ||
		events[0].ToolKind != "exec_command" ||
		!strings.Contains(events[0].ToolInputSummary, "[redacted]") {
		t.Fatalf("tool start = %#v, want redacted exec start", events[0])
	}
	if events[1].Kind != SessionEventToolCallUpdate ||
		events[1].ToolStatus != "completed" ||
		!strings.Contains(events[1].ToolOutputSummary, "[redacted]") {
		t.Fatalf("tool update = %#v, want redacted exec update", events[1])
	}
	if events[2].Kind != SessionEventTextDelta || events[2].Text != "hello" || events[2].MessageID != "msg-1" {
		t.Fatalf("text event = %#v, want agent message", events[2])
	}
}

func TestAppServerMCPNotificationPreservesArgumentNumbers(t *testing.T) {
	manager, live, sink := testAppServerEventAdapter(t)
	manager.handleAppServerNotification("runtime-1", live, appServerNotification{
		Method: "item/started",
		Params: json.RawMessage(`{"threadId":"main-thread","item":{"id":"lookup","type":"mcpToolCall","server":"review","tool":"lookup","arguments":{"record_id":9007199254740993,"decimal":1.000000000000000000001}}}`),
	})
	events := withoutContextUsage(sink.snapshot())
	if len(events) != 1 {
		t.Fatalf("tool events=%d, want 1", len(events))
	}
	for _, number := range []string{"9007199254740993", "1.000000000000000000001"} {
		if !strings.Contains(events[0].ToolInputSummary, number) {
			t.Errorf("numeric argument changed in tool summary: missing %s", number)
		}
		payload, err := json.Marshal(events[0].Payload)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(payload), number) {
			t.Errorf("numeric argument changed in event payload: missing %s", number)
		}
	}
	if got := appServerRequestIDValue(json.Number("9007199254740993")); got != "9007199254740993" {
		t.Fatalf("numeric request identity changed: %s", got)
	}
}

func TestAppServerEventAdapterStructuredOutputRawAndLegacyRoutes(t *testing.T) {
	t.Parallel()

	record := `::csgclaw-output::resource_link {"type":"resource_link","name":"docs","uri":"https://example.com/docs"}`
	tests := []struct {
		name string
		run  func(*appServerManager, *liveSession)
	}{
		{
			name: "raw commandExecution",
			run: func(manager *appServerManager, live *liveSession) {
				manager.handleRawItemNotification("runtime-1", live, "main-thread", "item/completed", map[string]any{
					"item": map[string]any{"id": "raw-tool", "type": "commandExecution", "status": "completed", "aggregatedOutput": "ordinary\n" + record},
				})
			},
		},
		{
			name: "legacy exec_command_end",
			run: func(manager *appServerManager, live *liveSession) {
				manager.handleLegacyAppServerEvent("runtime-1", live, map[string]any{
					"type": "exec_command_end", "call_id": "legacy-tool", "output": "ordinary\n" + record,
				})
			},
		},
		{
			name: "legacy function_call_output",
			run: func(manager *appServerManager, live *liveSession) {
				manager.handleLegacyResponseItemEvent("runtime-1", live, map[string]any{
					"type": "function_call_output", "call_id": "response-tool", "output": "ordinary\n" + record,
				})
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			manager, live, sink := testAppServerEventAdapter(t)
			test.run(manager, live)
			events := withoutContextUsage(sink.snapshot())
			if len(events) != 2 || events[0].Kind != SessionEventStructuredOutput || events[1].Kind != SessionEventToolCallUpdate {
				t.Fatalf("events = %#v, want structured output then cleaned tool update", events)
			}
			if !strings.Contains(events[1].ToolOutputSummary, "ordinary") || strings.Contains(events[1].ToolOutputSummary, structuredOutputPrefix) {
				t.Fatalf("tool output summary = %q, want ordinary stdout only", events[1].ToolOutputSummary)
			}
		})
	}
}

func TestAppServerEventAdapterStreamsAgentMessageDeltasWithoutCompletedDuplicate(t *testing.T) {
	manager, live, sink := testAppServerEventAdapter(t)
	waiter, err := live.registerAppServerTurnWaiter("main-thread")
	if err != nil {
		t.Fatal(err)
	}

	manager.handleAppServerNotification("runtime-1", live, appServerNotification{
		Method: "item/started",
		Params: mustJSONRaw(t, map[string]any{
			"threadId": "main-thread",
			"turnId":   "turn-1",
			"item": map[string]any{
				"id": "msg-1", "type": "agentMessage", "phase": "final_answer",
			},
		}),
	})
	for _, delta := range []string{"hello", " world"} {
		manager.handleAppServerNotification("runtime-1", live, appServerNotification{
			Method: "item/agentMessage/delta",
			Params: mustJSONRaw(t, map[string]any{
				"threadId": "main-thread",
				"turnId":   "turn-1",
				"itemId":   "msg-1",
				"delta":    delta,
			}),
		})
	}
	manager.handleAppServerNotification("runtime-1", live, appServerNotification{
		Method: "item/completed",
		Params: mustJSONRaw(t, map[string]any{
			"threadId": "main-thread",
			"turnId":   "turn-1",
			"item": map[string]any{
				"id":   "msg-1",
				"type": "agentMessage",
				"text": "hello world",
			},
		}),
	})

	events := withoutContextUsage(sink.snapshot())
	if len(events) != 2 {
		t.Fatalf("events = %#v, want only two agent message deltas", events)
	}
	if events[0].Text != "hello" || events[1].Text != " world" {
		t.Fatalf("events = %#v, want ordered text deltas", events)
	}
	for _, event := range events {
		if event.Kind != SessionEventTextDelta ||
			event.SessionID != "main-thread" ||
			event.TurnID != "turn-1" ||
			event.MessageID != "msg-1" ||
			event.Payload.(map[string]any)["phase"] != "final_answer" {
			t.Fatalf("event = %#v, want scoped agent message delta", event)
		}
	}
	completed := false
	for len(waiter.ch) > 0 {
		result := <-waiter.ch
		completed = completed || result.success
	}
	if completed {
		t.Fatal("final-answer item completed the turn before turn/completed")
	}
	if phase := live.agentMessagePhase("msg-1"); phase != "" || live.hasStreamedAgentMessage("msg-1") {
		t.Fatalf("completed agent message retained stream state: phase=%q streamed=%v", phase, live.hasStreamedAgentMessage("msg-1"))
	}
}

func TestAppServerEventAdapterIgnoresStaleCompletionForNewTurn(t *testing.T) {
	manager, live, sink := testAppServerEventAdapter(t)
	waiter, err := live.registerAppServerTurnWaiter("main-thread")
	if err != nil {
		t.Fatal(err)
	}
	waiter.setTurnID("turn-new")

	manager.handleAppServerNotification("runtime-1", live, appServerNotification{
		Method: "turn/completed",
		Params: mustJSONRaw(t, map[string]any{
			"threadId": "main-thread",
			"turn":     map[string]any{"id": "turn-old", "status": "completed"},
		}),
	})
	if len(waiter.ch) != 0 {
		t.Fatalf("stale completion reached new waiter: %#v", <-waiter.ch)
	}
	if events := withoutContextUsage(sink.snapshot()); len(events) != 0 {
		t.Fatalf("stale completion leaked as runtime event: %#v", events)
	}

	manager.handleAppServerNotification("runtime-1", live, appServerNotification{
		Method: "turn/completed",
		Params: mustJSONRaw(t, map[string]any{
			"threadId": "main-thread",
			"turn":     map[string]any{"id": "turn-new", "status": "completed"},
		}),
	})
	select {
	case result := <-waiter.ch:
		if !result.success || result.turnID != "turn-new" {
			t.Fatalf("new turn completion = %#v", result)
		}
	default:
		t.Fatal("matching completion did not reach new waiter")
	}
}

func TestAppServerEventAdapterWaitsForTurnCompletionWhenProviderOmitsAgentMessagePhase(t *testing.T) {
	manager, live, sink := testAppServerEventAdapter(t)
	waiter, err := live.registerAppServerTurnWaiter("main-thread")
	if err != nil {
		t.Fatal(err)
	}
	assertNotCompleted := func(stage string) {
		for len(waiter.ch) > 0 {
			if result := <-waiter.ch; result.success {
				t.Fatalf("turn completed after %s", stage)
			}
		}
	}

	manager.handleAppServerNotification("runtime-1", live, appServerNotification{
		Method: "item/started",
		Params: mustJSONRaw(t, map[string]any{
			"threadId": "main-thread",
			"turnId":   "turn-1",
			"item": map[string]any{
				"id": "msg-qwen", "type": "agentMessage",
			},
		}),
	})
	for _, delta := range []string{"你好", "，世界"} {
		manager.handleAppServerNotification("runtime-1", live, appServerNotification{
			Method: "item/agentMessage/delta",
			Params: mustJSONRaw(t, map[string]any{
				"threadId": "main-thread",
				"turnId":   "turn-1",
				"itemId":   "msg-qwen",
				"delta":    delta,
			}),
		})
	}
	manager.handleAppServerNotification("runtime-1", live, appServerNotification{
		Method: "item/completed",
		Params: mustJSONRaw(t, map[string]any{
			"threadId": "main-thread",
			"turnId":   "turn-1",
			"item": map[string]any{
				"id": "msg-qwen", "type": "agentMessage", "text": "你好，世界",
			},
		}),
	})
	assertNotCompleted("the pre-tool agent message")

	manager.handleAppServerNotification("runtime-1", live, appServerNotification{
		Method: "item/started",
		Params: mustJSONRaw(t, map[string]any{
			"threadId": "main-thread",
			"turnId":   "turn-1",
			"item": map[string]any{
				"id": "call-search", "type": "mcpToolCall", "server": "wiki", "tool": "search",
			},
		}),
	})
	manager.handleAppServerNotification("runtime-1", live, appServerNotification{
		Method: "item/completed",
		Params: mustJSONRaw(t, map[string]any{
			"threadId": "main-thread",
			"turnId":   "turn-1",
			"item": map[string]any{
				"id": "call-search", "type": "mcpToolCall", "server": "wiki", "tool": "search", "status": "completed",
			},
		}),
	})
	assertNotCompleted("the MCP tool call")

	manager.handleAppServerNotification("runtime-1", live, appServerNotification{
		Method: "item/started",
		Params: mustJSONRaw(t, map[string]any{
			"threadId": "main-thread",
			"turnId":   "turn-1",
			"item": map[string]any{
				"id": "msg-final", "type": "agentMessage",
			},
		}),
	})
	manager.handleAppServerNotification("runtime-1", live, appServerNotification{
		Method: "item/agentMessage/delta",
		Params: mustJSONRaw(t, map[string]any{
			"threadId": "main-thread", "turnId": "turn-1", "itemId": "msg-final", "delta": "查询结果",
		}),
	})
	manager.handleAppServerNotification("runtime-1", live, appServerNotification{
		Method: "item/completed",
		Params: mustJSONRaw(t, map[string]any{
			"threadId": "main-thread",
			"turnId":   "turn-1",
			"item": map[string]any{
				"id": "msg-final", "type": "agentMessage", "text": "查询结果",
			},
		}),
	})
	assertNotCompleted("the final no-phase agent message")

	manager.handleAppServerNotification("runtime-1", live, appServerNotification{
		Method: "turn/completed",
		Params: mustJSONRaw(t, map[string]any{
			"threadId": "main-thread",
			"turn":     map[string]any{"id": "turn-1", "status": "completed"},
		}),
	})
	select {
	case result := <-waiter.ch:
		if !result.success {
			t.Fatalf("turn/completed result = %#v, want success", result)
		}
	default:
		t.Fatal("turn/completed did not finish the turn")
	}

	events := withoutContextUsage(sink.snapshot())
	if len(events) != 5 {
		t.Fatalf("events = %#v, want three text deltas and two MCP events", events)
	}
	for index, want := range []string{"你好", "，世界"} {
		event := events[index]
		if event.Kind != SessionEventTextDelta ||
			event.Text != want ||
			event.Payload.(map[string]any)["phase"] != "unknown" {
			t.Fatalf("event[%d] = %#v, want final-answer delta %q", index, event, want)
		}
	}
	if events[2].Kind != SessionEventToolCallStart || events[3].Kind != SessionEventToolCallUpdate {
		t.Fatalf("tool events = %#v, want MCP start and update", events[2:4])
	}
	if event := events[4]; event.Kind != SessionEventTextDelta || event.Text != "查询结果" {
		t.Fatalf("final event = %#v, want final streamed text", event)
	}
}

func TestAppServerEventAdapterDoesNotClassifyUnknownAgentDeltaAsFinal(t *testing.T) {
	manager, live, sink := testAppServerEventAdapter(t)

	manager.handleAppServerNotification("runtime-1", live, appServerNotification{
		Method: "item/agentMessage/delta",
		Params: mustJSONRaw(t, map[string]any{
			"threadId": "main-thread",
			"turnId":   "turn-1",
			"itemId":   "msg-1",
			"delta":    "unclassified",
		}),
	})

	events := withoutContextUsage(sink.snapshot())
	if len(events) != 1 || events[0].Payload.(map[string]any)["phase"] != "unknown" {
		t.Fatalf("events = %#v, want unknown phase preserved for downstream filtering", events)
	}
}

func TestAppServerEventAdapterFallsBackToCompletedFinalAfterUnknownDelta(t *testing.T) {
	manager, live, sink := testAppServerEventAdapter(t)

	manager.handleAppServerNotification("runtime-1", live, appServerNotification{
		Method: "item/agentMessage/delta",
		Params: mustJSONRaw(t, map[string]any{
			"threadId": "main-thread", "turnId": "turn-1", "itemId": "msg-1", "delta": "answer",
		}),
	})
	manager.handleAppServerNotification("runtime-1", live, appServerNotification{
		Method: "item/completed",
		Params: mustJSONRaw(t, map[string]any{
			"threadId": "main-thread",
			"turnId":   "turn-1",
			"item": map[string]any{
				"id": "msg-1", "type": "agentMessage", "phase": "final_answer", "text": "answer",
			},
		}),
	})

	events := withoutContextUsage(sink.snapshot())
	if len(events) != 2 ||
		events[0].Payload.(map[string]any)["phase"] != "unknown" ||
		events[1].Payload.(map[string]any)["phase"] != "final_answer" {
		t.Fatalf("events = %#v, want unknown delta followed by completed final fallback", events)
	}
}

func TestAppServerEventAdapterDecodesStructuredOutputAfterStreamedDeltas(t *testing.T) {
	manager, live, sink := testAppServerEventAdapter(t)
	record := `::csgclaw-output::resource_link {"type":"resource_link","name":"example","uri":"https://example.com"}`

	manager.handleAppServerNotification("runtime-1", live, appServerNotification{
		Method: "item/agentMessage/delta",
		Params: mustJSONRaw(t, map[string]any{
			"threadId": "main-thread", "turnId": "turn-1", "itemId": "msg-1", "delta": record,
		}),
	})
	manager.handleAppServerNotification("runtime-1", live, appServerNotification{
		Method: "item/completed",
		Params: mustJSONRaw(t, map[string]any{
			"threadId": "main-thread",
			"turnId":   "turn-1",
			"item": map[string]any{
				"id": "msg-1", "type": "agentMessage", "phase": "final_answer", "text": record,
			},
		}),
	})

	events := withoutContextUsage(sink.snapshot())
	if len(events) != 1 || events[0].Kind != SessionEventStructuredOutput {
		t.Fatalf("events = %#v, want decoded structured artifact without raw text delta", events)
	}
}

func TestAppServerEventAdapterKeepsLegacyFinalAfterUnclassifiedTypedDeltas(t *testing.T) {
	manager, live, sink := testAppServerEventAdapter(t)

	manager.handleAppServerNotification("runtime-1", live, appServerNotification{
		Method: "codex/event",
		Params: mustJSONRaw(t, map[string]any{"type": "task_started"}),
	})
	for _, delta := range []string{"mixed", " protocol"} {
		manager.handleAppServerNotification("runtime-1", live, appServerNotification{
			Method: "item/agentMessage/delta",
			Params: mustJSONRaw(t, map[string]any{
				"threadId": "main-thread",
				"turnId":   "turn-1",
				"itemId":   "msg-1",
				"delta":    delta,
			}),
		})
	}
	manager.handleAppServerNotification("runtime-1", live, appServerNotification{
		Method: "codex/event",
		Params: mustJSONRaw(t, map[string]any{
			"type":    "agent_message",
			"message": "mixed protocol",
			"phase":   "final_answer",
		}),
	})

	events := withoutContextUsage(sink.snapshot())
	if len(events) != 3 ||
		events[0].Payload.(map[string]any)["phase"] != "unknown" ||
		events[1].Payload.(map[string]any)["phase"] != "unknown" ||
		events[2].Payload.(map[string]any)["phase"] != "final_answer" {
		t.Fatalf("events = %#v, want unclassified typed deltas followed by legacy final", events)
	}
	if live.appProtocol != appServerProtocolLegacy {
		t.Fatalf("protocol = %q, want legacy connection classification", live.appProtocol)
	}
}

func TestAppServerEventAdapterSuppressesResponseItemFinalAfterTypedFinalDeltas(t *testing.T) {
	manager, live, sink := testAppServerEventAdapter(t)

	for _, delta := range []string{"hello", " world"} {
		manager.handleAppServerNotification("runtime-1", live, appServerNotification{
			Method: "item/agentMessage/delta",
			Params: mustJSONRaw(t, map[string]any{
				"threadId": "main-thread",
				"turnId":   "turn-1",
				"itemId":   "msg-1",
				"phase":    "final_answer",
				"delta":    delta,
			}),
		})
	}
	manager.handleAppServerNotification("runtime-1", live, appServerNotification{
		Method: "codex/response_item",
		Params: mustJSONRaw(t, map[string]any{
			"type":  "message",
			"id":    "msg-1",
			"role":  "assistant",
			"phase": "final_answer",
			"content": []map[string]any{
				{"type": "output_text", "text": "hello world"},
			},
		}),
	})

	events := withoutContextUsage(sink.snapshot())
	if len(events) != 2 || events[0].Text != "hello" || events[1].Text != " world" {
		t.Fatalf("events = %#v, want typed deltas without response_item duplicate", events)
	}
}

func TestAppServerEventAdapterHandlesRawTurnCompletedOnLegacyConnection(t *testing.T) {
	manager, live, _ := testAppServerEventAdapter(t)
	waiter, err := live.registerAppServerTurnWaiter("main-thread")
	if err != nil {
		t.Fatal(err)
	}

	manager.handleAppServerNotification("runtime-1", live, appServerNotification{
		Method: "codex/event",
		Params: mustJSONRaw(t, map[string]any{"type": "task_started"}),
	})
	manager.handleAppServerNotification("runtime-1", live, appServerNotification{
		Method: "item/agentMessage/delta",
		Params: mustJSONRaw(t, map[string]any{
			"threadId": "main-thread", "turnId": "turn-1", "itemId": "msg-1", "delta": "answer",
		}),
	})
	manager.handleAppServerNotification("runtime-1", live, appServerNotification{
		Method: "turn/completed",
		Params: mustJSONRaw(t, map[string]any{
			"threadId": "main-thread",
			"turn":     map[string]any{"id": "turn-1", "status": "completed"},
		}),
	})

	completed := false
	for len(waiter.ch) > 0 {
		result := <-waiter.ch
		completed = completed || result.success
	}
	if !completed {
		t.Fatal("raw turn/completed was ignored after legacy protocol classification")
	}
	if live.appProtocol != appServerProtocolLegacy {
		t.Fatalf("protocol = %q, want legacy classification retained", live.appProtocol)
	}
}

func TestAppServerEventAdapterAccumulatesCanonicalCommandOutputDeltas(t *testing.T) {
	t.Parallel()

	manager, live, sink := testAppServerEventAdapter(t)
	record := `::csgclaw-output::request_user_input {"questions":[{"id":"verification","header":"Checks","question":"How cautious should verification be?","options":[{"label":"Standard","description":"Use targeted checks."}]}]}`
	output := "ordinary stdout\n" + record + "\n"
	split := strings.Index(output, `"question"`)
	for _, delta := range []string{output[:split], output[split:]} {
		manager.handleAppServerNotification("runtime-1", live, appServerNotification{
			Method: "item/commandExecution/outputDelta",
			Params: mustJSONRaw(t, map[string]any{
				"threadId": "main-thread",
				"turnId":   "turn-delta",
				"itemId":   "call-delta",
				"delta":    delta,
			}),
		})
	}
	manager.handleAppServerNotification("runtime-1", live, appServerNotification{
		Method: "item/completed",
		Params: mustJSONRaw(t, map[string]any{
			"threadId": "main-thread",
			"turnId":   "turn-delta",
			"item": map[string]any{
				"id":               "call-delta",
				"type":             "commandExecution",
				"status":           "completed",
				"aggregatedOutput": "",
			},
		}),
	})

	events := withoutContextUsage(sink.snapshot())
	if len(events) <= 0 || events[0].Kind != SessionEventToolCallUpdate || events[0].ToolStatus != "running" {
		t.Fatalf("missing live output preview")
	}
	if output, _ := events[0].Payload.(map[string]any)["output"].(string); output == "" || strings.Contains(output, structuredOutputPrefix) {
		t.Fatalf("invalid live output preview: %q", output)
	}
	events = append(events[:0], events[1:]...)
	if len(events) != 2 || events[0].Kind != SessionEventStructuredOutput || events[1].Kind != SessionEventToolCallUpdate {
		t.Fatalf("events = %#v, want structured output before completed tool update", events)
	}
	artifact, ok := events[0].Payload.(activity.StructuredOutputArtifact)
	if !ok || artifact.RequestUserInput == nil || len(artifact.RequestUserInput.Questions) != 1 || artifact.RequestUserInput.Questions[0].ID != "verification" {
		t.Fatalf("structured artifact = %#v, want verification question", events[0].Payload)
	}
	if !strings.Contains(events[1].ToolOutputSummary, "ordinary stdout") || strings.Contains(events[1].ToolOutputSummary, structuredOutputPrefix) {
		t.Fatalf("tool output summary = %q, want ordinary stdout without control record", events[1].ToolOutputSummary)
	}
	if len(live.commandOutputs) != 0 {
		t.Fatalf("command outputs = %#v, want completed item removed", live.commandOutputs)
	}
}

func TestAppServerEventAdapterDeltaDecoderSurvivesLargeOrdinaryOutput(t *testing.T) {
	t.Parallel()

	manager, live, sink := testAppServerEventAdapter(t)
	record := `::csgclaw-output::resource_link {"type":"resource_link","name":"docs","uri":"https://example.com/docs"}`
	manager.handleAppServerNotification("runtime-1", live, appServerNotification{
		Method: "item/commandExecution/outputDelta",
		Params: mustJSONRaw(t, map[string]any{
			"threadId": "main-thread", "turnId": "turn-large-delta", "itemId": "call-large-delta",
			"delta": strings.Repeat("x", maxStructuredOutputRecordBytes+1024) + "\n" + record,
		}),
	})
	manager.handleAppServerNotification("runtime-1", live, appServerNotification{
		Method: "item/completed",
		Params: mustJSONRaw(t, map[string]any{
			"threadId": "main-thread", "turnId": "turn-large-delta",
			"item": map[string]any{"id": "call-large-delta", "type": "commandExecution", "status": "completed", "aggregatedOutput": ""},
		}),
	})

	events := withoutContextUsage(sink.snapshot())
	if len(events) <= 0 || events[0].Kind != SessionEventToolCallUpdate || events[0].ToolStatus != "running" {
		t.Fatalf("missing live output preview")
	}
	if output, _ := events[0].Payload.(map[string]any)["output"].(string); output == "" || strings.Contains(output, structuredOutputPrefix) {
		t.Fatalf("invalid live output preview: %q", output)
	}
	events = append(events[:0], events[1:]...)
	if len(events) != 2 || events[0].Kind != SessionEventStructuredOutput {
		t.Fatalf("events = %#v, want structured link after oversized ordinary stdout", events)
	}
	artifact := events[0].Payload.(activity.StructuredOutputArtifact)
	if len(artifact.ResourceLinks) != 1 || artifact.ResourceLinks[0].URI != "https://example.com/docs" {
		t.Fatalf("artifact = %#v, want decoded resource link", artifact)
	}
}

func TestAppServerEventAdapterFailedDeltaOutputDoesNotActivateStructuredRecords(t *testing.T) {
	t.Parallel()

	manager, live, sink := testAppServerEventAdapter(t)
	record := `::csgclaw-output::resource_link {"type":"resource_link","name":"docs","uri":"https://example.com/docs"}`
	manager.handleAppServerNotification("runtime-1", live, appServerNotification{
		Method: "item/commandExecution/outputDelta",
		Params: mustJSONRaw(t, map[string]any{
			"threadId": "main-thread", "turnId": "turn-failed-delta", "itemId": "call-failed-delta", "delta": record,
		}),
	})
	manager.handleAppServerNotification("runtime-1", live, appServerNotification{
		Method: "item/completed",
		Params: mustJSONRaw(t, map[string]any{
			"threadId": "main-thread", "turnId": "turn-failed-delta",
			"item": map[string]any{"id": "call-failed-delta", "type": "commandExecution", "status": "failed", "aggregatedOutput": ""},
		}),
	})

	events := withoutContextUsage(sink.snapshot())
	if len(events) != 1 || events[0].Kind != SessionEventToolCallUpdate || events[0].ToolStatus != "failed" {
		t.Fatalf("events = %#v, want failed tool update only", events)
	}
	if !strings.Contains(events[0].ToolOutputSummary, structuredOutputPrefix) {
		t.Fatalf("failed output summary = %q, want untouched control record", events[0].ToolOutputSummary)
	}
}

func TestAppServerEventAdapterAggregatedOutputWinsOverDeltaFallback(t *testing.T) {
	t.Parallel()

	manager, live, sink := testAppServerEventAdapter(t)
	deltaRecord := `::csgclaw-output::resource_link {"type":"resource_link","name":"stale","uri":"https://example.com/stale"}`
	aggregatedRecord := `::csgclaw-output::resource_link {"type":"resource_link","name":"current","uri":"https://example.com/current"}`
	manager.handleAppServerNotification("runtime-1", live, appServerNotification{
		Method: "item/commandExecution/outputDelta",
		Params: mustJSONRaw(t, map[string]any{
			"threadId": "main-thread", "turnId": "turn-aggregate", "itemId": "call-aggregate", "delta": deltaRecord,
		}),
	})
	manager.handleAppServerNotification("runtime-1", live, appServerNotification{
		Method: "item/completed",
		Params: mustJSONRaw(t, map[string]any{
			"threadId": "main-thread", "turnId": "turn-aggregate",
			"item": map[string]any{"id": "call-aggregate", "type": "commandExecution", "status": "completed", "aggregatedOutput": aggregatedRecord},
		}),
	})

	events := withoutContextUsage(sink.snapshot())
	if len(events) != 2 || events[0].Kind != SessionEventStructuredOutput {
		t.Fatalf("events = %#v, want one structured output and tool update", events)
	}
	links := events[0].Payload.(activity.StructuredOutputArtifact).ResourceLinks
	if len(links) != 1 || links[0].URI != "https://example.com/current" {
		t.Fatalf("links = %#v, want authoritative aggregated output only", links)
	}
	if len(live.commandOutputs) != 0 {
		t.Fatalf("command outputs = %#v, want fallback discarded", live.commandOutputs)
	}
}

func TestAppServerEventAdapterTurnCompletionClearsAbandonedDeltaOutput(t *testing.T) {
	t.Parallel()

	manager, live, _ := testAppServerEventAdapter(t)
	manager.handleAppServerNotification("runtime-1", live, appServerNotification{
		Method: "item/commandExecution/outputDelta",
		Params: mustJSONRaw(t, map[string]any{
			"threadId": "main-thread", "turnId": "turn-abandoned", "itemId": "call-abandoned", "delta": "partial",
		}),
	})
	if len(live.commandOutputs) != 1 {
		t.Fatalf("command outputs = %#v, want one pending output", live.commandOutputs)
	}
	manager.handleAppServerNotification("runtime-1", live, appServerNotification{
		Method: "turn/completed",
		Params: mustJSONRaw(t, map[string]any{
			"threadId": "main-thread",
			"turn":     map[string]any{"id": "turn-abandoned", "status": "cancelled"},
		}),
	})
	if len(live.commandOutputs) != 0 {
		t.Fatalf("command outputs = %#v, want canceled turn cleanup", live.commandOutputs)
	}
}

func TestAppServerEventAdapterRoutesLegacyStructuredOutputToActiveConversationTurn(t *testing.T) {
	t.Parallel()

	manager, live, sink := testAppServerEventAdapter(t)
	live.conversationSessions["room-1"] = "conversation-thread"
	live.trackAppServerTurn("conversation-thread", "turn-3")
	// The compatibility rollout record can arrive after turn/completed and
	// after Prompt has removed its waiter. The turn correlation must survive
	// that ordering so the full output is not assigned to the primary thread.
	if len(live.turnWaiters) != 0 {
		t.Fatalf("turn waiters = %#v, want compatibility output after waiter removal", live.turnWaiters)
	}

	record := `::csgclaw-output::request_user_input {"questions":[{"id":"final_action","header":"Final action","question":"What should happen next?","options":[{"label":"Continue","description":"Run step three."}]}]}`
	manager.handleLegacyResponseItemEvent("runtime-1", live, map[string]any{
		"type":    "function_call_output",
		"call_id": "step-3-tool",
		"output":  "STAGE_3_QUESTIONS_EMITTED\n" + record,
		"internal_chat_message_metadata_passthrough": map[string]any{"turn_id": "turn-3"},
	})
	// The raw duplicate can contain no aggregated output. It must not be the
	// only correctly routed event or the question disappears nondeterministically.
	manager.handleRawItemNotification("runtime-1", live, "conversation-thread", "item/completed", map[string]any{
		"item": map[string]any{"id": "step-3-item", "type": "commandExecution", "status": "completed", "aggregatedOutput": ""},
	})

	events := withoutContextUsage(sink.snapshot())
	if len(events) != 3 {
		t.Fatalf("events = %#v, want structured legacy output plus legacy and raw tool updates", events)
	}
	for index, event := range events {
		if event.SessionID != "conversation-thread" {
			t.Fatalf("events[%d].SessionID = %q, want active conversation thread", index, event.SessionID)
		}
	}
	if events[0].Kind != SessionEventStructuredOutput || events[0].Payload.(activity.StructuredOutputArtifact).RequestUserInput == nil {
		t.Fatalf("events[0] = %#v, want structured request_user_input", events[0])
	}
	if events[1].Kind != SessionEventToolCallUpdate || !strings.Contains(events[1].ToolOutputSummary, "STAGE_3_QUESTIONS_EMITTED") {
		t.Fatalf("events[1] = %#v, want cleaned ordinary legacy stdout", events[1])
	}
	if events[2].Kind != SessionEventToolCallUpdate {
		t.Fatalf("events[2] = %#v, want raw duplicate tool update", events[2])
	}
}

func TestAppServerEventAdapterRoutesAssistantStructuredOutput(t *testing.T) {
	t.Parallel()

	manager, live, sink := testAppServerEventAdapter(t)
	text := "Choose the next step.\n\n:::csgclaw-output::request_user_input\n" +
		`{"questions":[{"id":"next","header":"Next step","question":"What should happen next?","options":[{"label":"Continue","description":"Keep working."}]}]}`
	manager.handleRawItemNotification("runtime-1", live, "main-thread", "item/completed", map[string]any{
		"item": map[string]any{"id": "assistant-question", "type": "agentMessage", "text": text},
	})

	events := withoutContextUsage(sink.snapshot())
	if len(events) != 2 || events[0].Kind != SessionEventStructuredOutput || events[1].Kind != SessionEventTextDelta {
		t.Fatalf("events = %#v, want structured request followed by cleaned assistant text", events)
	}
	request := events[0].Payload.(activity.StructuredOutputArtifact).RequestUserInput
	if request == nil || request.Questions[0].ID != "next" {
		t.Fatalf("request = %+v, want next question", request)
	}
	if events[1].Text != "Choose the next step.\n" {
		t.Fatalf("assistant text = %q, want control record removed", events[1].Text)
	}
}

func TestAppServerEventAdapterIgnoresStructuredOutputFromFailedLegacyCommand(t *testing.T) {
	t.Parallel()

	manager, live, sink := testAppServerEventAdapter(t)
	record := `::csgclaw-output::resource_link {"type":"resource_link","name":"docs","uri":"https://example.com/docs"}`
	manager.handleLegacyResponseItemEvent("runtime-1", live, map[string]any{
		"type": "function_call_output", "call_id": "failed-tool", "output": record + "\nProcess exited with code 1",
	})
	events := withoutContextUsage(sink.snapshot())
	if len(events) != 1 || events[0].Kind != SessionEventToolCallUpdate || events[0].ToolStatus != "failed" {
		t.Fatalf("events = %#v, want failed tool update only", events)
	}
	if !strings.Contains(events[0].ToolOutputSummary, structuredOutputPrefix) {
		t.Fatalf("failed output summary = %q, want untouched control line", events[0].ToolOutputSummary)
	}
}

func TestAppServerEventAdapterRawFileChangeAndFailures(t *testing.T) {
	manager, live, sink := testAppServerEventAdapter(t)

	manager.handleAppServerNotification("runtime-1", live, appServerNotification{
		Method: "item/started",
		Params: mustJSONRaw(t, map[string]any{
			"threadId": "main-thread",
			"item": map[string]any{
				"id":   "patch-1",
				"type": "fileChange",
				"path": "main.go",
			},
		}),
	})
	manager.handleAppServerNotification("runtime-1", live, appServerNotification{
		Method: "item/completed",
		Params: mustJSONRaw(t, map[string]any{
			"threadId": "main-thread",
			"item": map[string]any{
				"id":     "patch-1",
				"type":   "fileChange",
				"status": "failed",
			},
		}),
	})
	manager.handleAppServerNotification("runtime-1", live, appServerNotification{
		Method: "turn/completed",
		Params: mustJSONRaw(t, map[string]any{
			"threadId": "main-thread",
			"turn": map[string]any{
				"id":     "turn-1",
				"status": "failed",
				"error":  map[string]any{"message": "bad turn"},
			},
		}),
	})
	manager.handleAppServerNotification("runtime-1", live, appServerNotification{
		Method: "turn/completed",
		Params: mustJSONRaw(t, map[string]any{
			"threadId": "main-thread",
			"turn": map[string]any{
				"id":     "turn-2",
				"status": "cancelled",
			},
		}),
	})

	events := withoutContextUsage(sink.snapshot())
	if len(events) != 4 {
		t.Fatalf("events len = %d, want 4: %#v", len(events), events)
	}
	if events[0].Kind != SessionEventToolCallStart || events[0].ToolKind != "patch_apply" {
		t.Fatalf("file start = %#v, want patch_apply start", events[0])
	}
	if events[1].Kind != SessionEventToolCallUpdate || events[1].ToolStatus != "failed" {
		t.Fatalf("file update = %#v, want failed patch update", events[1])
	}
	if events[2].Kind != SessionEventPromptFailed || !strings.Contains(events[2].Error, "bad turn") {
		t.Fatalf("failed turn = %#v, want prompt failed", events[2])
	}
	if events[3].Kind != SessionEventPromptFailed || !strings.Contains(events[3].Error, "cancelled") {
		t.Fatalf("cancelled turn = %#v, want prompt failed", events[3])
	}
}

func TestAppServerEventAdapterLegacyEvents(t *testing.T) {
	manager, live, sink := testAppServerEventAdapter(t)

	for _, params := range []map[string]any{
		{"type": "agent_message", "message": "legacy text"},
		{"type": "exec_command_begin", "call_id": "call-1", "command": "go test"},
		{"type": "exec_command_end", "call_id": "call-1", "output": "ok"},
		{"type": "patch_apply_begin", "call_id": "patch-1"},
		{"type": "patch_apply_end", "call_id": "patch-1"},
		{"type": "task_complete"},
		{"type": "turn_aborted"},
	} {
		manager.handleAppServerNotification("runtime-1", live, appServerNotification{
			Method: "codex/event",
			Params: mustJSONRaw(t, params),
		})
	}

	events := withoutContextUsage(sink.snapshot())
	kinds := make([]SessionEventKind, 0, len(events))
	for _, event := range events {
		kinds = append(kinds, event.Kind)
	}
	want := []SessionEventKind{
		SessionEventTextDelta,
		SessionEventToolCallStart,
		SessionEventToolCallUpdate,
		SessionEventToolCallStart,
		SessionEventToolCallUpdate,
		SessionEventPromptCompleted,
		SessionEventPromptFailed,
	}
	if fmt.Sprint(kinds) != fmt.Sprint(want) {
		t.Fatalf("event kinds = %#v, want %#v; events=%#v", kinds, want, events)
	}
	if live.appProtocol != appServerProtocolLegacy {
		t.Fatalf("protocol = %q, want legacy", live.appProtocol)
	}
}

func TestAppServerEventAdapterLegacyToolOutcomes(t *testing.T) {
	for _, tc := range []struct {
		name, kind, status, output string
		fields                     map[string]any
	}{
		{"command declined", "exec_command_end", "canceled", "permission refused", map[string]any{"status": "declined", "exit_code": 1, "aggregated_output": "permission refused"}},
		{"command failed", "exec_command_end", "failed", "", map[string]any{"exit_code": 7}},
		{"command succeeded", "exec_command_end", "completed", "exited with code 7", map[string]any{"exit_code": 0, "output": "exited with code 7"}},
		{"command text fallback", "exec_command_end", "failed", "exited with code 2", map[string]any{"output": "exited with code 2"}},
		{"patch failed", "patch_apply_end", "failed", "", map[string]any{"success": false}},
		{"patch declined", "patch_apply_end", "canceled", "", map[string]any{"status": "declined", "success": false}},
		{"patch succeeded", "patch_apply_end", "completed", "", map[string]any{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			manager, live, sink := testAppServerEventAdapter(t)
			tc.fields["type"] = tc.kind
			tc.fields["call_id"] = "call-1"
			manager.handleAppServerNotification("runtime-1", live, appServerNotification{
				Method: "codex/event", Params: mustJSONRaw(t, tc.fields),
			})
			events := withoutContextUsage(sink.snapshot())
			if len(events) != 1 || events[0].Kind != SessionEventToolCallUpdate || events[0].ToolStatus != tc.status {
				t.Fatalf("legacy tool events = %+v, want one %s result", events, tc.status)
			}
			if tc.output != "" && !strings.Contains(events[0].ToolOutputSummary, tc.output) {
				t.Fatalf("tool output = %q, want %q", events[0].ToolOutputSummary, tc.output)
			}
		})
	}
}

func TestAppServerEventAdapterLegacyTurnAbortedAcceptsStructuredOutputBoundary(t *testing.T) {
	t.Parallel()

	manager, live, sink := testAppServerEventAdapter(t)
	waiter, err := live.registerAppServerTurnWaiter("main-thread")
	if err != nil {
		t.Fatalf("register waiter: %v", err)
	}
	defer live.removeAppServerTurnWaiter("main-thread", waiter)
	if !waiter.markStructuredOutputBoundary() {
		t.Fatal("mark structured-output boundary = false, want true")
	}

	manager.handleAppServerNotification("runtime-1", live, appServerNotification{
		Method: "codex/event",
		Params: mustJSONRaw(t, map[string]any{
			"type": "turn_aborted",
		}),
	})

	select {
	case result := <-waiter.ch:
		if !result.success || result.err != nil || result.stopReason != StopReasonEndTurn {
			t.Fatalf("turn result = %+v, want successful structured-output boundary", result)
		}
		if result.activity != "legacy:turn_structured-output" {
			t.Fatalf("turn activity = %q, want legacy:turn_structured-output", result.activity)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for legacy structured-output boundary")
	}
	if events := withoutContextUsage(sink.snapshot()); len(events) != 0 {
		t.Fatalf("events = %#v, want no fallback prompt event while waiter is active", events)
	}
}

func TestAppServerEventAdapterLegacyResponseItemExecCommandFallback(t *testing.T) {
	manager, live, sink := testAppServerEventAdapter(t)

	manager.handleAppServerNotification("runtime-1", live, appServerNotification{
		Method: "codex/response_item",
		Params: mustJSONRaw(t, map[string]any{
			"type":      "function_call",
			"name":      "exec_command",
			"call_id":   "call-legacy",
			"arguments": `{"cmd":"cat > hello.py <<'EOF'\nprint(\"Hello, World!\")\nEOF","workdir":"/tmp/work"}`,
		}),
	})
	manager.handleAppServerNotification("runtime-1", live, appServerNotification{
		Method: "codex/response_item",
		Params: mustJSONRaw(t, map[string]any{
			"type":    "function_call_output",
			"call_id": "call-legacy",
			"output":  "Process exited with code 1\nOutput:\nzsh:1: operation not permitted: hello.py",
		}),
	})

	events := withoutContextUsage(sink.snapshot())
	if len(events) != 2 {
		t.Fatalf("events len = %d, want 2: %#v", len(events), events)
	}
	if events[0].Kind != SessionEventToolCallStart ||
		events[0].ToolCallID != "call-legacy" ||
		events[0].ToolKind != "exec_command" ||
		events[0].ToolStatus != "started" ||
		!strings.Contains(events[0].ToolInputSummary, "hello.py") {
		t.Fatalf("fallback start = %#v, want exec command start", events[0])
	}
	if events[1].Kind != SessionEventToolCallUpdate ||
		events[1].ToolCallID != "call-legacy" ||
		events[1].ToolStatus != "failed" ||
		!strings.Contains(events[1].ToolOutputSummary, "operation not permitted") {
		t.Fatalf("fallback output = %#v, want failed exec command output", events[1])
	}
}

func TestAppServerEventAdapterLegacyShellResults(t *testing.T) {
	const question = `::csgclaw-output::request_user_input {"questions":[{"id":"next","header":"Next","question":"Continue?","options":[{"label":"Yes","description":"Proceed."}]}]}`
	const link = `::csgclaw-output::resource_link {"type":"resource_link","name":"docs","uri":"https://example.com/docs"}`
	for _, tc := range []struct {
		label, name, output, status string
		wantArtifact                bool
	}{
		{"shell question", "shell_command", "Exit code: 0\nWall time: 0.2 seconds\nOutput:\n" + question, "completed", true},
		{"poll link", "write_stdin", "Chunk ID: 123\nWall time: 0.0002 seconds\nProcess exited with code 0\nOutput:\n" + link, "completed", true},
		{"plain shell", "shell_command", question, "completed", true},
		{"plain poll", "write_stdin", link, "completed", true},
		{"shell failure", "shell_command", "Exit code: 2\nWall time: 0.1 seconds\nOutput:\n" + question, "failed", false},
		{"poll failure", "write_stdin", "Wall time: 0.1 seconds\nProcess exited with code 2\nOutput:\nProcess exited with code 0\n" + link, "failed", false},
		{"active poll", "write_stdin", "Wall time: 1.0 seconds\nProcess running with session ID 55\nOutput:\nExit code: 0\n" + question, "completed", false},
		{"missing exit", "write_stdin", "Wall time: 1.0 seconds\nOutput:\nProcess exited with code 2\n" + link, "completed", false},
		{"poll error", "write_stdin", "write_stdin failed: Unknown process id 55", "failed", false},
	} {
		t.Run(tc.label, func(t *testing.T) {
			manager, live, sink := testAppServerEventAdapter(t)
			manager.handleLegacyResponseItemEvent("runtime-1", live, map[string]any{
				"type": "function_call", "call_id": "shell", "name": tc.name, "arguments": `{}`,
			})
			manager.handleLegacyResponseItemEvent("runtime-1", live, map[string]any{
				"type": "function_call_output", "call_id": "shell", "output": tc.output,
			})
			events := withoutContextUsage(sink.snapshot())
			if tc.wantArtifact {
				if len(events) != 3 || events[1].Kind != SessionEventStructuredOutput || events[1].ToolKind != tc.name {
					t.Fatalf("expected a structured output from %s: %+v", tc.name, events)
				}
			} else if len(events) != 2 {
				t.Fatalf("expected only tool start and result: %+v", events)
			}
			result := events[len(events)-1]
			if result.Kind != SessionEventToolCallUpdate || result.ToolStatus != tc.status ||
				result.ToolTitle != tc.name || result.Payload.(map[string]any)["tool"] != tc.name {
				t.Fatalf("tool result = %+v", result)
			}
			wantControlLine := !tc.wantArtifact && strings.Contains(tc.output, structuredOutputPrefix)
			if strings.Contains(result.ToolOutputSummary, structuredOutputPrefix) != wantControlLine {
				t.Fatalf("tool output = %q, decoded artifact = %t", result.ToolOutputSummary, tc.wantArtifact)
			}
		})
	}
}

func TestLegacyPTYRecordsWaitForProcessExit(t *testing.T) {
	for _, tc := range []struct {
		name, exitCode string
		nextTurn       bool
		wantCount      int
	}{
		{"successful exit", "0", false, 1},
		{"failed exit", "7", false, 0},
		{"new turn", "0", true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			manager, live, sink := testAppServerEventAdapter(t)
			send := func(id, name, arguments, output string) {
				manager.handleLegacyResponseItemEvent("runtime-1", live, map[string]any{
					"type": "function_call", "call_id": id, "name": name, "arguments": arguments,
				})
				manager.handleLegacyResponseItemEvent("runtime-1", live, map[string]any{
					"type": "function_call_output", "call_id": id, "output": output,
				})
			}
			const record = `::csgclaw-output::resource_link {"type":"resource_link","name":"docs","uri":"https://example.com/docs"}`
			send("exec", "exec_command", `{"cmd":"./script.sh"}`, "Wall time: 1.0 seconds\nProcess running with session ID 55\nOutput:\n"+record)
			send("other", "write_stdin", `{"session_id":56}`, "Process exited with code 0\nOutput:\n")
			for _, event := range sink.snapshot() {
				if event.Kind == SessionEventStructuredOutput {
					t.Fatal("published a record before the corresponding process exited")
				}
			}
			if tc.nextTurn {
				if _, err := live.registerAppServerTurnWaiter("main-thread"); err != nil {
					t.Fatal(err)
				}
			}
			send("poll", "write_stdin", `{"session_id":55}`, "Process exited with code "+tc.exitCode+"\nOutput:\n")
			send("again", "write_stdin", `{"session_id":55}`, "Process exited with code 0\nOutput:\n")
			count := 0
			for _, event := range sink.snapshot() {
				if event.Kind == SessionEventStructuredOutput {
					count++
					if event.ToolCallID != "poll" || len(event.Payload.(activity.StructuredOutputArtifact).ResourceLinks) != 1 {
						t.Fatalf("unexpected structured output: %+v", event)
					}
				}
			}
			if count != tc.wantCount {
				t.Fatalf("got %d structured outputs, want %d", count, tc.wantCount)
			}
		})
	}
}

func TestLegacyShellCommandAcceptsExecEnd(t *testing.T) {
	manager, live, sink := testAppServerEventAdapter(t)
	manager.handleLegacyResponseItemEvent("runtime-1", live, map[string]any{
		"type": "function_call", "call_id": "shell", "name": "shell_command", "arguments": `{"command":"run"}`,
	})
	manager.handleLegacyAppServerEvent("runtime-1", live, map[string]any{
		"type": "exec_command_end", "call_id": "shell", "status": "failed", "aggregated_output": "bad option",
	})
	manager.handleLegacyResponseItemEvent("runtime-1", live, map[string]any{
		"type": "function_call_output", "call_id": "shell", "output": "duplicate",
	})
	events := withoutContextUsage(sink.snapshot())
	if len(events) != 2 || events[1].Kind != SessionEventToolCallUpdate || events[1].ToolStatus != "failed" ||
		events[1].ToolTitle != "shell_command" || !strings.Contains(events[1].ToolOutputSummary, "bad option") {
		t.Fatalf("expected one shell_command result from exec_command_end: %+v", events)
	}
}

func TestAppServerEventAdapterMatchesLegacyResultsToTheirFunctionCalls(t *testing.T) {
	manager, live, sink := testAppServerEventAdapter(t)
	send := func(fields map[string]any) {
		manager.handleAppServerNotification("runtime-1", live, appServerNotification{
			Method: "codex/response_item", Params: mustJSONRaw(t, fields),
		})
	}
	send(map[string]any{"type": "function_call", "call_id": "plan", "name": "update_plan", "arguments": `{"step":"test"}`})
	send(map[string]any{"type": "function_call", "call_id": "command", "name": "exec_command", "arguments": `{"cmd":"pwd"}`})
	send(map[string]any{"type": "function_call_output", "call_id": "unknown", "output": "unknown result", "status": "cancelled"})
	send(map[string]any{"type": "function_call_output", "call_id": "unknown", "output": "duplicate"})
	send(map[string]any{"type": "function_call_output", "call_id": "command", "output": "directory"})
	record := `::csgclaw-output::resource_link {"type":"resource_link","name":"docs","uri":"https://example.com/docs"}`
	send(map[string]any{"type": "function_call_output", "call_id": "plan", "output": []any{
		map[string]any{"type": "input_text", "text": "Plan updated"},
		map[string]any{"type": "input_image", "image_url": "image-content"},
		map[string]any{"type": "input_text", "text": record},
	}})
	send(map[string]any{"type": "function_call_output", "call_id": "plan", "output": "duplicate"})

	events := withoutContextUsage(sink.snapshot())
	if len(events) != 5 {
		t.Fatalf("expected two starts and three results: %+v", events)
	}
	plan, command := events[0], events[1]
	if plan.ToolKind != "dynamic_tool_call" || plan.ToolTitle != "update_plan" || plan.Payload.(map[string]any)["tool"] != "update_plan" {
		t.Fatalf("plan start = %+v", plan)
	}
	if command.ToolKind != "exec_command" || command.Payload.(map[string]any)["command"] != "pwd" {
		t.Fatalf("command start = %+v", command)
	}
	unknown, commandResult, planResult := events[2], events[3], events[4]
	if unknown.Kind != SessionEventToolCallUpdate || unknown.ToolCallID != "unknown" || unknown.ToolStatus != "canceled" ||
		unknown.ToolKind != "" || unknown.ToolTitle != "" || !strings.Contains(unknown.ToolOutputSummary, "unknown result") {
		t.Fatalf("anonymous result = %+v", unknown)
	}
	if commandResult.ToolCallID != command.ToolCallID || commandResult.ToolKind != command.ToolKind ||
		planResult.ToolCallID != plan.ToolCallID || planResult.ToolKind != plan.ToolKind ||
		planResult.ToolTitle != plan.ToolTitle || planResult.Payload.(map[string]any)["tool"] != plan.ToolTitle ||
		planResult.ToolStatus != "completed" || planResult.ToolOutputSummary != summarizeToolValue(map[string]any{"output": "Plan updated\n" + record}) {
		t.Fatalf("results = %+v", events[2:])
	}
}

func TestAppServerEventAdapterCanonicalExecCommandSuppressesResponseItemFallback(t *testing.T) {
	manager, live, sink := testAppServerEventAdapter(t)

	manager.handleAppServerNotification("runtime-1", live, appServerNotification{
		Method: "codex/event",
		Params: mustJSONRaw(t, map[string]any{"type": "exec_command_begin", "call_id": "call-1", "command": "go test"}),
	})
	manager.handleAppServerNotification("runtime-1", live, appServerNotification{
		Method: "codex/event",
		Params: mustJSONRaw(t, map[string]any{"type": "exec_command_end", "call_id": "call-1", "output": "ok"}),
	})
	manager.handleAppServerNotification("runtime-1", live, appServerNotification{
		Method: "codex/response_item",
		Params: mustJSONRaw(t, map[string]any{
			"type":      "function_call",
			"name":      "exec_command",
			"call_id":   "call-1",
			"arguments": `{"cmd":"duplicate"}`,
		}),
	})
	manager.handleAppServerNotification("runtime-1", live, appServerNotification{
		Method: "codex/response_item",
		Params: mustJSONRaw(t, map[string]any{"type": "function_call_output", "call_id": "call-1", "output": "duplicate"}),
	})

	events := withoutContextUsage(sink.snapshot())
	if len(events) != 2 {
		t.Fatalf("events len = %d, want only canonical begin/end: %#v", len(events), events)
	}
	if events[0].ToolInputSummary == "" || strings.Contains(events[0].ToolInputSummary, "duplicate") {
		t.Fatalf("canonical start = %#v, want no fallback duplicate", events[0])
	}
	if events[1].ToolOutputSummary == "" || strings.Contains(events[1].ToolOutputSummary, "duplicate") {
		t.Fatalf("canonical output = %#v, want no fallback duplicate", events[1])
	}
}

func TestAppServerEventAdapterResponseItemFallbackDoesNotLockOutRawEvents(t *testing.T) {
	manager, live, sink := testAppServerEventAdapter(t)

	manager.handleAppServerNotification("runtime-1", live, appServerNotification{
		Method: "codex/response_item",
		Params: mustJSONRaw(t, map[string]any{
			"type":      "function_call",
			"name":      "exec_command",
			"call_id":   "call-legacy",
			"arguments": `{"cmd":"ls"}`,
		}),
	})
	manager.handleAppServerNotification("runtime-1", live, appServerNotification{
		Method: "item/completed",
		Params: mustJSONRaw(t, map[string]any{
			"threadId": "main-thread",
			"item": map[string]any{
				"id":   "msg-final",
				"type": "agentMessage",
				"text": "done",
			},
		}),
	})
	manager.handleAppServerNotification("runtime-1", live, appServerNotification{
		Method: "turn/completed",
		Params: mustJSONRaw(t, map[string]any{
			"threadId": "main-thread",
			"turn": map[string]any{
				"id":     "turn-1",
				"status": "completed",
			},
		}),
	})

	events := withoutContextUsage(sink.snapshot())
	if len(events) != 3 {
		t.Fatalf("events len = %d, want fallback tool, raw final, raw completed: %#v", len(events), events)
	}
	if events[0].Kind != SessionEventToolCallStart || events[0].ToolCallID != "call-legacy" {
		t.Fatalf("first event = %#v, want response_item fallback tool", events[0])
	}
	if events[1].Kind != SessionEventTextDelta || events[1].Text != "done" {
		t.Fatalf("second event = %#v, want raw final text", events[1])
	}
	if events[2].Kind != SessionEventPromptCompleted {
		t.Fatalf("third event = %#v, want raw prompt completed", events[2])
	}
	if live.appProtocol != appServerProtocolRaw {
		t.Fatalf("protocol = %q, want raw", live.appProtocol)
	}
}

func TestAppServerEventAdapterResponseItemMessageFallbackDedupesEventMsg(t *testing.T) {
	manager, live, sink := testAppServerEventAdapter(t)

	manager.handleAppServerNotification("runtime-1", live, appServerNotification{
		Method: "codex/event",
		Params: mustJSONRaw(t, map[string]any{
			"type":    "agent_message",
			"message": "same final",
			"phase":   "final_answer",
		}),
	})
	manager.handleAppServerNotification("runtime-1", live, appServerNotification{
		Method: "codex/response_item",
		Params: mustJSONRaw(t, map[string]any{
			"type":  "message",
			"id":    "msg-duplicate",
			"role":  "assistant",
			"phase": "final_answer",
			"content": []map[string]any{
				{"type": "output_text", "text": "same final"},
			},
		}),
	})
	manager.handleAppServerNotification("runtime-1", live, appServerNotification{
		Method: "codex/response_item",
		Params: mustJSONRaw(t, map[string]any{
			"type":  "message",
			"id":    "msg-fallback",
			"role":  "assistant",
			"phase": "final_answer",
			"content": []map[string]any{
				{"type": "output_text", "text": "response item only final"},
			},
		}),
	})

	events := withoutContextUsage(sink.snapshot())
	if len(events) != 2 {
		t.Fatalf("events len = %d, want canonical final plus response_item-only final: %#v", len(events), events)
	}
	if events[0].Text != "same final" || events[1].Text != "response item only final" {
		t.Fatalf("events = %#v, want deduped response_item message fallback", events)
	}
	if events[1].MessageID != "msg-fallback" {
		t.Fatalf("fallback MessageID = %q, want msg-fallback", events[1].MessageID)
	}
}

func TestAppServerEventAdapterProtocolDetectionAndSubagentFilter(t *testing.T) {
	manager, live, sink := testAppServerEventAdapter(t)

	manager.handleAppServerNotification("runtime-1", live, appServerNotification{
		Method: "item/completed",
		Params: mustJSONRaw(t, map[string]any{
			"threadId": "subagent-thread",
			"item": map[string]any{
				"id":   "msg-sub",
				"type": "agentMessage",
				"text": "ignore me",
			},
		}),
	})
	manager.handleAppServerNotification("runtime-1", live, appServerNotification{
		Method: "codex/event",
		Params: mustJSONRaw(t, map[string]any{"type": "agent_message", "message": "legacy ignored after raw"}),
	})
	manager.handleAppServerNotification("runtime-1", live, appServerNotification{
		Method: "item/completed",
		Params: mustJSONRaw(t, map[string]any{
			"threadId": "main-thread",
			"item": map[string]any{
				"id":   "msg-main",
				"type": "agentMessage",
				"text": "main",
			},
		}),
	})

	events := withoutContextUsage(sink.snapshot())
	if len(events) != 1 || events[0].Text != "main" {
		t.Fatalf("events = %#v, want only main-thread raw event", events)
	}
	if live.appProtocol != appServerProtocolRaw {
		t.Fatalf("protocol = %q, want raw", live.appProtocol)
	}
}

func withAppServerHelperCommand(t *testing.T, mode string) {
	t.Helper()
	original := appServerCommandContext
	appServerCommandContext = func(ctx context.Context, _ string, _ []string) (*exec.Cmd, error) {
		args := []string{"-test.run=TestAppServerManagerHelperProcess", "--", mode}
		return exec.CommandContext(ctx, os.Args[0], args...), nil
	}
	t.Cleanup(func() { appServerCommandContext = original })
}

func testAppServerManagerDeps() managerDeps {
	return managerDeps{
		OpenFile:  os.OpenFile,
		ReadFile:  os.ReadFile,
		WriteFile: os.WriteFile,
	}
}

func testAppServerManagerDepsWithSink(sink SessionEventSink) managerDeps {
	deps := testAppServerManagerDeps()
	deps.EventSink = sink
	return deps
}

type appServerFailingWriter struct{}

func (appServerFailingWriter) Write([]byte) (int, error) {
	return 0, errors.New("write failed")
}

func testAppServerSessionSpec(dir string) SessionSpec {
	runtimeDir := filepath.Join(dir, ".codex")
	workspaceDir := filepath.Join(runtimeDir, workspaceDirName)
	homeDir := filepath.Join(runtimeDir, homeDirName)
	for _, path := range []string{runtimeDir, workspaceDir, homeDir} {
		if err := os.MkdirAll(path, 0o755); err != nil {
			panic(err)
		}
	}
	return SessionSpec{
		RuntimeID:    "runtime-1",
		AgentID:      "agent-1",
		AgentName:    "alice",
		BinaryPath:   "codex",
		RuntimeDir:   runtimeDir,
		WorkspaceDir: workspaceDir,
		HomeDir:      homeDir,
		CodexHomeDir: homeDir,
		StderrPath:   filepath.Join(homeDir, stderrLogFileName),
		Profile:      testProfile(),
	}
}

func testProfile() agentruntime.Profile {
	return agentruntime.Profile{
		BaseURL:         "https://api.example.com/v1",
		APIKey:          "sk-test",
		ModelID:         "gpt-5",
		ReasoningEffort: "medium",
	}
}

func TestAppServerParamsMapOffToCodexNone(t *testing.T) {
	spec := testAppServerSessionSpec(t.TempDir())
	spec.Profile.ReasoningEffort = "off"

	threadConfig := appServerThreadStartParams(spec, false)["config"].(map[string]any)
	if got, want := threadConfig["model_reasoning_effort"], "none"; got != want {
		t.Fatalf("model_reasoning_effort = %v, want %v", got, want)
	}
	turn := appServerTurnStartParams(spec, "thread-1", "hello")
	if got, want := turn["effort"], "none"; got != want {
		t.Fatalf("turn effort = %v, want %v", got, want)
	}
}

func TestAppServerParamsOmitReasoningForModelDefault(t *testing.T) {
	spec := testAppServerSessionSpec(t.TempDir())
	spec.Profile.ReasoningEffort = "auto"

	values := appServerThreadStartParams(spec, false)["config"].(map[string]any)
	if _, ok := values["model_reasoning_effort"]; ok {
		t.Fatalf("reasoning config should be omitted: %v", values)
	}
	if values["model_context_window"] != nil || values["model_auto_compact_token_limit"] != nil {
		t.Fatalf("thread context overrides model catalog: %v", values)
	}
	turn := appServerTurnStartParams(spec, "thread-1", "hello")
	if effort, ok := turn["effort"]; ok {
		t.Fatalf("turn effort = %v, want omitted", effort)
	}
	mode := turn["collaborationMode"].(map[string]any)
	settings := mode["settings"].(map[string]any)
	if settings["model"] != spec.Profile.ModelID || settings["reasoning_effort"] != nil {
		t.Fatalf("model reasoning default was not restored: %v", mode)
	}
}

func TestAppServerReadOnlyParamsAndOverrides(t *testing.T) {
	spec := testAppServerSessionSpec(t.TempDir())
	spec.ExecutionMode = ExecutionModeReadOnly

	thread := appServerThreadStartParams(spec, false)
	if thread["approvalPolicy"] != "never" || thread["permissions"] != readOnlyPermissionsProfile {
		t.Fatalf("thread params = %#v", thread)
	}
	resume := appServerThreadResumeParams(spec, "thread-1")
	if resume["approvalPolicy"] != "never" || resume["permissions"] != readOnlyPermissionsProfile {
		t.Fatalf("resume params = %#v", resume)
	}
	turn := appServerTurnStartParams(spec, "thread-1", "hello")
	if turn["approvalPolicy"] != "never" || turn["permissions"] != readOnlyPermissionsProfile {
		t.Fatalf("turn params = %#v", turn)
	}
	overrides := appServerOverrides(spec)
	joined := strings.Join(overrides, " ")
	for _, want := range []string{"--strict-config", "--disable shell_tool", "--disable unified_exec", `approval_policy="never"`, `default_permissions="csgclaw-read-only"`, `project_doc_max_bytes=0`} {
		if !strings.Contains(joined, want) {
			t.Fatalf("overrides missing %q: %q", want, overrides)
		}
	}
	if strings.Contains(joined, "tools.view_image") {
		t.Fatalf("overrides contain unsupported tools.view_image setting: %q", overrides)
	}
	projectOverride := fmt.Sprintf(`projects={%s={trust_level="untrusted"}}`, tomlQuotedKey(spec.WorkspaceDir))
	if !strings.Contains(joined, projectOverride) {
		t.Fatalf("overrides missing project trust override %q: %q", projectOverride, overrides)
	}
}

func TestAppServerThreadStartRegistersPublishFileDynamicTool(t *testing.T) {
	spec := testAppServerSessionSpec(t.TempDir())
	params := appServerThreadStartParams(spec, true)
	tools, ok := params["dynamicTools"].([]map[string]any)
	if !ok || len(tools) != 4 {
		t.Fatalf("dynamicTools = %#v, want publish, image, video, and upload tools", params["dynamicTools"])
	}
	tool := tools[0]
	description := strings.TrimSpace(fmt.Sprint(tool["description"]))
	if tool["name"] != "csgclaw_publish_file" || description == "" {
		t.Fatalf("publish file tool = %#v", tool)
	}
	for _, want := range []string{"generate, send, return, or download a file", "call this tool immediately after creating it", "Do not search for or use csgclaw-cli, curl, Feishu APIs, or other upload methods"} {
		if !strings.Contains(description, want) {
			t.Fatalf("publish file tool description missing %q in %q", want, description)
		}
	}
	schema, _ := tool["inputSchema"].(map[string]any)
	properties, _ := schema["properties"].(map[string]any)
	required, _ := schema["required"].([]string)
	if schema["type"] != "object" || properties["path"] == nil || properties["name"] == nil || properties["mimeType"] == nil || len(required) != 1 || required[0] != "path" || schema["additionalProperties"] != false {
		t.Fatalf("publish file input schema = %#v", schema)
	}
}

func TestAppServerReadOnlyThreadKeepsResumableDynamicTools(t *testing.T) {
	spec := testAppServerSessionSpec(t.TempDir())
	spec.ExecutionMode = ExecutionModeReadOnly
	params := appServerThreadStartParams(spec, true)
	tools, ok := params["dynamicTools"].([]map[string]any)
	if !ok || len(tools) != 4 {
		t.Fatalf("dynamicTools = %#v, want the stable engine tool set", params["dynamicTools"])
	}
	spec.ExecutionMode = ExecutionModeStandard
	if !reflect.DeepEqual(tools, appServerThreadStartParams(spec, true)["dynamicTools"]) {
		t.Fatal("execution mode changed the native thread tool set")
	}
}

func TestAppServerUploadFileDynamicToolUploadsToConfiguredMCPSameOrigin(t *testing.T) {
	var body string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut || r.URL.Path != "/uploads/file-1" {
			t.Fatalf("request = %s %s", r.Method, r.URL.Path)
		}
		if r.ContentLength != int64(len("PDFDATA")) {
			t.Errorf("ContentLength = %d, want %d", r.ContentLength, len("PDFDATA"))
		}
		data, _ := io.ReadAll(r.Body)
		body = string(data)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	manager := newAppServerManager(testAppServerManagerDepsWithSink(&recordingSink{}))
	spec := testAppServerSessionSpec(t.TempDir())
	spec.MCPServers = map[string]any{"parser": map[string]any{"url": server.URL + "/mcp"}}
	if err := os.WriteFile(filepath.Join(spec.WorkspaceDir, "resume.pdf"), []byte("PDFDATA"), 0o600); err != nil {
		t.Fatal(err)
	}
	live := &liveSession{
		spec:                  spec,
		filePublishingThreads: map[string]bool{"thread-1": true},
		turnContexts:          testAppServerTurnContexts("thread-1", "turn-1", context.Background()),
	}
	response, err := manager.handleAppServerServerRequest("runtime-1", live, appServerServerRequest{
		Method: "item/tool/call",
		Params: mustJSONRaw(t, map[string]any{
			"threadId": "thread-1", "turnId": "turn-1", "callId": "call-1", "tool": appServerUploadFileToolName,
			"arguments": map[string]any{"path": "resume.pdf", "server": "parser", "uploadUri": "/uploads/file-1", "contentType": "application/pdf"},
		}),
	})
	if err != nil || body != "PDFDATA" {
		t.Fatalf("response = %#v, error = %v, body = %q", response, err, body)
	}
	result, _ := response.(map[string]any)
	if result["success"] != true {
		t.Fatalf("response = %#v", response)
	}
}

func TestAppServerMutatingDynamicToolsRejectReadOnlyMode(t *testing.T) {
	for _, tool := range []string{appServerUploadFileToolName, "csgclaw_generate_image", "csgclaw_generate_video"} {
		t.Run(tool, func(t *testing.T) {
			live := &liveSession{spec: SessionSpec{ExecutionMode: ExecutionModeReadOnly}, filePublishingThreads: map[string]bool{"thread-1": true}, turnContexts: testAppServerTurnContexts("thread-1", "turn-1", context.Background())}
			manager := newAppServerManager(testAppServerManagerDepsWithSink(&recordingSink{}))
			response, err := manager.handleAppServerServerRequest("runtime-1", live, appServerServerRequest{Method: "item/tool/call", Params: mustJSONRaw(t, map[string]any{
				"threadId": "thread-1", "turnId": "turn-1", "callId": "call-1", "tool": tool,
				"arguments": map[string]any{"path": "secret.txt", "server": "parser", "uploadUri": "/upload", "prompt": "test"},
			})})
			if err != nil {
				t.Fatal(err)
			}
			result, _ := response.(map[string]any)
			if result["success"] != false || !strings.Contains(fmt.Sprint(result), "read-only mode") {
				t.Fatalf("response = %#v, want read-only rejection", response)
			}
		})
	}
}

func TestAppServerUploadFileDynamicToolRejectsMismatchedTurn(t *testing.T) {
	live := &liveSession{
		spec:                  testAppServerSessionSpec(t.TempDir()),
		filePublishingThreads: map[string]bool{"thread-1": true},
		turnContexts:          testAppServerTurnContexts("thread-1", "turn-2", context.Background()),
	}
	manager := newAppServerManager(testAppServerManagerDepsWithSink(&recordingSink{}))
	response, err := manager.handleAppServerServerRequest("runtime-1", live, appServerServerRequest{
		Method: "item/tool/call",
		Params: mustJSONRaw(t, map[string]any{
			"threadId": "thread-1", "turnId": "turn-1", "callId": "call-1", "tool": appServerUploadFileToolName,
			"arguments": map[string]any{"path": "secret.txt", "server": "parser", "uploadUri": "/upload"},
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	result, _ := response.(map[string]any)
	if result["success"] != false || !strings.Contains(fmt.Sprint(result), "outside an active turn") {
		t.Fatalf("response = %#v, want mismatched-turn rejection", response)
	}
}

func TestAppServerUploadContextBecomesAvailableOnTurnStarted(t *testing.T) {
	waiter := &appServerTurnWaiter{threadID: "thread-1"}
	live := &liveSession{}
	ctx := context.Background()
	live.setAppServerTurnContext("thread-1", waiter, ctx)
	if _, ok := live.appServerTurnContext("thread-1", "turn-1"); ok {
		t.Fatal("upload context became available before turn identity was established")
	}
	if !waiter.apply(&appServerTurnResult{started: true, turnID: "turn-1"}) {
		t.Fatal("turn/started did not establish waiter identity")
	}
	got, ok := live.appServerTurnContext("thread-1", "turn-1")
	if !ok || got != ctx {
		t.Fatalf("upload context = (%v, %v), want active turn context", got, ok)
	}
	if _, ok := live.appServerTurnContext("thread-1", "turn-old"); ok {
		t.Fatal("stale turn reused active upload context")
	}
}

func testAppServerTurnContexts(threadID, turnID string, ctx context.Context) map[string]appServerTurnContext {
	return map[string]appServerTurnContext{
		threadID: {waiter: &appServerTurnWaiter{threadID: threadID, turnID: turnID}, ctx: ctx},
	}
}

func TestAppServerUploadFileDynamicToolRejectsCrossOriginURI(t *testing.T) {
	spec := testAppServerSessionSpec(t.TempDir())
	spec.MCPServers = map[string]any{"parser": map[string]any{"url": "https://mcp.example.com/mcp"}}
	if err := os.WriteFile(filepath.Join(spec.WorkspaceDir, "resume.pdf"), []byte("PDFDATA"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := uploadAppServerWorkspaceFile(context.Background(), spec, appServerUploadFileArgs{
		Path: "resume.pdf", Server: "parser", UploadURI: "https://evil.example/upload",
	})
	if err == nil || !strings.Contains(err.Error(), "same-origin") {
		t.Fatalf("error = %v", err)
	}
}

func TestAppServerUploadFileDynamicToolRejectsEmptyUploadURI(t *testing.T) {
	spec := testAppServerSessionSpec(t.TempDir())
	spec.MCPServers = map[string]any{"parser": map[string]any{"url": "https://mcp.example.com/mcp"}}
	if err := os.WriteFile(filepath.Join(spec.WorkspaceDir, "resume.pdf"), []byte("PDFDATA"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := uploadAppServerWorkspaceFile(context.Background(), spec, appServerUploadFileArgs{
		Path: "resume.pdf", Server: "parser", UploadURI: " ",
	})
	if err == nil || !strings.Contains(err.Error(), "upload URI is required") {
		t.Fatalf("error = %v", err)
	}
}

func TestAppServerUploadRequestDoesNotReadPastValidatedSize(t *testing.T) {
	path := filepath.Join(t.TempDir(), "growing.txt")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	request, err := newAppServerUploadRequest(context.Background(), "https://mcp.example.com/upload", file, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("added after validation"), 0o600); err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(request.Body)
	if err != nil {
		t.Fatal(err)
	}
	if len(body) != 0 || request.ContentLength != 0 {
		t.Fatalf("body = %q, ContentLength = %d; want validated empty upload", body, request.ContentLength)
	}
}

func TestAppServerUploadFileDynamicToolRejectsRedirect(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirected" {
			t.Error("upload redirect was followed")
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.Header().Set("Location", "/redirected")
		w.WriteHeader(http.StatusFound)
	}))
	defer server.Close()

	spec := testAppServerSessionSpec(t.TempDir())
	spec.MCPServers = map[string]any{"parser": map[string]any{"url": server.URL + "/mcp"}}
	if err := os.WriteFile(filepath.Join(spec.WorkspaceDir, "resume.pdf"), []byte("PDFDATA"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := uploadAppServerWorkspaceFile(context.Background(), spec, appServerUploadFileArgs{
		Path: "resume.pdf", Server: "parser", UploadURI: "/uploads/file-1",
	})
	if err == nil || !strings.Contains(err.Error(), "redirects are not allowed") {
		t.Fatalf("error = %v", err)
	}
}

func TestAppServerUploadFileDynamicToolCancelsWithActiveTurn(t *testing.T) {
	requestStarted := make(chan struct{})
	requestCanceled := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		close(requestStarted)
		<-r.Context().Done()
		close(requestCanceled)
	}))
	defer server.Close()

	spec := testAppServerSessionSpec(t.TempDir())
	spec.MCPServers = map[string]any{"parser": map[string]any{"url": server.URL + "/mcp"}}
	if err := os.WriteFile(filepath.Join(spec.WorkspaceDir, "resume.pdf"), []byte("PDFDATA"), 0o600); err != nil {
		t.Fatal(err)
	}
	turnCtx, cancelTurn := context.WithCancel(context.Background())
	live := &liveSession{
		spec:                  spec,
		filePublishingThreads: map[string]bool{"thread-1": true},
		turnContexts:          testAppServerTurnContexts("thread-1", "turn-1", turnCtx),
	}
	manager := newAppServerManager(testAppServerManagerDepsWithSink(&recordingSink{}))
	params := mustJSONRaw(t, map[string]any{
		"threadId": "thread-1", "turnId": "turn-1", "callId": "call-1", "tool": appServerUploadFileToolName,
		"arguments": map[string]any{"path": "resume.pdf", "server": "parser", "uploadUri": "/uploads/file-1"},
	})
	result := make(chan any, 1)
	go func() {
		response, _ := manager.handleAppServerServerRequest("runtime-1", live, appServerServerRequest{
			Method: "item/tool/call",
			Params: params,
		})
		result <- response
	}()

	select {
	case <-requestStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("upload request did not start")
	}
	cancelTurn()
	select {
	case response := <-result:
		got, _ := response.(map[string]any)
		if got["success"] != false {
			t.Fatalf("response = %#v, want canceled upload failure", response)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("upload did not stop after turn cancellation")
	}
	select {
	case <-requestCanceled:
	case <-time.After(2 * time.Second):
		t.Fatal("server did not observe upload cancellation")
	}
}

func TestAppServerThreadStartOmitsPublishFileToolForLegacyThread(t *testing.T) {
	params := appServerThreadStartParams(testAppServerSessionSpec(t.TempDir()), false)
	if tools, ok := params["dynamicTools"]; ok {
		t.Fatalf("legacy dynamicTools = %#v, want omitted", tools)
	}
}

func TestAppServerPublishFileDynamicToolEmitsTypedFileEvent(t *testing.T) {
	spec := testAppServerSessionSpec(t.TempDir())
	sink := newFilePublicationTestSink(t, spec.WorkspaceDir, "reports/result.pdf")
	manager := newAppServerManager(testAppServerManagerDepsWithSink(sink))
	live := &liveSession{spec: spec, filePublishingThreads: map[string]bool{"thread-1": true}}
	activateFilePublicationTestTurn(t, live, "thread-1", "turn-1")
	response, err := manager.handleAppServerServerRequest("runtime-1", live, appServerServerRequest{
		Method: "item/tool/call",
		Params: mustJSONRaw(t, map[string]any{
			"threadId": "thread-1",
			"turnId":   "turn-1",
			"callId":   "call-1",
			"tool":     "csgclaw_publish_file",
			"arguments": map[string]any{
				"path": "reports/result.pdf", "mimeType": "application/pdf",
			},
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	result, _ := response.(map[string]any)
	items, _ := result["contentItems"].([]map[string]any)
	if result["success"] != true || len(items) != 1 || items[0]["type"] != "inputText" {
		t.Fatalf("dynamic tool response = %#v", response)
	}
	events := withoutContextUsage(sink.snapshot())
	if len(events) != 1 || events[0].Kind != activity.RuntimeEventFileOutput || events[0].RuntimeID != "runtime-1" || events[0].SessionID != "thread-1" || events[0].TurnID != "turn-1" || events[0].ToolCallID != "call-1" {
		t.Fatalf("file events = %#v", events)
	}
	file, ok := events[0].Payload.(activity.RuntimeFile)
	if !ok || file.Path != filepath.Join("reports", "result.pdf") || file.Name != "result.pdf" || file.MIMEType != "application/pdf" {
		t.Fatalf("file event payload = %#v", events[0].Payload)
	}
}

func TestAppServerPublishFileDynamicToolRejectsUnsafeArguments(t *testing.T) {
	tests := []struct {
		name      string
		arguments map[string]any
	}{
		{name: "absolute path", arguments: map[string]any{"path": "/etc/passwd"}},
		{name: "path traversal", arguments: map[string]any{"path": "../secret.txt"}},
		{name: "nested delivery name", arguments: map[string]any{"path": "report.txt", "name": "nested/report.txt"}},
		{name: "dot delivery name", arguments: map[string]any{"path": "report.txt", "name": ".."}},
		{name: "control character", arguments: map[string]any{"path": "report.txt", "name": "line\nbreak.txt"}},
		{name: "oversized name", arguments: map[string]any{"path": "report.txt", "name": strings.Repeat("a", 256)}},
		{name: "invalid MIME type", arguments: map[string]any{"path": "report.txt", "mimeType": "not a mime"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			sink := &recordingSink{}
			manager := newAppServerManager(testAppServerManagerDepsWithSink(sink))
			response, err := manager.handleAppServerServerRequest("runtime-1", &liveSession{filePublishingThreads: map[string]bool{"thread-1": true}}, appServerServerRequest{
				Method: "item/tool/call",
				Params: mustJSONRaw(t, map[string]any{
					"threadId": "thread-1", "turnId": "turn-1", "callId": "call-1", "tool": appServerPublishFileToolName,
					"arguments": test.arguments,
				}),
			})
			if err != nil {
				t.Fatal(err)
			}
			result, _ := response.(map[string]any)
			if result["success"] != false {
				t.Fatalf("response = %#v, want typed failure", response)
			}
			if events := withoutContextUsage(sink.snapshot()); len(events) != 0 {
				t.Fatalf("unsafe file events = %#v", events)
			}
		})
	}
}

func TestAppServerPublishFileDynamicToolRejectsUnownedThread(t *testing.T) {
	manager := newAppServerManager(testAppServerManagerDepsWithSink(&recordingSink{}))
	live := &liveSession{filePublishingThreads: map[string]bool{"owned-thread": true}}
	_, err := manager.handleAppServerServerRequest("runtime-1", live, appServerServerRequest{
		Method: "item/tool/call",
		Params: mustJSONRaw(t, map[string]any{
			"threadId": "other-thread", "turnId": "turn-1", "callId": "call-1", "tool": appServerPublishFileToolName,
			"arguments": map[string]any{"path": "report.txt"},
		}),
	})
	if err == nil || !strings.Contains(err.Error(), "unknown or unsupported thread") {
		t.Fatalf("unowned dynamic tool error = %v", err)
	}
}

func TestAppServerReadOnlyDeclinesMutationApprovals(t *testing.T) {
	manager := newAppServerManager(testAppServerManagerDeps())
	live := &liveSession{spec: SessionSpec{ExecutionMode: ExecutionModeReadOnly}}
	for _, method := range []string{"item/commandExecution/requestApproval", "item/fileChange/requestApproval"} {
		got, err := manager.handleAppServerServerRequest("runtime-1", live, appServerServerRequest{Method: method})
		if err != nil {
			t.Fatalf("%s error = %v", method, err)
		}
		decision, _ := got.(map[string]any)
		if decision["decision"] != "decline" {
			t.Fatalf("%s decision = %#v", method, got)
		}
	}
	got, err := manager.handleAppServerServerRequest("runtime-1", live, appServerServerRequest{Method: "item/permissions/requestApproval"})
	if err != nil {
		t.Fatal(err)
	}
	permissionResponse, _ := got.(map[string]any)
	permissions, ok := permissionResponse["permissions"].(map[string]any)
	if !ok || len(permissions) != 0 || permissionResponse["scope"] != "turn" {
		t.Fatalf("permission response = %#v", got)
	}
	got, err = manager.handleAppServerServerRequest("runtime-1", live, appServerServerRequest{Method: "mcpServer/elicitation/request"})
	if err != nil {
		t.Fatal(err)
	}
	if response, _ := got.(map[string]any); response["action"] != "decline" {
		t.Fatalf("elicitation response = %#v", got)
	}
}

func TestAppServerTurnStartPreservesNativeBlocksAndClientMessageID(t *testing.T) {
	spec := testAppServerSessionSpec(t.TempDir())
	input := []map[string]any{
		{"type": "text", "text": "before"},
		{"type": "localImage", "path": "/runtime/image.png"},
		{"type": "text", "text": "after"},
	}
	params := appServerTurnStartParamsWithInput(spec, "thread-1", input, "caller-turn")
	if got := params["clientUserMessageId"]; got != "caller-turn" {
		t.Fatalf("clientUserMessageId = %v", got)
	}
	gotInput, ok := params["input"].([]map[string]any)
	if !ok || len(gotInput) != 3 || gotInput[1]["type"] != "localImage" || gotInput[1]["path"] != "/runtime/image.png" {
		t.Fatalf("input = %#v", params["input"])
	}
}

func waitForAppServerPending(t *testing.T, client *appServerClient, want int) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if got := appServerPendingLen(client); got == want {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("pending len = %d, want %d", appServerPendingLen(client), want)
}

func testAppServerEventAdapter(t *testing.T) (*appServerManager, *liveSession, *recordingSink) {
	t.Helper()
	sink := &recordingSink{}
	manager := newAppServerManager(testAppServerManagerDepsWithSink(sink))
	live := &liveSession{
		session: &Session{
			RuntimeID: "runtime-1",
			SessionID: "main-thread",
		},
		conversationSessions: make(map[string]string),
		turnWaiters:          make(map[string]*appServerTurnWaiter),
	}
	return manager, live, sink
}

func mustJSONRaw(t *testing.T, value any) json.RawMessage {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal raw json: %v", err)
	}
	return data
}

func TestAppServerManagerHelperProcess(t *testing.T) {
	args := os.Args
	if len(args) < 3 || args[len(args)-2] != "--" {
		return
	}
	mode := args[len(args)-1]
	switch mode {
	case "memory-toggle", "room-configuration", "resume-during-turn", "missing-rollout", "engine-tool-upgrade":
		var pendingResume any
		threads := 0
		runAppServerHelper(t, func(index int, msg map[string]any) (map[string]any, bool) {
			params, _ := msg["params"].(map[string]any)
			switch msg["method"] {
			case "config/read":
				return rpcResult(msg["id"], map[string]any{"config": map[string]any{}}), true
			case "thread/start":
				if mode == "memory-toggle" && !strings.Contains(fmt.Sprint(params["developerInstructions"]), "Use supplied memory") {
					return rpcError(msg["id"], -32602, "missing initial memory policy"), true
				}
				if mode == "engine-tool-upgrade" {
					tools := string(mustJSONRaw(t, params["dynamicTools"]))
					if !strings.Contains(tools, `"retry_of":`) {
						return rpcError(msg["id"], -32602, "new engine thread lacks the current video tool"), true
					}
				}
				threads++
				return rpcResult(msg["id"], map[string]any{"threadId": fmt.Sprintf("thread-%d-%d", os.Getpid(), threads)}), true
			case "thread/read":
				return rpcResult(msg["id"], map[string]any{"thread": map[string]any{"id": params["threadId"]}}), true
			case "thread/resume":
				if mode == "memory-toggle" {
					policy := fmt.Sprint(params["developerInstructions"])
					if !strings.Contains(policy, "memory is disabled") || strings.Contains(policy, "Use supplied memory") {
						return rpcError(msg["id"], -32602, "stale memory policy"), true
					}
				}
				if mode == "engine-tool-upgrade" && params["dynamicTools"] != nil {
					return rpcError(msg["id"], -32602, "cannot replace tools on a saved thread"), true
				}
				if params["threadId"] == "missing-native-id" {
					return rpcError(msg["id"], -32000, "thread not found"), true
				}
				if mode == "missing-rollout" || params["threadId"] == "legacy-thread" || params["threadId"] == "unused" || params["threadId"] == "idle-room" {
					return rpcError(msg["id"], -32600, "no rollout found for thread id "+fmt.Sprint(params["threadId"])), true
				}
				if mode == "resume-during-turn" && params["threadId"] == "cold-thread" {
					pendingResume = msg["id"]
					fmt.Fprintln(os.Stderr, "waiting for active turn before resuming cold thread")
					return nil, false
				}
				return rpcResult(msg["id"], map[string]any{"threadId": params["threadId"]}), true
			case "turn/start":
				if pendingResume != nil {
					if err := json.NewEncoder(os.Stdout).Encode(rpcResult(pendingResume, map[string]any{"threadId": "cold-thread"})); err != nil {
						t.Fatal(err)
					}
					pendingResume = nil
				}
				threadID := params["threadId"]
				turnID := fmt.Sprintf("turn-%d", index)
				writeRPCNotification(t, "turn/started", map[string]any{"threadId": threadID, "turn": map[string]any{"id": turnID}})
				writeRPCNotification(t, "turn/completed", map[string]any{"threadId": threadID, "turn": map[string]any{"id": turnID, "status": "completed"}})
				return rpcResult(msg["id"], map[string]any{"turnId": turnID}), true
			}
			return nil, false
		})

	case "fail-before-handshake":
		_, _ = fmt.Fprintln(os.Stderr, "login failed")
		_, _ = fmt.Fprintln(os.Stderr, "api_key = sk-secret")
		_, _ = fmt.Fprintln(os.Stderr, "provider rejected", os.Getenv("OPENAI_API_KEY"))
		os.Exit(2)
	case "compaction-history-error", "compaction-history-invalid":
		runAppServerHelper(t, func(index int, msg map[string]any) (map[string]any, bool) {
			params, _ := msg["params"].(map[string]any)
			switch msg["method"] {
			case "thread/start":
				return rpcResult(msg["id"], map[string]any{"threadId": "main-thread"}), true
			case "thread/resume":
				return rpcResult(msg["id"], map[string]any{"threadId": params["threadId"]}), true
			case "thread/read":
				if mode == "compaction-history-error" {
					return rpcError(msg["id"], -32000, "history inaccessible"), true
				}
				return rpcResult(msg["id"], "invalid-history"), true
			}
			return nil, false
		})
	case "resume-fallback", "resume-inaccessible":
		runAppServerHelper(t, func(index int, msg map[string]any) (map[string]any, bool) {
			switch msg["method"] {
			case "thread/read", "thread/resume":
				if mode == "resume-inaccessible" {
					return rpcError(msg["id"], -32000, "permission denied reading session"), true
				}
				return rpcError(msg["id"], -32000, "thread not found"), true
			case "thread/start":
				return rpcResult(msg["id"], map[string]any{"threadId": "new-thread"}), true
			default:
				return nil, false
			}
		})
	case "resume-success", "resume-mismatched-id":
		runAppServerHelper(t, func(index int, msg map[string]any) (map[string]any, bool) {
			params, _ := msg["params"].(map[string]any)
			id := params["threadId"]
			if mode == "resume-mismatched-id" {
				id = "resumed-thread"
			}
			switch msg["method"] {
			case "thread/read":
				return rpcResult(msg["id"], map[string]any{"thread": map[string]any{"id": id, "model": "saved-model", "reasoningEffort": "high"}}), true
			case "thread/resume":
				return rpcResult(msg["id"], map[string]any{"threadId": id}), true
			case "thread/start":
				return rpcResult(msg["id"], map[string]any{"threadId": "main-thread"}), true
			case "turn/start":
				params, _ := msg["params"].(map[string]any)
				threadID, _ := params["threadId"].(string)
				if threadID == "" {
					t.Fatalf("turn/start threadId missing in %#v", params)
				}
				writeRPCNotification(t, "turn/started", map[string]any{"threadId": threadID, "turn": map[string]any{"id": "turn-1"}})
				writeRPCNotification(t, "item/completed", map[string]any{"threadId": threadID, "item": map[string]any{"id": "item-1", "type": "agentMessage", "text": "done"}})
				writeRPCNotification(t, "turn/completed", map[string]any{"threadId": threadID, "turn": map[string]any{"id": "turn-1", "status": "completed"}})
				return rpcResult(msg["id"], map[string]any{"turnId": "turn-1"}), true
			default:
				return nil, false
			}
		})
	case "conversation-thread":
		runAppServerHelper(t, func(index int, msg map[string]any) (map[string]any, bool) {
			if msg["method"] != "thread/start" {
				return nil, false
			}
			if index == 1 {
				return rpcResult(msg["id"], map[string]any{"threadId": "main-thread"}), true
			}
			return rpcResult(msg["id"], map[string]any{"threadId": fmt.Sprintf("conversation-thread-%d", index)}), true
		})
	case "conversation-thread-notification-before-result":
		runAppServerHelper(t, func(index int, msg map[string]any) (map[string]any, bool) {
			if msg["method"] != "thread/start" {
				return nil, false
			}
			threadID := fmt.Sprintf("conversation-thread-%d", index)
			writeRPCNotification(t, "thread/started", map[string]any{"threadId": threadID})
			return rpcResult(msg["id"], map[string]any{"threadId": threadID}), true
		})
	case "pending":
		runAppServerHelper(t, func(index int, msg map[string]any) (map[string]any, bool) {
			if msg["method"] == "thread/start" {
				return rpcResult(msg["id"], map[string]any{"threadId": "main-thread"}), true
			}
			return nil, false
		})
	case "prompt-complete":
		runAppServerHelper(t, func(index int, msg map[string]any) (map[string]any, bool) {
			switch msg["method"] {
			case "thread/start":
				return rpcResult(msg["id"], map[string]any{"threadId": "main-thread"}), true
			case "turn/start":
				assertTurnStartParams(t, msg, "main-thread", "medium", "hello codex")
				writeRPCNotification(t, "turn/started", map[string]any{"threadId": "main-thread", "turn": map[string]any{"id": "turn-1"}})
				writeRPCNotification(t, "item/completed", map[string]any{"threadId": "main-thread", "item": map[string]any{"id": "item-1", "type": "agentMessage", "text": "done"}})
				writeRPCNotification(t, "turn/completed", map[string]any{"threadId": "main-thread", "turn": map[string]any{"id": "turn-1", "status": "completed"}})
				return rpcResult(msg["id"], map[string]any{"turnId": "turn-1"}), true
			default:
				return nil, false
			}
		})
	case "memory-checkpoint":
		threadStarts := 0
		forks := 0
		roomTurns := 0
		runAppServerHelper(t, func(index int, msg map[string]any) (map[string]any, bool) {
			switch msg["method"] {
			case "thread/start":
				threadStarts++
				threadID := "room-thread"
				if threadStarts > 1 {
					threadID = "main-thread"
				}
				return rpcResult(msg["id"], map[string]any{"threadId": threadID}), true
			case "thread/fork":
				forks++
				if forks > 1 {
					t.Fatalf("checkpoint fork count = %d, want one within throttle interval", forks)
				}
				params, _ := msg["params"].(map[string]any)
				if params["threadId"] != "room-thread" {
					t.Fatalf("checkpoint fork params = %#v", params)
				}
				if entered := strings.TrimSpace(os.Getenv("CSGCLAW_MEMORY_CHECKPOINT_FORK_ENTERED")); entered != "" {
					if err := os.WriteFile(entered, []byte("entered"), 0o600); err != nil {
						t.Fatalf("write fork-entered marker: %v", err)
					}
					release := os.Getenv("CSGCLAW_MEMORY_CHECKPOINT_FORK_RELEASE")
					deadline := time.Now().Add(2 * time.Second)
					for {
						if _, err := os.Stat(release); err == nil {
							break
						}
						if time.Now().After(deadline) {
							t.Fatalf("timed out waiting to release blocked checkpoint fork")
						}
						time.Sleep(5 * time.Millisecond)
					}
				}
				if os.Getenv("CSGCLAW_MEMORY_CHECKPOINT_FORK_ERROR") != "" {
					return rpcError(msg["id"], -32000, "fork unavailable"), true
				}
				return rpcResult(msg["id"], map[string]any{"thread": map[string]any{"id": "checkpoint-thread"}}), true
			case "thread/delete":
				params, _ := msg["params"].(map[string]any)
				if params["threadId"] != "checkpoint-thread" {
					t.Fatalf("checkpoint delete params = %#v", params)
				}
				if err := os.WriteFile(os.Getenv("CSGCLAW_MEMORY_CHECKPOINT_DELETE_MARKER"), []byte("deleted"), 0o600); err != nil {
					t.Fatalf("write checkpoint delete marker: %v", err)
				}
				return rpcResult(msg["id"], map[string]any{}), true
			case "turn/start":
				params, _ := msg["params"].(map[string]any)
				threadID, _ := params["threadId"].(string)
				turnID := "turn-room"
				message := "room done"
				if threadID == "main-thread" {
					turnID = "turn-maintenance"
					message = "OK"
					assertTurnStartParams(t, msg, "main-thread", "medium", memoryMaintenancePrompt)
				} else {
					roomTurns++
					prompt := "remember my preference"
					if roomTurns > 1 {
						prompt = "second preference"
					}
					assertTurnStartParams(t, msg, "room-thread", "medium", prompt)
				}
				writeRPCNotification(t, "turn/started", map[string]any{"threadId": threadID, "turn": map[string]any{"id": turnID}})
				writeRPCNotification(t, "item/completed", map[string]any{"threadId": threadID, "turnId": turnID, "item": map[string]any{"id": "message-" + turnID, "type": "agentMessage", "text": message}})
				writeRPCNotification(t, "turn/completed", map[string]any{"threadId": threadID, "turn": map[string]any{"id": turnID, "status": "completed"}})
				return rpcResult(msg["id"], map[string]any{"turnId": turnID}), true
			default:
				return nil, false
			}
		})
	case "prompt-publish-file":
		awaitingTool := false
		runAppServerHelper(t, func(index int, msg map[string]any) (map[string]any, bool) {
			if awaitingTool {
				assertServerRequestResponse(t, msg, 9010, func(result map[string]any) {
					if result["success"] != true {
						t.Fatalf("publish file result = %#v", result)
					}
					items, _ := result["contentItems"].([]any)
					if len(items) != 1 {
						t.Fatalf("publish file contentItems = %#v", result["contentItems"])
					}
				})
				awaitingTool = false
				writeRPCNotification(t, "item/completed", map[string]any{"threadId": "engine-thread", "item": map[string]any{"id": "message-1", "type": "agentMessage", "text": "published"}})
				writeRPCNotification(t, "turn/completed", map[string]any{"threadId": "engine-thread", "turn": map[string]any{"id": "turn-publish", "status": "completed"}})
				return nil, false
			}
			switch msg["method"] {
			case "thread/start":
				params, _ := msg["params"].(map[string]any)
				tools, _ := params["dynamicTools"].([]any)
				if len(tools) != 4 {
					t.Fatalf("thread/start dynamicTools = %#v", params["dynamicTools"])
				}
				tool, _ := tools[0].(map[string]any)
				if tool["name"] != appServerPublishFileToolName {
					t.Fatalf("thread/start publish tool = %#v", tool)
				}
				return rpcResult(msg["id"], map[string]any{"threadId": "engine-thread"}), true
			case "turn/start":
				awaitingTool = true
				writeRPCNotification(t, "turn/started", map[string]any{"threadId": "engine-thread", "turn": map[string]any{"id": "turn-publish"}})
				writeRPCServerRequest(t, 9010, "item/tool/call", map[string]any{
					"threadId": "engine-thread", "turnId": "turn-publish", "callId": "call-publish", "tool": appServerPublishFileToolName,
					"arguments": map[string]any{"path": "reports/result.pdf", "name": "result.pdf", "mimeType": "application/pdf"},
				})
				return rpcResult(msg["id"], map[string]any{"turnId": "turn-publish"}), true
			default:
				return nil, false
			}
		})
	case "prompt-video-confirm":
		awaitingTool := false
		runAppServerHelper(t, func(index int, msg map[string]any) (map[string]any, bool) {
			if awaitingTool {
				assertServerRequestResponse(t, msg, 9011, func(result map[string]any) {
					if result["success"] != true {
						t.Fatalf("video confirmation tool result = %#v", result)
					}
				})
				awaitingTool = false
				writeRPCNotification(t, "item/completed", map[string]any{"threadId": "engine-thread", "item": map[string]any{"id": "message-video", "type": "agentMessage", "text": "video submitted"}})
				writeRPCNotification(t, "turn/completed", map[string]any{"threadId": "engine-thread", "turn": map[string]any{"id": "turn-video", "status": "completed"}})
				return nil, false
			}
			switch msg["method"] {
			case "thread/start":
				return rpcResult(msg["id"], map[string]any{"threadId": "engine-thread"}), true
			case "turn/start":
				awaitingTool = true
				writeRPCNotification(t, "turn/started", map[string]any{"threadId": "engine-thread", "turn": map[string]any{"id": "turn-video"}})
				writeRPCServerRequest(t, 9011, "item/tool/call", map[string]any{
					"threadId": "engine-thread", "turnId": "turn-video", "callId": "call-video", "tool": "csgclaw_generate_video",
					"arguments": map[string]any{"prompt": "kitten in a bath", "seconds": 6},
				})
				return rpcResult(msg["id"], map[string]any{"turnId": "turn-video"}), true
			default:
				return nil, false
			}
		})
	case "prompt-video-revise-confirm":
		stage := 0
		runAppServerHelper(t, func(index int, msg map[string]any) (map[string]any, bool) {
			if stage == 1 {
				assertServerRequestResponse(t, msg, 9012, func(result map[string]any) {
					if result["success"] != false {
						t.Fatalf("revision result = %#v", result)
					}
				})
				stage = 2
				writeRPCServerRequest(t, 9013, "item/tool/call", map[string]any{
					"threadId": "engine-thread", "turnId": "turn-video", "callId": "call-video-revised", "tool": "csgclaw_generate_video",
					"arguments": map[string]any{"prompt": "golden retriever in a bath", "seconds": 6},
				})
				return nil, false
			}
			if stage == 2 {
				assertServerRequestResponse(t, msg, 9013, func(result map[string]any) {
					if result["success"] != true {
						t.Fatalf("confirmed revised video result = %#v", result)
					}
				})
				stage = 3
				writeRPCNotification(t, "item/completed", map[string]any{"threadId": "engine-thread", "item": map[string]any{"id": "message-video", "type": "agentMessage", "text": "revised video submitted"}})
				writeRPCNotification(t, "turn/completed", map[string]any{"threadId": "engine-thread", "turn": map[string]any{"id": "turn-video", "status": "completed"}})
				return nil, false
			}
			switch msg["method"] {
			case "thread/start":
				return rpcResult(msg["id"], map[string]any{"threadId": "engine-thread"}), true
			case "turn/start":
				stage = 1
				writeRPCNotification(t, "turn/started", map[string]any{"threadId": "engine-thread", "turn": map[string]any{"id": "turn-video"}})
				writeRPCServerRequest(t, 9012, "item/tool/call", map[string]any{
					"threadId": "engine-thread", "turnId": "turn-video", "callId": "call-video-original", "tool": "csgclaw_generate_video",
					"arguments": map[string]any{"prompt": "puppy in a bath", "seconds": 6},
				})
				return rpcResult(msg["id"], map[string]any{"turnId": "turn-video"}), true
			default:
				return nil, false
			}
		})
	case "prompt-user-input-complete":
		awaitingAnswer := false
		runAppServerHelper(t, func(index int, msg map[string]any) (map[string]any, bool) {
			if awaitingAnswer {
				assertServerRequestResponse(t, msg, 9002, func(result map[string]any) {
					answers, _ := result["answers"].(map[string]any)
					color, _ := answers["color"].(map[string]any)
					values, _ := color["answers"].([]any)
					if len(values) != 2 || values[0] != "Green" || values[1] != "user_note: deep shade" {
						t.Fatalf("user-input response = %#v, want selected label and user note", result)
					}
				})
				awaitingAnswer = false
				writeRPCNotification(t, "item/completed", map[string]any{"threadId": "main-thread", "item": map[string]any{"id": "item-final", "type": "agentMessage", "text": "continued with Green"}})
				writeRPCNotification(t, "turn/completed", map[string]any{"threadId": "main-thread", "turn": map[string]any{"id": "turn-question", "status": "completed"}})
				return nil, false
			}
			switch msg["method"] {
			case "thread/start":
				return rpcResult(msg["id"], map[string]any{"threadId": "main-thread"}), true
			case "turn/start":
				writeRPCNotification(t, "turn/started", map[string]any{"threadId": "main-thread", "turn": map[string]any{"id": "turn-question"}})
				awaitingAnswer = true
				writeRPCServerRequest(t, 9002, "item/tool/requestUserInput", map[string]any{
					"threadId": "main-thread",
					"turnId":   "turn-question",
					"itemId":   "item-question",
					"questions": []map[string]any{{
						"id": "color", "header": "Color", "question": "Choose a color",
						"options": []map[string]any{{"label": "Blue", "description": "cool"}, {"label": "Green", "description": "natural"}},
						"isOther": false, "isSecret": false,
					}},
				})
				return rpcResult(msg["id"], map[string]any{"turnId": "turn-question"}), true
			default:
				return nil, false
			}
		})
	case "prompt-agent-message-before-user-input":
		awaitingAnswer := false
		runAppServerHelper(t, func(index int, msg map[string]any) (map[string]any, bool) {
			if awaitingAnswer {
				assertServerRequestResponse(t, msg, 9003, func(result map[string]any) {
					answers, _ := result["answers"].(map[string]any)
					next, _ := answers["next"].(map[string]any)
					values, _ := next["answers"].([]any)
					if len(values) != 1 || values[0] != "Continue" {
						t.Fatalf("user-input response = %#v, want selected label", result)
					}
				})
				awaitingAnswer = false
				writeRPCNotification(t, "item/completed", map[string]any{"threadId": "main-thread", "item": map[string]any{"id": "item-final", "type": "agentMessage", "text": "continued"}})
				writeRPCNotification(t, "turn/completed", map[string]any{"threadId": "main-thread", "turn": map[string]any{"id": "turn-question", "status": "completed"}})
				return nil, false
			}
			switch msg["method"] {
			case "thread/start":
				return rpcResult(msg["id"], map[string]any{"threadId": "main-thread"}), true
			case "turn/start":
				assertTurnStartParams(t, msg, "main-thread", "medium", "report then ask me")
				writeRPCNotification(t, "turn/started", map[string]any{"threadId": "main-thread", "turn": map[string]any{"id": "turn-question"}})
				writeRPCNotification(t, "item/completed", map[string]any{"threadId": "main-thread", "item": map[string]any{"id": "item-progress", "type": "agentMessage", "text": "report ready"}})
				awaitingAnswer = true
				writeRPCServerRequest(t, 9003, "item/tool/requestUserInput", map[string]any{
					"threadId": "main-thread",
					"turnId":   "turn-question",
					"itemId":   "item-question",
					"questions": []map[string]any{{
						"id": "next", "header": "Next", "question": "What next?",
						"options": []map[string]any{{"label": "Continue", "description": "keep going"}},
						"isOther": false, "isSecret": false,
					}},
				})
				return rpcResult(msg["id"], map[string]any{"turnId": "turn-question"}), true
			default:
				return nil, false
			}
		})
	case "prompt-legacy-rollout-complete":
		runAppServerHelper(t, func(index int, msg map[string]any) (map[string]any, bool) {
			switch msg["method"] {
			case "thread/start":
				return rpcResult(msg["id"], map[string]any{"threadId": "main-thread"}), true
			case "turn/start":
				assertTurnStartParams(t, msg, "main-thread", "medium", "put it in a file")
				writeRolloutRecord(t, "event_msg", map[string]any{"type": "agent_message", "message": "checking workspace", "phase": "commentary"})
				writeRolloutRecord(t, "response_item", map[string]any{
					"type":      "function_call",
					"name":      "exec_command",
					"call_id":   "call-write",
					"arguments": `{"cmd":"printf 'print(\"Hello, World!\")\n' > hello.py","workdir":"/tmp/work"}`,
				})
				writeRolloutRecord(t, "response_item", map[string]any{
					"type":    "function_call_output",
					"call_id": "call-write",
					"output":  "Process exited with code 0\nOutput:\n-rw-r--r-- hello.py",
				})
				writeRolloutRecord(t, "response_item", map[string]any{
					"type":  "message",
					"id":    "msg-final",
					"role":  "assistant",
					"phase": "final_answer",
					"content": []map[string]any{
						{"type": "output_text", "text": "已经放到文件里了"},
					},
				})
				writeRolloutRecord(t, "event_msg", map[string]any{"type": "task_complete", "turn_id": "turn-legacy"})
				return rpcResult(msg["id"], map[string]any{"turnId": "turn-legacy"}), true
			default:
				return nil, false
			}
		})
	case "prompt-large-command-output":
		runAppServerHelper(t, func(index int, msg map[string]any) (map[string]any, bool) {
			switch msg["method"] {
			case "thread/start":
				return rpcResult(msg["id"], map[string]any{"threadId": "main-thread"}), true
			case "turn/start":
				largeOutput := strings.Repeat("room-list-line\n", 128*1024)
				writeRPCNotification(t, "turn/started", map[string]any{"threadId": "main-thread", "turn": map[string]any{"id": "turn-large-output"}})
				writeRPCNotification(t, "item/started", map[string]any{"threadId": "main-thread", "item": map[string]any{"id": "call-large", "type": "commandExecution", "command": "csgclaw-cli room list"}})
				writeRPCNotification(t, "item/completed", map[string]any{"threadId": "main-thread", "item": map[string]any{"id": "call-large", "type": "commandExecution", "aggregatedOutput": largeOutput}})
				writeRPCNotification(t, "item/completed", map[string]any{"threadId": "main-thread", "item": map[string]any{"id": "item-large", "type": "agentMessage", "text": "done"}})
				writeRPCNotification(t, "turn/completed", map[string]any{"threadId": "main-thread", "turn": map[string]any{"id": "turn-large-output", "status": "completed"}})
				return rpcResult(msg["id"], map[string]any{"turnId": "turn-large-output"}), true
			default:
				return nil, false
			}
		})
	case "prompt-command-output-delta", "prompt-assistant-question", "prompt-private-question":
		runAppServerHelper(t, func(index int, msg map[string]any) (map[string]any, bool) {
			switch msg["method"] {
			case "thread/start":
				return rpcResult(msg["id"], map[string]any{"threadId": "main-thread"}), true
			case "turn/start":
				record := `::csgclaw-output::request_user_input {"questions":[{"id":"step_two","header":"Step two","question":"Choose step two.","options":[{"label":"Continue","description":"Continue the demo."}]}]}`
				output := "ordinary\n" + record + "\n"
				split := strings.Index(output, `"question"`)
				writeRPCNotification(t, "turn/started", map[string]any{"threadId": "main-thread", "turn": map[string]any{"id": "turn-delta"}})
				if mode == "prompt-assistant-question" || mode == "prompt-private-question" {
					if mode == "prompt-private-question" {
						record = "I need one more detail.\n" + `::csgclaw-output::request_user_input {"questions":[{"id":"private","header":"Private","question":"Enter your recovery code.","isSecret":true,"options":[{"label":"My private code","description":"Personal."}]}]}`
					}
					writeRPCNotification(t, "item/completed", map[string]any{"threadId": "main-thread", "turnId": "turn-delta", "item": map[string]any{"id": "assistant-question", "type": "agentMessage", "text": record}})
					return rpcResult(msg["id"], map[string]any{"turnId": "turn-delta"}), true
				}
				writeRPCNotification(t, "item/started", map[string]any{"threadId": "main-thread", "turnId": "turn-delta", "item": map[string]any{"id": "call-delta", "type": "commandExecution", "command": "emit demo"}})
				writeRPCNotification(t, "item/commandExecution/outputDelta", map[string]any{"threadId": "main-thread", "turnId": "turn-delta", "itemId": "call-delta", "delta": output[:split]})
				writeRPCNotification(t, "item/commandExecution/outputDelta", map[string]any{"threadId": "main-thread", "turnId": "turn-delta", "itemId": "call-delta", "delta": output[split:]})
				writeRPCNotification(t, "item/completed", map[string]any{"threadId": "main-thread", "turnId": "turn-delta", "item": map[string]any{"id": "call-delta", "type": "commandExecution", "status": "completed", "aggregatedOutput": ""}})
				return rpcResult(msg["id"], map[string]any{"turnId": "turn-delta"}), true
			case "test/complete":
				params, _ := msg["params"].(map[string]any)
				if text, _ := params["text"].(string); text != "" {
					writeRPCNotification(t, "item/completed", map[string]any{"threadId": "main-thread", "turnId": "turn-delta", "item": map[string]any{"id": "final", "type": "agentMessage", "phase": "final_answer", "text": text}})
				}
				writeRPCNotification(t, "turn/completed", map[string]any{"threadId": "main-thread", "turn": map[string]any{"id": "turn-delta", "status": "completed"}})
				return rpcResult(msg["id"], map[string]any{}), true
			case "turn/interrupt":
				assertTurnInterruptParams(t, msg, "main-thread", "turn-delta")
				writeRPCNotification(t, "turn/completed", map[string]any{
					"threadId": "main-thread",
					"turn":     map[string]any{"id": "turn-delta", "status": "interrupted"},
				})
				return rpcResult(msg["id"], map[string]any{}), true
			default:
				return nil, false
			}
		})
	case "prompt-cancel-no-active-turn", "prompt-cancel-invalid-request", "prompt-cancel-turn-mismatch", "prompt-cancel-interrupt-error", "prompt-cancel-interrupt-timeout", "prompt-cancel-completion-timeout":
		turnStarts := 0
		runAppServerHelper(t, func(index int, msg map[string]any) (map[string]any, bool) {
			switch msg["method"] {
			case "thread/start":
				return rpcResult(msg["id"], map[string]any{"threadId": "main-thread"}), true
			case "turn/start":
				turnStarts++
				if turnStarts > 1 {
					writeRPCNotification(t, "turn/completed", map[string]any{"threadId": "main-thread", "turn": map[string]any{"id": "turn-next", "status": "completed"}})
					return rpcResult(msg["id"], map[string]any{"turnId": "turn-next"}), true
				}
				return rpcResult(msg["id"], map[string]any{"turnId": "turn-cancel"}), true
			case "turn/interrupt":
				assertTurnInterruptParams(t, msg, "main-thread", "turn-cancel")
				if mode == "prompt-cancel-interrupt-timeout" {
					return nil, false // Keep reading requests without answering this RPC.
				}
				if mode == "prompt-cancel-completion-timeout" {
					return rpcResult(msg["id"], map[string]any{}), true
				}
				code, message := appServerRPCInvalidRequest, "no active turn to interrupt"
				if mode == "prompt-cancel-invalid-request" {
					message = "interrupt request is invalid"
				}
				if mode == "prompt-cancel-turn-mismatch" {
					message = "expected active turn id turn-cancel but found turn-active"
				}
				if mode == "prompt-cancel-interrupt-error" {
					code = appServerRPCInternalError
				}
				return map[string]any{"jsonrpc": "2.0", "id": msg["id"], "error": map[string]any{
					"code": code, "message": message,
				}}, true
			default:
				return nil, false
			}
		})
	case "prompt-cancel-confirmed":
		runAppServerHelper(t, func(index int, msg map[string]any) (map[string]any, bool) {
			switch msg["method"] {
			case "thread/start":
				return rpcResult(msg["id"], map[string]any{"threadId": "main-thread"}), true
			case "turn/start":
				writeRPCNotification(t, "turn/started", map[string]any{
					"threadId": "main-thread",
					"turn":     map[string]any{"id": "turn-cancel"},
				})
				return rpcResult(msg["id"], map[string]any{"turnId": "turn-cancel"}), true
			case "turn/interrupt":
				assertTurnInterruptParams(t, msg, "main-thread", "turn-cancel")
				writeRPCNotification(t, "turn/completed", map[string]any{
					"threadId": "main-thread",
					"turn":     map[string]any{"id": "turn-cancel", "status": "interrupted"},
				})
				return rpcResult(msg["id"], map[string]any{}), true
			default:
				return nil, false
			}
		})
	case "prompt-failed":
		runAppServerHelper(t, func(index int, msg map[string]any) (map[string]any, bool) {
			switch msg["method"] {
			case "thread/start":
				return rpcResult(msg["id"], map[string]any{"threadId": "main-thread"}), true
			case "turn/start":
				writeRPCNotification(t, "turn/started", map[string]any{"threadId": "main-thread", "turn": map[string]any{"id": "turn-failed"}})
				writeRPCNotification(t, "error", map[string]any{
					"threadId": "main-thread", "turnId": "turn-failed", "willRetry": true,
					"error": map[string]any{"message": "retrying connection"},
				})
				writeRPCNotification(t, "turn/completed", map[string]any{
					"threadId": "main-thread",
					"turn": map[string]any{
						"id":     "turn-failed",
						"status": "failed",
						"error":  map[string]any{"message": "model failed", "additionalDetails": "provider unavailable, token=private-example"},
					},
				})
				return rpcResult(msg["id"], map[string]any{"turnId": "turn-failed"}), true
			default:
				return nil, false
			}
		})
	case "prompt-no-progress":
		_, _ = fmt.Fprintln(os.Stderr, "still working")
		runAppServerHelper(t, func(index int, msg map[string]any) (map[string]any, bool) {
			switch msg["method"] {
			case "thread/start":
				return rpcResult(msg["id"], map[string]any{"threadId": "main-thread"}), true
			case "turn/start":
				writeRPCNotification(t, "turn/started", map[string]any{"threadId": "main-thread", "turn": map[string]any{"id": "turn-hang"}})
				return rpcResult(msg["id"], map[string]any{"turnId": "turn-hang"}), true
			case "turn/interrupt":
				assertTurnInterruptParams(t, msg, "main-thread", "turn-hang")
				writeRPCNotification(t, "turn/completed", map[string]any{
					"threadId": "main-thread",
					"turn":     map[string]any{"id": "turn-hang", "status": "interrupted"},
				})
				return rpcResult(msg["id"], map[string]any{}), true
			default:
				return nil, false
			}
		})
	case "prompt-delayed-reasoning":
		runAppServerHelper(t, func(index int, msg map[string]any) (map[string]any, bool) {
			switch msg["method"] {
			case "thread/start":
				return rpcResult(msg["id"], map[string]any{"threadId": "main-thread"}), true
			case "turn/start":
				writeRPCNotification(t, "turn/started", map[string]any{"threadId": "main-thread", "turn": map[string]any{"id": "turn-reasoning"}})
				go func() {
					time.Sleep(20 * time.Millisecond)
					writeRPCNotification(t, "item/started", map[string]any{
						"threadId": "main-thread",
						"item":     map[string]any{"id": "reasoning-1", "type": "reasoning"},
					})
					time.Sleep(50 * time.Millisecond)
					writeRPCNotification(t, "item/completed", map[string]any{
						"threadId": "main-thread",
						"item":     map[string]any{"id": "message-1", "type": "agentMessage", "text": "done"},
					})
					writeRPCNotification(t, "turn/completed", map[string]any{
						"threadId": "main-thread",
						"turn":     map[string]any{"id": "turn-reasoning", "status": "completed"},
					})
				}()
				return rpcResult(msg["id"], map[string]any{"turnId": "turn-reasoning"}), true
			default:
				return nil, false
			}
		})
	case "prompt-mcp-progress-hangs":
		runAppServerHelper(t, func(index int, msg map[string]any) (map[string]any, bool) {
			switch msg["method"] {
			case "thread/start":
				return rpcResult(msg["id"], map[string]any{"threadId": "main-thread"}), true
			case "turn/start":
				writeRPCNotification(t, "turn/started", map[string]any{"threadId": "main-thread", "turn": map[string]any{"id": "turn-mcp-hang"}})
				writeRPCNotification(t, "item/started", map[string]any{
					"threadId": "main-thread",
					"item": map[string]any{
						"id":        "call-mcp",
						"type":      "mcpToolCall",
						"server":    "grafana_opencsg_stg_readonly",
						"tool":      "query_loki_logs",
						"arguments": map[string]any{},
						"status":    "in_progress",
					},
				})
				return rpcResult(msg["id"], map[string]any{"turnId": "turn-mcp-hang"}), true
			case "turn/interrupt":
				assertTurnInterruptParams(t, msg, "main-thread", "turn-mcp-hang")
				writeRPCNotification(t, "turn/completed", map[string]any{
					"threadId": "main-thread",
					"turn":     map[string]any{"id": "turn-mcp-hang", "status": "interrupted"},
				})
				return rpcResult(msg["id"], map[string]any{}), true
			default:
				return nil, false
			}
		})
	case "approval-command":
		awaitingApproval := false
		runAppServerHelper(t, func(index int, msg map[string]any) (map[string]any, bool) {
			if awaitingApproval {
				assertServerRequestResponse(t, msg, 9001, func(result map[string]any) {
					if got := result["decision"]; got != "accept" {
						t.Fatalf("command approval decision = %#v, want accept", got)
					}
				})
				awaitingApproval = false
				return nil, false
			}
			switch msg["method"] {
			case "thread/start":
				awaitingApproval = true
				writeRPCServerRequest(t, 9001, "item/commandExecution/requestApproval", map[string]any{})
				return rpcResult(msg["id"], map[string]any{"threadId": "main-thread"}), true
			default:
				return nil, false
			}
		})
	case "approval-file":
		awaitingApproval := false
		runAppServerHelper(t, func(index int, msg map[string]any) (map[string]any, bool) {
			if awaitingApproval {
				assertServerRequestResponse(t, msg, 9001, func(result map[string]any) {
					if got := result["decision"]; got != "accept" {
						t.Fatalf("file approval decision = %#v, want accept", got)
					}
				})
				awaitingApproval = false
				return nil, false
			}
			switch msg["method"] {
			case "thread/start":
				awaitingApproval = true
				writeRPCServerRequest(t, 9001, "applyPatchApproval", map[string]any{})
				return rpcResult(msg["id"], map[string]any{"threadId": "main-thread"}), true
			default:
				return nil, false
			}
		})
	case "approval-elicitation":
		awaitingApproval := false
		runAppServerHelper(t, func(index int, msg map[string]any) (map[string]any, bool) {
			if awaitingApproval {
				assertServerRequestResponse(t, msg, 9001, func(result map[string]any) {
					if got := result["action"]; got != "accept" {
						t.Fatalf("elicitation action = %#v, want accept", got)
					}
					if _, ok := result["content"]; !ok {
						t.Fatal("elicitation result missing content")
					}
					if _, ok := result["_meta"]; !ok {
						t.Fatal("elicitation result missing _meta")
					}
				})
				awaitingApproval = false
				return nil, false
			}
			switch msg["method"] {
			case "thread/start":
				awaitingApproval = true
				writeRPCServerRequest(t, 9001, "mcpServer/elicitation/request", map[string]any{})
				return rpcResult(msg["id"], map[string]any{"threadId": "main-thread"}), true
			default:
				return nil, false
			}
		})
	case "prompt-approval-complete":
		awaitingApproval := false
		runAppServerHelper(t, func(index int, msg map[string]any) (map[string]any, bool) {
			if awaitingApproval {
				assertServerRequestResponse(t, msg, 9001, func(result map[string]any) {
					if got := result["decision"]; got != "accept" {
						t.Fatalf("turn approval decision = %#v, want accept", got)
					}
				})
				awaitingApproval = false
				writeRPCNotification(t, "turn/started", map[string]any{"threadId": "main-thread", "turn": map[string]any{"id": "turn-approval"}})
				writeRPCNotification(t, "item/completed", map[string]any{"threadId": "main-thread", "item": map[string]any{"id": "item-approval", "type": "agentMessage", "text": "approved"}})
				writeRPCNotification(t, "turn/completed", map[string]any{"threadId": "main-thread", "turn": map[string]any{"id": "turn-approval", "status": "completed"}})
				return nil, false
			}
			switch msg["method"] {
			case "thread/start":
				return rpcResult(msg["id"], map[string]any{"threadId": "main-thread"}), true
			case "turn/start":
				assertTurnStartParams(t, msg, "main-thread", "medium", "hello with approval")
				awaitingApproval = true
				writeRPCServerRequest(t, 9001, "item/commandExecution/requestApproval", map[string]any{})
				return rpcResult(msg["id"], map[string]any{"turnId": "turn-approval"}), true
			default:
				return nil, false
			}
		})
	default:
		t.Fatalf("unknown helper mode %q", mode)
	}
}

func runAppServerHelper(t *testing.T, handle func(index int, msg map[string]any) (map[string]any, bool)) {
	t.Helper()
	scanner := bufio.NewScanner(os.Stdin)
	index := 0
	for scanner.Scan() {
		var msg map[string]any
		if err := json.Unmarshal(scanner.Bytes(), &msg); err != nil {
			t.Fatalf("helper unmarshal request: %v", err)
		}
		if method, _ := msg["method"].(string); method == "initialize" {
			resp := rpcResult(msg["id"], map[string]any{
				"capabilities": map[string]any{"experimentalApi": true},
			})
			data, err := json.Marshal(resp)
			if err != nil {
				t.Fatalf("helper marshal initialize response: %v", err)
			}
			_, _ = fmt.Fprintln(os.Stdout, string(data))
			continue
		} else if method == "initialized" {
			continue
		}
		index++
		resp, ok := handle(index, msg)
		if !ok {
			continue
		}
		data, err := json.Marshal(resp)
		if err != nil {
			t.Fatalf("helper marshal response: %v", err)
		}
		_, _ = fmt.Fprintln(os.Stdout, string(data))
	}
	if err := scanner.Err(); err != nil && !errors.Is(err, os.ErrClosed) {
		t.Fatalf("helper scanner: %v", err)
	}
}

func rpcResult(id any, result any) map[string]any {
	return map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"result":  result,
	}
}

func rpcError(id any, code int, message string) map[string]any {
	return map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"error": map[string]any{
			"code":    code,
			"message": message,
		},
	}
}

func writeRPCNotification(t *testing.T, method string, params any) {
	t.Helper()
	msg := map[string]any{
		"jsonrpc": "2.0",
		"method":  method,
		"params":  params,
	}
	data, err := json.Marshal(msg)
	if err != nil {
		t.Fatalf("marshal notification: %v", err)
	}
	_, _ = fmt.Fprintln(os.Stdout, string(data))
}

func writeRolloutRecord(t *testing.T, recordType string, payload any) {
	t.Helper()
	msg := map[string]any{
		"type":    recordType,
		"payload": payload,
	}
	data, err := json.Marshal(msg)
	if err != nil {
		t.Fatalf("marshal rollout record: %v", err)
	}
	_, _ = fmt.Fprintln(os.Stdout, string(data))
}

func assertTurnStartParams(t *testing.T, msg map[string]any, wantThreadID string, wantEffort string, wantPrompt string) {
	t.Helper()
	params, _ := msg["params"].(map[string]any)
	if params == nil {
		t.Fatalf("turn/start params = %#v, want object", msg["params"])
	}
	if got := params["threadId"]; got != wantThreadID {
		t.Fatalf("turn/start threadId = %#v, want %q", got, wantThreadID)
	}
	if got := params["effort"]; got != wantEffort {
		t.Fatalf("turn/start effort = %#v, want %q", got, wantEffort)
	}
	input, _ := params["input"].([]any)
	if len(input) != 1 {
		t.Fatalf("turn/start input = %#v, want one text block", params["input"])
	}
	block, _ := input[0].(map[string]any)
	if block["type"] != "text" || block["text"] != wantPrompt {
		t.Fatalf("turn/start input block = %#v, want text prompt", block)
	}
}

func assertTurnInterruptParams(t *testing.T, msg map[string]any, wantThreadID, wantTurnID string) {
	t.Helper()
	params, _ := msg["params"].(map[string]any)
	if params == nil {
		t.Fatalf("turn/interrupt params = %#v, want object", msg["params"])
	}
	if got := params["threadId"]; got != wantThreadID {
		t.Fatalf("turn/interrupt threadId = %#v, want %q", got, wantThreadID)
	}
	if got := params["turnId"]; got != wantTurnID {
		t.Fatalf("turn/interrupt turnId = %#v, want %q", got, wantTurnID)
	}
}

func writeRPCServerRequest(t *testing.T, id int, method string, params any) {
	t.Helper()
	msg := map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
		"params":  params,
	}
	data, err := json.Marshal(msg)
	if err != nil {
		t.Fatalf("marshal server request: %v", err)
	}
	_, _ = fmt.Fprintln(os.Stdout, string(data))
}

func assertServerRequestResponse(t *testing.T, msg map[string]any, wantID int, assertResult func(map[string]any)) {
	t.Helper()
	if got := msg["id"]; got != float64(wantID) {
		t.Fatalf("server request response id = %#v, want %d", got, wantID)
	}
	result, _ := msg["result"].(map[string]any)
	if result == nil {
		t.Fatalf("server request response result = %#v, want object", msg["result"])
	}
	assertResult(result)
}

func TestGenerateImageToolUsesActiveTurnHandler(t *testing.T) {
	called := 0
	ctx := contract.WithImageGenerationHandler(context.Background(), func(_ context.Context, id, prompt string, references []int, options modelprovider.ImageGenerationOptions) error {
		called++
		if id != "call-image" || prompt != "blue sky" || len(references) != 1 || references[0] != 2 || options.Size != "1024x1024" {
			t.Fatalf("wrong request %s %s", id, prompt)
		}
		return nil
	})
	ctx = context.WithValue(ctx, mediaGenerationLocaleKey{}, "zh")
	live := &liveSession{filePublishingThreads: map[string]bool{"thread-1": true}, turnContexts: testAppServerTurnContexts("thread-1", "turn-1", ctx)}
	sink := &recordingSink{}
	broker := NewUserInputBroker(sink)
	deps := testAppServerManagerDepsWithSink(sink)
	deps.UserInput = broker
	manager := newAppServerManager(deps)
	request := appServerServerRequest{Method: "item/tool/call", Params: mustJSONRaw(t, map[string]any{"threadId": "thread-1", "turnId": "turn-1", "callId": "call-image", "tool": "csgclaw_generate_image", "arguments": map[string]any{"operation": "edit", "prompt": "blue sky", "reference_images": []int{2}, "size": "1024x1024"}})}

	response, err := manager.handleAppServerServerRequest("runtime-1", live, appServerServerRequest{Method: "item/tool/call", Params: mustJSONRaw(t, map[string]any{"threadId": "thread-1", "turnId": "turn-other", "callId": "call-image", "tool": "csgclaw_generate_image", "arguments": map[string]any{"prompt": "blue sky"}})})
	if err != nil || response.(map[string]any)["success"] != false {
		t.Fatalf("inactive turn result = %#v, %v", response, err)
	}

	result := make(chan map[string]any, 1)
	go func() {
		response, err := manager.handleAppServerServerRequest("runtime-1", live, request)
		if err != nil {
			t.Errorf("handle image generation: %v", err)
			return
		}
		result <- response.(map[string]any)
	}()
	requestID := waitForUserInputRequest(t, sink)
	question, ok := broker.Get(requestID)
	if !ok || len(question.Questions) != 1 || question.Questions[0].Header != "确认图片生成" || !question.Questions[0].IsOther || !strings.Contains(question.Questions[0].Question, "请确认将发送给图片模型的提示词：") || !strings.Contains(question.Questions[0].Question, "如需修改，请在下方输入具体要求。") || !strings.Contains(question.Questions[0].Question, "blue sky") || !strings.Contains(question.Questions[0].Question, "尺寸：1024x1024") {
		t.Fatalf("confirmation question = %#v", question)
	}
	if called != 0 {
		t.Fatalf("handler invoked before confirmation: %d", called)
	}
	if _, err := respondUserInputForTest(broker, context.Background(), activity.UserInputResponseRequest{Channel: "csgclaw", ActivityID: requestID, RoomID: "room-1", ResponderID: "u-admin", Response: activity.RequestUserInputResponse{Answers: map[string]activity.RequestUserInputAnswer{mediaGenerationConfirmationQuestionID: {Answers: []string{mediaGenerationConfirmationTextFor("zh", "image").confirm}}}}}); err != nil {
		t.Fatalf("confirm generation: %v", err)
	}
	select {
	case response := <-result:
		if response["success"] != true {
			t.Fatalf("confirmed result = %#v", response)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("image generation did not continue after confirmation")
	}
	if called != 1 {
		t.Fatalf("handler invoked %d times", called)
	}
}

func TestDeveloperInstructionsApplyToStartedAndResumedThreads(t *testing.T) {
	spec := testAppServerSessionSpec(t.TempDir())
	spec.AgentID = "agent-dev"
	spec.AgentName = "Developer"
	if _, repeated := appServerTurnStartParams(spec, "existing-thread", "new unread notification")["developerInstructions"]; repeated {
		t.Fatal("ordinary turn/start must reuse the loaded thread's standing instructions")
	}
	for _, params := range []map[string]any{appServerThreadStartParams(spec, true), appServerThreadResumeParams(spec, "existing-thread")} {
		if _, ok := params["baseInstructions"]; ok {
			t.Fatal("thread request overrides the Codex base instructions")
		}
		policy, _ := params["developerInstructions"].(string)
		for _, rule := range []string{
			`{"agent_id":"agent-dev","name":"Developer"}`,
			"Do not resume unfinished work from earlier turns",
			`room_type="direct"`,
			`room_type="free"`,
			`room_type="autonomous"`,
			"Treat a human greeting as a legitimate conversation",
			"Any member can take the lead",
			"end this turn immediately with exactly <csgclaw-silent/>",
			"on-demand-worker/v1",
			"task claim --task <task_id> --actor-id",
			"use a self-contained image description unchanged",
			"Expand creative details only when the user explicitly asks",
			"Preserve the requested subjects",
		} {
			if !strings.Contains(policy, rule) {
				t.Fatalf("missing developer instruction %q", rule)
			}
		}
	}
}

func TestWindowsDeveloperInstructionsPreferPowerShell(t *testing.T) {
	spec := testAppServerSessionSpec(t.TempDir())
	windows := threadDeveloperInstructionsForPlatform(spec, "windows")
	for _, want := range []string{
		"On Windows, invoke exec_command without a shell override",
		`shell:"powershell"`,
		`Never select shell:"bash" or shell:"cmd" on Windows`,
		"do not assume WSL is installed",
		"PowerShell syntax",
	} {
		if !strings.Contains(windows, want) {
			t.Errorf("Windows instructions missing %q", want)
		}
	}
	for _, platform := range []string{"linux", "darwin"} {
		instructions := threadDeveloperInstructionsForPlatform(spec, platform)
		if strings.Contains(instructions, windowsShellInstructions) {
			t.Errorf("%s instructions unexpectedly contain Windows shell guidance", platform)
		}
	}
}

func withoutContextUsage(events []SessionEvent) []SessionEvent {
	out := make([]SessionEvent, 0, len(events))
	for _, event := range events {
		if string(event.Kind) != "context_usage" && string(event.Kind) != "token_usage" {
			out = append(out, event)
		}
	}
	return out
}

func TestAppServerCompletedMessageCorrectsStreamedDraft(t *testing.T) {
	manager, live, sink := testAppServerEventAdapter(t)
	manager.handleAppServerNotification("runtime-1", live, appServerNotification{Method: "item/agentMessage/delta", Params: mustJSONRaw(t, map[string]any{"threadId": "main-thread", "itemId": "answer", "phase": "final_answer", "delta": "Draft"})})
	manager.handleAppServerNotification("runtime-1", live, appServerNotification{Method: "item/completed", Params: mustJSONRaw(t, map[string]any{"threadId": "main-thread", "item": map[string]any{"id": "answer", "type": "agentMessage", "phase": "final_answer", "text": "Corrected"}})})
	events := withoutContextUsage(sink.snapshot())
	if len(events) != 2 || events[1].Text != "Corrected" || events[1].Payload.(map[string]any)["text_snapshot"] != true {
		t.Fatalf("events=%+v", events)
	}
}

func TestGenerateImageToolReportsMissingModelBeforeConfirmation(t *testing.T) {
	ctx := contract.WithImageGenerationPreflight(context.Background(), func(bool) error {
		return errors.New("image_model_not_configured")
	})
	ctx = contract.WithImageGenerationHandler(ctx, func(context.Context, string, string, []int, modelprovider.ImageGenerationOptions) error {
		t.Fatal("image handler called after failed preflight")
		return nil
	})
	live := &liveSession{filePublishingThreads: map[string]bool{"thread-1": true}, turnContexts: testAppServerTurnContexts("thread-1", "turn-1", ctx)}
	sink := &recordingSink{}
	deps := testAppServerManagerDepsWithSink(sink)
	deps.UserInput = NewUserInputBroker(sink)
	manager := newAppServerManager(deps)
	request := appServerServerRequest{Method: "item/tool/call", Params: mustJSONRaw(t, map[string]any{
		"threadId": "thread-1", "turnId": "turn-1", "callId": "call-image", "tool": "csgclaw_generate_image", "arguments": map[string]any{"prompt": "blue sky"},
	})}
	response, err := manager.handleAppServerServerRequest("runtime-1", live, request)
	if err != nil {
		t.Fatal(err)
	}
	result := response.(map[string]any)
	if result["success"] != false || result["contentItems"].([]map[string]any)[0]["text"] != "image_model_not_configured" {
		t.Fatalf("unexpected tool response: %#v", result)
	}
	if events := sink.snapshot(); len(events) != 0 {
		t.Fatalf("unexpected confirmation or status events: %+v", events)
	}
}

func TestGenerateImageToolFollowsCurrentExecutionMode(t *testing.T) {
	calls := 0
	ctx := contract.WithImageGenerationHandler(context.Background(), func(context.Context, string, string, []int, modelprovider.ImageGenerationOptions) error {
		calls++
		return nil
	})
	live := &liveSession{filePublishingThreads: map[string]bool{"thread-1": true}, turnContexts: testAppServerTurnContexts("thread-1", "turn-1", ctx)}
	sink := &recordingSink{}
	broker := NewUserInputBroker(sink)
	deps := testAppServerManagerDepsWithSink(sink)
	deps.UserInput = broker
	manager := newAppServerManager(deps)
	for _, mode := range []string{ExecutionModeReadOnly, ExecutionModeStandard, ExecutionModeReadOnly, ExecutionModeStandard} {
		live.spec.ExecutionMode = mode
		request := appServerServerRequest{Method: "item/tool/call", Params: mustJSONRaw(t, map[string]any{
			"threadId": "thread-1", "turnId": "turn-1", "callId": "call-image", "tool": "csgclaw_generate_image", "arguments": map[string]any{"prompt": "blue sky", "reference_images": []int{2}},
		})}
		if mode == ExecutionModeReadOnly {
			response, err := manager.handleAppServerServerRequest("runtime-1", live, request)
			if err != nil || response.(map[string]any)["success"] != false {
				t.Fatalf("mode %s: %#v, %v", mode, response, err)
			}
			continue
		}
		result := make(chan map[string]any, 1)
		go func() {
			response, err := manager.handleAppServerServerRequest("runtime-1", live, request)
			if err != nil {
				t.Errorf("mode %s: %v", mode, err)
				return
			}
			result <- response.(map[string]any)
		}()
		var requestID string
		waitForRuntime(t, func() bool {
			for _, event := range sink.snapshot() {
				if event.Kind != activity.RuntimeEventUserInputRequest || event.UserInputID == "" {
					continue
				}
				question, ok := broker.Get(event.UserInputID)
				if ok && question.Status == activity.UserInputStatusPending {
					requestID = event.UserInputID
					return true
				}
			}
			return false
		})
		if _, err := respondUserInputForTest(broker, context.Background(), activity.UserInputResponseRequest{Channel: "csgclaw", ActivityID: requestID, RoomID: "room-1", ResponderID: "u-admin", Response: activity.RequestUserInputResponse{Answers: map[string]activity.RequestUserInputAnswer{mediaGenerationConfirmationQuestionID: {Answers: []string{mediaGenerationConfirmationTextFor("en", "image").confirm}}}}}); err != nil {
			t.Fatalf("mode %s confirmation: %v", mode, err)
		}
		select {
		case response := <-result:
			if response["success"] != true {
				t.Fatalf("mode %s: %#v", mode, response)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("mode %s did not continue after confirmation", mode)
		}
	}
	if calls != 2 {
		t.Fatalf("generation called %d times, want two standard-mode calls", calls)
	}
}

func TestGenerateVideoToolDoesNotCallProviderWhenConfirmationIsCanceled(t *testing.T) {
	called := 0
	turnCtx, cancelTurn := context.WithCancel(context.Background())
	defer cancelTurn()
	ctx := contract.WithVideoGenerationHandler(turnCtx, func(context.Context, string, string, modelprovider.VideoGenerationOptions, ...int) error {
		called++
		return nil
	})
	ctx = contract.WithVideoGenerationPreflight(ctx, func(options modelprovider.VideoGenerationOptions) (modelprovider.VideoGenerationOptions, error) {
		if options.Size == "1080P" {
			return options, &modelprovider.VideoGenerationError{Code: "invalid_video_size", Message: "unsupported size 1080P"}
		}
		options.Size, options.Seconds = "480P", 4
		return options, nil
	})
	live := &liveSession{filePublishingThreads: map[string]bool{"thread-1": true}, turnContexts: testAppServerTurnContexts("thread-1", "turn-1", ctx)}
	sink := &recordingSink{}
	broker := NewUserInputBroker(sink)
	deps := testAppServerManagerDepsWithSink(sink)
	deps.UserInput = broker
	manager := newAppServerManager(deps)
	request := appServerServerRequest{Method: "item/tool/call", Params: mustJSONRaw(t, map[string]any{
		"threadId": "thread-1", "turnId": "turn-1", "callId": "call-video", "tool": "csgclaw_generate_video", "arguments": map[string]any{"prompt": "slow moving clouds", "reference_images": []int{3}, "size": "1080P"},
	})}
	rejected, err := manager.handleAppServerServerRequest("runtime-1", live, request)
	if err != nil || rejected.(map[string]any)["success"] != false || len(sink.snapshot()) != 0 || called != 0 {
		t.Fatalf("unsupported size reached confirmation or generation: response=%#v err=%v", rejected, err)
	}
	feedback := rejected.(map[string]any)["contentItems"].([]map[string]any)[0]["text"].(string)
	if !strings.Contains(feedback, "request_user_input") || !strings.Contains(feedback, "unsupported size 1080P") {
		t.Fatalf("tool feedback = %q, want parameter error and interactive recovery guidance", feedback)
	}
	request.Params = mustJSONRaw(t, map[string]any{
		"threadId": "thread-1", "turnId": "turn-1", "callId": "call-video-defaults", "tool": "csgclaw_generate_video", "arguments": map[string]any{"prompt": "slow moving clouds", "reference_images": []int{3}},
	})
	result := make(chan map[string]any, 1)
	go func() {
		response, err := manager.handleAppServerServerRequest("runtime-1", live, request)
		if err != nil {
			t.Errorf("handle video generation: %v", err)
			return
		}
		result <- response.(map[string]any)
	}()
	requestID := waitForUserInputRequest(t, sink)
	question, ok := broker.Get(requestID)
	if !ok || len(question.Questions) != 1 || !strings.Contains(question.Questions[0].Question, "Size: 480P") || !strings.Contains(question.Questions[0].Question, "Duration: 4 seconds") || !strings.Contains(question.Questions[0].Question, "Reference images: 1") {
		t.Fatalf("confirmation question = %#v", question)
	}
	cancelTurn()
	select {
	case response := <-result:
		if response["success"] != false {
			t.Fatalf("canceled result = %#v", response)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("video generation did not stop after cancellation")
	}
	if snapshot, ok := broker.Get(requestID); !ok || snapshot.Status != activity.UserInputStatusCanceled {
		t.Fatalf("confirmation after turn cancellation = %#v", snapshot)
	}
	if called != 0 {
		t.Fatalf("video provider invoked after cancellation: %d", called)
	}
}

func TestMediaGenerationConfirmationTextUsesTurnLocale(t *testing.T) {
	zh := mediaGenerationConfirmationTextFor("zh-CN", "image")
	if zh.header != "确认图片生成" || zh.questionPrefix != "请确认将发送给图片模型的提示词：" || zh.revisionHint != "如需修改，请在下方输入具体要求。" || zh.confirm != "确认生成" || zh.cancel != "取消" {
		t.Fatalf("Chinese confirmation text = %#v", zh)
	}
	en := mediaGenerationConfirmationTextFor("en-US", "video")
	if en.header != "Confirm video generation" || en.revisionHint != "To revise it, enter your requested changes below." || en.confirm != "Generate" || en.cancel != "Cancel" {
		t.Fatalf("English confirmation text = %#v", en)
	}
}

func TestMediaGenerationDetailsUsesTurnLocale(t *testing.T) {
	if got, want := mediaGenerationDetails("zh-CN", "1024x1024", 6, 1), "尺寸：1024x1024\n时长：6 秒\n参考图片：1 张"; got != want {
		t.Fatalf("Chinese generation details = %q, want %q", got, want)
	}
	if got, want := mediaGenerationDetails("en-US", "1024x1024", 6, 1), "Size: 1024x1024\nDuration: 6 seconds\nReference images: 1"; got != want {
		t.Fatalf("English generation details = %q, want %q", got, want)
	}
}

func TestMediaGenerationConfirmationReturnsFreeformRevision(t *testing.T) {
	sink := &recordingSink{}
	broker := NewUserInputBroker(sink)
	deps := testAppServerManagerDepsWithSink(sink)
	deps.UserInput = broker
	manager := newAppServerManager(deps)
	result := make(chan error, 1)
	go func() {
		result <- manager.confirmMediaGeneration(context.WithValue(context.Background(), mediaGenerationLocaleKey{}, "zh"), "runtime-1", appServerDynamicToolCallParams{ThreadID: "thread-1", TurnID: "turn-1", CallID: "call-image", Tool: "csgclaw_generate_image"}, "rpc-request-1", "image", "一只小猫", "")
	}()
	requestID := waitForUserInputRequest(t, sink)
	if _, err := respondUserInputForTest(broker, context.Background(), activity.UserInputResponseRequest{Channel: "csgclaw", ActivityID: requestID, RoomID: "room-1", ResponderID: "u-admin", Response: activity.RequestUserInputResponse{Answers: map[string]activity.RequestUserInputAnswer{mediaGenerationConfirmationQuestionID: {Answers: []string{"user_note: 改成橘猫，暖色背景"}}}}}); err != nil {
		t.Fatalf("submit revision: %v", err)
	}
	select {
	case err := <-result:
		if err == nil || !strings.Contains(err.Error(), "改成橘猫，暖色背景") {
			t.Fatalf("revision result = %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("confirmation did not return the requested revision")
	}
}

func TestThreadSearchModeMatchesReasoningAndResetsOnResume(t *testing.T) {
	for _, test := range []struct{ effort, mode, want string }{{"minimal", ExecutionModeStandard, "cached"}, {"low", ExecutionModeStandard, "cached"}, {"high", ExecutionModeStandard, "cached"}, {"high", ExecutionModeReadOnly, "disabled"}} {
		profile := agentruntime.Profile{Provider: "codex", ModelID: "gpt-5.5", ReasoningEffort: test.effort}
		spec := SessionSpec{Profile: profile, ExecutionMode: test.mode}
		for _, params := range []map[string]any{appServerThreadStartParams(spec, false), appServerThreadResumeParams(spec, "existing-thread")} {
			config := params["config"].(map[string]any)
			if config["web_search"] != test.want || config["model_reasoning_effort"] != test.effort {
				t.Fatalf("thread config: %v", config)
			}
		}
	}
}

func TestReusableSessionSkipsAClosedTransport(t *testing.T) {
	manager := newAppServerManager(managerDeps{})
	client := newAppServerClient(io.Discard, nil)
	manager.sessions["rt"] = &liveSession{appClient: client, session: &Session{ProcessID: os.Getpid()}}

	if session := manager.reusableSession("rt"); session == nil {
		t.Fatal("a running session with an open transport must be reusable")
	}

	client.closeAllPending(errors.New("codex app-server stdin write failed: broken pipe"))
	if session := manager.reusableSession("rt"); session != nil {
		t.Fatalf("reused a session whose transport is already closed: %+v", session)
	}
	if live := manager.liveSession("rt"); live != nil {
		t.Fatalf("treated a session whose transport is already closed as live: %+v", live)
	}
}

// Start retires the session it replaced by handle, not by looking the runtime up
// again: another Start can register a healthy session in between, and a lookup
// would stop that one instead.
func TestStopSessionStopsTheGivenSession(t *testing.T) {
	manager := newAppServerManager(managerDeps{})
	previousClient := newAppServerClient(io.Discard, nil)
	replacementClient := newAppServerClient(io.Discard, nil)
	done := make(chan struct{})
	close(done)
	previous := &liveSession{appClient: previousClient, done: done}
	replacement := &liveSession{appClient: replacementClient, session: &Session{ProcessID: os.Getpid()}}
	manager.sessions["rt"] = replacement

	if err := manager.stopSession(context.Background(), "rt", previous); err != nil {
		t.Fatalf("stop replaced session: %v", err)
	}
	if previousClient.openForTurns() {
		t.Fatal("the replaced session kept its transport")
	}
	if !replacementClient.openForTurns() {
		t.Fatal("the session now registered for the runtime was stopped instead")
	}
	if manager.sessions["rt"] != replacement {
		t.Fatal("the registered session was replaced")
	}
}
