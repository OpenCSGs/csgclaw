package api

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"html/template"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"

	"csgclaw/internal/agentengine"
	"csgclaw/internal/apps"
	"csgclaw/internal/auth"
	"csgclaw/internal/diagnostics"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protowire"
)

const scionOrigin = "https://scion.opencsg.com"

var scionRepoPath = regexp.MustCompile(`^(?:[A-Za-z0-9_][A-Za-z0-9_.-]*/)+[A-Za-z0-9_][A-Za-z0-9_.-]*$`)

type scionLoginAttempt struct {
	resourceID, returnURL string
	completeInNewTab      bool
	expires               time.Time
	oauth                 *auth.ExternalOAuthLogin
}

var beginScionOAuth = func(ctx context.Context, callback string) (*auth.ExternalOAuthLogin, string, error) {
	return auth.Default().BeginExternalOAuth(ctx, callback)
}

func (h *Handler) scionAccountFor(resourceID string) apps.ScionAccountCredential {
	if h.apps == nil {
		return apps.ScionAccountCredential{}
	}
	credential, _ := h.apps.ScionAccountCredential(resourceID)
	return credential
}

func (h *Handler) withScionAccountStatus(item apps.Installation) apps.Installation {
	if item.AppID == "scion" && item.Kind == apps.KindCLI && item.AgentID == "" {
		// The global row may still carry state from the old shared CLI
		// installation. Only the independent account session owns this view.
		account := h.scionAccountFor(item.InstallationID)
		item.Authorized = account.Token != ""
		item.ScionAccountAuthorizedAt = nil
		item.Disconnected = !item.Authorized
		item.Operation = nil
		item.AuthStatus = nil
		item.LastErrorCode, item.LastError, item.LastErrorHTTPStatus = "", "", 0
		item.CheckedAt = time.Time{}
		item.Status = "needs_configuration"
		if item.Authorized {
			item.Status = "connected"
			if !account.AuthorizedAt.IsZero() {
				item.ScionAccountAuthorizedAt = &account.AuthorizedAt
			}
		}
	}
	return item
}

func newScionClient() (*grpc.ClientConn, error) {
	return grpc.NewClient("dns:///scion.opencsg.com:443", grpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{MinVersion: tls.VersionTLS12})))
}

func scionRepository(raw string) string {
	repo := scionTaskRepository(raw)
	if !scionRepoPath.MatchString(repo) {
		return ""
	}
	return repo
}

var scionTaskRepoPath = regexp.MustCompile(`^[A-Za-z0-9_.-]+(?:/[A-Za-z0-9_.-]+)+$`)

func scionTaskRepository(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || u.Host != "scion.opencsg.com" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return ""
	}
	repo := strings.Trim(u.Path, "/")
	if len(repo) > 256 || !scionTaskRepoPath.MatchString(repo) {
		return ""
	}
	for _, segment := range strings.Split(repo, "/") {
		if segment == "." || segment == ".." || segment == "-" {
			return ""
		}
	}
	return repo
}

func (h *Handler) handleScionLogin(w http.ResponseWriter, r *http.Request) {
	setNoStoreHeaders(w)
	if h.apps == nil {
		writeCodedAPIError(w, http.StatusServiceUnavailable, "apps_unavailable", "App service is unavailable")
		return
	}
	var input struct {
		ReturnURL        string `json:"return_url"`
		CompleteInNewTab bool   `json:"complete_in_new_tab"`
	}
	if !decodeConnectorRequest(w, r, &input) {
		return
	}
	resource, err := h.apps.Get(r.Context(), "", pathValue(r, "resource_id"))
	if err != nil || resource.AppID != "scion" || resource.Kind != apps.KindCLI || h.apps.IsScionBindingResource(resource.InstallationID) {
		writeConnectorError(w, apps.ErrNotFound)
		return
	}
	base := h.authAdvertiseBaseURL()
	callbackURL := authAdvertisedCallbackURL(base)
	if isLocalReturnURL(input.ReturnURL) || callbackURL == "" {
		if local := authLocalCallbackURL(r); local != "" {
			callbackURL = local
		}
	}
	if fixed, err := auth.SandboxOAuthCallbackURL(); err != nil {
		writeCodedAPIError(w, http.StatusBadGateway, "scion_callback_unavailable", err.Error())
		return
	} else if fixed != "" {
		callbackURL = fixed
	}
	callback, err := url.Parse(callbackURL)
	if err != nil || callback.Host == "" {
		writeCodedAPIError(w, http.StatusBadRequest, "scion_callback_unavailable", "Scion sign-in requires a trusted callback URL")
		return
	}
	oauth, loginURL, err := beginScionOAuth(r.Context(), callback.String())
	if err != nil {
		writeCodedAPIError(w, http.StatusBadGateway, "scion_login_unavailable", "Scion sign-in is unavailable")
		return
	}

	now := time.Now()
	h.scionLoginMu.Lock()
	if h.scionLogins == nil {
		h.scionLogins = make(map[string]scionLoginAttempt)
	}
	for key, pending := range h.scionLogins {
		if pending.resourceID == resource.InstallationID || !now.Before(pending.expires) {
			delete(h.scionLogins, key)
		}
	}
	h.scionLogins[oauth.State()] = scionLoginAttempt{
		resourceID:       resource.InstallationID,
		returnURL:        auth.CallbackReturnURL(url.Values{"return_url": {input.ReturnURL}}, base),
		completeInNewTab: input.CompleteInNewTab,
		expires:          now.Add(15 * time.Minute),
		oauth:            oauth,
	}
	h.scionLoginMu.Unlock()
	writeJSON(w, http.StatusOK, auth.LoginResponse{LoginURL: loginURL})
}

func (h *Handler) handleScionLoginCallback(w http.ResponseWriter, r *http.Request, state string) {
	setNoStoreHeaders(w)
	w.Header().Set("Referrer-Policy", "no-referrer")
	h.scionCredentialMu.Lock()
	defer h.scionCredentialMu.Unlock()
	h.scionLoginMu.Lock()
	pending, ok := h.scionLogins[state]
	delete(h.scionLogins, state)
	h.scionLoginMu.Unlock()
	failure := func(message string) {
		writeOAuthCompletePage(w, "Scion connection failed", message)
	}
	if !ok || !time.Now().Before(pending.expires) || h.apps == nil {
		failure("This authorization has expired. Return to CSGClaw and try again.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	var token, subject string
	if pending.oauth != nil {
		credential, err := auth.Default().CompleteExternalOAuth(ctx, pending.oauth, r.URL.Query())
		if err != nil {
			failure("OpenCSG authorization failed. Return to CSGClaw and try again.")
			return
		}
		defer func() { _ = credential.Close(context.WithoutCancel(ctx)) }()
		token, subject = credential.AccessToken, credential.Username
	} else {
		// Accept an already pending legacy SSO attempt during an upgrade.
		token = r.URL.Query().Get("jwt_token")
		if token == "" {
			token = r.URL.Query().Get("jwt")
		}
		if token == "" {
			token = bearerToken(r.Header.Get("Authorization"))
		}
		subject = scionOpenCSGSubject(token)
	}
	if subject == "" {
		failure("Sign in with an opencsg.com account to connect Scion.")
		return
	}
	conn, err := newScionClient()
	if err != nil {
		failure("Scion authorization is unavailable.")
		return
	}
	defer conn.Close()
	access, expires, err := exchangeScionAccount(ctx, conn, token, subject)
	if err != nil {
		code, message := scionExchangeFailure(err)
		// The upstream message may echo credentials. Log only its redacted form.
		format, issuer := scionTokenDiagnostic(token)
		slog.Warn("Scion token exchange failed", "reason", code, "token_format", format,
			"issuer_type", issuer, "subject_match", scionTokenSubjectDiagnostic(token, subject),
			"grpc_message", scionExchangeMessage(err, token))
		failure(message)
		return
	}
	slog.Info("Scion token exchange succeeded", "access_token", "[REDACTED]", "expires_at", expires.UTC(), "subject", subject)
	credential, err := issueScionCredential(ctx, conn, access, "")
	if err != nil {
		failure("Scion could not issue account access. Check your account permissions and try again.")
		return
	}
	credential.Subject = subject
	previous := h.scionAccountFor(pending.resourceID)
	if err := h.retireScionAuthorization(ctx, conn, pending.resourceID, previous, subject, access); err != nil {
		_ = revokeScionAccount(ctx, conn, credential)
		failure("CSGClaw could not revoke the previous Scion authorization. Try again.")
		return
	}
	if err := h.apps.SaveScionAccountCredential(pending.resourceID, &credential); err != nil {
		_ = revokeScionAccount(ctx, conn, credential)
		failure("CSGClaw could not save the Scion authorization. Try again.")
		return
	}
	if err := h.refreshScionAccountBindings(ctx, credential); err != nil {
		writeOAuthCompletePage(w, "Scion account connected", "Some enabled agents could not be refreshed automatically. Return to CSGClaw to check their connector status.")
		return
	}
	h.finishScionLogin(w, r, pending)
}

// The original tab keeps the task draft and refreshes the picker on focus.
// If the browser blocks window.close(), return to the validated start URL.
var scionLoginTab = template.Must(template.New("scion-login-tab").Parse(`<!doctype html>
<html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width">
<title>Scion authorization complete</title>
<script>window.close()</script>
{{if .}}<meta http-equiv="refresh" content="1;url={{.}}">{{end}}
</head><body><main><h1>Scion authorization complete</h1>
{{if .}}<a href="{{.}}">Return to CSGClaw</a>{{else}}Return to CSGClaw to check the connection status.{{end}}
</main></body></html>`))

func (h *Handler) finishScionLogin(w http.ResponseWriter, r *http.Request, pending scionLoginAttempt) {
	if h.runtimeDistribution != "electron" {
		if pending.completeInNewTab {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_ = scionLoginTab.Execute(w, pending.returnURL)
			return
		}
		if pending.returnURL != "" {
			http.Redirect(w, r, pending.returnURL, http.StatusFound)
			return
		}
	}
	writeOAuthCompletePage(w, "Scion authorization complete", "Return to CSGClaw to check the connection status.")
}

// Scion validates the signature and issuer during exchange. The local claim
// only constrains the credential type and the expected exchange subject.
func scionOpenCSGSubject(token string) string {
	claims, err := auth.JWTClaims(token)
	if err != nil {
		return ""
	}
	issuer, _ := claims["iss"].(string)
	if issuer != "OpenCSG" {
		return ""
	}
	subject, _ := claims["current_user"].(string)
	return strings.TrimSpace(subject)
}

// These RPCs use the Scion v1 protobuf contracts. The client transmits the
// exchange credential only to the fixed production Scion gRPC endpoint.
func scionRPC(ctx context.Context, conn grpc.ClientConnInterface, method string, request []byte) ([]byte, error) {
	var response []byte
	err := conn.Invoke(ctx, method, &request, &response, grpc.ForceCodec(scionProtoCodec{}), grpc.MaxCallRecvMsgSize(64<<10))
	return response, err
}

var (
	errScionExchangeTokenMissing = errors.New("Scion exchange returned no access token")
	errScionExchangeSubject      = errors.New("Scion exchange subject does not match OpenCSG identity")
	errScionExchangeExpiry       = errors.New("Scion exchange returned an invalid expiry")
)

var scionDiagnosticJWT = regexp.MustCompile(`[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+`)
var scionDiagnosticURL = regexp.MustCompile(`(?i)https?://[^\s]+`)

func scionExchangeMessage(err error, token string) string {
	message := status.Convert(err).Message()
	if token != "" {
		message = strings.ReplaceAll(message, token, "[REDACTED]")
		message = strings.ReplaceAll(message, url.QueryEscape(token), "[REDACTED]")
	}
	message = scionDiagnosticJWT.ReplaceAllString(message, "[REDACTED]")
	message = scionDiagnosticURL.ReplaceAllString(message, "[REDACTED URL]")
	message = diagnostics.Redact(message)
	message = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, message)
	message = strings.Join(strings.Fields(message), " ")
	if runes := []rune(message); len(runes) > 512 {
		message = string(runes[:512]) + "…"
	}
	return message
}

// scionTokenDiagnostic reports only fixed categories from unverified token
// structure. These values must never be used to authenticate a request.
func scionTokenDiagnostic(token string) (string, string) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return "opaque", "unknown"
	}
	header, err := base64.RawURLEncoding.DecodeString(parts[0])
	var fields struct {
		Alg string `json:"alg"`
	}
	claims, claimErr := auth.JWTClaims(token)
	if err != nil || json.Unmarshal(header, &fields) != nil || claimErr != nil {
		return "opaque", "unknown"
	}
	format := "jwt_other"
	switch fields.Alg {
	case "HS256", "RS256", "ES256", "EdDSA":
		format = "jwt_" + strings.ToLower(fields.Alg)
	}
	issuer := "other"
	switch claims["iss"] {
	case "OpenCSG":
		issuer = "legacy_opencsg"
	case "https://opencsg.com":
		issuer = "opencsg_url"
	}
	return format, issuer
}

// This is diagnostic only. The token claims are unverified and must not be
// used to establish identity.
func scionTokenSubjectDiagnostic(token, username string) string {
	claims, err := auth.JWTClaims(token)
	if err != nil || username == "" {
		return "unknown"
	}
	current, _ := claims["current_user"].(string)
	sub, _ := claims["sub"].(string)
	switch {
	case current == username && sub == username:
		return "both"
	case current == username:
		return "current_user"
	case sub == username:
		return "sub"
	default:
		return "neither"
	}
}

func scionExchangeFailure(err error) (string, string) {
	switch {
	case errors.Is(err, errScionExchangeTokenMissing):
		return "missing_access_token", "Scion returned no access token. Try again or contact the Scion administrator."
	case errors.Is(err, errScionExchangeSubject):
		return "subject_mismatch", "Scion and OpenCSG returned different account identities. Contact the Scion administrator."
	case errors.Is(err, errScionExchangeExpiry):
		return "invalid_expiry", "Scion returned an expired or invalid token. Try again or contact the Scion administrator."
	}
	code := status.Code(err)
	switch code {
	case codes.Unauthenticated:
		return code.String(), "Scion rejected the OpenCSG credential. The Scion identity provider may need to support the new OAuth token."
	case codes.PermissionDenied:
		return code.String(), "Scion denied this account access. Check your Scion account permissions."
	case codes.Unavailable, codes.DeadlineExceeded:
		return code.String(), "Scion is unavailable or timed out. Check the connection and try again."
	default:
		return code.String(), "Scion token exchange failed. Check the CSGClaw server log for the exchange reason."
	}
}

func exchangeScionAccount(ctx context.Context, conn grpc.ClientConnInterface, token, userID string) (string, time.Time, error) {
	exchange, err := scionRPC(ctx, conn, "/scion.v1.AuthService/ExchangeToken", scionProtoString(nil, 1, token))
	if err != nil {
		return "", time.Time{}, err
	}
	access, subject := scionProtoField(exchange, 1), scionProtoField(exchange, 3)
	expires := time.UnixMilli(int64(scionProtoNumber(exchange, 2)))
	if access == "" {
		return "", time.Time{}, errScionExchangeTokenMissing
	}
	if subject == "" || subject != userID {
		return "", time.Time{}, errScionExchangeSubject
	}
	if !expires.After(time.Now()) {
		return "", time.Time{}, errScionExchangeExpiry
	}
	return access, expires, nil
}

func issueScionCredential(ctx context.Context, conn grpc.ClientConnInterface, access, repository string) (apps.ScionAccountCredential, error) {
	ctx = metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+access)
	create := scionProtoString(nil, 3, "CSGClaw")
	create = scionProtoString(create, 5, "pat")
	if repository != "" {
		create = protowire.AppendVarint(protowire.AppendTag(create, 4, protowire.VarintType), uint64(apps.ScionRepositoryCredentialTTL/time.Second))
		check := scionProtoString(nil, 1, repository)
		check = protowire.AppendVarint(protowire.AppendTag(check, 2, protowire.VarintType), 1) // ACTION_READ
		allowed, err := scionRPC(ctx, conn, "/scion.v1.AuthService/CheckAccess", check)
		if err != nil || scionProtoNumber(allowed, 1) != 1 {
			return apps.ScionAccountCredential{}, errors.New("Scion repository access is unavailable")
		}
		scope := scionProtoString(nil, 1, repository)
		scope = scionProtoString(scope, 2, "land")
		create = protowire.AppendBytes(protowire.AppendTag(create, 6, protowire.BytesType), scope)
	}
	requestedAt := time.Now().UTC()
	reply, err := scionRPC(ctx, conn, "/scion.v1.AdminService/CreateToken", create)
	if err != nil {
		return apps.ScionAccountCredential{}, err
	}
	token := scionProtoField(reply, 1)
	if !strings.HasPrefix(token, "scn_pat_") {
		return apps.ScionAccountCredential{}, errors.New("Scion did not issue a CLI credential")
	}
	info := []byte(scionProtoField(reply, 2))
	id := scionProtoField(info, 1)
	if repository == "" && (id == "" || scionProtoNumber(info, 7) != 0) {
		return apps.ScionAccountCredential{}, errors.New("Scion did not issue a revocable, non-expiring account credential")
	}
	credential := apps.ScionAccountCredential{Token: token, ID: id}
	if repository != "" {
		if id == "" {
			return apps.ScionAccountCredential{}, errors.New("Scion did not issue a revocable repository credential")
		}
		credential.ExpiresAt = requestedAt.Add(apps.ScionRepositoryCredentialTTL)
	}
	return credential, nil
}

func (h *Handler) retireScionAuthorization(ctx context.Context, conn grpc.ClientConnInterface, resourceID string, previous apps.ScionAccountCredential, subject, access string) error {
	if previous.Token != "" && previous.Subject == subject {
		// The new session can revoke the old account token even if it no longer exchanges.
		// Repository-scoped credentials are independent and remain associated with this subject.
		if previous.ID != "" {
			if err := revokeScionToken(ctx, conn, access, previous.ID); err != nil {
				return err
			}
		}
		return h.apps.InvalidateScionAccountBindings()
	}
	if previous.Token != "" {
		if err := h.stopScionPublications(ctx, resourceID, previous); err != nil {
			return err
		}
	}
	if err := h.disconnectScionCredentials(ctx, conn, resourceID, previous); err != nil {
		return err
	}
	return h.revokeScionBindings(ctx, conn, resourceID, subject, access)
}

func (h *Handler) disconnectScionCredentials(ctx context.Context, conn grpc.ClientConnInterface, resourceID string, credential apps.ScionAccountCredential) error {
	if credential.Token != "" && len(h.apps.ScionBindingCredentialIDs(resourceID, credential.Subject)) > 0 {
		access, _, err := exchangeScionAccount(ctx, conn, credential.Token, credential.Subject)
		if err != nil && status.Code(err) != codes.Unauthenticated {
			return err
		}
		if err == nil {
			if err := h.revokeScionBindings(ctx, conn, resourceID, credential.Subject, access); err != nil {
				return err
			}
		}
	}
	if err := h.apps.InvalidateScionBindings(); err != nil {
		return err
	}
	return revokeScionAccount(ctx, conn, credential)
}

func (h *Handler) revokeScionBindings(ctx context.Context, conn grpc.ClientConnInterface, resourceID, subject, access string) error {
	for _, id := range h.apps.ScionBindingCredentialIDs(resourceID, subject) {
		if err := revokeScionToken(ctx, conn, access, id); err != nil {
			return err
		}
		if err := h.apps.ForgetScionBindingCredential(resourceID, subject, id); err != nil {
			return err
		}
	}
	return nil
}

func revokeScionToken(ctx context.Context, conn grpc.ClientConnInterface, access, id string) error {
	ctx = metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+access)
	_, err := scionRPC(ctx, conn, "/scion.v1.AdminService/RevokeToken", scionProtoString(nil, 1, id))
	if status.Code(err) == codes.NotFound {
		return nil
	}
	return err
}

func revokeScionAccount(ctx context.Context, conn grpc.ClientConnInterface, credential apps.ScionAccountCredential) error {
	if credential.Token == "" {
		return nil
	}
	access, _, err := exchangeScionAccount(ctx, conn, credential.Token, credential.Subject)
	if status.Code(err) == codes.Unauthenticated {
		// This credential is already unusable for further exchanges.
		return nil
	}
	if err != nil {
		return err
	}
	_, err = scionRPC(metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+access), conn,
		"/scion.v1.AdminService/RevokeToken", scionProtoString(nil, 1, credential.ID))
	return err
}

func scionProtoString(data []byte, field protowire.Number, value string) []byte {
	return protowire.AppendString(protowire.AppendTag(data, field, protowire.BytesType), value)
}

func scionProtoField(data []byte, field protowire.Number) string {
	for len(data) > 0 {
		number, kind, n := protowire.ConsumeField(data)
		if n < 0 {
			return ""
		}
		if number == field && kind == protowire.BytesType {
			tagLen := protowire.SizeTag(number)
			result, _ := protowire.ConsumeString(data[tagLen:n])
			return result
		}
		data = data[n:]
	}
	return ""
}

func scionProtoNumber(data []byte, field protowire.Number) uint64 {
	for len(data) > 0 {
		number, kind, n := protowire.ConsumeField(data)
		if n < 0 {
			break
		}
		if number == field && kind == protowire.VarintType {
			value, _ := protowire.ConsumeVarint(data[protowire.SizeTag(number):n])
			return value
		}
		data = data[n:]
	}
	return 0
}

type scionProtoCodec struct{}

func (scionProtoCodec) Name() string                      { return "proto" }
func (scionProtoCodec) Marshal(value any) ([]byte, error) { return *value.(*[]byte), nil }
func (scionProtoCodec) Unmarshal(data []byte, value any) error {
	*value.(*[]byte) = append([]byte(nil), data...)
	return nil
}

func (h *Handler) handleScionRepositoryBinding(w http.ResponseWriter, r *http.Request) {
	setNoStoreHeaders(w)
	agentID, ok := h.requireConnectorAgent(w, r)
	if !ok {
		return
	}
	var input struct {
		ResourceID string `json:"resource_id"`
		Repository string `json:"repository"`
	}
	if !decodeConnectorRequest(w, r, &input) {
		return
	}
	repository := scionRepository(input.Repository)
	if repository == "" {
		writeCodedAPIError(w, http.StatusBadRequest, "scion_invalid_repository", "Enter a Scion repository URL")
		return
	}
	h.bindScionAccount(w, r, agentID, input.ResourceID, repository)
}

func (h *Handler) bindScionAccount(w http.ResponseWriter, r *http.Request, agentID, resourceID, repository string) {
	h.scionCredentialMu.Lock()
	defer h.scionCredentialMu.Unlock()
	session := h.scionAccountFor(resourceID)
	if session.Token == "" {
		writeCodedAPIError(w, http.StatusUnauthorized, "scion_account_required", "Connect your Scion account first")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	if repository == "" {
		if err := checkScionAccount(ctx, session.Token); err != nil {
			writeScionRepositoryError(w, err)
			return
		}
	}
	token := session.Token
	var scoped apps.ScionAccountCredential
	var keepScoped bool
	if repository != "" {
		conn, err := newScionClient()
		if err != nil {
			writeCodedAPIError(w, http.StatusBadGateway, "scion_login_unavailable", "Scion sign-in is unavailable")
			return
		}
		defer conn.Close()
		access, _, err := exchangeScionAccount(ctx, conn, token, session.Subject)
		if err == nil {
			scoped, err = issueScionCredential(ctx, conn, access, repository)
			token = scoped.Token
			defer func() {
				if !keepScoped && scoped.ID != "" {
					cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
					defer cancel()
					if revokeScionToken(cleanup, conn, access, scoped.ID) == nil {
						_ = h.apps.ForgetScionBindingCredential(resourceID, session.Subject, scoped.ID)
					}
				}
			}()
		}
		if err != nil {
			writeCodedAPIError(w, http.StatusBadGateway, "scion_repository_authorization_failed", "Scion could not authorize this repository")
			return
		}
	}
	if scoped.ID != "" {
		if err := h.apps.RememberScionBindingCredential(resourceID, scoped.ID); err != nil {
			writeConnectorError(w, err)
			return
		}
	}
	scoped.Subject = session.Subject
	item, err := h.authorizeScionAgent(ctx, agentID, resourceID, repository, token, scoped)
	if err != nil {
		writeConnectorError(w, err)
		return
	}
	keepScoped = true
	writeJSON(w, http.StatusAccepted, h.connectorResourceView(item))
}

func (h *Handler) refreshScionAccountBindings(ctx context.Context, credential apps.ScionAccountCredential) error {
	if h.agentEngine == nil {
		return apps.ErrNotFound
	}
	agents, err := h.agentEngine.Agents().List(ctx, agentengine.AgentListOptions{})
	if err != nil {
		return err
	}
	var failures []error
	for _, agent := range agents {
		record, exists := h.svc.Agent(agent.ID)
		if !exists || !supportsCLIConnectors(record) {
			continue
		}
		bindings, err := h.apps.List(ctx, agent.ID)
		if err != nil {
			failures = append(failures, err)
			continue
		}
		for _, binding := range bindings {
			if binding.AppID != "scion" || binding.Kind != apps.KindCLI || !binding.Enabled || binding.ScionRepository != "" {
				continue
			}
			if err := h.refreshScionAgent(ctx, agent.ID, binding.InstallationID, credential); err != nil {
				failures = append(failures, err)
			}
		}
	}
	return errors.Join(failures...)
}

func (h *Handler) refreshScionAgent(ctx context.Context, agentID, bindingID string, credential apps.ScionAccountCredential) error {
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	refresh := func(ctx context.Context) error {
		item, ok := h.svc.Agent(agentID)
		if !ok || item.ArchivedAt != nil {
			return nil
		}
		return h.apps.RefreshScionBinding(ctx, agentID, bindingID, hex.EncodeToString(nonce[:]), credential)
	}
	if h.agentRuntime != nil {
		return h.agentRuntime.WithAgentLifecycle(ctx, agentID, refresh)
	}
	return refresh(ctx)
}

// The caller holds scionCredentialMu while creating or replacing bindings.
func (h *Handler) authorizeScionAgent(ctx context.Context, agentID, resourceID, repository, token string, scoped apps.ScionAccountCredential) (apps.Installation, error) {
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return apps.Installation{}, err
	}
	var item apps.Installation
	authorize := func(ctx context.Context) error {
		agent, exists := h.svc.Agent(agentID)
		if !exists || agent.ArchivedAt != nil {
			return apps.ErrNotFound
		}
		var err error
		item, err = h.apps.AuthorizeScionBinding(ctx, agentID, resourceID, repository, token, hex.EncodeToString(nonce[:]), scoped)
		return err
	}
	if h.agentRuntime != nil {
		err := h.agentRuntime.WithAgentLifecycle(ctx, agentID, authorize)
		return item, err
	}
	err := authorize(ctx)
	return item, err
}

func (h *Handler) handleScionLogout(w http.ResponseWriter, r *http.Request) {
	setNoStoreHeaders(w)
	id := pathValue(r, "resource_id")
	h.scionCredentialMu.Lock()
	defer h.scionCredentialMu.Unlock()
	h.scionLoginMu.Lock()
	for state, attempt := range h.scionLogins {
		if attempt.resourceID == id {
			delete(h.scionLogins, state)
		}
	}
	h.scionLoginMu.Unlock()
	current := h.scionAccountFor(id)
	if current.Token != "" {
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		conn, err := newScionClient()
		if err == nil {
			defer conn.Close()
			err = h.stopScionPublications(ctx, id, current)
			if err == nil {
				err = h.disconnectScionCredentials(ctx, conn, id, current)
			}
		}
		if err == nil {
			err = h.apps.SaveScionAccountCredential(id, nil)
		}
		if err != nil {
			writeCodedAPIError(w, http.StatusBadGateway, "scion_revoke_failed", "Scion authorization could not be revoked. Try again.")
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}
