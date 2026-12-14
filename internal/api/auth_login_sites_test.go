package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"csgclaw/internal/auth"
)

func TestFetchLoginSites(t *testing.T) {
	const site = `{"sites":[{"id":"main","url":"https://opencsg.com","icon":"data:image/png;base64,AAAA","locales":{"en":{"title":"OpenCSG Main Site"},"zh":{"title":"OpenCSG主站"}}}]}`
	for _, tc := range []struct {
		name      string
		status    int
		body      string
		wantError bool
	}{
		{name: "public catalog", status: 200, body: site},
		{name: "upstream error", status: 503, wantError: true},
		{name: "invalid catalog", status: 200, body: `{"sites":[{"id":"main","url":"javascript:alert(1)"}]}`, wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/relay/v1/login-sites" {
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
				}
				if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
					t.Error("sent credentials with a pre-login request")
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer proxy.Close()
			got, err := fetchLoginSites(t.Context(), proxy.Client(), proxy.URL)
			if (err != nil) != tc.wantError {
				t.Fatalf("unexpected error %v", err)
			}
			if err == nil && (len(got.Sites) != 1 || got.Sites[0].ID != "main") {
				t.Fatalf("unexpected catalog %+v", got)
			}
		})
	}
}

type failingTransport struct{}

func (failingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("catalog unreachable")
}

func TestAuthLoginSitesFallsBackToMainSite(t *testing.T) {
	original := loginSitesHTTPClient
	loginSitesHTTPClient = &http.Client{Transport: failingTransport{}}
	t.Cleanup(func() { loginSitesHTTPClient = original })

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/login-sites", nil)
	(&Handler{}).handleAuthLoginSites(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var catalog loginSiteCatalog
	if err := json.Unmarshal(rec.Body.Bytes(), &catalog); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(catalog.Sites) != 1 {
		t.Fatalf("sites = %d, want 1", len(catalog.Sites))
	}
	site := catalog.Sites[0]
	if site.ID != "main" || site.URL != auth.DefaultOpenCSGBaseURL {
		t.Fatalf("unexpected fallback site %+v", site)
	}
	if !strings.HasPrefix(site.Icon, "data:image/svg+xml;base64,") {
		t.Fatalf("fallback icon = %q", site.Icon)
	}
	if site.Locales["zh"].Title == "" || site.Locales["en"].Title == "" {
		t.Fatalf("fallback site is missing locale titles: %+v", site.Locales)
	}
}
