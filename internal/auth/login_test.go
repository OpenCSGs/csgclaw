package auth

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestScionLoginUsesOpenCSGSSOCallbackURL(t *testing.T) {
	service := &Service{
		HTTPClient:     loginClient(http.NotFound),
		OpenCSGBaseURL: "https://opencsg.example.test",
	}

	returnURL := "http://127.0.0.1:18080/#/dms/room-1"
	callbackURL := "http://127.0.0.1:18080/api/v1/auth/callback"
	login, err := service.Login(context.Background(), LoginOptions{ScionState: "scion",
		ReturnURL:        returnURL,
		CallbackURL:      callbackURL,
		OpenCSGBaseURL:   "https://custom.example.test",
		CSGHubBaseURL:    "https://custom.example.test/",
		AIGatewayBaseURL: "https://custom.example.test/aigateway",
	})
	if err != nil {
		t.Fatalf("Login() error = %v", err)
	}

	parsedLogin, err := url.Parse(login.LoginURL)
	if err != nil {
		t.Fatalf("parse LoginURL: %v", err)
	}
	if got := parsedLogin.Scheme + "://" + parsedLogin.Host + parsedLogin.Path; got != "https://custom.example.test/sso/login" {
		t.Fatalf("login URL base = %q", got)
	}
	redirectURL := parsedLogin.Query().Get("redirect_url")
	if redirectURL == "" {
		t.Fatal("redirect_url is empty")
	}
	parsedRedirect, err := url.Parse(redirectURL)
	if err != nil {
		t.Fatalf("parse redirect_url: %v", err)
	}
	if got := parsedRedirect.Scheme + "://" + parsedRedirect.Host + parsedRedirect.Path; got != callbackURL {
		t.Fatalf("redirect callback = %q, want %q", got, callbackURL)
	}
	if raw := parsedRedirect.Query().Get(callbackAuthStateParam); raw == "" || strings.Contains(raw, "&") {
		t.Fatalf("auth_state = %q, want single packed value", raw)
	}
	values := loginCallbackStateQuery(t, parsedRedirect)
	if got := values.Get("return_url"); got != returnURL {
		t.Fatalf("return_url = %q, want %q", got, returnURL)
	}
	if got := values.Get("opencsg_base_url"); got != "https://custom.example.test" {
		t.Fatalf("opencsg_base_url = %q", got)
	}
	if got := values.Get("csghub_base_url"); got != "https://custom.example.test" {
		t.Fatalf("csghub_base_url = %q", got)
	}
	if got := values.Get("ai_gateway_base_url"); got != "https://custom.example.test/aigateway/v1" {
		t.Fatalf("ai_gateway_base_url = %q", got)
	}
}

func TestScionLoginUsesAdvertisedCallbackAndReturnURLs(t *testing.T) {
	service := &Service{}
	advertiseBaseURL := "https://custom.example.test/aigateway/v1/sandboxes/jared-1784118727"
	returnURL := advertiseBaseURL + "/#/workspace"
	callbackURL := advertiseBaseURL + "/api/v1/auth/callback"

	login, err := service.Login(context.Background(), LoginOptions{ScionState: "scion",
		ReturnURL:        returnURL,
		CallbackURL:      callbackURL,
		AdvertiseBaseURL: advertiseBaseURL,
		OpenCSGBaseURL:   "https://custom.example.test",
	})
	if err != nil {
		t.Fatalf("Login() error = %v", err)
	}
	parsedLogin, err := url.Parse(login.LoginURL)
	if err != nil {
		t.Fatalf("parse LoginURL: %v", err)
	}
	parsedCallback, err := url.Parse(parsedLogin.Query().Get("redirect_url"))
	if err != nil {
		t.Fatalf("parse redirect_url: %v", err)
	}
	if got := parsedCallback.Scheme + "://" + parsedCallback.Host + parsedCallback.Path; got != callbackURL {
		t.Fatalf("redirect callback = %q, want %q", got, callbackURL)
	}
	if got := loginCallbackStateQuery(t, parsedCallback).Get("return_url"); got != returnURL {
		t.Fatalf("return_url = %q, want %q", got, returnURL)
	}
}

func TestCallbackReadsPackedAuthState(t *testing.T) {
	returnURL := "http://127.0.0.1:18080/#/dms/room-1783408363036922000"
	callbackURL := scionCallbackURL("http://127.0.0.1:18080/api/v1/auth/callback", Environment{
		OpenCSGBaseURL:   "https://opencsg-stg.com",
		CSGHubBaseURL:    "https://opencsg-stg.com",
		AIGatewayBaseURL: "https://opencsg-stg.com/aigateway/v1",
	}, returnURL, "scion")
	parsedCallback, err := url.Parse(callbackURL)
	if err != nil {
		t.Fatalf("parse callback URL: %v", err)
	}
	values := parsedCallback.Query()
	values.Set("jwt_token", testJWT("alice", "user-1"))
	values = callbackValuesWithAuthState(values)

	if got := callbackReturnURL(values, ""); got != returnURL {
		t.Fatalf("callbackReturnURL() = %q, want %q", got, returnURL)
	}
}

func TestPackedAuthStateSurvivesUnescapedOAuthState(t *testing.T) {
	returnURL := "http://127.0.0.1:18080/#/tasks"
	callbackURL := scionCallbackURL("http://127.0.0.1:18080/api/v1/auth/callback", Environment{
		OpenCSGBaseURL:   "https://opencsg-stg.com",
		CSGHubBaseURL:    "https://opencsg-stg.com",
		AIGatewayBaseURL: "https://opencsg-stg.com/aigateway/v1",
	}, returnURL, "scion")
	opencsgCallback, err := url.Parse("https://opencsg-stg.com/api/v1/callback/casdoor?code=oauth-code&state=" + callbackURL)
	if err != nil {
		t.Fatalf("parse OpenCSG callback URL: %v", err)
	}
	state := opencsgCallback.Query().Get("state")
	if state != callbackURL {
		t.Fatalf("state = %q, want full callback URL", state)
	}
	parsedState, err := url.Parse(state)
	if err != nil {
		t.Fatalf("parse state callback URL: %v", err)
	}
	values := loginCallbackStateQuery(t, parsedState)
	if got := values.Get("return_url"); got != returnURL {
		t.Fatalf("return_url = %q, want %q", got, returnURL)
	}
	if got := values.Get("csghub_base_url"); got != "https://opencsg-stg.com" {
		t.Fatalf("csghub_base_url = %q", got)
	}
}

func TestProductionLoginUseSiteForHub(t *testing.T) {
	const site = "https://opencsg.com"
	want := Environment{site, site, DefaultAIGatewayBaseURL}
	if got := DefaultEnvironment(); got != want {
		t.Fatalf("default environment = %+v, want %+v", got, want)
	}
	s := &Service{}
	if got, err := s.loginEnvironment(LoginOptions{OpenCSGBaseURL: site + "/"}); err != nil || got != want {
		t.Fatalf("login environment = %+v, %v, want %+v", got, err, want)
	}
}

func TestScionLoginDerivesCustomEnvironmentFromOpenCSGBaseURL(t *testing.T) {
	service := &Service{}

	login, err := service.Login(context.Background(), LoginOptions{ScionState: "scion",
		CallbackURL:    "http://127.0.0.1:18080/api/v1/auth/callback",
		OpenCSGBaseURL: "https://openeast.opencsg.com/",
	})
	if err != nil {
		t.Fatalf("Login() error = %v", err)
	}
	values := loginCallbackQuery(t, login.LoginURL)
	if got := values.Get("opencsg_base_url"); got != "https://openeast.opencsg.com" {
		t.Fatalf("opencsg_base_url = %q", got)
	}
	if got := values.Get("csghub_base_url"); got != "https://openeast.opencsg.com" {
		t.Fatalf("csghub_base_url = %q", got)
	}
	if got := values.Get("ai_gateway_base_url"); got != "https://openeast.opencsg.com/aigateway/v1" {
		t.Fatalf("ai_gateway_base_url = %q", got)
	}
}

func TestCallbackReturnURLAcceptsLangflowURLParam(t *testing.T) {
	returnURL := "http://127.0.0.1:18080/#/workspace"
	got := callbackReturnURL(url.Values{
		"url": []string{returnURL},
	}, "")
	if got != returnURL {
		t.Fatalf("callbackReturnURL() = %q, want %q", got, returnURL)
	}
}

func TestCallbackReturnURLRejectsExternalURLs(t *testing.T) {
	got := callbackReturnURL(url.Values{
		"return_url": []string{"https://evil.example.test/callback"},
		"url":        []string{"https://also-evil.example.test/callback"},
	}, "")
	if got != "" {
		t.Fatalf("callbackReturnURL() = %q, want empty for external URLs", got)
	}
}

func TestCallbackReturnURLAcceptsAdvertisedPathOnly(t *testing.T) {
	advertiseBaseURL := "https://opencsg-stg.com/aigateway/v1/sandboxes/jared-1784118727"
	want := advertiseBaseURL + "/#/workspace"
	if got := callbackReturnURL(url.Values{"return_url": []string{want}}, advertiseBaseURL); got != want {
		t.Fatalf("callbackReturnURL() = %q, want %q", got, want)
	}
	otherSandbox := "https://opencsg-stg.com/aigateway/v1/sandboxes/other/#/workspace"
	if got := callbackReturnURL(url.Values{"return_url": []string{otherSandbox}}, advertiseBaseURL); got != "" {
		t.Fatalf("callbackReturnURL() = %q, want empty for another sandbox", got)
	}
}

func TestLogoutDeletesAuth(t *testing.T) {
	store := newTestStore(t)
	if err := store.Save(Record{
		Tokens:  Tokens{AccessToken: "token"},
		Account: Account{BaseURL: "https://hub.example.test"},
	}); err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	service := &Service{Store: store}

	unavailable := errors.New("mount busy")
	service.ChangeAccount = func(context.Context, Account, func() error) error { return unavailable }
	if _, err := service.Logout(t.Context()); !errors.Is(err, unavailable) {
		t.Fatal(err)
	}
	if _, found, err := store.Load(); err != nil || !found {
		t.Fatal("login was removed before unmount", err)
	}
	service.ChangeAccount = nil
	status, err := service.Logout(context.Background())
	if err != nil {
		t.Fatalf("Logout() error = %v", err)
	}
	if status.Authenticated {
		t.Fatalf("Logout() status = %+v, want unauthenticated", status)
	}
	_, ok, err := store.Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if ok {
		t.Fatal("auth record still exists after logout")
	}
}

func testJWT(userID, userUUID string) string {
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none"}`))
	payload, err := json.Marshal(map[string]string{
		"current_user": userID,
		"uuid":         userUUID,
	})
	if err != nil {
		panic(err)
	}
	return header + "." + base64.RawURLEncoding.EncodeToString(payload) + ".sig"
}

func loginCallbackQuery(t *testing.T, loginURL string) url.Values {
	t.Helper()
	parsedLogin, err := url.Parse(loginURL)
	if err != nil {
		t.Fatalf("parse login URL: %v", err)
	}
	redirectURL := parsedLogin.Query().Get("redirect_url")
	if redirectURL == "" {
		t.Fatal("redirect_url is empty")
	}
	parsedRedirect, err := url.Parse(redirectURL)
	if err != nil {
		t.Fatalf("parse redirect_url: %v", err)
	}
	return loginCallbackStateQuery(t, parsedRedirect)
}

func loginCallbackStateQuery(t *testing.T, callbackURL *url.URL) url.Values {
	t.Helper()
	raw := callbackURL.Query().Get(callbackAuthStateParam)
	if raw == "" {
		t.Fatal("auth_state is empty")
	}
	decoded, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		t.Fatalf("decode auth_state: %v", err)
	}
	values, err := url.ParseQuery(string(decoded))
	if err != nil {
		t.Fatalf("parse auth_state: %v", err)
	}
	return values
}

func writeJSON(t *testing.T, w http.ResponseWriter, data any) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(data); err != nil {
		t.Fatalf("encode response: %v", err)
	}
}
