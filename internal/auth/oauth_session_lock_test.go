package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"csgclaw/internal/localstore"
)

func TestOAuthRotationDuringAnotherProcessSectionWrite(t *testing.T) {
	const env = "CSGCLAW_TEST_OAUTH_CONCURRENT_STATE"
	if path := os.Getenv(env); path != "" {
		// A startup migration must wait for the other process's section write.
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		defer cancel()
		err := localstore.WithRootStateLock(ctx, filepath.Dir(path), func() error {
			return errors.New("migration entered during a section write")
		})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("migration lock: %v", err)
		}
		record, ok, err := NewStore(path).ValidRecord(t.Context(), nil, "")
		if err != nil || !ok || record.OAuth == nil || record.OAuth.RefreshToken != "new-refresh" {
			t.Fatalf("child rotation failed: %v", err)
		}
		return
	}

	started := make(chan struct{}, 1)
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started <- struct{}{}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, testRotatedToken)
	}))
	defer hub.Close()
	path := filepath.Join(t.TempDir(), localstore.RootStateFileName)
	store := NewStore(path)
	if err := store.Save(testOAuthGrant(hub.URL)); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	child := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestOAuthRotationDuringAnotherProcessSectionWrite$")
	child.Env = append(os.Environ(), env+"="+path)
	child.Stdout, child.Stderr = os.Stdout, os.Stderr
	done := make(chan error, 1)
	err := localstore.UpdateObjectSection(path, "installations", func(section map[string]json.RawMessage) error {
		if err := child.Start(); err != nil {
			return err
		}
		go func() { done <- child.Wait() }()
		// Release the state lock as soon as the child requests a new token.
		select {
		case <-started:
			section["demo"] = json.RawMessage("true")
			return nil
		case err := <-done:
			return fmt.Errorf("child exited before refresh: %v", err)
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	record, ok, err := store.Load()
	if err != nil || !ok || record.OAuth == nil || record.OAuth.RefreshToken != "new-refresh" {
		t.Fatalf("section write lost the rotated refresh token: %v", err)
	}
	var installations map[string]bool
	if _, err := localstore.ReadSection(path, "installations", &installations); err != nil || !installations["demo"] {
		t.Fatalf("rotation lost the installation update: %v", err)
	}
}
