package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"csgclaw/internal/agentengine/contract"
	"csgclaw/internal/agentsession"
	"github.com/gorilla/websocket"
)

func TestWorkerReplaysTerminalReceiptWithNativeOutput(t *testing.T) {
	for _, outcome := range []struct {
		name       string
		status     string
		errorCode  string
		missing    bool
		historyErr error
	}{
		{name: "completed", status: "completed"},
		{name: "failed", status: "failed", errorCode: "attachment_delivery_failed"},
		{name: "missing native turn", status: "completed", missing: true},
		{name: "native read failure", status: "completed", missing: true, historyErr: context.DeadlineExceeded},
		{name: "failed without native turn", status: "failed", errorCode: "engine_turn_failed", missing: true},
	} {
		t.Run(outcome.name, func(t *testing.T) {
			state := t.TempDir()
			dir := filepath.Join(state, "worker-history", "agent-agent_1", "session_1")
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "run_1.started"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
			body, err := json.Marshal(map[string]any{
				"response_id": "run_1", "status": outcome.status, "error_code": outcome.errorCode,
				"native_session": "thread_old", "native_turn": "turn_1",
				"files": []attachment{{ID: "file_1"}},
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := writeHistory(dir, "run_1", body); err != nil {
				t.Fatal(err)
			}
			exec := executor{state: state, history: func(ctx context.Context, agent, session, native string) (contract.NativeHistory, error) {
				if ctx.Err() != nil || agent != "agent_1" || session != "session_1" || native != "thread_old" {
					t.Fatalf("unexpected replay binding: %q, %q, %q, %v", agent, session, native, ctx.Err())
				}
				if outcome.historyErr != nil {
					return contract.NativeHistory{}, outcome.historyErr
				}
				turns := []contract.NativeTurn{{ID: "later_turn", Output: "another turn"}}
				if !outcome.missing {
					turns = append([]contract.NativeTurn{{ID: "turn_1", Output: "original output"}}, turns...)
				}
				return contract.NativeHistory{Session: native, Turns: turns}, nil
			}}
			var terminal frame
			expired, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
			defer cancel()
			exec.run(expired, frame{Agent: "agent_1", Session: "session_1", Run: "run_1"}, func(f frame) error {
				terminal = f
				return nil
			})
			var result struct {
				Output            string `json:"output_text"`
				OutputUnavailable bool   `json:"output_unavailable"`
				Files             []attachment
			}
			if err := json.Unmarshal(terminal.Body, &result); err != nil {
				t.Fatal(err)
			}
			output := "original output"
			if outcome.missing {
				output = ""
			}
			if terminal.Type != "completed" || terminal.Status != outcome.status || terminal.ErrorCode != outcome.errorCode ||
				terminal.NativeSession != "thread_old" || terminal.NativeTurn != "turn_1" ||
				result.Output != output || result.OutputUnavailable != outcome.missing ||
				len(result.Files) != 1 || result.Files[0].ID != "file_1" {
				t.Fatalf("replayed frame = %#v, result = %#v", terminal, result)
			}
		})
	}
}

func TestWorkerHistoryPageRespectsSerializedSize(t *testing.T) {
	for name, text := range map[string]string{
		"plain":   strings.Repeat("x", 6144),
		"escaped": strings.Repeat("<", 6144),
	} {
		t.Run(name, func(t *testing.T) {
			exec := executor{state: t.TempDir()}
			request := frame{Agent: "agent_1", Session: "session_1"}
			dir := exec.receiptDir(request.Agent, request.Session)
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			const entries = 20
			native := contract.NativeHistory{Session: "thread_1"}
			exec.history = func(context.Context, string, string, string) (contract.NativeHistory, error) { return native, nil }
			for i := range entries {
				id := fmt.Sprintf("run_%02d", i)
				native.Turns = append(native.Turns, contract.NativeTurn{ID: id, Input: text, Output: text})
				body, err := json.Marshal(receiptFields{Run: id, Status: "completed", NativeSession: native.Session, NativeTurn: id})
				if err != nil {
					t.Fatal(err)
				}
				if err := writeHistory(dir, id, body); err != nil {
					t.Fatal(err)
				}
			}
			end := entries
			for end > 0 {
				body := exec.readHistory(t.Context(), request)
				if len(body) > 224<<10 {
					t.Fatalf("history page is %d bytes", len(body))
				}
				var page struct {
					Data       []historyItem `json:"data"`
					NextBefore string        `json:"next_before"`
				}
				if err := json.Unmarshal(body, &page); err != nil {
					t.Fatal(err)
				}
				if len(page.Data) == 0 || len(page.Data) > end {
					t.Fatalf("invalid history page: %s", body)
				}
				end -= len(page.Data)
				for i, item := range page.Data {
					id := fmt.Sprintf("run_%02d", end+i)
					if item.Run != id || item.Input != text || item.Output != text {
						t.Fatalf("expected complete history item %s, got %s", id, item.Run)
					}
				}
				if end == 0 {
					if page.NextBefore != "" {
						t.Fatalf("unexpected cursor on the last page: %s", page.NextBefore)
					}
				} else if page.NextBefore != page.Data[0].Run {
					t.Fatalf("next cursor = %q, want %q", page.NextBefore, page.Data[0].Run)
				}
				request.Before = page.NextBefore
			}
		})
	}
}

func TestWorkerHistoryContinuesPastOversizedReceipt(t *testing.T) {
	exec := executor{state: t.TempDir()}
	req := frame{Agent: "agent_1", Session: "session_1"}
	dir := exec.receiptDir(req.Agent, req.Session)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	files := make([]string, 2500)
	for i := range files {
		files[i] = fmt.Sprintf("%090d%04d", 0, i)
	}
	exec.history = func(context.Context, string, string, string) (contract.NativeHistory, error) {
		return contract.NativeHistory{Session: "thread_1", Turns: []contract.NativeTurn{{ID: "turn_1", Input: "earlier"}}}, nil
	}
	for _, item := range []receiptFields{
		{Run: "run_1", Status: "completed", NativeSession: "thread_1", NativeTurn: "turn_1"},
		{Run: "run_2", Status: "completed", InputFiles: files},
	} {
		data, err := json.Marshal(item)
		if err != nil {
			t.Fatal(err)
		}
		if err := writeHistory(dir, item.Run, data); err != nil {
			t.Fatal(err)
		}
	}
	var page struct {
		Data       []historyItem `json:"data"`
		NextBefore string        `json:"next_before"`
	}
	body := exec.readHistory(t.Context(), req)
	if err := json.Unmarshal(body, &page); err != nil || len(page.Data) != 1 ||
		page.Data[0].Run != "run_2" || !page.Data[0].Omitted || page.NextBefore != "run_2" {
		t.Fatalf("oversized receipt page = %s, %v", body, err)
	}
	req.Before = page.NextBefore
	page.Data = nil
	body = exec.readHistory(t.Context(), req)
	if err := json.Unmarshal(body, &page); err != nil || len(page.Data) != 1 ||
		page.Data[0].Input != "earlier" || page.NextBefore != "" {
		t.Fatalf("earlier history page = %s, %v", body, err)
	}
}

func TestWorkerHistoryDoesNotDelayCancellation(t *testing.T) {
	ctx, stop := context.WithTimeout(t.Context(), 4*time.Second)
	defer stop()
	turnCtx, cancelTurn := context.WithCancel(ctx)
	defer cancelTurn()
	reading, release := make(chan struct{}), make(chan struct{})
	exec := executor{
		state: t.TempDir(), assigned: "agent_1",
		active: &runningTurn{request: frame{Run: "run_1"}, ctx: turnCtx, cancel: cancelTurn},
		history: func(ctx context.Context, _, _, native string) (contract.NativeHistory, error) {
			close(reading)
			select {
			case <-release:
				return contract.NativeHistory{Session: native}, nil
			case <-ctx.Done():
				return contract.NativeHistory{}, ctx.Err()
			}
		},
	}
	dir := exec.receiptDir(exec.assigned, "session_1")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeHistory(dir, "run_1", []byte(`{"response_id":"run_1","status":"completed","native_session":"thread_1"}`)); err != nil {
		t.Fatal(err)
	}
	peers := make(chan *websocket.Conn, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upgrade := websocket.Upgrader{}
		peer, err := upgrade.Upgrade(w, r, nil)
		if err == nil {
			peers <- peer
		}
	}))
	t.Cleanup(server.Close)
	conn, _, err := websocket.DefaultDialer.DialContext(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	peer := <-peers
	defer peer.Close()
	go exec.connect(ctx, conn, 5*time.Second)
	if err := peer.WriteJSON(frame{Type: "history.read", Agent: "agent_1", Session: "session_1", Request: "history_1"}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-reading:
	case <-ctx.Done():
		t.Fatal("history operation did not start")
	}
	if err := peer.WriteJSON(frame{Type: "run.cancel", Agent: "agent_1", Run: "run_1"}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-turnCtx.Done():
		if ctx.Err() != nil {
			t.Fatal("run cancellation waited for the history read")
		}
	case <-ctx.Done():
		t.Fatal("run cancellation waited for the history read")
	}
	close(release)
	if err := peer.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	var reply frame
	if err := peer.ReadJSON(&reply); err != nil || reply.Type != "history.result" || reply.Request != "history_1" {
		t.Fatalf("history reply = %#v, %v", reply, err)
	}
}

type workerTestEngine struct {
	contract.Interface
	agents       contract.AgentInterface
	conversation contract.ConversationInterface
}

func (e workerTestEngine) Agents() contract.AgentInterface {
	return e.agents
}

func (e workerTestEngine) Conversations(string) contract.ConversationInterface {
	return e.conversation
}

type workerTestConversation struct {
	contract.ConversationInterface
}

func (workerTestConversation) Files() contract.FileInterface { return nil }

func TestWorkerPersistsFailureBeforeDispatch(t *testing.T) {
	request := frame{Agent: "agent_1", Session: "session_1", Run: "run_1"}
	bindings, err := agentsession.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	exec := executor{
		bindings: bindings,
		state:    t.TempDir(),
		engine:   workerTestEngine{conversation: workerTestConversation{}},
		history: func(context.Context, string, string, string) (contract.NativeHistory, error) {
			return contract.NativeHistory{}, errors.New("cannot open native history")
		},
	}
	var original frame
	exec.run(t.Context(), request, func(f frame) error {
		original = f
		return nil
	})
	if binding, ok := bindings.Lookup("agent-agent_1", request.Session); !ok || !strings.HasPrefix(binding.ConversationKey, "conv_") {
		t.Fatalf("missing server session binding: %+v", binding)
	}
	restarted := executor{state: exec.state}
	var replayed frame
	restarted.run(t.Context(), request, func(f frame) error {
		replayed = f
		return nil
	})
	if original.Status != "failed" || original.ErrorCode != "native_history_unavailable" ||
		replayed.Status != original.Status || replayed.ErrorCode != original.ErrorCode {
		t.Fatalf("original = %#v, replayed = %#v", original, replayed)
	}
}

type workerTestAgentCollection struct {
	contract.AgentInterface
	adapter string
}

func (c workerTestAgentCollection) Get(context.Context, string, contract.AgentGetOptions) (contract.Agent, error) {
	return contract.Agent{ID: "agent-agent_1", Spec: contract.AgentSpec{Role: contract.AgentRoleWorker, Runtime: contract.RuntimeSpec{Adapter: c.adapter}}}, nil
}

func TestWorkerRejectsRuntimeAdapterChangeForExistingAgent(t *testing.T) {
	exec := executor{engine: workerTestEngine{agents: workerTestAgentCollection{adapter: "codex"}}}
	if err := exec.apply(t.Context(), agentSpec{ID: "agent_1", Adapter: "dsh", Generation: 2}); !errors.Is(err, errWorkerAdapterChange) {
		t.Fatalf("applying a DSH assignment to the existing Codex agent returned %v", err)
	}
}

func TestWorkerHeartbeatsExpireHalfOpenSocketWithoutCancellingRun(t *testing.T) {
	const timeout = 240 * time.Millisecond
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	turnCtx, cancelTurn := context.WithCancel(ctx)
	defer cancelTurn()
	deadline, _ := ctx.Deadline()
	request := frame{Type: "run.start", Agent: "agent_1", Session: "session_1", Run: "run_1", Deadline: &deadline}
	active := &runningTurn{request: request, ctx: turnCtx, cancel: cancelTurn}
	exec := executor{assigned: request.Agent, active: active}
	pongs := make(chan string, 5)
	peerErr := make(chan error, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upgrade := websocket.Upgrader{}
		peer, err := upgrade.Upgrade(w, r, nil)
		if err != nil {
			peerErr <- err
			return
		}
		defer peer.Close()
		if err := peer.WriteJSON(request); err != nil {
			peerErr <- err
			return
		}
		peer.SetPongHandler(func(message string) error {
			pongs <- message
			return nil
		})
		go func() { _, _, _ = peer.ReadMessage() }()
		for i := range 5 {
			if err := peer.WriteControl(websocket.PingMessage, []byte(fmt.Sprint(i)), time.Now().Add(time.Second)); err != nil {
				peerErr <- err
				return
			}
			select {
			case <-time.After(timeout / 3):
			case <-ctx.Done():
				return
			}
		}
		// Keep the peer open but stop heartbeats, as with a half-open link.
		<-ctx.Done()
	}))
	t.Cleanup(server.Close)

	conn, _, err := websocket.DefaultDialer.DialContext(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	closed := make(chan error, 1)
	go func() { closed <- exec.connect(ctx, conn, timeout) }()
	for i := range 5 {
		select {
		case message := <-pongs:
			if message != fmt.Sprint(i) {
				t.Fatalf("heartbeat %d returned pong %q", i, message)
			}
		case err := <-peerErr:
			t.Fatal(err)
		case err := <-closed:
			t.Fatalf("connection closed while receiving heartbeats: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	if !exec.ready.Load() {
		t.Fatal("Worker should be ready while heartbeats are arriving")
	}
	select {
	case err := <-closed:
		var netErr net.Error
		if errors.Is(err, context.DeadlineExceeded) || !errors.As(err, &netErr) || !netErr.Timeout() {
			t.Fatalf("connection ended without a heartbeat read timeout: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("missing heartbeats did not close the connection")
	}
	if exec.ready.Load() || exec.lastRun() != request.Run || turnCtx.Err() != nil {
		t.Fatal("expired socket should clear readiness and leave the run available for reconnection")
	}
}

func TestWorkerRejectsDigestChangeWithinGeneration(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	peers := make(chan *websocket.Conn, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upgrade := websocket.Upgrader{}
		if peer, err := upgrade.Upgrade(w, r, nil); err == nil {
			peers <- peer
		}
	}))
	defer srv.Close()
	conn, _, err := websocket.DefaultDialer.DialContext(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	peer := <-peers
	defer peer.Close()
	if err := peer.SetReadDeadline(time.Now().Add(4 * time.Second)); err != nil {
		t.Fatal(err)
	}
	exec := executor{engine: workerTestEngine{agents: workerTestAgentCollection{adapter: "codex"}}, start: func(context.Context, string) error { return nil }}
	done := make(chan error, 1)
	go func() { done <- exec.connect(ctx, conn, 5*time.Second) }()
	spec := agentSpec{ID: "agent_1", Adapter: "codex", Generation: 1}
	send := func() {
		t.Helper()
		if err := peer.WriteJSON(frame{Type: "agent.apply", Agent: spec.ID, Spec: &spec}); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		send()
		var reply frame
		if err := peer.ReadJSON(&reply); err != nil || reply.Type != "applied" || reply.Generation != spec.Generation || reply.TemplateDigest != "" {
			t.Fatalf("replay: %+v %v", reply, err)
		}
	}
	spec.TemplateDigest = strings.Repeat("a", 64)
	send()
	var reply frame
	if err := peer.ReadJSON(&reply); err == nil {
		t.Fatalf("acknowledged unapplied digest: %+v", reply)
	}
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "digest") {
			t.Fatalf("unexpected error: %v", err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

func TestReceiptsAreScopedToCanonicalAgentAndSession(t *testing.T) {
	exec := executor{state: t.TempDir()}
	dir := exec.receiptDir("one", "sess")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := writeHistory(dir, "run", []byte(`{"response_id":"run","status":"completed"}`)); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		agent, session string
		want           int
	}{{"agent-one", "sess", 1}, {"two", "sess", 0}, {"one", "other", 0}} {
		var page struct {
			Data []historyItem `json:"data"`
		}
		raw := exec.readHistory(t.Context(), frame{Agent: tc.agent, Session: tc.session})
		if err := json.Unmarshal(raw, &page); err != nil || len(page.Data) != tc.want {
			t.Fatalf("history for %s/%s = %s", tc.agent, tc.session, raw)
		}
	}
}

func TestWorkerRetriesAssignmentAfterStartupFailure(t *testing.T) {
	spec := agentSpec{ID: "agent_1", Adapter: "codex", Generation: 1}
	var starts int
	s := executor{state: t.TempDir(), engine: workerTestEngine{agents: workerTestAgentCollection{adapter: spec.Adapter}}, start: func(context.Context, string) error {
		starts++
		if starts == 2 {
			return errors.New("runtime unavailable")
		}
		return nil
	}}
	for i, g := range []int64{1, 2, 1, 1} {
		spec.Generation = g
		err := s.applyAssignment(t.Context(), spec)
		if (err != nil) != (i == 1) {
			t.Fatalf("assignment %d: %v", i, err)
		}
	}
	if starts != 3 {
		t.Fatalf("expected initial start, failed refresh and one recovery, got %d starts", starts)
	}
}

func TestWorkerProgressMatchesNativeTools(t *testing.T) {
	exec := executor{state: t.TempDir(), releaseEnv: map[string]string{"PRIVATE": "privatevalue"}}
	tool := contract.ToolActivity{Kind: "exec_command", Title: "Run shell command", ID: "call", Status: "completed", Payload: map[string]any{"command": "printf ready", "aggregatedOutput": "ready", "cwd": "hidden", "private": "hidden"}}
	var progress struct{ Tool contract.NativeTool }
	b := exec.progress(contract.TurnEvent{Kind: contract.TurnEventToolCallUpdate, Tool: &tool, Text: "hidden"})
	if json.Unmarshal(b, &progress) != nil || strings.Contains(string(b), "hidden") || progress.Tool.Input != "printf ready" || progress.Tool.Output != "ready" {
		t.Fatal("incorrect live projection")
	}
	req := frame{Agent: "agent_1", Session: "session_1"}
	dir := exec.receiptDir(req.Agent, req.Session)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	rec, _ := json.Marshal(receiptFields{Run: "run_1", Status: "completed", NativeSession: "thread", NativeTurn: "t1"})
	if err := writeHistory(dir, "run_1", rec); err != nil {
		t.Fatal(err)
	}
	exec.history = func(context.Context, string, string, string) (contract.NativeHistory, error) {
		return contract.NativeHistory{Session: "thread", Turns: []contract.NativeTurn{{ID: "t1", Output: "reply", Tools: []contract.NativeTool{progress.Tool, {Kind: "test", Output: "privatevalue"}}}}}, nil
	}
	data := exec.readHistory(t.Context(), req)
	if strings.Contains(string(data), "privatevalue") || !strings.Contains(string(data), "printf ready") || !strings.Contains(string(data), "redacted") {
		t.Fatal("incorrect history projection")
	}
	req.View = "final"
	if data := string(exec.readHistory(t.Context(), req)); strings.Contains(data, "tools") || !strings.Contains(data, "reply") {
		t.Fatal("final history exposed tools")
	}
	tool.Payload = map[string]any{"command": "curl -H 'Authorization: Bearer hidden'", "aggregatedOutput": "privatevalue"}
	if b := string(exec.progress(contract.TurnEvent{Tool: &tool})); strings.Contains(b, "hidden") || strings.Contains(b, "privatevalue") {
		t.Fatal("credentials escaped")
	}
}
