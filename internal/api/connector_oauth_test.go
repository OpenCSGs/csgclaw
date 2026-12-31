package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/modelcontextprotocol/go-sdk/oauthex"

	"csgclaw/internal/apps"
)

func newAPIOAuthFixture(t *testing.T) *httptest.Server {
	t.Helper()
	var server *httptest.Server
	mux := http.NewServeMux()
	mux.HandleFunc("/mcp/plugin", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer resource_metadata="%s/.well-known/oauth-protected-resource/mcp/plugin"`, server.URL))
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	})
	mux.HandleFunc("/.well-known/oauth-protected-resource/mcp/plugin", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, &oauthex.ProtectedResourceMetadata{
			Resource:               server.URL + "/mcp/plugin",
			AuthorizationServers:   []string{server.URL + "/auth"},
			ScopesSupported:        []string{"generation.create", "generation.read"},
			BearerMethodsSupported: []string{"header"},
		})
	})
	mux.HandleFunc("/.well-known/oauth-authorization-server/auth", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, &oauthex.AuthServerMeta{
			Issuer:                            server.URL + "/auth",
			AuthorizationEndpoint:             server.URL + "/auth/authorize",
			TokenEndpoint:                     server.URL + "/auth/token",
			RegistrationEndpoint:              server.URL + "/auth/register",
			ResponseTypesSupported:            []string{"code"},
			GrantTypesSupported:               []string{"authorization_code", "refresh_token"},
			CodeChallengeMethodsSupported:     []string{"S256"},
			TokenEndpointAuthMethodsSupported: []string{"none"},
			ScopesSupported:                   []string{"generation.create", "generation.read"},
		})
	})
	mux.HandleFunc("/auth/register", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var metadata oauthex.ClientRegistrationMetadata
		if err := json.NewDecoder(r.Body).Decode(&metadata); err != nil {
			http.Error(w, "invalid metadata", http.StatusBadRequest)
			return
		}
		metadata.TokenEndpointAuthMethod = "none"
		writeJSON(w, http.StatusCreated, &oauthex.ClientRegistrationResponse{
			ClientID:                   "client-1",
			ClientRegistrationMetadata: metadata,
		})
	})
	server = httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server
}

func TestConnectorOAuthStartAndCallbackAPI(t *testing.T) {
	t.Setenv("CSGCLAW_NAME", "")
	fixture := newAPIOAuthFixture(t)
	mcpURL := fixture.URL + "/mcp/plugin"
	service, err := apps.NewService("", apps.Options{Packages: fstest.MapFS{
		"oauthfixture/plugin.json": {Data: []byte(`{"name":"oauthfixture","version":"0.1.0","kind":"mcp","mcp":"./mcp.json","interface":{"displayName":"OAuth Fixture"}}`)},
		"oauthfixture/mcp.json":    {Data: []byte(fmt.Sprintf(`{"auth_methods":["oauth2"],"mcpServers":{"oauthfixture":{"transport":"http","url":%q,"auth_mode":"oauth2"}}}`, mcpURL))},
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	h := &Handler{apps: service}

	createBody := fmt.Sprintf(`{"app_id":"oauthfixture","name":"OAuth Fixture","config":{"transport":"http","url":%q,"auth_mode":"oauth2"},"credentials":{},"connect":false,"kind":"mcp"}`, mcpURL)
	createRequest := httptest.NewRequest(http.MethodPost, "/api/v1/connectors/resources", strings.NewReader(createBody))
	createResponse := httptest.NewRecorder()
	h.handleConnectorResources(createResponse, createRequest)
	if createResponse.Code != http.StatusCreated {
		t.Fatalf("create status=%d body=%s", createResponse.Code, createResponse.Body)
	}
	var resource apps.Installation
	if err := json.Unmarshal(createResponse.Body.Bytes(), &resource); err != nil {
		t.Fatal(err)
	}
	if resource.Status != "authorization_required" || resource.CredentialsSet["oauth"] {
		t.Fatalf("created resource=%+v", resource)
	}

	startRequest := httptest.NewRequest(http.MethodPost, "/api/v1/connectors/resources/"+resource.InstallationID+"/oauth/start", nil)
	startRequest.SetPathValue("resource_id", resource.InstallationID)
	startRequest.Host = "csgclaw.example"
	startResponse := httptest.NewRecorder()
	h.handleAppResourceOAuthStart(startResponse, startRequest)
	if startResponse.Code != http.StatusBadRequest || !strings.Contains(startResponse.Body.String(), "app_oauth_callback_unavailable") {
		t.Fatalf("non-local start status=%d body=%s", startResponse.Code, startResponse.Body)
	}

	startRequest = httptest.NewRequest(http.MethodPost, "/api/v1/connectors/resources/"+resource.InstallationID+"/oauth/start", nil)
	startRequest.SetPathValue("resource_id", resource.InstallationID)
	startRequest.Host = "127.0.0.1:53217"
	startResponse = httptest.NewRecorder()
	h.handleAppResourceOAuthStart(startResponse, startRequest)
	if startResponse.Code != http.StatusOK {
		t.Fatalf("start status=%d body=%s", startResponse.Code, startResponse.Body)
	}
	if startResponse.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("Cache-Control=%q", startResponse.Header().Get("Cache-Control"))
	}
	var started struct {
		AuthURL string `json:"auth_url"`
	}
	if err := json.Unmarshal(startResponse.Body.Bytes(), &started); err != nil {
		t.Fatal(err)
	}
	authURL, err := url.Parse(started.AuthURL)
	if err != nil {
		t.Fatal(err)
	}
	if authURL.Scheme+"://"+authURL.Host+authURL.Path != fixture.URL+"/auth/authorize" {
		t.Fatalf("auth URL=%s", started.AuthURL)
	}
	query := authURL.Query()
	if query.Get("state") == "" || query.Get("client_id") != "client-1" || query.Get("code_challenge_method") != "S256" {
		t.Fatalf("auth URL query=%v", query)
	}
	if query.Get("redirect_uri") != "http://127.0.0.1:53217/api/v1/connectors/oauth/callback" || query.Get("resource") != mcpURL {
		t.Fatalf("auth URL query=%v", query)
	}

	getStart := httptest.NewRequest(http.MethodGet, "/api/v1/connectors/resources/"+resource.InstallationID+"/oauth/start", nil)
	getStartResponse := httptest.NewRecorder()
	h.handleAppResourceOAuthStart(getStartResponse, getStart)
	if getStartResponse.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET start status=%d", getStartResponse.Code)
	}

	invalidCallback := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:53217/api/v1/connectors/oauth/callback?state=unknown&error=%3Cscript%3Ealert(1)%3C/script%3E", nil)
	invalidResponse := httptest.NewRecorder()
	h.handleAppResourceOAuthCallback(invalidResponse, invalidCallback)
	if invalidResponse.Code != http.StatusBadRequest || !strings.Contains(invalidResponse.Body.String(), "Authorization request expired") {
		t.Fatalf("invalid callback status=%d body=%s", invalidResponse.Code, invalidResponse.Body)
	}
	if strings.Contains(invalidResponse.Body.String(), "<script>") || strings.Contains(invalidResponse.Body.String(), "alert") {
		t.Fatalf("callback reflected provider input: %s", invalidResponse.Body)
	}

	declinedValues := url.Values{"state": {query.Get("state")}, "error": {"access_denied"}, "error_description": {"user_cancelled"}}
	declinedCallback := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:53217/api/v1/connectors/oauth/callback?"+declinedValues.Encode(), nil)
	declinedResponse := httptest.NewRecorder()
	h.handleAppResourceOAuthCallback(declinedResponse, declinedCallback)
	if declinedResponse.Code != http.StatusOK || !strings.Contains(declinedResponse.Body.String(), "Authorization was not completed") {
		t.Fatalf("declined callback status=%d body=%s", declinedResponse.Code, declinedResponse.Body)
	}
	if strings.Contains(declinedResponse.Body.String(), "access_denied") || strings.Contains(declinedResponse.Body.String(), "user_cancelled") {
		t.Fatalf("declined callback reflected provider input: %s", declinedResponse.Body)
	}

	replayCallback := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:53217/api/v1/connectors/oauth/callback?"+declinedValues.Encode(), nil)
	replayResponse := httptest.NewRecorder()
	h.handleAppResourceOAuthCallback(replayResponse, replayCallback)
	if replayResponse.Code != http.StatusBadRequest {
		t.Fatalf("replayed callback status=%d body=%s", replayResponse.Code, replayResponse.Body)
	}

	t.Setenv("CSGCLAW_NAME", "sandbox-123")
	t.Setenv("CSGHUB_AIGATEWAY_URL", "https://qa.opencsg.com/aigateway")
	startRequest = httptest.NewRequest(http.MethodPost, "/api/v1/connectors/resources/"+resource.InstallationID+"/oauth/start", nil)
	startRequest.SetPathValue("resource_id", resource.InstallationID)
	startRequest.Host = "sandbox.internal"
	startResponse = httptest.NewRecorder()
	h.handleAppResourceOAuthStart(startResponse, startRequest)
	if startResponse.Code != http.StatusOK || json.NewDecoder(startResponse.Body).Decode(&started) != nil {
		t.Fatalf("sandbox start status=%d", startResponse.Code)
	}
	authURL, err = url.Parse(started.AuthURL)
	if err != nil {
		t.Fatal(err)
	}
	query = authURL.Query()
	if query.Get("redirect_uri") != "https://qa.opencsg.com/aigateway/v1/sandbox-oauth/callback" || !strings.HasPrefix(query.Get("state"), "sandbox-123:") {
		t.Fatal("incorrect sandbox redirect or state")
	}
	declinedValues = url.Values{"state": {query.Get("state")}, "error": {"access_denied"}}
	declinedCallback = httptest.NewRequest(http.MethodGet, "/oauth/callback?"+declinedValues.Encode(), nil)
	declinedResponse = httptest.NewRecorder()
	h.Routes().ServeHTTP(declinedResponse, declinedCallback)
	if declinedResponse.Code != http.StatusOK || !strings.Contains(declinedResponse.Body.String(), "Authorization was not completed") {
		t.Fatalf("sandbox callback status=%d body=%s", declinedResponse.Code, declinedResponse.Body)
	}
	replayResponse = httptest.NewRecorder()
	h.Routes().ServeHTTP(replayResponse, declinedCallback)
	if replayResponse.Code == http.StatusOK {
		t.Fatal("sandbox callback replay accepted")
	}
	t.Setenv("CSGHUB_AIGATEWAY_URL", "http://invalid.example")
	startResponse = httptest.NewRecorder()
	h.handleAppResourceOAuthStart(startResponse, startRequest)
	if startResponse.Code != http.StatusBadGateway || !strings.Contains(startResponse.Body.String(), "app_oauth_callback_unavailable") {
		t.Fatalf("invalid sandbox configuration status=%d body=%s", startResponse.Code, startResponse.Body)
	}
}
