package llm

import (
	"bufio"
	"bytes"
	"context"
	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/agentengine/contract"
	"csgclaw/internal/auth"
	"csgclaw/internal/cliproxy"
	"csgclaw/internal/codexmodel"
	"csgclaw/internal/config"
	"csgclaw/internal/diagnostics"
	"csgclaw/internal/identity"
	"csgclaw/internal/modelcap"
	"csgclaw/internal/modelpreset"
	"csgclaw/internal/modelprovider"
	"csgclaw/internal/modelusage"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

type Service struct {
	workerGateway                 *WorkerGateway
	autoRoutes                    autoRoutes
	defaults                      config.ModelConfig
	agents                        AgentProfileReader
	client                        *http.Client
	managedGateway                *managedGateway
	gatewayClient                 *http.Client
	gatewayTracer                 *sdktrace.TracerProvider
	modelHeaderTimeout            time.Duration
	modelIdleTimeout              time.Duration
	retries                       gatewayRetryQueue
	scheduler                     gatewayScheduler
	openCSGCredentialRefreshMu    sync.Mutex
	responsesCapabilityMu         sync.Mutex
	responsesUnsupported          map[string]time.Time
	responsesReasoningUnsupported map[string]struct{}
}

type HTTPError struct {
	Status   int
	Message  string
	Code     string
	Provider string
}

type UpstreamResponse struct {
	StatusCode int
	Header     http.Header
	Body       io.ReadCloser
}

var embeddedCLIProxyProviderBaseURL = func(ctx context.Context, provider string) (string, error) {
	return cliproxy.Default().ProviderBaseURL(ctx, provider)
}

var embeddedCLIProxyBaseURL = func(ctx context.Context) (string, error) {
	return cliproxy.Default().BaseURL(ctx)
}

var embeddedCLIProxyAuthStatus = func(ctx context.Context, provider string) (cliproxy.AuthStatus, error) {
	return cliproxy.Default().AuthStatus(ctx, provider)
}

var responsesWebsocketUpgrader = websocket.Upgrader{
	CheckOrigin: func(*http.Request) bool { return true },
}

var responsesWebsocketDialer = websocket.Dialer{
	HandshakeTimeout: 10 * time.Second,
	Proxy:            http.ProxyFromEnvironment,
}

func (e *HTTPError) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

// AgentProfileReader is the model proxy's only Agent dependency.
type AgentProfileReader interface {
	ResolvedAgentProfile(string) (agent.AgentProfile, error)
}

func modelStreamIdleTimeout() time.Duration {
	if d, err := time.ParseDuration(strings.TrimSpace(os.Getenv("CSGCLAW_MODEL_IDLE_TIMEOUT"))); err == nil && d > 0 {
		return d
	}
	return time.Minute
}

func NewService(defaults config.ModelConfig, agents AgentProfileReader) *Service {
	service := &Service{
		defaults:                      defaults.Resolved(),
		agents:                        agents,
		client:                        &http.Client{},
		modelHeaderTimeout:            90 * time.Second,
		modelIdleTimeout:              modelStreamIdleTimeout(),
		responsesUnsupported:          make(map[string]time.Time),
		responsesReasoningUnsupported: make(map[string]struct{}),
	}
	service.setGatewayTracer(sdktrace.NewTracerProvider())
	return service
}

func (s *Service) Models(ctx context.Context, botID string) ([]byte, int, string, error) {
	profile, err := s.resolveProfile(ctx, botID)
	if err != nil {
		return nil, 0, "", err
	}
	modelID := strings.TrimSpace(profile.ModelID)
	payload := map[string]any{
		"object": "list",
		"data": []map[string]any{
			{
				"id":       modelID,
				"object":   "model",
				"created":  0,
				"owned_by": "csgclaw",
			},
		},
		"models": []map[string]any{bridgeModelMetadata(profile)},
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, 0, "", &HTTPError{Status: http.StatusInternalServerError, Message: fmt.Sprintf("encode models response: %v", err)}
	}
	return body, http.StatusOK, "application/json", nil
}

func bridgeModelMetadata(profile agent.AgentProfile) map[string]any {
	caps := modelcap.ForProviderModel(profile.Provider, profile.ModelID)
	if len(profile.InputModalities) > 0 {
		caps.InputModalities = append([]string(nil), profile.InputModalities...)
	}
	if caps.UseCodexMetadata {
		return codexmodel.Metadata(codexmodel.Profile{
			Metadata:        profile.ModelMetadata,
			Provider:        profile.Provider,
			ModelID:         profile.ModelID,
			ReasoningEffort: profile.ReasoningEffort,
		})
	}
	modelID := strings.TrimSpace(profile.ModelID)
	if modelID == "" {
		modelID = "unknown"
	}
	return map[string]any{
		"slug":                         modelID,
		"display_name":                 modelID,
		"description":                  "CSGClaw OpenAI-compatible provider model",
		"default_reasoning_level":      "none",
		"supported_reasoning_levels":   []map[string]any{},
		"shell_type":                   "default",
		"visibility":                   "list",
		"supported_in_api":             true,
		"priority":                     1,
		"availability_nux":             nil,
		"upgrade":                      nil,
		"supports_search_tool":         false,
		"supports_reasoning_summaries": false,
		"default_reasoning_summary":    nil,
		"support_verbosity":            false,
		"default_verbosity":            nil,
		"apply_patch_tool_type":        nil,
		"web_search_tool_type":         nil,
		"truncation_policy": map[string]any{
			"mode":  "bytes",
			"limit": 10000,
		},
		"supports_parallel_tool_calls":   false,
		"supports_image_detail_original": false,
		"experimental_supported_tools":   []any{},
		"input_modalities":               append([]string(nil), caps.InputModalities...),
	}
}

func (s *Service) ChatCompletions(ctx context.Context, botID string, body []byte) ([]byte, int, string, error) {
	resp, err := s.ChatCompletionsStream(ctx, botID, body)
	if err != nil {
		return nil, 0, "", err
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 10*1024*1024))
	if err != nil {
		return nil, 0, "", &HTTPError{Status: http.StatusBadGateway, Message: fmt.Sprintf("read upstream response: %v", err)}
	}
	contentType := strings.TrimSpace(resp.Header.Get("Content-Type"))
	if contentType == "" {
		contentType = "application/json"
	}
	return respBody, resp.StatusCode, contentType, nil
}

// ChatCompletionsStream returns the upstream response body without buffering it.
// Callers that proxy streaming chat completions must copy and flush this body as
// chunks arrive; callers that need a buffered result should use ChatCompletions.
func (s *Service) ChatCompletionsStream(ctx context.Context, botID string, body []byte) (*UpstreamResponse, error) {
	profile, err := s.resolveProfile(ctx, botID)
	if err != nil {
		return nil, err
	}
	profile = upstreamModelProfile(profile)
	ctx = s.withModelRequestContext(ctx, botID, profile, body)
	response, callErr := s.forwardRemoteChat(ctx, profile, body)
	return captureRuntimeResponse(ctx, response, callErr)
}

// Messages bridges Anthropic Messages requests from DSH 0.1.7+ to the model
// provider's configured wire protocol.
func (s *Service) Messages(ctx context.Context, botID string, body []byte) (*UpstreamResponse, error) {
	profile, err := s.resolveProfile(ctx, botID)
	if err != nil {
		return nil, err
	}
	profile = upstreamModelProfile(profile)
	if profile.APIProtocol == modelpreset.Responses {
		return nil, &HTTPError{
			Status: http.StatusBadGateway,
			Message: fmt.Sprintf(
				"model %q uses the %q protocol, which cannot be translated into the Anthropic Messages requests sent by DSH 0.1.7+; switch the model API protocol to %q or %q",
				profile.ModelID,
				modelpreset.Responses,
				modelpreset.ChatCompletions,
				modelpreset.AnthropicMessages,
			),
		}
	}
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, &HTTPError{Status: http.StatusBadRequest, Message: "invalid Anthropic Messages request body"}
	}
	ctx = s.withModelRequestContext(ctx, botID, profile, body)
	response, callErr := s.forwardProtocol(ctx, profile, payload, "claude")
	return captureRuntimeResponse(ctx, response, callErr)
}

func (s *Service) Responses(ctx context.Context, botID string, body []byte) (*UpstreamResponse, error) {
	profile, err := s.resolveProfile(ctx, botID)
	if err != nil {
		return nil, err
	}
	profile = upstreamModelProfile(profile)
	if profile.Provider == agent.ProviderCodex {
		profile.APIProtocol = modelpreset.Responses
	}
	ctx = s.withModelRequestContext(ctx, botID, profile, body)
	// Bound admission of reconnects without cutting off a healthy long stream.
	_, native := ctx.Value(nativeRequestContextKey{}).(nativeRequestContext)
	exchange := ctx.Value(modelExchangeKey{}).(*modelExchange)
	managedNative := native && exchange.openCSG
	if managedNative {
		record := diagnostics.ResolveRecord(ctx)
		start := record.StreamRetryStart()
		if !start.IsZero() {
			exchange.streamRetry = record
		}
		if !start.IsZero() && time.Since(start) >= streamRecoveryBudget {
			failure := modelRequestFailure(ctx, nil, nil, context.DeadlineExceeded)
			failure.RetryBudgetSeconds = int64(streamRecoveryBudget / time.Second)
			reportModelRequestFailure(ctx, failure)
			return captureRuntimeResponse(ctx, nil, &HTTPError{Status: http.StatusBadRequest, Code: "stream_retry_budget", Message: "Model stream recovery deadline exceeded"})
		}
	}
	response, callErr := s.forwardRemoteResponses(ctx, profile, body)
	if response != nil && response.StatusCode == http.StatusRequestEntityTooLarge {
		response.StatusCode = RequestTooLargeError(ctx).Status
	}
	// Capture the original status before mapping terminal pre-stream failures.
	// Codex reconnects on almost every HTTP error except 400 and 429, even
	// with request_max_retries=0. Only interrupted streams should reconnect.
	response, callErr = captureRuntimeResponse(ctx, response, callErr)
	if managedNative {
		if response != nil && response.StatusCode >= 400 && response.StatusCode != http.StatusTooManyRequests {
			response.StatusCode = http.StatusBadRequest
		}
		if callErr != nil {
			var httpErr *HTTPError
			if errors.As(callErr, &httpErr) {
				terminal := *httpErr
				if terminal.Status != http.StatusTooManyRequests {
					terminal.Status = http.StatusBadRequest
				}
				callErr = &terminal
			} else {
				callErr = &HTTPError{Status: http.StatusBadRequest, Message: callErr.Error()}
			}
		}
	}
	return response, callErr
}

func RequestTooLargeError(ctx context.Context) *HTTPError {
	status := http.StatusRequestEntityTooLarge
	if _, native := ctx.Value(nativeRequestContextKey{}).(nativeRequestContext); native {
		// Codex retries a 413 as a stream disconnection. It treats a 400 as
		// a terminal invalid request and carries the JSON error in the turn.
		status = http.StatusBadRequest
	}
	return &HTTPError{
		Status: status, Code: modelprovider.RequestTooLarge,
		Message: modelprovider.FriendlyUpstreamErrorMessage(status, modelprovider.RequestTooLarge),
	}
}

func (s *Service) ResponsesWebsocket(w http.ResponseWriter, r *http.Request, botID string, project func([]byte) []byte) error {
	if w == nil || r == nil {
		return &HTTPError{Status: http.StatusBadRequest, Message: "websocket request is required"}
	}
	if !websocket.IsWebSocketUpgrade(r) {
		return &HTTPError{Status: http.StatusBadRequest, Message: "responses websocket upgrade is required"}
	}
	profile, err := s.resolveProfile(r.Context(), botID)
	if err != nil {
		return err
	}
	profile = upstreamModelProfile(profile)
	baseURL, apiKey, err := s.agentProfileWebsocketTarget(r.Context(), profile)
	if err != nil {
		return err
	}
	if baseURL == "" {
		return &HTTPError{Status: http.StatusBadRequest, Message: "profile base_url is required"}
	}
	upstreamURL, err := responsesWebsocketURL(baseURL)
	if err != nil {
		return &HTTPError{Status: http.StatusBadRequest, Message: err.Error()}
	}
	headers := websocketUpstreamHeaders(r.Header, apiKey, profile.Headers)
	dialCtx := r.Context()
	if isOpenCSGGateway(profile) {
		headers.Del("Traceparent")
		headers.Del("Tracestate")
		ctx, span := s.traceGatewayWebsocket(dialCtx, headers)
		dialCtx = ctx
		defer span.End()
	}
	upstream, handshake, err := responsesWebsocketDialer.DialContext(dialCtx, upstreamURL, headers)
	if err != nil && handshake != nil && handshake.StatusCode == http.StatusUnauthorized && profile.Provider == agent.ProviderCSGHub {
		_ = handshake.Body.Close()
		if replacement, _ := s.retryOpenCSGKey(dialCtx, baseURL, apiKey); replacement != "" {
			headers.Set("Authorization", "Bearer "+replacement)
			upstream, handshake, err = responsesWebsocketDialer.DialContext(dialCtx, upstreamURL, headers)
		}
	}
	if err != nil {
		// Negotiate upstream before acknowledging the local upgrade. Let
		// Codex fall back to HTTP on unsupported routes before sending a turn.
		if handshake != nil {
			_ = handshake.Body.Close()
			switch handshake.StatusCode {
			case 400, 404, 405, 426, 501:
				return &HTTPError{Status: http.StatusUpgradeRequired, Message: "use HTTP Responses for this model"}
			}
		}
		return &HTTPError{Status: http.StatusBadGateway, Message: "upstream Responses WebSocket unavailable"}
	}
	defer upstream.Close()
	downstream, err := responsesWebsocketUpgrader.Upgrade(w, r, nil)
	if err != nil {
		return &HTTPError{Status: http.StatusBadRequest, Message: fmt.Sprintf("upgrade responses websocket: %v", err)}
	}
	defer downstream.Close()

	rewrite := func(kind int, data []byte) ([]byte, imageHistoryStats) {
		if kind != websocket.TextMessage {
			return data, imageHistoryStats{}
		}
		if project != nil {
			data = project(data)
		}
		return rewriteResponsesWebsocketClientPayload(data, profile)
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	var gate *gatewaySocket
	if isOpenCSGGateway(profile) {
		target, _ := url.Parse(upstreamURL)
		meta := modelRequestContext{agent: botID, model: profile.ModelID, provider: profile.ModelProviderID}
		req := (&http.Request{URL: target, Header: headers}).WithContext(context.WithValue(ctx, modelRequestContextKey{}, meta))
		gate = &gatewaySocket{scheduler: &s.scheduler, request: req, active: make(map[string]func())}
	}
	return proxyResponsesWebsocket(ctx, downstream, upstream, rewrite, gate, newWebsocketDiagnostics(ctx, profile))
}

type taskProfileKey struct{}

func WithTaskProfile(ctx context.Context, profile agent.AgentProfile) context.Context {
	return context.WithValue(ctx, taskProfileKey{}, profile)
}

func (s *Service) resolveProfile(ctx context.Context, botID string) (agent.AgentProfile, error) {
	// A harness or a session override cannot replace the published model.
	if s.workerGateway != nil {
		return s.workerGateway.profile(botID)
	}
	if profile, ok := ctx.Value(taskProfileKey{}).(agent.AgentProfile); ok {
		return routedAutoProfile(botID, profile, "")
	}
	if selection, ok := ctx.Value(sessionModelKey{}).(contract.TurnModel); ok {
		models, ok := s.agents.(sessionProfileReader)
		if !ok {
			return agent.AgentProfile{}, &HTTPError{Status: http.StatusServiceUnavailable, Message: "session model configuration is unavailable"}
		}
		profile, err := models.ResolvedSessionProfile(botID, selection.ModelID, "")
		if err != nil {
			return agent.AgentProfile{}, &HTTPError{Status: http.StatusConflict, Message: err.Error()}
		}
		profile.ReasoningEffort = selection.ReasoningEffort
		return routedAutoProfile(botID, profile, selection.AutoProfile)
	}
	if s.agents == nil {
		return agent.AgentProfile{}, &HTTPError{Status: http.StatusServiceUnavailable, Message: "agent service is not configured"}
	}
	profile, err := s.agents.ResolvedAgentProfile(botID)
	if err != nil {
		status := http.StatusNotFound
		if strings.Contains(err.Error(), "profile is incomplete") {
			status = http.StatusConflict
		}
		return agent.AgentProfile{}, &HTTPError{Status: status, Message: err.Error()}
	}
	return routedAutoProfile(botID, profile, "")
}

func (s *Service) forwardRemoteChat(ctx context.Context, profile agent.AgentProfile, body []byte) (*UpstreamResponse, error) {
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, &HTTPError{Status: http.StatusBadRequest, Message: fmt.Sprintf("decode request: %v", err)}
	}
	messages, _ := payload["messages"].([]any)
	history := trimChatDesktopHistory(messages)
	recordImageHistory(ctx, history, len(body))
	mergeProfilePayload(payload, profile)
	applySessionReasoningEffort(ctx, payload, false)
	if profile.APIProtocol != "" && profile.APIProtocol != modelpreset.ChatCompletions {
		return s.forwardProtocol(ctx, profile, payload, "openai")
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return nil, &HTTPError{Status: http.StatusBadRequest, Message: fmt.Sprintf("encode request: %v", err)}
	}

	baseURL, apiKey, err := s.agentProfileTarget(ctx, profile)
	if err != nil {
		return nil, err
	}
	if baseURL == "" {
		return nil, &HTTPError{Status: http.StatusBadRequest, Message: "profile base_url is required"}
	}
	upstreamURL := strings.TrimRight(baseURL, "/") + "/chat/completions"
	req, err := newProfileJSONRequest(ctx, upstreamURL, encoded, apiKey, profile.Headers)
	if err != nil {
		return nil, &HTTPError{Status: http.StatusInternalServerError, Message: fmt.Sprintf("build upstream request: %v", err)}
	}

	resp, err := s.profileModelRequest(req, payloadBool(payload["stream"]), profile.Provider, baseURL)
	if err != nil {
		return nil, &HTTPError{Status: http.StatusBadGateway, Message: fmt.Sprintf("send upstream request: %v", err)}
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return compactUpstreamErrorStream(resp, OpenCSGBillingURL(profile))
	}
	header := resp.Header.Clone()
	header.Del("Content-Length")
	if strings.TrimSpace(header.Get("Content-Type")) == "" {
		if payloadBool(payload["stream"]) {
			header.Set("Content-Type", "text/event-stream")
		} else {
			header.Set("Content-Type", "application/json")
		}
	}
	return &UpstreamResponse{
		StatusCode: resp.StatusCode,
		Header:     header,
		Body:       resp.Body,
	}, nil
}

func (s *Service) forwardRemoteResponses(ctx context.Context, profile agent.AgentProfile, body []byte) (*UpstreamResponse, error) {
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, &HTTPError{Status: http.StatusBadRequest, Message: fmt.Sprintf("decode request: %v", err)}
	}
	history := mergeResponsesPayload(payload, profile)
	recordImageHistory(ctx, history, len(body))
	applySessionReasoningEffort(ctx, payload, true)
	openCSG := usesOpenCSGProtocol(profile)
	if !openCSG && profile.APIProtocol != "" && profile.APIProtocol != modelpreset.Responses {
		return s.forwardProtocol(ctx, profile, payload, "openai-response")
	}

	baseURL, apiKey, err := s.agentProfileTarget(ctx, profile)
	if err != nil {
		return nil, err
	}
	if baseURL == "" {
		return nil, &HTTPError{Status: http.StatusBadRequest, Message: "profile base_url is required"}
	}
	if !openCSG && s.responsesReasoningInputUnsupportedCached(profile, baseURL) {
		logResponsesReasoningInputRemoved(profile, stripResponsesInputReasoning(payload), "cached_unsupported")
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return nil, &HTTPError{Status: http.StatusBadRequest, Message: fmt.Sprintf("encode request: %v", err)}
	}
	if !openCSG && profile.Provider != agent.ProviderCodex && s.responsesAPIUnsupportedCached(profile, baseURL) {
		return s.forwardResponsesViaChat(ctx, profile, payload, baseURL, apiKey)
	}
	upstreamURL := strings.TrimRight(baseURL, "/") + "/responses"
	sendResponses := func(encoded []byte) (*http.Response, error) {
		req, err := newProfileJSONRequest(ctx, upstreamURL, encoded, apiKey, profile.Headers)
		if err != nil {
			return nil, &HTTPError{Status: http.StatusInternalServerError, Message: fmt.Sprintf("build upstream request: %v", err)}
		}
		resp, err := s.profileModelRequest(req, payloadBool(payload["stream"]), profile.Provider, baseURL)
		if err != nil {
			return nil, &HTTPError{Status: http.StatusBadGateway, Message: fmt.Sprintf("send upstream request: %v", err)}
		}
		return resp, nil
	}
	resp, err := sendResponses(encoded)
	if err != nil {
		return nil, err
	}
	return s.handleRemoteResponsesResult(ctx, profile, payload, baseURL, apiKey, resp, true, sendResponses)
}

type responsesRequestSender func([]byte) (*http.Response, error)

func (s *Service) handleRemoteResponsesResult(ctx context.Context, profile agent.AgentProfile, payload map[string]any, baseURL, apiKey string, resp *http.Response, allowReasoningRetry bool, sendResponses responsesRequestSender) (*UpstreamResponse, error) {
	openCSG := usesOpenCSGProtocol(profile)
	if resp.StatusCode == http.StatusOK && modelprovider.IsZhipuResponsesURL(baseURL) &&
		strings.Contains(resp.Header.Get("Content-Type"), "application/json") {
		body, err := peekModelError(resp)
		if err != nil {
			resp.Body.Close()
			return nil, &HTTPError{Status: http.StatusBadGateway, Message: "Could not read the model service response."}
		}
		resp.StatusCode = modelprovider.ZhipuResponsesGatewayStatus(baseURL, resp.StatusCode, body)
	}
	if !openCSG && responsesAPITransientFallbackStatus(profile, resp.StatusCode) && !responsesPayloadHasToolSemantics(payload) {
		_ = resp.Body.Close()
		return s.forwardResponsesViaChat(ctx, profile, payload, baseURL, apiKey)
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		body, err := readAndCloseUpstreamBody(resp)
		if err != nil {
			return nil, &HTTPError{Status: http.StatusBadGateway, Message: fmt.Sprintf("read upstream error response: %v", err)}
		}
		if !openCSG && profile.Provider != agent.ProviderCodex && responsesAPIUnsupported(resp.StatusCode, body) {
			s.markResponsesAPIUnsupported(profile, baseURL)
			return s.forwardResponsesViaChat(ctx, profile, payload, baseURL, apiKey)
		}
		if !openCSG && allowReasoningRetry && responsesReasoningInputUnsupportedError(resp.StatusCode, body) {
			removed := stripResponsesInputReasoning(payload)
			if removed > 0 {
				s.markResponsesReasoningInputUnsupported(profile, baseURL)
				logResponsesReasoningInputRemoved(profile, removed, "retry_after_unsupported")
				encoded, err := json.Marshal(payload)
				if err != nil {
					return nil, &HTTPError{Status: http.StatusBadRequest, Message: fmt.Sprintf("encode request: %v", err)}
				}
				retryResp, err := sendResponses(encoded)
				if err != nil {
					return nil, err
				}
				return s.handleRemoteResponsesResult(ctx, profile, payload, baseURL, apiKey, retryResp, false, sendResponses)
			}
		}
		return compactUpstreamErrorStreamFromBody(resp, body, OpenCSGBillingURL(profile))
	}
	body, tooLarge := sanitizeResponsesEventStream(resp.Body, resp.Header.Get("Content-Type"))
	if tooLarge {
		return upstreamErrorResponse(resp.Header, http.StatusRequestEntityTooLarge, nil, ""), nil
	}
	return &UpstreamResponse{
		StatusCode: resp.StatusCode,
		Header:     resp.Header.Clone(),
		Body:       body,
	}, nil
}

func sanitizeResponsesEventStream(body io.ReadCloser, contentType string) (stream io.ReadCloser, tooLarge bool) {
	mediaType := strings.ToLower(strings.TrimSpace(strings.Split(contentType, ";")[0]))
	if mediaType != "text/event-stream" {
		return body, false
	}
	type block struct {
		lines []string
		size  int
	}
	blocks := make(chan block)
	startStreaming := make(chan struct{})
	defer close(startStreaming)
	reader, writer := io.Pipe()
	closeUpstream := sync.OnceFunc(func() { _ = body.Close() })
	go func() {
		defer closeUpstream()
		defer close(blocks)
		lookahead := blocks
		err := walkResponsesSSEBlocks(body, func(lines []string, size int) error {
			if lookahead != nil {
				select {
				case lookahead <- block{lines, size}:
					return nil
				case <-startStreaming:
					lookahead = nil
				}
			}
			return writeResponsesSSEBlock(writer, lines)
		})
		_ = writer.CloseWithError(err)
	}()

	// An upstream may send keepalives for a while before producing model data.
	// Replay the buffered prefix at the deadline, even if the upstream read is blocked.
	timer := time.NewTimer(responsesSSELookahead)
	defer timer.Stop()
	var prefix bytes.Buffer
preflight:
	for remaining := 64 << 10; remaining > 0; {
		select {
		case next, ok := <-blocks:
			if !ok {
				break preflight
			}
			code, preamble := classifyResponsesSSEBlock(next.lines)
			if code == modelprovider.RequestTooLarge {
				_ = reader.Close()
				closeUpstream()
				return nil, true
			}
			_ = writeResponsesSSEBlock(&prefix, next.lines)
			if !preamble {
				break preflight
			}
			remaining -= next.size
		case <-timer.C:
			break preflight
		}
	}
	return &protocolStream{
		ReadCloser: struct {
			io.Reader
			io.Closer
		}{io.MultiReader(&prefix, reader), reader},
		cancel: closeUpstream,
	}, false
}

const (
	maxResponsesSSEEventBytes = 8 * 1024 * 1024
	responsesSSELookahead     = 250 * time.Millisecond
)

func rewriteResponsesEventStream(w io.Writer, r io.Reader) error {
	return walkResponsesSSEBlocks(r, func(block []string, _ int) error {
		return writeResponsesSSEBlock(w, block)
	})
}

func walkResponsesSSEBlocks(r io.Reader, consume func([]string, int) error) error {
	reader := bufio.NewReader(r)
	for {
		block, size, readErr := readResponsesSSEBlock(reader)
		if size > 0 {
			if err := consume(block, size); err != nil {
				return err
			}
		}
		if errors.Is(readErr, io.EOF) {
			return nil
		}
		if readErr != nil {
			return readErr
		}
	}
}

func readResponsesSSEBlock(reader *bufio.Reader) ([]string, int, error) {
	var block []string
	var size int
	for {
		rawLine, err := readResponsesSSELine(reader, maxResponsesSSEEventBytes)
		line := strings.TrimSuffix(strings.TrimSuffix(rawLine, "\n"), "\r")
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, 0, err
		}
		size += len(rawLine)
		if strings.TrimSpace(line) == "" {
			return block, size, err
		}
		if size > maxResponsesSSEEventBytes {
			return nil, 0, fmt.Errorf("responses SSE event exceeds %d bytes", maxResponsesSSEEventBytes)
		}
		block = append(block, line)
		if err != nil {
			return block, size, err
		}
	}
}

func classifyResponsesSSEBlock(block []string) (code string, preamble bool) {
	eventType := ""
	var dataLines []string
	for _, line := range block {
		trimmed := strings.TrimSpace(line)
		if value, ok := strings.CutPrefix(trimmed, "event:"); ok {
			eventType = strings.TrimSpace(value)
		}
		if value, ok := strings.CutPrefix(trimmed, "data:"); ok {
			dataLines = append(dataLines, strings.TrimSpace(value))
		}
	}
	data := []byte(strings.Join(dataLines, "\n"))
	var payload struct {
		Type  string          `json:"type"`
		Error json.RawMessage `json:"error"`
	}
	if json.Unmarshal(data, &payload) == nil && strings.TrimSpace(payload.Type) != "" {
		eventType = strings.TrimSpace(payload.Type)
	}
	switch eventType {
	case "":
		// The gateway can forward a data-only error without an event name.
		if len(payload.Error) > 0 && modelprovider.UpstreamErrorCode(data) == modelprovider.ContextLengthExceeded {
			return modelprovider.ContextLengthExceeded, false
		}
		return "", len(dataLines) == 0
	case "response.failed", "error":
		code = modelprovider.UpstreamErrorCode(data)
		if code == "" {
			code = "upstream_unavailable"
		}
		return code, false
	case "response.created", "response.in_progress":
		return "", true
	default:
		return "", len(dataLines) == 0
	}
}

func writeResponsesStreamError(w io.Writer, code string) error {
	message := modelprovider.FriendlyUpstreamErrorMessage(modelprovider.UpstreamStatusForErrorCode(code), code)
	// Codex needs a failed response to finish the turn and recognize context overflow.
	// A standalone error event followed by EOF triggers a transport retry.
	if code == modelprovider.ContextLengthExceeded {
		return writeSSE(w, "response.failed", map[string]any{
			"type": "response.failed",
			"response": map[string]any{
				"status": "failed",
				"error":  map[string]any{"code": code, "message": message},
			},
		})
	}
	return writeSSE(w, "error", map[string]any{"type": "error", "code": code, "message": message, "param": nil})
}

func writeResponsesSSEBlock(w io.Writer, block []string) error {
	if len(block) == 0 {
		return nil
	}
	if code, _ := classifyResponsesSSEBlock(block); code != "" {
		return writeResponsesStreamError(w, code)
	}
	for _, line := range block {
		if _, err := fmt.Fprintln(w, line); err != nil {
			return err
		}
	}
	_, err := fmt.Fprintln(w)
	return err
}

func readResponsesSSELine(reader *bufio.Reader, maxBytes int) (string, error) {
	if maxBytes <= 0 {
		return "", fmt.Errorf("responses SSE line limit must be positive")
	}
	var line strings.Builder
	for {
		fragment, err := reader.ReadSlice('\n')
		if line.Len()+len(fragment) > maxBytes {
			return "", fmt.Errorf("responses SSE line exceeds %d bytes", maxBytes)
		}
		_, _ = line.Write(fragment)
		if !errors.Is(err, bufio.ErrBufferFull) {
			return line.String(), err
		}
	}
}

func (s *Service) forwardResponsesViaChat(ctx context.Context, profile agent.AgentProfile, responsesPayload map[string]any, baseURL, apiKey string) (*UpstreamResponse, error) {
	chatPayload, err := responsesPayloadToChatPayload(responsesPayload)
	if err != nil {
		return nil, &HTTPError{Status: http.StatusBadRequest, Message: err.Error()}
	}
	mergeProfilePayload(chatPayload, profile)
	applySessionReasoningEffort(ctx, chatPayload, false)
	encoded, err := json.Marshal(chatPayload)
	if err != nil {
		return nil, &HTTPError{Status: http.StatusBadRequest, Message: fmt.Sprintf("encode chat fallback request: %v", err)}
	}

	upstreamURL := strings.TrimRight(baseURL, "/") + "/chat/completions"
	req, err := newProfileJSONRequest(ctx, upstreamURL, encoded, apiKey, profile.Headers)
	if err != nil {
		return nil, &HTTPError{Status: http.StatusInternalServerError, Message: fmt.Sprintf("build chat fallback request: %v", err)}
	}
	resp, err := s.profileModelRequest(req, payloadBool(chatPayload["stream"]), profile.Provider, baseURL)
	if err != nil {
		return nil, &HTTPError{Status: http.StatusBadGateway, Message: fmt.Sprintf("send chat fallback request: %v", err)}
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return compactUpstreamErrorStream(resp, OpenCSGBillingURL(profile))
	}
	if payloadBool(chatPayload["stream"]) {
		return streamChatCompletionAsResponse(resp, strings.TrimSpace(profile.ModelID)), nil
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 10*1024*1024))
	if err != nil {
		return nil, &HTTPError{Status: http.StatusBadGateway, Message: fmt.Sprintf("read chat fallback response: %v", err)}
	}
	converted, err := chatCompletionResponseToResponses(respBody, strings.TrimSpace(profile.ModelID))
	if err != nil {
		return nil, &HTTPError{Status: http.StatusBadGateway, Message: fmt.Sprintf("convert chat fallback response: %v", err)}
	}
	header := make(http.Header)
	header.Set("Content-Type", "application/json")
	return &UpstreamResponse{
		StatusCode: http.StatusOK,
		Header:     header,
		Body:       io.NopCloser(bytes.NewReader(converted)),
	}, nil
}

func newProfileJSONRequest(ctx context.Context, url string, body []byte, apiKey string, headers map[string]string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	req.Header.Set("Content-Type", "application/json")
	for key, value := range headers {
		key = strings.TrimSpace(key)
		if key == "" || strings.EqualFold(key, "authorization") || strings.EqualFold(key, "content-type") {
			continue
		}
		req.Header.Set(key, value)
	}
	return req, nil
}

func compactUpstreamErrorStream(resp *http.Response, billingURL string) (*UpstreamResponse, error) {
	if resp == nil {
		return nil, &HTTPError{Status: http.StatusBadGateway, Message: "upstream response is nil"}
	}
	body, err := readAndCloseUpstreamBody(resp)
	if err != nil {
		return nil, &HTTPError{Status: http.StatusBadGateway, Message: fmt.Sprintf("read upstream error response: %v", err)}
	}
	return compactUpstreamErrorStreamFromBody(resp, body, billingURL)
}

func readAndCloseUpstreamBody(resp *http.Response) ([]byte, error) {
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 10*1024*1024))
	if err != nil && resp.StatusCode == http.StatusRequestEntityTooLarge {
		// The status is definitive even if the provider's error body is truncated.
		return nil, nil
	}
	return body, err
}

func compactUpstreamErrorStreamFromBody(resp *http.Response, body []byte, billingURL string) (*UpstreamResponse, error) {
	code := modelprovider.UpstreamErrorCodeForResponse(resp.StatusCode, body)
	logBody := body
	if resp.Request != nil {
		if key, ok := strings.CutPrefix(resp.Request.Header.Get("Authorization"), "Bearer "); ok && key != "" {
			logBody = bytes.ReplaceAll(body, []byte(key), []byte("[redacted]"))
		}
	}
	attrs := []any{
		"status", resp.StatusCode,
		"code", code,
		"upstream_request_id", upstreamRequestID(resp.Header),
		"response_body", upstreamErrorBodyForLog(logBody),
	}
	attrs = append(attrs, modelRequestLogAttrs(resp.Request)...)
	slog.Error("model upstream request failed", attrs...)
	return upstreamErrorResponse(resp.Header, resp.StatusCode, body, billingURL), nil
}

func upstreamErrorResponse(header http.Header, status int, rawBody []byte, billingURL string) *UpstreamResponse {
	body, contentType := compactUpstreamErrorResponse(status, rawBody, billingURL)
	header = header.Clone()
	header.Del("Content-Length")
	header.Del("Content-Encoding")
	header.Del("Transfer-Encoding")
	header.Del("Trailer")
	header.Set("Content-Type", contentType)
	return &UpstreamResponse{
		StatusCode: status,
		Header:     header,
		Body:       io.NopCloser(bytes.NewReader(body)),
	}
}

const maxUpstreamErrorLogBytes = 4096

var (
	upstreamLogBearerPattern = regexp.MustCompile(`(?i)(bearer\s+)[^\s"']+`)
	upstreamLogSecretPattern = regexp.MustCompile(`(?i)((?:"?(?:api[_-]?key|token|secret|password|authorization|cookie)"?\s*[=:]\s*))(?:"[^"]*"|'[^']*'|[^\s,;}]+)`)
)

func upstreamRequestID(header http.Header) string {
	for _, key := range []string{"X-Request-ID", "X-Correlation-ID", "Request-ID"} {
		if value := strings.TrimSpace(header.Get(key)); value != "" {
			return value
		}
	}
	return ""
}

func upstreamErrorBodyForLog(body []byte) string {
	truncated := len(body) > maxUpstreamErrorLogBytes
	if truncated {
		body = body[:maxUpstreamErrorLogBytes]
	}
	value := strings.ToValidUTF8(string(body), "?")
	var payload any
	if !truncated && json.Unmarshal(body, &payload) == nil {
		if encoded, err := json.Marshal(redactUpstreamLogValue(payload)); err == nil {
			value = string(encoded)
		}
	}
	value = redactUpstreamLogText(value)
	value = strings.Join(strings.Fields(value), " ")
	if truncated {
		value += " ... [truncated]"
	}
	return value
}

func redactUpstreamLogValue(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(typed))
		for key, item := range typed {
			if isUpstreamLogSecretKey(key) {
				out[key] = "[redacted]"
			} else {
				out[key] = redactUpstreamLogValue(item)
			}
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for index, item := range typed {
			out[index] = redactUpstreamLogValue(item)
		}
		return out
	case string:
		return redactUpstreamLogText(typed)
	default:
		return value
	}
}

func redactUpstreamLogText(value string) string {
	value = upstreamLogBearerPattern.ReplaceAllString(value, "${1}[redacted]")
	return upstreamLogSecretPattern.ReplaceAllString(value, "${1}[redacted]")
}

func isUpstreamLogSecretKey(key string) bool {
	normalized := strings.ToLower(strings.TrimSpace(key))
	for _, fragment := range []string{"api_key", "apikey", "authorization", "cookie", "password", "secret", "token"} {
		if strings.Contains(normalized, fragment) {
			return true
		}
	}
	return false
}

func compactUpstreamErrorResponse(status int, body []byte, billingURL string) ([]byte, string) {
	code := modelprovider.UpstreamErrorCodeForResponse(status, body)
	if status == http.StatusRequestEntityTooLarge {
		code = modelprovider.RequestTooLarge
	}
	message := modelprovider.FriendlyUpstreamErrorMessage(status, code)
	errorPayload := map[string]string{
		"code":    code,
		"type":    code,
		"message": message,
	}
	normalizedCode := strings.ToLower(strings.TrimSpace(code))
	if (normalizedCode == "insufficient_balance" || normalizedCode == "act-err-0") && strings.TrimSpace(billingURL) != "" {
		billingURL = strings.TrimSpace(billingURL)
		errorPayload["billing_url"] = billingURL
		errorPayload["message"] = fmt.Sprintf("%s\n\n👉 [Recharge your account](%s) to continue.", message, billingURL)
	}
	payload, err := json.Marshal(map[string]any{
		"error": errorPayload,
	})
	if err != nil {
		return []byte(message), "text/plain; charset=utf-8"
	}
	return payload, "application/json; charset=utf-8"
}

// OpenCSGBillingURL returns the billing page for an OpenCSG-backed profile and
// the site used by the authenticated desktop session.
func OpenCSGBillingURL(profile agent.AgentProfile) string {
	provider := strings.ToLower(strings.TrimSpace(profile.Provider))
	modelProviderID := agent.NormalizeModelProviderID(profile.ModelProviderID)
	if modelProviderID != agent.ModelProviderIDOpenCSG &&
		(modelProviderID != "" || (provider != agent.ProviderCSGHub && provider != agent.ProviderOpenCSG)) {
		return ""
	}
	store, err := auth.DefaultStore()
	if err != nil {
		return ""
	}
	status, err := store.Status()
	if err != nil || !status.Authenticated {
		return ""
	}
	baseURL := strings.TrimRight(strings.TrimSpace(status.OpenCSGBaseURL), "/")
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Host == "" || parsed.User != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") {
		return ""
	}
	return baseURL + "/settings/billing"
}

func responsesAPIUnsupported(status int, body []byte) bool {
	return modelprovider.ResponsesEndpointUnsupported(status, body)
}

func responsesAPITransientFallbackStatus(profile agent.AgentProfile, status int) bool {
	if status < http.StatusInternalServerError || status > 599 {
		return false
	}
	switch strings.TrimSpace(profile.Provider) {
	case agent.ProviderClaudeCode:
		return true
	default:
		return false
	}
}

func responsesReasoningInputUnsupportedError(status int, body []byte) bool {
	if status != http.StatusBadRequest && status != http.StatusUnprocessableEntity {
		return false
	}
	text := strings.ToLower(string(body))
	return strings.Contains(text, "input.reasoning") &&
		(strings.Contains(text, "unsupported_feature") || strings.Contains(text, "unsupported feature") || strings.Contains(text, "unsupported"))
}

const responsesUnsupportedTTL = time.Minute

func (s *Service) responsesAPIUnsupportedCached(profile agent.AgentProfile, baseURL string) bool {
	key := responsesCapabilityKey(profile, baseURL)
	s.responsesCapabilityMu.Lock()
	defer s.responsesCapabilityMu.Unlock()
	expiresAt, ok := s.responsesUnsupported[key]
	if ok && !time.Now().Before(expiresAt) {
		delete(s.responsesUnsupported, key)
		return false
	}
	return ok
}

func (s *Service) markResponsesAPIUnsupported(profile agent.AgentProfile, baseURL string) {
	key := responsesCapabilityKey(profile, baseURL)
	s.responsesCapabilityMu.Lock()
	defer s.responsesCapabilityMu.Unlock()
	s.responsesUnsupported[key] = time.Now().Add(responsesUnsupportedTTL)
}

func (s *Service) responsesReasoningInputUnsupportedCached(profile agent.AgentProfile, baseURL string) bool {
	key := responsesCapabilityKey(profile, baseURL)
	s.responsesCapabilityMu.Lock()
	defer s.responsesCapabilityMu.Unlock()
	_, ok := s.responsesReasoningUnsupported[key]
	return ok
}

func (s *Service) markResponsesReasoningInputUnsupported(profile agent.AgentProfile, baseURL string) {
	key := responsesCapabilityKey(profile, baseURL)
	s.responsesCapabilityMu.Lock()
	defer s.responsesCapabilityMu.Unlock()
	if s.responsesReasoningUnsupported == nil {
		s.responsesReasoningUnsupported = make(map[string]struct{})
	}
	s.responsesReasoningUnsupported[key] = struct{}{}
}

func responsesCapabilityKey(profile agent.AgentProfile, baseURL string) string {
	return strings.TrimSpace(profile.Provider) + "\x00" + strings.TrimRight(strings.TrimSpace(baseURL), "/") + "\x00" + strings.TrimSpace(profile.ModelID)
}

func responsesPayloadToChatPayload(payload map[string]any) (map[string]any, error) {
	if responsesPayloadHasToolSemantics(payload) {
		return nil, fmt.Errorf("this request contains Responses tool definitions or tool-use history that cannot be preserved by text-only Chat Completions; select a provider/model with native Responses tool support")
	}

	messages := make([]map[string]any, 0, 4)
	if instructions := strings.TrimSpace(stringValue(payload["instructions"])); instructions != "" {
		messages = append(messages, map[string]any{"role": "system", "content": instructions})
	}
	switch input := payload["input"].(type) {
	case string:
		if strings.TrimSpace(input) != "" {
			messages = append(messages, map[string]any{"role": "user", "content": input})
		}
	case []any:
		for _, item := range input {
			message, ok := responseInputItemToChatMessage(item)
			if ok {
				messages = append(messages, message)
			}
		}
	case nil:
	default:
		text := strings.TrimSpace(stringValue(input))
		if text != "" {
			messages = append(messages, map[string]any{"role": "user", "content": text})
		}
	}
	if len(messages) == 0 {
		return nil, fmt.Errorf("responses input is required for chat fallback")
	}

	chatPayload := map[string]any{"messages": messages}
	copyResponsesOptionToChat(payload, chatPayload, "stream", "stream")
	copyResponsesOptionToChat(payload, chatPayload, "temperature", "temperature")
	copyResponsesOptionToChat(payload, chatPayload, "top_p", "top_p")
	copyResponsesOptionToChat(payload, chatPayload, "presence_penalty", "presence_penalty")
	copyResponsesOptionToChat(payload, chatPayload, "frequency_penalty", "frequency_penalty")
	copyResponsesOptionToChat(payload, chatPayload, "stop", "stop")
	copyResponsesOptionToChat(payload, chatPayload, "seed", "seed")
	copyResponsesOptionToChat(payload, chatPayload, "response_format", "response_format")
	copyResponsesOptionToChat(payload, chatPayload, "user", "user")
	copyResponsesOptionToChat(payload, chatPayload, "max_output_tokens", "max_tokens")
	return chatPayload, nil
}

func responsesPayloadHasToolSemantics(payload map[string]any) bool {
	// Advertising tools changes what the model may do even before the first
	// invocation. A text-only fallback must not silently discard this contract.
	if payloadValuePresent(payload["tools"]) {
		return true
	}
	if toolChoiceRequestsTools(payload["tool_choice"]) {
		return true
	}
	return responseValueHasToolSemantics(payload["input"])
}

func toolChoiceRequestsTools(value any) bool {
	switch v := value.(type) {
	case nil:
		return false
	case string:
		text := strings.ToLower(strings.TrimSpace(v))
		return text != "" && text != "none" && text != "auto"
	case map[string]any:
		if len(v) == 0 {
			return false
		}
		if len(v) == 1 && strings.EqualFold(strings.TrimSpace(stringValue(v["type"])), "none") {
			return false
		}
		return true
	default:
		return payloadValuePresent(v)
	}
}

func responseValueHasToolSemantics(value any) bool {
	switch v := value.(type) {
	case []any:
		for _, item := range v {
			if responseValueHasToolSemantics(item) {
				return true
			}
		}
	case []map[string]any:
		for _, item := range v {
			if responseValueHasToolSemantics(item) {
				return true
			}
		}
	case map[string]any:
		itemType := strings.ToLower(strings.TrimSpace(stringValue(v["type"])))
		switch {
		case strings.Contains(itemType, "tool"),
			itemType == "namespace",
			itemType == "function_call",
			itemType == "function_call_output",
			strings.HasSuffix(itemType, "_call"),
			strings.HasSuffix(itemType, "_call_output"):
			return true
		}
		if strings.EqualFold(strings.TrimSpace(stringValue(v["role"])), "tool") {
			return true
		}
		for _, key := range []string{"tool_calls", "function_call", "tool_call_id"} {
			if payloadValuePresent(v[key]) {
				return true
			}
		}
		if payloadValuePresent(v["call_id"]) && payloadValuePresent(v["output"]) {
			return true
		}
		for _, item := range v {
			if responseValueHasToolSemantics(item) {
				return true
			}
		}
	}
	return false
}

func payloadValuePresent(value any) bool {
	switch v := value.(type) {
	case nil:
		return false
	case string:
		return strings.TrimSpace(v) != ""
	case bool:
		return v
	case []any:
		return len(v) > 0
	case []map[string]any:
		return len(v) > 0
	case map[string]any:
		return len(v) > 0
	default:
		return true
	}
}

func responseInputItemToChatMessage(item any) (map[string]any, bool) {
	switch value := item.(type) {
	case string:
		if strings.TrimSpace(value) == "" {
			return nil, false
		}
		return map[string]any{"role": "user", "content": value}, true
	case map[string]any:
		role := normalizeChatFallbackRole(stringValue(value["role"]))
		if role == "" {
			role = "user"
		}
		content := responseContentToText(value["content"])
		if strings.TrimSpace(content) == "" {
			content = responseContentToText(value["text"])
		}
		if strings.TrimSpace(content) == "" {
			return nil, false
		}
		return map[string]any{"role": role, "content": content}, true
	default:
		text := responseContentToText(value)
		if strings.TrimSpace(text) == "" {
			return nil, false
		}
		return map[string]any{"role": "user", "content": text}, true
	}
}

func normalizeChatFallbackRole(role string) string {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case "developer", "latest_reminder", "system":
		return "system"
	case "user", "assistant", "tool":
		return strings.ToLower(strings.TrimSpace(role))
	default:
		return "user"
	}
}

func responseContentToText(content any) string {
	switch value := content.(type) {
	case string:
		return value
	case []any:
		var b strings.Builder
		for _, part := range value {
			text := responseContentToText(part)
			if text != "" {
				b.WriteString(text)
			}
		}
		return b.String()
	case map[string]any:
		if text := stringValue(value["text"]); text != "" {
			return text
		}
		if text := stringValue(value["content"]); text != "" {
			return text
		}
		return ""
	default:
		return stringValue(value)
	}
}

func copyResponsesOptionToChat(src, dst map[string]any, srcKey, dstKey string) {
	value, ok := src[srcKey]
	if !ok || value == nil {
		return
	}
	if _, exists := dst[dstKey]; exists {
		return
	}
	dst[dstKey] = value
}

func chatCompletionResponseToResponses(body []byte, fallbackModel string) ([]byte, error) {
	var chat struct {
		ID      string         `json:"id"`
		Created int64          `json:"created"`
		Model   string         `json:"model"`
		Choices []chatChoice   `json:"choices"`
		Usage   map[string]any `json:"usage,omitempty"`
	}
	if err := json.Unmarshal(body, &chat); err != nil {
		return nil, err
	}
	text := ""
	if len(chat.Choices) > 0 {
		text = responseContentToText(chat.Choices[0].Message["content"])
	}
	model := strings.TrimSpace(chat.Model)
	if model == "" {
		model = fallbackModel
	}
	response := completedResponsesPayload(responseID(chat.ID), model, chat.Created, text, chat.Usage)
	return json.Marshal(response)
}

type chatChoice struct {
	Message      map[string]any `json:"message"`
	Delta        map[string]any `json:"delta"`
	FinishReason any            `json:"finish_reason"`
}

func completedResponsesPayload(id, model string, created int64, text string, usage map[string]any) map[string]any {
	if id == "" {
		id = responseID("")
	}
	if created == 0 {
		created = time.Now().Unix()
	}
	messageID := id + "_msg"
	item := map[string]any{
		"id":     messageID,
		"type":   "message",
		"status": "completed",
		"role":   "assistant",
		"content": []map[string]any{
			{
				"type":        "output_text",
				"text":        text,
				"annotations": []any{},
			},
		},
	}
	response := map[string]any{
		"id":          id,
		"object":      "response",
		"created_at":  created,
		"status":      "completed",
		"model":       model,
		"output":      []map[string]any{item},
		"output_text": text,
	}
	if len(usage) > 0 {
		response["usage"] = modelusage.Responses(usage)
	}
	return response
}

func streamChatCompletionAsResponse(resp *http.Response, fallbackModel string) *UpstreamResponse {
	reader, writer := io.Pipe()
	go func() {
		defer resp.Body.Close()
		err := writeChatCompletionStreamAsResponse(writer, resp.Body, fallbackModel)
		_ = writer.CloseWithError(err)
	}()
	header := make(http.Header)
	header.Set("Content-Type", "text/event-stream")
	header.Set("Cache-Control", "no-cache")
	return &UpstreamResponse{
		StatusCode: http.StatusOK,
		Header:     header,
		Body:       reader,
	}
}

func writeChatCompletionStreamAsResponse(w io.Writer, r io.Reader, fallbackModel string) error {
	const maxChatEventBytes = 1024 * 1024
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), maxChatEventBytes)
	responseIDValue := responseID("")
	messageID := responseIDValue + "_msg"
	model := fallbackModel
	created := time.Now().Unix()
	var text strings.Builder
	started := false
	completed := false
	var usage map[string]any

	ensureStarted := func() error {
		if started {
			return nil
		}
		started = true
		if err := writeSSE(w, "response.created", map[string]any{
			"type":     "response.created",
			"response": inProgressResponsePayload(responseIDValue, model, created),
		}); err != nil {
			return err
		}
		if err := writeSSE(w, "response.output_item.added", map[string]any{
			"type":         "response.output_item.added",
			"output_index": 0,
			"item": map[string]any{
				"id":      messageID,
				"type":    "message",
				"status":  "in_progress",
				"role":    "assistant",
				"content": []any{},
			},
		}); err != nil {
			return err
		}
		return writeSSE(w, "response.content_part.added", map[string]any{
			"type":          "response.content_part.added",
			"item_id":       messageID,
			"output_index":  0,
			"content_index": 0,
			"part": map[string]any{
				"type":        "output_text",
				"text":        "",
				"annotations": []any{},
			},
		})
	}
	complete := func() error {
		if completed {
			return nil
		}
		completed = true
		fullText := text.String()
		if err := ensureStarted(); err != nil {
			return err
		}
		if err := writeSSE(w, "response.output_text.done", map[string]any{
			"type":          "response.output_text.done",
			"item_id":       messageID,
			"output_index":  0,
			"content_index": 0,
			"text":          fullText,
		}); err != nil {
			return err
		}
		item := completedResponseItem(messageID, fullText)
		if err := writeSSE(w, "response.content_part.done", map[string]any{
			"type":          "response.content_part.done",
			"item_id":       messageID,
			"output_index":  0,
			"content_index": 0,
			"part":          item["content"].([]map[string]any)[0],
		}); err != nil {
			return err
		}
		if err := writeSSE(w, "response.output_item.done", map[string]any{
			"type":         "response.output_item.done",
			"output_index": 0,
			"item":         item,
		}); err != nil {
			return err
		}
		return writeSSE(w, "response.completed", map[string]any{
			"type":     "response.completed",
			"response": completedResponsesPayload(responseIDValue, model, created, fullText, usage),
		})
	}

	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if !bytes.HasPrefix(line, []byte("data:")) {
			continue
		}
		line, err := readChatDataLine(scanner, line, maxChatEventBytes)
		if err != nil {
			return err
		}
		data := bytes.TrimSpace(line[len("data:"):])
		if len(data) == 0 {
			continue
		}
		if bytes.Equal(data, []byte("[DONE]")) {
			if err := complete(); err != nil {
				return err
			}
			continue
		}
		if code, isUpstreamError := modelprovider.UpstreamError(data); isUpstreamError {
			if code == "" {
				code = "upstream_unavailable"
			}
			return writeResponsesStreamError(w, code)
		}
		var chunk struct {
			ID      string         `json:"id"`
			Created int64          `json:"created"`
			Model   string         `json:"model"`
			Choices []chatChoice   `json:"choices"`
			Usage   map[string]any `json:"usage"`
		}
		if err := json.Unmarshal(data, &chunk); err != nil {
			return err
		}
		if chunk.Usage != nil {
			usage = chunk.Usage
		}
		if chunk.ID != "" && strings.HasPrefix(responseIDValue, "resp_csgclaw_") {
			responseIDValue = responseID(chunk.ID)
			messageID = responseIDValue + "_msg"
		}
		if chunk.Created != 0 {
			created = chunk.Created
		}
		if strings.TrimSpace(chunk.Model) != "" {
			model = strings.TrimSpace(chunk.Model)
		}
		for _, choice := range chunk.Choices {
			delta := responseContentToText(choice.Delta["content"])
			if delta != "" {
				if err := ensureStarted(); err != nil {
					return err
				}
				text.WriteString(delta)
				if err := writeSSE(w, "response.output_text.delta", map[string]any{
					"type":          "response.output_text.delta",
					"item_id":       messageID,
					"output_index":  0,
					"content_index": 0,
					"delta":         delta,
				}); err != nil {
					return err
				}
			}
			// A usage-only chunk can follow finish_reason; finalize on [DONE]
			// or EOF so the response includes the final accounting snapshot.
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	if !completed {
		return complete()
	}
	return nil
}

func inProgressResponsePayload(id, model string, created int64) map[string]any {
	if created == 0 {
		created = time.Now().Unix()
	}
	return map[string]any{
		"id":         id,
		"object":     "response",
		"created_at": created,
		"status":     "in_progress",
		"model":      model,
		"output":     []any{},
	}
}

func completedResponseItem(messageID, text string) map[string]any {
	return map[string]any{
		"id":     messageID,
		"type":   "message",
		"status": "completed",
		"role":   "assistant",
		"content": []map[string]any{
			{
				"type":        "output_text",
				"text":        text,
				"annotations": []any{},
			},
		},
	}
}

func writeSSE(w io.Writer, event string, payload map[string]any) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, data); err != nil {
		return err
	}
	if flusher, ok := w.(interface{ Flush() error }); ok {
		return flusher.Flush()
	}
	return nil
}

func responseID(id string) string {
	id = strings.TrimSpace(id)
	if id == "" {
		return identity.NewID("resp_csgclaw_")
	}
	if strings.HasPrefix(id, "resp_") {
		return id
	}
	return "resp_" + id
}

func stringValue(value any) string {
	switch v := value.(type) {
	case string:
		return v
	case fmt.Stringer:
		return v.String()
	default:
		return ""
	}
}

func payloadBool(value any) bool {
	switch v := value.(type) {
	case bool:
		return v
	case string:
		return strings.EqualFold(strings.TrimSpace(v), "true")
	default:
		return false
	}
}

func applyReasoningEffortDefault(payload map[string]any, defaultEffort string) {
	defaultEffort = config.NormalizeReasoningEffort(defaultEffort)
	if config.UsesModelReasoningDefault(defaultEffort) {
		return
	}
	if defaultEffort == config.ReasoningEffortNone {
		payload["reasoning_effort"] = config.ReasoningEffortNone
		return
	}
	if value, ok := payload["reasoning_effort"]; ok {
		if text, ok := value.(string); ok && strings.TrimSpace(text) != "" {
			return
		}
		if value != nil {
			return
		}
	}
	payload["reasoning_effort"] = defaultEffort
}

func includeStreamUsage(payload map[string]any) {
	if payloadBool(payload["stream"]) {
		options, _ := payload["stream_options"].(map[string]any)
		if options == nil {
			options = map[string]any{}
		}
		options["include_usage"] = true
		payload["stream_options"] = options
	}
}

func mergeProfilePayload(payload map[string]any, profile agent.AgentProfile) {
	payload["model"] = strings.TrimSpace(profile.ModelID)
	includeStreamUsage(payload)
	applyReasoningEffortDefault(payload, profile.ReasoningEffort)
	for key, value := range profile.RequestOptions {
		key = strings.TrimSpace(key)
		if key == "" || strings.EqualFold(key, "model") {
			continue
		}
		if _, exists := payload[key]; exists {
			continue
		}
		payload[key] = value
	}
	applyProviderPayloadConstraints(payload, profile)
	if !profile.EnableFastMode {
		return
	}
	switch profile.Provider {
	case agent.ProviderClaudeCode:
		if _, exists := payload["speed"]; !exists {
			payload["speed"] = "fast"
		}
	default:
		if _, exists := payload["service_tier"]; !exists {
			payload["service_tier"] = "priority"
		}
	}
}

// Codex can replay an already executed Scion call with two room_id fields.
// The gateway rejects the entire turn. Keep the last value as the tool did,
// without changing live calls, tool results or unrelated histories.
func normalizeScionReplay(payload map[string]any) {
	input, _ := payload["input"].([]any)
	for _, raw := range input {
		item, _ := raw.(map[string]any)
		name, _ := item["name"].(string)
		if item["type"] != "function_call" || !strings.HasPrefix(strings.TrimPrefix(name, "mcp__csgclaw__"), "room_scion_") {
			continue
		}
		args, _ := item["arguments"].(string)
		if strings.Count(args, `"room_id"`) < 2 {
			continue
		}
		var fields map[string]json.RawMessage
		if json.Unmarshal([]byte(args), &fields) == nil && fields["room_id"] != nil {
			if fixed, err := json.Marshal(fields); err == nil {
				item["arguments"] = string(fixed)
			}
		}
	}
}

func mergeResponsesPayload(payload map[string]any, profile agent.AgentProfile) imageHistoryStats {
	input, _ := payload["input"].([]any)
	history := trimDesktopHistory(input)
	payload["model"] = strings.TrimSpace(profile.ModelID)
	if isOpenCSGGateway(profile) {
		normalizeScionReplay(payload)
	}
	for key, value := range profile.RequestOptions {
		key = strings.TrimSpace(key)
		if key == "" || strings.EqualFold(key, "model") || strings.EqualFold(key, "reasoning_effort") {
			continue
		}
		if _, exists := payload[key]; exists {
			continue
		}
		payload[key] = value
	}
	applyResponsesProviderPayloadConstraints(payload, profile)
	if _, exists := payload["service_tier"]; profile.EnableFastMode && !exists {
		payload["service_tier"] = "priority"
	}
	return history
}

func applyProviderPayloadConstraints(payload map[string]any, profile agent.AgentProfile) {
	switch profile.Provider {
	case agent.ProviderCodex:
		payload["store"] = false
	}
}

func applyResponsesProviderPayloadConstraints(payload map[string]any, profile agent.AgentProfile) {
	applyProviderPayloadConstraints(payload, profile)
	if endpoint, err := url.Parse(strings.TrimSpace(profile.BaseURL)); err == nil &&
		strings.HasSuffix(strings.ToLower(endpoint.Hostname()), ".xiaomimimo.com") {
		// The official MiMo Codex profile uses freeform tool mode with hosted web search disabled.
		if tools, ok := payload["tools"].([]any); ok {
			supported := make([]any, 0, len(tools))
			for _, tool := range tools {
				entry, _ := tool.(map[string]any)
				switch stringValue(entry["type"]) {
				case "web_search", "web_search_preview":
					continue
				}
				supported = append(supported, tool)
			}
			payload["tools"] = supported
		}
	}
	caps := modelcap.ForProviderModel(profile.Provider, profile.ModelID)
	if caps.ResponsesReasoningInputKnown && !caps.SupportsResponsesReasoningInput {
		logResponsesReasoningInputRemoved(profile, stripResponsesInputReasoning(payload), "known_unsupported")
	}
}

func stripResponsesInputReasoning(payload map[string]any) int {
	if payload == nil {
		return 0
	}
	input, ok := payload["input"]
	if !ok {
		return 0
	}
	filtered, removed := stripResponsesReasoningItems(input)
	if removed == 0 {
		return 0
	}
	payload["input"] = filtered
	return removed
}

func stripResponsesReasoningItems(input any) (any, int) {
	switch items := input.(type) {
	case []any:
		filtered := make([]any, 0, len(items))
		removed := 0
		for _, item := range items {
			if responseInputItemIsReasoning(item) {
				removed++
				continue
			}
			filtered = append(filtered, item)
		}
		if removed == 0 {
			return input, 0
		}
		return filtered, removed
	case []map[string]any:
		filtered := make([]map[string]any, 0, len(items))
		removed := 0
		for _, item := range items {
			if responseInputItemIsReasoning(item) {
				removed++
				continue
			}
			filtered = append(filtered, item)
		}
		if removed == 0 {
			return input, 0
		}
		return filtered, removed
	default:
		return input, 0
	}
}

func logResponsesReasoningInputRemoved(profile agent.AgentProfile, removed int, reason string) {
	if removed == 0 {
		return
	}
	slog.Debug("llm bridge removed unsupported responses reasoning input",
		"provider", strings.TrimSpace(profile.Provider),
		"model", strings.TrimSpace(profile.ModelID),
		"removed_items", removed,
		"reason", reason,
	)
}

func responseInputItemIsReasoning(item any) bool {
	obj, ok := item.(map[string]any)
	if !ok {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(stringValue(obj["type"])), "reasoning")
}

func (s *Service) agentProfileWebsocketTarget(ctx context.Context, profile agent.AgentProfile) (string, string, error) {
	switch profile.Provider {
	case agent.ProviderCodex:
		if err := ensureCLIProxyAuthenticated(ctx, profile.Provider); err != nil {
			return "", "", err
		}
		if _, err := embeddedCLIProxyProviderBaseURL(ctx, profile.Provider); err != nil {
			return "", "", &HTTPError{Status: http.StatusBadGateway, Message: fmt.Sprintf("embedded cliproxy unavailable: %v", err)}
		}
		baseURL, err := embeddedCLIProxyBaseURL(ctx)
		if err != nil {
			return "", "", &HTTPError{Status: http.StatusBadGateway, Message: fmt.Sprintf("embedded cliproxy unavailable: %v", err)}
		}
		return strings.TrimRight(baseURL, "/") + "/v1", cliproxy.LocalAPIKey, nil
	case agent.ProviderClaudeCode:
		return s.agentProfileTarget(ctx, profile)
	case agent.ProviderCSGHub:
		return csghubAIGatewayTarget(ctx, s.client)
	default:
		return agent.ProfileBaseURL(profile), agent.ProfileAPIKey(profile), nil
	}
}

func (s *Service) agentProfileTarget(ctx context.Context, profile agent.AgentProfile) (string, string, error) {
	switch profile.Provider {
	case agent.ProviderCodex, agent.ProviderClaudeCode:
		if err := ensureCLIProxyAuthenticated(ctx, profile.Provider); err != nil {
			return "", "", err
		}
		baseURL, err := embeddedCLIProxyProviderBaseURL(ctx, profile.Provider)
		if err != nil {
			return "", "", &HTTPError{Status: http.StatusBadGateway, Message: fmt.Sprintf("embedded cliproxy unavailable: %v", err)}
		}
		return baseURL, cliproxy.LocalAPIKey, nil
	case agent.ProviderCSGHub:
		return csghubAIGatewayTarget(ctx, s.client)
	default:
		return agent.ProfileBaseURL(profile), agent.ProfileAPIKey(profile), nil
	}
}

func csghubAIGatewayTarget(ctx context.Context, client *http.Client) (string, string, error) {
	store, err := auth.DefaultStore()
	if err != nil {
		return "", "", &HTTPError{Status: http.StatusBadGateway, Message: fmt.Sprintf("csghub auth unavailable: %v", err)}
	}
	baseURL, apiKey, ok, err := store.EnsureAIGatewayCredentials(ctx, client)
	if errors.Is(err, auth.ErrGatewayLoginRequired) {
		return "", "", &HTTPError{Status: http.StatusUnauthorized, Message: auth.ErrGatewayLoginRequired.Error()}
	}
	if err != nil {
		return "", "", &HTTPError{Status: http.StatusBadGateway, Message: fmt.Sprintf("csghub auth unavailable: %v", err)}
	}
	if !ok {
		return "", "", &HTTPError{Status: http.StatusUnauthorized, Message: "csghub login is required"}
	}
	return baseURL, apiKey, nil
}

func (s *Service) retryOpenCSGKey(ctx context.Context, baseURL, rejected string) (string, error) {
	s.openCSGCredentialRefreshMu.Lock()
	defer s.openCSGCredentialRefreshMu.Unlock()
	store, err := auth.DefaultStore()
	if err != nil {
		return "", err
	}
	return store.RetryAIGatewayKey(ctx, s.client, baseURL, rejected)
}

func ensureCLIProxyAuthenticated(ctx context.Context, provider string) error {
	status, err := embeddedCLIProxyAuthStatus(ctx, provider)
	if err != nil {
		return &HTTPError{Status: http.StatusBadGateway, Message: fmt.Sprintf("embedded cliproxy auth unavailable: %v", err)}
	}
	if status.Authenticated {
		return nil
	}
	message := strings.TrimSpace(status.Message)
	if message == "" {
		message = fmt.Sprintf("%s auth is required. Connect this provider in the CSGClaw UI.", provider)
	}
	return &HTTPError{
		Status:   http.StatusConflict,
		Code:     "auth_required",
		Provider: provider,
		Message:  message,
	}
}

func responsesWebsocketURL(baseURL string) (string, error) {
	u, err := url.Parse(strings.TrimRight(strings.TrimSpace(baseURL), "/") + "/responses")
	if err != nil {
		return "", fmt.Errorf("parse upstream responses websocket url: %w", err)
	}
	switch u.Scheme {
	case "http":
		u.Scheme = "ws"
	case "https":
		u.Scheme = "wss"
	case "ws", "wss":
	default:
		return "", fmt.Errorf("upstream responses websocket url must use http, https, ws, or wss")
	}
	if u.Host == "" {
		return "", fmt.Errorf("upstream responses websocket url host is required")
	}
	return u.String(), nil
}

func websocketUpstreamHeaders(in http.Header, apiKey string, profileHeaders map[string]string) http.Header {
	out := make(http.Header)
	for key, values := range in {
		if skipWebsocketForwardHeader(key) {
			continue
		}
		for _, value := range values {
			out.Add(key, value)
		}
	}
	if apiKey != "" {
		out.Set("Authorization", "Bearer "+apiKey)
	}
	for key, value := range profileHeaders {
		key = strings.TrimSpace(key)
		if key == "" || skipWebsocketForwardHeader(key) || strings.EqualFold(key, "authorization") {
			continue
		}
		out.Set(key, value)
	}
	return out
}

func skipWebsocketForwardHeader(key string) bool {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "host", "connection", "upgrade", "sec-websocket-key", "sec-websocket-version", "sec-websocket-extensions", "sec-websocket-protocol", "content-length":
		return true
	default:
		return false
	}
}

type responsesWebsocketPayloadRewriter func(int, []byte) ([]byte, imageHistoryStats)

func rewriteResponsesWebsocketClientPayload(payload []byte, profile agent.AgentProfile) ([]byte, imageHistoryStats) {
	var message map[string]any
	if err := json.Unmarshal(payload, &message); err != nil {
		return payload, imageHistoryStats{}
	}
	messageType := strings.TrimSpace(stringValue(message["type"]))
	if messageType != "" && !strings.EqualFold(messageType, "response.create") {
		return payload, imageHistoryStats{}
	}

	target := message
	if response, ok := message["response"].(map[string]any); ok {
		target = response
	}
	history := mergeResponsesPayload(target, profile)

	rewritten, err := json.Marshal(message)
	if err != nil {
		return payload, imageHistoryStats{}
	}
	return rewritten, history
}

func proxyResponsesWebsocket(ctx context.Context, downstream, upstream *websocket.Conn, rewriteClientPayload responsesWebsocketPayloadRewriter, gate *gatewaySocket, diagnosticObservers ...*websocketDiagnostics) error {
	errCh := make(chan error, 2)
	pump := func(dst, src *websocket.Conn, rewrite responsesWebsocketPayloadRewriter, upstreamDirection bool) {
		for {
			messageType, payload, err := src.ReadMessage()
			if err != nil {
				errCh <- err
				return
			}

			original := payload
			var history imageHistoryStats
			if rewrite != nil {
				payload, history = rewrite(messageType, payload)
			}
			if err := gate.frame(messageType, payload, upstreamDirection); err != nil {
				errCh <- err
				return
			}
			for _, observer := range diagnosticObservers {
				if upstreamDirection {
					observer.request(messageType, original, payload, history)
				} else {
					observer.response(messageType, payload)
				}
			}
			if err := dst.WriteMessage(messageType, payload); err != nil {
				errCh <- err
				return
			}
		}
	}

	go pump(upstream, downstream, rewriteClientPayload, true)
	go pump(downstream, upstream, nil, false)

	select {
	case <-ctx.Done():
		_ = downstream.Close()
		_ = upstream.Close()
		return nil
	case err := <-errCh:
		_ = downstream.Close()
		_ = upstream.Close()
		if websocketCloseIsNormal(err) {
			return nil
		}
		return err
	}
}

func writeResponsesWebsocketClose(conn *websocket.Conn, code int, message string) {
	if conn == nil {
		return
	}
	deadline := time.Now().Add(time.Second)
	_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, message), deadline)
}

func websocketCloseIsNormal(err error) bool {
	if err == nil || errors.Is(err, io.EOF) {
		return true
	}
	return websocket.IsCloseError(err,
		websocket.CloseNormalClosure,
		websocket.CloseGoingAway,
		websocket.CloseNoStatusReceived,
		websocket.CloseAbnormalClosure,
	) || strings.Contains(strings.ToLower(err.Error()), "unexpected eof") ||
		strings.Contains(strings.ToLower(err.Error()), "use of closed network connection")
}
