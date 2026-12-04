package localstore

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestResetOutdatedStoreMovesLegacyRootAndWritesNotice(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, ".csgclaw")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "models.json"), []byte(`{"default":"openai"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	fixedNow := func() time.Time { return time.Date(2026, 12, 4, 11, 30, 0, 0, time.UTC) }
	notice, err := ResetOutdatedStore(root, fixedNow)
	if err != nil {
		t.Fatalf("ResetOutdatedStore() error = %v", err)
	}
	if notice == nil {
		t.Fatal("ResetOutdatedStore() returned nil notice, want non-nil")
	}
	wantBackup := root + "_outdated"
	if notice.BackupPath != wantBackup {
		t.Fatalf("BackupPath = %q, want %q", notice.BackupPath, wantBackup)
	}
	if _, err := os.Stat(filepath.Join(wantBackup, "models.json")); err != nil {
		t.Fatalf("expected legacy file in backup: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "models.json")); !os.IsNotExist(err) {
		t.Fatalf("expected fresh root without models.json, err=%v", err)
	}
	gotNotice, err := ReadOutdatedDataNotice(root)
	if err != nil {
		t.Fatalf("ReadOutdatedDataNotice() error = %v", err)
	}
	if gotNotice == nil || gotNotice.BackupPath != wantBackup || gotNotice.DetectedAt != "2026-12-04T11:30:00Z" {
		t.Fatalf("ReadOutdatedDataNotice() = %+v, want backup %q", gotNotice, wantBackup)
	}
	if err := DismissOutdatedDataNotice(root); err != nil {
		t.Fatalf("DismissOutdatedDataNotice() error = %v", err)
	}
	afterDismiss, err := ReadOutdatedDataNotice(root)
	if err != nil || afterDismiss != nil {
		t.Fatalf("after dismiss = %+v, err=%v; want nil, nil", afterDismiss, err)
	}
}

func TestResetOutdatedStoreUsesNumericSuffixWhenOutdatedDirExists(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, ".csgclaw")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(root+"_outdated", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, RootStateFileName), []byte(`{"auth":{"csghub":{"token":"old"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	notice, err := ResetOutdatedStore(root, nil)
	if err != nil {
		t.Fatalf("ResetOutdatedStore() error = %v", err)
	}
	if notice == nil || notice.BackupPath != root+"_outdated-2" {
		t.Fatalf("BackupPath = %+v, want %q", notice, root+"_outdated-2")
	}
}

func TestResetOutdatedStoreIgnoresModernStoreAndSessionFiles(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, ".csgclaw")
	if err := os.MkdirAll(filepath.Join(root, "im", "sessions"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, RootStateFileName), []byte(`{"version":1,"agents":{"items":[{"id":"agent-manager","runtime":{"kind":"codex"}}]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "im", "sessions", "room-1.jsonl"), []byte(`{"id":"msg-1","sender_id":"legacy-sender"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	notice, err := ResetOutdatedStore(root, nil)
	if err != nil {
		t.Fatalf("ResetOutdatedStore() error = %v", err)
	}
	if notice != nil {
		t.Fatalf("expected nil notice for modern store, got %+v", notice)
	}
}
