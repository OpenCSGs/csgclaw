package modelprovider

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestContextLimitClassification(t *testing.T) {
	const input = "This model's maximum context length is 8192 tokens. However, your request has 8192 input tokens."
	const budget = "'max_tokens' or 'max_completion_tokens' is too large: 8192. This model's maximum context length is 8192 tokens and your request has "
	for _, tc := range []struct {
		name    string
		status  int
		code    any
		message string
		want    string
	}{
		{"input fills window", 400, 400, input, ContextLengthExceeded},
		{"input exceeds window", 400, nil, "This model's maximum context length is 5 tokens. However, your request has 6 input tokens.", ContextLengthExceeded},
		{"short prompt plus output", 400, "invalid_request_error", budget + "1 input tokens (8192 > 8192 - 1).", ContextLengthExceeded},
		{"exact fit", 400, 400, budget + "0 input tokens.", "invalid_request_error"},
		{"room left", 400, nil, "This model's maximum context length is 5 tokens. However, your request has 4 input tokens.", "invalid_request_error"},
		{"overflowing count", 400, nil, budget + "18446744073709551616 input tokens.", "invalid_request_error"},
		{"generic rejection", 400, "invalid_request_error", "The request or model configuration is invalid. Check it and try again.", "invalid_request_error"},
		{"unrelated budget", 400, nil, "max_tokens is too large", "invalid_request_error"},
		{"specific code wins", 400, "unsupported_feature", input, "unsupported_feature"},
		{"explicit overflow", 400, "context_length_exceeded", "", ContextLengthExceeded},
		{"rate limit", 429, nil, input, "rate_limit_exceeded"},
		{"body size", 413, nil, input, RequestTooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body, err := json.Marshal(map[string]any{"error": map[string]any{"code": tc.code, "message": tc.message}})
			if err != nil {
				t.Fatal(err)
			}
			if got := UpstreamErrorCodeForResponse(tc.status, body); got != tc.want {
				t.Fatalf("code = %q, want %q", got, tc.want)
			}
		})
	}
	if code, ok := UpstreamError([]byte(`{"type":"message","message":"` + input + `"}`)); ok || code != "" {
		t.Fatalf("ordinary message classified as error: %q", code)
	}
	if got := UpstreamStatusForErrorCode(ContextLengthExceeded); got != http.StatusBadRequest {
		t.Fatalf("unexpected context error status %d", got)
	}
}
