package llm

import (
	"context"
	"csgclaw/internal/diagnostics"
	"csgclaw/internal/modelprovider"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"syscall"
)

func modelRequestFailure(ctx context.Context, response *http.Response, body []byte, err error) diagnostics.ModelRequestStatus {
	status := diagnostics.ModelRequestStatus{State: "failed", Source: "client", Category: "connection"}
	exchange, _ := ctx.Value(modelExchangeKey{}).(*modelExchange)
	if exchange == nil {
		return status
	}
	status.RequestID = exchange.id
	if response != nil {
		status.GatewayRequestID = diagnostics.ProtectText(upstreamRequestID(response.Header))
		status.HTTPStatus = response.StatusCode
		status.Code = strings.ToLower(modelprovider.ReportedUpstreamErrorCode(response.StatusCode, body))
		if status.Code == "" && response.StatusCode == http.StatusRequestEntityTooLarge {
			status.Code = modelprovider.RequestTooLarge
		}
		status.Source, status.Category = "upstream", "server"
		if exchange.openCSG {
			status.Source = "gateway"
		}
		switch {
		case response.StatusCode == http.StatusTooManyRequests || temporaryRateLimit(status.Code) ||
			(response.StatusCode == http.StatusOK && status.Code == "token_plan_quota_exceeded"):
			status.Category = "rate_limit"
		case response.StatusCode == http.StatusGatewayTimeout || strings.Contains(status.Code, "timeout"):
			status.Category = "timeout"
		case response.StatusCode >= 400 && response.StatusCode < 500:
			status.Category = "rejected"
		}
		switch {
		case status.Category == "rate_limit" && exchange.openCSG:
			status.Source = openCSGRateLimitSource(status.Code)
		case strings.HasPrefix(status.Code, "upstream_") || status.Code == "required_upstream_unavailable":
			status.Source = "upstream"
		case strings.HasPrefix(status.Code, "model_") && status.Code != "model_cooldown", status.Code == "unsupported_model", status.Code == "unsupported_feature", status.Code == "context_length_exceeded",
			status.Code == modelprovider.EncryptedReasoningInputUnsupported, status.Code == modelprovider.WebSearchHistoryUnsupported:
			status.Source = "model"
		}
	}
	if err != nil {
		var timeout net.Error
		var dns *net.DNSError
		var op *net.OpError
		if errors.As(err, &dns) && dns.IsNotFound {
			status.Category = "dns"
		} else if errors.Is(err, syscall.ECONNREFUSED) {
			status.Category = "refused"
			if errors.As(err, &op) {
				if addr, ok := op.Addr.(*net.TCPAddr); ok && addr != nil && addr.IP.IsLoopback() {
					status.Category = "local_refused"
				}
			}
		} else if strings.Contains(strings.ToLower(err.Error()), "tls handshake timeout") {
			status.Category = "tls_timeout"
		} else if errors.Is(err, errModelIdleTimeout) {
			status.Source, status.Category, status.Code = "client", "timeout", "model_idle_timeout"
		} else if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &timeout) && timeout.Timeout() {
			status.Category = "timeout"
		}
	}
	messageStatus := status.HTTPStatus
	if messageStatus < http.StatusBadRequest {
		// Streaming failures can carry an error code in an HTTP 200 response.
		messageStatus = modelprovider.UpstreamStatusForErrorCode(status.Code)
	}
	status.Details = modelprovider.FriendlyUpstreamErrorMessage(messageStatus, status.Code)
	return status
}

func openCSGRateLimitSource(code string) string {
	switch code {
	case "capacity_exceeded", "queue_full", "user_rate_limit_exceeded", "user_g_rate_limit_exceeded", "token_plan_quota_exceeded":
		return "gateway"
	case "":
		return "unknown"
	default:
		// AI Gateway returns only the five gateway codes above; other 429 error bodies are passed through from upstream providers.
		return "upstream"
	}
}

func reportModelRequestFailure(ctx context.Context, status diagnostics.ModelRequestStatus) {
	if status.RequestID == "" || ctx.Err() != nil {
		return
	}
	diagnostics.TurnFailureFrom(ctx).Record(status)
	if exchange, _ := ctx.Value(modelExchangeKey{}).(*modelExchange); exchange != nil {
		exchange.streamRetry.FinishStreamRetry(&status)
	}
	diagnostics.ReportModelRequest(ctx, status)
	slog.WarnContext(ctx, "model request failed", "request_id", status.RequestID, "gateway_request_id", status.GatewayRequestID,
		"trace_id", modelTraceID(ctx), "category", status.Category, "source", status.Source, "code", status.Code, "status", status.HTTPStatus)
}
