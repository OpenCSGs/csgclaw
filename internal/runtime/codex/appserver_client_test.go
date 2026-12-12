package codex

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"csgclaw/internal/diagnostics"
)

func TestAppServerClientRequestHandlesResponse(t *testing.T) {
	writer := &lockedStringWriter{}
	client := newAppServerClient(writer, nil)

	resultCh := make(chan json.RawMessage, 1)
	errCh := make(chan error, 1)
	go func() {
		result, err := client.request(context.Background(), "thread/start", map[string]any{"cwd": "/tmp/work"})
		resultCh <- result
		errCh <- err
	}()

	req := waitForJSONRPCLine(t, writer)
	if got := req["method"]; got != "thread/start" {
		t.Fatalf("request method = %v, want thread/start", got)
	}
	client.handleLine(`{"jsonrpc":"2.0","id":1,"result":{"threadId":"thread-1"}}`)

	if err := <-errCh; err != nil {
		t.Fatalf("request() error = %v", err)
	}
	var result struct {
		ThreadID string `json:"threadId"`
	}
	if err := json.Unmarshal(<-resultCh, &result); err != nil {
		t.Fatalf("unmarshal result: %v", err)
	}
	if result.ThreadID != "thread-1" {
		t.Fatalf("threadId = %q, want thread-1", result.ThreadID)
	}
}

func TestAppServerClientRequestHandlesJSONRPCError(t *testing.T) {
	writer := &lockedStringWriter{}
	var log bytes.Buffer
	client := newAppServerClient(writer, slog.New(diagnostics.NewServerLogHandler(&log, slog.LevelInfo, nil)))

	errCh := make(chan error, 1)
	go func() {
		_, err := client.request(context.Background(), "thread/resume", map[string]any{"threadId": "missing"})
		errCh <- err
	}()

	_ = waitForJSONRPCLine(t, writer)
	client.handleLine(`{"jsonrpc":"2.0","id":1,"error":{"code":-32000,"message":"thread not found, token=private-example","data":{"threadId":"missing"}}}`)

	err := <-errCh
	if err == nil {
		t.Fatal("request() error = nil, want JSON-RPC error")
	}
	for _, want := range []string{"thread/resume", "thread not found", "code=-32000", `"threadId":"missing"`} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("request() error = %q, want it to contain %q", err.Error(), want)
		}
	}
	for _, want := range []string{"level=ERROR", "codex app-server protocol error", "method=thread/resume", "request_id=1", "code=-32000", "thread not found", "[redacted]"} {
		if !strings.Contains(log.String(), want) {
			t.Fatalf("missing %q in log: %s", want, &log)
		}
	}
	if strings.Contains(log.String(), "private-example") || strings.Contains(log.String(), "missing") {
		t.Fatalf("log contains credentials or raw RPC data: %s", &log)
	}
}

func TestAppServerClientIgnoresUnknownResponseID(t *testing.T) {
	writer := &lockedStringWriter{}
	client := newAppServerClient(writer, nil)

	client.handleLine(`{"jsonrpc":"2.0","id":99,"result":{"ok":true}}`)

	if got := writer.String(); got != "" {
		t.Fatalf("writer = %q, want empty", got)
	}
	if got := appServerPendingLen(client); got != 0 {
		t.Fatalf("pending len = %d, want 0", got)
	}
}

func TestAppServerClientDispatchesServerRequest(t *testing.T) {
	writer := &lockedStringWriter{}
	client := newAppServerClient(writer, nil)
	client.onServerRequest = func(req appServerServerRequest) (any, error) {
		if got := req.Method; got != "item/commandExecution/requestApproval" {
			t.Fatalf("server request method = %q, want approval request", got)
		}
		var params struct {
			Command string `json:"command"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil {
			t.Fatalf("unmarshal params: %v", err)
		}
		if params.Command != "go test ./..." {
			t.Fatalf("command = %q, want go test ./...", params.Command)
		}
		return map[string]any{"decision": "accept"}, nil
	}

	client.handleLine(`{"jsonrpc":"2.0","id":7,"method":"item/commandExecution/requestApproval","params":{"command":"go test ./..."}}`)

	resp := waitForJSONRPCLine(t, writer)
	if got := resp["id"]; got != float64(7) {
		t.Fatalf("response id = %v, want 7", got)
	}
	result, ok := resp["result"].(map[string]any)
	if !ok {
		t.Fatalf("response result = %#v, want object", resp["result"])
	}
	if got := result["decision"]; got != "accept" {
		t.Fatalf("decision = %v, want accept", got)
	}
}

func TestAppServerClientServerRequestDoesNotBlockNotifications(t *testing.T) {
	writer := &lockedStringWriter{}
	client := newAppServerClient(writer, nil)
	release := make(chan struct{})
	started := make(chan struct{})
	notifications := make(chan appServerNotification, 1)
	client.onServerRequest = func(appServerServerRequest) (any, error) {
		close(started)
		<-release
		return map[string]any{"answers": map[string]any{}}, nil
	}
	client.onNotification = func(notification appServerNotification) {
		notifications <- notification
	}

	client.handleLine(`{"jsonrpc":"2.0","id":17,"method":"item/tool/requestUserInput","params":{"questions":[]}}`)
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("server request handler did not start")
	}
	client.handleLine(`{"jsonrpc":"2.0","method":"turn/interrupted","params":{"threadId":"thread-1"}}`)
	select {
	case notification := <-notifications:
		if notification.Method != "turn/interrupted" {
			t.Fatalf("notification method = %q, want turn/interrupted", notification.Method)
		}
	case <-time.After(time.Second):
		t.Fatal("notification was blocked by pending user-input request")
	}
	close(release)
	response := waitForJSONRPCLine(t, writer)
	if response["id"] != float64(17) {
		t.Fatalf("response id = %#v, want 17", response["id"])
	}
}

func TestAppServerClientRespondsErrorForUnhandledServerRequest(t *testing.T) {
	writer := &lockedStringWriter{}
	client := newAppServerClient(writer, nil)

	client.handleLine(`{"jsonrpc":"2.0","id":8,"method":"unknown/request"}`)

	resp := waitForJSONRPCLine(t, writer)
	errObj, ok := resp["error"].(map[string]any)
	if !ok {
		t.Fatalf("response error = %#v, want object", resp["error"])
	}
	if got := errObj["code"]; got != float64(appServerRPCMethodNotFound) {
		t.Fatalf("error code = %v, want -32601", got)
	}
}

func TestAppServerClientDispatchesNotification(t *testing.T) {
	writer := &lockedStringWriter{}
	client := newAppServerClient(writer, nil)
	gotCh := make(chan appServerNotification, 1)
	client.onNotification = func(notification appServerNotification) {
		gotCh <- notification
	}

	client.handleLine(`{"jsonrpc":"2.0","method":"turn/completed","params":{"threadId":"thread-1","status":"completed"}}`)

	select {
	case got := <-gotCh:
		if got.Method != "turn/completed" {
			t.Fatalf("notification method = %q, want turn/completed", got.Method)
		}
		if !strings.Contains(string(got.Params), `"threadId":"thread-1"`) {
			t.Fatalf("notification params = %s, want thread id", got.Params)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for notification")
	}
	if writer.String() != "" {
		t.Fatalf("writer = %q, want empty for notification", writer.String())
	}
}

func TestAppServerClientDispatchesLegacyRolloutRecords(t *testing.T) {
	writer := &lockedStringWriter{}
	client := newAppServerClient(writer, nil)
	gotCh := make(chan appServerNotification, 2)
	client.onNotification = func(notification appServerNotification) {
		gotCh <- notification
	}

	client.handleLine(`{"type":"event_msg","payload":{"type":"exec_command_begin","call_id":"call-1","command":"go test"}}`)
	client.handleLine(`{"type":"response_item","payload":{"type":"function_call","name":"exec_command","call_id":"call-2","arguments":"{\"cmd\":\"ls\"}"}}`)

	for _, want := range []string{"codex/event", "codex/response_item"} {
		select {
		case got := <-gotCh:
			if got.Method != want {
				t.Fatalf("notification method = %q, want %q", got.Method, want)
			}
			if len(got.Params) == 0 {
				t.Fatalf("notification params empty for %s", want)
			}
		case <-time.After(time.Second):
			t.Fatalf("timed out waiting for %s notification", want)
		}
	}
}

func TestAppServerClientIgnoresMalformedLine(t *testing.T) {
	writer := &lockedStringWriter{}
	client := newAppServerClient(writer, nil)
	called := false
	client.onNotification = func(appServerNotification) {
		called = true
	}

	client.handleLine(`{not-json`)

	if called {
		t.Fatal("notification handler called for malformed line")
	}
	if got := writer.String(); got != "" {
		t.Fatalf("writer = %q, want empty", got)
	}
}

func TestAppServerClientRequestContextCancellationCleansPending(t *testing.T) {
	writer := &lockedStringWriter{}
	client := newAppServerClient(writer, nil)
	ctx, cancel := context.WithCancel(context.Background())

	errCh := make(chan error, 1)
	go func() {
		_, err := client.request(ctx, "turn/start", map[string]any{"threadId": "thread-1"})
		errCh <- err
	}()

	_ = waitForJSONRPCLine(t, writer)
	cancel()

	err := <-errCh
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("request() error = %v, want context.Canceled", err)
	}
	if got := appServerPendingLen(client); got != 0 {
		t.Fatalf("pending len = %d, want 0", got)
	}
}

func TestAppServerClientCloseAllPending(t *testing.T) {
	writer := &lockedStringWriter{}
	client := newAppServerClient(writer, nil)

	errCh := make(chan error, 1)
	go func() {
		_, err := client.request(context.Background(), "turn/start", map[string]any{"threadId": "thread-1"})
		errCh <- err
	}()

	_ = waitForJSONRPCLine(t, writer)
	client.closeAllPending(errors.New("process exited"))

	err := <-errCh
	if err == nil || !strings.Contains(err.Error(), "process exited") {
		t.Fatalf("request() error = %v, want process exited", err)
	}
	if got := appServerPendingLen(client); got != 0 {
		t.Fatalf("pending len = %d, want 0", got)
	}
}

func TestAppServerClientCloseAllPendingDoesNotWaitForBlockedWrite(t *testing.T) {
	writer := newBlockingWriter()
	defer writer.unblock()
	client := newAppServerClient(writer, nil)

	errCh := make(chan error, 1)
	go func() {
		_, err := client.request(context.Background(), "turn/start", map[string]any{"threadId": "thread-1"})
		errCh <- err
	}()

	select {
	case <-writer.started:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for blocked app-server write")
	}

	closed := make(chan struct{})
	go func() {
		client.closeAllPending(errors.New("app-server stopping"))
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("closeAllPending waited for blocked app-server write")
	}

	writer.unblock()
	select {
	case err := <-errCh:
		if err == nil || !strings.Contains(err.Error(), "app-server stopping") {
			t.Fatalf("request() error = %v, want app-server stopping", err)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for request to observe app-server shutdown")
	}
}

func TestAppServerProbeSkipsBusyWriter(t *testing.T) {
	writer := newBlockingWriter()
	client := newAppServerClient(writer, nil)
	ordinary := make(chan struct{})
	go func() {
		defer close(ordinary)
		client.notify("initialized")
	}()
	defer func() {
		writer.unblock()
		<-ordinary
	}()
	<-writer.started
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := client.probe(ctx, "thread/read", nil)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "stdin is busy") {
			t.Fatalf("probe with a busy writer = %v", err)
		}
	case <-ctx.Done():
		t.Fatal("probe waited for the active writer")
	}
}

func TestAppServerProbeReleasesBlockedPipeOnCancel(t *testing.T) {
	stdin, reader := net.Pipe()
	defer stdin.Close()
	defer reader.Close()
	writer := &probePipe{Conn: stdin, started: make(chan struct{})}
	client := newAppServerClient(writer, nil)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := client.probe(ctx, "thread/read", nil)
		done <- err
	}()
	<-writer.started
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled probe returned %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("blocked probe held the writer after cancellation")
	}
	if err := reader.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	go client.notify("initialized")
	line, err := bufio.NewReader(reader).ReadString('\n')
	if err != nil || !strings.Contains(line, `"method":"initialized"`) {
		t.Fatalf("next RPC = %q, %v", line, err)
	}
}

func TestAppServerProbeSkipsNonPollableWriter(t *testing.T) {
	writer := &lockedStringWriter{}
	client := newAppServerClient(writer, nil)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, err := client.probe(ctx, "thread/read", nil); err == nil || writer.String() != "" {
		t.Fatalf("probe on non-pollable stdin: err=%v, data=%q", err, writer.String())
	}
	client.notify("initialized")
	if !strings.Contains(writer.String(), `"method":"initialized"`) {
		t.Fatal("ordinary notification was not written")
	}
}

func TestAppServerProbeFallsBackWhenDeadlineIsUnsupported(t *testing.T) {
	writer := &unsupportedDeadlineWriter{}
	client := newAppServerClient(writer, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if _, err := client.probe(ctx, "turn/steer", map[string]any{"expectedTurnId": "turn"}); err != nil {
		// The request waits for a response that this fake never sends; the write
		// itself is what matters, so a deadline error is the expected outcome.
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("probe on a deadline-less pipe: %v", err)
		}
	}
	if !strings.Contains(writer.String(), `"method":"turn/steer"`) {
		t.Fatalf("probe did not write the frame: %q", writer.String())
	}
}

type unsupportedDeadlineWriter struct {
	lockedStringWriter
}

func (*unsupportedDeadlineWriter) SetWriteDeadline(time.Time) error {
	return errors.New("file type does not support deadline")
}

type probePipe struct {
	net.Conn
	started chan struct{}
	once    sync.Once
}

func (p *probePipe) Write(data []byte) (int, error) {
	p.once.Do(func() { close(p.started) })
	return p.Conn.Write(data)
}

func TestAppServerClientRejectsRequestsAfterClose(t *testing.T) {
	writer := &lockedStringWriter{}
	client := newAppServerClient(writer, nil)
	client.closeAllPending(errors.New("app-server stopping"))

	_, err := client.request(context.Background(), "turn/start", map[string]any{"threadId": "thread-1"})
	if err == nil || !strings.Contains(err.Error(), "app-server stopping") {
		t.Fatalf("request() error = %v, want app-server stopping", err)
	}
	if got := writer.String(); got != "" {
		t.Fatalf("writer = %q, want no request after close", got)
	}
}

type lockedStringWriter struct {
	mu sync.Mutex
	b  strings.Builder
}

type blockingWriter struct {
	started     chan struct{}
	release     chan struct{}
	startedOnce sync.Once
	releaseOnce sync.Once
}

func newBlockingWriter() *blockingWriter {
	return &blockingWriter{
		started: make(chan struct{}),
		release: make(chan struct{}),
	}
}

func (w *blockingWriter) Write(p []byte) (int, error) {
	w.startedOnce.Do(func() { close(w.started) })
	<-w.release
	return len(p), nil
}

func (w *blockingWriter) unblock() {
	w.releaseOnce.Do(func() { close(w.release) })
}

func (w *lockedStringWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.Write(p)
}

func (w *lockedStringWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.String()
}

func waitForJSONRPCLine(t *testing.T, writer *lockedStringWriter) map[string]any {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		raw := strings.TrimSpace(writer.String())
		if raw == "" {
			time.Sleep(time.Millisecond)
			continue
		}
		line := strings.Split(raw, "\n")[0]
		var msg map[string]any
		if err := json.Unmarshal([]byte(line), &msg); err != nil {
			t.Fatalf("unmarshal json-rpc line %q: %v", line, err)
		}
		return msg
	}
	t.Fatal("timed out waiting for json-rpc line")
	return nil
}

func appServerPendingLen(client *appServerClient) int {
	client.mu.Lock()
	defer client.mu.Unlock()
	return len(client.pending)
}
