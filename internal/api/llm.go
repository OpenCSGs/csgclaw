package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"csgclaw/internal/diagnostics"
	"csgclaw/internal/modelusage"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"csgclaw/internal/llm"
)

// Multimodal turns carry inline images and accumulated tool output. Keep a
// memory bound, but reject excess bytes explicitly instead of parsing a prefix.
const maxLLMRequestBodyBytes = 128 << 20

func readLLMRequestBody(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	id := rand.Text()
	w.Header().Set("X-CSGClaw-Request-ID", id)
	*r = *r.WithContext(diagnostics.WithIngressID(r.Context(), id))
	observed := int64(0)
	var readFailure error
	readComplete := false
	evidence := func(status int, code string, body []byte) {
		fields := map[string]any{"request_id": id, "operation": r.URL.Path, "content_length": r.ContentLength, "observed_bytes": observed, "limit_bytes": maxLLMRequestBodyBytes, "http_status": status, "result": code, "body_read_complete": readComplete, "retained_bytes": len(body)}
		if body != nil {
			digest := sha256.Sum256(body)
			fields["body_sha256"] = hex.EncodeToString(digest[:])
			fields["body_sha256_complete"] = readComplete
		}
		if code == "invalid_json" {
			var parsed any
			if err := json.Unmarshal(body, &parsed); err != nil {
				var syntax *json.SyntaxError
				if errors.As(err, &syntax) {
					fields["parse_offset"] = syntax.Offset
				}
			}
		}
		diagnostics.Capture(r.Context(), "llm.ingress", fields)
		if status >= 400 {
			failure := readFailure
			if failure == nil {
				failure = errors.New(code)
			}
			diagnostics.ReportFailure(r.Context(), "llm.ingress", failure, fields)
		}
	}
	tooLarge := func(body []byte) {
		err := llm.RequestTooLargeError(r.Context())
		err.Message = fmt.Sprintf("LLM request body exceeds the %d MiB limit. %s", maxLLMRequestBodyBytes>>20, err.Message)
		evidence(err.Status, err.Code, body)
		writeLLMError(w, err)
	}
	if r.ContentLength > maxLLMRequestBodyBytes {
		tooLarge(nil)
		return nil, false
	}
	counted := &llmIngressBody{ReadCloser: r.Body}
	body, err := io.ReadAll(http.MaxBytesReader(w, counted, maxLLMRequestBodyBytes))
	observed = counted.bytes
	readFailure = err
	readComplete = err == nil
	if err != nil {
		var maximum *http.MaxBytesError
		if errors.As(err, &maximum) {
			tooLarge(body)
		} else {
			evidence(http.StatusBadRequest, "request_body_read_failed", body)
			writeLLMError(w, &llm.HTTPError{Status: http.StatusBadRequest, Code: "request_body_read_failed", Message: "read request body"})
		}
		return nil, false
	}

	evidence(0, "accepted", body)
	return body, true
}

func (h *Handler) handleAgentLLMModelsByID(w http.ResponseWriter, r *http.Request) {
	agentID, ok := h.requireAgentLLMID(w, r)
	if !ok {
		return
	}
	r, ok = h.taskLLMContext(w, r, agentID)
	if !ok {
		return
	}
	h.handleBotLLMModels(w, r, agentID)
}

func (h *Handler) handleAgentLLMChatCompletionsByID(w http.ResponseWriter, r *http.Request) {
	agentID, ok := h.requireAgentLLMID(w, r)
	if !ok {
		return
	}
	r, ok = h.taskLLMContext(w, r, agentID)
	if !ok {
		return
	}
	h.handleBotLLMChatCompletions(w, r, agentID)
}

func (h *Handler) handleAgentLLMResponsesByID(w http.ResponseWriter, r *http.Request) {
	agentID, ok := h.requireAgentLLMID(w, r)
	if !ok {
		return
	}
	r, ok = h.taskLLMContext(w, r, agentID)
	if !ok {
		return
	}
	h.handleBotLLMResponses(w, r, agentID)
}

// handleAgentLLMMessagesByID serves the Anthropic Messages bridge used by
// DSH 0.1.7+. DSH authenticates with x-api-key, while every other LLM route
// keeps accepting only the Authorization header.
func (h *Handler) handleAgentLLMMessagesByID(w http.ResponseWriter, r *http.Request) {
	agentID, ok := h.requireAgentLLMIDWithAPIKey(w, r)
	if !ok {
		return
	}
	r, ok = h.taskLLMContext(w, r, agentID)
	if !ok {
		return
	}
	h.handleBotLLMMessages(w, r, agentID)
}

func (h *Handler) handleAgentLLMResponsesWebsocketByID(w http.ResponseWriter, r *http.Request) {
	agentID, ok := h.requireAgentLLMID(w, r)
	if !ok {
		return
	}
	r, ok = h.taskLLMContext(w, r, agentID)
	if !ok {
		return
	}
	h.handleBotLLMResponsesWebsocket(w, r, agentID)
}

func (h *Handler) requireAgentLLMID(w http.ResponseWriter, r *http.Request) (string, bool) {
	agentID := strings.TrimSpace(pathValue(r, "id"))
	if agentID == "" {
		http.NotFound(w, r)
		return "", false
	}
	if !h.validateServerAccessToken(r.Header.Get("Authorization")) && !h.authorizesAgentToken(agentID, r.Header.Get("Authorization")) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return "", false
	}
	return agentID, true
}

// requireAgentLLMIDWithAPIKey keeps the existing server credential and Bearer
// agent token checks, and additionally accepts the Anthropic x-api-key header
// that DSH 0.1.7+ sends. It is only wired to the Messages routes.
func (h *Handler) requireAgentLLMIDWithAPIKey(w http.ResponseWriter, r *http.Request) (string, bool) {
	agentID := strings.TrimSpace(pathValue(r, "id"))
	if agentID == "" {
		http.NotFound(w, r)
		return "", false
	}
	authorized := h.validateServerAccessToken(r.Header.Get("Authorization")) || h.authorizesAgentToken(agentID, r.Header.Get("Authorization"))
	if !authorized {
		if token := strings.TrimSpace(r.Header.Get("x-api-key")); token != "" {
			authorized = h.authorizesAgentToken(agentID, "Bearer "+token)
		}
	}
	if !authorized {
		slog.Warn("llm bridge authorization failed",
			"agent_id", agentID,
			"authorization", credentialFingerprint(r.Header.Get("Authorization")),
			"api_key", credentialFingerprint(r.Header.Get("x-api-key")),
		)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return "", false
	}
	return agentID, true
}

// credentialFingerprint describes a credential for diagnostics without
// leaking it: presence, scheme, length and a short classified prefix.
func credentialFingerprint(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return "absent"
	}
	scheme := "raw"
	if prefix, rest, found := strings.Cut(value, " "); found && strings.EqualFold(prefix, "bearer") {
		scheme = "bearer"
		value = strings.TrimSpace(rest)
	}
	kind := "other"
	switch {
	case strings.HasPrefix(value, "agent."):
		kind = "agent"
	case strings.HasPrefix(value, "sk-"):
		kind = "sk"
	}
	return fmt.Sprintf("%s/%s/len=%d", scheme, kind, len(value))
}

func (h *Handler) handleBotLLMModels(w http.ResponseWriter, r *http.Request, botID string) {
	if h.llm == nil {
		http.Error(w, "llm bridge is not configured", http.StatusServiceUnavailable)
		return
	}
	body, status, contentType, err := h.llm.Models(r.Context(), botID)
	if err != nil {
		writeLLMError(w, err)
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

func (h *Handler) handleBotLLMChatCompletions(w http.ResponseWriter, r *http.Request, botID string) {
	r = h.withLLMDiagnostic(r, botID)
	if h.llm == nil {
		http.Error(w, "llm bridge is not configured", http.StatusServiceUnavailable)
		return
	}
	body, ok := readLLMRequestBody(w, r)
	if !ok || !validateLLMRequestJSON(w, r, body) {
		return
	}
	r, callErr := h.withLLMTurnModel(r, botID, body)
	if callErr != nil {
		writeLLMError(w, callErr)
		return
	}
	resp, callErr := h.llm.ChatCompletionsStream(r.Context(), botID, body)
	if callErr != nil {
		diagnostics.Capture(r.Context(), "llm.failed_request", map[string]any{"request_id": diagnostics.IngressID(r.Context()), "body": json.RawMessage(body), "error": callErr.Error()})
		diagnostics.ReportFailure(r.Context(), "llm.forward", callErr, map[string]any{"ingress_request_id": diagnostics.IngressID(r.Context())})
		writeLLMError(w, callErr)
		return
	}
	defer resp.Body.Close()
	writeLLMUpstreamResponse(w, resp)
}

func (h *Handler) handleBotLLMResponses(w http.ResponseWriter, r *http.Request, botID string) {
	r = h.withLLMDiagnostic(r, botID)
	if h.llm == nil {
		http.Error(w, "llm bridge is not configured", http.StatusServiceUnavailable)
		return
	}
	body, ok := readLLMRequestBody(w, r)
	if !ok || !validateLLMRequestJSON(w, r, body) {
		return
	}
	r, callErr := h.withLLMTurnModel(r, botID, body)
	if callErr != nil {
		writeLLMError(w, callErr)
		return
	}
	body = h.projectPlatformTools(botID, h.filterDisabledResponseTools(botID, body))
	resp, callErr := h.llm.Responses(r.Context(), botID, body)
	if callErr != nil {
		diagnostics.Capture(r.Context(), "llm.failed_request", map[string]any{"request_id": diagnostics.IngressID(r.Context()), "body": json.RawMessage(body), "error": callErr.Error()})
		diagnostics.ReportFailure(r.Context(), "llm.forward", callErr, map[string]any{"ingress_request_id": diagnostics.IngressID(r.Context())})
		writeLLMError(w, callErr)
		return
	}
	defer resp.Body.Close()
	writeLLMUpstreamResponse(w, resp)
}

func (h *Handler) handleBotLLMMessages(w http.ResponseWriter, r *http.Request, botID string) {
	r = h.withLLMDiagnostic(r, botID)
	if h.llm == nil {
		http.Error(w, "llm bridge is not configured", http.StatusServiceUnavailable)
		return
	}
	body, ok := readLLMRequestBody(w, r)
	if !ok || !validateLLMRequestJSON(w, r, body) {
		return
	}
	resp, callErr := h.llm.Messages(r.Context(), botID, body)
	if callErr != nil {
		diagnostics.Capture(r.Context(), "llm.failed_request", map[string]any{"request_id": diagnostics.IngressID(r.Context()), "body": json.RawMessage(body), "error": callErr.Error()})
		diagnostics.ReportFailure(r.Context(), "llm.forward", callErr, map[string]any{"ingress_request_id": diagnostics.IngressID(r.Context())})
		writeLLMError(w, callErr)
		return
	}
	defer resp.Body.Close()
	writeLLMUpstreamResponse(w, resp)
}

func writeLLMUpstreamResponse(w http.ResponseWriter, resp *llm.UpstreamResponse) {
	copyLLMHeaders(w.Header(), resp.Header)
	w.WriteHeader(resp.StatusCode)
	if isLLMEventStream(resp.Header.Get("Content-Type")) {
		_ = copyAndFlushLLMStream(w, resp.Body)
		return
	}
	_, _ = io.Copy(w, resp.Body)
}

func isLLMEventStream(contentType string) bool {
	mediaType, _, _ := strings.Cut(contentType, ";")
	return strings.EqualFold(strings.TrimSpace(mediaType), "text/event-stream")
}

func copyAndFlushLLMStream(w http.ResponseWriter, src io.Reader) error {
	controller := http.NewResponseController(w)
	buf := make([]byte, 32*1024)
	for {
		n, readErr := src.Read(buf)
		if n > 0 {
			if _, writeErr := w.Write(buf[:n]); writeErr != nil {
				return writeErr
			}
			if flushErr := controller.Flush(); flushErr != nil && !errors.Is(flushErr, http.ErrNotSupported) {
				return flushErr
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				return nil
			}
			return readErr
		}
	}
}

func (h *Handler) handleBotLLMResponsesWebsocket(w http.ResponseWriter, r *http.Request, botID string) {
	if h.im != nil {
		r = r.WithContext(diagnostics.WithNativeLookup(r.Context(), h.im.Diagnostics(), botID, "", ""))
	}

	if h.llm == nil {
		http.Error(w, "llm bridge is not configured", http.StatusServiceUnavailable)
		return
	}
	if err := h.llm.ResponsesWebsocket(w, r, botID, func(data []byte) []byte {
		return h.projectPlatformTools(botID, h.filterDisabledResponseTools(botID, data))
	}); err != nil {
		writeLLMError(w, err)
	}
}

func copyLLMHeaders(dst, src http.Header) {
	for key, values := range src {
		if strings.EqualFold(key, "connection") || strings.EqualFold(key, "content-length") {
			continue
		}
		for _, value := range values {
			dst.Add(key, value)
		}
	}
}

func writeLLMError(w http.ResponseWriter, err error) {
	if httpErr, ok := err.(*llm.HTTPError); ok {
		if httpErr.Code != "" {
			writeJSON(w, httpErr.Status, map[string]any{
				"error": map[string]any{
					"code":     httpErr.Code,
					"message":  httpErr.Message,
					"provider": httpErr.Provider,
				},
			})
			return
		}
		http.Error(w, httpErr.Message, httpErr.Status)
		return
	}
	http.Error(w, err.Error(), http.StatusInternalServerError)
}

// DSH sends the ACP session ID on every Chat Completions request, including
// tool follow-ups. Only a live prompt can supply the corresponding turn ID.
func (h *Handler) withDSHTurn(r *http.Request, agentID string) *http.Request {
	session := r.Header.Get("X-DeepSeek-Harness-Session-Id")
	if session == "" || len(session) > 256 || r.Header.Get("X-DeepSeek-Harness-Compact") != "" {
		return r
	}
	rt := h.dshRuntime()
	if rt == nil {
		return r
	}
	turn, turnCtx := rt.ActiveTurn(agentID, session)
	if turn == "" {
		return r
	}
	ctx := diagnostics.TurnFailureFrom(turnCtx).WithContext(r.Context())
	return r.WithContext(llm.WithNativeRequestMetadata(ctx, session, string(turn)))
}

// Codex includes stable session and turn IDs on each HTTP model request.
// Bind diagnostics and usage completeness only with that exact identity.
// Requests without it are never assigned by Agent identity alone.
func (h *Handler) withLLMDiagnostic(r *http.Request, agentID string) *http.Request {
	threadID, turnID := nativeLLMRequestIDs(r)
	if threadID == "" || turnID == "" {
		return h.withDSHTurn(r, agentID)
	}
	ctx := llm.WithNativeRequestMetadata(r.Context(), threadID, turnID)
	var lookup func(string, string, string) (context.Context, string, context.Context)
	if h.im != nil {
		ctx = diagnostics.WithNativeLookup(ctx, h.im.Diagnostics(), agentID, threadID, turnID)
	}
	if runtime := h.connectorCodexRuntime(); runtime != nil {
		lookup = runtime.AgentRouteContext
		ctx = runtime.ModelTurnFailure(agentID, threadID, turnID).WithContext(ctx)
		ctx = modelusage.WithRequestObserver(ctx, func(usage *modelusage.Usage) {
			runtime.ObserveModelResponseUsage(agentID, threadID, turnID, usage)
		})
	}
	ctx = h.withAutoRouteScope(ctx, agentID, threadID, turnID, lookup)
	diagnostics.BindRequestLogScope(r.Context(), ctx)
	return r.WithContext(ctx)
}

// Native headers alone cannot authenticate an Agent instance or a live
// turn. Explicitly disable reuse on lookup failure (including runtimes
// without a turn resolver), while still forwarding the model request.
func (h *Handler) withAutoRouteScope(ctx context.Context, agentID, threadID, turnID string,
	lookup func(string, string, string) (context.Context, string, context.Context)) context.Context {
	if lookup != nil {
		turn, conversation, binding := lookup(agentID, threadID, turnID)
		return llm.WithAutoRouteScope(ctx, turn, conversation, binding)
	}
	return llm.WithAutoRouteScope(ctx, nil, "", nil)
}

func (h *Handler) withLLMTurnModel(r *http.Request, agentID string, body []byte) (*http.Request, error) {
	if pathValue(r, "task_id") != "" {
		return r, nil
	}
	threadID, turnID := nativeLLMRequestIDs(r)
	if threadID == "" || turnID == "" {
		return r, nil
	}
	runtime := h.connectorCodexRuntime()
	if runtime == nil {
		return r, nil
	}
	var input struct {
		Model string `json:"model"`
	}
	_ = json.Unmarshal(body, &input)
	model, ok, err := runtime.TurnModel(agentID, threadID, turnID, input.Model)
	if err != nil {
		return nil, &llm.HTTPError{Status: http.StatusConflict, Message: err.Error()}
	}
	if ok {
		r = r.WithContext(llm.WithSessionModel(r.Context(), model))
	}
	return r, nil
}

func nativeLLMRequestIDs(r *http.Request) (string, string) {
	raw := r.Header.Get("X-Codex-Turn-Metadata")
	if len(raw) > 8192 || raw == "" {
		return "", ""
	}
	var meta struct {
		Thread  string `json:"thread_id"`
		Session string `json:"session_id"`
		Turn    string `json:"turn_id"`
	}
	if json.Unmarshal([]byte(raw), &meta) != nil {
		return "", ""
	}
	if meta.Thread == "" {
		meta.Thread = meta.Session
	}
	if meta.Thread == "" || meta.Turn == "" || len(meta.Thread) > 256 || len(meta.Turn) > 256 {
		return "", ""
	}
	return meta.Thread, meta.Turn
}

type llmIngressBody struct {
	io.ReadCloser
	bytes int64
}

func (b *llmIngressBody) Read(data []byte) (int, error) {
	n, err := b.ReadCloser.Read(data)
	b.bytes += int64(n)
	return n, err
}

func validateLLMRequestJSON(w http.ResponseWriter, r *http.Request, body []byte) bool {
	if json.Valid(body) {
		return true
	}
	var parsed any
	err := json.Unmarshal(body, &parsed)
	digest := sha256.Sum256(body)
	fields := map[string]any{"request_id": diagnostics.IngressID(r.Context()), "operation": r.URL.Path, "content_length": r.ContentLength, "observed_bytes": len(body), "retained_bytes": len(body), "limit_bytes": maxLLMRequestBodyBytes, "http_status": 400, "result": "invalid_json", "body_sha256": hex.EncodeToString(digest[:]), "body_read_complete": true, "body_sha256_complete": true}
	var syntax *json.SyntaxError
	if errors.As(err, &syntax) {
		fields["parse_offset"] = syntax.Offset
	}
	diagnostics.Capture(r.Context(), "llm.ingress", fields)
	diagnostics.ReportFailure(r.Context(), "llm.ingress", err, fields)
	writeLLMError(w, &llm.HTTPError{Status: 400, Code: "invalid_json", Message: "decode request: invalid JSON"})
	return false
}
