package auth

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/oauth2"
)

type loginTransport func(*http.Request) *http.Response

func (f loginTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r), nil
}

func loginClient(handler http.HandlerFunc) *http.Client {
	return &http.Client{Transport: loginTransport(func(r *http.Request) *http.Response {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w.Result()
	})}
}

const testLoginCallback = "http://localhost:30971/api/v1/auth/callback"
const testReturnURL = "http://localhost:30971/#/workspace"

func loginMetadata(site string) oauthMetadata {
	return oauthMetadata{
		Issuer: site, Authorize: site + "/api/v1/oauth/authorize",
		Token: site + "/api/v1/oauth/token", Revoke: site + "/api/v1/oauth/revoke",
		Methods: []string{"S256"}, SupportsIssuer: true,
	}
}

func beginLogin(t *testing.T, s *Service, site string) *url.URL {
	t.Helper()
	response, err := s.Login(t.Context(), LoginOptions{
		OpenCSGBaseURL: site, CallbackURL: testLoginCallback, ReturnURL: testReturnURL,
	})
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(response.LoginURL)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestOAuthBrowserLogin(t *testing.T) {
	for _, site := range []string{StageOpenCSGBaseURL, QACSGHubBaseURL, DefaultOpenCSGBaseURL, "https://custom.example.test"} {
		t.Run(site, func(t *testing.T) {
			env := EnvironmentForOpenCSGBaseURL(site)
			service := Service{Store: newTestStore(t)}
			var authorize url.Values
			posted := 0
			service.HTTPClient = loginClient(func(w http.ResponseWriter, r *http.Request) {
				origin := r.URL.Scheme + "://" + r.URL.Host
				if origin != site {
					t.Fatalf("request origin = %q, want login site %q", origin, site)
				}
				switch r.URL.Path {
				case "/.well-known/oauth-authorization-server":
					writeJSON(t, w, loginMetadata(origin))
				case "/api/v1/oauth/token":
					posted++
					if err := r.ParseForm(); err != nil {
						t.Fatal(err)
					}
					form := r.PostForm
					if r.Method != http.MethodPost || r.Header.Get("Authorization") != "" || form.Has("client_secret") ||
						form.Get("grant_type") != "authorization_code" || form.Get("code") != "single-use" ||
						form.Get("client_id") != "csgclaw" || form.Get("redirect_uri") != authorize.Get("redirect_uri") ||
						len(form.Get("code_verifier")) < 43 || oauth2.S256ChallengeFromVerifier(form.Get("code_verifier")) != authorize.Get("code_challenge") {
						t.Fatal("invalid public PKCE exchange")
					}
					writeJSON(t, w, map[string]any{"token_type": "Bearer", "access_token": "access", "refresh_token": "refresh", "expires_in": 1800})
				case "/hf/api/whoami-v2", "/api/v1/user/alice":
					if r.Header.Get("Authorization") != "Bearer access" {
						t.Fatal("missing bearer")
					}
					if r.URL.Path == "/hf/api/whoami-v2" {
						writeJSON(t, w, map[string]string{"name": "alice"})
						return
					}
					writeJSON(t, w, map[string]any{"data": map[string]string{"username": "alice", "uuid": "u1", "nickname": "Alice"}})
				default:
					t.Fatalf("unexpected endpoint %s", r.URL.Path)
				}
			})
			u := beginLogin(t, &service, site)
			if !service.pendingOAuthOrigin(env.CSGHubBaseURL) || service.pendingOAuthOrigin("https://other.example") {
				t.Fatal("unexpected callback origin policy")
			}
			authorize = u.Query()
			if u.Scheme+"://"+u.Host+u.Path != env.CSGHubBaseURL+"/api/v1/oauth/authorize" ||
				authorize.Get("redirect_uri") != "http://127.0.0.1:30971/oauth/callback" ||
				authorize.Get("client_id") != "csgclaw" || authorize.Get("scope") != "*" || authorize.Get("response_type") != "code" ||
				authorize.Get("code_challenge_method") != "S256" || len(authorize.Get("state")) < 32 ||
				authorize.Has("code_verifier") || authorize.Has("return_url") || authorize.Has("auth_state") {
				t.Fatal("invalid authorization request")
			}
			callback := service
			values := url.Values{"code": {"single-use"}, "state": {authorize.Get("state")}, "iss": {env.CSGHubBaseURL},
				"opencsg_base_url": {"https://other.example"}, "return_url": {"http://127.0.0.1:1234/"}, "ai_gateway_base_url": {"https://other.example"}}
			got, err := callback.CompleteCallback(t.Context(), values)
			if err != nil || got != testReturnURL {
				t.Fatalf("redirect = %s, err = %v", got, err)
			}
			record, found, err := service.Store.Load()
			if err != nil || !found || record.OAuth == nil || record.OAuth.RefreshToken != "refresh" || record.OAuth.ID == "" ||
				!record.OAuth.ExpiresAt.After(time.Now().Add(29*time.Minute)) || record.Tokens.AccessToken != "access" ||
				record.Account.LoginMethod != LoginMethodOAuth || record.Account.BaseURL != env.CSGHubBaseURL ||
				record.Account.UserUUID != "u1" || record.Account.UserID != "alice" || record.Account.Name != "Alice" {
				t.Fatalf("wrong persisted login, err = %v", err)
			}
			gateway, found, err := service.Store.LoadCSGHubProviderCredentials()
			if err != nil || !found || gateway.AIGatewayBaseURL != env.AIGatewayBaseURL || gateway.AIGatewayBuiltinAPIKey != "" {
				t.Fatalf("wrong gateway, err = %v", err)
			}
			if _, err = callback.CompleteCallback(t.Context(), values); !IsCallbackValidationError(err) || posted != 1 {
				t.Fatal("replayed code exchanged")
			}
			if _, err = callback.CompleteCallback(t.Context(), url.Values{"jwt_token": {testJWT("other", "u2")}}); !IsCallbackValidationError(err) {
				t.Fatal("bare SSO callback replaced OAuth login")
			}
		})
	}
}

func TestDesktopStartupDiscoversLoginWithoutChangingAccount(t *testing.T) {
	const site = "https://custom.example.test"
	for _, tc := range []struct {
		name     string
		response int
		path     string
	}{
		{"OAuth", http.StatusOK, "/api/v1/oauth/authorize"},
		{"SSO", http.StatusNotFound, "/sso/login"},
		{"offline", http.StatusServiceUnavailable, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := newTestStore(t)
			record := Record{Account: Account{UserID: "alice", BaseURL: site}, Tokens: Tokens{AccessToken: "existing"}}
			if err := store.Save(record); err != nil {
				t.Fatal(err)
			}
			var paths []string
			client := loginClient(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Host != "custom.example.test" || r.Header.Get("Authorization") != "" {
					t.Fatal("unexpected site or credentials in startup request")
				}
				paths = append(paths, r.URL.Path)
				if tc.response == http.StatusOK {
					writeJSON(t, w, loginMetadata(site))
				} else {
					w.WriteHeader(tc.response)
				}
			})
			s := Service{Store: store, HTTPClient: client, startupDiscovery: new(atomic.Pointer[siteDiscovery])}
			err := s.PrepareDesktopLogin(t.Context())
			if (err != nil) != (tc.path == "") {
				t.Fatalf("startup discovery: %v", err)
			}
			want := []string{"/.well-known/oauth-authorization-server"}
			if tc.response == http.StatusNotFound {
				want = append(want, "/api/v1/oauth/metadata")
			}
			if !slices.Equal(paths, want) {
				t.Fatalf("discovery paths = %v, want %v", paths, want)
			}
			if tc.path != "" {
				u := beginLogin(t, &s, site)
				if u.Path != tc.path || !slices.Equal(paths, want) {
					t.Fatalf("login path = %s, discovery requests = %v", u.Path, paths)
				}
			} else if s.startupDiscovery.Load() != nil {
				t.Fatal("cached a failed discovery")
			}
			got, found, err := store.Load()
			if err != nil || !found || got.Tokens != record.Tokens || got.Account.UserID != record.Account.UserID {
				t.Fatal("startup changed the existing login")
			}
		})
	}
}

func TestOAuthRedirectURI(t *testing.T) {
	meta := loginMetadata(StageOpenCSGBaseURL)
	for _, tc := range []struct{ input, want string }{
		{"http://localhost/api/v1/auth/callback", "http://127.0.0.1/oauth/callback"},
		{"http://127.0.0.1:30971/oauth/callback", "http://127.0.0.1:30971/oauth/callback"},
		{"https://app.example/tenant/api/v1/auth/callback", "https://app.example/tenant/oauth/callback"},
		{"https://app.example/tenant/other", ""},
	} {
		login := browserLogin{environment: EnvironmentForOpenCSGBaseURL(StageOpenCSGBaseURL)}
		_, err := login.authorizationURL(&meta, tc.input)
		if (err != nil) != (tc.want == "") || login.redirectURI != tc.want {
			t.Errorf("callback %q gave redirect_uri %q, err %v", tc.input, login.redirectURI, err)
		}
	}
}

func TestOAuthCallbackBinding(t *testing.T) {
	now := time.Now()
	service := &Service{Store: newTestStore(t), Now: func() time.Time { return now }, HTTPClient: loginClient(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/.well-known/oauth-authorization-server" {
			t.Fatalf("unexpected endpoint %s", r.URL.Path)
		}
		writeJSON(t, w, loginMetadata(QACSGHubBaseURL))
	})}
	state := beginLogin(t, service, QACSGHubBaseURL).Query().Get("state")
	for _, values := range []url.Values{
		{"iss": {QACSGHubBaseURL}, "code": {"x"}},
		{"iss": {StageOpenCSGBaseURL}, "state": {state}, "code": {"x"}},
		{"state": {state}, "code": {"x"}},
		{"iss": {QACSGHubBaseURL}, "state": {state, state}, "code": {"x"}},
		{"iss": {QACSGHubBaseURL}, "state": {"wrong"}, "code": {"x"}},
		{"iss": {QACSGHubBaseURL}, "state": {state}, "jwt_token": {"x"}},
	} {
		values.Set("return_url", "http://localhost:1234")
		if got, err := service.CompleteCallback(t.Context(), values); !IsCallbackValidationError(err) || got != "" || CallbackReturnURL(values, "") != "" {
			t.Fatal("accepted invalid authorization response")
		}
	}
	values := url.Values{"state": {state}, "iss": {QACSGHubBaseURL}, "error": {"access_denied"}}
	if got, err := service.CompleteCallback(t.Context(), values); !IsCallbackValidationError(err) || got != testReturnURL {
		t.Fatal("missing bound failure redirect")
	}
	values.Set("state", beginLogin(t, service, QACSGHubBaseURL).Query().Get("state"))
	now = now.Add(15 * time.Minute)
	if got, err := service.CompleteCallback(t.Context(), values); !IsCallbackValidationError(err) || got != "" {
		t.Fatal("expired callback accepted")
	}
}

func TestOAuthMetadataTrust(t *testing.T) {
	for _, test := range []struct {
		name   string
		change func(*oauthMetadata)
	}{
		{"issuer", func(m *oauthMetadata) { m.Issuer = StageOpenCSGBaseURL }},
		{"authorize", func(m *oauthMetadata) { m.Authorize = "https://attacker.example/authorize" }},
		{"token", func(m *oauthMetadata) { m.Token = "https://attacker.example/token" }},
		{"revoke", func(m *oauthMetadata) { m.Revoke = "https://attacker.example/revoke" }},
		{"PKCE", func(m *oauthMetadata) { m.Methods = []string{"plain"} }},
		{"missing issuer parameter", func(m *oauthMetadata) { m.SupportsIssuer = false }},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := loginClient(func(w http.ResponseWriter, r *http.Request) {
				m := loginMetadata(DefaultCSGHubBaseURL)
				test.change(&m)
				writeJSON(t, w, m)
			})
			if ok, err := ProbeOAuthSite(t.Context(), client, DefaultOpenCSGBaseURL); err == nil || ok {
				t.Fatal("accepted untrusted metadata")
			}
		})
	}
	for _, status := range []int{302, 404, 500} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			s := &Service{Store: newTestStore(t), HTTPClient: loginClient(func(w http.ResponseWriter, r *http.Request) {
				if status == 302 {
					w.Header().Set("Location", "/errors/not-found")
				}
				w.WriteHeader(status)
			})}
			for _, site := range []string{DefaultOpenCSGBaseURL, StageOpenCSGBaseURL, QACSGHubBaseURL, "https://custom.example.test"} {
				if status == 500 {
					if ok, err := ProbeOAuthSite(t.Context(), s.HTTPClient, site); ok || err == nil {
						t.Fatalf("%s accepted unavailable metadata", site)
					}
				} else if u := beginLogin(t, s, site); u.Path != "/sso/login" {
					t.Fatalf("%s did not use SSO", site)
				}
			}
		})
	}
}

func TestOAuthDiscoveryUsesSecondEndpoint(t *testing.T) {
	const site = "https://partner.example.test"
	for _, status := range []int{http.StatusOK, http.StatusServiceUnavailable} {
		client := loginClient(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/.well-known/oauth-authorization-server":
				http.NotFound(w, r)
			case "/api/v1/oauth/metadata":
				w.WriteHeader(status)
				writeJSON(t, w, loginMetadata(site))
			default:
				t.Fatalf("unexpected discovery path %s", r.URL.Path)
			}
		})
		ok, err := ProbeOAuthSite(t.Context(), client, site)
		if ok != (status == http.StatusOK) || (err != nil) != (status != http.StatusOK) {
			t.Fatalf("second endpoint returned %d: OAuth = %t, error = %v", status, ok, err)
		}
	}
}

func TestOAuthFailedIdentityRevokesGrant(t *testing.T) {
	revoked := false
	s := &Service{Store: newTestStore(t), HTTPClient: loginClient(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/oauth-authorization-server":
			w.WriteHeader(http.StatusNotFound)
		case "/api/v1/oauth/metadata":
			writeJSON(t, w, loginMetadata(StageOpenCSGBaseURL))
		case "/api/v1/oauth/token":
			writeJSON(t, w, map[string]any{"token_type": "Bearer", "expires_in": 1800, "access_token": "access", "refresh_token": "refresh"})
		case "/hf/api/whoami-v2":
			http.Error(w, "sensitive", 401)
		case "/api/v1/oauth/revoke":
			revoked = r.PostFormValue("token") == "refresh"
		default:
			t.Fatalf("unexpected endpoint %s", r.URL.Path)
		}
	})}
	u := beginLogin(t, s, StageOpenCSGBaseURL)
	values := url.Values{"iss": {StageOpenCSGBaseURL}, "state": {u.Query().Get("state")}, "code": {"code"}}
	got, err := s.CompleteCallback(t.Context(), values)
	if err == nil || strings.Contains(err.Error(), "sensitive") || got != testReturnURL || !revoked {
		t.Fatal("identity failure did not retire grant safely")
	}
}

func TestOAuthSitePinning(t *testing.T) {
	s := &Service{Store: newTestStore(t), HTTPClient: loginClient(func(w http.ResponseWriter, r *http.Request) { t.Fatal("unexpected request") })}
	for _, opt := range []LoginOptions{
		{OpenCSGBaseURL: QACSGHubBaseURL, CSGHubBaseURL: "https://other.example"},
		{OpenCSGBaseURL: StageOpenCSGBaseURL, AIGatewayBaseURL: "https://other.example"},
	} {
		opt.CallbackURL = testLoginCallback
		if _, err := s.Login(t.Context(), opt); err == nil {
			t.Fatal("accepted endpoint override")
		}
	}
}

func TestBrowserLoginSupersededDuringIdentityCheck(t *testing.T) {
	s := &Service{Store: newTestStore(t)}
	var next *url.URL
	revoked := false
	s.HTTPClient = loginClient(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/oauth-authorization-server":
			writeJSON(t, w, loginMetadata("https://"+r.URL.Host))
		case "/api/v1/oauth/token":
			writeJSON(t, w, map[string]any{"token_type": "Bearer", "access_token": "access", "refresh_token": "refresh", "expires_in": 1800})
		case "/hf/api/whoami-v2":
			next = beginLogin(t, s, QACSGHubBaseURL)
			writeJSON(t, w, map[string]string{"name": "alice"})
		case "/api/v1/user/alice":
			writeJSON(t, w, map[string]any{"data": map[string]string{"username": "alice", "uuid": "u1"}})
		case "/api/v1/oauth/revoke":
			revoked = r.PostFormValue("token") == "refresh"
		default:
			t.Fatalf("unexpected endpoint %s", r.URL.Path)
		}
	})
	u := beginLogin(t, s, StageOpenCSGBaseURL)
	values := url.Values{"iss": {StageOpenCSGBaseURL}, "state": {u.Query().Get("state")}, "code": {"code"}}
	if _, err := s.CompleteCallback(t.Context(), values); !IsCallbackValidationError(err) || !revoked {
		t.Fatal("superseded grant accepted")
	}
	if _, found, err := s.Store.Load(); found || err != nil {
		t.Fatalf("old grant was stored, err = %v", err)
	}
	decline := url.Values{"iss": {QACSGHubBaseURL}, "state": {next.Query().Get("state")}, "error": {"access_denied"}}
	if got, err := s.CompleteCallback(t.Context(), decline); !IsCallbackValidationError(err) || got != testReturnURL {
		t.Fatal("lost pending login for QA")
	}
}

func TestLegacyBrowserLoginBoundToSite(t *testing.T) {
	const site = "https://custom.example.test"
	s := &Service{Store: newTestStore(t), HTTPClient: loginClient(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Host != "custom.example.test" {
			t.Fatal("sent credentials to a different site")
		}
		if r.URL.Path == "/api/v1/user/alice/tokens" {
			writeJSON(t, w, map[string]any{"data": []map[string]string{{"token": "git-access"}}})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	})}
	u := beginLogin(t, s, site)
	cb, err := url.Parse(u.Query().Get("redirect_url"))
	if err != nil {
		t.Fatal(err)
	}
	values := cb.Query()
	values.Set("jwt_token", testJWT("alice", "u1"))
	values.Set("csghub_base_url", "https://other.example")
	values.Set("return_url", "http://localhost:2345")
	if got, err := s.CompleteCallback(t.Context(), values); err != nil || got != testReturnURL {
		t.Fatalf("legacy callback failed: %v", err)
	}
	if _, err := s.CompleteCallback(t.Context(), values); !IsCallbackValidationError(err) {
		t.Fatal("accepted replayed SSO callback")
	}
}

func TestBrowserLoginSupersededDuringDiscovery(t *testing.T) {
	for _, action := range []string{"new login", "logout", "account change", "failed login"} {
		t.Run(action, func(t *testing.T) {
			started := make(chan struct{})
			resume := make(chan struct{})
			s := Service{Store: newTestStore(t), HTTPClient: loginClient(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Host == "opencsg-stg.com" {
					close(started)
					select {
					case <-resume:
					case <-r.Context().Done():
						return
					}
				} else if action == "failed login" {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				writeJSON(t, w, loginMetadata("https://"+r.URL.Host))
			})}
			done := make(chan error, 1)
			go func() {
				resp, err := s.Login(t.Context(), LoginOptions{OpenCSGBaseURL: StageOpenCSGBaseURL, CallbackURL: testLoginCallback})
				if resp.LoginURL != "" {
					err = fmt.Errorf("superseded login returned a browser URL")
				}
				done <- err
			}()
			<-started
			var next *url.URL
			switch action {
			case "new login":
				next = beginLogin(t, &s, QACSGHubBaseURL)
			case "logout":
				if _, err := s.Logout(t.Context()); err != nil {
					t.Fatal(err)
				}
			case "account change":
				record := Record{Account: Account{BaseURL: QACSGHubBaseURL}, Tokens: Tokens{AccessToken: "other"}}
				if err := s.saveAccount(t.Context(), s.Store, record, nil); err != nil {
					t.Fatal(err)
				}
			case "failed login":
				if _, err := s.Login(t.Context(), LoginOptions{OpenCSGBaseURL: QACSGHubBaseURL, CallbackURL: testLoginCallback}); err == nil {
					t.Fatal("expected discovery failure")
				}
			}
			close(resume)
			if err := <-done; !IsCallbackValidationError(err) {
				t.Fatalf("expected superseded login error, got %v", err)
			}
			if next != nil {
				decline := url.Values{"state": {next.Query().Get("state")}, "iss": {QACSGHubBaseURL}, "error": {"access_denied"}}
				if got, err := s.CompleteCallback(t.Context(), decline); !IsCallbackValidationError(err) || got != testReturnURL {
					t.Fatal("newer QA login lost after earlier discovery returned")
				}
			}
			browserLogins.Lock()
			pending := browserLogins.pending[s.Store.path]
			browserLogins.Unlock()
			if pending != nil {
				t.Fatal("stale browser login retained")
			}
		})
	}
}
