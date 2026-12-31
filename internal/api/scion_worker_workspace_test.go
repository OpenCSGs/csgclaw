package api

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"csgclaw/internal/scionworker"
)

type scionCredentialFixture struct {
	scionClient
	secret  string
	revoked bool
}

func (c *scionCredentialFixture) Call(_ context.Context, name string, args map[string]any, dest any) error {
	switch name {
	case "agent_registry_token_create":
		return reviewGuardReply(dest, map[string]any{"secret": c.secret, "token": map[string]any{"token_id": "credential-id", "agent_id": args["agent"]}})
	case "agent_registry_token_revoke":
		c.revoked = args["token_id"] == "credential-id"
		return nil
	}
	return errors.New("unexpected operation")
}

func TestScionWorkerCredential(t *testing.T) {
	c := &scionCredentialFixture{secret: "scna_wk_test"}
	id, secret, err := issueScionWorkerCredential(t.Context(), c, "agent")
	if err != nil || id != "credential-id" || secret != c.secret || c.revoked {
		t.Fatal("incorrect token envelope handling")
	}
	c.secret = "invalid"
	if _, _, err := issueScionWorkerCredential(t.Context(), c, "agent"); !errors.Is(err, errScionWorkerCredential) || !c.revoked {
		t.Fatal("invalid credential should be revoked")
	}
}

func TestScionWorkerTextChat(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet && r.URL.Path == "/api/v1/agents/local" {
			_, _ = w.Write([]byte(`{"status":"running","runtime":{"name":"codex"}}`))
			return
		}
		var request struct {
			Input string                `json:"input"`
			Turn  agentSessionRelayTurn `json:"relay_turn"`
		}
		if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&request) != nil ||
			request.Input != "hello" || request.Turn.ExecutionMode != "read_only" || request.Turn.ScionWorkspace == "" {
			http.Error(w, "expected an isolated text turn", http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte(`{"status":"completed","output":[{"content":[{"type":"output_text","text":"hello back"}]}]}`))
	}))
	defer server.Close()
	h := &Handler{internalBaseURL: server.URL}
	task := scionworker.Task{ID: "task-1", AgentID: "remote-dev", Prompt: "hello"}
	answer, err := h.executeScionTask(t.Context(), "local", task, "", "")
	if err != nil || answer != "hello back" {
		t.Fatalf("text chat: %q, %v", answer, err)
	}
}

func TestScionWorkerWorkspace(t *testing.T) {
	dir := t.TempDir()
	w := scionTaskWorkspace{assignment: scionworker.Assignment{Paths: []string{"a.go", "a_test.go", "unchanged", "missing"}}, baseline: make(map[string][32]byte)}
	var archive bytes.Buffer
	tarWriter := tar.NewWriter(&archive)
	for _, name := range []string{"a.go", "unchanged"} {
		if err := tarWriter.WriteHeader(&tar.Header{Name: name, Size: 3, Mode: 0600}); err != nil {
			t.Fatal(err)
		}
		if _, err := tarWriter.Write([]byte("old")); err != nil {
			t.Fatal(err)
		}
	}
	if err := tarWriter.Close(); err != nil {
		t.Fatal(err)
	}
	if err := w.extract(dir, &archive); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a.go", "a_test.go", "unrelated"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("new"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := w.delivery(dir, "checked")
	var out scionworker.Delivery
	if err != nil || json.Unmarshal([]byte(raw), &out) != nil || len(out.Files) != 2 || out.Files[0].Path != "a.go" || out.Files[1].Path != "a_test.go" {
		t.Fatalf("incorrect file selection: %s %v", raw, err)
	}
	w.assignment.Paths = nil
	raw, err = w.delivery(dir, `{"paths":["a.go","a_test.go","unchanged"],"verification":"passed"}`)
	if err != nil || json.Unmarshal([]byte(raw), &out) != nil || len(out.Files) != 2 || out.Files[1].Path != "a_test.go" || out.Verification != "passed" {
		t.Fatalf("expected only the selected changes: %s %v", raw, err)
	}
	for _, paths := range []string{`["../a.go"]`, `[".env"]`, `["a.go","a.go"]`, `["missing"]`} {
		if _, err := w.delivery(dir, `{"paths":`+paths+`,"verification":"checked"}`); err == nil {
			t.Fatalf("accepted invalid delivery %s", paths)
		}
	}
	if err := os.Remove(filepath.Join(dir, "a.go")); err != nil {
		t.Fatal(err)
	}
	if _, err := w.delivery(dir, `{"paths":["a.go"],"verification":"checked"}`); err == nil {
		t.Fatal("silently omitted a deleted file")
	}
}

func TestScionWorkerArchiveRejectsUnsafeEntries(t *testing.T) {
	for _, header := range []tar.Header{{Name: "../outside"}, {Name: "/absolute"}, {Name: "link", Typeflag: tar.TypeSymlink, Linkname: "../outside"}, {Name: ".scion/config"}} {
		var archive bytes.Buffer
		writer := tar.NewWriter(&archive)
		if err := writer.WriteHeader(&header); err != nil {
			t.Fatal(err)
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		w := scionTaskWorkspace{baseline: make(map[string][32]byte)}
		if err := w.extract(t.TempDir(), &archive); err == nil {
			t.Fatalf("accepted unsafe archive entry %q", header.Name)
		}
	}
}
