package auth

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEnvironmentForHubBaseURL(t *testing.T) {
	for _, tc := range []struct{ hub, site, gateway string }{
		{DefaultCSGHubBaseURL + "/", DefaultOpenCSGBaseURL, DefaultAIGatewayBaseURL},
		{StageCSGHubBaseURL, StageOpenCSGBaseURL, StageAIGatewayBaseURL},
		{"https://private.example.test/platform/", "https://private.example.test/platform", "https://private.example.test/platform/aigateway/v1"},
	} {
		env := EnvironmentForHubBaseURL(tc.hub)
		if env.OpenCSGBaseURL != tc.site || env.AIGatewayBaseURL != tc.gateway {
			t.Errorf("%s: got %+v", tc.hub, env)
		}
	}
}

func TestTokenLoginValidatesOwnerBeforeSaving(t *testing.T) {
	const token = "fixture-only-token"
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			t.Error("missing bearer token")
		}
		switch r.URL.Path {
		case "/hub/hf/api/whoami-v2":
			fmt.Fprint(w, `{"name":"alice"}`)
		case "/hub/api/v1/user/alice":
			fmt.Fprint(w, `{"data":{"username":"alice","uuid":"id-1","nickname":"Alice","avatar":"alice.png"}}`)
		case "/bad/hf/api/whoami-v2":
			http.Error(w, token, http.StatusUnauthorized)
		case "/redirect/hf/api/whoami-v2":
			http.Redirect(w, r, "/hub/hf/api/whoami-v2", http.StatusFound)
		default:
			t.Errorf("unexpected endpoint %q", r.URL.Path)
		}
	}))
	defer hub.Close()
	path := filepath.Join(t.TempDir(), "state.json")
	svc := Service{Store: NewStore(path)}
	if err := svc.Store.SaveCSGHubProviderCredentials(CSGHubProviderCredentials{AIGatewayBuiltinAPIKey: "gk_previous"}); err != nil {
		t.Fatal(err)
	}
	opts := TokenLoginOptions{Username: "alice", UserUUID: "id-1", Environment: Environment{
		OpenCSGBaseURL: "https://site.example.test", CSGHubBaseURL: hub.URL + "/hub", AIGatewayBaseURL: "https://gateway.example.test/api",
	}}
	if err := svc.LoginWithToken(t.Context(), token, opts); err != nil {
		t.Fatal(err)
	}
	status, err := svc.Status(t.Context())
	if err != nil || !status.Authenticated || status.LoginMethod != LoginMethodToken ||
		status.UserID != "alice" || status.UserUUID != "id-1" || status.Name != "Alice" || status.Avatar != "alice.png" {
		t.Fatalf("unexpected login status: %+v, %v", status, err)
	}
	public, err := json.Marshal(status)
	if err != nil || bytes.Contains(public, []byte("login_method")) || bytes.Contains(public, []byte(token)) {
		t.Fatal("public auth status exposed internal details")
	}
	env := EnvironmentFromStatus(status)
	if env.CSGHubBaseURL != opts.CSGHubBaseURL || env.OpenCSGBaseURL != opts.OpenCSGBaseURL || env.AIGatewayBaseURL != opts.AIGatewayBaseURL+"/v1" {
		t.Fatalf("unexpected environment: %+v", env)
	}
	if _, key, _, err := svc.Store.AIGatewayCredentials(); err != nil || key != "" {
		t.Fatal("old gateway key was not invalidated")
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, hub, username, uuid string }{
		{"unauthorized", hub.URL + "/bad", "alice", "id-1"},
		{"redirect", hub.URL + "/redirect", "alice", "id-1"},
		{"username mismatch", opts.CSGHubBaseURL, "bob", "id-1"},
		{"uuid mismatch", opts.CSGHubBaseURL, "alice", "id-2"},
		{"invalid URL", "https://user@host", "alice", "id-1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := opts
			in.CSGHubBaseURL, in.Username, in.UserUUID = tc.hub, tc.username, tc.uuid
			if err := svc.LoginWithToken(t.Context(), token, in); err == nil || strings.Contains(err.Error(), token) {
				t.Fatal("expected a redacted login error")
			}
			after, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(before, after) {
				t.Fatal("rejected login changed saved state")
			}
		})
	}
}
