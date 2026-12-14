package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func messagesRoute(h *Handler, chat bool) *http.ServeMux {
	mux := http.NewServeMux()
	if chat {
		mux.HandleFunc("POST /api/v1/agents/{id}/llm/chat/completions", h.handleAgentLLMChatCompletionsByID)
		return mux
	}
	mux.HandleFunc("POST /api/v1/agents/{id}/llm/messages", h.handleAgentLLMMessagesByID)
	return mux
}

func TestAgentLLMMessagesAcceptsAPIKeyForAgentOnly(t *testing.T) {
	h, alice, _, aliceToken, bobToken := newAppPlatformAuthFixture(t)
	h.serverNoAuth = false
	mux := messagesRoute(h, false)
	call := func(headers map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/agents/"+alice.ID+"/llm/messages", strings.NewReader(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`))
		req.Header.Set("Content-Type", "application/json")
		for key, value := range headers {
			req.Header.Set(key, value)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}
	if rec := call(nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("no credential status = %d, want 401", rec.Code)
	}
	if rec := call(map[string]string{"x-api-key": "wrong"}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong x-api-key status = %d, want 401", rec.Code)
	}
	if rec := call(map[string]string{"x-api-key": bobToken}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("other-agent x-api-key status = %d, want 401", rec.Code)
	}
	// A valid agent key passes authentication; the fixture has no llm bridge, so
	// reaching the 503 proves the request cleared requireAgentLLMIDWithAPIKey.
	if rec := call(map[string]string{"x-api-key": aliceToken}); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("valid x-api-key status = %d, want 503 (authenticated, no bridge): %s", rec.Code, rec.Body.String())
	}
	if rec := call(map[string]string{"Authorization": "Bearer " + aliceToken}); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("valid bearer status = %d, want 503 (authenticated, no bridge)", rec.Code)
	}
}

func TestAgentLLMChatCompletionsRejectsAPIKeyHeader(t *testing.T) {
	h, alice, _, _, _ := newAppPlatformAuthFixture(t)
	h.serverNoAuth = false
	mux := messagesRoute(h, true)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/agents/"+alice.ID+"/llm/chat/completions", strings.NewReader(`{"model":"m","messages":[]}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-api-key", "anything")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("chat/completions with only x-api-key status = %d, want 401", rec.Code)
	}
}
