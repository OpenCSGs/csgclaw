package llm

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/config"
	"csgclaw/internal/modelpreset"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
)

func TestMessagesForwardsAnthropicStream(t *testing.T) {
	var path, apiKey, anthropicVersion string
	var received []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, apiKey, anthropicVersion = r.URL.Path, r.Header.Get("x-api-key"), r.Header.Get("anthropic-version")
		received, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		for _, event := range []string{
			`{"type":"message_start","message":{"id":"msg-1","type":"message","role":"assistant","model":"model-test","content":[],"usage":{"input_tokens":4,"output_tokens":0}}}`,
			`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"你好"}}`,
			`{"type":"content_block_stop","index":0}`,
			`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":2}}`,
			`{"type":"message_stop"}`,
		} {
			fmt.Fprint(w, "data: "+event+"\n\n")
		}
	}))
	defer server.Close()

	p := agent.AgentProfile{Provider: agent.ProviderAPI, ModelID: "model-test", APIKey: "agent-key", BaseURL: server.URL + "/v1", APIProtocol: modelpreset.AnthropicMessages, ProfileComplete: true}
	svc := NewService(config.ModelConfig{}, protocolProfile{p})
	resp, err := svc.Messages(context.Background(), "agent", []byte(`{"model":"model-test","max_tokens":64,"stream":true,"messages":[{"role":"user","content":"hi"}]}`))
	if err != nil {
		t.Fatalf("Messages() error = %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if path != "/v1/v1/messages" && path != "/v1/messages" {
		t.Fatalf("upstream path = %q, want Anthropic messages path", path)
	}
	if apiKey != "agent-key" || anthropicVersion == "" {
		t.Fatalf("upstream auth = %q version = %q, want x-api-key + anthropic-version", apiKey, anthropicVersion)
	}
	stream := string(body)
	for _, want := range []string{"message_start", "你好", "message_stop"} {
		if !strings.Contains(stream, want) {
			t.Fatalf("stream missing %q: %s", want, stream)
		}
	}
	if !strings.Contains(string(received), `"max_tokens":64`) {
		t.Fatalf("upstream request lost Anthropic body: %s", received)
	}
}

func TestMessagesRejectsProfileWithoutClaudeTransformer(t *testing.T) {
	p := agent.AgentProfile{Provider: agent.ProviderAPI, ModelID: "model-test", APIKey: "agent-key", BaseURL: "http://127.0.0.1:1/v1", APIProtocol: modelpreset.ChatCompletions, ProfileComplete: true}
	svc := NewService(config.ModelConfig{}, protocolProfile{p})
	resp, err := svc.Messages(context.Background(), "agent", []byte(`{"model":"model-test","messages":[{"role":"user","content":"hi"}]}`))
	if err == nil {
		resp.Body.Close()
		t.Fatal("Messages() succeeded for a non-Claude profile")
	}
	httpErr, ok := err.(*HTTPError)
	if !ok || httpErr.Status != http.StatusBadGateway {
		t.Fatalf("Messages() error = %v, want 502 HTTPError", err)
	}
}

func TestMessagesRejectsResponsesProtocolWithReadableError(t *testing.T) {
	p := agent.AgentProfile{Provider: agent.ProviderAPI, ModelID: "gpt-5", APIKey: "agent-key", BaseURL: "http://127.0.0.1:1/v1", APIProtocol: modelpreset.Responses, ProfileComplete: true}
	svc := NewService(config.ModelConfig{}, protocolProfile{p})
	_, err := svc.Messages(context.Background(), "agent", []byte(`{"model":"gpt-5","messages":[{"role":"user","content":"hi"}]}`))
	httpErr, ok := err.(*HTTPError)
	if !ok || httpErr.Status != http.StatusBadGateway {
		t.Fatalf("Messages() error = %v, want 502 HTTPError", err)
	}
	for _, want := range []string{"cannot be translated", modelpreset.Responses, modelpreset.ChatCompletions, modelpreset.AnthropicMessages} {
		if !strings.Contains(httpErr.Message, want) {
			t.Fatalf("Messages() error %q does not mention %q", httpErr.Message, want)
		}
	}
}

func TestClaudeToResponsesRequestTranslatorIsUnavailable(t *testing.T) {
	if translator.HasRequestTransformer(translator.FormatClaude, translator.FormatOpenAIResponse) {
		t.Fatal("Claude -> OpenAI Responses request translator unexpectedly exists; the Responses protocol may be supported by Messages bridging")
	}
	if !translator.HasRequestTransformer(translator.FormatClaude, translator.FormatOpenAI) {
		t.Fatal("Claude -> OpenAI chat translator is missing; Messages bridging for chat_completions would break")
	}
}
