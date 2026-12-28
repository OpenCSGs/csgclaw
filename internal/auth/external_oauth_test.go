package auth

import (
	"net/http"
	"net/url"
	"testing"

	"golang.org/x/oauth2"
)

func TestExternalOAuthDoesNotChangeWorkspaceLogin(t *testing.T) {
	for _, tc := range []struct {
		name, sandboxName, gateway, redirectURI string
	}{
		{"local", "", "", "http://127.0.0.1:30971/oauth/callback"},
		{"hosted", "sandbox-123", "https://qa.opencsg.com/aigateway/v1", "https://qa.opencsg.com/aigateway/v1/sandbox-oauth/callback"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("CSGCLAW_NAME", tc.sandboxName)
			t.Setenv("CSGHUB_AIGATEWAY_URL", tc.gateway)
			testExternalOAuthGrant(t, tc.redirectURI)
		})
	}
}

func testExternalOAuthGrant(t *testing.T, redirectURI string) {
	t.Helper()
	store := newTestStore(t)
	original := Record{Account: Account{UserID: "workspace", BaseURL: QACSGHubBaseURL}, Tokens: Tokens{AccessToken: "existing"}}
	if err := store.Save(original); err != nil {
		t.Fatal(err)
	}
	var authorize url.Values
	exchanges, revocations := 0, 0
	service := Service{Store: store, HTTPClient: loginClient(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/oauth-authorization-server":
			writeJSON(t, w, loginMetadata(DefaultOpenCSGBaseURL))
		case "/api/v1/oauth/token":
			exchanges++
			_ = r.ParseForm()
			if r.Form.Get("client_id") != "csgclaw" || r.Form.Get("redirect_uri") != authorize.Get("redirect_uri") ||
				oauth2.S256ChallengeFromVerifier(r.Form.Get("code_verifier")) != authorize.Get("code_challenge") {
				t.Fatal("invalid PKCE exchange")
			}
			writeJSON(t, w, map[string]any{"token_type": "Bearer", "access_token": "connector-access", "refresh_token": "connector-refresh", "expires_in": 1800})
		case "/hf/api/whoami-v2":
			if r.Header.Get("Authorization") != "Bearer connector-access" {
				t.Fatal("missing connector credential")
			}
			writeJSON(t, w, map[string]string{"name": "alice"})
		case "/api/v1/user/alice":
			writeJSON(t, w, map[string]any{"data": map[string]string{"username": "alice", "uuid": "u1"}})
		case "/api/v1/oauth/revoke":
			revocations++
			_ = r.ParseForm()
			if r.Form.Get("token") != "connector-refresh" {
				t.Fatal("wrong grant revoked")
			}
		default:
			t.Fatalf("unexpected endpoint %s", r.URL.Path)
		}
	})}
	pending, loginURL, err := service.BeginExternalOAuth(t.Context(), testLoginCallback)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(loginURL)
	if err != nil {
		t.Fatal(err)
	}
	authorize = u.Query()
	if scopes := authorize["scope"]; len(scopes) != 1 || scopes[0] != "user:read" {
		t.Fatalf("connector scope = %q, want user:read", scopes)
	}
	if authorize.Get("redirect_uri") != redirectURI {
		t.Fatalf("unexpected authorization callback %q", authorize.Get("redirect_uri"))
	}
	values := url.Values{"state": {pending.State()}, "iss": {DefaultOpenCSGBaseURL}, "code": {"one-use"}}
	bad := url.Values{"state": {pending.State()}, "iss": {StageOpenCSGBaseURL}, "code": {"one-use"}}
	if _, err := service.CompleteExternalOAuth(t.Context(), pending, bad); err == nil || exchanges != 0 {
		t.Fatal("untrusted issuer reached token exchange")
	}
	credential, err := service.CompleteExternalOAuth(t.Context(), pending, values)
	if err != nil || credential.Username != "alice" || credential.AccessToken != "connector-access" || exchanges != 1 {
		t.Fatalf("connector authorization failed: %v", err)
	}
	if err := credential.Close(t.Context()); err != nil || revocations != 1 {
		t.Fatalf("connector grant was not revoked: %v", err)
	}
	stored, found, err := store.Load()
	if err != nil || !found || stored.Account.UserID != "workspace" || stored.Tokens.AccessToken != "existing" {
		t.Fatal("connector changed workspace login")
	}
}
