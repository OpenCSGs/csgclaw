package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"csgclaw/internal/auth"
)

func TestAuthLoginTokenStdin(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	const secret = "private-test-token"
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+secret || r.Method != "GET" {
			t.Error("missing bearer token or wrong HTTP method")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/hub/hf/api/whoami-v2":
			fmt.Fprint(w, `{"name":"alice"}`)
		case "/hub/api/v1/user/alice":
			fmt.Fprint(w, `{"data":{"username":"alice","uuid":"id-1","nickname":"Alice","avatar":"alice.png"}}`)
		case "/bad/hf/api/whoami-v2":
			http.Error(w, secret, http.StatusUnauthorized)
		case "/redirect/hf/api/whoami-v2":
			http.Redirect(w, r, "/hub/hf/api/whoami-v2", http.StatusFound)
		default:
			t.Errorf("unexpected request to %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer hub.Close()
	store, err := auth.DefaultStore()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveCSGHubProviderCredentials(auth.CSGHubProviderCredentials{AIGatewayBuiltinAPIKey: "gk_previous"}); err != nil {
		t.Fatal(err)
	}
	run := func(input string, args ...string) error {
		t.Helper()
		app := New()
		var output bytes.Buffer
		app.stdin, app.stdout, app.stderr = strings.NewReader(input), &output, &output
		err := app.Execute(t.Context(), args)
		if strings.Contains(output.String(), secret) || (err != nil && strings.Contains(err.Error(), secret)) {
			t.Fatal("access token leaked into CLI output or error")
		}
		return err
	}
	args := func(base, username, uuid string) []string {
		return []string{"--output", "json", "auth", "login", "--token-stdin",
			"--username", username, "--user-uuid", uuid, "--hub-url", base,
			"--gateway-url", "https://gateway.example.test/api/", "--site-url", "https://site.example.test/"}
	}
	valid := args(hub.URL+"/hub/", "alice", "id-1")
	if err := run(secret+"\n", valid...); err != nil {
		t.Fatal(err)
	}
	status, err := store.Status()
	if err != nil || !status.Authenticated || status.LoginMethod != auth.LoginMethodToken ||
		status.UserID != "alice" || status.UserUUID != "id-1" || status.Name != "Alice" || status.Avatar != "alice.png" {
		t.Fatalf("unexpected login status: %+v, %v", status, err)
	}
	publicStatus, err := json.Marshal(status)
	if err != nil || bytes.Contains(publicStatus, []byte("login_method")) || bytes.Contains(publicStatus, []byte(secret)) {
		t.Fatal("public auth status should not expose internal login details")
	}
	env := auth.EnvironmentFromStatus(status)
	if env.OpenCSGBaseURL != "https://site.example.test" || env.CSGHubBaseURL != hub.URL+"/hub" ||
		env.AIGatewayBaseURL != "https://gateway.example.test/api/v1" {
		t.Fatalf("unexpected login environment: %+v", env)
	}
	if _, key, _, err := store.AIGatewayCredentials(); err != nil || key != "" {
		t.Fatal("login did not invalidate previous gateway key")
	}
	path, err := store.Path()
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, input string
		args        []string
	}{
		{"unauthorized", secret, args(hub.URL+"/bad", "alice", "id-1")},
		{"redirect", secret, args(hub.URL+"/redirect", "alice", "id-1")},
		{"username mismatch", secret, args(hub.URL+"/hub", "bob", "id-1")},
		{"uuid mismatch", secret, args(hub.URL+"/hub", "alice", "id-2")},
		{"missing site", secret, valid[:len(valid)-2]},
		{"invalid hub", secret, args("https://user@host", "alice", "id-1")},
		{"empty", "  ", valid},
		{"multiple lines", secret + "\nsecond", valid},
		{"oversize", strings.Repeat("a", 65537), valid},
		{"model login", "", []string{"auth", "login", "codex"}},
		{"argv token", "", []string{"auth", "login", "--token", secret}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := run(tc.input, tc.args...); err == nil {
				t.Fatal("unexpected login success")
			}
			after, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(before, after) {
				t.Fatal("rejected login changed state")
			}
		})
	}
}
