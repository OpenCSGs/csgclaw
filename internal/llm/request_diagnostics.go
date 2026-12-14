package llm

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/diagnostics"
	"csgclaw/internal/modelprovider"
	"csgclaw/internal/version"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"

	"go.opentelemetry.io/otel/trace"
)

type modelExchangeKey struct{}
type modelExchange struct {
	recorder *diagnostics.Recorder
	attempt  atomic.Uint64
	id       string
	openCSG  bool
	auto     bool
	failure  atomic.Pointer[diagnostics.ModelRequestStatus]
	rootSpan trace.Span
}
type modelRequestContextKey struct{}
type modelRequestContext struct{ id, agent, provider, model, runtimeModel string }
type nativeRequestContextKey struct{}
type nativeRequestContext struct{ session, turn string }

func isOpenCSGGateway(profile agent.AgentProfile) bool {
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
		auto:     profile.ModelID == modelprovider.OpenCSGAutoModel && profile.UsesOpenCSGAIGateway(),
		recorder: diagnostics.NewRecorder(ctx, secrets...), id: metadata.id,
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
					attrs = append(attrs, "tools_sha256", hex.EncodeToString(digest[:]))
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
