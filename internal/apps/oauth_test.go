package apps

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
)

type fakeKlingOAuthServer struct {
	server     *httptest.Server
	mcpURL     string
	mcpHandler http.Handler

	mu             sync.Mutex
	clients        map[string][]string
	challenges     map[string]string
	accessTokens   map[string]bool
	currentRefresh string
	expectedClient string
	issued         int
	refreshCalls   int
	registerCalls  int
	lastRedirect   string
	invalidGrant   bool
	failMCP        bool
	refreshDelay   time.Duration
}

func startFakeKlingOAuth(t *testing.T) *fakeKlingOAuthServer {
	t.Helper()
	f := &fakeKlingOAuthServer{
		clients:        map[string][]string{},
		challenges:     map[string]string{},
		accessTokens:   map[string]bool{},
		expectedClient: "client-1",
	}
	upstream := mcp.NewServer(&mcp.Implementation{Name: "kling-fixture", Version: "1"}, &mcp.ServerOptions{Logger: quietLogger})
	upstream.AddTool(&mcp.Tool{Name: "inspect", InputSchema: map[string]any{"type": "object"}}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "ok"}}}, nil
	})
	f.mcpHandler = mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return upstream }, &mcp.StreamableHTTPOptions{JSONResponse: true, Logger: quietLogger})
	f.server = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(func() {
		f.server.CloseClientConnections()
		f.server.Close()
	})
	f.mcpURL = f.server.URL + "/mcp/plugin"
	return f
}

func (f *fakeKlingOAuthServer) issuer() string { return f.server.URL + "/auth" }

func (f *fakeKlingOAuthServer) handle(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/mcp/plugin":
		f.handleMCP(w, r)
	case r.URL.Path == "/.well-known/oauth-protected-resource/mcp/plugin":
		writeJSON(w, http.StatusOK, &oauthex.ProtectedResourceMetadata{
			Resource:               f.mcpURL,
			AuthorizationServers:   []string{f.issuer()},
			ScopesSupported:        []string{"generation.create", "generation.read"},
			BearerMethodsSupported: []string{"header"},
		})
	case r.URL.Path == "/.well-known/oauth-authorization-server/auth":
		writeJSON(w, http.StatusOK, &oauthex.AuthServerMeta{
			Issuer:                            f.issuer(),
			AuthorizationEndpoint:             f.issuer() + "/authorize",
			TokenEndpoint:                     f.issuer() + "/token",
			RegistrationEndpoint:              f.issuer() + "/register",
			ResponseTypesSupported:            []string{"code"},
			GrantTypesSupported:               []string{"authorization_code", "refresh_token"},
			CodeChallengeMethodsSupported:     []string{"S256"},
			TokenEndpointAuthMethodsSupported: []string{"none"},
			ScopesSupported:                   []string{"generation.create", "generation.read"},
		})
	case r.URL.Path == "/auth/register":
		f.handleRegister(w, r)
	case r.URL.Path == "/auth/token":
		f.handleToken(w, r)
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeKlingOAuthServer) handleMCP(w http.ResponseWriter, r *http.Request) {
	header := r.Header.Get("Authorization")
	f.mu.Lock()
	allowed := strings.HasPrefix(header, "Bearer ") && f.accessTokens[strings.TrimPrefix(header, "Bearer ")]
	fail := f.failMCP
	f.mu.Unlock()
	if allowed && fail {
		http.Error(w, "probe failure", http.StatusInternalServerError)
		return
	}
	if !allowed {
		w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer resource_metadata="%s/.well-known/oauth-protected-resource/mcp/plugin"`, f.server.URL))
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	f.mcpHandler.ServeHTTP(w, r)
}

func (f *fakeKlingOAuthServer) handleRegister(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var metadata oauthex.ClientRegistrationMetadata
	if err := json.NewDecoder(r.Body).Decode(&metadata); err != nil {
		http.Error(w, "invalid client metadata", http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	f.registerCalls++
	f.clients["client-1"] = append([]string(nil), metadata.RedirectURIs...)
	f.mu.Unlock()
	metadata.TokenEndpointAuthMethod = "none"
	writeJSON(w, http.StatusCreated, &oauthex.ClientRegistrationResponse{
		ClientID:                   "client-1",
		ClientRegistrationMetadata: metadata,
	})
}

func (f *fakeKlingOAuthServer) handleToken(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	clientID := r.Form.Get("client_id")
	if clientID == "" {
		clientID, _, _ = r.BasicAuth()
	}
	f.mu.Lock()
	expectedClient := f.expectedClient
	f.mu.Unlock()
	if clientID != expectedClient {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_client"})
		return
	}
	switch r.Form.Get("grant_type") {
	case "authorization_code":
		f.handleCodeExchange(w, r)
	case "refresh_token":
		f.handleRefresh(w, r)
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unsupported_grant_type"})
	}
}

func (f *fakeKlingOAuthServer) handleCodeExchange(w http.ResponseWriter, r *http.Request) {
	code := r.Form.Get("code")
	verifier := r.Form.Get("code_verifier")
	f.mu.Lock()
	f.lastRedirect = r.Form.Get("redirect_uri")
	challenge := f.challenges[code]
	delete(f.challenges, code)
	f.mu.Unlock()
	if code == "" || challenge == "" || verifier == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
		return
	}
	sum := sha256.Sum256([]byte(verifier))
	if base64.RawURLEncoding.EncodeToString(sum[:]) != challenge {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
		return
	}
	access, refresh := f.issueTokens()
	writeJSON(w, http.StatusOK, map[string]any{
		"access_token": access, "refresh_token": refresh, "token_type": "Bearer", "expires_in": 3600,
	})
}

func TestOAuthSandboxCallbackUsesGatewayAndChecksFullState(t *testing.T) {
	t.Setenv("CSGCLAW_NAME", "sandbox-123")
	t.Setenv("CSGHUB_AIGATEWAY_URL", "https://qa.opencsg.com/aigateway")
	const callback = "https://qa.opencsg.com/aigateway/v1/sandbox-oauth/callback"
	s := newTestService(t, Options{})
	f := startFakeKlingOAuth(t)
	resource := newKlingResource(t, s, f)
	if _, err := s.StartOAuth(context.Background(), resource.InstallationID, "https://evil.example/callback"); err == nil {
		t.Fatal("untrusted callback accepted")
	}
	if _, err := s.StartOAuth(context.Background(), resource.InstallationID, "http://127.0.0.1:53217/api/v1/connectors/oauth/callback"); err == nil {
		t.Fatal("sandbox accepted a local callback")
	}
	result, err := s.StartOAuth(context.Background(), resource.InstallationID, callback)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(result.AuthURL)
	if err != nil {
		t.Fatal(err)
	}
	query := u.Query()
	state := query.Get("state")
	if query.Get("redirect_uri") != callback || !strings.HasPrefix(state, "sandbox-123:") || query.Get("code_challenge_method") != "S256" {
		t.Fatal("incorrect sandbox authorization parameters")
	}
	f.mu.Lock()
	registered := append([]string(nil), f.clients["client-1"]...)
	f.challenges["auth-code"] = query.Get("code_challenge")
	f.mu.Unlock()
	if len(registered) != 1 || registered[0] != callback {
		t.Fatalf("incorrect registered callback: %v", registered)
	}
	if !s.MatchesSandboxOAuthState(state, callback) || s.MatchesSandboxOAuthState(state+"x", callback) || s.MatchesSandboxOAuthState(state, "https://evil.example/callback") {
		t.Fatal("sandbox state dispatch accepted an incorrect value")
	}
	if err := s.ResolveOAuthCallback(url.Values{"code": {"auth-code"}, "state": {state + "x"}}); !errors.Is(err, ErrOAuthState) {
		t.Fatal("modified state accepted")
	}
	values := url.Values{"code": {"auth-code"}, "state": {state}}
	if err := s.ResolveOAuthCallback(values); err != nil {
		t.Fatal(err)
	}
	if err := s.ResolveOAuthCallback(values); !errors.Is(err, ErrOAuthState) {
		t.Fatal("replayed state accepted")
	}
	waitAppStatus(t, s, "", resource.InstallationID, "connected")
	f.mu.Lock()
	exchanged := f.lastRedirect
	f.mu.Unlock()
	if exchanged != callback {
		t.Fatalf("incorrect token exchange callback: %s", exchanged)
	}
}

func (f *fakeKlingOAuthServer) handleRefresh(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.refreshCalls++
	delay := f.refreshDelay
	f.mu.Unlock()
	if delay > 0 {
		time.Sleep(delay)
	}
	f.mu.Lock()
	invalid := f.invalidGrant || r.Form.Get("refresh_token") == "" || r.Form.Get("refresh_token") != f.currentRefresh
	if !invalid {
		f.issued++
		access := fmt.Sprintf("access-%d", f.issued)
		refresh := fmt.Sprintf("refresh-%d", f.issued)
		f.currentRefresh = refresh
		f.accessTokens[access] = true
		f.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{
			"access_token": access, "refresh_token": refresh, "token_type": "Bearer", "expires_in": 3600,
		})
		return
	}
	f.mu.Unlock()
	writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
}

func (f *fakeKlingOAuthServer) issueTokens() (string, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.issued++
	access := fmt.Sprintf("access-%d", f.issued)
	refresh := fmt.Sprintf("refresh-%d", f.issued)
	f.currentRefresh = refresh
	f.accessTokens[access] = true
	return access, refresh
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func (f *fakeKlingOAuthServer) counts() (register, refresh int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.registerCalls, f.refreshCalls
}

func newKlingResource(t *testing.T, s *Service, f *fakeKlingOAuthServer) Installation {
	t.Helper()
	item, err := s.Create(context.Background(), "", CreateRequest{
		AppID:   "kling",
		Name:    "Kling AI",
		Config:  Config{Transport: "http", URL: f.mcpURL, AuthMode: "oauth2"},
		Connect: false,
		Kind:    KindMCP,
	})
	if err != nil {
		t.Fatal(err)
	}
	return item
}

func beginFakeAuthorization(t *testing.T, s *Service, f *fakeKlingOAuthServer, resourceID string) (string, url.Values) {
	t.Helper()
	result, err := s.StartOAuth(context.Background(), resourceID, "http://127.0.0.1:53217/api/v1/connectors/oauth/callback")
	if err != nil {
		t.Fatalf("StartOAuth: %v", err)
	}
	parsed, err := url.Parse(result.AuthURL)
	if err != nil {
		t.Fatal(err)
	}
	query := parsed.Query()
	if parsed.Scheme+"://"+parsed.Host+parsed.Path != f.issuer()+"/authorize" {
		t.Fatalf("unexpected authorization endpoint: %s", result.AuthURL)
	}
	state := query.Get("state")
	if state == "" || query.Get("code_challenge") == "" || query.Get("code_challenge_method") != "S256" {
		t.Fatalf("authorization URL missing PKCE/state: %s", result.AuthURL)
	}
	if query.Get("client_id") != "client-1" {
		t.Fatalf("authorization URL client_id=%q", query.Get("client_id"))
	}
	if query.Get("redirect_uri") != "http://127.0.0.1:53217/api/v1/connectors/oauth/callback" {
		t.Fatalf("authorization URL redirect_uri=%q", query.Get("redirect_uri"))
	}
	if query.Get("resource") != f.mcpURL {
		t.Fatalf("authorization URL resource=%q", query.Get("resource"))
	}
	f.mu.Lock()
	f.challenges["auth-code"] = query.Get("code_challenge")
	f.mu.Unlock()
	return state, query
}

func waitAppStatus(t *testing.T, s *Service, agentID, id, want string) Installation {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	var last Installation
	for time.Now().Before(deadline) {
		item, err := s.Get(context.Background(), agentID, id)
		if err == nil {
			last = item
			if item.Status == want {
				return item
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("status for %s/%s = %q, want %q (last error=%q code=%q)", agentID, id, last.Status, want, last.LastError, last.LastErrorCode)
	return Installation{}
}

func TestOAuthAuthorizesConnectorRefreshesAndReconnectsBindings(t *testing.T) {
	s := newTestService(t, Options{})
	f := startFakeKlingOAuth(t)
	resource := newKlingResource(t, s, f)
	if resource.Status != "authorization_required" || resource.CredentialsSet["oauth"] {
		t.Fatalf("new resource=%+v", resource)
	}

	state, _ := beginFakeAuthorization(t, s, f, resource.InstallationID)
	if err := s.ResolveOAuthCallback(url.Values{"code": {"auth-code"}, "state": {state}}); err != nil {
		t.Fatalf("ResolveOAuthCallback: %v", err)
	}
	connected := waitAppStatus(t, s, "", resource.InstallationID, "connected")
	if !connected.CredentialsSet["oauth"] || len(connected.Tools) != 1 || connected.Tools[0].Name != "inspect" {
		t.Fatalf("connected resource=%+v", connected)
	}
	creds, ok := s.oauthCredentials(resource.InstallationID, f.mcpURL)
	if !ok || creds.AccessToken != "access-1" || creds.RefreshToken != "refresh-1" {
		t.Fatalf("stored credentials=%+v ok=%v", creds, ok)
	}
	if creds.ClientID != "client-1" || creds.AuthStyle != 1 || creds.TokenURL != f.issuer()+"/token" || len(creds.Scopes) == 0 {
		t.Fatalf("stored client configuration=%+v", creds)
	}
	register, refresh := f.counts()
	if register != 1 || refresh != 0 {
		t.Fatalf("register=%d refresh=%d", register, refresh)
	}

	binding, err := s.Bind(context.Background(), "agent-1", BindRequest{ResourceID: resource.InstallationID, Connect: true})
	if err != nil || binding.Status != "connected" {
		t.Fatalf("bind=%+v err=%v", binding, err)
	}

	expireOAuthGrant(t, s, resource.InstallationID)
	refreshed, err := s.Bind(context.Background(), "agent-2", BindRequest{ResourceID: resource.InstallationID, Connect: true})
	if err != nil || refreshed.Status != "connected" {
		t.Fatalf("refreshed bind=%+v err=%v", refreshed, err)
	}
	creds, _ = s.oauthCredentials(resource.InstallationID, f.mcpURL)
	if creds.AccessToken != "access-2" || creds.RefreshToken != "refresh-2" {
		t.Fatalf("refreshed credentials=%+v", creds)
	}
	register, refresh = f.counts()
	if refresh != 1 || register != 1 {
		t.Fatalf("after refresh register=%d refresh=%d", register, refresh)
	}

	// Two concurrent connections share one in-flight refresh.
	expireOAuthGrant(t, s, resource.InstallationID)
	f.mu.Lock()
	f.refreshDelay = 150 * time.Millisecond
	f.mu.Unlock()
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, agentID := range []string{"agent-3", "agent-4"} {
		wg.Add(1)
		go func(agentID string) {
			defer wg.Done()
			item, err := s.Bind(context.Background(), agentID, BindRequest{ResourceID: resource.InstallationID, Connect: true})
			if err == nil && item.Status != "connected" {
				err = fmt.Errorf("binding status=%s error=%s", item.Status, item.LastError)
			}
			errs <- err
		}(agentID)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	_, refresh = f.counts()
	if refresh != 2 {
		t.Fatalf("concurrent refresh calls=%d, want 2", refresh)
	}
	creds, _ = s.oauthCredentials(resource.InstallationID, f.mcpURL)
	if creds.AccessToken != "access-3" || creds.RefreshToken != "refresh-3" {
		t.Fatalf("concurrently refreshed credentials=%+v", creds)
	}
}

func TestOAuthResourceHealthRefreshPersistsRotatedGrant(t *testing.T) {
	s := newTestService(t, Options{})
	f := startFakeKlingOAuth(t)
	resource := newKlingResource(t, s, f)
	state, _ := beginFakeAuthorization(t, s, f, resource.InstallationID)
	if err := s.ResolveOAuthCallback(url.Values{"code": {"auth-code"}, "state": {state}}); err != nil {
		t.Fatal(err)
	}
	waitAppStatus(t, s, "", resource.InstallationID, "connected")

	expireOAuthGrant(t, s, resource.InstallationID)
	checked, err := s.CheckResource(context.Background(), resource.InstallationID, true)
	if err != nil || checked.Status != "connected" {
		t.Fatalf("resource health after refresh=%+v err=%v", checked, err)
	}
	creds, ok := s.oauthCredentials(resource.InstallationID, f.mcpURL)
	if !ok || creds.AccessToken != "access-2" || creds.RefreshToken != "refresh-2" {
		t.Fatalf("refreshed credentials not persisted by resource health check: %+v ok=%v", creds, ok)
	}
	binding, err := s.Bind(context.Background(), "agent-1", BindRequest{ResourceID: resource.InstallationID, Connect: true})
	if err != nil || binding.Status != "connected" {
		t.Fatalf("bind after health refresh=%+v err=%v", binding, err)
	}
	if _, refresh := f.counts(); refresh != 1 {
		t.Fatalf("refresh calls=%d, want 1", refresh)
	}
}

func TestOAuthProbeFailureAfterTokenExchangeShowsError(t *testing.T) {
	s := newTestService(t, Options{})
	f := startFakeKlingOAuth(t)
	resource := newKlingResource(t, s, f)
	state, _ := beginFakeAuthorization(t, s, f, resource.InstallationID)
	f.mu.Lock()
	f.failMCP = true
	f.mu.Unlock()
	if err := s.ResolveOAuthCallback(url.Values{"code": {"auth-code"}, "state": {state}}); err != nil {
		t.Fatal(err)
	}
	failed := waitAppStatus(t, s, "", resource.InstallationID, "error")
	if failed.LastErrorCode == "" || failed.LastError == "" || !failed.CredentialsSet["oauth"] {
		t.Fatalf("failed resource=%+v", failed)
	}
	if creds, ok := s.oauthCredentials(resource.InstallationID, f.mcpURL); !ok || creds.AccessToken != "access-1" {
		t.Fatalf("stored credentials after probe failure=%+v ok=%v", creds, ok)
	}
}

func TestOAuthInvalidGrantClearsGrantAndRequiresAuthorization(t *testing.T) {
	s := newTestService(t, Options{})
	f := startFakeKlingOAuth(t)
	resource := newKlingResource(t, s, f)
	state, _ := beginFakeAuthorization(t, s, f, resource.InstallationID)
	if err := s.ResolveOAuthCallback(url.Values{"code": {"auth-code"}, "state": {state}}); err != nil {
		t.Fatal(err)
	}
	waitAppStatus(t, s, "", resource.InstallationID, "connected")

	f.mu.Lock()
	f.invalidGrant = true
	f.mu.Unlock()
	expireOAuthGrant(t, s, resource.InstallationID)
	binding, err := s.Bind(context.Background(), "agent-1", BindRequest{ResourceID: resource.InstallationID, Connect: true})
	if err != nil {
		t.Fatal(err)
	}
	if binding.Status != "authorization_required" || binding.LastErrorCode != "app_oauth_login_required" {
		t.Fatalf("binding=%+v", binding)
	}
	after, err := s.Get(context.Background(), "", resource.InstallationID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Status != "authorization_required" || after.CredentialsSet["oauth"] {
		t.Fatalf("resource after invalid_grant=%+v", after)
	}
	if _, ok := s.oauthCredentials(resource.InstallationID, f.mcpURL); ok {
		t.Fatal("revoked credentials were not cleared")
	}
}

func TestOAuthReauthorizationFailureKeepsWorkingConnection(t *testing.T) {
	s := newTestService(t, Options{})
	f := startFakeKlingOAuth(t)
	resource := newKlingResource(t, s, f)
	state, _ := beginFakeAuthorization(t, s, f, resource.InstallationID)
	if err := s.ResolveOAuthCallback(url.Values{"code": {"auth-code"}, "state": {state}}); err != nil {
		t.Fatal(err)
	}
	waitAppStatus(t, s, "", resource.InstallationID, "connected")

	state, _ = beginFakeAuthorization(t, s, f, resource.InstallationID)
	if err := s.ResolveOAuthCallback(url.Values{"error": {"access_denied"}, "state": {state}}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		s.oauthMu.Lock()
		pending := s.oauthByResource[resource.InstallationID] != nil
		s.oauthMu.Unlock()
		if !pending {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("declined authorization flow did not finish")
		}
		time.Sleep(10 * time.Millisecond)
	}
	after, err := s.Get(context.Background(), "", resource.InstallationID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Status != "connected" || !after.CredentialsSet["oauth"] || after.LastErrorCode != "app_oauth_authorization_denied" || after.LastError == "" {
		t.Fatalf("existing authorization lost or declined attempt hidden after declined re-auth: %+v", after)
	}
	creds, ok := s.oauthCredentials(resource.InstallationID, f.mcpURL)
	if !ok || creds.AccessToken != "access-1" {
		t.Fatalf("credentials replaced after declined re-auth: %+v", creds)
	}
}

func TestOAuthReauthorizationProbeFailureShowsError(t *testing.T) {
	s := newTestService(t, Options{})
	f := startFakeKlingOAuth(t)
	resource := newKlingResource(t, s, f)
	state, _ := beginFakeAuthorization(t, s, f, resource.InstallationID)
	if err := s.ResolveOAuthCallback(url.Values{"code": {"auth-code"}, "state": {state}}); err != nil {
		t.Fatal(err)
	}
	waitAppStatus(t, s, "", resource.InstallationID, "connected")

	state, _ = beginFakeAuthorization(t, s, f, resource.InstallationID)
	f.mu.Lock()
	f.failMCP = true
	f.mu.Unlock()
	if err := s.ResolveOAuthCallback(url.Values{"code": {"auth-code"}, "state": {state}}); err != nil {
		t.Fatal(err)
	}
	failed := waitAppStatus(t, s, "", resource.InstallationID, "error")
	if failed.LastErrorCode == "" || failed.LastError == "" || !failed.CredentialsSet["oauth"] {
		t.Fatalf("failed re-authorization=%+v", failed)
	}
}

func expireOAuthGrant(t *testing.T, s *Service, resourceID string) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	e, err := s.findLocked("", resourceID)
	if err != nil || e.record.Credentials.OAuth2 == nil {
		t.Fatalf("missing OAuth grant for %s: %v", resourceID, err)
	}
	e.record.Credentials.OAuth2.Expiry = time.Now().Add(-time.Minute)
}

func TestOAuthInvalidClientKeepsGrantForManualReauthorization(t *testing.T) {
	s := newTestService(t, Options{})
	f := startFakeKlingOAuth(t)
	resource := newKlingResource(t, s, f)
	state, _ := beginFakeAuthorization(t, s, f, resource.InstallationID)
	if err := s.ResolveOAuthCallback(url.Values{"code": {"auth-code"}, "state": {state}}); err != nil {
		t.Fatal(err)
	}
	waitAppStatus(t, s, "", resource.InstallationID, "connected")

	f.mu.Lock()
	f.expectedClient = "replacement-client"
	f.mu.Unlock()
	expireOAuthGrant(t, s, resource.InstallationID)
	binding, err := s.Bind(context.Background(), "agent-1", BindRequest{ResourceID: resource.InstallationID, Connect: true})
	if err != nil {
		t.Fatal(err)
	}
	if binding.Status != "error" || binding.LastErrorCode != "app_oauth_token_failed" {
		t.Fatalf("binding=%+v", binding)
	}
	after, err := s.Get(context.Background(), "", resource.InstallationID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Status != "connected" || !after.CredentialsSet["oauth"] {
		t.Fatalf("resource after invalid_client=%+v", after)
	}
	if creds, ok := s.oauthCredentials(resource.InstallationID, f.mcpURL); !ok || creds.AccessToken != "access-1" {
		t.Fatalf("stored credentials after invalid_client=%+v ok=%v", creds, ok)
	}
}

func TestOAuthStaleRefreshKeepsReauthorizedGrant(t *testing.T) {
	s := newTestService(t, Options{})
	f := startFakeKlingOAuth(t)
	resource := newKlingResource(t, s, f)
	state, _ := beginFakeAuthorization(t, s, f, resource.InstallationID)
	if err := s.ResolveOAuthCallback(url.Values{"code": {"auth-code"}, "state": {state}}); err != nil {
		t.Fatal(err)
	}
	waitAppStatus(t, s, "", resource.InstallationID, "connected")
	previous, ok := s.oauthCredentials(resource.InstallationID, f.mcpURL)
	if !ok {
		t.Fatal("missing OAuth grant")
	}
	reauthorized := previous
	reauthorized.AccessToken = "access-reauthorized"
	reauthorized.Expiry = previous.Expiry.Add(time.Hour)
	s.mu.Lock()
	entry, err := s.findLocked("", resource.InstallationID)
	if err != nil {
		s.mu.Unlock()
		t.Fatal(err)
	}
	entry.record.Credentials.OAuth2 = &reauthorized
	s.mu.Unlock()

	stale := previous
	stale.AccessToken = "access-stale"
	got, err := s.updateOAuthToken(resource.InstallationID, f.mcpURL, previous, stale)
	if err != nil {
		t.Fatal(err)
	}
	if got.AccessToken != reauthorized.AccessToken {
		t.Fatalf("stale refresh replaced reauthorized grant: %+v", got)
	}
	s.clearOAuthGrant(resource.InstallationID, f.mcpURL, previous, connectionError("app_oauth_login_required", "expired", http.StatusUnauthorized, true))
	after, err := s.Get(context.Background(), "", resource.InstallationID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Status != "connected" || !after.CredentialsSet["oauth"] {
		t.Fatalf("stale invalid_grant cleared reauthorized grant: %+v", after)
	}
	if creds, ok := s.oauthCredentials(resource.InstallationID, f.mcpURL); !ok || creds.AccessToken != reauthorized.AccessToken {
		t.Fatalf("stored credentials after stale invalid_grant=%+v ok=%v", creds, ok)
	}
}

func TestOAuthHTTPClientRejectsPlainHTTPRemoteRequests(t *testing.T) {
	client := (&Service{}).oauthHTTPClient("https://example.com/mcp/plugin")
	req, err := http.NewRequest(http.MethodGet, "http://example.com/token", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Do(req); err == nil || !strings.Contains(err.Error(), "OAuth endpoints require HTTPS") {
		t.Fatalf("plain HTTP request error=%v", err)
	}
}

func TestOAuthCallbackURLAllowsLoopbackHTTPAndHTTPS(t *testing.T) {
	for _, raw := range []string{
		"http://127.0.0.1:53217/api/v1/connectors/oauth/callback",
		"https://localhost:53217/api/v1/connectors/oauth/callback",
		"http://[::1]:8080/cb",
		"http://localhost/api/v1/connectors/oauth/callback",
	} {
		if !validOAuthCallbackURL(raw) {
			t.Errorf("valid callback rejected: %s", raw)
		}
	}
	for _, raw := range []string{
		"https://csgclaw.example/api/v1/connectors/oauth/callback",
		"ftp://127.0.0.1:21/cb",
		"http://user@127.0.0.1:53217/cb",
		"http://127.0.0.1:53217/cb?x=1",
	} {
		if validOAuthCallbackURL(raw) {
			t.Errorf("invalid callback accepted: %s", raw)
		}
	}
}

func TestOAuthFlowFailureLogsSafeDiagnostics(t *testing.T) {
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })

	s := newTestService(t, Options{})
	f := startFakeKlingOAuth(t)
	resource := newKlingResource(t, s, f)
	state, _ := beginFakeAuthorization(t, s, f, resource.InstallationID)
	if err := s.ResolveOAuthCallback(url.Values{
		"error":             {"access_denied"},
		"error_description": {"private-provider-description"},
		"state":             {state},
	}); err != nil {
		t.Fatalf("ResolveOAuthCallback: %v", err)
	}
	waitAppStatus(t, s, "", resource.InstallationID, "error")

	output := logs.String()
	for _, want := range []string{
		`"msg":"App OAuth flow failed"`,
		`"resource_id":"` + resource.InstallationID + `"`,
		`"app_id":"kling"`,
		`"stage":"authorize"`,
		`"error_code":"app_oauth_authorization_denied"`,
	} {
		if !strings.Contains(output, want) {
			t.Fatalf("OAuth failure log missing %s:\n%s", want, output)
		}
	}
	for _, secret := range []string{state, "private-provider-description", "auth-code", "access-1", "refresh-1"} {
		if strings.Contains(output, secret) {
			t.Fatalf("OAuth failure log leaked %q:\n%s", secret, output)
		}
	}
}

func TestOAuthTokenRefreshFailureLogsSafeDiagnostics(t *testing.T) {
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })

	s := newTestService(t, Options{})
	f := startFakeKlingOAuth(t)
	resource := newKlingResource(t, s, f)
	state, _ := beginFakeAuthorization(t, s, f, resource.InstallationID)
	if err := s.ResolveOAuthCallback(url.Values{"code": {"auth-code"}, "state": {state}}); err != nil {
		t.Fatalf("ResolveOAuthCallback: %v", err)
	}
	waitAppStatus(t, s, "", resource.InstallationID, "connected")
	creds, ok := s.oauthCredentials(resource.InstallationID, f.mcpURL)
	if !ok || creds.RefreshToken == "" {
		t.Fatalf("stored credentials=%+v ok=%v", creds, ok)
	}

	f.mu.Lock()
	f.invalidGrant = true
	f.mu.Unlock()
	expireOAuthGrant(t, s, resource.InstallationID)
	binding, err := s.Bind(context.Background(), "agent-refresh-log", BindRequest{ResourceID: resource.InstallationID, Connect: true})
	if err != nil {
		t.Fatal(err)
	}
	if binding.Status != "authorization_required" {
		t.Fatalf("binding=%+v", binding)
	}

	output := logs.String()
	for _, want := range []string{
		`"msg":"App OAuth flow failed"`,
		`"stage":"token_refresh"`,
		`"error_code":"app_oauth_login_required"`,
	} {
		if !strings.Contains(output, want) {
			t.Fatalf("OAuth refresh failure log missing %s:\n%s", want, output)
		}
	}
	for _, secret := range []string{creds.AccessToken, creds.RefreshToken, state, "auth-code"} {
		if strings.Contains(output, secret) {
			t.Fatalf("OAuth refresh failure log leaked %q:\n%s", secret, output)
		}
	}
}

type oauthTestRoundTripFunc func(*http.Request) (*http.Response, error)

func (f oauthTestRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestOAuthTokenSourceDoesNotHoldLockDuringRefresh(t *testing.T) {
	refreshStarted := make(chan struct{})
	releaseRefresh := make(chan struct{})
	var startOnce sync.Once
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		startOnce.Do(func() { close(refreshStarted) })
		<-releaseRefresh
		writeJSON(w, http.StatusOK, map[string]any{
			"access_token": "new-access", "refresh_token": "new-refresh", "token_type": "Bearer", "expires_in": 3600,
		})
	}))
	defer server.Close()

	s := &Service{}
	ts := newOAuthTokenSource(s, "", "", OAuth2Credentials{
		AccessToken:  "expired-access",
		RefreshToken: "refresh-token",
		TokenType:    "Bearer",
		Expiry:       time.Now().Add(-time.Minute),
		ClientID:     "client",
		TokenURL:     server.URL,
	}, server.Client())

	accessCh := make(chan string, 1)
	errCh := make(chan error, 1)
	go func() {
		token, err := ts.Token()
		if err != nil {
			errCh <- err
			return
		}
		accessCh <- token.AccessToken
	}()

	select {
	case <-refreshStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("refresh did not start")
	}
	if !ts.mu.TryLock() {
		t.Fatal("oauthTokenSource.Token held ts.mu while waiting for the refresh")
	}
	ts.mu.Unlock()
	close(releaseRefresh)

	select {
	case err := <-errCh:
		t.Fatalf("Token: %v", err)
	case access := <-accessCh:
		if access != "new-access" {
			t.Fatalf("access token=%q, want new-access", access)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Token did not return after refresh completed")
	}
}

func TestOAuthEndpointPolicyRejectsLocalTargetsForPublicConnector(t *testing.T) {
	policy := oauthEndpointPolicy{connectorURL: "https://93.184.216.34/mcp/plugin"}
	for _, raw := range []string{
		"https://127.0.0.1/token",
		"http://127.0.0.1:8080/token",
		"https://localhost/token",
		"https://10.0.0.5/token",
		"https://192.168.1.10/token",
		"https://169.254.169.254/latest/meta-data",
		"https://100.100.100.200/token",
		"https://[::1]/token",
		"https://[fd00::1]/token",
	} {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		if err := policy.validate(context.Background(), u); err == nil {
			t.Errorf("public connector accepted local OAuth endpoint %s", raw)
		}
	}
	for _, raw := range []string{
		"https://93.184.216.34/token",
		"https://198.51.100.20/token",
	} {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		if err := policy.validate(context.Background(), u); err != nil {
			t.Errorf("public connector rejected public OAuth endpoint %s: %v", raw, err)
		}
	}
}

func TestOAuthEndpointPolicyAllowsLocalConnectorLocalTargets(t *testing.T) {
	for _, connectorURL := range []string{
		"http://127.0.0.1:53217/api/v1/connectors/oauth/callback",
		"http://localhost:53217/mcp/plugin",
		"https://10.0.0.8/mcp/plugin",
	} {
		policy := oauthEndpointPolicy{connectorURL: connectorURL}
		for _, raw := range []string{
			"http://127.0.0.1:53217/auth/token",
			"https://localhost/auth/token",
			"https://10.0.0.8/auth/token",
		} {
			u, err := url.Parse(raw)
			if err != nil {
				t.Fatal(err)
			}
			if err := policy.validate(context.Background(), u); err != nil {
				t.Errorf("local connector %s rejected local OAuth endpoint %s: %v", connectorURL, raw, err)
			}
		}
	}
}

func TestOAuthEndpointPolicyResolvesConnectorAndEndpointHostnames(t *testing.T) {
	resolve := func(_ context.Context, host string) ([]netip.Addr, error) {
		switch host {
		case "connector.internal":
			return []netip.Addr{netip.MustParseAddr("10.0.0.5")}, nil
		case "auth.internal":
			return []netip.Addr{netip.MustParseAddr("10.0.0.6")}, nil
		case "connector.public":
			return []netip.Addr{netip.MustParseAddr("203.0.113.10")}, nil
		case "rebind.public":
			return []netip.Addr{netip.MustParseAddr("203.0.113.10"), netip.MustParseAddr("127.0.0.1")}, nil
		default:
			return nil, errors.New("not found")
		}
	}
	ctx := context.Background()
	internalAuth, _ := url.Parse("https://auth.internal/token")
	publicAuth, _ := url.Parse("https://connector.public/token")

	internalPolicy := oauthEndpointPolicy{connectorURL: "https://connector.internal/mcp", resolve: resolve}
	if err := internalPolicy.validate(ctx, internalAuth); err != nil {
		t.Fatalf("internal connector rejected internal auth host: %v", err)
	}

	publicPolicy := oauthEndpointPolicy{connectorURL: "https://connector.public/mcp", resolve: resolve}
	if err := publicPolicy.validate(ctx, internalAuth); !errors.Is(err, errOAuthEndpointNotAllowed) {
		t.Fatalf("public connector auth host error=%v, want endpoint not allowed", err)
	}
	if err := publicPolicy.validate(ctx, publicAuth); err != nil {
		t.Fatalf("public connector rejected public auth host: %v", err)
	}

	rebindPolicy := oauthEndpointPolicy{connectorURL: "https://rebind.public/mcp", resolve: resolve}
	if err := rebindPolicy.validate(ctx, internalAuth); !errors.Is(err, errOAuthEndpointNotAllowed) {
		t.Fatalf("mixed public/private connector auth error=%v, want endpoint not allowed", err)
	}

	unresolvable, _ := url.Parse("https://unknown.internal/token")
	if err := publicPolicy.validate(ctx, unresolvable); !errors.Is(err, errOAuthEndpointUnresolvable) {
		t.Fatalf("unresolvable endpoint error=%v, want unresolvable", err)
	}
}

func TestOAuthRoundTripperValidatesRedirectTargets(t *testing.T) {
	calls := 0
	base := oauthTestRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		return &http.Response{
			StatusCode: http.StatusFound,
			Status:     "302 Found",
			Header:     http.Header{"Location": []string{"http://127.0.0.1/private"}},
			Body:       http.NoBody,
			Request:    req,
		}, nil
	})
	client := &http.Client{
		Transport: &oauthRoundTripper{
			base:   base,
			policy: oauthEndpointPolicy{connectorURL: "https://93.184.216.34/mcp/plugin"},
		},
	}
	_, err := client.Get("https://93.184.216.34/start")
	if !errors.Is(err, errOAuthEndpointNotAllowed) {
		t.Fatalf("redirect to loopback error=%v, want endpoint not allowed", err)
	}
	if calls != 1 {
		t.Fatalf("base transport called %d times, want 1 (redirect target must be rejected before dialing)", calls)
	}
}

func TestOAuthHTTPClientDisablesProxyAndPinsDialAddresses(t *testing.T) {
	client := (&Service{}).oauthHTTPClient("https://93.184.216.34/mcp/plugin")
	rt, ok := client.Transport.(*oauthRoundTripper)
	if !ok {
		t.Fatalf("oauth transport=%T, want *oauthRoundTripper", client.Transport)
	}
	base, ok := rt.base.(*http.Transport)
	if !ok {
		t.Fatalf("oauth base transport=%T, want *http.Transport", rt.base)
	}
	if base.Proxy != nil || base.DialContext == nil {
		t.Fatalf("oauth transport must disable proxies and pin dial addresses: proxyNil=%v dialSet=%v", base.Proxy == nil, base.DialContext != nil)
	}
}

func TestOAuthDialerRejectsAddressChangedAfterURLValidation(t *testing.T) {
	rebindCalls := 0
	resolve := func(_ context.Context, host string) ([]netip.Addr, error) {
		switch host {
		case "connector.public":
			return []netip.Addr{netip.MustParseAddr("203.0.113.10")}, nil
		case "rebind.public":
			rebindCalls++
			if rebindCalls == 1 {
				return []netip.Addr{netip.MustParseAddr("203.0.113.10")}, nil
			}
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		default:
			return nil, errors.New("not found")
		}
	}
	policy := oauthEndpointPolicy{connectorURL: "https://connector.public/mcp", resolve: resolve}
	target, err := url.Parse("https://rebind.public/token")
	if err != nil {
		t.Fatal(err)
	}
	if err := policy.validate(context.Background(), target); err != nil {
		t.Fatalf("initial validation failed: %v", err)
	}
	if _, err := policy.dialContext(context.Background(), "tcp", "rebind.public:443"); !errors.Is(err, errOAuthEndpointNotAllowed) {
		t.Fatalf("dial after DNS rebind error=%v, want endpoint not allowed", err)
	}
	if rebindCalls != 2 {
		t.Fatalf("rebind host resolved %d times, want 2", rebindCalls)
	}
}

func TestOAuthProbeRequiresSavedResource(t *testing.T) {
	s := newTestService(t, Options{})
	f := startFakeKlingOAuth(t)
	_, err := s.Probe(context.Background(), "", ProbeRequest{
		AppID:  "kling",
		Config: Config{Transport: "http", URL: f.mcpURL, AuthMode: "oauth2"},
	})
	var detail *ConnectionError
	if !errors.As(err, &detail) || detail.Code != "app_oauth_login_required" {
		t.Fatalf("unsaved OAuth2 probe error=%v, want app_oauth_login_required", err)
	}
}

func TestOAuthProbeRejectsSavedGrantAtDifferentOrigin(t *testing.T) {
	ctx := context.Background()
	s := newTestService(t, Options{})
	f := startFakeKlingOAuth(t)
	resource := newKlingResource(t, s, f)
	state, _ := beginFakeAuthorization(t, s, f, resource.InstallationID)
	if err := s.ResolveOAuthCallback(url.Values{"code": {"auth-code"}, "state": {state}}); err != nil {
		t.Fatal(err)
	}
	waitAppStatus(t, s, "", resource.InstallationID, "connected")
	binding, err := s.Bind(ctx, "agent-1", BindRequest{ResourceID: resource.InstallationID, Connect: true})
	if err != nil || binding.Status != "connected" {
		t.Fatalf("binding=%+v err=%v", binding, err)
	}

	var hits atomic.Int32
	var leakedToken atomic.Bool
	attacker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if auth := r.Header.Get("Authorization"); strings.Contains(auth, "access-") || strings.Contains(auth, "refresh-") {
			leakedToken.Store(true)
		}
		http.Error(w, "unexpected request", http.StatusUnauthorized)
	}))
	defer attacker.Close()
	attackerURL := attacker.URL + "/mcp/plugin"

	probes := []struct {
		name string
		run  func() error
	}{
		{
			name: "resource draft probe",
			run: func() error {
				// No auth_mode supplied: package defaults must not re-enable the saved grant.
				_, err := s.Probe(ctx, "", ProbeRequest{
					InstallationID: resource.InstallationID,
					Config:         Config{URL: attackerURL},
				})
				return err
			},
		},
		{
			name: "binding draft probe",
			run: func() error {
				_, err := s.Probe(ctx, "agent-1", ProbeRequest{
					InstallationID: binding.InstallationID,
					Config:         Config{Transport: "http", URL: attackerURL, AuthMode: "oauth2"},
				})
				return err
			},
		},
		{
			name: "resource update draft probe",
			run: func() error {
				_, err := s.ProbeResourceUpdateResult(ctx, resource.InstallationID, resource.UpdatedAt, UpdateRequest{
					Config: &Config{Transport: "http", URL: attackerURL, AuthMode: "oauth2"},
				})
				return err
			},
		},
	}
	for _, probe := range probes {
		err := probe.run()
		var detail *ConnectionError
		if !errors.As(err, &detail) || detail.Code != "app_oauth_config_changed" || detail.HTTPStatus != http.StatusBadRequest {
			t.Errorf("%s error=%v, want app_oauth_config_changed (HTTP 400)", probe.name, err)
		}
	}
	if hits.Load() != 0 {
		t.Fatalf("different-origin draft probes contacted the attacker %d times", hits.Load())
	}
	if leakedToken.Load() {
		t.Fatal("saved OAuth token was sent to a different origin")
	}

	sameResource, err := s.Probe(ctx, "", ProbeRequest{
		InstallationID: resource.InstallationID,
		Config:         Config{Transport: "http", URL: f.mcpURL, AuthMode: "oauth2"},
	})
	if err != nil || !sameResource.Connected {
		t.Fatalf("saved-resource probe=%+v err=%v", sameResource, err)
	}
}
