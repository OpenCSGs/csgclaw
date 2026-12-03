package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"

	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/agentengine/contract"
	"csgclaw/internal/auth"
	"csgclaw/internal/cliproxy"
	"csgclaw/internal/config"
)

func withTestSessionModel(ctx context.Context, model, effort string) context.Context {
	return WithSessionModel(ctx, contract.TurnModel{ModelID: model, ReasoningEffort: effort})
}

type sessionProfileFixture struct {
	autoProfile    string
	base           string
	requestOptions map[string]any
	provider       string
}

func (f sessionProfileFixture) ResolvedAgentProfile(string) (agent.AgentProfile, error) {
	provider := f.provider
	if provider == "" {
		provider = agent.ProviderAPI
	}
	return agent.AgentProfile{Provider: provider, AutoProfile: f.autoProfile, ModelID: "model-a", ReasoningEffort: "low", BaseURL: f.base, APIKey: "test-key", RequestOptions: f.requestOptions}, nil
}

func (f sessionProfileFixture) ResolvedSessionProfile(id, model, effort string) (agent.AgentProfile, error) {
	profile, _ := f.ResolvedAgentProfile(id)
	if model != "model-b" && model != "auto" {
		return profile, fmt.Errorf("model unavailable")
	}
	profile.ModelID, profile.ReasoningEffort = model, effort
	return profile, nil
}

func TestSessionModelAutoProfileIsScopedToGatewayRequestsForItsTurn(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	type observed struct {
		profile string
		model   string
		effort  string
	}
	requests := make(chan observed, 4)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			Model     string `json:"model"`
			Effort    string `json:"reasoning_effort"`
			Reasoning struct {
				Effort string `json:"effort"`
			} `json:"reasoning"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Error(err)
		}
		requests <- observed{r.Header.Get("CSG-Router-Auto-Profile"), payload.Model, payload.Effort + payload.Reasoning.Effort}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"test","object":"response","status":"completed","output":[]}`)
	}))
	defer upstream.Close()
	t.Setenv("CSGHUB_AIGATEWAY_BASE_URL", upstream.URL)
	store, err := auth.DefaultStore()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Save(auth.Record{
		Tokens:  auth.Tokens{AccessToken: "fixture"},
		Account: auth.Account{BaseURL: upstream.URL, UserID: "fixture", UserUUID: "user-1"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveCSGHubProviderCredentials(auth.CSGHubProviderCredentials{
		AIGatewayBaseURL: upstream.URL + "/v1", AIGatewayBuiltinAPIKey: "gk_fixture",
	}); err != nil {
		t.Fatal(err)
	}
	service := NewService(config.ModelConfig{}, sessionProfileFixture{provider: agent.ProviderCSGHub, autoProfile: "quick"})
	t.Setenv("CSGCLAW_LLM_AUTO_PROFILE", "other-worker-tier")
	ctx := WithSessionModel(t.Context(), contract.TurnModel{ModelID: "auto", ReasoningEffort: "low", AutoProfile: "custom-quality"})
	for _, call := range []func(context.Context, string, []byte) (*UpstreamResponse, error){service.Responses, service.ChatCompletionsStream} {
		resp, err := call(ctx, "agent", []byte(`{"model":"auto","input":"hello","messages":[]}`))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if got := <-requests; got != (observed{"custom-quality", "auto", "low"}) {
			t.Fatalf("Auto request = %+v", got)
		}
	}
	resp, err := service.Responses(withTestSessionModel(t.Context(), "auto", "low"), "agent", []byte(`{"input":"next auto turn"}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if got := <-requests; got != (observed{"quick", "auto", "low"}) {
		t.Fatalf("instance default = %+v", got)
	}
	resp, err = service.Responses(withTestSessionModel(t.Context(), "model-b", "high"), "agent", []byte(`{"input":"next turn"}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if got := <-requests; got != (observed{"", "model-b", "high"}) {
		t.Fatalf("physical model request = %+v", got)
	}
}

type sessionModelRoundTripper func(*http.Request) (*http.Response, error)

func (send sessionModelRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	return send(r)
}

func TestSelectableAutoTierReachesGateway(t *testing.T) {
	for _, tc := range []struct {
		name, model, wantModel, wantProfile string
		openCSG                             bool
		header                              string
	}{
		{"economy", "auto:economy", "auto", "economy", true, ""},
		{"explicit balanced overrides the configured header", "auto:balanced", "auto", "balanced", true, "quality"},
		{"legacy auto migrates to balanced instead of the configured header", "auto", "auto", "balanced", true, "quality"},
		{"legacy auto selects balanced", "auto", "auto", "balanced", true, ""},
		{"quality", "auto:quality", "auto", "quality", true, ""},
		{"different provider", "auto:balanced", "auto:balanced", "", false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var payload struct{ Model string }
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
					t.Error(err)
				}
				if id := r.Header.Get("CSG-Router-Auto-Profile"); payload.Model != tc.wantModel || id != tc.wantProfile {
					t.Errorf("upstream %s model = %q, profile = %q; want %q, %q", r.URL.Path, payload.Model, id, tc.wantModel, tc.wantProfile)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, "{}")
			}))
			defer upstream.Close()
			base := upstream.URL + "/v1"
			if tc.openCSG {
				t.Setenv("CSGHUB_AIGATEWAY_BASE_URL", base)
			}
			profile := agent.AgentProfile{Provider: agent.ProviderAPI, BaseURL: base, APIKey: "test", ModelID: tc.model}
			if tc.header != "" {
				profile.Headers = map[string]string{"csg-router-auto-profile": tc.header}
			}
			service := NewService(config.ModelConfig{}, protocolProfile{profile})
			ctx := WithTaskProfile(t.Context(), profile)
			for _, send := range []func(context.Context, string, []byte) (*UpstreamResponse, error){service.ChatCompletionsStream, service.Responses} {
				response, err := send(ctx, "agent", []byte(`{"model":"ignored"}`))
				if err != nil {
					t.Fatal(err)
				}
				response.Body.Close()
			}
		})
	}
}

func TestSessionModelAutoProfileUsesCustomOpenCSGGateway(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	const baseURL = "https://gateway.customer.example/team/aigateway/v1"
	store, err := auth.DefaultStore()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveCSGHubProviderCredentials(auth.CSGHubProviderCredentials{AIGatewayBaseURL: baseURL}); err != nil {
		t.Fatal(err)
	}
	service := NewService(config.ModelConfig{}, sessionProfileFixture{base: baseURL, provider: agent.ProviderAPI})
	calls := 0
	service.client.Transport = sessionModelRoundTripper(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.String() != baseURL+"/responses" ||
			r.Header.Get("Authorization") != "Bearer test-key" ||
			r.Header.Get("CSG-Router-Auto-Profile") != "quality" {
			t.Error("custom request did not use the configured gateway, API key, and routing profile")
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"id":"test","object":"response","status":"completed","output":[]}`)),
		}, nil
	})

	ctx := WithSessionModel(t.Context(), contract.TurnModel{ModelID: "auto", AutoProfile: "quality"})
	body := []byte(`{"model":"auto","input":"hello"}`)
	resp, err := service.Responses(ctx, "agent", body)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if calls != 1 {
		t.Fatalf("made %d upstream requests, want 1", calls)
	}

	service.agents = sessionProfileFixture{base: "https://opencsg-stg.com.example/aigateway/v1", provider: agent.ProviderAPI}
	_, err = service.Responses(ctx, "agent", body)
	var httpErr *HTTPError
	if !errors.As(err, &httpErr) || httpErr.Status != http.StatusConflict || calls != 1 {
		t.Fatalf("third-party selection error = %v, total upstream requests = %d", err, calls)
	}
}

func TestSessionModelBridgeUsesOnlyScopedSelection(t *testing.T) {
	payloads := make(chan map[string]any, 4)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Error(err)
		}
		payloads <- payload
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"response","object":"response","status":"completed","output":[]}`)
	}))
	defer upstream.Close()
	service := NewService(config.ModelConfig{}, sessionProfileFixture{base: upstream.URL})
	for _, test := range []struct {
		ctx   context.Context
		model string
	}{
		{withTestSessionModel(context.Background(), "model-b", "high"), "model-b"},
		{context.Background(), "model-a"},
		{context.Background(), "model-a"},
	} {
		response, err := service.Responses(test.ctx, "agent-a", []byte(`{"model":"untrusted-model","input":"hello"}`))
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, response.Body)
		response.Body.Close()
		if payload := <-payloads; payload["model"] != test.model {
			t.Fatalf("upstream model=%v want %s", payload["model"], test.model)
		}
	}
	if _, err := service.Responses(withTestSessionModel(context.Background(), "missing", "high"), "agent-a", []byte(`{"input":"hello"}`)); err == nil {
		t.Fatal("invalid selection fell back to the Agent model")
	}
}

func TestSessionModelBridgeUsesResolvedReasoningEffort(t *testing.T) {
	for _, api := range []struct {
		name, body string
		call       func(*Service, context.Context, string, []byte) (*UpstreamResponse, error)
	}{
		{"responses", `{"input":"hello","reasoning":{"effort":"medium","summary":"auto"}}`, (*Service).Responses},
		{"chat", `{"messages":[],"reasoning_effort":"medium"}`, (*Service).ChatCompletionsStream},
	} {
		for _, effort := range []string{"high", "none", "auto", "", "unscoped", "task"} {
			t.Run(api.name+"/"+effort, func(t *testing.T) {
				payloads := make(chan map[string]any, 1)
				upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					var payload map[string]any
					if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
						t.Error(err)
					}
					payloads <- payload
					w.Header().Set("Content-Type", "application/json")
					io.WriteString(w, `{"id":"response","object":"response","status":"completed","output":[]}`)
				}))
				defer upstream.Close()
				service := NewService(config.ModelConfig{}, sessionProfileFixture{base: upstream.URL})
				ctx := withTestSessionModel(t.Context(), "model-b", effort)
				var want any = effort
				switch effort {
				case "auto", "":
					want = nil
				case "unscoped":
					ctx, want = t.Context(), "medium"
				case "task":
					ctx = WithTaskProfile(ctx, agent.AgentProfile{Provider: agent.ProviderAPI, BaseURL: upstream.URL, ModelID: "task-model", ReasoningEffort: "low"})
					want = "medium"
				}
				response, err := api.call(service, ctx, "agent-a", []byte(api.body))
				if err != nil {
					t.Fatal(err)
				}
				io.Copy(io.Discard, response.Body)
				response.Body.Close()
				payload := <-payloads
				got := payload["reasoning_effort"]
				if api.name == "responses" {
					reasoning, _ := payload["reasoning"].(map[string]any)
					got = reasoning["effort"]
					if reasoning["summary"] != "auto" {
						t.Fatalf("reasoning summary changed: %v", reasoning)
					}
				}
				if got != want {
					t.Fatalf("upstream reasoning effort = %v, want %v", got, want)
				}
			})
		}
	}
}

func TestSessionModelResponsesFallbackPreservesReasoningEffort(t *testing.T) {
	for _, stream := range []bool{false, true} {
		for _, test := range []struct {
			name, effort, mode string
			want               any
		}{
			{name: "auto", effort: "auto"},
			{name: "model_default"},
			{name: "high", effort: "high", want: "high"},
			{name: "none", effort: "none", want: "none"},
			{name: "profile_default", mode: "profile", want: "low"},
			{name: "task_profile", mode: "task", effort: "auto", want: "high"},
		} {
			t.Run(fmt.Sprintf("%s/stream=%t", test.name, stream), func(t *testing.T) {
				type modelRequest struct {
					path    string
					payload map[string]any
				}
				requests := make(chan modelRequest, 4)
				upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					var payload map[string]any
					if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
						t.Error(err)
						http.Error(w, "invalid request", http.StatusBadRequest)
						return
					}
					requests <- modelRequest{r.URL.Path, payload}
					switch r.URL.Path {
					case "/responses":
						http.Error(w, "responses unavailable", http.StatusNotFound)
					case "/chat/completions":
						if stream {
							w.Header().Set("Content-Type", "text/event-stream")
							io.WriteString(w, "data: {\"id\":\"fixture\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"done\"},\"finish_reason\":null}]}\n\ndata: {\"id\":\"fixture\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
							return
						}
						w.Header().Set("Content-Type", "application/json")
						io.WriteString(w, `{"id":"fixture","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`)
					default:
						t.Errorf("unexpected upstream path %q", r.URL.Path)
						http.NotFound(w, r)
					}
				}))
				defer upstream.Close()
				options := map[string]any{"reasoning_effort": "high"}
				service := NewService(config.ModelConfig{}, sessionProfileFixture{base: upstream.URL, requestOptions: options})
				ctx := withTestSessionModel(t.Context(), "model-b", test.effort)
				wantModel := "model-b"
				switch test.mode {
				case "profile":
					ctx, wantModel = t.Context(), "model-a"
				case "task":
					wantModel = "task-model"
					ctx = WithTaskProfile(ctx, agent.AgentProfile{Provider: agent.ProviderAPI, BaseURL: upstream.URL, ModelID: wantModel, ReasoningEffort: "auto", RequestOptions: options})
				}
				for attempt := 1; attempt <= 2; attempt++ {
					body := fmt.Appendf(nil, `{"input":"hello","stream":%t,"reasoning":{"effort":"medium"}}`, stream)
					response, err := service.Responses(ctx, "agent-a", body)
					if err != nil {
						t.Fatal(err)
					}
					data, err := io.ReadAll(response.Body)
					response.Body.Close()
					if err != nil || response.StatusCode != http.StatusOK {
						t.Fatalf("attempt %d: status=%d body=%s error=%v", attempt, response.StatusCode, data, err)
					}
					if stream {
						if !strings.Contains(string(data), `"type":"response.completed"`) || !strings.Contains(string(data), `"delta":"done"`) {
							t.Fatalf("attempt %d: incomplete Responses stream: %s", attempt, data)
						}
					} else {
						var result map[string]any
						if err := json.Unmarshal(data, &result); err != nil || result["status"] != "completed" || result["output_text"] != "done" {
							t.Fatalf("attempt %d: invalid Responses result: %s, error=%v", attempt, data, err)
						}
					}
					responses, chats := 0, 0
					for len(requests) > 0 {
						got := <-requests
						if got.path == "/responses" {
							responses++
							continue
						}
						chats++
						if got.payload["model"] != wantModel || got.payload["stream"] != stream || got.payload["reasoning_effort"] != test.want {
							t.Errorf("attempt %d: model=%v stream=%v effort=%v, want %s/%t/%v", attempt, got.payload["model"], got.payload["stream"], got.payload["reasoning_effort"], wantModel, stream, test.want)
						}
					}
					wantResponses := 0
					if attempt == 1 {
						wantResponses = 1
					}
					if responses != wantResponses || chats != 1 {
						t.Fatalf("attempt %d: Responses requests=%d Chat requests=%d, want %d/1", attempt, responses, chats, wantResponses)
					}
				}
				if options["reasoning_effort"] != "high" {
					t.Fatalf("Profile request options changed: %v", options)
				}
			})
		}
	}
}

func TestSessionModelPreservesTaskProvider(t *testing.T) {
	upstream := func(name string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var payload map[string]any
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Error(err)
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"upstream": name, "model": payload["model"], "authorization": r.Header.Get("Authorization")})
		}))
	}
	agentUpstream := upstream("agent")
	defer agentUpstream.Close()
	taskUpstream := upstream("task")
	defer taskUpstream.Close()
	service := NewService(config.ModelConfig{}, sessionProfileFixture{base: agentUpstream.URL})
	taskProfile := agent.AgentProfile{Provider: agent.ProviderAPI, ModelProviderID: "task", BaseURL: taskUpstream.URL, APIKey: "task-key", ModelID: "task-model", ReasoningEffort: "low"}
	for _, test := range []struct {
		name string
		call func(context.Context, string, []byte) (*UpstreamResponse, error)
		body string
	}{
		{"responses", service.Responses, `{"model":"model-b","input":"hello"}`},
		{"chat", service.ChatCompletionsStream, `{"model":"model-b","messages":[]}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := WithTaskProfile(context.Background(), taskProfile)
			ctx = withTestSessionModel(ctx, "model-b", "high")
			response, err := test.call(ctx, "agent-a", []byte(test.body))
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			var result map[string]any
			if err := json.NewDecoder(response.Body).Decode(&result); err != nil {
				t.Fatal(err)
			}
			if result["upstream"] != "task" || result["model"] != taskProfile.ModelID || result["authorization"] != "Bearer task-key" {
				t.Fatalf("task provider changed: %v", result)
			}
		})
	}
}

func TestSessionModelBridgePreservesInheritedProfileEffort(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	controller := mustSeededAgentService(t, config.LLMConfig{Default: "codex.gpt-5.5", Providers: map[string]config.ProviderConfig{
		agent.ModelProviderIDCodex: {Models: []string{"gpt-5.5"}},
	}}, []agent.Agent{{ID: "agent-inherited", Name: "Inherited", Role: agent.RoleWorker, AgentProfile: agent.AgentProfile{
		Provider: agent.ProviderCodex, ModelProviderID: agent.ModelProviderIDCodex, ModelID: "gpt-5.5", ReasoningEffort: "max",
	}}})
	defer controller.Close()
	models := controller.Models()
	if _, err := models.ResolvedSessionProfile("agent-inherited", "gpt-5.5", "max"); err == nil {
		t.Fatal("explicit unsupported effort was accepted")
	}
	selected, err := models.ResolvedSessionProfile("agent-inherited", "gpt-5.5", "")
	if err != nil || selected.ReasoningEffort != "max" {
		t.Fatalf("inherited selection = %+v, error = %v", selected, err)
	}
	before, err := models.ResolvedAgentProfile("agent-inherited")
	if err != nil {
		t.Fatal(err)
	}
	payloads := make(chan map[string]any, 2)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Error(err)
		}
		payloads <- payload
		w.Header().Set("Content-Type", "text/event-stream")
		if r.URL.Path == "/v1/responses" {
			io.WriteString(w, "data: {\"type\":\"response.completed\",\"response\":{\"id\":\"fixture\",\"status\":\"completed\",\"output\":[]}}\n\n")
		} else {
			io.WriteString(w, "data: {\"id\":\"fixture\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
		}
	}))
	defer upstream.Close()
	previousURL, previousAuth := embeddedCLIProxyProviderBaseURL, embeddedCLIProxyAuthStatus
	defer func() {
		embeddedCLIProxyProviderBaseURL, embeddedCLIProxyAuthStatus = previousURL, previousAuth
	}()
	embeddedCLIProxyProviderBaseURL = func(context.Context, string) (string, error) { return upstream.URL + "/v1", nil }
	embeddedCLIProxyAuthStatus = func(context.Context, string) (cliproxy.AuthStatus, error) {
		return cliproxy.AuthStatus{Authenticated: true}, nil
	}
	service := NewService(config.ModelConfig{}, models)
	ctx := withTestSessionModel(context.Background(), selected.ModelID, selected.ReasoningEffort)
	for _, test := range []struct {
		name, body string
		call       func(context.Context, string, []byte) (*UpstreamResponse, error)
	}{
		{"responses", `{"model":"client-model","input":"hello","reasoning":{"effort":"max"},"stream":true}`, service.Responses},
		{"chat", `{"model":"client-model","messages":[],"stream":true}`, service.ChatCompletionsStream},
	} {
		t.Run(test.name, func(t *testing.T) {
			response, err := test.call(ctx, "agent-inherited", []byte(test.body))
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			if _, err := io.Copy(io.Discard, response.Body); err != nil {
				t.Fatal(err)
			}
			payload := <-payloads
			effort := payload["reasoning_effort"]
			if reasoning, ok := payload["reasoning"].(map[string]any); ok {
				effort = reasoning["effort"]
			}
			if payload["model"] != selected.ModelID || effort != "max" || payload["stream"] != true {
				t.Fatalf("inherited upstream selection = %v", payload)
			}
		})
	}
	after, err := models.ResolvedAgentProfile("agent-inherited")
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatal("bridge changed Profile defaults", err)
	}
}

func TestManagedAutoProfileDefaults(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	const gateway = "https://customer.example/gateway/v1"
	t.Setenv("CSGCLAW_LLM_BASE_URL", gateway)
	t.Setenv("OPENCSG_SANDBOX_TYPE", "csgclaw")
	t.Setenv("CSGCLAW_LLM_AUTO_PROFILE", "temporary")
	if err := os.Unsetenv(config.AutoRoutingProfileEnv); err != nil {
		t.Fatal(err)
	}
	profile := agent.AgentProfile{Provider: agent.ProviderAPI, ModelProviderID: "remote", BaseURL: gateway, ModelID: "auto", AutoProfile: "quality"}
	service := NewService(config.ModelConfig{}, nil)
	resolve := func(id, want string) {
		t.Helper()
		got, err := service.resolveProfile(WithTaskProfile(t.Context(), profile), id)
		if err != nil || got.Headers["CSG-Router-Auto-Profile"] != want {
			t.Fatalf("routing header = %q, want %q, err = %v", got.Headers["CSG-Router-Auto-Profile"], want, err)
		}
	}
	t.Setenv("TEMPLATE_ID", "")
	resolve(agent.ManagerUserID, "quality")
	t.Setenv("CSGCLAW_LLM_AUTO_PROFILE", "speed")
	resolve(agent.ManagerUserID, "speed")
	resolve("peer", "quality")
	t.Setenv(config.AutoRoutingProfileEnv, "")
	resolve(agent.ManagerUserID, "")
	resolve("peer", "quality")
	t.Setenv(config.AutoRoutingProfileEnv, "speed")
	t.Setenv("TEMPLATE_ID", "official.worker")
	resolve(agent.ManagerUserID, "quality")
	resolve("peer", "quality")
	profile.BaseURL = "https://third-party.example/v1"
	resolve("peer", "")
	profile.BaseURL, profile.ModelID = gateway, "physical"
	resolve("peer", "")
	if profile.Headers != nil {
		t.Fatal("provider headers mutated")
	}
}
