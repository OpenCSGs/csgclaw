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

func TestResetOutdatedStoreResumesAfterCrashFollowingFirstMove(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, ".csgclaw")
	backupPath := root + "_outdated"
	if err := os.MkdirAll(filepath.Join(root, "im"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(backupPath, 0o700); err != nil {
		t.Fatal(err)
	}
	// Simulate a crash right after journaling and moving the only legacy marker (auth.json),
	// while modern entries (im/, state.json) and runtime.lock are still in root.
	if err := os.WriteFile(filepath.Join(backupPath, "auth.json"), []byte(`{"token":"old"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "im", "state.json"), []byte(`{"rooms":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, RootStateFileName), []byte(`{"version":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	locks := []string{runtimeLockFileName, "state.json.lock", "state.json.auth.lock", "state.json.refresh.lock"}
	for _, name := range locks {
		writeFile(t, filepath.Join(root, name), "12345\n")
	}
	if err := writeOutdatedResetJournal(root, outdatedResetJournal{
		BackupPath: backupPath,
		DetectedAt: "2026-12-04T12:00:00Z",
		Reason:     "legacy file auth.json",
	}); err != nil {
		t.Fatalf("writeOutdatedResetJournal() error = %v", err)
	}

	// DetectOutdatedStore alone returns false because auth.json was already moved.
	if _, outdated := DetectOutdatedStore(root); outdated {
		t.Fatal("DetectOutdatedStore() = true, expected false when only remaining entries are modern")
	}

	notice, err := ResetOutdatedStore(root, nil)
	if err != nil {
		t.Fatalf("ResetOutdatedStore() resume error = %v", err)
	}
	if notice == nil || notice.BackupPath != backupPath || notice.Reason != "legacy file auth.json" {
		t.Fatalf("resumed notice = %+v, want backup %q", notice, backupPath)
	}
	for _, rel := range []string{"auth.json", filepath.Join("im", "state.json"), RootStateFileName} {
		if _, err := os.Stat(filepath.Join(backupPath, rel)); err != nil {
			t.Fatalf("expected %s in backup after resume: %v", rel, err)
		}
	}
	for _, rel := range []string{"im", RootStateFileName, outdatedResetJournalFileName} {
		if _, err := os.Stat(filepath.Join(root, rel)); !os.IsNotExist(err) {
			t.Fatalf("expected %s to be gone from root after resume, err=%v", rel, err)
		}
	}
	for _, name := range locks {
		if _, err := os.Stat(filepath.Join(root, name)); err != nil {
			t.Fatalf("%s should stay in root: %v", name, err)
		}
		assertMissing(t, filepath.Join(backupPath, name))
	}
	gotNotice, err := ReadOutdatedDataNotice(root)
	if err != nil || gotNotice == nil || gotNotice.BackupPath != backupPath {
		t.Fatalf("ReadOutdatedDataNotice() = %+v, err=%v; want backup %q", gotNotice, err, backupPath)
	}
}

func TestResetOutdatedStoreResumePreservesConflictingBackupEntries(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, ".csgclaw")
	backupPath := root + "_outdated"
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(backupPath, 0o700); err != nil {
		t.Fatal(err)
	}
	// Original state.json was already moved to backupPath before crash, and an older
	// binary recreated state.json in root before the new binary resumed.
	if err := os.WriteFile(filepath.Join(backupPath, RootStateFileName), []byte(`{"origin":"original-backup"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, RootStateFileName), []byte(`{"origin":"recreated-in-root"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeOutdatedResetJournal(root, outdatedResetJournal{
		BackupPath: backupPath,
		DetectedAt: "2026-12-04T12:00:00Z",
		Reason:     "legacy file auth.json",
	}); err != nil {
		t.Fatalf("writeOutdatedResetJournal() error = %v", err)
	}

	notice, err := ResetOutdatedStore(root, nil)
	if err != nil {
		t.Fatalf("ResetOutdatedStore() error = %v", err)
	}
	if notice == nil || notice.BackupPath != backupPath {
		t.Fatalf("notice = %+v, want backup %q", notice, backupPath)
	}
	origData, err := os.ReadFile(filepath.Join(backupPath, RootStateFileName))
	if err != nil || string(origData) != `{"origin":"original-backup"}` {
		t.Fatalf("original backup state.json = %q, err=%v; want preserved original", string(origData), err)
	}
	conflictData, err := os.ReadFile(filepath.Join(backupPath, RootStateFileName+".conflict-1"))
	if err != nil || string(conflictData) != `{"origin":"recreated-in-root"}` {
		t.Fatalf("conflict copy state.json.conflict-1 = %q, err=%v; want preserved conflict copy", string(conflictData), err)
	}
	if _, err := os.Stat(filepath.Join(root, RootStateFileName)); !os.IsNotExist(err) {
		t.Fatalf("root state.json should be moved out, err=%v", err)
	}
}

func TestStrayModelFileCannotResetProfilesOrServerSettings(t *testing.T) {
	root := filepath.Join(t.TempDir(), ".csgclaw")
	files := map[string]string{"models.json": "legacy", "config.toml": "[server]\nlisten_addr = \"127.0.0.1:12345\"\n", RootStateFileName: `{"version":1,"agents":{"items":[{"id":"agent-qa","runtime":{"kind":"codex"}}]}}`, "im/sessions/room.jsonl": "keep", "agents/agent-qa/skills/a/SKILL.md": "keep"}
	for name, content := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	n, err := ResetOutdatedStore(root, nil)
	if err != nil || n == nil || !n.ModelsOnly {
		t.Fatal(n, err)
	}
	for name, want := range files {
		dir := root
		if name == "models.json" {
			dir = n.BackupPath
		}
		if data, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(data) != want {
			t.Fatal(name, err)
		}
	}
	if n, err := ResetOutdatedStore(root, nil); n != nil || err != nil {
		t.Fatal(n, err)
	}
}

func TestResumeCatalogMigrationPreservesExistingStore(t *testing.T) {
	root := filepath.Join(t.TempDir(), ".csgclaw")
	backup := root + "_outdated"
	// The process stopped after moving the catalog but before writing the notice.
	writeFile(t, filepath.Join(backup, "models.json"), "legacy")
	files := map[string]string{
		RootStateFileName:                          `{"version":1,"agents":{"items":[{"id":"agent-qa"}]}}`,
		"im/sessions/room.jsonl":                   "{\"id\":\"msg-123\",\"content\":\"saved\"}\n",
		"agents/agent-qa/memory/u-admin/MEMORY.md": "existing memory",
	}
	for name, content := range files {
		writeFile(t, filepath.Join(root, name), content)
	}
	if err := writeOutdatedResetJournal(root, outdatedResetJournal{
		BackupPath: backup,
		DetectedAt: "2026-12-04T12:00:00Z",
		Reason:     legacyModelsReason,
		ModelsOnly: true,
	}); err != nil {
		t.Fatal(err)
	}
	notice, err := ResetOutdatedStore(root, nil)
	if err != nil || notice == nil || !notice.ModelsOnly || notice.BackupPath != backup {
		t.Fatalf("resumed catalog migration: notice=%+v err=%v", notice, err)
	}
	if next, err := ResetOutdatedStore(root, nil); next != nil || err != nil {
		t.Fatalf("repeated migration: notice=%+v err=%v", next, err)
	}
	for name, want := range files {
		if got, err := os.ReadFile(filepath.Join(root, name)); err != nil || string(got) != want {
			t.Fatalf("changed %s after restart: %v", name, err)
		}
	}
	if got, err := os.ReadFile(filepath.Join(backup, "models.json")); err != nil || string(got) != "legacy" {
		t.Fatalf("lost the original catalog: %v", err)
	}
}
