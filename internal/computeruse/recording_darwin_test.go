package computeruse

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDesktopRecordingLifecycle(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	fake := filepath.Join(dir, "ffmpeg")
	if err := os.WriteFile(fake, []byte(`#!/bin/sh
trap 'exit 255' INT
printf fragment
while true; do sleep 0.05; done
`), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CSGCLAW_RECORD_FFMPEG", fake)
	s := New(&frameDriver{})
	defer s.Close()
	if err := s.Share(t.Context(), "room", 42); err != nil {
		t.Fatal(err)
	}
	id := s.State("room").ShareID
	if _, err := s.Record("room", id, "record_start"); !errors.Is(err, ErrScope) {
		t.Fatal("single-window recording accepted")
	}
	if err := s.Stop("room", id); err != nil {
		t.Fatal(err)
	}
	if err := s.Share(t.Context(), "room", 0); err != nil {
		t.Fatal(err)
	}
	id = s.State("room").ShareID
	for _, stopShare := range []bool{false, true} {
		start, err := s.Record("room", id, "record_start")
		if err != nil || !start.Active {
			t.Fatalf("record_start: %v", err)
		}
		rec := s.recording
		for deadline := time.Now().Add(3 * time.Second); ; {
			if info, err := os.Stat(start.File); err == nil && info.Size() > 0 && info.Mode().Perm() == 0600 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("missing private recording")
			}
			time.Sleep(10 * time.Millisecond)
		}
		if second, err := s.Record("room", id, "record_start"); err != nil || second != start {
			t.Fatal("duplicate recorder")
		}
		if stopShare {
			err = s.Stop("room", id)
		} else {
			_, err = s.Record("room", id, "record_stop")
		}
		if err != nil || rec.status().Active || rec.status().Failed {
			t.Fatalf("recorder did not drain: %v %+v", err, rec.status())
		}
	}
}
