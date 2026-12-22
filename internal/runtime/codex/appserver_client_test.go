package codex

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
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

type closeRecorder struct {
	net.Conn
	closed atomic.Bool
}

func (c *closeRecorder) Close() error {
	c.closed.Store(true)
	return c.Conn.Close()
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

// A user-authored guidance frame can be kilobytes. If the app-server stops
// reading stdin, the ordinary request path must give up at the caller's
// deadline instead of pinning the shared write mutex for every other RPC.
func TestAppServerRequestWriteIsBoundedByTheRequestDeadline(t *testing.T) {
	stdin, remote := net.Pipe()
	defer stdin.Close()
	defer remote.Close()
	client := newAppServerClient(stdin, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := client.request(ctx, "turn/steer", map[string]any{"input": strings.Repeat("x", 4096)})
	if err == nil {
		t.Fatal("request to a stalled app-server reported success")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("request stayed blocked for %v", elapsed)
	}
}

type shortWriter struct {
	calls int
}

func (w *shortWriter) Write(p []byte) (int, error) {
	w.calls++
	if w.calls == 1 {
		return len(p) / 2, nil
	}
	return len(p), nil
}

// Half a frame on the pipe shifts every later message, so the client has to
// report the short write and refuse further RPCs.
func TestAppServerShortWriteFailsTheStream(t *testing.T) {
	client := newAppServerClient(&shortWriter{}, nil)
	if err := client.notify("initialized"); !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("notify error = %v, want io.ErrShortWrite", err)
	}
	if _, err := client.request(context.Background(), "turn/steer", nil); err == nil {
		t.Fatal("client accepted a request after a partial frame")
	}
}

type closingShortWriter struct {
	shortWriter
	closed bool
}

func (w *closingShortWriter) Close() error {
	w.closed = true
	return nil
}

// The process on the other end only exits when it sees EOF. A partial frame on a
// deadline-capable pipe therefore has to close stdin as well: otherwise the
// session keeps failing every later turn until someone restarts the agent.
func TestAppServerShortWriteClosesStdin(t *testing.T) {
	writer := &closingShortWriter{}
	client := newAppServerClient(writer, nil)
	if err := client.notify("initialized"); !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("notify error = %v, want io.ErrShortWrite", err)
	}
	if !writer.closed {
		t.Fatal("stdin stayed open after a partial frame")
	}
}

// A control frame carries no caller deadline, but it must still give up. Without
// a bound, a stalled app-server keeps one goroutine holding writeMu for the life
// of the process: every later RPC times out behind it and stdin stays open, so
// the manager never detaches a session that is already dead.
func TestAppServerControlWriteIsBounded(t *testing.T) {
	previous := appServerControlWriteTimeout
	appServerControlWriteTimeout = 20 * time.Millisecond
	defer func() { appServerControlWriteTimeout = previous }()

	writer := newBlockingWriter()
	client := newAppServerClient(writer, nil)
	errCh := make(chan error, 1)
	go func() { errCh <- client.notify("initialized") }()
	<-writer.started
	select {
	case err := <-errCh:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("notify error = %v, want context.DeadlineExceeded", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("control write outlived its bound")
	}
	close(writer.release)
	// The bound already closed the session, so the next control frame fails
	// immediately instead of queueing behind the same stall.
	if err := client.notify("initialized"); err == nil {
		t.Fatal("session still accepts control frames after the bound fired")
	}
}

// A pollable pipe (StdinPipe on macOS and Linux, net.Pipe here) reports a
// deadline that fired before a single byte moved, so the ordinary write path
// hands the error back to its caller instead of failing the stream. A control
// frame has no caller watching that error — dispatchServerRequest drops it — so
// the bound itself has to close the session, or the app-server waits forever for
// an answer that was never written.
func TestAppServerControlWriteTimeoutClosesStdinOnAPollablePipe(t *testing.T) {
	previous := appServerControlWriteTimeout
	appServerControlWriteTimeout = 20 * time.Millisecond
	defer func() { appServerControlWriteTimeout = previous }()

	server, pipe := net.Pipe()
	defer server.Close()
	recorder := &closeRecorder{Conn: pipe}
	client := newAppServerClient(recorder, nil)

	if err := client.notify("initialized"); err == nil {
		t.Fatal("control write outlived the pipe deadline")
	}
	if !recorder.closed.Load() {
		t.Fatal("timed-out control write left stdin open")
	}
	if client.openForTurns() {
		t.Fatal("timed-out control write left the transport open")
	}
}

// A write that moved zero bytes left the pipe clean. A guidance frame whose
// deadline fires before the pipe accepts anything must fail only its own call:
// failing the stream there would take down every RPC on the session.
type deadlineThenOKWriter struct {
	calls int
}

func (w *deadlineThenOKWriter) Write(p []byte) (int, error) {
	w.calls++
	if w.calls == 1 {
		return 0, context.DeadlineExceeded
	}
	return len(p), nil
}

func (w *deadlineThenOKWriter) SetWriteDeadline(time.Time) error { return nil }

func TestAppServerRequestWriteTimeoutKeepsTheStreamAlive(t *testing.T) {
	writer := &deadlineThenOKWriter{}
	client := newAppServerClient(writer, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	if _, err := client.request(ctx, "turn/steer", map[string]any{"input": "x"}); err == nil {
		t.Fatal("stalled write reported success")
	}
	if err := client.notify("initialized"); err != nil {
		t.Fatalf("a zero-byte write failed the stream: %v", err)
	}
}

// Windows anonymous pipes accept SetWriteDeadline and then reject it. The write
// must stay bounded by the caller's context anyway: an unbounded write here holds
// the shared write mutex and every RPC queued behind it for as long as the
// app-server stays stalled.
type stalledDeadlineRejectingPipe struct {
	started   chan struct{}
	closed    chan struct{}
	startOnce sync.Once
	closeOnce sync.Once
}

func newStalledDeadlineRejectingPipe() *stalledDeadlineRejectingPipe {
	return &stalledDeadlineRejectingPipe{
		started: make(chan struct{}),
		closed:  make(chan struct{}),
	}
}

func (p *stalledDeadlineRejectingPipe) Write(data []byte) (int, error) {
	p.startOnce.Do(func() { close(p.started) })
	<-p.closed
	return 0, errors.New("write on closed pipe")
}

func (p *stalledDeadlineRejectingPipe) SetWriteDeadline(time.Time) error {
	return errors.New("file type does not support deadline")
}

func (p *stalledDeadlineRejectingPipe) Close() error {
	p.closeOnce.Do(func() { close(p.closed) })
	return nil
}

func TestAppServerWriteWithoutDeadlineSupportIsBoundedByTheContext(t *testing.T) {
	pipe := newStalledDeadlineRejectingPipe()
	client := newAppServerClient(pipe, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()

	started := time.Now()
	_, err := client.request(ctx, "turn/steer", map[string]any{"input": "x"})
	if err == nil {
		t.Fatal("a stalled write reported success")
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("the write was not bounded by the context: %s", elapsed)
	}
	select {
	case <-pipe.started:
	case <-time.After(time.Second):
		t.Fatal("the write never reached the pipe")
	}
	// The abandoned frame may have been written in part, so the session must not
	// carry another message.
	if notifyErr := client.notify("initialized"); notifyErr == nil {
		t.Fatal("client accepted a notification after abandoning a frame")
	}
	// And the blocked write has to be released rather than leak a goroutine.
	select {
	case <-pipe.closed:
	case <-time.After(time.Second):
		t.Fatal("the stalled write was never released")
	}
}

// One stalled write is bounded; several at once are the case that leaks. Every
// abandoned writer has to be released by the session close, otherwise a turn
// loop that keeps steering piles up one wedged goroutine per attempt. The
// single-call test above cannot show that, because it never holds more than one
// write at a time.
func TestAppServerConcurrentStalledWritesDoNotLeakGoroutines(t *testing.T) {
	before := runtime.NumGoroutine()
	for round := 0; round < 20; round++ {
		pipe := newStalledDeadlineRejectingPipe()
		client := newAppServerClient(pipe, nil)
		var wg sync.WaitGroup
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
				defer cancel()
				_, _ = client.request(ctx, "turn/steer", map[string]any{"input": "x"})
			}()
		}
		done := make(chan struct{})
		go func() { wg.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatalf("round %d deadlocked with %d goroutines", round, runtime.NumGoroutine())
		}
	}
	// The abandoned writers need a moment to observe the closed pipe.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if runtime.NumGoroutine() <= before+4 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("goroutines leaked: before=%d now=%d", before, runtime.NumGoroutine())
}

// The probe takes the same branch as a request when the pipe rejects the
// deadline: without the shared bounded write it falls back to a raw write while
// holding writeMu, so an unread notice stalls the turn loop past the caller's
// deadline. The existing probe test only covers the writer that supports a
// deadline.
func TestAppServerProbeWithoutDeadlineSupportIsBoundedByTheContext(t *testing.T) {
	pipe := newStalledDeadlineRejectingPipe()
	client := newAppServerClient(pipe, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()

	started := time.Now()
	if _, err := client.probe(ctx, "thread/read", map[string]any{"threadId": "thread-1"}); err == nil {
		t.Fatal("a stalled probe reported success")
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("the probe write was not bounded by the context: %s", elapsed)
	}
	select {
	case <-pipe.started:
	case <-time.After(time.Second):
		t.Fatal("the probe never reached the pipe")
	}
	// The abandoned frame may have been written in part, so the session must not
	// carry another message.
	if notifyErr := client.notify("initialized"); notifyErr == nil {
		t.Fatal("client accepted a notification after abandoning a probe frame")
	}
	// And the blocked write has to be released rather than stay wedged for the
	// life of the process.
	select {
	case <-pipe.closed:
	case <-time.After(time.Second):
		t.Fatal("the stalled probe write was never released")
	}
}

func TestSharedCallerCanceledDuringSuccessfulWrite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		writer := newBlockingWriter()
		client := newAppServerClient(writer, nil)
		thread := make(chan string, 1)
		client.onAbandonedThread = func(id string) { thread <- id }
		parent, stop := context.WithTimeout(t.Context(), time.Minute)
		defer stop()
		ctx, cancel := context.WithCancel(parent)
		result := make(chan error, 1)
		go func() { _, err := client.startupRequest(ctx, "thread/start", nil); result <- err }()
		<-writer.started
		// The peer has received the frame. Cancellation wins the race with the
		// pipe returning to Go, before the reply reaches the read loop.
		cancel()
		synctest.Wait()
		writer.unblock()
		if err := <-result; !errors.Is(err, context.Canceled) {
			t.Fatalf("start: %v", err)
		}
		if !client.openForTurns() {
			t.Fatal("one canceled caller closed the shared transport")
		}
		client.handleResponse(appServerWireMessage{ID: json.RawMessage("1"), Result: json.RawMessage(`{"thread":{"id":"late"}}`)})
		synctest.Wait()
		select {
		case id := <-thread:
			if id != "late" {
				t.Fatal("wrong thread")
			}
		default:
			t.Fatal("no cleanup for the late reply")
		}
		if err := client.notify("initialized"); err != nil {
			t.Fatal(err)
		}
	})
}

func TestCanceledStalledWriteStillClosesByDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pipe := newStalledDeadlineRejectingPipe()
		client := newAppServerClient(pipe, nil)
		const limit = 15 * time.Millisecond
		ctx, cancel := context.WithTimeout(t.Context(), limit)
		started := time.Now()
		done := make(chan error, 1)
		go func() { done <- client.writeFrameWithoutDeadline(ctx, []byte("frame")) }()
		<-pipe.started
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		if time.Since(started) > limit || client.openForTurns() {
			t.Fatal("stalled pipe survived cancellation or exceeded its deadline")
		}
		select {
		case <-pipe.closed:
		default:
			t.Fatal("writer still blocked")
		}
	})
}
