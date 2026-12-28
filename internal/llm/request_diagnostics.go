package llm

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/diagnostics"
	"csgclaw/internal/modelprovider"
	"csgclaw/internal/modelusage"
	"csgclaw/internal/version"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/trace"
)

type modelExchangeKey struct{}
type modelExchange struct {
	imageHistory imageHistoryStats
	runtimeBytes int

	usageLogger *slog.Logger
	auto        bool
	route       *autoRoute
	recorder    *diagnostics.Recorder
	streamRetry *diagnostics.Record
	attempt     atomic.Uint64
	attemptMu   sync.Mutex
	paths       map[string]struct{}
	id          string
	openCSG     bool
	failure     atomic.Pointer[diagnostics.ModelRequestStatus]
	rootSpan    trace.Span
}
type modelRequestContextKey struct{}
type modelRequestContext struct{ id, agent, provider, model, runtimeModel string }
type nativeRequestContextKey struct{}
type nativeRequestContext struct{ session, turn string }

// Custom API profiles keep their own protocol and credentials. Only the
// scheduler and diagnostics need to know that these requests share a gateway.
func isOpenCSGGateway(profile agent.AgentProfile) bool {
	if usesOpenCSGProtocol(profile) {
		return true
	}
	u, err := url.Parse(profile.BaseURL)
	if err != nil || u.Scheme != "https" || u.User != nil || (u.Port() != "" && u.Port() != "443") {
		return false
	}
	switch strings.ToLower(u.Hostname()) {
	case "openeast.opencsg.com", "qa.opencsg.com", "opencsg.com", "www.opencsg.com":
		return strings.HasPrefix(strings.TrimRight(u.EscapedPath(), "/")+"/", "/aigateway/")
	}
	return false
}

func usesOpenCSGProtocol(profile agent.AgentProfile) bool {
	if agent.NormalizeModelProviderID(profile.ModelProviderID) == agent.ModelProviderIDOpenCSG || profile.Provider == agent.ProviderCSGHub || profile.Provider == agent.ProviderOpenCSG {
		return true
	}
	endpoint, err := url.Parse(profile.BaseURL)
	if err != nil {
		return false
	}
	switch strings.ToLower(endpoint.Hostname()) {
	case "ai.space.opencsg.com", "aigateway.opencsg.com", "aigateway.opencsg-stg.com":
		return true
	}
	return false
}

func WithNativeRequestMetadata(ctx context.Context, session, turn string) context.Context {
	if len(session) > 256 || len(turn) > 256 {
		return ctx
	}
	return context.WithValue(ctx, nativeRequestContextKey{}, nativeRequestContext{session, turn})
}

func (s *Service) withModelRequestContext(ctx context.Context, agentID string, profile agent.AgentProfile, body []byte) context.Context {
	var input struct {
		Model string `json:"model"`
	}
	_ = json.Unmarshal(body, &input)
	provider := profile.ModelProviderID
	if provider == "" {
		provider = profile.Provider
	}
	metadata := modelRequestContext{rand.Text(), agentID, provider, profile.ModelID, input.Model}
	diagnostics.TurnFailureFrom(ctx).Begin(metadata.id)
	secrets := []string{profile.APIKey}
	for key, value := range profile.Headers {
		if strings.Contains(strings.ToLower(key), "key") || strings.Contains(strings.ToLower(key), "token") || strings.EqualFold(key, "Authorization") {
			secrets = append(secrets, value)
		}
	}
	openCSG := isOpenCSGGateway(profile)
	var rootSpan trace.Span
	if openCSG && modelTraceID(ctx) == "" {
		ctx, rootSpan = s.gatewayTracer.Tracer("csgclaw/llm").Start(ctx, "OpenCSG model request")
	}
	exchange := &modelExchange{
		usageLogger: slog.Default(),
		auto:        profile.ModelID == modelprovider.OpenCSGAutoModel && profile.UsesOpenCSGAIGateway(),
		recorder:    diagnostics.NewRecorder(ctx, secrets...), id: metadata.id,
		openCSG:  openCSG,
		rootSpan: rootSpan,
	}
	exchange.recorder.Capture("model.runtime_request", map[string]any{"request_id": metadata.id, "ingress_request_id": diagnostics.IngressID(ctx), "agent_id": agentID, "provider": provider, "model": profile.ModelID, "body": json.RawMessage(body)})
	ctx = context.WithValue(ctx, modelExchangeKey{}, exchange)
	ctx = diagnostics.WithRequestModel(ctx, profile.ModelID)
	return context.WithValue(ctx, modelRequestContextKey{}, metadata)
}

// Keep only request shape and identities. Prompts, tool arguments, schemas and
// authentication headers must never enter the request summary.
func modelRequestLogAttrs(req *http.Request) []any {
	if req == nil {
		return nil
	}
	metadata, _ := req.Context().Value(modelRequestContextKey{}).(modelRequestContext)
	native, _ := req.Context().Value(nativeRequestContextKey{}).(nativeRequestContext)
	attrs := []any{"request_id", metadata.id, "agent_id", metadata.agent, "model_provider", metadata.provider, "model", metadata.model, "runtime_model", metadata.runtimeModel, "operation", req.URL.Path, "upstream_host", req.URL.Host, "request_bytes", req.ContentLength, "app_version", version.Version, "app_commit", version.Commit}
	if req.Context().Value(titleRequestKey{}) == true {
		attrs = append(attrs, "purpose", "task_title")
	}
	if exchange, _ := req.Context().Value(modelExchangeKey{}).(*modelExchange); exchange != nil {
		attrs = append(attrs, "attempt", exchange.attempt.Load())
		if traceID := modelTraceID(req.Context()); exchange.openCSG && traceID != "" {
			attrs = append(attrs, "trace_id", traceID)
		}
	}
	if native.session != "" {
		attrs = append(attrs, "runtime_session_id", native.session, "runtime_turn_id", native.turn)
	}
	if record := diagnostics.Resolve(req.Context()); record != nil {
		snapshot := record.Snapshot()
		attrs = append(attrs, "diagnostic_id", snapshot.ID, "runtime", snapshot.Runtime, "turn_id", snapshot.TurnID)
	}
	if req.GetBody != nil {
		if body, err := req.GetBody(); err == nil {
			var input struct {
				Tools               []json.RawMessage `json:"tools"`
				MaxTokens           json.RawMessage   `json:"max_tokens"`
				MaxCompletionTokens json.RawMessage   `json:"max_completion_tokens"`
				MaxOutputTokens     json.RawMessage   `json:"max_output_tokens"`
				Stream              bool              `json:"stream"`
			}
			err = json.NewDecoder(body).Decode(&input)
			body.Close()
			if err == nil {
				attrs = append(attrs, "tool_count", len(input.Tools), "stream", input.Stream)
				for _, limit := range []struct {
					name string
					raw  json.RawMessage
				}{{"max_tokens", input.MaxTokens}, {"max_completion_tokens", input.MaxCompletionTokens}, {"max_output_tokens", input.MaxOutputTokens}} {
					var value int64
					if len(limit.raw) > 0 && json.Unmarshal(limit.raw, &value) == nil {
						attrs = append(attrs, limit.name, value)
					}
				}
				if len(input.Tools) > 0 {
					encoded, _ := json.Marshal(input.Tools)
					digest := sha256.Sum256(encoded)
					attrs = append(attrs, "tools_sha256", hex.EncodeToString(digest[:]), "tools_bytes", len(encoded))
					for _, raw := range input.Tools {
						var ns struct {
							Type, Name string
							Tools      []json.RawMessage
						}
						if json.Unmarshal(raw, &ns) == nil && ns.Type == "namespace" && ns.Name == "mcp__csgclaw" {
							attrs = append(attrs, "platform_tool_count", len(ns.Tools), "platform_namespace_bytes", len(raw))
							break
						}
					}
				}
			}
		}
	}
	return attrs
}

func logModelTransportFailure(req *http.Request, err error) {
	code := "connection_failed"
	var timeout net.Error
	switch {
	case errors.Is(err, context.Canceled):
		code = "request_cancelled"
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &timeout) && timeout.Timeout():
		code = "upstream_timeout"
	}
	attrs := append(modelRequestLogAttrs(req), "code", code)
	slog.ErrorContext(req.Context(), "model upstream transport failed", attrs...)
}

func logModelRequest(req *http.Request) {
	attrs := modelRequestLogAttrs(req)
	// Synthetic callers without an Agent identity are internal probes.
	metadata, _ := req.Context().Value(modelRequestContextKey{}).(modelRequestContext)
	if strings.TrimSpace(metadata.agent) != "" {
		slog.InfoContext(req.Context(), "model upstream request", attrs...)
	}
}

func captureRuntimeResponse(ctx context.Context, response *UpstreamResponse, err error) (*UpstreamResponse, error) {
	exchange, _ := ctx.Value(modelExchangeKey{}).(*modelExchange)
	if exchange != nil {
		if err != nil || (response != nil && response.StatusCode >= 400) {
			if failure := exchange.failure.Load(); failure != nil {
				reportModelRequestFailure(ctx, *failure)
			}
		}
		if err != nil {
			exchange.recorder.Capture("model.runtime_error", map[string]any{"request_id": exchange.id, "error": err.Error()})
		}
		if response != nil {
			response.Body = diagnostics.ObserveBody(response.Body, exchange.recorder, "model.runtime_response", map[string]any{"request_id": exchange.id, "status": response.StatusCode}, response.Header.Get("Content-Type"))
		}
		if exchange.rootSpan != nil {
			endTraceWithResponse(exchange.rootSpan, response)
		}
	}
	return response, err
}

type usageAttempt struct {
	started  time.Time
	logger   *slog.Logger
	ctx      context.Context
	recorder *diagnostics.Recorder
	secrets  []string
	usageRecord
}

// Only this allowlist reaches the recorder and log handlers.
type usageRecord struct {
	RequestBytes     int64               `json:"request_bytes,omitempty"`
	UploadMS         *int64              `json:"upload_ms,omitempty"`
	ResponseHeaderMS *int64              `json:"response_header_ms,omitempty"`
	AfterUploadMS    *int64              `json:"after_upload_ms,omitempty"`
	OutputMS         *int64              `json:"output_ms,omitempty"`
	DurationMS       int64               `json:"duration_ms"`
	FirstDeltaMS     *int64              `json:"first_delta_ms,omitempty"`
	TurnID           string              `json:"turn_id"`
	RequestID        string              `json:"request_id"`
	Attempt          uint64              `json:"attempt"`
	RetryCount       int                 `json:"retry_count"`
	Role             string              `json:"role"`
	Requested        string              `json:"request_model"`
	Tier             string              `json:"tier"`
	Reported         string              `json:"reported_model,omitempty"`
	ReportedSource   string              `json:"reported_source,omitempty"`
	Routed           string              `json:"routed_model"`
	RoutedSource     string              `json:"routed_source,omitempty"`
	Status           string              `json:"status"`
	Usage            modelusage.Reported `json:"usage"`
	InputTotal       *int64              `json:"input_total,omitempty"`
	CacheRatio       *float64            `json:"cache_ratio,omitempty"`
}

// Text handlers otherwise print pointer addresses for optional counters.
func (r usageRecord) String() string {
	raw, _ := json.Marshal(r)
	return string(raw)
}

// Correlation is intentionally limited to one process lifetime.
var usageTurnKey = []byte(rand.Text())

var routeAlias = regexp.MustCompile(`(?i)^(auto($|[-_./:])|economy$|balanced$|quality$|unknown$)`)
var modelLabel = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:/-]{0,127}$`)

func (a *usageAttempt) safeModel(name string) string {
	if strings.HasPrefix(strings.ToLower(name), "auto:") || !modelLabel.MatchString(name) || strings.Contains(name, "://") || strings.Contains(name, "ses_") || strings.Contains(name, "turn_") || strings.HasPrefix(name, "sk-") || diagnostics.ProtectText(name) != name {
		return "unknown"
	}
	for _, secret := range a.secrets {
		if name == secret || (len(secret) >= 8 && strings.Contains(name, secret)) {
			return "unknown"
		}
	}
	return name
}

func newUsageAttempt(req *http.Request, x *modelExchange, attempt uint64, retries int) *usageAttempt {
	ctx := req.Context()
	meta, _ := ctx.Value(modelRequestContextKey{}).(modelRequestContext)
	native, _ := ctx.Value(nativeRequestContextKey{}).(nativeRequestContext)
	a := &usageAttempt{
		ctx: ctx, recorder: x.recorder, logger: x.usageLogger,
		usageRecord: usageRecord{
			RequestID: x.id, TurnID: x.id, Attempt: attempt, RetryCount: retries,
			Role: "unknown", Tier: "unknown", Requested: "unknown", Routed: "unknown",
		},
	}
	if native.turn == "" {
		if record := diagnostics.Resolve(ctx); record != nil {
			snapshot := record.Snapshot()
			native.session, native.turn = snapshot.RoomID, snapshot.TurnID
		}
	}
	if native.turn != "" {
		mac := hmac.New(sha256.New, usageTurnKey)
		_ = json.NewEncoder(mac).Encode([3]string{meta.agent, native.session, native.turn})
		digest := mac.Sum(nil)
		a.TurnID = hex.EncodeToString(digest[:16])
	}
	if agent.CanonicalID(meta.agent) == agent.ManagerUserID {
		a.Role = "manager"
	} else if meta.agent != "" {
		a.Role = "worker"
	}
	if tier := req.Header.Get(modelprovider.OpenCSGAutoProfileHeader); tier == "balanced" || tier == "quality" || tier == "economy" {
		a.Tier = tier
	}
	a.collectSecrets(req)
	return a
}

func sensitiveModelQuery(key string) bool {
	k := strings.ToLower(key)
	for _, part := range []string{"key", "token", "secret", "auth", "signature", "password", "credential", "session_id", "turn_id", "route_id", "router-session-id", "router-turn-id"} {
		if strings.Contains(k, part) {
			return true
		}
	}
	return false
}

func (a *usageAttempt) collectSecrets(req *http.Request) {
	if req.URL != nil {
		for key, values := range req.URL.Query() {
			if sensitiveModelQuery(key) {
				a.secrets = append(a.secrets, values...)
			}
		}
		if pass, ok := req.URL.User.Password(); ok {
			a.secrets = append(a.secrets, pass)
		}
	}
	for _, cookie := range req.Cookies() {
		a.secrets = append(a.secrets, cookie.Value)
	}
	for k, values := range req.Header {
		key := strings.ToLower(k)
		switch key {
		case "authorization", "proxy-authorization", "cookie", "api-key", "x-api-key", "x-auth-token", "x-access-token", "x-api-token", strings.ToLower(routerSessionHeader), strings.ToLower(routerTurnHeader):
			for _, v := range values {
				a.secrets = append(a.secrets, v)
				if _, credential, ok := strings.Cut(v, " "); ok && strings.HasSuffix(key, "authorization") {
					a.secrets = append(a.secrets, strings.TrimSpace(credential))
				}
			}
		}
	}
}

func (a *usageAttempt) observe(event map[string]any, path string) {
	if model, ok := event["model"].(string); ok {
		a.Reported, a.ReportedSource = a.safeModel(model), path+"model"
	}
	// A model echo and routing session identifiers are not route evidence.
	if model, ok := event["routed_model"].(string); ok {
		a.Routed, a.RoutedSource = "unknown", ""
		name := a.safeModel(model)
		if !routeAlias.MatchString(name) {
			a.Routed, a.RoutedSource = name, path+"routed_model"
		}
	}
	if usage, ok := event["usage"].(map[string]any); ok {
		a.Usage.Observe(usage, path+"usage.")
	}
	if event["error"] != nil || event["status"] == "failed" {
		a.Status = "failed"
	} else if event["status"] == "incomplete" && a.Status == "" {
		a.Status = "incomplete"
	}
}

func (a *usageAttempt) finish(status string) {
	if a.Status == "" {
		a.Status = status
	}
	if !a.started.IsZero() {
		a.DurationMS = time.Since(a.started).Milliseconds()
	}
	if a.FirstDeltaMS != nil {
		ms := a.DurationMS - *a.FirstDeltaMS
		a.OutputMS = &ms
	}
	a.InputTotal = a.Usage.InputTotal()
	a.CacheRatio = a.Usage.CacheRatio()
	a.recorder.Capture("model.usage", a.usageRecord)
	if a.logger != nil {
		a.logger.DebugContext(a.ctx, "model.usage", "observation", a.usageRecord)
	}
}
