package auth

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"golang.org/x/oauth2"
)

func TestSandboxOAuthState(t *testing.T) {
	for _, tc := range []struct {
		name   string
		prefix string
	}{
		{"", ""},
		{"  ", ""},
		{"sandbox-123", "sandbox-123:"},
	} {
		t.Run("name="+tc.name, func(t *testing.T) {
			t.Setenv("CSGCLAW_NAME", tc.name)
			t.Setenv("CSGHUB_AIGATEWAY_URL", "https://sandbox.example/aigateway")
			svc := Service{Store: newTestStore(t), HTTPClient: loginClient(func(w http.ResponseWriter, r *http.Request) {
				writeJSON(t, w, loginMetadata(StageOpenCSGBaseURL))
			})}
			authorize := beginLogin(t, &svc, StageOpenCSGBaseURL).Query()
			state := authorize.Get("state")
			nonce := strings.TrimPrefix(state, tc.prefix)
			if !strings.HasPrefix(state, tc.prefix) || len(nonce) != 43 || strings.Contains(nonce, ":") {
				t.Fatal("invalid OAuth state format")
			}
			values := url.Values{"state": {state}, "iss": {StageOpenCSGBaseURL}, "code": {"fixture"}}
			values.Set("state", state+"x")
			if _, err := svc.takeBrowserLogin(values); !IsCallbackValidationError(err) {
				t.Fatal("modified state accepted")
			}
			values.Set("state", state)
			login, err := svc.takeBrowserLogin(values)
			if err != nil {
				t.Fatal(err)
			}
			svc.callback = login
			defer svc.finishBrowserLogin()
			if _, err := svc.takeBrowserLogin(values); !IsCallbackValidationError(err) {
				t.Fatal("replayed state accepted")
			}
		})
	}
}

func TestSandboxOAuthCallbackURL(t *testing.T) {
	for _, tc := range []struct {
		name, gateway, llm, want string
		wantError                bool
	}{
		{"", "invalid", "", "", false},
		{"sandbox", "https://qa.opencsg.com/aigateway/", "", "https://qa.opencsg.com/aigateway/v1/sandbox-oauth/callback", false},
		{"sandbox", "", "https://opencsg.com/aigateway/v1/", "https://opencsg.com/aigateway/v1/sandbox-oauth/callback", false},
		{"sandbox", "", "", "", true},
		{"sandbox", "http://gateway.example/aigateway", "", "", true},
		{"sandbox", "https://user@gateway.example/aigateway", "", "", true},
		{"sandbox", "https://gateway.example/aigateway?x=1", "", "", true},
	} {
		t.Run(tc.name+"/"+tc.gateway+tc.llm, func(t *testing.T) {
			t.Setenv("CSGCLAW_NAME", tc.name)
			t.Setenv("CSGHUB_AIGATEWAY_URL", tc.gateway)
			t.Setenv("CSGCLAW_LLM_BASE_URL", tc.llm)
			got, err := SandboxOAuthCallbackURL()
			if got != tc.want || (err != nil) != tc.wantError {
				t.Fatalf("callback = %q, err = %v", got, err)
			}
		})
	}
}

func TestSandboxOAuthUsesLocalGatewayForCrossEnvironmentLogin(t *testing.T) {
	t.Setenv("CSGCLAW_NAME", "sandbox-123")
	t.Setenv("CSGHUB_AIGATEWAY_URL", "https://qa.opencsg.com/aigateway")
	t.Setenv("CSGCLAW_LLM_BASE_URL", "https://qa.opencsg.com/aigateway/v1")
	const fixed = "https://qa.opencsg.com/aigateway/v1/sandbox-oauth/callback"
	var authorize url.Values
	exchanges := 0
	svc := Service{Store: newTestStore(t), HTTPClient: loginClient(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/oauth-authorization-server":
			writeJSON(t, w, loginMetadata(DefaultOpenCSGBaseURL))
		case "/api/v1/oauth/token":
			exchanges++
			if err := r.ParseForm(); err != nil {
				t.Fatal(err)
			}
			if r.Form.Get("redirect_uri") != fixed || oauth2.S256ChallengeFromVerifier(r.Form.Get("code_verifier")) != authorize.Get("code_challenge") {
				t.Fatal("invalid fixed callback PKCE exchange")
			}
			writeJSON(t, w, map[string]any{"token_type": "Bearer", "access_token": "access", "refresh_token": "refresh", "expires_in": 1800})
		case "/hf/api/whoami-v2":
			writeJSON(t, w, map[string]string{"name": "alice"})
		case "/api/v1/user/alice":
			writeJSON(t, w, map[string]any{"data": map[string]string{"username": "alice", "uuid": "u1"}})
		default:
			t.Fatalf("unexpected endpoint %s", r.URL.Path)
		}
	})}
	response, err := svc.Login(t.Context(), LoginOptions{OpenCSGBaseURL: DefaultOpenCSGBaseURL})
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(response.LoginURL)
	if err != nil {
		t.Fatal(err)
	}
	authorize = u.Query()
	if u.Host != "opencsg.com" || authorize.Get("redirect_uri") != fixed || !strings.HasPrefix(authorize.Get("state"), "sandbox-123:") {
		t.Fatal("authorization did not use the sandbox gateway")
	}
	_, err = svc.CompleteCallback(t.Context(), url.Values{"state": {authorize.Get("state")}, "iss": {DefaultOpenCSGBaseURL}, "code": {"fixture"}})
	if err != nil || exchanges != 1 {
		t.Fatalf("callback failed: %v", err)
	}
}

func TestSandboxEgressUsesInjectedHubURL(t *testing.T) {
	t.Setenv("OPENCSG_SANDBOX_TYPE", "csgclaw")
	t.Setenv("CSGHUB_USER_TOKEN", "csghub-egress-injected")
	t.Setenv("CSGHUB_USER_NAME", "alice")
	t.Setenv("CSGHUB_USER_UUID", "id-1")
	t.Setenv("CSGHUB_BASE_URL", "https://opencsg.com")
	t.Setenv("CSGCLAW_LLM_BASE_URL", "https://gateway.example/v1")
	t.Setenv("CSGCLAW_LLM_API_KEY", "csghub-egress-injected")

	for _, hub := range []string{"https://opencsg.com", "https://api.example/platform"} {
		t.Setenv("CSGHUB_API_BASE_URL", hub+"/")
		status, err := (Store{}).Status()
		if err != nil {
			t.Fatal(err)
		}
		want := Environment{"https://opencsg.com", hub, "https://gateway.example/v1"}
		if got := EnvironmentFromStatus(status); got != want {
			t.Errorf("CSGHUB_API_BASE_URL=%s: got %+v, want %+v", hub, got, want)
		}
	}
}

func TestSandboxEgressDoesNotReuseOrReplaceStoredLogin(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	store, err := DefaultStore()
	if err != nil {
		t.Fatal(err)
	}
	previous := Record{Account: Account{UserID: "previous", BaseURL: "https://previous.example"}, Tokens: Tokens{AccessToken: "previous-token"}}
	if err := store.save(previous, &CSGHubProviderCredentials{AIGatewayBaseURL: "https://previous.example/v1", AIGatewayBuiltinAPIKey: "gk_previous"}); err != nil {
		t.Fatal(err)
	}

	t.Setenv("OPENCSG_SANDBOX_TYPE", "csgclaw")
	t.Setenv("CSGHUB_USER_TOKEN", "csghub-egress-injected")
	t.Setenv("CSGHUB_USER_NAME", "alice")
	t.Setenv("CSGHUB_USER_UUID", "id-1")
	t.Setenv("CSGHUB_API_BASE_URL", "https://hub.example/")
	t.Setenv("CSGHUB_BASE_URL", "")
	t.Setenv("CSGCLAW_LLM_BASE_URL", "https://gateway.example/v1/")
	t.Setenv("CSGCLAW_LLM_API_KEY", "csghub-egress-injected")

	if hub, token, ok, err := store.Credentials(); err != nil || !ok || hub != "https://hub.example" || token != "csghub-egress-injected" {
		t.Fatal("expected the sandbox Hub credentials")
	}
	if gateway, key, ok, err := store.RefreshAIGatewayCredentials(t.Context(), nil); err != nil || !ok || gateway != "https://gateway.example/v1" || key != "csghub-egress-injected" {
		t.Fatal("expected the sandbox gateway credentials")
	}
	for _, name := range []string{"CSGCLAW_LLM_API_KEY", "CSGCLAW_LLM_BASE_URL", "CSGHUB_USER_UUID"} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(name, "")
			if _, err := store.Status(); err == nil {
				t.Fatal("expected incomplete sandbox settings to fail")
			}
		})
	}
	for _, tc := range []struct{ name, value string }{
		{"CSGHUB_USER_TOKEN", "user-token"},
		{"OPENCSG_SANDBOX_TYPE", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(tc.name, tc.value)
			record, ok, err := store.Load()
			if err != nil || !ok || !record.SameLogin(previous) {
				t.Fatal("stored login was changed")
			}
			if _, key, ok, err := store.AIGatewayCredentials(); err != nil || !ok || key != "gk_previous" {
				t.Fatal("stored gateway was changed")
			}
		})
	}
}
