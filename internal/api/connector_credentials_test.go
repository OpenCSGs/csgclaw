package api

import (
	"context"
	"csgclaw/internal/agentengine"
	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/config"
	"csgclaw/internal/connectors"
	agentruntime "csgclaw/internal/runtime"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestConnectorGitHubOAuthAPIFlowAndCredentialAuth(t *testing.T) {
	var sawTokenExchange bool
	github := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/login/oauth/access_token":
			if err := r.ParseForm(); err != nil {
				t.Fatalf("ParseForm() error = %v", err)
			}
			if got := r.Form.Get("client_secret"); got != "client-secret" {
				t.Fatalf("client_secret = %q", got)
			}
			sawTokenExchange = true
			writeJSON(w, http.StatusOK, map[string]any{
				"access_token": "gh-token",
				"token_type":   "bearer",
				"scope":        "repo,read:user,user:email",
			})
		case "/user":
			writeJSON(w, http.StatusOK, map[string]any{
				"login":      "octocat",
				"id":         1,
				"avatar_url": "https://avatars.example/octocat.png",
				"html_url":   "https://github.com/octocat",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(github.Close)

	svc := connectors.NewService(connectors.NewStore(filepath.Join(t.TempDir(), "state.json")))
	svc.HTTPClient = github.Client()
	svc.Endpoints = connectors.Endpoints{
		AuthorizeURL: github.URL + "/login/oauth/authorize",
		TokenURL:     github.URL + "/login/oauth/access_token",
		APIBaseURL:   github.URL,
	}
	svc.Now = func() time.Time { return time.Date(2026, 7, 1, 9, 0, 0, 0, time.UTC) }
	svc.GenerateOAuthState = func() (connectors.OAuthState, error) {
		return connectors.OAuthState{State: "state-value", CodeVerifier: "verifier"}, nil
	}
	handler := &Handler{serverAccessToken: "server-token"}
	handler.SetConnectorService(svc)
	routes := handler.Routes()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/api/v1/connectors/github/config", strings.NewReader(`{"client_id":"client-id","client_secret":"client-secret"}`))
	req.Host = "127.0.0.1:18080"
	routes.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("config status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "client-secret") {
		t.Fatalf("config response leaks client secret: %s", rec.Body.String())
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/connectors/github/oauth/start", strings.NewReader(`{"return_url":"http://127.0.0.1:18080/#/workspace"}`))
	req.Host = "127.0.0.1:18080"
	routes.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("start status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var start connectors.OAuthStartResponse
	if err := json.NewDecoder(rec.Body).Decode(&start); err != nil {
		t.Fatalf("decode start: %v", err)
	}
	authorizeURL, err := url.Parse(start.AuthorizationURL)
	if err != nil {
		t.Fatalf("parse start url: %v", err)
	}
	if got := authorizeURL.Query().Get("state"); got != "state-value" {
		t.Fatalf("state = %q", got)
	}
	if got := authorizeURL.Query().Get("client_id"); got != "client-id" {
		t.Fatalf("client_id = %q", got)
	}
	if got := authorizeURL.Query().Get("redirect_uri"); got != "http://127.0.0.1:18080/api/v1/connectors/github/oauth/callback" {
		t.Fatalf("redirect_uri = %q", got)
	}
	if got := authorizeURL.Query().Get("response_type"); got != "code" {
		t.Fatalf("response_type = %q", got)
	}
	if got := authorizeURL.Query().Get("scope"); got != "repo read:user user:email" {
		t.Fatalf("scope = %q", got)
	}
	if got := authorizeURL.Query().Get("code_challenge"); got == "" {
		t.Fatal("code_challenge is empty")
	}
	if got := authorizeURL.Query().Get("code_challenge_method"); got != "S256" {
		t.Fatalf("code_challenge_method = %q", got)
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/connectors/github/oauth/callback?code=oauth-code&state=state-value", nil)
	routes.ServeHTTP(rec, req)
	if rec.Code != http.StatusFound {
		t.Fatalf("callback status = %d, want 302: %s", rec.Code, rec.Body.String())
	}
	if !sawTokenExchange {
		t.Fatal("token exchange was not called")
	}
	installURL, err := url.Parse(rec.Header().Get("Location"))
	if err != nil {
		t.Fatalf("parse app install redirect: %v", err)
	}
	if got := installURL.Scheme + "://" + installURL.Host + installURL.Path; got != "https://github.com/apps/csgclaw/installations/select_target" {
		t.Fatalf("callback redirect = %q", got)
	}
	if got := installURL.Query().Get("state"); got != "state-value" {
		t.Fatalf("app install state = %q", got)
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/connectors/github", nil)
	req.Host = "127.0.0.1:18080"
	routes.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "client-secret") || strings.Contains(rec.Body.String(), "gh-token") {
		t.Fatalf("status response leaks secret material: %s", rec.Body.String())
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/connectors/github/credential", nil)
	routes.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("credential without auth status = %d, want 401", rec.Code)
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/connectors/github/credential", nil)
	req.Header.Set("Authorization", "Bearer server-token")
	routes.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("credential status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Cache-Control"); !strings.Contains(got, "no-store") {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
	if !strings.Contains(rec.Body.String(), "gh-token") {
		t.Fatalf("credential body = %s, want access token", rec.Body.String())
	}
}

func TestConnectorGitHubSandboxFixedCallback(t *testing.T) {
	t.Setenv("CSGCLAW_NAME", "sandbox-123")
	t.Setenv("CSGHUB_AIGATEWAY_URL", "https://qa.opencsg.com/aigateway")
	const fixed = "https://qa.opencsg.com/aigateway/v1/sandbox-oauth/callback"
	var authorize url.Values
	exchanges := 0
	github := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			exchanges++
			if err := r.ParseForm(); err != nil || r.Form.Get("redirect_uri") != fixed {
				t.Fatal("incorrect token callback")
			}
			writeJSON(w, http.StatusOK, map[string]string{"access_token": "fixture", "token_type": "bearer"})
		case "/user":
			writeJSON(w, http.StatusOK, map[string]any{"login": "octocat", "id": 1})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(github.Close)
	svc := connectors.NewService(connectors.NewStore(filepath.Join(t.TempDir(), "state.json")))
	svc.HTTPClient = github.Client()
	svc.Endpoints = connectors.Endpoints{AuthorizeURL: github.URL + "/authorize", TokenURL: github.URL + "/token", APIBaseURL: github.URL}
	h := &Handler{}
	h.SetConnectorService(svc)
	routes := h.Routes()
	request := func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Host = "sandbox.internal"
		w := httptest.NewRecorder()
		routes.ServeHTTP(w, r)
		return w
	}
	if w := request(http.MethodPut, "/api/v1/connectors/github/config", `{"client_id":"client","client_secret":"secret"}`); w.Code != http.StatusOK {
		t.Fatalf("config: %d %s", w.Code, w.Body.String())
	}
	w := request(http.MethodPost, "/api/v1/connectors/github/oauth/start", `{}`)
	var start connectors.OAuthStartResponse
	if w.Code != http.StatusOK || json.NewDecoder(w.Body).Decode(&start) != nil {
		t.Fatalf("start: %d", w.Code)
	}
	u, err := url.Parse(start.AuthorizationURL)
	if err != nil {
		t.Fatal(err)
	}
	authorize = u.Query()
	if authorize.Get("redirect_uri") != fixed || !strings.HasPrefix(authorize.Get("state"), "sandbox-123:") {
		t.Fatal("incorrect sandbox authorization")
	}
	w = request(http.MethodGet, "/oauth/callback?"+url.Values{"code": {"fixture"}, "state": {authorize.Get("state")}}.Encode(), "")
	if w.Code != http.StatusFound || !strings.HasPrefix(w.Header().Get("Location"), "https://github.com/apps/") || exchanges != 1 {
		t.Fatalf("callback: %d %s, exchanges %d", w.Code, w.Body.String(), exchanges)
	}
}

func TestAgentConnectorCredentialAPIDeniesScopedRuntimes(t *testing.T) {
	var sawTokenExchange bool
	github := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/login/oauth/access_token":
			sawTokenExchange = true
			writeJSON(w, http.StatusOK, map[string]any{
				"access_token": "gh-token",
				"token_type":   "bearer",
				"scope":        "repo,read:user,user:email",
			})
		case "/user":
			if got := r.Header.Get("Authorization"); got != "Bearer gh-token" {
				t.Fatalf("user Authorization = %q", got)
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"login": "octocat",
				"id":    1,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(github.Close)

	connectorSvc := connectors.NewService(connectors.NewStore(filepath.Join(t.TempDir(), "state.json")))
	connectorSvc.HTTPClient = github.Client()
	connectorSvc.Endpoints = connectors.Endpoints{
		AuthorizeURL: github.URL + "/login/oauth/authorize",
		TokenURL:     github.URL + "/login/oauth/access_token",
		APIBaseURL:   github.URL,
	}
	connectorSvc.GenerateOAuthState = func() (connectors.OAuthState, error) {
		return connectors.OAuthState{State: "state-value", CodeVerifier: "verifier"}, nil
	}

	var specs []agentruntime.Spec
	var deleteCalls int
	agentSvc, err := agent.NewController(
		config.ModelConfig{
			Provider: config.ProviderLLMAPI,
			BaseURL:  "http://127.0.0.1:4000",
			APIKey:   "sk-test",
			ModelID:  "model-1",
		},
		config.ServerConfig{ListenAddr: ":18080", AccessToken: "server-token"},
		"",
		filepath.Join(t.TempDir(), "agents.json"),
		agent.WithRuntime(fakeCompatRuntime{
			kind: agent.RuntimeKindCodex,
			new: func(_ context.Context, spec agentruntime.Spec) (agentruntime.Handle, error) {
				specs = append(specs, spec)
				return agentruntime.Handle{RuntimeID: spec.RuntimeID, HandleID: "codex-manager-session"}, nil
			},
			del: func(_ context.Context, h agentruntime.Handle) error {
				deleteCalls++
				return nil
			},
			info: func(_ context.Context, h agentruntime.Handle) (agentruntime.Info, error) {
				return agentruntime.Info{HandleID: h.HandleID, State: agentruntime.StateRunning}, nil
			},
		}),
	)
	if err != nil {
		t.Fatalf("agent.NewService() error = %v", err)
	}
	if _, err := agentSvc.EnsureManager(context.Background(), false); err != nil {
		t.Fatalf("initial EnsureManager() error = %v", err)
	}
	if len(specs) != 1 {
		t.Fatalf("initial runtime specs = %d, want 1", len(specs))
	}
	if got := specs[0].Profile.Env["GITHUB_TOKEN"]; got != "" {
		t.Fatalf("initial manager GITHUB_TOKEN = %q, want empty before OAuth", got)
	}
	worker, err := agentSvc.CreateWorker(context.Background(), agent.CreateAgentSpec{
		ID:          "agent-worker",
		Name:        "worker",
		RuntimeKind: agent.RuntimeKindCodex,
		AgentProfile: agent.AgentProfile{
			Name:            "worker",
			Provider:        agent.ProviderAPI,
			BaseURL:         "https://api.example/v1",
			APIKey:          "api-key",
			ModelID:         "gpt-4.1",
			ProfileComplete: true,
		},
	})
	if err != nil {
		t.Fatalf("CreateWorker() error = %v", err)
	}
	if worker.Role != agent.RoleWorker {
		t.Fatalf("worker role = %q, want worker", worker.Role)
	}

	handler := &Handler{svc: agentSvc, serverAccessToken: "server-token", agentEngine: agentengine.New(agentSvc), workspace: agentSvc.Workspace(), agentModels: agentSvc.Models(), agentRuntime: agentSvc}
	handler.SetConnectorService(connectorSvc)
	if err := handler.EnableConnectors(filepath.Join(t.TempDir(), "apps.json")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = handler.CloseConnectors() })
	routes := handler.Routes()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/api/v1/connectors/github/config", strings.NewReader(`{"client_id":"client-id","client_secret":"client-secret"}`))
	req.Host = "127.0.0.1:18080"
	req.Header.Set("Authorization", "Bearer server-token")
	routes.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("config status = %d, want 200: %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/connectors/github/oauth/start", strings.NewReader(`{"return_url":"http://127.0.0.1:18080/#/workspace"}`))
	req.Host = "127.0.0.1:18080"
	req.Header.Set("Authorization", "Bearer server-token")
	routes.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("start status = %d, want 200: %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/connectors/github/oauth/callback?code=oauth-code&state=state-value", nil)
	routes.ServeHTTP(rec, req)
	if rec.Code != http.StatusFound {
		t.Fatalf("callback status = %d, want 302: %s", rec.Code, rec.Body.String())
	}
	if !sawTokenExchange {
		t.Fatal("token exchange was not called")
	}
	if len(specs) != 2 {
		t.Fatalf("runtime specs = %d, want manager plus worker only", len(specs))
	}
	if deleteCalls != 0 {
		t.Fatalf("manager runtime delete calls = %d, want no refresh after OAuth", deleteCalls)
	}
	for i, spec := range specs {
		if got := spec.Profile.Env["GITHUB_TOKEN"]; got != "" {
			t.Fatalf("runtime spec %d GITHUB_TOKEN = %q, want empty", i, got)
		}
	}
	for _, spec := range specs {
		if spec.Profile.Env[agent.ConnectorCapabilityEnv] != "" {
			t.Fatal("runtime received a global Connector capability")
		}
		token := spec.Profile.Env["CSGCLAW_ACCESS_TOKEN"]
		if token == "" || token == "server-token" || !agentSvc.AuthorizesAgentAccessToken(spec.AgentID, token) {
			t.Fatal("runtime did not receive a scoped Agent credential")
		}
		for _, noAuth := range []bool{false, true} {
			handler.serverNoAuth = noAuth
			for _, target := range []string{spec.AgentID, agent.ManagerUserID} {
				req := httptest.NewRequest(http.MethodPost, "/api/v1/agents/"+target+"/connectors/github/credential", nil)
				req.Header.Set("Authorization", "Bearer "+token)
				req.Header.Set(agent.ConnectorCapabilityHeader, "forged-capability")
				rec := httptest.NewRecorder()
				routes.ServeHTTP(rec, req)
				if rec.Code != http.StatusForbidden {
					t.Fatalf("runtime global credential status=%d, want forbidden", rec.Code)
				}
				if strings.Contains(rec.Body.String(), "gh-token") {
					t.Fatal("runtime response leaked global Connector credential")
				}
			}
		}
	}
	handler.serverNoAuth = false
	req = httptest.NewRequest(http.MethodPost, "/api/v1/agents/agent-manager/connectors/github/credential", nil)
	req.Header.Set("Authorization", "Bearer server-token")
	rec = httptest.NewRecorder()
	routes.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("global credential without capability status=%d, want forbidden", rec.Code)
	}
}

func TestConnectorGitHubOAuthStartUsesManagedAppWithoutUserConfig(t *testing.T) {
	svc := connectors.NewService(connectors.NewStore(filepath.Join(t.TempDir(), "state.json")))
	svc.Endpoints = connectors.Endpoints{AuthorizeURL: "https://github.example/login/oauth/authorize"}
	svc.GitHubOAuthApp = connectors.Config{
		ClientID:     "managed-client-id",
		ClientSecret: "managed-client-secret",
	}
	svc.GenerateOAuthState = func() (connectors.OAuthState, error) {
		return connectors.OAuthState{State: "state-value", CodeVerifier: "verifier"}, nil
	}
	handler := &Handler{}
	handler.SetConnectorService(svc)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/connectors/github/oauth/start", strings.NewReader(`{"return_url":"http://127.0.0.1:18080/#/workspace"}`))
	req.Host = "127.0.0.1:18080"
	handler.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("start status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var start connectors.OAuthStartResponse
	if err := json.NewDecoder(rec.Body).Decode(&start); err != nil {
		t.Fatalf("decode start: %v", err)
	}
	authorizeURL, err := url.Parse(start.AuthorizationURL)
	if err != nil {
		t.Fatalf("parse start url: %v", err)
	}
	if got := authorizeURL.Query().Get("client_id"); got != "managed-client-id" {
		t.Fatalf("client_id = %q", got)
	}
	if got := authorizeURL.Query().Get("redirect_uri"); got != "http://127.0.0.1:18080/api/v1/connectors/github/oauth/callback" {
		t.Fatalf("redirect_uri = %q", got)
	}
}

func TestConnectorGitHubAppInstallStart(t *testing.T) {
	svc := connectors.NewService(connectors.NewStore(filepath.Join(t.TempDir(), "state.json")))
	svc.GitHubAppSlug = "csgclaw"
	svc.GenerateOAuthState = func() (connectors.OAuthState, error) {
		return connectors.OAuthState{State: "install-state", CodeVerifier: "verifier"}, nil
	}
	handler := &Handler{}
	handler.SetConnectorService(svc)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/connectors/github/app/install/start", nil)
	handler.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("app install start status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var start connectors.AppInstallStartResponse
	if err := json.NewDecoder(rec.Body).Decode(&start); err != nil {
		t.Fatalf("decode app install start: %v", err)
	}
	installURL, err := url.Parse(start.InstallURL)
	if err != nil {
		t.Fatalf("parse install url: %v", err)
	}
	if got := installURL.Scheme + "://" + installURL.Host + installURL.Path; got != "https://github.com/apps/csgclaw/installations/select_target" {
		t.Fatalf("install url = %q", got)
	}
	if got := installURL.Query().Get("state"); got != "install-state" {
		t.Fatalf("state = %q", got)
	}
}

func TestConnectorGitHubOAuthStartRedirectsForNewTab(t *testing.T) {
	svc := connectors.NewService(connectors.NewStore(filepath.Join(t.TempDir(), "state.json")))
	svc.Endpoints = connectors.Endpoints{AuthorizeURL: "https://github.example/login/oauth/authorize"}
	svc.GitHubOAuthApp = connectors.Config{
		ClientID:     "managed-client-id",
		ClientSecret: "managed-client-secret",
	}
	svc.GenerateOAuthState = func() (connectors.OAuthState, error) {
		return connectors.OAuthState{State: "state-value", CodeVerifier: "verifier"}, nil
	}
	handler := &Handler{}
	handler.SetConnectorService(svc)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/connectors/github/oauth/start?return_url=http%3A%2F%2F127.0.0.1%3A18080%2F%23%2Fworkspace", nil)
	req.Host = "127.0.0.1:18080"
	handler.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusFound {
		t.Fatalf("start redirect status = %d, want 302: %s", rec.Code, rec.Body.String())
	}
	location := rec.Header().Get("Location")
	authorizeURL, err := url.Parse(location)
	if err != nil {
		t.Fatalf("parse redirect location: %v", err)
	}
	if got := authorizeURL.Query().Get("client_id"); got != "managed-client-id" {
		t.Fatalf("client_id = %q", got)
	}
	if got := authorizeURL.Query().Get("state"); got != "state-value" {
		t.Fatalf("state = %q", got)
	}
}

func TestConnectorGitHubOAuthCallbackReportsValidationErrors(t *testing.T) {
	svc := connectors.NewService(connectors.NewStore(filepath.Join(t.TempDir(), "state.json")))
	handler := &Handler{}
	handler.SetConnectorService(svc)

	rec := httptest.NewRecorder()
	handler.Routes().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/connectors/github/oauth/callback?state=missing-code", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("callback status = %d, want 400", rec.Code)
	}
}
