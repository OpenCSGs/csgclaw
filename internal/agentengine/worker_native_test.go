package agentengine

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"csgclaw/internal/agentengine/contract"
	"csgclaw/internal/runtime"
	"csgclaw/internal/runtime/codex"
)

type workerCodexBinary string

func (b workerCodexBinary) Ensure(context.Context) (string, error) { return string(b), nil }

// Run a real shared app-server against an isolated model endpoint. A crash
// after turn/start must retain the original thread and produce one continuation.
func TestWorkerNativeCrashContinuation(t *testing.T) {
	bin := os.Getenv("CSGCLAW_TEST_CODEX_BINARY")
	if bin == "" {
		t.Skip("set CSGCLAW_TEST_CODEX_BINARY to run native Codex")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", filepath.Join(home, "host"))
	var requests atomic.Int32
	pending := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["tools"] == nil {
			http.NotFound(w, r)
			return
		}
		payload, _ := json.Marshal(body["input"])
		switch requests.Add(1) {
		case 1:
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, `data: {"type":"response.created","response":{"id":"initial"}}

data: {"type":"response.output_item.done","item":{"type":"function_call","id":"write-once","call_id":"write-once","name":"exec_command","arguments":"{\"cmd\":\"printf x >> worker-receipt.txt\",\"yield_time_ms\":1000}"}}

data: {"type":"response.completed","response":{"id":"initial","usage":{"input_tokens":10,"output_tokens":5,"total_tokens":15}}}

`)
			return
		case 2:
			close(pending)
			select {
			case <-r.Context().Done():
			case <-ctx.Done():
			}
			return
		case 3:
			if strings.Count(string(payload), "ORIGINAL_WORKER_INSTRUCTION") != 1 || !strings.Contains(string(payload), "Continue the interrupted Worker") {
				t.Error("history was lost or the initial instruction was resubmitted")
			}
		default:
			t.Error("unexpected replay")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"type\":\"response.created\",\"response\":{\"id\":\"fixture\"}}\n\n")
		fmt.Fprint(w, "data: {\"type\":\"response.output_item.done\",\"item\":{\"type\":\"message\",\"role\":\"assistant\",\"id\":\"msg-1\",\"content\":[{\"type\":\"output_text\",\"text\":\"resumed\"}]}}\n\n")
		fmt.Fprint(w, "data: {\"type\":\"response.completed\",\"response\":{\"id\":\"fixture\",\"usage\":{\"input_tokens\":10,\"output_tokens\":5,\"total_tokens\":15}}}\n\n")
	}))
	defer server.Close()
	defer cancel()
	profile := runtime.Profile{Provider: "api", BaseURL: server.URL, APIKey: "test-worker", ModelID: "gpt-5.4"}
	rt := codex.New(codex.Dependencies{BinaryProvider: workerCodexBinary(bin), EventSink: codex.NewEventSink(), DisableNativeMemory: true, SharedHome: filepath.Join(home, "shared"),
		AgentHome: func(id string) (string, error) { return filepath.Join(home, "agents", id), nil },
		ResolveAgent: func(runtime.Handle) (codex.AgentRef, error) {
			return codex.AgentRef{ID: "agent-worker", Name: "worker", Profile: profile}, nil
		},
	})
	defer rt.Close()
	if _, err := rt.New(ctx, runtime.Spec{RuntimeID: "rt-worker", AgentID: "agent-worker", AgentName: "worker", Profile: profile}); err != nil {
		t.Fatal(err)
	}
	workspace, err := rt.WorkspaceDir("rt-worker")
	if err != nil || !strings.HasPrefix(workspace, home+string(os.PathSeparator)) {
		t.Fatalf("unexpected workspace %q: %v", workspace, err)
	}
	pid := rt.AppServerStatus().PID
	if pid <= 1 {
		t.Fatal("no shared app-server")
	}
	result := make(chan TurnResult, 1)
	req := testWorkerRequest()
	var saved contract.WorkerCheckpoint
	req.Worker.Checkpoint = func(p contract.WorkerCheckpoint, final bool) *TurnError {
		if final {
			saved = p
		}
		return nil
	}
	go func() { result <- runTurn(ctx, rt.Conversation("rt-worker"), req, nil) }()
	select {
	case <-pending:
	case r := <-result:
		t.Fatalf("early result: %v", r.Error)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	proc, err := os.FindProcess(pid)
	if err != nil {
		t.Fatal(err)
	}
	if rt.AppServerStatus().PID != pid {
		t.Fatal("process changed before test crash")
	}
	if err := proc.Kill(); err != nil {
		t.Fatal(err)
	}
	select {
	case r := <-result:
		data, readErr := os.ReadFile(filepath.Join(workspace, "worker-receipt.txt"))
		if readErr != nil || string(data) != "x" {
			t.Errorf("expected exactly one write, got %q: %v", data, readErr)
		}
		if saved.Completed != 1 || saved.Pending != 0 {
			t.Errorf("incorrect tool receipts: %+v", saved)
		}
		if r.Status != TurnSucceeded || r.Output != "resumed" || requests.Load() != 3 || rt.AppServerStatus().PID == pid {
			t.Fatalf("native recovery: %s %v, requests=%d, server=%+v", r.Status, r.Error, requests.Load(), rt.AppServerStatus())
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

func testWorkerRequest() TurnRequest {
	current := func() bool { return true }
	return TurnRequest{ID: "worker-turn", ConversationKey: "room:task-42", Input: textInput("ORIGINAL_WORKER_INSTRUCTION"), Worker: &contract.WorkerDispatch{TaskID: "task-42", Attempt: 2, Current: current, CanResume: current, Checkpoint: func(contract.WorkerCheckpoint, bool) *TurnError { return nil }}}
}
