package llm

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/config"
)

func TestOpenCSGResponsesReportsIncompatibleHistory(t *testing.T) {
	tests := []struct {
		name, upstream, code string
	}{
		{"encrypted reasoning", `{"error":{"code":400,"message":"Encrypted content is not supported. (parameter=input)","param":"input","type":"BadRequestError"}}`, "unsupported_encrypted_reasoning_input"},
		{"web search history", `{"error":{"code":"unsupported_feature","message":"unsupported_feature:input.web_search_call","type":"invalid_request_error"}}`, "unsupported_web_search_history"},
		{"other history", `{"error":{"code":"unsupported_feature","message":"unsupported_feature:input.file_search_call","type":"invalid_request_error"}}`, "unsupported_feature"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var calls atomic.Int32
			gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				body, err := io.ReadAll(r.Body)
				if err != nil || !bytes.Contains(body, []byte(`"type":"web_search_call"`)) ||
					!bytes.Contains(body, []byte(`"encrypted_content":"fixture"`)) {
					t.Errorf("the gateway did not receive the replayed history: %s, error %v", body, err)
				}
				w.Header().Set("X-Request-ID", "fixture-request")
				w.WriteHeader(http.StatusBadRequest)
				io.WriteString(w, tt.upstream)
			}))
			defer gateway.Close()
			profile := openCSGTestProfile(gateway.URL)
			profile.ModelID = "auto"
			ctx := WithTaskProfile(t.Context(), profile)
			response, err := NewService(config.ModelConfig{}, nil).Responses(ctx, "agent", []byte(`{"input":[{"type":"web_search_call"},{"type":"reasoning","encrypted_content":"fixture"}]}`))
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			var result struct {
				Error struct{ Code, Message string }
			}
			if err := json.NewDecoder(response.Body).Decode(&result); err != nil {
				t.Fatal(err)
			}
			if calls.Load() != 1 || response.StatusCode != http.StatusBadRequest || response.Header.Get("X-Request-ID") != "fixture-request" || result.Error.Code != tt.code || result.Error.Message == "" {
				t.Fatalf("calls = %d, status = %d, headers = %v, error = %+v", calls.Load(), response.StatusCode, response.Header, result.Error)
			}
		})
	}
}

func TestOpenCSGResponsesRetainsGatewayFormatErrors(t *testing.T) {
	for _, status := range []int{400, 404, 405, 422} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			var calls atomic.Int32
			gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.URL.Path != "/v1/responses" {
					t.Errorf("request switched protocol to %s", r.URL.Path)
				}
				w.WriteHeader(status)
				io.WriteString(w, `{"error":{"code":"unsupported_feature","message":"unsupported input format","param":"tools[0]"}}`)
			}))
			defer gateway.Close()
			profile := openCSGTestProfile(gateway.URL)
			service := NewService(config.ModelConfig{}, nil)
			service.markResponsesAPIUnsupported(profile, profile.BaseURL)
			response, err := service.Responses(WithTaskProfile(t.Context(), profile), "agent", []byte(`{"input":"test"}`))
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			if calls.Load() != 1 || response.StatusCode != status {
				t.Fatalf("received status %d after %d calls", response.StatusCode, calls.Load())
			}
		})
	}
}

func TestOpenCSGRetries429WithUnrecognizedCode(t *testing.T) {
	var calls atomic.Int32
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			io.WriteString(w, `{"error":{"code":"provider_busy"}}`)
			return
		}
		io.WriteString(w, `{"status":"completed"}`)
	}))
	defer gateway.Close()
	ctx := WithTaskProfile(t.Context(), openCSGTestProfile(gateway.URL))
	response, err := NewService(config.ModelConfig{}, nil).Responses(ctx, "agent", []byte(`{"input":"test"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if calls.Load() != 2 || response.StatusCode != http.StatusOK {
		t.Fatalf("received status %d after %d calls", response.StatusCode, calls.Load())
	}
}

func TestOpenCSGAutoRoutingTooManyTools(t *testing.T) {
	const upstreamError = `{"error":{"code":"model_not_found","message":"automatic model routing failed: invalid routing input: too many routing tools","param":"","type":"invalid_request_error"}}`
	for _, tc := range []struct {
		name     string
		wantPath string
		call     func(*Service, agent.AgentProfile) (*UpstreamResponse, error)
	}{
		{
			name:     "chat completions",
			wantPath: "/v1/chat/completions",
			call: func(svc *Service, profile agent.AgentProfile) (*UpstreamResponse, error) {
				return svc.ChatCompletionsStream(WithTaskProfile(t.Context(), profile), "agent", []byte(`{"model":"auto:balanced","messages":[{"role":"user","content":"hi"}],"stream":true}`))
			},
		},
		{
			name:     "responses",
			wantPath: "/v1/responses",
			call: func(svc *Service, profile agent.AgentProfile) (*UpstreamResponse, error) {
				return svc.Responses(WithTaskProfile(t.Context(), profile), "agent", []byte(`{"model":"auto:balanced","input":"hi","stream":true}`))
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.URL.Path != tc.wantPath {
					t.Errorf("request path = %s, want %s", r.URL.Path, tc.wantPath)
				}
				w.Header().Set("X-Request-ID", "routing-tools-req")
				w.WriteHeader(http.StatusNotFound)
				io.WriteString(w, upstreamError)
			}))
			defer gateway.Close()
			profile := openCSGTestProfile(gateway.URL)
			profile.APIProtocol = ""
			profile.ModelID = "auto"
			response, err := tc.call(NewService(config.ModelConfig{}, nil), profile)
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			var result struct {
				Error struct{ Code, Message string }
			}
			if err := json.NewDecoder(response.Body).Decode(&result); err != nil {
				t.Fatal(err)
			}
			if calls.Load() != 1 || response.StatusCode != http.StatusNotFound || result.Error.Code != "auto_routing_too_many_tools" || !bytes.Contains([]byte(result.Error.Message), []byte("Too many tools")) {
				t.Fatalf("calls = %d, status = %d, error = %+v", calls.Load(), response.StatusCode, result.Error)
			}
		})
	}
}

func openCSGTestProfile(url string) agent.AgentProfile {
	return agent.AgentProfile{Provider: agent.ProviderAPI, ModelProviderID: agent.ModelProviderIDOpenCSG, APIProtocol: "responses", BaseURL: url + "/v1", APIKey: "fixture-key", ModelID: "qwen3.8-flash", ProfileComplete: true}
}
