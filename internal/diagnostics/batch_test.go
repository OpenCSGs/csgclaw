package diagnostics

import (
	"bytes"
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"
)

func TestConcurrentDiagnosticBatchIsCompleteOnExport(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		store := New(dir)
		journal := NewLogJournal(filepath.Join(dir, "logs"))
		r := store.Begin("room", "source", "", "agent", "turn")
		id := r.Snapshot().ID
		for i := range 80 {
			r.Capture("burst", i)
			journal.Add(LogEntry{At: time.Now(), TurnID: "turn", Level: "INFO", Message: "step"})
			synctest.Wait()
		}
		r.Finish("succeeded")
		started := time.Now()
		if err := store.Flush(t.Context()); err != nil {
			t.Fatal(err)
		}
		if err := journal.Flush(t.Context()); err != nil {
			t.Fatal(err)
		}
		if elapsed := time.Since(started); elapsed >= 100*time.Millisecond {
			t.Fatalf("flush delayed by writer window: %s", elapsed)
		}
		for _, file := range []string{filepath.Join(dir, "context", id+".jsonl.gz"), filepath.Join(dir, "logs", logTurnKey("turn"))} {
			data, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			reader := bytes.NewReader(data)
			z, err := gzip.NewReader(reader)
			if err != nil {
				t.Fatal(err)
			}
			z.Multistream(false)
			if _, err := io.Copy(io.Discard, z); err != nil {
				t.Fatal(err)
			}
			if err := z.Close(); err != nil {
				t.Fatal(err)
			}
			if reader.Len() != 0 {
				t.Fatalf("unbatched writes to %s", file)
			}
		}
		restored := New(dir)
		if entry, ok := restored.Get("room", id); !ok || entry.Status != "succeeded" {
			t.Fatal("lost final status")
		}
		entries := contextEntries(t, restored, id)
		if len(entries) != 81 {
			t.Fatalf("stored %d entries", len(entries))
		}
		for i, e := range entries {
			if e.Sequence != uint64(i+1) {
				t.Fatal("lost record order")
			}
		}
		count := 0
		if err := journal.Read(t.Context(), "turn", nil, func(e LogEntry) error { count++; return nil }); err != nil || count != 80 {
			t.Fatalf("log export count=%d err=%v", count, err)
		}
	})
}
