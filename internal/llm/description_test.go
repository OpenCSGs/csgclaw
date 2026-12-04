package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/config"
	"csgclaw/internal/modelpreset"
)

func TestCompleteDescriptionOmitsCompletionTokenCapAcrossProtocols(t *testing.T) {
	for _, protocol := range []string{modelpreset.ChatCompletions, modelpreset.Responses, modelpreset.AnthropicMessages} {
		t.Run(protocol, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				switch protocol {
				case modelpreset.ChatCompletions:
					if _, exists := body["max_completion_tokens"]; exists {
						t.Errorf("unexpected max_completion_tokens in chat request: %v", body["max_completion_tokens"])
					}
					if _, exists := body["max_tokens"]; exists {
						t.Errorf("unexpected max_tokens in chat request: %v", body["max_tokens"])
					}
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"id":"chat-1","object":"chat.completion","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","reasoning_content":"brief reasoning","content":"I help organize research notes."}}]}`))
				case modelpreset.Responses:
					if _, exists := body["max_output_tokens"]; exists {
						t.Errorf("unexpected max_output_tokens in responses request: %v", body["max_output_tokens"])
					}
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"id":"resp-1","object":"response","status":"completed","model":"test-model","output":[{"id":"msg-1","type":"message","role":"assistant","content":[{"type":"output_text","text":"I help organize research notes.","annotations":[]}]}]}`))
				case modelpreset.AnthropicMessages:
					maxTokens, _ := body["max_tokens"].(float64)
					if maxTokens <= 0 || maxTokens > 8192 {
						t.Errorf("max_tokens = %v, want within (0, 8192]", body["max_tokens"])
						w.WriteHeader(http.StatusBadRequest)
						_, _ = w.Write([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"max_tokens exceeds ceiling"}}`))
						return
					}
					if int(maxTokens) != anthropicDescriptionMaxTokens {
						t.Errorf("max_tokens = %v, want %d", body["max_tokens"], anthropicDescriptionMaxTokens)
					}
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprint(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg-1\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"claude-test\",\"content\":[],\"stop_reason\":null,\"usage\":{\"input_tokens\":10,\"output_tokens\":0}}}\n\n")
					fmt.Fprint(w, "event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n")
					fmt.Fprint(w, "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"I help organize research notes.\"}}\n\n")
					fmt.Fprint(w, "event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n")
					fmt.Fprint(w, "event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\",\"stop_sequence\":null},\"usage\":{\"output_tokens\":7}}\n\n")
					fmt.Fprint(w, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
				}
			}))
			defer upstream.Close()

			profile := agent.AgentProfile{
				Provider:    agent.ProviderAPI,
				BaseURL:     upstream.URL + "/v1",
				APIKey:      "test-key",
				ModelID:     "test-model",
				APIProtocol: protocol,
			}
			svc := NewService(config.ModelConfig{}, protocolProfile{profile})
			got, err := svc.CompleteDescription(context.Background(), "agent-1", "Write a profile.", json.RawMessage(`{"name":"demo"}`))
			if err != nil {
				t.Fatalf("CompleteDescription() error = %v", err)
			}
			if got != "I help organize research notes." {
				t.Fatalf("CompleteDescription() = %q, want %q", got, "I help organize research notes.")
			}
		})
	}
}
