package modelprovider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

const ToolReasoningUnsupported = "unsupported_tool_reasoning_combination"
const ReasoningEffortUnsupported = "unsupported_reasoning_effort"
const EncryptedReasoningInputUnsupported = "unsupported_encrypted_reasoning_input"
const WebSearchHistoryUnsupported = "unsupported_web_search_history"
const AutoRoutingTooManyTools = "auto_routing_too_many_tools"
const RequestTooLarge = "request_too_large"
const ContextLengthExceeded = "context_length_exceeded"

type UpstreamRequestError struct {
	Operation string
	BaseURL   string
	Err       error
}

func (e *UpstreamRequestError) Error() string {
	return fmt.Sprintf("%s from %s: %v", strings.TrimSpace(e.Operation), strings.TrimSpace(e.BaseURL), e.Err)
}

func (e *UpstreamRequestError) Unwrap() error {
	return e.Err
}

// UserFacingUpstreamError unwraps a provider request error and returns the safe
// response fields that API handlers may expose.
func UserFacingUpstreamError(err error) (status int, code, message string, ok bool) {
	var connectionErr *ConnectionError
	if errors.As(err, &connectionErr) {
		status = connectionErr.Status
		if status < 400 || status > 599 {
			status = http.StatusBadGateway
		}
		return status, connectionErr.Code, connectionErr.Message, true
	}
	var statusErr *ResponsesAPIStatusError
	if !errors.As(err, &statusErr) {
		var requestErr *UpstreamRequestError
		if !errors.As(err, &requestErr) {
			return 0, "", "", false
		}
		if errors.Is(requestErr, context.DeadlineExceeded) {
			return http.StatusGatewayTimeout, "upstream_timeout", "The model service request timed out. Please try again.", true
		}
		return http.StatusBadGateway, "upstream_unavailable", "The model service is unavailable. Check its configuration or try again later.", true
	}
	status = statusErr.StatusCode
	if status < 400 || status > 599 {
		status = http.StatusBadGateway
	}
	code = UpstreamErrorCodeForResponse(status, []byte(statusErr.Body))
	return status, code, FriendlyUpstreamErrorMessage(status, code), true
}

// ResponsesEndpointUnsupported distinguishes a missing route from an unavailable model.
func ResponsesEndpointUnsupported(status int, body []byte) bool {
	if status != http.StatusNotFound && status != http.StatusMethodNotAllowed && status != http.StatusNotImplemented {
		return false
	}
	switch strings.ToLower(UpstreamErrorCode(body)) {
	case "model_not_found", "modelnotfound", "model_not_supported", "modelnotopen", "invalidendpointormodel.notfound",
		"invalidendpointormodel.modelidaccessdisabled", "deploymentnotfound", "cluster_not_found", AutoRoutingTooManyTools:
		return false
	default:
		return true
	}
}

// FallbackUpstreamErrorCode returns a stable OpenAI-style error code when an
// upstream response omits error.code.
func FallbackUpstreamErrorCode(status int) string {
	switch status {
	case http.StatusBadRequest, http.StatusUnprocessableEntity:
		return "invalid_request_error"
	case http.StatusUnauthorized:
		return "authentication_error"
	case http.StatusPaymentRequired:
		return "payment_required"
	case http.StatusForbidden:
		return "forbidden"
	case http.StatusNotFound:
		return "not_found"
	case http.StatusRequestEntityTooLarge:
		return RequestTooLarge
	case http.StatusTooManyRequests:
		return "rate_limit_exceeded"
	default:
		return "upstream_unavailable"
	}
}

// ReportedUpstreamErrorCode omits status-based fallback codes so diagnostics
// can distinguish a missing provider code. HTTP 200 can carry SSE errors.
func ReportedUpstreamErrorCode(status int, body []byte) string {
	inferContext := status == http.StatusOK || status == http.StatusBadRequest || status == http.StatusUnprocessableEntity
	code, _ := upstreamError(body, inferContext)
	return code
}

func UpstreamErrorCodeForResponse(status int, body []byte) string {
	if code := ReportedUpstreamErrorCode(status, body); code != "" {
		return code
	}
	if status == http.StatusPaymentRequired && bodyIndicatesInsufficientBalance(body) {
		return "insufficient_balance"
	}
	return FallbackUpstreamErrorCode(status)
}

func bodyIndicatesInsufficientBalance(body []byte) bool {
	value := strings.ToLower(strings.TrimSpace(string(body)))
	return strings.Contains(value, "insufficient balance") || strings.Contains(value, "余额不足")
}

// UpstreamErrorCode extracts the stable provider error code without exposing
// the provider's diagnostic message to callers.
func UpstreamErrorCode(body []byte) string {
	code, _ := UpstreamError(body)
	return code
}

// UpstreamError reports whether a payload contains an upstream error even
// when the provider omits its optional error code.
func UpstreamError(body []byte) (code string, ok bool) {
	return upstreamError(body, true)
}

func upstreamError(body []byte, inferContext bool) (code string, ok bool) {
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		return "", false
	}
	if response, ok := payload["response"].(map[string]any); ok {
		if value, exists := response["error"]; exists && value != nil {
			return errorCodeFromValue(value, inferContext), true
		}
	}
	if value, exists := payload["error"]; exists && value != nil {
		return errorCodeFromValue(value, inferContext), true
	}
	code = errorCodeFromValue(payload, inferContext && payload["type"] == "error")
	return code, code != ""
}

func errorCodeFromValue(value any, inferContext bool) string {
	errObj, ok := value.(map[string]any)
	if !ok {
		return ""
	}
	message := strings.ToLower(strings.TrimSpace(stringValue(errObj["message"])))
	param := stringValue(errObj["param"])
	code := strings.TrimSpace(stringValue(errObj["code"]))
	if inferContext && vllmContextExceeded(errObj["code"], message) {
		return ContextLengthExceeded
	}
	if message == "encrypted content is not supported. (parameter=input)" ||
		param == "input" && strings.TrimSuffix(message, ".") == "encrypted content is not supported" {
		return EncryptedReasoningInputUnsupported
	}
	if code == "unsupported_feature" && (param == "input.web_search_call" || message == "unsupported_feature:input.web_search_call") {
		return WebSearchHistoryUnsupported
	}
	if param == "tools" && strings.Contains(message, "reasoning.effort 'minimal'") && strings.Contains(message, "web_search") {
		return ToolReasoningUnsupported
	}
	if param == "reasoning.effort" && strings.Contains(message, "not supported") {
		return ReasoningEffortUnsupported
	}
	if strings.Contains(message, "too many routing tools") {
		return AutoRoutingTooManyTools
	}
	return code
}

func UpstreamStatusForErrorCode(code string) int {
	switch strings.ToLower(strings.TrimSpace(code)) {
	case "rate_limit_exceeded", "capacity_exceeded", "queue_full", "user_rate_limit_exceeded", "user_g_rate_limit_exceeded", "token_plan_quota_exceeded":
		return http.StatusTooManyRequests
	case "insufficient_balance", "act-err-0":
		return http.StatusPaymentRequired
	case "invalid_api_key", "authentication_error", "unauthorized":
		return http.StatusUnauthorized
	case "insufficient_permissions", "permission_denied", "forbidden":
		return http.StatusForbidden
	case "model_not_found", "cluster_not_found", "not_found":
		return http.StatusNotFound
	case "invalid_request_error", ContextLengthExceeded, "unsupported_feature", "unsupported_model", "model_task_mismatch",
		ToolReasoningUnsupported, ReasoningEffortUnsupported, EncryptedReasoningInputUnsupported, WebSearchHistoryUnsupported, AutoRoutingTooManyTools:
		return http.StatusBadRequest
	default:
		return http.StatusServiceUnavailable
	}
}

// FriendlyUpstreamErrorMessage maps upstream status and error codes to text
// that is safe and actionable for end users.
func FriendlyUpstreamErrorMessage(status int, code string) string {
	if status == http.StatusRequestEntityTooLarge || code == RequestTooLarge {
		return "The model request is too large. Split the task, reduce the number or size of images and attachments, or start a new conversation."
	}
	switch strings.ToLower(strings.TrimSpace(code)) {
	case ReasoningEffortUnsupported:
		return "The selected reasoning effort is not supported by this model. Choose a supported effort or the model default."
	case ToolReasoningUnsupported:
		return "Web search is unavailable with minimal reasoning. Select low reasoning or higher to use web search."
	case EncryptedReasoningInputUnsupported:
		return "The selected model cannot continue this conversation with its encrypted reasoning history. Choose a compatible model and try again."
	case WebSearchHistoryUnsupported:
		return "The selected model cannot continue this conversation with its web search history. Choose a compatible model and try again."
	case AutoRoutingTooManyTools:
		return "Too many tools are enabled for automatic model routing. Disable unused Apps or MCP servers, or choose a specific model."
	case "insufficient_balance", "act-err-0":
		return "The model service balance is insufficient. Add funds or contact an administrator."
	case "payment_required":
		return "Payment is required to use the model service. Check the account billing status or contact an administrator."
	case "rate_limit_exceeded":
		return "The model service is busy or its quota has been reached. Please try again later."
	case "capacity_exceeded":
		return "The model capacity is currently full. Please try again later or choose another model."
	case "queue_full":
		return "The model request queue is currently full. Please try again later or choose another model."
	case "user_g_rate_limit_exceeded":
		return "Your account's global request rate limit has been reached. Please try again later."
	case "user_rate_limit_exceeded":
		return "Your request rate limit for this model has been reached. Please try again later."
	case "token_plan_quota_exceeded":
		return "The Token Plan quota for this model has been exhausted. Switch to another model or wait for the quota to reset."
	case "invalid_api_key", "authentication_error", "unauthorized":
		return "Model service authentication failed. Check the credentials or contact an administrator."
	case "model_not_found", "cluster_not_found":
		return "The selected model does not exist. Choose another model or check the configuration."
	case "model_not_running", "model_unavailable", "required_upstream_unavailable", "response_route_unavailable":
		return "The selected model is temporarily unavailable. Try again later or choose another model."
	case "model_price_not_configured":
		return "The selected model is not fully configured. Contact an administrator or choose another model."
	case "unsupported_feature", "unsupported_model":
		return "The selected model does not support this feature. Adjust the request or choose another model."
	case "model_task_mismatch":
		return "This model task is not suitable for Agent conversations. Choose a text-generation or code model."
	case "invalid_response_id", "response_id_forbidden":
		return "The previous conversation cannot be continued. Start a new conversation and try again."
	case "content_policy_violation":
		return "The request did not pass the safety check. Change the content and try again."
	case "insufficient_permissions", "permission_denied", "forbidden":
		return "This account does not have permission for this operation. Contact an administrator."
	case ContextLengthExceeded:
		return "The conversation exceeds this model's context length. Shorten it or start a new conversation."
	case "not_found":
		return "The requested resource does not exist or has expired. Check it and try again."
	case "video_not_ready":
		return "The video is still being generated. Please try again later."
	case "video_generation_failed":
		return "Video generation failed. Adjust the content and try again."
	case "video_generation_cancelled":
		return "Video generation was cancelled. Start a new request."
	case "invalid_request_error":
		return "The request or model configuration is invalid. Check it and try again."
	case "upstream_response_invalid", "internal_server_error", "internal_error", "moderation_error":
		return "The model service encountered a temporary error. Please try again later."
	}

	switch status {
	case http.StatusBadRequest:
		return "The request or model configuration is invalid. Check it and try again."
	case http.StatusUnauthorized:
		return "Model service authentication failed. Check the credentials or contact an administrator."
	case http.StatusPaymentRequired:
		return "Payment is required to use the model service. Check the account billing status or contact an administrator."
	case http.StatusForbidden:
		return "This account cannot use the selected model. Contact an administrator or choose another model."
	case http.StatusNotFound:
		return "The selected model or requested resource does not exist. Check the configuration and try again."
	case http.StatusTooManyRequests:
		return "The model service is busy or its quota has been reached. Please try again later."
	default:
		if status >= http.StatusInternalServerError {
			return "The model service is temporarily unavailable. Please try again later."
		}
	}
	return "The model request failed. Please try again later."
}

func stringValue(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	case json.Number:
		return typed.String()
	default:
		return ""
	}
}
