package installstate

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestRecoverCorruptGlobalIndexPreservesFilesAndBackup(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(lockFilePath(root), []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(root); !errors.Is(err, ErrInvalidRecords) {
		t.Fatalf("unclassified invalid index: %v", err)
	}
	if err := RecoverInvalidRecords(root); err != nil {
		t.Fatal(err)
	}
	if err := Update(root, "edited", &Record{Source: SourceLocal}, nil); err != nil {
		t.Fatal(err)
	}
	if err := RecoverInvalidRecords(root); err != nil {
		t.Fatal(err)
	}
	backups, err := filepath.Glob(filepath.Join(root, lockFileName+".invalid-*"))
	if err != nil || len(backups) != 1 {
		t.Fatalf("recovery backups: %v %v", backups, err)
	}
	if raw, err := os.ReadFile(backups[0]); err != nil || string(raw) != "invalid" {
		t.Fatal("original index was not preserved")
	}
	records, err := Read(root)
	if err != nil || records["edited"].Source != SourceLocal {
		t.Fatal("valid index was replaced")
	}
}

func TestReadSnapshotKeepsOriginsAndFilesTogether(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "content")
	if err := Update(root, "selected", &Record{Version: "previous"}, func() error {
		return os.WriteFile(file, []byte("previous"), 0o644)
	}); err != nil {
		t.Fatal(err)
	}
	reading := make(chan struct{})
	writerStarted := make(chan struct{})
	writerApplied := make(chan struct{})
	writerDone := make(chan error, 1)
	go func() {
		<-reading
		close(writerStarted)
		writerDone <- Update(root, "selected", &Record{Version: "updated"}, func() error {
			close(writerApplied)
			return os.WriteFile(file, []byte("updated"), 0o644)
		})
	}()
	err := ReadSnapshot(root, func(origins map[string]Record) error {
		close(reading)
		<-writerStarted
		select {
		case <-writerApplied:
			return errors.New("concurrent installation changed files during a snapshot")
		case <-time.After(25 * time.Millisecond):
		}
		data, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		if string(data) != "previous" || origins["selected"].Version != "previous" {
			return fmt.Errorf("snapshot content=%q origin=%+v", data, origins["selected"])
		}
		return nil
	})
	if writeErr := <-writerDone; writeErr != nil {
		t.Fatal(writeErr)
	}
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-writerApplied:
	default:
		t.Fatal("installation did not resume after the snapshot completed")
	}
}

func TestReadMissingSkillsRoot(t *testing.T) {
	root := filepath.Join(t.TempDir(), "skills")
	records, err := Read(root)
	if err != nil || len(records) != 0 {
		t.Fatalf("Read() = %+v, %v, want empty records", records, err)
	}
	if _, err := os.Stat(root); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("reading an absent skills root created it: %v", err)
	}
}

func TestWriteLockRecordUsesAtomicReplace(t *testing.T) {
	t.Parallel()

	skillsRoot := t.TempDir()
	record := Record{Registry: "opencsg", Slug: "demo-skill", Version: "1.0.0", SHA256: "abc123"}
	if err := Update(skillsRoot, record.Slug, &record, nil); err != nil {
		t.Fatalf("writeLockRecord() error = %v", err)
	}

	path := lockFilePath(skillsRoot)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	var payload lockFile
	if err := json.Unmarshal(data, &payload); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if got := payload.Skills["demo-skill"].Version; got != "1.0.0" {
		t.Fatalf("Version = %q, want 1.0.0", got)
	}

	record.Version = "2.0.0"
	if err := Update(skillsRoot, record.Slug, &record, nil); err != nil {
		t.Fatalf("writeLockRecord() second error = %v", err)
	}
	data, err = os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile() second error = %v", err)
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		t.Fatalf("Unmarshal() second error = %v", err)
	}
	if got := payload.Skills["demo-skill"].Version; got != "2.0.0" {
		t.Fatalf("Version = %q, want 2.0.0", got)
	}
	matches, err := filepath.Glob(filepath.Join(skillsRoot, ".skill-lock-*.tmp"))
	if err != nil {
		t.Fatalf("Glob() error = %v", err)
	}
	if len(matches) != 0 {
		t.Fatalf("temporary lock files left behind: %v", matches)
	}
}

func TestFailedFileOperationRestoresInstallationRecord(t *testing.T) {
	for _, operation := range []string{"install", "replace", "delete"} {
		t.Run(operation, func(t *testing.T) {
			root := t.TempDir()
			previous := Record{Source: SourceMarket, Slug: "demo", SourceURL: "https://example.test/skills/owner/demo"}
			if operation != "install" {
				if err := Update(root, "demo", &previous, nil); err != nil {
					t.Fatal(err)
				}
			}
			before, err := Read(root)
			if err != nil {
				t.Fatal(err)
			}
			next := &Record{Source: SourceLocal}
			if operation == "delete" {
				next = nil
			}
			failure := errors.New("file operation failed")
			if err := Update(root, "demo", next, func() error { return failure }); !errors.Is(err, failure) {
				t.Fatalf("Update() error = %v, want file operation failure", err)
			}
			after, err := Read(root)
			if err != nil || len(after) != len(before) || after["demo"] != before["demo"] {
				t.Fatalf("records after failure = %+v, err = %v; want %+v", after, err, before)
			}
		})
	}
}

func TestConcurrentUpdatesKeepAllInstallationRecords(t *testing.T) {
	root := t.TempDir()
	var wg sync.WaitGroup
	for i := range 12 {
		wg.Go(func() {
			name := fmt.Sprintf("skill-%d", i)
			if err := Update(root, name, &Record{Source: SourceLocal}, nil); err != nil {
				t.Errorf("Update(%q) error = %v", name, err)
			}
		})
	}
	wg.Wait()
	records, err := Read(root)
	if err != nil || len(records) != 12 {
		t.Fatalf("records = %+v, err = %v; want 12 independent installations", records, err)
	}
	previous := records["skill-0"]
	if err := Update(root, "skill-0", &Record{Source: SourceMarket}, nil); err != nil {
		t.Fatal(err)
	}
	records, err = Read(root)
	if err != nil || !records["skill-0"].InstalledAt.Equal(previous.InstalledAt) || records["skill-0"].UpdatedAt.Before(previous.UpdatedAt) {
		t.Fatalf("replacement record = %+v, err = %v; want original installation time", records["skill-0"], err)
	}
}

func TestUnreadableRecordsDoNotApplyFileOperation(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(lockFilePath(root), 0o755); err != nil {
		t.Fatal(err)
	}
	applied := false
	err := Update(root, "demo", &Record{Source: SourceLocal}, func() error {
		applied = true
		return nil
	})
	if err == nil || applied {
		t.Fatalf("Update() error = %v, applied = %v; files must stay untouched", err, applied)
	}
}

func TestFullSourceURLPreservesLegacyRecords(t *testing.T) {
	root := t.TempDir()
	fixture := `{"skills":{
		"legacy":{"registry":"opencsg","slug":"legacy"},
		"debug":{"source":"market","registry_url":"https://old.example.test","remote_path":"owner/demo"}
	}}`
	if err := os.WriteFile(lockFilePath(root), []byte(fixture), 0o644); err != nil {
		t.Fatal(err)
	}
	before, err := Read(root)
	if err != nil {
		t.Fatal(err)
	}
	sourceURL := "https://custom.example.test/hub/skills/owner/demo?ref=release%2Fstable#readme"
	if err := Update(root, "demo", &Record{SourceURL: sourceURL}, nil); err != nil {
		t.Fatal(err)
	}
	after, err := Read(root)
	if err != nil {
		t.Fatal(err)
	}
	if record := after["demo"]; record.SourceURL != sourceURL || record.SourceKind() != SourceMarket {
		t.Fatalf("record = %+v, want the full URL unchanged", record)
	}
	if after["legacy"] != before["legacy"] || after["legacy"].SourceKind() != SourceMarket || after["legacy"].SourceURL != "" {
		t.Fatalf("legacy record = %+v, want the original fields preserved without guessing a URL", after["legacy"])
	}
	if after["debug"] != before["debug"] || after["debug"].SourceKind() != SourceMarket || after["debug"].SourceURL != "" {
		t.Fatalf("debug record = %+v, want the explicit source preserved while ignoring obsolete fields", after["debug"])
	}
}
