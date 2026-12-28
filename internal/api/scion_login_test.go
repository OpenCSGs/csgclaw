package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"csgclaw/internal/apps"
	"csgclaw/internal/auth"
	"csgclaw/internal/connectorcli"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protowire"
)

type scionRPCFake struct {
	grpc.ClientConnInterface
	invoke func(context.Context, string, []byte) []byte
	fail   func(string) error
}

func (c scionRPCFake) Invoke(ctx context.Context, method string, input, output any, _ ...grpc.CallOption) error {
	if c.fail != nil {
		if err := c.fail(method); err != nil {
			return err
		}
	}
	*output.(*[]byte) = c.invoke(ctx, method, *input.(*[]byte))
	return nil
}

func TestIssueScionCredentialUsesBoundIdentityAndRepository(t *testing.T) {
	const repo = "user/alice/demo"
	for _, subject := range []string{"alice", "other"} {
		t.Run(subject, func(t *testing.T) {
			issued := false
			conn := scionRPCFake{invoke: func(ctx context.Context, method string, input []byte) []byte {
				switch method {
				case "/scion.v1.AuthService/ExchangeToken":
					if scionProtoField(input, 1) != "fixture-subject-token" {
						t.Fatal("missing exchange input")
					}
					fields := scionProtoString(scionProtoString(nil, 1, "fixture-access"), 3, subject)
					return protowire.AppendVarint(protowire.AppendTag(fields, 2, protowire.VarintType), uint64(time.Now().Add(time.Hour).UnixMilli()))
				case "/scion.v1.AuthService/CheckAccess":
					if scionProtoField(input, 1) != repo || scionProtoNumber(input, 2) != 1 {
						t.Fatal("wrong repository access check")
					}
					return []byte{8, 1}
				case "/scion.v1.AdminService/CreateToken":
					issued = true
					md, _ := metadata.FromOutgoingContext(ctx)
					bearer := md.Get("authorization")
					scope := []byte(scionProtoField(input, 6))
					if len(bearer) != 1 || bearer[0] != "Bearer fixture-access" ||
						scionProtoField(scope, 1) != repo || scionProtoField(scope, 2) != "land" {
						t.Fatal("wrong Scion scope or bearer")
					}
					return scionProtoString(scionProtoString(nil, 1, "scn_pat_fixture"), 2, string(scionProtoString(nil, 1, "scoped-id")))
				default:
					t.Fatalf("unexpected Scion RPC: %s", method)
					return nil
				}
			}}
			access, _, err := exchangeScionAccount(t.Context(), conn, "fixture-subject-token", "alice")
			var got apps.ScionAccountCredential
			if err == nil {
				got, err = issueScionCredential(t.Context(), conn, access, repo)
			}
			if subject == "alice" {
				if !issued || err != nil || got.Token != "scn_pat_fixture" || got.ID != "scoped-id" || !got.ExpiresAt.After(time.Now()) {
					t.Fatal("expected a scoped credential")
				}
			} else if issued || err == nil || got.Token != "" {
				t.Fatal("account mismatch must stop before credential issuance")
			}
		})
	}
}

func TestScionExchangeFailureReasons(t *testing.T) {
	for _, tc := range []struct {
		err  error
		code string
	}{
		{errScionExchangeTokenMissing, "missing_access_token"},
		{errScionExchangeSubject, "subject_mismatch"},
		{errScionExchangeExpiry, "invalid_expiry"},
		{status.Error(codes.Unauthenticated, "sensitive upstream detail"), "Unauthenticated"},
		{status.Error(codes.PermissionDenied, "sensitive upstream detail"), "PermissionDenied"},
		{status.Error(codes.Unavailable, "sensitive upstream detail"), "Unavailable"},
	} {
		code, message := scionExchangeFailure(tc.err)
		if code != tc.code || strings.Contains(message, "sensitive upstream detail") {
			t.Fatalf("unexpected failure classification %q", code)
		}
	}
}

func TestScionExchangeMessageRedactsCredentials(t *testing.T) {
	token := "opaque-private-value"
	message := "issuer rejected " + token + " Bearer other-secret token=another-secret " +
		"e30.eyJzdWIiOiJzZWNyZXQifQ.signature https://example.test/?code=private\nreason=bad-issuer"
	got := scionExchangeMessage(status.Error(codes.Unauthenticated, message), token)
	for _, secret := range []string{token, "other-secret", "another-secret", "eyJzdWIiOiJzZWNyZXQifQ", "code=private", "\n"} {
		if strings.Contains(got, secret) {
			t.Fatal("diagnostic exposed a credential or control character")
		}
	}
	if !strings.Contains(got, "issuer rejected") || !strings.Contains(got, "reason=bad-issuer") {
		t.Fatal("diagnostic lost the upstream rejection reason")
	}
}

func TestScionTokenDiagnosticDoesNotExposeClaims(t *testing.T) {
	encode := func(value string) string { return base64.RawURLEncoding.EncodeToString([]byte(value)) }
	for _, tc := range []struct {
		token, format, issuer string
	}{
		{"opaque-secret", "opaque", "unknown"},
		{encode(`{"alg":"HS256"}`) + "." + encode(`{"iss":"OpenCSG","current_user":"secret"}`) + ".signature", "jwt_hs256", "legacy_opencsg"},
		{encode(`{"alg":"RS256"}`) + "." + encode(`{"iss":"https://opencsg.com"}`) + ".signature", "jwt_rs256", "opencsg_url"},
		{encode(`{"alg":"secret"}`) + "." + encode(`{"iss":"secret"}`) + ".signature", "jwt_other", "other"},
	} {
		format, issuer := scionTokenDiagnostic(tc.token)
		if format != tc.format || issuer != tc.issuer {
			t.Fatalf("unexpected diagnostic %s %s", format, issuer)
		}
	}
}

func TestScionTokenSubjectDiagnostic(t *testing.T) {
	for _, tc := range []struct {
		claims, want string
	}{
		{`{"current_user":"alice","sub":"id"}`, "current_user"},
		{`{"current_user":"id","sub":"alice"}`, "sub"},
		{`{"current_user":"alice","sub":"alice"}`, "both"},
		{`{"sub":"id"}`, "neither"},
	} {
		token := "e30." + base64.RawURLEncoding.EncodeToString([]byte(tc.claims)) + ".fixture"
		if got := scionTokenSubjectDiagnostic(token, "alice"); got != tc.want {
			t.Fatalf("subject match = %s, want %s", got, tc.want)
		}
	}
}

func TestScionRepositoryRejectsForeignOriginsAndGlobs(t *testing.T) {
	if got := scionRepository(scionOrigin + "/user/alice/demo"); got != "user/alice/demo" {
		t.Fatalf("repository = %q", got)
	}
	for _, invalid := range []string{
		"http://scion.opencsg.com/alice/demo",
		"https://scion.opencsg.com:444/alice/demo",
		"https://scion.opencsg.com.example/alice/demo",
		scionOrigin + "/alice/*",
		scionOrigin + "/alice/demo?scope=admin",
	} {
		if scionRepository(invalid) != "" {
			t.Errorf("accepted invalid repository %s", invalid)
		}
	}
}

func TestScionLoginStartsProductionAuthorizationWhileSignedInToQA(t *testing.T) {
	for _, tc := range []struct {
		name, sandboxName, gateway, publicBase, startURL, redirectURI string
	}{
		{
			name: "local", startURL: "http://localhost:18080/",
			redirectURI: "http://127.0.0.1:18080/oauth/callback",
		},
		{
			name: "hosted", sandboxName: "sandbox-123", gateway: "https://qa.opencsg.com/aigateway/v1",
			publicBase:  "https://qa.opencsg.com/aigateway/v1/sandboxes/sandbox-123",
			startURL:    "http://sandbox.internal/",
			redirectURI: "https://qa.opencsg.com/aigateway/v1/sandbox-oauth/callback",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("CSGCLAW_NAME", tc.sandboxName)
			t.Setenv("CSGHUB_AIGATEWAY_URL", tc.gateway)
			testScionProductionLogin(t, tc.publicBase, tc.startURL, tc.redirectURI, tc.sandboxName)
		})
	}
}

func testScionProductionLogin(t *testing.T, publicBase, startURL, redirectURI, sandboxName string) {
	t.Helper()
	previousBegin := beginScionOAuth
	t.Cleanup(func() { beginScionOAuth = previousBegin })
	beginScionOAuth = func(ctx context.Context, callback string) (*auth.ExternalOAuthLogin, string, error) {
		service := auth.Service{HTTPClient: &http.Client{Transport: scionRepositoryTransport(func(r *http.Request) (*http.Response, error) {
			if r.URL.String() != "https://opencsg.com/.well-known/oauth-authorization-server" {
				t.Fatalf("unexpected discovery URL: %s", r.URL)
			}
			w := httptest.NewRecorder()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issuer": "https://opencsg.com", "authorization_endpoint": "https://opencsg.com/api/v1/oauth/authorize",
				"token_endpoint": "https://opencsg.com/api/v1/oauth/token", "revocation_endpoint": "https://opencsg.com/api/v1/oauth/revoke",
				"code_challenge_methods_supported": []string{"S256"}, "authorization_response_iss_parameter_supported": true,
			})
			return w.Result(), nil
		})}}
		return service.BeginExternalOAuth(ctx, callback)
	}
	s, err := apps.NewService("", apps.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	resource, err := s.Create(t.Context(), "", apps.CreateRequest{AppID: "scion", Kind: apps.KindCLI})
	if err != nil {
		t.Fatal(err)
	}
	h := &Handler{apps: s, advertiseBaseURL: publicBase}
	returnBase := publicBase + "/"
	if publicBase == "" {
		returnBase = startURL
	}
	returnURL := returnBase + "#/new?team=example&agent=dev"
	req := httptest.NewRequest(http.MethodPost, startURL, strings.NewReader(`{"return_url":"`+returnURL+`"}`))
	req.SetPathValue("resource_id", resource.InstallationID)
	rec := httptest.NewRecorder()
	h.handleScionLogin(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("response status = %d, body = %s", rec.Code, rec.Body.String())
	}
	for _, attempt := range h.scionLogins {
		if attempt.completeInNewTab || attempt.returnURL != returnURL {
			t.Fatalf("unexpected same-tab return URL: %q", attempt.returnURL)
		}
	}
	var response auth.LoginResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	loginURL, err := url.Parse(response.LoginURL)
	if err != nil {
		t.Fatal(err)
	}
	query := loginURL.Query()
	if loginURL.Scheme+"://"+loginURL.Host+loginURL.Path != "https://opencsg.com/api/v1/oauth/authorize" ||
		query.Get("client_id") != "csgclaw" || query.Get("code_challenge_method") != "S256" ||
		query.Get("redirect_uri") != redirectURI || query.Get("state") == "" {
		t.Fatal("expected production OAuth with PKCE")
	}
	statePrefix, _, hasPrefix := strings.Cut(query.Get("state"), ":")
	if hasPrefix != (sandboxName != "") || (hasPrefix && statePrefix != sandboxName) {
		t.Fatal("only hosted authorization should carry the sandbox routing prefix")
	}
	callback := httptest.NewRequest(http.MethodGet, "/oauth/callback?"+url.Values{"state": {query.Get("state")}, "iss": {"https://wrong.example"}, "code": {"fixture"}}.Encode(), nil)
	result := httptest.NewRecorder()
	routes := h.Routes()
	routes.ServeHTTP(result, callback)
	if !strings.Contains(result.Body.String(), "OpenCSG authorization failed") {
		t.Fatal("the callback must reach Scion token validation")
	}
	if len(h.scionLogins) != 0 {
		t.Fatal("the callback must consume the pending Scion state")
	}
	if err := s.SaveScionAccountCredential(resource.InstallationID, &apps.ScionAccountCredential{Token: "fixture", ID: "id", Subject: "alice"}); err != nil {
		t.Fatal(err)
	}
	if !h.withScionAccountStatus(resource).Authorized {
		t.Fatal("QA workspace login must not invalidate distinct Scion authorization")
	}

	req = httptest.NewRequest(http.MethodPost, startURL, strings.NewReader(`{"return_url":"`+returnURL+`","complete_in_new_tab":true}`))
	req.SetPathValue("resource_id", resource.InstallationID)
	rec = httptest.NewRecorder()
	h.handleScionLogin(rec, req)
	if rec.Code != http.StatusOK || len(h.scionLogins) != 1 {
		t.Fatalf("expected a pending new-tab login, status = %d", rec.Code)
	}
	for _, attempt := range h.scionLogins {
		if !attempt.completeInNewTab || attempt.returnURL != returnURL {
			t.Fatalf("lost the original workspace URL for the new-tab fallback: %q", attempt.returnURL)
		}
	}
	result = httptest.NewRecorder()
	routes.ServeHTTP(result, callback)
	if result.Code != http.StatusBadRequest || strings.Contains(result.Body.String(), "window.close()") {
		t.Fatal("a replayed callback must leave the authorization error visible")
	}
}

func TestScionLoginReportsInvalidSandboxCallbackConfiguration(t *testing.T) {
	t.Setenv("CSGCLAW_NAME", "sandbox-123")
	t.Setenv("CSGHUB_AIGATEWAY_URL", "http://gateway.internal")
	s, err := apps.NewService("", apps.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	resource, err := s.Create(t.Context(), "", apps.CreateRequest{AppID: "scion", Kind: apps.KindCLI})
	if err != nil {
		t.Fatal(err)
	}
	h := &Handler{apps: s, advertiseBaseURL: "https://gateway.example.test/v1/sandboxes/sandbox-123"}
	req := httptest.NewRequest(http.MethodPost, "http://sandbox.internal/", strings.NewReader(`{}`))
	req.SetPathValue("resource_id", resource.InstallationID)
	rec := httptest.NewRecorder()
	h.handleScionLogin(rec, req)
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), `"code":"scion_callback_unavailable"`) ||
		strings.Contains(rec.Body.String(), "gateway.internal") || len(h.scionLogins) != 0 {
		t.Fatalf("unexpected callback configuration response: %d %s", rec.Code, rec.Body.String())
	}
}

func TestScionLoginCompletionReturnsToWorkspace(t *testing.T) {
	h := &Handler{}
	attempt := scionLoginAttempt{returnURL: "http://localhost:18080/#/new?team=example&agent=dev"}
	callback := httptest.NewRequest(http.MethodGet, "/api/v1/auth/callback?jwt=fixture&return_url=https://other.example", nil)
	redirect := httptest.NewRecorder()
	h.finishScionLogin(redirect, callback, attempt)
	if redirect.Code != http.StatusFound || redirect.Header().Get("Location") != attempt.returnURL {
		t.Fatal("same-tab login must redirect to the original route")
	}

	attempt.completeInNewTab = true
	result := httptest.NewRecorder()
	h.finishScionLogin(result, callback, attempt)
	body := result.Body.String()
	if result.Code != http.StatusOK || !strings.Contains(body, "window.close()") ||
		!strings.Contains(body, `http-equiv="refresh" content="1;url=http://localhost:18080/#/new?team=example&amp;agent=dev"`) ||
		strings.Contains(body, "other.example") || strings.Contains(body, "fixture") {
		t.Fatalf("expected the authorization tab to close with a safe workspace fallback, got %s", body)
	}

	h.runtimeDistribution = "electron"
	desktop := httptest.NewRecorder()
	h.finishScionLogin(desktop, callback, attempt)
	if desktop.Code != http.StatusOK || strings.Contains(desktop.Body.String(), "window.close()") || strings.Contains(desktop.Body.String(), "localhost") {
		t.Fatal("the system browser must not navigate to the desktop renderer")
	}
}

func TestScionOpenCSGSubjectRejectsOtherCredentialTypes(t *testing.T) {
	jwt := func(payload string) string {
		return "e30." + base64.RawURLEncoding.EncodeToString([]byte(payload)) + ".fixture"
	}
	if got := scionOpenCSGSubject(jwt(`{"iss":"OpenCSG","current_user":"alice"}`)); got != "alice" {
		t.Fatalf("Scion subject = %q", got)
	}
	for _, token := range []string{"scn_pat_fixture", jwt(`{"iss":"Other","current_user":"alice"}`), jwt(`{"iss":"OpenCSG"}`)} {
		if scionOpenCSGSubject(token) != "" {
			t.Fatal("accepted credential without an OpenCSG subject")
		}
	}
}

func TestScionAccountViewIgnoresLegacySharedCLIState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "apps.json")
	first, err := apps.NewService(path, apps.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = first.Close() })
	item, err := first.Create(t.Context(), "", apps.CreateRequest{AppID: "scion", Kind: apps.KindCLI})
	if err != nil {
		t.Fatal(err)
	}
	if err := first.SaveScionAccountCredential(item.InstallationID, &apps.ScionAccountCredential{Token: "fixture", ID: "id", Subject: "alice"}); err != nil {
		t.Fatal(err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := apps.NewService(path, apps.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	h := &Handler{apps: reopened}
	legacy := apps.Installation{
		InstallationID: item.InstallationID, AppID: "scion", Kind: apps.KindCLI, Disconnected: true,
		Operation:     &apps.CLIOperation{Action: "disconnect", Status: "completed"},
		LastErrorCode: "legacy-cli-error", CheckedAt: time.Now(),
		Bindings: []apps.BindingSummary{{AgentID: "manager", Status: "needs_configuration"}},
	}
	got := h.withScionAccountStatus(legacy)
	if !got.Authorized || got.Disconnected || got.Status != "connected" || got.Operation != nil ||
		got.LastErrorCode != "" || !got.CheckedAt.IsZero() || len(got.Bindings) != 1 {
		t.Fatalf("incorrect Scion account status: %+v", got)
	}
	if got.ScionAccountAuthorizedAt == nil || got.ScionAccountAuthorizedAt.IsZero() {
		t.Fatal("saved Scion authorization has no timestamp")
	}

	if err := reopened.SaveScionAccountCredential(item.InstallationID, nil); err != nil {
		t.Fatal(err)
	}
	got = h.withScionAccountStatus(legacy)
	if got.Authorized || !got.Disconnected || got.Status != "needs_configuration" || got.ScionAccountAuthorizedAt != nil {
		t.Fatalf("cleared authorization still appeared connected: %+v", got)
	}
}

func TestIssueScionAccountCredentialDoesNotSelectARepository(t *testing.T) {
	conn := scionRPCFake{invoke: func(ctx context.Context, method string, input []byte) []byte {
		if method != "/scion.v1.AdminService/CreateToken" || scionProtoField(input, 6) != "" ||
			scionProtoNumber(input, 4) != 0 {
			t.Fatalf("unexpected account credential request: %s", method)
		}
		md, _ := metadata.FromOutgoingContext(ctx)
		if got := md.Get("authorization"); len(got) != 1 || got[0] != "Bearer fixture-access" {
			t.Fatal("missing validated Scion account bearer")
		}
		return scionProtoString(scionProtoString(nil, 1, "scn_pat_fixture"), 2, string(scionProtoString(nil, 1, "fixture-id")))
	}}
	credential, err := issueScionCredential(t.Context(), conn, "fixture-access", "")
	if err != nil || (credential.Token != "scn_pat_fixture" || credential.ID != "fixture-id") {
		t.Fatalf("could not issue account credential: %v", err)
	}
}

func TestRevokeScionAccountUsesStoredTokenID(t *testing.T) {
	const issuedToken = "scn_pat_fixture"
	revoked := false
	conn := scionRPCFake{invoke: func(ctx context.Context, method string, input []byte) []byte {
		switch method {
		case "/scion.v1.AuthService/ExchangeToken":
			if scionProtoField(input, 1) != issuedToken {
				t.Fatal("wrong credential used to authorize revocation")
			}
			reply := scionProtoString(scionProtoString(nil, 1, "fixture-access"), 3, "alice")
			return protowire.AppendVarint(protowire.AppendTag(reply, 2, protowire.VarintType), uint64(time.Now().Add(time.Hour).UnixMilli()))
		case "/scion.v1.AdminService/RevokeToken":
			md, _ := metadata.FromOutgoingContext(ctx)
			if scionProtoField(input, 1) != "fixture-id" || strings.Join(md.Get("authorization"), "") != "Bearer fixture-access" {
				t.Fatal("wrong token ID or bearer for revocation")
			}
			revoked = true
			return []byte{8, 1}
		default:
			t.Fatalf("unexpected Scion RPC: %s", method)
			return nil
		}
	}}
	if err := revokeScionAccount(t.Context(), conn, apps.ScionAccountCredential{Token: issuedToken, ID: "fixture-id", Subject: "alice"}); err != nil || !revoked {
		t.Fatalf("revocation result: %v", err)
	}
}

func TestScionLoginPreservesAgentOptInAndRepositoryScope(t *testing.T) {
	h, alice, bob, _, _ := newAppPlatformAuthFixture(t)
	ctx := t.Context()
	service, err := apps.NewService(filepath.Join(t.TempDir(), "scion.json"), apps.Options{
		Runtime: connectorRuntime{h: h},
		CLI: &apps.CLIOptions{Install: func(context.Context, string, func(string)) (connectorcli.Package, error) {
			return connectorcli.Package{}, errors.New("fixture skips CLI installation")
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	resource, err := service.Create(ctx, "", apps.CreateRequest{AppID: "scion", Kind: apps.KindCLI})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.AuthorizeScionBinding(ctx, bob.ID, resource.InstallationID, "bob/repo", "scn_pat_fixture", "repository", apps.ScionAccountCredential{ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	fixture := &Handler{apps: service, svc: h.svc, agentEngine: h.agentEngine, agentRuntime: h.agentRuntime}
	if err := fixture.refreshScionAccountBindings(ctx, apps.ScionAccountCredential{Token: "scn_pat_account"}); err != nil {
		t.Fatal(err)
	}
	items, err := service.List(ctx, alice.ID)
	if err != nil || len(items) != 0 {
		t.Fatalf("sign-in created a binding for an agent without opt-in: %+v, %v", items, err)
	}
	items, err = service.List(ctx, bob.ID)
	if err != nil || len(items) != 1 || items[0].ScionRepository != "bob/repo" {
		t.Fatalf("sign-in changed repository scope: %+v, %v", items, err)
	}
}

func TestScionAccountRotationRevokesOnlyPreviousAccountToken(t *testing.T) {
	ctx := t.Context()
	service, err := apps.NewService(filepath.Join(t.TempDir(), "scion.json"), apps.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	resource, err := service.Create(ctx, "", apps.CreateRequest{AppID: "scion", Kind: apps.KindCLI})
	if err != nil {
		t.Fatal(err)
	}
	id := resource.InstallationID
	previous := apps.ScionAccountCredential{Token: "scn_pat_fixture", ID: "old-account", Subject: "alice"}
	if err := service.SaveScionAccountCredential(id, &previous); err != nil {
		t.Fatal(err)
	}
	if err := service.RememberScionBindingCredential(id, "scoped-token"); err != nil {
		t.Fatal(err)
	}
	var revoked []string
	conn := scionRPCFake{invoke: func(ctx context.Context, method string, input []byte) []byte {
		md, _ := metadata.FromOutgoingContext(ctx)
		if method != "/scion.v1.AdminService/RevokeToken" || strings.Join(md.Get("authorization"), "") != "Bearer new-access" {
			t.Fatalf("unexpected Scion revocation request: %s", method)
		}
		revoked = append(revoked, scionProtoField(input, 1))
		return []byte{8, 1}
	}}
	h := &Handler{apps: service}
	if err := h.retireScionAuthorization(ctx, conn, id, previous, "alice", "new-access"); err != nil {
		t.Fatal(err)
	}
	if len(revoked) != 1 || revoked[0] != "old-account" {
		t.Fatalf("unexpected tokens revoked: %v", revoked)
	}
	if ids := service.ScionBindingCredentialIDs(id, "alice"); len(ids) != 1 || ids[0] != "scoped-token" {
		t.Fatalf("scoped token tracking was lost: %v", ids)
	}
}

func TestScionRevokedAccountKeepsSubjectBoundPendingRevocations(t *testing.T) {
	service, err := apps.NewService(filepath.Join(t.TempDir(), "scion.json"), apps.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	ctx := t.Context()
	resource, err := service.Create(ctx, "", apps.CreateRequest{AppID: "scion", Kind: apps.KindCLI})
	if err != nil {
		t.Fatal(err)
	}
	id := resource.InstallationID
	account := apps.ScionAccountCredential{Token: "scn_pat_revoked", ID: "old", Subject: "alice"}
	if err := service.SaveScionAccountCredential(id, &account); err != nil {
		t.Fatal(err)
	}
	if err := service.RememberScionBindingCredential(id, "repo-token"); err != nil {
		t.Fatal(err)
	}
	h := &Handler{apps: service}
	revoked := scionRPCFake{fail: func(method string) error {
		if method != "/scion.v1.AuthService/ExchangeToken" {
			t.Fatalf("unexpected RPC: %s", method)
		}
		return status.Error(codes.Unauthenticated, "revoked")
	}}
	if err := h.disconnectScionCredentials(ctx, revoked, id, account); err != nil {
		t.Fatal(err)
	}
	if err := service.SaveScionAccountCredential(id, nil); err != nil {
		t.Fatal(err)
	}
	if got := service.ScionBindingCredentialIDs(id, "alice"); len(got) != 1 || got[0] != "repo-token" {
		t.Fatalf("lost pending revocations: %v", got)
	}
	calls := 0
	fresh := scionRPCFake{invoke: func(ctx context.Context, method string, input []byte) []byte {
		calls++
		md, _ := metadata.FromOutgoingContext(ctx)
		if method != "/scion.v1.AdminService/RevokeToken" || scionProtoField(input, 1) != "repo-token" ||
			strings.Join(md.Get("authorization"), "") != "Bearer refreshed" {
			t.Fatal("unexpected revocation request")
		}
		return nil
	}}
	if err := h.revokeScionBindings(ctx, fresh, id, "bob", "other-account"); err != nil || calls != 0 {
		t.Fatalf("revocation crossed subjects: calls=%d, err=%v", calls, err)
	}
	if err := h.revokeScionBindings(ctx, fresh, id, "alice", "refreshed"); err != nil || calls != 1 {
		t.Fatalf("pending revocation was not retried: calls=%d, err=%v", calls, err)
	}
	if got := service.ScionBindingCredentialIDs(id, "alice"); len(got) != 0 {
		t.Fatalf("retained completed revocation: %v", got)
	}
}

func TestScionRevocationRetryPersistsCompletedIDs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	service, err := apps.NewService(path, apps.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	ctx := t.Context()
	resource, err := service.Create(ctx, "", apps.CreateRequest{AppID: "scion", Kind: apps.KindCLI})
	if err != nil {
		t.Fatal(err)
	}
	id := resource.InstallationID
	if err := service.SaveScionAccountCredential(id, &apps.ScionAccountCredential{Subject: "alice"}); err != nil {
		t.Fatal(err)
	}
	for _, grant := range []string{"revoked", "expired", "pending"} {
		if err := service.RememberScionBindingCredential(id, grant); err != nil {
			t.Fatal(err)
		}
	}
	attempts := 0
	first := scionRPCFake{
		invoke: func(context.Context, string, []byte) []byte { return nil },
		fail: func(string) error {
			attempts++
			switch attempts {
			case 2:
				return status.Error(codes.NotFound, "expired")
			case 3:
				return status.Error(codes.DeadlineExceeded, "timeout")
			default:
				return nil
			}
		},
	}
	h := &Handler{apps: service}
	if err := h.revokeScionBindings(ctx, first, id, "alice", "fixture"); status.Code(err) != codes.DeadlineExceeded {
		t.Fatalf("expected revocation timeout, got %v", err)
	}
	if err := service.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := apps.NewService(path, apps.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	retry := scionRPCFake{invoke: func(_ context.Context, _ string, input []byte) []byte {
		if grant := scionProtoField(input, 1); grant != "pending" {
			t.Fatalf("retried finished grant %q", grant)
		}
		return nil
	}}
	h.apps = reopened
	if ids := reopened.ScionBindingCredentialIDs(id, "alice"); len(ids) != 1 || ids[0] != "pending" {
		t.Fatalf("unexpected persisted checkpoint: %v", ids)
	}
	if err := h.revokeScionBindings(ctx, retry, id, "alice", "fixture"); err != nil {
		t.Fatal(err)
	}
	if ids := reopened.ScionBindingCredentialIDs(id, "alice"); len(ids) != 0 {
		t.Fatalf("retry left pending revocations: %v", ids)
	}
}
