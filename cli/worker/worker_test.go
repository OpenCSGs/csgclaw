package worker

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"csgclaw/cli/command"
)

func TestWorkerRetriesUnauthorizedWithRefreshedCredentialFile(t *testing.T) {
	workerHome(t)
	dir := t.TempDir()
	tokenFile := filepath.Join(dir, "token")
	if err := os.WriteFile(tokenFile, []byte("expired-test-credential"), 0600); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(configPath, []byte(`
[models]
default = "fixture.fixture-model"
[models.providers.fixture]
base_url = "http://127.0.0.1:19090/v1"
api_key = "fixture-key"
models = ["fixture-model"]
`), 0600); err != nil {
		t.Fatal(err)
	}
	var refreshed atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("max_concurrent_runs") != "32" || r.URL.Query().Has("last_run") {
			t.Error("incorrect initial Worker capacity or run list")
		}
		if r.Header.Get("Authorization") == "Bearer expired-test-credential" {
			if err := os.WriteFile(tokenFile, []byte("refreshed-test-credential"), 0600); err != nil {
				t.Error(err)
			}
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		refreshed.Store(r.Header.Get("Authorization") == "Bearer refreshed-test-credential")
		w.WriteHeader(http.StatusForbidden)
	}))
	t.Cleanup(server.Close)
	ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	err := NewCmd().Run(ctx, &command.Context{Stderr: io.Discard}, []string{
		"--url", "ws" + strings.TrimPrefix(server.URL, "http"), "--computer", "computer_test",
		"--token-file", tokenFile,
	}, command.GlobalOptions{Config: configPath})
	if err == nil || !strings.Contains(err.Error(), "HTTP 403") || !refreshed.Load() {
		t.Fatalf("worker did not retry with the rotated credential, or retried a permanent rejection: %v", err)
	}
}

func TestWorkerRejectsInvalidCapacity(t *testing.T) {
	for _, value := range []string{"0", "-1", "33"} {
		err := NewCmd().Run(t.Context(), &command.Context{Stderr: io.Discard}, []string{"--max-concurrent-runs", value}, command.GlobalOptions{})
		if err == nil || !strings.Contains(err.Error(), "--max-concurrent-runs") {
			t.Errorf("limit %s: %v", value, err)
		}
	}
}

func TestWorkerURLRequiresTLSOutsideLoopback(t *testing.T) {
	for _, input := range []string{"ws://example.com/v1/worker/connect", "https://example.com", "wss://user:secret@example.com", "wss://example.com/?token=value"} {
		if _, err := workerURL(input, "computer_a"); err == nil {
			t.Errorf("accepted %q", input)
		}
	}
	u, err := workerURL("wss://example.com/v1/worker/connect", "computer_a")
	if err != nil || u != "wss://example.com/v1/worker/connect?computer_id=computer_a" {
		t.Fatalf("endpoint = %q, %v", u, err)
	}
}

func TestWorkerReadinessTracksAgentConnection(t *testing.T) {
	var ready atomic.Bool
	server, err := listenReadiness("127.0.0.1:0", ready.Load)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { server.Close() })
	client := &http.Client{Timeout: time.Second}
	for _, step := range []struct {
		ready bool
		path  string
		code  int
	}{
		{false, "/readyz", http.StatusServiceUnavailable},
		{true, "/readyz", http.StatusOK},
		{true, "/api/v1", http.StatusNotFound},
		{false, "/readyz", http.StatusServiceUnavailable},
	} {
		ready.Store(step.ready)
		response, err := client.Get("http://" + server.Addr + step.path)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != step.code {
			t.Errorf("GET %s ready=%t: got %d want %d", step.path, step.ready, response.StatusCode, step.code)
		}
	}
}
