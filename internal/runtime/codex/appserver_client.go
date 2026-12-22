package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"time"

	"csgclaw/internal/diagnostics"
)

type appServerClient struct {
	stdin  io.Writer
	logger *slog.Logger

	writeMu sync.Mutex
	mu      sync.Mutex
	nextID  int64
	pending map[int64]*appServerPendingRequest
	closed  error

	onAbandonedThread func(string)
	onNotification    func(appServerNotification)
	onServerRequest   func(appServerServerRequest) (any, error)
}

type appServerPendingRequest struct {
	initialize *initializeTiming
	method     string
	ch         chan appServerRPCResult
}

type appServerRPCResult struct {
	result json.RawMessage
	err    error
}

const appServerProtocolErrorLog = "codex app-server protocol error"

func newAppServerClient(stdin io.Writer, logger *slog.Logger) *appServerClient {
	return &appServerClient{
		stdin:   stdin,
		logger:  logger,
		pending: make(map[int64]*appServerPendingRequest),
	}
}

func (c *appServerClient) request(ctx context.Context, method string, params any) (json.RawMessage, error) {
	return c.call(ctx, method, params, nil, false, nil)
}

func (c *appServerClient) startupRequest(ctx context.Context, method string, params map[string]any) (json.RawMessage, error) {
	return c.call(ctx, method, params, nil, true, nil)
}

// probe skips a busy or non-pollable stdin instead of delaying normal RPCs.
func (c *appServerClient) probe(ctx context.Context, method string, params any) (json.RawMessage, error) {
	if ctx == nil {
		return nil, fmt.Errorf("codex app-server probe requires a context")
	}
	return c.call(ctx, method, params, ctx, false, nil)
}

func (c *appServerClient) call(ctx context.Context, method string, params any, probeCtx context.Context, logTiming bool, initialize *initializeTiming) (_ json.RawMessage, err error) {
	if c == nil || c.stdin == nil {
		return nil, fmt.Errorf("codex app-server client is not configured")
	}
	method = strings.TrimSpace(method)
	if method == "" {
		return nil, fmt.Errorf("json-rpc method is required")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	c.mu.Lock()
	if c.closed != nil {
		err := c.closed
		c.mu.Unlock()
		return nil, fmt.Errorf("%s: %w", method, err)
	}
	c.nextID++
	id := c.nextID
	pending := &appServerPendingRequest{
		initialize: initialize,
		method:     method,
		ch:         make(chan appServerRPCResult, 1),
	}
	c.pending[id] = pending
	c.mu.Unlock()

	if logTiming {
		start := time.Now()
		fields, _ := params.(map[string]any)
		threadID, _ := fields["threadId"].(string)
		c.logInfo("Codex session RPC started", "method", method, "request_id", id, "thread_id", threadID)
		defer func() {
			c.logInfo("Codex session RPC finished", "method", method, "request_id", id, "thread_id", threadID,
				"success", err == nil, "duration_ms", time.Since(start).Milliseconds())
		}()
	}

	msg := map[string]any{
		"jsonrpc": appServerJSONRPCVersion,
		"id":      id,
		"method":  method,
	}
	if params != nil {
		msg["params"] = params
	}
	if method == "thread/start" || method == "thread/resume" {
		// Thread overrides include per-Agent headers and shell credentials.
		diagnostics.From(ctx).Capture("runtime.rpc_request", map[string]any{"id": id, "method": method})
	} else {
		diagnostics.From(ctx).Capture("runtime.rpc_request", msg)
	}
	afterWrite := func() {
		if initialize != nil {
			initialize.sent = time.Now()
		}
		if method == "turn/start" {
			diagnostics.From(ctx).RuntimeStart()
		}
	}
	// A probe owns its own bounded write path (one pipe write, at most 512
	// bytes). Everything else goes through the ordinary path, which is bounded by
	// the request deadline so a stalled app-server cannot pin the shared write
	// mutex while a long frame is in flight.
	var writeErr error
	if probeCtx != nil {
		writeErr = c.writeProbeLine(probeCtx, msg, afterWrite)
	} else {
		writeErr = c.writeRequestLine(ctx, msg, afterWrite)
	}
	if writeErr != nil {
		c.removePending(id)
		return nil, fmt.Errorf("write %s: %w", method, writeErr)
	}

	select {
	case result := <-pending.ch:
		diagnostics.From(ctx).Capture("runtime.rpc_response", map[string]any{"id": id, "method": method, "result": result.result})
		if result.err != nil {
			return nil, fmt.Errorf("%s: %w", method, result.err)
		}
		return result.result, nil
	case <-ctx.Done():
		if c.onAbandonedThread != nil && (method == "thread/start" || method == "thread/resume") {
			go c.discardThreadResponse(id, pending)
		} else {
			c.removePending(id)
		}
		return nil, ctx.Err()
	}
}

// Let Stop cancel a blocked preparation immediately. Only the cleanup needs
// the server's eventual ID, and it must not keep a dead transport alive.
func (c *appServerClient) discardThreadResponse(id int64, pending *appServerPendingRequest) {
	timer := time.NewTimer(appServerTurnInterruptTimeout)
	defer timer.Stop()
	select {
	case result := <-pending.ch:
		if result.err == nil {
			if thread, err := appServerThreadIDFromResult(result.result); err == nil {
				c.onAbandonedThread(thread)
			}
		}
	case <-timer.C:
		c.removePending(id)
	}
}

// notify sends a JSON-RPC notification (no id, no response expected) to the
// codex app-server. Used for the "initialized" notification that completes
// the app-server handshake.
// appServerControlWriteTimeout bounds the frames that carry no caller deadline:
// the initialized notification and the two JSON-RPC responses to server
// requests. Without a bound, an app-server that stops reading keeps one write
// goroutine holding writeMu forever, so every later RPC times out behind it while
// the session stays half alive with stdin still open. Five seconds is far longer
// than a small control frame needs and short enough that a wedged session is torn
// down instead of poisoning the next turn.
//
// It is a variable only so tests can shorten it.
var appServerControlWriteTimeout = 5 * time.Second

func (c *appServerClient) notify(method string) error {
	if c == nil || c.stdin == nil {
		return fmt.Errorf("codex app-server client is not configured")
	}
	method = strings.TrimSpace(method)
	if method == "" {
		return fmt.Errorf("empty notification method")
	}
	msg := map[string]any{
		"jsonrpc": appServerJSONRPCVersion,
		"method":  method,
	}
	// Control frames are bounded too: a stalled app-server must not pin the shared
	// write path indefinitely, and a timeout tears the session down instead of
	// leaving it alive with a frame that may be half written.
	return c.writeControlLine(msg)
}
func (c *appServerClient) handleLine(line string) {
	line = strings.TrimSpace(line)
	if line == "" {
		return
	}
	var msg appServerWireMessage
	if err := json.Unmarshal([]byte(line), &msg); err != nil {
		c.logDebug("ignore malformed codex app-server json-rpc line", "error", err)
		return
	}
	c.handleMessage(msg)
}

func (c *appServerClient) handleMessage(msg appServerWireMessage) {
	if c.handleLegacyRolloutMessage(msg) {
		return
	}
	hasID := len(msg.ID) > 0
	hasResult := len(msg.Result) > 0
	hasError := len(msg.Error) > 0
	method := strings.TrimSpace(msg.Method)
	switch {
	case hasID && (hasResult || hasError):
		c.handleResponse(msg)
	case hasID && method != "":
		c.handleServerRequest(msg)
	case !hasID && method != "":
		c.handleNotification(msg)
	default:
		c.logDebug("ignore unrecognized codex app-server json-rpc message")
	}
}

func (c *appServerClient) handleLegacyRolloutMessage(msg appServerWireMessage) bool {
	msgType := strings.TrimSpace(msg.Type)
	if msgType == "" || len(msg.Payload) == 0 {
		return false
	}
	handler := c.onNotification
	if handler == nil {
		return true
	}
	switch msgType {
	case "event_msg":
		handler(appServerNotification{
			Method: "codex/event",
			Params: cloneRawMessage(msg.Payload),
		})
		return true
	case "response_item":
		handler(appServerNotification{
			Method: "codex/response_item",
			Params: cloneRawMessage(msg.Payload),
		})
		return true
	default:
		return false
	}
}

func (c *appServerClient) handleResponse(msg appServerWireMessage) {
	id, err := decodeAppServerNumericID(msg.ID)
	if err != nil {
		c.logDebug("ignore codex app-server response with invalid id", "error", err)
		return
	}
	pending := c.removePending(id)
	if pending != nil && pending.initialize != nil {
		pending.initialize.reply = time.Now()
	}
	result := appServerRPCResult{result: msg.Result}
	if len(msg.Error) > 0 {
		method := ""
		if pending != nil {
			method = pending.method
		}
		var rpcErr appServerRPCError
		if err := json.Unmarshal(msg.Error, &rpcErr); err != nil {
			result.err = fmt.Errorf("decode JSON-RPC error: %w", err)
			c.logError(appServerProtocolErrorLog, "method", method, "request_id", id, "error", result.err)
		} else {
			result.err = rpcErr
			c.logError(appServerProtocolErrorLog, "method", method, "request_id", id, "code", rpcErr.Code, "error", rpcErr.Message)
		}
	}
	if pending == nil {
		c.logDebug("ignore codex app-server response with unknown id", "id", id)
		return
	}
	pending.ch <- result
}

func (c *appServerClient) handleServerRequest(msg appServerWireMessage) {
	req := appServerServerRequest{
		ID:     cloneRawMessage(msg.ID),
		Method: strings.TrimSpace(msg.Method),
		Params: cloneRawMessage(msg.Params),
	}
	go c.dispatchServerRequest(req)
}

func (c *appServerClient) dispatchServerRequest(req appServerServerRequest) {
	handler := c.onServerRequest
	if handler == nil {
		_ = c.respondError(req.ID, appServerRPCMethodNotFound, fmt.Sprintf("unhandled server request: %s", req.Method))
		return
	}
	result, err := handler(req)
	if err != nil {
		_ = c.respondError(req.ID, appServerRPCInternalError, err.Error())
		return
	}
	if err := c.respond(req.ID, result); err != nil {
		c.logDebug("write codex app-server server-request response failed", "method", req.Method, "error", err)
	}
}

func (c *appServerClient) handleNotification(msg appServerWireMessage) {
	handler := c.onNotification
	if handler == nil {
		return
	}
	handler(appServerNotification{
		ReceivedAt: time.Now(),
		Method:     strings.TrimSpace(msg.Method),
		Params:     cloneRawMessage(msg.Params),
	})
}

func (c *appServerClient) respond(id json.RawMessage, result any) error {
	if len(id) == 0 {
		return fmt.Errorf("json-rpc response id is required")
	}
	msg := struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Result  any             `json:"result"`
	}{
		JSONRPC: appServerJSONRPCVersion,
		ID:      id,
		Result:  result,
	}
	return c.writeControlLine(msg)
}

func (c *appServerClient) respondError(id json.RawMessage, code int, message string) error {
	if len(id) == 0 {
		return fmt.Errorf("json-rpc response id is required")
	}
	msg := struct {
		JSONRPC string            `json:"jsonrpc"`
		ID      json.RawMessage   `json:"id"`
		Error   appServerRPCError `json:"error"`
	}{
		JSONRPC: appServerJSONRPCVersion,
		ID:      id,
		Error: appServerRPCError{
			Code:    code,
			Message: message,
		},
	}
	return c.writeControlLine(msg)
}

// writeRequestLine writes an ordinary JSON-RPC frame under the shared write
// mutex. Both the mutex and the stdin write are bounded by ctx: user guidance
// can be kilobytes, and a stalled app-server must not hold the write path (and
// with it every other RPC) past the caller's deadline. A write that stops
// halfway is reported as a broken stream instead of letting the next frame
// append after half a message.
func (c *appServerClient) writeRequestLine(ctx context.Context, msg any, beforeWrite ...func()) error {
	if c == nil || c.stdin == nil {
		return fmt.Errorf("codex app-server client is not configured")
	}
	data, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if err := c.lockWrite(ctx); err != nil {
		return err
	}
	defer c.writeMu.Unlock()
	c.mu.Lock()
	closed := c.closed
	c.mu.Unlock()
	if closed != nil {
		return closed
	}
	for _, fn := range beforeWrite {
		fn()
	}
	return c.writeFrame(ctx, data)
}

// lockWrite takes the shared write mutex without ignoring ctx. The mutex is a
// plain sync.Mutex, so a deadline-aware wait is a short poll: writes are
// milliseconds apart, and polling only matters while another frame is stuck.
func (c *appServerClient) lockWrite(ctx context.Context) error {
	if ctx == nil {
		c.writeMu.Lock()
		return nil
	}
	if c.writeMu.TryLock() {
		return nil
	}
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			if c.writeMu.TryLock() {
				return nil
			}
		}
	}
}

// writeFrame writes one complete frame and verifies that all of it reached the
// stream. Only a partial frame corrupts the pipe: a write that moved zero bytes
// — a deadline that fired before the pipe accepted anything — leaves the stream
// usable, so that error goes back to this caller instead of failing every
// pending RPC on the connection.
func (c *appServerClient) writeFrame(ctx context.Context, data []byte) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	writer, pollable := c.stdin.(interface{ SetWriteDeadline(time.Time) error })
	deadline, hasDeadline := time.Time{}, false
	if ctx != nil {
		deadline, hasDeadline = ctx.Deadline()
	}
	if !hasDeadline {
		// Every frame this client writes carries a deadline: requests from their
		// caller, probes from the probe context, and control frames from
		// appServerControlWriteTimeout. A deadline-less context is a programming
		// error in a new caller, so it keeps the old blocking behaviour instead of
		// silently inventing a bound.
		return c.writeFrameOnce(data)
	}
	if !pollable {
		return c.writeFrameWithoutDeadline(ctx, data)
	}
	if err := writer.SetWriteDeadline(deadline); err != nil {
		// Windows anonymous pipes expose the setter and reject it. Falling back to
		// an unbounded write would pin this shared write path — and every RPC queued
		// behind it — for as long as the app-server stays stalled, long after the
		// caller's deadline. Bound the write by the context instead of the pipe.
		return c.writeFrameWithoutDeadline(ctx, data)
	}
	canceled := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		_ = writer.SetWriteDeadline(time.Now())
		close(canceled)
	})
	err := c.writeFrameOnce(data)
	if !stop() {
		<-canceled
	}
	_ = writer.SetWriteDeadline(time.Time{})
	if err != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

// writeFrameOnce performs the write and classifies the outcome. A short write
// means the frame is now split across the pipe, so the stream cannot carry
// another message. A write that moved nothing left the pipe clean and is
// reported to this caller only.
func (c *appServerClient) writeFrameOnce(data []byte) error {
	n, err := c.stdin.Write(data)
	switch {
	case err != nil && n > 0:
		return c.failStream(err)
	case err != nil:
		return err
	case n < len(data):
		return c.failStream(io.ErrShortWrite)
	default:
		return nil
	}
}

// The caller holds writeMu. On Windows, the reader can receive a whole
// frame before the writer returns. A canceled turn should not tear down the
// other agents' transport if that write completes. Never extend a deadline.
func (c *appServerClient) writeFrameWithoutDeadline(ctx context.Context, data []byte) error {
	done := make(chan error, 1)
	go func() { done <- c.writeFrameOnce(data) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
	}

	// First prefer a completed write even if Done and the result raced.
	select {
	case err := <-done:
		return err
	default:
	}
	if deadline, ok := ctx.Deadline(); ok && ctx.Err() == context.Canceled {
		const cancelWriteGrace = 100 * time.Millisecond
		if wait := min(cancelWriteGrace, time.Until(deadline)); wait > 0 {
			timer := time.NewTimer(wait)
			defer timer.Stop()
			select {
			case err := <-done:
				return err
			case <-timer.C:
			}
		}
	}
	// The pipe may contain a partial frame. Closing it also releases the writer.
	return c.failStream(ctx.Err())
}

// closeStdin releases a writer blocked on a pipe we had to abandon. The session is
// unusable after this point either way, because the abandoned frame may have been
// written in part.
func (c *appServerClient) closeStdin() {
	if closer, ok := c.stdin.(io.Closer); ok {
		_ = closer.Close()
	}
}

func (c *appServerClient) failStream(err error) error {
	c.closeAllPending(fmt.Errorf("codex app-server stdin write failed: %w", err))
	// A partial frame leaves the stream unusable, and on a deadline-capable pipe
	// the process itself is still alive. Closing stdin is what makes the
	// app-server see EOF and exit, so the manager detaches the session instead of
	// handing every later turn to a client that has already failed.
	c.closeStdin()
	return err
}

// writeControlLine writes a frame that has no caller deadline under the shared
// write mutex, with a bound. The bound is what turns "the app-server stopped
// reading" into a failed session instead of a write that never returns. A partial
// frame or a short write already fails the stream; a timeout that moved no bytes
// is failed here too, because this frame has no caller to hand the error to, so
// the manager detaches the session rather than reusing it.
func (c *appServerClient) writeControlLine(msg any, beforeWrite ...func()) error {
	ctx, cancel := context.WithTimeout(context.Background(), appServerControlWriteTimeout)
	defer cancel()
	if err := c.writeRequestLine(ctx, msg, beforeWrite...); err != nil {
		// A control frame that timed out with nothing written leaves the server's
		// request unanswered, and the dispatcher ignores the error, so nothing else
		// closes this session. Tear the transport down here or the app-server stays
		// wedged with an open stdin that never answers again.
		return c.failStream(err)
	}
	return nil
}

// writeProbeLine writes one probe frame while it holds the write mutex without
// waiting: a probe must never sit behind an ordinary write, because a notice is
// only useful if it lands now.
func (c *appServerClient) writeProbeLine(ctx context.Context, msg any, beforeWrite ...func()) error {
	if c == nil || c.stdin == nil {
		return fmt.Errorf("codex app-server client is not configured")
	}
	if ctx == nil {
		return fmt.Errorf("codex app-server probe requires a context")
	}
	data, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if !c.writeMu.TryLock() {
		return fmt.Errorf("codex app-server stdin is busy")
	}
	defer c.writeMu.Unlock()
	c.mu.Lock()
	closed := c.closed
	c.mu.Unlock()
	if closed != nil {
		return closed
	}
	for _, fn := range beforeWrite {
		fn()
	}
	return c.writeProbe(ctx, data)
}

// A probe must fit in one atomic POSIX pipe write (minimum PIPE_BUF = 512). On a
// pipe that can carry a write deadline that is enough to guarantee a timeout
// leaves no partial JSON frame behind; a pipe that cannot carry one gives no such
// guarantee, and the fallback below says what it does instead.
func (c *appServerClient) writeProbe(ctx context.Context, data []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	writer, ok := c.stdin.(interface{ SetWriteDeadline(time.Time) error })
	if !ok || len(data) > 512 {
		return fmt.Errorf("codex app-server stdin cannot safely write probe")
	}
	deadline, ok := ctx.Deadline()
	if !ok {
		return fmt.Errorf("codex app-server probe requires a deadline")
	}
	if err := writer.SetWriteDeadline(deadline); err != nil {
		// Windows anonymous pipes expose SetWriteDeadline and then reject it. A frame
		// this small is written atomically on a POSIX pipe, but nothing keeps the pipe
		// from being full: a raw write here would block while the probe holds writeMu,
		// so an unread notice would stall the turn loop and the guidance behind it long
		// after the caller's deadline.
		//
		// This branch writes anyway, on the bounded path: one goroutine, the caller's
		// context as the only bound, and the session closed if it fires. Skipping the
		// write would be safer for the session but would drop every notice this platform
		// can send, which is the whole reason the fallback exists. A writer that does not
		// expose the method at all is the other case above and still skips: there is
		// nothing to interrupt there, and no evidence the frame lands in one piece.
		return c.writeFrameWithoutDeadline(ctx, data)
	}
	canceled := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		_ = writer.SetWriteDeadline(time.Now())
		close(canceled)
	})
	_, err := c.stdin.Write(data)
	if !stop() {
		<-canceled
	}
	_ = writer.SetWriteDeadline(time.Time{})
	if err != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

func (c *appServerClient) closeAllPending(err error) {
	if err == nil {
		err = fmt.Errorf("codex app-server client closed")
	}
	c.mu.Lock()
	if c.closed == nil {
		c.closed = err
	}
	err = c.closed
	pending := c.pending
	c.pending = make(map[int64]*appServerPendingRequest)
	c.mu.Unlock()
	for _, req := range pending {
		req.ch <- appServerRPCResult{err: err}
	}
}

// openForTurns reports whether the transport can still carry a request. A client
// that has been closed cannot serve another turn even while its process is still
// exiting, so "the process is alive" is not enough to reuse a session.
func (c *appServerClient) openForTurns() bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closed == nil
}

func (c *appServerClient) removePending(id int64) *appServerPendingRequest {
	c.mu.Lock()
	defer c.mu.Unlock()
	pending := c.pending[id]
	delete(c.pending, id)
	return pending
}

func (c *appServerClient) logDebug(msg string, args ...any) {
	if c != nil && c.logger != nil {
		c.logger.Debug(msg, args...)
	}
}

func (c *appServerClient) logInfo(msg string, args ...any) {
	if c != nil && c.logger != nil {
		c.logger.Info(msg, args...)
	}
}

func (c *appServerClient) logError(msg string, args ...any) {
	if c != nil && c.logger != nil {
		c.logger.Error(msg, args...)
	}
}

func decodeAppServerNumericID(raw json.RawMessage) (int64, error) {
	var id int64
	if err := json.Unmarshal(raw, &id); err == nil {
		return id, nil
	}
	var floatID float64
	if err := json.Unmarshal(raw, &floatID); err != nil {
		return 0, err
	}
	if floatID != float64(int64(floatID)) {
		return 0, fmt.Errorf("non-integer id %s", string(raw))
	}
	return int64(floatID), nil
}

func cloneRawMessage(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return nil
	}
	out := make([]byte, len(raw))
	copy(out, raw)
	return out
}

func (c *appServerClient) logDebugContext(ctx context.Context, msg string, args ...any) {
	if c != nil && c.logger != nil {
		c.logger.DebugContext(ctx, msg, args...)
	}
}
func (c *appServerClient) logInfoContext(ctx context.Context, msg string, args ...any) {
	if c != nil && c.logger != nil {
		c.logger.InfoContext(ctx, msg, args...)
	}
}
