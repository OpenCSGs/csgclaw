package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"csgclaw/internal/auth"
)

func TestOAuthExpiryResetsRuntimeAndClearsModels(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(400)
		fmt.Fprint(w, `{"error":"invalid_grant"}`)
	}))
	defer h.Close()
	store, err := auth.DefaultStore()
	if err != nil {
		t.Fatal(err)
	}
	record := auth.Record{
		Account: auth.Account{LoginMethod: auth.LoginMethodOAuth, BaseURL: h.URL, UserID: "demo", UserUUID: "id", LoggedInAt: time.Now()},
		Tokens:  auth.Tokens{AccessToken: "old"},
		OAuth: &auth.OAuthSession{
			ID: "grant", Issuer: h.URL, ClientID: "id",
			TokenEndpoint: h.URL + "/token", RevocationEndpoint: h.URL + "/revoke",
			RefreshToken: "old-refresh", ExpiresAt: time.Now().Add(-time.Minute),
		},
	}
	if err := store.Save(record); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, "config.toml")
	writeCachedOpenCSGModelsConfig(t, path)
	resets := 0
	handler := &Handler{environmentRuntimeReset: func() error { resets++; return nil }}
	handler.SetConfigPath(path)
	rec := httptest.NewRecorder()
	handler.Routes().ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/auth/status", nil))
	var status auth.Status
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &status) != nil || status.Authenticated {
		t.Fatal("unexpected status", rec.Code)
	}
	if _, found, err := store.Load(); err != nil || found {
		t.Fatal("grant not removed")
	}
	p := readOpenCSGProvider(t, handler)
	if len(p.Models) > 0 || resets != 1 {
		t.Errorf("signed out with provider status=%s, cached models=%v, runtime resets=%d", p.Status, p.Models, resets)
	}
}
