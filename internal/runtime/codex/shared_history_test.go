package codex

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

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
