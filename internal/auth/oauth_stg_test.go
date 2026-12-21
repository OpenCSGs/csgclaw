package auth

import (
	"net/http"
	"os"
	"testing"
)

// Exercise the registered public client without following the redirect to
// the consent page or accessing the developer's browser session.
func TestOAuthSTGAuthorization(t *testing.T) {
	if os.Getenv("CSGCLAW_TEST_OAUTH_STG") != "1" {
		t.Skip("set CSGCLAW_TEST_OAUTH_STG=1 to contact STG")
	}
	s := &Service{Store: newTestStore(t)}
	u := beginLogin(t, s, StageOpenCSGBaseURL)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, u.String(), nil)
	if err != nil {
		t.Fatal("invalid authorization URL")
	}
	resp, err := oauthHTTPClient(nil).Do(req)
	if err != nil {
		t.Fatal("STG authorization request failed")
	}
	defer resp.Body.Close()
	loc, err := resp.Location()
	if err != nil || resp.StatusCode != http.StatusFound {
		t.Fatalf("expected STG consent redirect, got HTTP %d", resp.StatusCode)
	}
	if loc.Scheme+"://"+loc.Host != StageOpenCSGBaseURL || loc.Path != "/oauth/authorize" || loc.Query().Get("flow_token") == "" || loc.Query().Has("error_code") {
		t.Fatalf("unexpected STG redirect to %s (client rejected: %t)", loc.Path, loc.Query().Has("error_code"))
	}
}
