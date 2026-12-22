package codex

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"csgclaw/internal/agentengine/contract"
	"github.com/google/uuid"
)

func TestSharedHistoryOnlyImportsTheRequestedThread(t *testing.T) {
	root := t.TempDir()
	shared := &sharedServer{home: filepath.Join(root, "shared")}
	p := &sharedProcess{server: shared}
	agent := func(name string) *liveSession {
		dir := filepath.Join(root, name)
		return &liveSession{shared: p, spec: SessionSpec{RuntimeDir: dir, AgentID: name, CodexHomeDir: filepath.Join(dir, "home")}}
	}
	a, b := agent("agent-a"), agent("agent-b")
	id := uuid.Must(uuid.NewV7()).String()
	day := time.Now().Format("2006/01/02")
	rel := filepath.Join("sessions", day, "rollout-2026-01-01T00-00-00-"+id+".jsonl")
	write := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	source := filepath.Join(a.spec.CodexHomeDir, rel)
	dest := filepath.Join(shared.home, rel)
	write(source, "original")
	write(source+".unused", "not needed")
	if err := p.restore(t.Context(), a, id); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(dest); err != nil || string(data) != "original" {
		t.Fatal("missing imported history")
	}
	if _, err := os.Stat(dest + ".unused"); !os.IsNotExist(err) {
		t.Fatal("unexpected eager copy")
	}
	write(dest, "newer")
	if err := p.restore(t.Context(), a, id); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{source: "original", dest: "newer"} {
		if data, err := os.ReadFile(path); err != nil || string(data) != want {
			t.Fatal("overwrote user history")
		}
	}
	// A copied Agent directory must not grant read or deletion access.
	write(filepath.Join(b.spec.CodexHomeDir, rel), "unrelated")
	if err := p.restore(t.Context(), b, id); err == nil {
		t.Fatal("allowed duplicate owner")
	}
	receipt, _ := receiptPath(b, id)
	write(receipt, "")
	if err := p.restore(t.Context(), b, id); err == nil {
		t.Fatal("trusted foreign receipt")
	}
	if err := p.restore(t.Context(), b, "../escape"); err == nil {
		t.Fatal("invalid thread ID accepted")
	}
}

func TestSharedRestartBackoffAndIntentionalShutdown(t *testing.T) {
	m := newAppServerManager(managerDeps{})
	s := newSharedServer(m, t.TempDir())
	m.shared = s
	s.mu.Lock()
	for _, want := range []int{1, 2, 4, 8, 16, 32, 32} {
		before := time.Now()
		s.retryLocked("never-run")
		delay := s.nextStart.Sub(before).Round(time.Second)
		if delay != time.Duration(want)*time.Second {
			t.Errorf("retry in %v, want %ds", delay, want)
		}
	}
	s.mu.Unlock()
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Start(context.Background(), SessionSpec{RuntimeID: "agent"}); err == nil {
		t.Fatal("closed manager restarted")
	}
	if s.status.State != "stopped" || s.status.NextRestart != nil {
		t.Fatal("pending restart at shutdown")
	}
}

func TestSharedServerRejectsClosedTransportBeforeProcessExit(t *testing.T) {
	s := newSharedServer(newAppServerManager(managerDeps{}), t.TempDir())
	client := newAppServerClient(nil, nil)
	s.current = &sharedProcess{host: &liveSession{appClient: client, done: make(chan struct{})}}
	client.closeAllPending(nil)
	if err := s.ensureLocked(context.Background(), ""); err == nil {
		t.Fatal("shared host with closed transport was available for new sessions")
	}
}

func TestSharedThreadPreparationLifecycle(t *testing.T) {
	for _, mode := range []string{"reload", "reload-resume", "stop", "stop-default"} {
		t.Run(mode, func(t *testing.T) {
			spec := testAppServerSessionSpec(t.TempDir())
			reader, writer := io.Pipe()
			defer reader.Close()
			defer writer.Close()
			client := newAppServerClient(writer, nil)
			ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
			defer cancel()
			m := newAppServerManager(managerDeps{})
			shared := newSharedServer(m, t.TempDir())
			p := &sharedProcess{server: shared, host: &liveSession{done: make(chan struct{}), appClient: client}, owners: map[string]*liveSession{}}
			client.onAbandonedThread = p.unsubscribeUnbound
			shared.current = p
			m.shared = shared
			live := newLiveSession(spec, client)
			live.shared = p
			live.lifetime, live.retire = context.WithCancel(ctx)
			live.session = startedSession(spec, sessionMetadata{}, nil, 1)
			m.sessions[spec.RuntimeID] = live
			key := "room:work"
			if mode == "stop-default" {
				key = ""
			}
			id := uuid.Must(uuid.NewV7()).String()
			if mode == "reload-resume" {
				if err := markSharedThread(live, id); err != nil {
					t.Fatal(err)
				}
				live.conversationSessions[key] = id
			}
			done := make(chan error, 1)
			go func() { _, err := m.EnsureSession(ctx, SessionHandle{RuntimeID: spec.RuntimeID}, key); done <- err }()
			requests := make(chan appServerWireMessage, 4)
			go func() {
				dec := json.NewDecoder(reader)
				for {
					var req appServerWireMessage
					if dec.Decode(&req) != nil {
						return
					}
					requests <- req
				}
			}()
			next := func(method string) appServerWireMessage {
				t.Helper()
				select {
				case req := <-requests:
					if req.Method != method {
						t.Fatalf("method %s, want %s", req.Method, method)
					}
					return req
				case err := <-done:
					t.Fatalf("early exit: %v", err)
				case <-ctx.Done():
					t.Fatalf("no %s", method)
				}
				return appServerWireMessage{}
			}
			method := "thread/start"
			if mode == "reload-resume" {
				read := next("thread/read")
				client.handleResponse(appServerWireMessage{ID: read.ID, Result: json.RawMessage(`{}`)})
				method = "thread/resume"
			}
			req := next(method)
			reply := func() {
				client.handleResponse(appServerWireMessage{ID: req.ID, Result: json.RawMessage(`{"thread":{"id":"` + id + `"}}`)})
			}
			if mode == "reload" || mode == "reload-resume" {
				live.mcpReloadMu.Lock()
				live.mcpCatalogRevision++
				live.mcpReloadMu.Unlock()
				reply()
				if err := <-done; err != nil {
					t.Fatal(err)
				}
				if live.staleCatalogs[id] != live.mcpCatalogRevision {
					t.Fatal("in-flight thread missed catalog change")
				}
				return
			}
			if err := shared.stop(ctx, spec.RuntimeID); err != nil {
				t.Fatal(err)
			}
			reply()
			select {
			case err := <-done:
				if err == nil {
					t.Fatal("bound thread after stop")
				}
			case <-ctx.Done():
				t.Fatal("ensure did not stop")
			}
			select {
			case unsubscribe := <-requests:
				if unsubscribe.Method != "thread/unsubscribe" {
					t.Fatalf("unexpected %s", unsubscribe.Method)
				}
				client.handleResponse(appServerWireMessage{ID: unsubscribe.ID, Result: json.RawMessage(`{}`)})
			case <-ctx.Done():
				t.Error("late thread left subscribed")
			}
			if _, err := os.Stat(filepath.Join(shared.home, "owners", id)); !os.IsNotExist(err) {
				t.Error("late thread claimed on disk")
			}
		})
	}
}

func TestSharedCrashDoesNotCancelTurnBeforeExitIsRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		live := &liveSession{shared: &sharedProcess{}, done: make(chan struct{})}
		live.lifetime, live.retire = context.WithCancel(t.Context())
		ctx, end, err := live.beginCall(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer end()
		live.exitFailure = &contract.TurnError{Code: contract.ErrorRuntimeExited, Message: "worker exited"}
		close(live.done)
		live.retire()
		synctest.Wait()
		if ctx.Err() != nil {
			t.Fatal("a lost process was reported as caller cancellation")
		}
	})
}
