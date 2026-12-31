package scionworker

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestScionWorkerProtocol(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var task Task
		if r.Header.Get(TaskTokenHeader) != "private-token" || r.Header.Get("Authorization") != "Bearer local-key" || json.NewDecoder(r.Body).Decode(&task) != nil || task.ID != "task-1" || task.AgentID != "scn-agent" || task.Repo != "acme/demo" || task.Prompt != "fix the issue" {
			t.Error("incorrect worker request")
			w.WriteHeader(400)
			return
		}
		fmt.Fprint(w, `{"path":"pkg/demo.go","content":"package demo"}`)
	}))
	defer server.Close()
	t.Setenv("CSGCLAW_SCION_WORKER_KEY", "local-key")
	t.Setenv("CSGCLAW_SCION_WORKER_URL", server.URL)
	t.Setenv("SCION_TASK_ID", "task-1")
	t.Setenv("SCION_AGENT_ID", "scn-agent")
	t.Setenv("SCION_REPO", "acme/demo")
	t.Setenv("SCION_TASK_TOKEN", "private-token")
	var output bytes.Buffer
	if err := Run(t.Context(), strings.NewReader(`{"input":{"prompt":"fix the issue"},"credential":"private-token"}`), &output); err != nil || !json.Valid(output.Bytes()) || strings.Contains(output.String(), "private-token") {
		t.Fatal("invalid worker result")
	}
	for _, input := range []string{`{}`, `{"input":{"prompt":""}}`, `{"input":{"prompt":"` + strings.Repeat("x", MaxInput) + `"}}`} {
		output.Reset()
		if err := Run(t.Context(), strings.NewReader(input), &output); err == nil || output.Len() != 0 {
			t.Fatal("accepted invalid task")
		}
	}
}

func TestScionWorkerReportsOnlyKnownFailures(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var task Task
		if err := json.NewDecoder(r.Body).Decode(&task); err != nil {
			t.Error(err)
		}
		http.Error(w, task.Prompt, http.StatusInternalServerError)
	}))
	defer server.Close()
	t.Setenv("CSGCLAW_SCION_WORKER_KEY", "local-key")
	t.Setenv("CSGCLAW_SCION_WORKER_URL", server.URL)
	t.Setenv("SCION_TASK_ID", "task-1")
	t.Setenv("SCION_AGENT_ID", "agent")
	for _, tc := range []struct{ body, want string }{
		{"scion_config_invalid", "scion_config_invalid"},
		{"scion_config_invalid: private", "Scion task could not be executed"},
		{"private", "Scion task could not be executed"},
	} {
		var output bytes.Buffer
		err := Run(t.Context(), strings.NewReader(`{"prompt":"`+tc.body+`"}`), &output)
		if err == nil || err.Error() != tc.want || output.Len() != 0 {
			t.Fatalf("unexpected worker response: %v %q", err, output.String())
		}
	}
}
