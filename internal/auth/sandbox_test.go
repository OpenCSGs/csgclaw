package auth

import "testing"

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
