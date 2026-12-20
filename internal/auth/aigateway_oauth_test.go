package auth

import (
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestOAuthAIGatewayCredentialsUseLoginSite(t *testing.T) {
	for _, tc := range []struct{ hub, gateway string }{
		{StageCSGHubBaseURL, StageAIGatewayBaseURL},
		{QACSGHubBaseURL, "https://qa.opencsg.com/aigateway/v1"},
		{DefaultCSGHubBaseURL, DefaultAIGatewayBaseURL},
	} {
		t.Run(tc.hub, func(t *testing.T) {
			t.Setenv("CSGHUB_AIGATEWAY_BASE_URL", "https://override.invalid")
			store := newTestStore(t)
			login := testOAuthGrant(tc.hub)
			login.OAuth.ExpiresAt = time.Now().Add(time.Hour)
			if err := store.save(login, &CSGHubProviderCredentials{AIGatewayBaseURL: "https://previous.invalid/v1", AIGatewayBuiltinAPIKey: "gk_previous"}); err != nil {
				t.Fatal(err)
			}
			if base, key, ok, err := store.EnsureAIGatewayCredentials(t.Context(), nil); err != nil || !ok || base != tc.gateway || key != login.Tokens.AccessToken {
				t.Fatalf("wrong OAuth credentials for %s: %v", base, err)
			}
			if base, key, ok, err := store.AIGatewayCredentials(); err != nil || !ok || base != tc.gateway || key != login.Tokens.AccessToken {
				t.Fatalf("wrong cached credentials for %s: %v", base, err)
			}
			if next, err := store.RetryAIGatewayKey(t.Context(), nil, "https://previous.invalid/v1", login.Tokens.AccessToken); err != nil || next != "" {
				t.Fatal("retried a request for another gateway")
			}
		})
	}
}

func TestOAuthAIGatewayRejectsReplacedLogin(t *testing.T) {
	token := func(sid, id string) string {
		data := fmt.Sprintf(`{"sid":%q,"jti":%q,"iss":"https://qa.opencsg.com"}`, sid, id)
		return "header." + base64.RawURLEncoding.EncodeToString([]byte(data)) + ".sig"
	}
	login := testOAuthGrant(QACSGHubBaseURL)
	login.Tokens.AccessToken = token("active", "new")
	login.OAuth.ExpiresAt = time.Now().Add(time.Hour)
	store := newTestStore(t)
	if err := store.Save(login); err != nil {
		t.Fatal(err)
	}
	base := EnvironmentForHubBaseURL(QACSGHubBaseURL).AIGatewayBaseURL
	if next, err := store.RetryAIGatewayKey(t.Context(), nil, base, token("previous", "old")); err != nil || next != "" {
		t.Fatal("cross-session replay")
	}
	if next, err := store.RetryAIGatewayKey(t.Context(), nil, base, token("active", "old")); err != nil || next != login.Tokens.AccessToken {
		t.Fatal("rotated token was not reused")
	}
}

func TestOAuthAIGatewayClientRetriesUnauthorizedOnce(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	var calls, refresh atomic.Int32
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			refresh.Add(1)
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, testRotatedToken)
		case "/aigateway/v1/responses":
			n := calls.Add(1)
			body, _ := io.ReadAll(r.Body)
			if n > 2 || string(body) != "payload" {
				t.Error("unexpected request or missing body")
			}
			want := "Bearer old-access"
			if n == 2 {
				want = "Bearer new-access"
			}
			if r.Header.Get("Authorization") != want {
				t.Error("unexpected bearer")
			}
			w.WriteHeader(http.StatusUnauthorized)
		default:
			t.Errorf("unexpected gateway path %s", r.URL.Path)
		}
	}))
	defer hub.Close()
	store, err := DefaultStore()
	if err != nil {
		t.Fatal(err)
	}
	login := testOAuthGrant(hub.URL)
	login.OAuth.ExpiresAt = time.Now().Add(time.Hour)
	if err := store.Save(login); err != nil {
		t.Fatal(err)
	}
	base, key, ok, err := store.EnsureAIGatewayCredentials(t.Context(), hub.Client())
	if err != nil || !ok {
		t.Fatalf("resolve gateway: %v", err)
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, base+"/responses", strings.NewReader("payload"))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := AIGatewayClient(hub.Client(), base).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if calls.Load() != 2 || refresh.Load() != 1 || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("requests=%d refresh=%d status=%d", calls.Load(), refresh.Load(), resp.StatusCode)
	}
	credentials, _, err := store.LoadCSGHubProviderCredentials()
	if err != nil || credentials.AIGatewayBuiltinAPIKey != "" {
		t.Fatal("OAuth bearer persisted as an API key")
	}
}
