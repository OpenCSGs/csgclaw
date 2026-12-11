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

func TestTokenLoginEndpointMappings(t *testing.T) {
	stage := Environment{StageOpenCSGBaseURL, StageCSGHubBaseURL, StageAIGatewayBaseURL}
	sites := []Environment{DefaultEnvironment(), stage}
	for _, site := range []string{
		"https://sanxia.opencsg.com", "https://openeast.opencsg.com", "https://aihub.gxzs.top",
		"https://yan.opencsg.com", "https://jai.opencsg.com", "https://opencsg.io", "https://private.test/platform",
	} {
		sites = append(sites, Environment{site, site, site + "/aigateway/v1"})
	}
	for _, want := range sites {
		for _, in := range []Environment{
			{OpenCSGBaseURL: want.OpenCSGBaseURL}, {CSGHubBaseURL: want.CSGHubBaseURL + "/"},
			{AIGatewayBaseURL: want.AIGatewayBaseURL}, {AIGatewayBaseURL: strings.TrimSuffix(want.AIGatewayBaseURL, "/v1")},
		} {
			got, err := resolveTokenLoginEnvironment(in)
			if err != nil || got != want {
				t.Errorf("input %+v: got %+v, want %+v, err %v", in, got, want, err)
			}
		}
	}
	stg, err := resolveTokenLoginEnvironment(Environment{AIGatewayBaseURL: "https://aigateway.opencsg-stg.com"})
	if err != nil || stg != stage {
		t.Errorf("legacy STG gateway: %+v, %v", stg, err)
	}
	for _, want := range []Environment{DefaultEnvironment(), stage} {
		want.CSGHubBaseURL = "http://hub.internal"
		got, err := resolveTokenLoginEnvironment(Environment{CSGHubBaseURL: want.CSGHubBaseURL, AIGatewayBaseURL: want.AIGatewayBaseURL})
		if err != nil || got != want {
			t.Errorf("public gateway with internal Hub: got %+v, want %+v, error %v", got, want, err)
		}
	}
	for _, in := range []Environment{{}, {AIGatewayBaseURL: "https://unrelated.test/v1"}, {AIGatewayBaseURL: "https://aigateway.unrelated.test/v1"}} {
		if got, err := resolveTokenLoginEnvironment(in); err != nil || got != (Environment{}) {
			t.Errorf("unidentified site %+v resolved to %+v, error %v", in, got, err)
		}
	}
	for _, in := range []Environment{
		{OpenCSGBaseURL: "https://user@site.test"}, {CSGHubBaseURL: "file:///hub"},
		{AIGatewayBaseURL: "https://site.test/aigateway/v1?key=secret"},
	} {
		if _, err := resolveTokenLoginEnvironment(in); err == nil {
			t.Error("invalid explicit endpoint accepted")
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
		case "/mismatch/hf/api/whoami-v2", "/no-uuid/hf/api/whoami-v2":
			fmt.Fprint(w, `{"name":"alice"}`)
		case "/mismatch/api/v1/user/alice":
			fmt.Fprint(w, `{"data":{"username":"bob","uuid":"id-2"}}`)
		case "/no-uuid/api/v1/user/alice":
			fmt.Fprint(w, `{"data":{"username":"alice"}}`)
		case "/no-user/hf/api/whoami-v2":
			fmt.Fprint(w, `{}`)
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
	opts := Environment{
		OpenCSGBaseURL: "https://site.example.test", CSGHubBaseURL: hub.URL + "/hub", AIGatewayBaseURL: "https://gateway.example.test/api",
	}
	if _, err := svc.EnsureTokenLogin(t.Context(), token, opts); err != nil {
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
	for _, reason := range []string{"bad", "redirect", "mismatch", "no-uuid", "no-user"} {
		t.Run(reason, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "state.json")
			service := Service{Store: NewStore(path)}
			if err := service.Store.SaveCSGHubProviderCredentials(CSGHubProviderCredentials{AIGatewayBuiltinAPIKey: "fixture-key"}); err != nil {
				t.Fatal(err)
			}
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			_, err = service.EnsureTokenLogin(t.Context(), token, Environment{CSGHubBaseURL: hub.URL + "/" + reason})
			if err == nil || strings.Contains(err.Error(), token) {
				t.Fatal("expected a redacted login error")
			}
			after, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(before, after) {
				t.Fatal("rejected login changed saved state")
			}
		})
	}
}
