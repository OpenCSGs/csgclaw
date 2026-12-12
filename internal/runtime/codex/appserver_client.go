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

	onNotification  func(appServerNotification)
	onServerRequest func(appServerServerRequest) (any, error)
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
	diagnostics.From(ctx).Capture("runtime.rpc_request", msg)
	if err := c.writeJSONLine(probeCtx, msg, func() {
		if initialize != nil {
			initialize.sent = time.Now()
		}
		if method == "turn/start" {
			diagnostics.From(ctx).RuntimeStart()
		}
	}); err != nil {
		c.removePending(id)
		return nil, fmt.Errorf("write %s: %w", method, err)
	}

	select {
	case result := <-pending.ch:
		diagnostics.From(ctx).Capture("runtime.rpc_response", map[string]any{"id": id, "method": method, "result": result.result})
		if result.err != nil {
			return nil, fmt.Errorf("%s: %w", method, result.err)
		}
		return result.result, nil
	case <-ctx.Done():
		c.removePending(id)
		return nil, ctx.Err()
	}
}

// notify sends a JSON-RPC notification (no id, no response expected) to the
// codex app-server. Used for the "initialized" notification that completes
// the app-server handshake.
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
	return c.writeJSONLine(nil, msg)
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
	return c.writeJSONLine(nil, msg)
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
	return c.writeJSONLine(nil, msg)
}

func (c *appServerClient) writeJSONLine(probeCtx context.Context, msg any, beforeWrite ...func()) error {
	if c == nil || c.stdin == nil {
		return fmt.Errorf("codex app-server client is not configured")
	}
	data, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if probeCtx != nil {
		if !c.writeMu.TryLock() {
			return fmt.Errorf("codex app-server stdin is busy")
		}
	} else {
		c.writeMu.Lock()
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
	if probeCtx != nil {
		return c.writeProbe(probeCtx, data)
	}
	_, err = c.stdin.Write(data)
	return err
}

// A probe must fit in one atomic POSIX pipe write (minimum PIPE_BUF = 512).
// A timeout can then leave no partial JSON frame for the next RPC.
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
		// Windows anonymous pipes expose SetWriteDeadline but reject it. The
		// probe holds writeMu, and a frame this small fits the pipe buffer, so
		// fall back to the ordinary atomic write instead of dropping guidance.
		_, writeErr := c.stdin.Write(data)
		return writeErr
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
