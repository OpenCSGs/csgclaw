package api

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"csgclaw/internal/auth"
)

type oauthAPITransport func(*http.Request) string

func (f oauthAPITransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(f(r)))}, nil
}

func TestDesktopOAuthCallback(t *testing.T) {
	const site = auth.StageOpenCSGBaseURL
	const local = "http://127.0.0.1:30301"
	svc := auth.Default()
	old := *svc
	t.Cleanup(func() { *svc = old })
	dir := t.TempDir()
	client := &http.Client{Transport: oauthAPITransport(func(r *http.Request) string {
		if "https://"+r.URL.Host != site {
			t.Fatalf("unexpected host %s", r.URL.Host)
		}
		switch r.URL.Path {
		case "/.well-known/oauth-authorization-server":
			return `{"issuer":"` + site + `","authorization_endpoint":"` + site + `/api/v1/oauth/authorize","token_endpoint":"` + site + `/api/v1/oauth/token","revocation_endpoint":"` + site + `/api/v1/oauth/revoke","code_challenge_methods_supported":["S256"],"authorization_response_iss_parameter_supported":true}`
		case "/api/v1/oauth/token":
			return `{"access_token":"test-access","token_type":"Bearer","refresh_token":"test-refresh","expires_in":1800}`
		case "/hf/api/whoami-v2":
			return `{"name":"alice"}`
		case "/api/v1/user/alice":
			return `{"data":{"username":"alice","uuid":"u1"}}`
		default:
			t.Fatalf("unexpected path %s", r.URL.Path)
			return ""
		}
	})}
	*svc = auth.Service{Store: auth.NewStoreWithProviderPath(filepath.Join(dir, "state.json"), filepath.Join(dir, "provider.json")), HTTPClient: client}
	if _, err := probeAuthSite(t.Context(), client, site); err != nil {
		t.Fatal(err)
	}
	h := &Handler{runtimeDistribution: "electron"}
	routes := h.Routes()
	login := func() url.Values {
		req := httptest.NewRequest("POST", local+"/api/v1/auth/login", strings.NewReader(`{"return_url":"`+local+`/settings","opencsg_base_url":"`+site+`"}`))
		w := httptest.NewRecorder()
		routes.ServeHTTP(w, req)
		var reply auth.LoginResponse
		if w.Code != 200 || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") || json.Unmarshal(w.Body.Bytes(), &reply) != nil {
			t.Fatalf("login failed: %s", w.Body.String())
		}
		u, err := url.Parse(reply.LoginURL)
		if err != nil || u.Query().Get("redirect_uri") != local+"/oauth/callback" {
			t.Fatal("incorrect callback address")
		}
		return url.Values{"state": {u.Query().Get("state")}, "iss": {site}}
	}
	callback := func(q url.Values) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", local+"/oauth/callback?"+q.Encode(), nil)
		r.Header.Set("Authorization", "Bearer unrelated")
		w := httptest.NewRecorder()
		r.Header.Set("Sec-Fetch-Site", "cross-site")
		r.Header.Set("Origin", site)
		routes.ServeHTTP(w, r)
		if !strings.Contains(w.Header().Get("Cache-Control"), "no-store") || w.Header().Get("Referrer-Policy") != "no-referrer" {
			t.Fatal("callback privacy headers missing")
		}
		return w
	}
	denied := login()
	denied.Set("error", "access_denied")
	denied.Set("return_url", "https://other.example")
	if w := callback(denied); w.Code != 302 || !strings.HasPrefix(w.Header().Get("Location"), local+"/settings?") {
		t.Fatalf("unexpected failure redirect %s", w.Header().Get("Location"))
	}
	q := login()
	q.Set("code", "one-time-code")
	for _, path := range []string{"/api/v1/auth/callback?jwt_token=legacy&auth_state=fake", "/api/v1/auth/callback?" + q.Encode(), "/oauth/callback?jwt_token=legacy&auth_state=fake"} {
		w := httptest.NewRecorder()
		routes.ServeHTTP(w, httptest.NewRequest(http.MethodGet, local+path, nil))
		if w.Code != http.StatusBadRequest || w.Header().Get("Referrer-Policy") != "no-referrer" {
			t.Fatalf("wrong callback route returned %d", w.Code)
		}
	}
	if w := callback(q); w.Code != 200 || !strings.Contains(w.Body.String(), "Login complete") {
		t.Fatalf("callback %d %s", w.Code, w.Body.String())
	}
	r := httptest.NewRequest("GET", local+"/api/v1/auth/status", nil)
	w := httptest.NewRecorder()
	h.handleAuthStatus(w, r)
	var status auth.Status
	if json.Unmarshal(w.Body.Bytes(), &status) != nil || !status.Authenticated || status.BaseURL != site || strings.Contains(w.Body.String(), "test-access") || strings.Contains(w.Body.String(), "test-refresh") {
		t.Fatal("unexpected status response")
	}
	if token, err := currentOpenCSGAccessToken(r, auth.QACSGHubBaseURL); err == nil || token != "" {
		t.Fatal("cross-site token accepted")
	}
	if token, err := currentOpenCSGAccessToken(r, site); err != nil || token != "test-access" {
		t.Fatal("missing site token")
	}
}
