package apps

import (
	"context"
	csgAuth "csgclaw/internal/auth"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"golang.org/x/oauth2"
)

const (
	oauthFlowTimeout       = 10 * time.Minute
	oauthStartTimeout      = 20 * time.Second
	oauthTokenTimeout      = 20 * time.Second
	oauthHTTPTimeout       = 30 * time.Second
	oauthMaxRedirects      = 5
	oauthInitializeRequest = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"csgclaw-app","version":"1.0.0"}}}`
)

var (
	// ErrOAuthState means an authorization callback does not match a live flow.
	ErrOAuthState = errors.New("OAuth authorization request is invalid or expired")
	// ErrOAuthCallback means the callback omitted both a code and an error.
	ErrOAuthCallback = errors.New("OAuth callback is invalid")
)

// OAuthStartResult is returned when a browser authorization flow is ready.
type OAuthStartResult struct {
	AuthURL string `json:"auth_url"`
}

type oauthCallback struct {
	Code             string
	State            string
	Iss              string
	Error            string
	ErrorDescription string
}

type oauthFlow struct {
	resourceID  string
	resourceURL string
	version     time.Time
	hadGrant    bool
	savedGrant  bool
	state       string
	callbackURL string
	sandbox     bool
	resultCh    chan oauthCallback
	urlCh       chan string
	errCh       chan error
	cancel      context.CancelFunc
	expiresAt   time.Time
}

func oauthLoginRequiredError() *ConnectionError {
	return connectionError("app_oauth_login_required", "Sign in to authorize this connector before connecting.", http.StatusUnauthorized, true)
}

func oauthFlowError(err error) *ConnectionError {
	var detail *ConnectionError
	if errors.As(err, &detail) {
		return detail
	}
	var retrieve *oauth2.RetrieveError
	if errors.As(err, &retrieve) {
		return oauthTokenError(err)
	}
	switch {
	case errors.Is(err, ErrOAuthState):
		return connectionError("app_oauth_state_invalid", "The authorization request is invalid or expired. Start sign-in again.", http.StatusBadRequest, false)
	case errors.Is(err, context.DeadlineExceeded):
		return connectionError("app_oauth_timeout", "Authorization timed out. Try signing in again.", 0, false)
	case errors.Is(err, context.Canceled):
		return connectionError("app_oauth_cancelled", "Authorization was cancelled. Try signing in again.", 0, false)
	default:
		return connectionError("app_oauth_failed", "OAuth authorization failed. Try signing in again.", 0, false)
	}
}

func oauthTokenError(err error) *ConnectionError {
	var detail *ConnectionError
	if errors.As(err, &detail) {
		return detail
	}
	var retrieve *oauth2.RetrieveError
	if errors.As(err, &retrieve) {
		status := 0
		if retrieve.Response != nil {
			status = retrieve.Response.StatusCode
		}
		switch retrieve.ErrorCode {
		case "invalid_grant":
			return connectionError("app_oauth_login_required", "OAuth authorization expired or was revoked. Sign in again to reconnect this connector.", http.StatusUnauthorized, true)
		case "invalid_client":
			return connectionError("app_oauth_token_failed", "The OAuth client is no longer valid for this connector. Sign in again to register a new client.", status, false)
		}
		return connectionError("app_oauth_token_failed", "OAuth token refresh failed. Try signing in again.", status, false)
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return connectionError("app_oauth_token_failed", "OAuth token refresh timed out. Try again.", 0, false)
	}
	return connectionError("app_oauth_token_failed", "OAuth token refresh failed. Try signing in again.", 0, false)
}

func oauthConnectionError(err error) *ConnectionError {
	var detail *ConnectionError
	if errors.As(err, &detail) {
		return detail
	}
	return nil
}

// logOAuthFailure records enough context to locate a failed authorization or
// refresh without logging tokens, authorization codes, auth URLs, or raw
// provider responses.
func logOAuthFailure(resourceID, appID, stage string, err error) {
	detail := oauthFlowError(err)
	attrs := []any{
		"resource_id", resourceID,
		"app_id", appID,
		"stage", stage,
		"error_code", detail.Code,
		"message", detail.Message,
	}
	if detail.HTTPStatus != 0 {
		attrs = append(attrs, "http_status", detail.HTTPStatus)
	}
	slog.Warn("App OAuth flow failed", attrs...)
}

func (s *Service) registerOAuthFlow(flow *oauthFlow) {
	s.oauthMu.Lock()
	if s.oauthFlows == nil {
		s.oauthFlows = map[string]*oauthFlow{}
	}
	if s.oauthByResource == nil {
		s.oauthByResource = map[string]*oauthFlow{}
	}
	previous := s.oauthByResource[flow.resourceID]
	s.oauthByResource[flow.resourceID] = flow
	s.oauthMu.Unlock()
	if previous != nil {
		previous.cancel()
	}
}

func (s *Service) bindOAuthFlowState(flow *oauthFlow, state string) error {
	s.oauthMu.Lock()
	defer s.oauthMu.Unlock()
	if s.oauthByResource[flow.resourceID] != flow {
		return context.Canceled
	}
	if s.oauthFlows[state] != nil {
		return errors.New("duplicate OAuth state")
	}
	flow.state = state
	s.oauthFlows[state] = flow
	return nil
}

func (s *Service) oauthFlowCurrent(flow *oauthFlow) bool {
	s.oauthMu.Lock()
	defer s.oauthMu.Unlock()
	return s.oauthByResource[flow.resourceID] == flow
}

func (s *Service) finishOAuthFlow(flow *oauthFlow) {
	s.oauthMu.Lock()
	if flow.state != "" && s.oauthFlows[flow.state] == flow {
		delete(s.oauthFlows, flow.state)
	}
	if s.oauthByResource[flow.resourceID] == flow {
		delete(s.oauthByResource, flow.resourceID)
	}
	s.oauthMu.Unlock()
	flow.cancel()
}

func (s *Service) cancelOAuthFlow(resourceID string) {
	s.oauthMu.Lock()
	flow := s.oauthByResource[resourceID]
	if flow != nil {
		delete(s.oauthByResource, resourceID)
		if flow.state != "" && s.oauthFlows[flow.state] == flow {
			delete(s.oauthFlows, flow.state)
		}
	}
	s.oauthMu.Unlock()
	if flow != nil {
		flow.cancel()
	}
}

// StartOAuth begins browser authorization for a saved OAuth2 connector
// resource. It returns once the authorization URL is ready; the browser
// callback completes the exchange and connection check asynchronously.
func (s *Service) StartOAuth(ctx context.Context, resourceID, callbackURL string) (OAuthStartResult, error) {
	callbackURL = strings.TrimSpace(callbackURL)
	fixed, sandboxErr := csgAuth.SandboxOAuthCallbackURL()
	sandbox := sandboxErr == nil && fixed != "" && callbackURL == fixed
	if sandboxErr != nil || (fixed != "" && !sandbox) || (fixed == "" && !validOAuthCallbackURL(callbackURL)) {
		detail := connectionError("app_oauth_callback_unavailable", "OAuth callback is unavailable. Check the CSGClaw access address and sandbox configuration.", 0, false)
		logOAuthFailure(resourceID, "", "start", detail)
		return OAuthStartResult{}, detail
	}
	s.mu.Lock()
	e, err := s.findLocked("", resourceID)
	if err != nil {
		s.mu.Unlock()
		logOAuthFailure(resourceID, "", "start", err)
		return OAuthStartResult{}, err
	}
	r := copyJSON(e.record)
	s.mu.Unlock()
	if r.Kind == KindCLI || r.Config.AuthMode != "oauth2" || !s.supportsOAuth2App(r.AppID) {
		logOAuthFailure(resourceID, r.AppID, "start", ErrUnsupportedOAuth)
		return OAuthStartResult{}, ErrUnsupportedOAuth
	}
	r.Config = s.packageConfig(r.AppID, r.Config, r.Credentials)
	if err := validateConfig(r.Config, r.AppID); err != nil {
		logOAuthFailure(resourceID, r.AppID, "start", err)
		return OAuthStartResult{}, err
	}
	flowCtx, cancel := context.WithTimeout(s.ctx, oauthFlowTimeout)
	flow := &oauthFlow{
		resourceID:  resourceID,
		resourceURL: r.Config.URL,
		callbackURL: callbackURL,
		sandbox:     sandbox,
		version:     r.UpdatedAt,
		hadGrant:    r.Credentials.OAuth2 != nil && r.Credentials.OAuth2.authorized(),
		resultCh:    make(chan oauthCallback, 1),
		urlCh:       make(chan string, 1),
		errCh:       make(chan error, 1),
		cancel:      cancel,
		expiresAt:   time.Now().Add(oauthFlowTimeout),
	}
	s.registerOAuthFlow(flow)
	go s.runOAuthFlow(flowCtx, flow, r, callbackURL)
	select {
	case authURL := <-flow.urlCh:
		s.markOAuthHealth(flow, Installation{Status: "connecting"}, true)
		return OAuthStartResult{AuthURL: authURL}, nil
	case err := <-flow.errCh:
		s.finishOAuthFlow(flow)
		return OAuthStartResult{}, oauthFlowError(err)
	case <-ctx.Done():
		s.finishOAuthFlow(flow)
		logOAuthFailure(resourceID, r.AppID, "start", ctx.Err())
		return OAuthStartResult{}, ctx.Err()
	case <-time.After(oauthStartTimeout):
		s.finishOAuthFlow(flow)
		detail := connectionError("app_oauth_timeout", "Timed out preparing OAuth sign-in. Try again.", 0, false)
		logOAuthFailure(resourceID, r.AppID, "start", detail)
		return OAuthStartResult{}, detail
	}
}

// MatchesSandboxOAuthState only recognizes an active grant for the trusted gateway.
func (s *Service) MatchesSandboxOAuthState(state, callbackURL string) bool {
	if state == "" || callbackURL == "" {
		return false
	}
	s.oauthMu.Lock()
	defer s.oauthMu.Unlock()
	flow := s.oauthFlows[state]
	return flow != nil && flow.sandbox && flow.callbackURL == callbackURL && flow.state == state && time.Now().Before(flow.expiresAt)
}

// ResolveOAuthCallback validates and claims a browser callback for a pending
// flow. The token exchange happens in the flow goroutine, so a browser redirect
// returns immediately after its request is accepted.
func (s *Service) ResolveOAuthCallback(values url.Values) error {
	states := values["state"]
	if len(states) != 1 || strings.TrimSpace(states[0]) == "" {
		slog.Warn("App OAuth callback rejected", "stage", "callback", "error_code", "app_oauth_state_invalid")
		return ErrOAuthState
	}
	state := states[0]
	cb := oauthCallback{
		Code:             singleQueryValue(values, "code"),
		State:            state,
		Iss:              singleQueryValue(values, "iss"),
		Error:            singleQueryValue(values, "error"),
		ErrorDescription: singleQueryValue(values, "error_description"),
	}
	if cb.Error == "" && strings.TrimSpace(cb.Code) == "" {
		slog.Warn("App OAuth callback rejected", "stage", "callback", "error_code", "app_oauth_callback_invalid")
		return ErrOAuthCallback
	}
	if len(values["code"]) > 1 || len(values["iss"]) > 1 || len(values["error"]) > 1 || len(values["error_description"]) > 1 {
		slog.Warn("App OAuth callback rejected", "stage", "callback", "error_code", "app_oauth_callback_invalid")
		return ErrOAuthCallback
	}
	s.oauthMu.Lock()
	flow := s.oauthFlows[state]
	if flow == nil || flow.state != state || time.Now().After(flow.expiresAt) {
		if flow != nil && s.oauthFlows[state] == flow {
			delete(s.oauthFlows, state)
		}
		s.oauthMu.Unlock()
		slog.Warn("App OAuth callback rejected", "stage", "callback", "error_code", "app_oauth_state_invalid")
		return ErrOAuthState
	}
	// Consume the state before handing it off: a second browser request with
	// the same code must not cause a second token exchange.
	delete(s.oauthFlows, state)
	s.oauthMu.Unlock()
	select {
	case flow.resultCh <- cb:
		return nil
	default:
		slog.Warn("App OAuth callback rejected", "resource_id", flow.resourceID, "stage", "callback", "error_code", "app_oauth_state_invalid")
		return ErrOAuthState
	}
}

func singleQueryValue(values url.Values, key string) string {
	items := values[key]
	if len(items) != 1 {
		return ""
	}
	return items[0]
}

func (s *Service) runOAuthFlow(ctx context.Context, flow *oauthFlow, r record, callbackURL string) {
	defer s.finishOAuthFlow(flow)
	stage := "discovery"
	fail := func(err error) {
		detail := oauthFlowError(err)
		logOAuthFailure(flow.resourceID, r.AppID, stage, err)
		s.markOAuthHealth(flow, Installation{Status: "error", LastErrorCode: detail.Code, LastError: detail.Message, LastErrorHTTPStatus: detail.HTTPStatus}, false)
		select {
		case flow.errCh <- err:
		default:
		}
	}
	oauthClient := s.oauthHTTPClient(r.Config.URL)
	handler, err := auth.NewAuthorizationCodeHandler(&auth.AuthorizationCodeHandlerConfig{
		DynamicClientRegistrationConfig: &auth.DynamicClientRegistrationConfig{Metadata: &oauthex.ClientRegistrationMetadata{
			RedirectURIs:            []string{callbackURL},
			TokenEndpointAuthMethod: "none",
			GrantTypes:              []string{"authorization_code", "refresh_token"},
			ResponseTypes:           []string{"code"},
			ClientName:              "CSGClaw",
		}},
		RedirectURL:         callbackURL,
		RequestRefreshToken: true,
		Client:              oauthClient,
		AuthorizationCodeFetcher: func(fctx context.Context, args *auth.AuthorizationArgs) (*auth.AuthorizationResult, error) {
			authURL, err := url.Parse(args.URL)
			if err != nil {
				return nil, errors.New("invalid authorization URL")
			}
			if err := (oauthEndpointPolicy{connectorURL: r.Config.URL}).validate(fctx, authURL); err != nil {
				return nil, err
			}
			state := authURL.Query().Get("state")
			if state == "" {
				return nil, errors.New("missing OAuth state")
			}
			routedState := state
			if flow.sandbox {
				routedState = csgAuth.SandboxOAuthState(state)
				query := authURL.Query()
				query.Set("state", routedState)
				authURL.RawQuery = query.Encode()
			}
			if err := s.bindOAuthFlowState(flow, routedState); err != nil {
				return nil, err
			}
			select {
			case flow.urlCh <- authURL.String():
			default:
			}
			select {
			case res := <-flow.resultCh:
				if res.Error != "" {
					if res.Error == "access_denied" {
						return nil, connectionError("app_oauth_authorization_denied", "Authorization was declined. Try signing in again.", 0, false)
					}
					return nil, connectionError("app_oauth_failed", "Authorization was not completed. Try signing in again.", 0, false)
				}
				if res.State != routedState {
					return nil, ErrOAuthState
				}
				stage = "token_exchange"
				return &auth.AuthorizationResult{Code: res.Code, State: state, Iss: res.Iss}, nil
			case <-fctx.Done():
				return nil, fctx.Err()
			}
		},
		NewTokenSource: func(tctx context.Context, cfg *oauth2.Config, token *oauth2.Token) (oauth2.TokenSource, error) {
			stage = "credential_store"
			if ctx.Err() != nil || !s.oauthFlowCurrent(flow) {
				return nil, context.Canceled
			}
			if token == nil || !validOAuthTokenValue(token.AccessToken) {
				return nil, errors.New("invalid OAuth token response")
			}
			tokenType := token.TokenType
			if tokenType == "" {
				tokenType = "Bearer"
			}
			creds := OAuth2Credentials{
				AccessToken:  token.AccessToken,
				RefreshToken: token.RefreshToken,
				TokenType:    tokenType,
				Expiry:       token.Expiry.UTC(),
				ClientID:     cfg.ClientID,
				ClientSecret: cfg.ClientSecret,
				TokenURL:     cfg.Endpoint.TokenURL,
				AuthStyle:    int(cfg.Endpoint.AuthStyle),
				Scopes:       append([]string(nil), cfg.Scopes...),
				RedirectURL:  cfg.RedirectURL,
			}
			if err := s.saveOAuthCredentials(flow, creds); err != nil {
				return nil, err
			}
			return newOAuthTokenSource(s, flow.resourceID, r.Config.URL, creds, oauthClient), nil
		},
	})
	if err != nil {
		fail(err)
		return
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.Config.URL, strings.NewReader(oauthInitializeRequest))
	if err != nil {
		fail(err)
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := oauthClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			fail(ctx.Err())
			return
		}
		fail(connectionError("app_oauth_discovery_failed", "Could not reach the connector's OAuth service. Check the URL and network connection.", 0, false))
		return
	}
	if resp.StatusCode != http.StatusUnauthorized {
		resp.Body.Close()
		fail(connectionError("app_oauth_discovery_failed", "This connector did not advertise an OAuth authorization challenge.", resp.StatusCode, false))
		return
	}
	stage = "authorize"
	authorizeErr := handler.Authorize(ctx, req, resp)
	_ = resp.Body.Close()
	if authorizeErr != nil {
		if ctx.Err() != nil {
			fail(ctx.Err())
			return
		}
		fail(authorizeErr)
		return
	}
	if !s.oauthFlowCurrent(flow) || ctx.Err() != nil {
		return
	}
	stage = "credential_check"
	creds, ok := s.oauthCredentials(flow.resourceID, r.Config.URL)
	if !ok {
		fail(oauthLoginRequiredError())
		return
	}
	stage = "probe"
	probe, probeErr := s.Probe(ctx, "", ProbeRequest{AppID: r.AppID, Config: r.Config, Credentials: Credentials{OAuth2: &creds}, resourceID: flow.resourceID})
	if probeErr != nil {
		fail(probeErr)
		return
	}
	if !s.oauthFlowCurrent(flow) || ctx.Err() != nil {
		return
	}
	if resource, err := s.Get(ctx, "", flow.resourceID); err == nil {
		_, _ = s.RecordResourceProbe(resource, probe)
	}
	s.reconnectOAuthBindings(ctx, flow.resourceID)
}

func validOAuthTokenValue(value string) bool {
	return value != "" && len(value) <= 8192 && !strings.ContainsAny(value, " \r\n\t")
}

func (s *Service) saveOAuthCredentials(flow *oauthFlow, creds OAuth2Credentials) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.oauthFlowCurrent(flow) {
		return context.Canceled
	}
	e, err := s.findLocked("", flow.resourceID)
	if err != nil {
		return err
	}
	if !e.record.UpdatedAt.Equal(flow.version) || e.record.Config.AuthMode != "oauth2" || e.record.Config.URL != flow.resourceURL || !s.supportsOAuth2App(e.record.AppID) {
		return connectionError("app_oauth_config_changed", "The connector settings changed during sign-in. Start sign-in again.", 0, false)
	}
	next := copyJSON(e.record)
	next.Credentials.OAuth2 = &creds
	next.Credentials.Token = ""
	if err := s.persistLocked(flow.resourceID, &next); err != nil {
		return err
	}
	e.record = next
	flow.savedGrant = true
	return nil
}

// updateOAuthToken persists a refreshed token without changing the resource
// revision or dropping connections that are already using the grant. If the
// grant was replaced while the refresh was in flight, the newer grant wins.
func (s *Service) updateOAuthToken(resourceID, resourceURL string, previous OAuth2Credentials, creds OAuth2Credentials) (OAuth2Credentials, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, err := s.findLocked("", resourceID)
	if err != nil {
		return OAuth2Credentials{}, err
	}
	current := e.record.Credentials.OAuth2
	if current == nil || current.ClientID != previous.ClientID || e.record.Config.AuthMode != "oauth2" || e.record.Config.URL != resourceURL {
		return OAuth2Credentials{}, connectionError("app_oauth_config_changed", "The connector settings changed during token refresh. Sign in again if needed.", 0, false)
	}
	if !sameOAuthGrant(*current, previous) {
		return copyJSON(*current), nil
	}
	next := copyJSON(e.record)
	next.Credentials.OAuth2 = &creds
	if err := s.persistLocked(resourceID, &next); err != nil {
		return OAuth2Credentials{}, err
	}
	e.record = next
	return copyJSON(creds), nil
}

func (s *Service) clearOAuthGrant(resourceID, resourceURL string, previous OAuth2Credentials, detail *ConnectionError) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, err := s.findLocked("", resourceID)
	if err != nil {
		return
	}
	current := e.record.Credentials.OAuth2
	if current == nil || current.ClientID != previous.ClientID || !sameOAuthGrant(*current, previous) || e.record.Config.URL != resourceURL {
		return
	}
	next := copyJSON(e.record)
	next.Credentials.OAuth2 = nil
	if err := s.persistLocked(resourceID, &next); err != nil {
		return
	}
	e.record = next
	e.resourceHealth = &resourceHealth{
		version:   next.UpdatedAt,
		checkedAt: time.Now(),
		status:    Installation{Status: "authorization_required", LastErrorCode: detail.Code, LastError: detail.Message, LastErrorHTTPStatus: detail.HTTPStatus},
	}
}

func (s *Service) oauthCredentials(resourceID, resourceURL string) (OAuth2Credentials, bool) {
	creds, err := s.savedOAuthCredentials(resourceID, resourceURL)
	if err != nil {
		return OAuth2Credentials{}, false
	}
	return creds, true
}

// markOAuthHealth updates the transient global resource view for a live sign-in
// flow. Re-authorizing an already authorized resource must not hide its
// working connection if the new browser attempt is declined or times out, but
// the failed attempt still needs to be visible to the user.
func (s *Service) markOAuthHealth(flow *oauthFlow, status Installation, checking bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.oauthMu.Lock()
	current := s.oauthByResource[flow.resourceID] == flow
	s.oauthMu.Unlock()
	if !current {
		return
	}
	e, err := s.findLocked("", flow.resourceID)
	if err != nil || !e.record.UpdatedAt.Equal(flow.version) {
		return
	}
	if flow.hadGrant && !flow.savedGrant {
		if creds := e.record.Credentials.OAuth2; creds != nil && creds.authorized() {
			if status.Status != "error" {
				return
			}
			health := &resourceHealth{
				version:   flow.version,
				checkedAt: time.Now(),
				status: Installation{
					Status:              "connected",
					LastErrorCode:       status.LastErrorCode,
					LastError:           status.LastError,
					LastErrorHTTPStatus: status.LastErrorHTTPStatus,
				},
			}
			if previous := e.resourceHealth; previous != nil && previous.version.Equal(e.record.UpdatedAt) {
				health.tools = previous.tools
			}
			e.resourceHealth = health
			return
		}
	}
	health := &resourceHealth{version: flow.version, checking: checking, status: status}
	if !checking {
		health.checkedAt = time.Now()
	}
	e.resourceHealth = health
}

func (s *Service) reconnectOAuthBindings(ctx context.Context, resourceID string) {
	type changed struct {
		agent, id string
		conn      *connection
		revision  uint64
		reconnect bool
	}
	s.mu.Lock()
	resource, ok := s.entries[resourceID]
	if !ok {
		s.mu.Unlock()
		return
	}
	resourceRecord := copyJSON(resource.record)
	changes := []changed{}
	for bindingID, e := range s.entries {
		if e.record.ResourceID != resourceID {
			continue
		}
		old := e.connection
		revision := s.detachLocked(e)
		e.generation++
		hydrateBinding(&e.record, resourceRecord)
		e.record.LastError, e.record.LastErrorCode, e.record.LastErrorHTTPStatus = "", "", 0
		e.record.Status = "needs_configuration"
		if e.record.Disconnected {
			e.record.Status = "disconnected"
		}
		changes = append(changes, changed{e.record.AgentID, bindingID, old, revision, e.record.Status != "connecting" && e.record.active() && !e.record.Disconnected && e.record.ConnectRequested})
	}
	s.mu.Unlock()
	for _, c := range changes {
		c.conn.close()
		s.notify(c.agent, c.revision)
	}
	var reconnects sync.WaitGroup
	for _, c := range changes {
		if c.reconnect {
			reconnects.Go(func() { _, _ = s.connect(ctx, c.agent, c.id, false) })
		}
	}
	reconnects.Wait()
}

func (s *Service) oauthHandler(resourceID string, c Config, credentials Credentials) (*auth.AuthorizationCodeHandler, error) {
	if credentials.OAuth2 == nil || !credentials.OAuth2.authorized() {
		return nil, oauthLoginRequiredError()
	}
	// Stored OAuth grants are issued for the saved resource URL only. Resolve
	// the grant from storage instead of trusting the caller's copy and URL, so
	// a draft probe cannot attach a saved bearer token to a different origin.
	creds, err := s.savedOAuthCredentials(resourceID, c.URL)
	if err != nil {
		return nil, err
	}
	if creds.ClientID == "" || creds.TokenURL == "" || creds.RedirectURL == "" {
		return nil, oauthLoginRequiredError()
	}
	client := s.oauthHTTPClient(c.URL)
	preregistered := &oauthex.ClientCredentials{ClientID: creds.ClientID}
	if creds.ClientSecret != "" {
		preregistered.ClientSecretAuth = &oauthex.ClientSecretAuth{ClientSecret: creds.ClientSecret}
	}
	handler, err := auth.NewAuthorizationCodeHandler(&auth.AuthorizationCodeHandlerConfig{
		PreregisteredClient: preregistered,
		RedirectURL:         creds.RedirectURL,
		RequestRefreshToken: true,
		Client:              client,
		AuthorizationCodeFetcher: func(context.Context, *auth.AuthorizationArgs) (*auth.AuthorizationResult, error) {
			return nil, connectionError("app_oauth_login_required", "OAuth authorization expired or was revoked. Sign in again to reconnect this connector.", http.StatusUnauthorized, true)
		},
		InitialTokenSource: newOAuthTokenSource(s, resourceID, c.URL, creds, client),
	})
	if err != nil {
		return nil, connectionError("app_oauth_login_required", "Stored OAuth configuration is invalid. Sign in again to reconnect this connector.", http.StatusUnauthorized, true)
	}
	return handler, nil
}

// savedOAuthCredentials returns the stored OAuth grant only when it belongs to
// the saved resource at resourceURL. This is the single gate for presenting an
// access or refresh token to a connector endpoint.
func (s *Service) savedOAuthCredentials(resourceID, resourceURL string) (OAuth2Credentials, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, err := s.findLocked("", resourceID)
	if err != nil || e.record.Credentials.OAuth2 == nil || !e.record.Credentials.OAuth2.authorized() {
		return OAuth2Credentials{}, oauthLoginRequiredError()
	}
	if e.record.Config.AuthMode != "oauth2" || e.record.Config.URL != resourceURL {
		return OAuth2Credentials{}, connectionError(
			"app_oauth_config_changed",
			"The connector URL changed. Save the new URL and sign in again before testing.",
			http.StatusBadRequest,
			false,
		)
	}
	return copyJSON(*e.record.Credentials.OAuth2), nil
}

type oauthTokenSource struct {
	mu          sync.Mutex
	service     *Service
	resourceID  string
	resourceURL string
	creds       OAuth2Credentials
	client      *http.Client
	token       *oauth2.Token
}

func newOAuthTokenSource(service *Service, resourceID, resourceURL string, creds OAuth2Credentials, client *http.Client) *oauthTokenSource {
	return &oauthTokenSource{service: service, resourceID: resourceID, resourceURL: resourceURL, creds: creds, client: client, token: oauthTokenFromCredentials(creds)}
}

func oauthTokenFromCredentials(creds OAuth2Credentials) *oauth2.Token {
	tokenType := creds.TokenType
	if tokenType == "" {
		tokenType = "Bearer"
	}
	return &oauth2.Token{AccessToken: creds.AccessToken, RefreshToken: creds.RefreshToken, TokenType: tokenType, Expiry: creds.Expiry}
}

func (ts *oauthTokenSource) Token() (*oauth2.Token, error) {
	ts.mu.Lock()
	if ts.token == nil {
		ts.token = oauthTokenFromCredentials(ts.creds)
	}
	if oauthTokenFresh(ts.token) {
		token := ts.token
		ts.mu.Unlock()
		return token, nil
	}
	ts.mu.Unlock()

	if ts.service == nil {
		return nil, oauthLoginRequiredError()
	}

	var creds OAuth2Credentials
	if ts.resourceID != "" {
		if latest, ok := ts.service.oauthCredentials(ts.resourceID, ts.resourceURL); ok {
			ts.mu.Lock()
			if latest.AccessToken != ts.creds.AccessToken || latest.RefreshToken != ts.creds.RefreshToken || !latest.Expiry.Equal(ts.creds.Expiry) {
				ts.creds = latest
				ts.token = oauthTokenFromCredentials(latest)
				if oauthTokenFresh(ts.token) {
					token := ts.token
					ts.mu.Unlock()
					return token, nil
				}
			}
			creds = ts.creds
			ts.mu.Unlock()
		} else {
			ts.mu.Lock()
			creds = ts.creds
			ts.mu.Unlock()
		}
	} else {
		ts.mu.Lock()
		creds = ts.creds
		ts.mu.Unlock()
	}
	if creds.RefreshToken == "" || creds.ClientID == "" || creds.TokenURL == "" {
		return nil, oauthLoginRequiredError()
	}

	// Do not hold ts.mu while singleflight waits on the network refresh: other
	// callers on this token source must be able to observe the refreshed token
	// as soon as it lands, and a slow provider must not block unrelated access
	// to the source's state.
	key := oauthRefreshKey(ts.resourceID, creds)
	result := <-ts.service.oauthRefreshes.DoChan(key, func() (any, error) {
		return ts.service.refreshOAuthToken(ts.resourceID, ts.resourceURL, creds, ts.client)
	})
	if result.Err != nil {
		return nil, result.Err
	}
	updated, ok := result.Val.(OAuth2Credentials)
	if !ok || !validOAuthTokenValue(updated.AccessToken) {
		return nil, connectionError("app_oauth_token_failed", "OAuth token refresh returned an invalid token. Try signing in again.", 0, false)
	}

	ts.mu.Lock()
	defer ts.mu.Unlock()
	if ts.token == nil || !oauthTokenFresh(ts.token) || sameOAuthGrant(ts.creds, creds) {
		ts.creds = updated
		ts.token = oauthTokenFromCredentials(updated)
	}
	return ts.token, nil
}

func oauthTokenFresh(token *oauth2.Token) bool {
	return token != nil && token.AccessToken != "" && token.Valid() &&
		(token.Expiry.IsZero() || time.Until(token.Expiry) > time.Minute)
}

func oauthRefreshKey(resourceID string, creds OAuth2Credentials) string {
	return strings.Join([]string{resourceID, creds.ClientID, creds.TokenURL, creds.RefreshToken}, "\x00")
}

// refreshOAuthToken shares one in-flight refresh per grant, like the OpenCSG
// OAuth session, and completes it even if the connection that triggered it
// closes. Rotation is persisted atomically; a concurrent re-authorization wins.
func (s *Service) refreshOAuthToken(resourceID, resourceURL string, previous OAuth2Credentials, client *http.Client) (OAuth2Credentials, error) {
	if resourceID != "" {
		if latest, ok := s.oauthCredentials(resourceID, resourceURL); ok && oauthTokenFresh(oauthTokenFromCredentials(latest)) &&
			(latest.AccessToken != previous.AccessToken || latest.RefreshToken != previous.RefreshToken || !latest.Expiry.Equal(previous.Expiry)) {
			return latest, nil
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), oauthTokenTimeout)
	defer cancel()
	ctx = context.WithValue(ctx, oauth2.HTTPClient, client)
	cfg := &oauth2.Config{
		ClientID:     previous.ClientID,
		ClientSecret: previous.ClientSecret,
		Endpoint:     oauth2.Endpoint{TokenURL: previous.TokenURL, AuthStyle: oauth2.AuthStyle(previous.AuthStyle)},
		RedirectURL:  previous.RedirectURL,
		Scopes:       append([]string(nil), previous.Scopes...),
	}
	// Pass an expired token so oauth2 always goes through the refresh grant.
	base := cfg.TokenSource(ctx, &oauth2.Token{RefreshToken: previous.RefreshToken, Expiry: time.Now().Add(-time.Minute)})
	token, err := base.Token()
	if err != nil {
		detail := oauthTokenError(err)
		logOAuthFailure(resourceID, "", "token_refresh", detail)
		if detail.Authentication && resourceID != "" {
			s.clearOAuthGrant(resourceID, resourceURL, previous, detail)
		}
		return OAuth2Credentials{}, detail
	}
	if token == nil || !validOAuthTokenValue(token.AccessToken) {
		detail := connectionError("app_oauth_token_failed", "OAuth token refresh returned an invalid token. Try signing in again.", 0, false)
		logOAuthFailure(resourceID, "", "token_refresh", detail)
		return OAuth2Credentials{}, detail
	}
	if token.RefreshToken == "" {
		token.RefreshToken = previous.RefreshToken
	}
	tokenType := token.TokenType
	if tokenType == "" {
		tokenType = previous.TokenType
	}
	if tokenType == "" {
		tokenType = "Bearer"
	}
	updated := previous
	updated.AccessToken = token.AccessToken
	updated.RefreshToken = token.RefreshToken
	updated.TokenType = tokenType
	updated.Expiry = token.Expiry.UTC()
	if resourceID == "" {
		return updated, nil
	}
	return s.updateOAuthToken(resourceID, resourceURL, previous, updated)
}

// sameOAuthGrant reports whether two stored credentials are the same grant.
// Access token and expiry are included so a re-authorization that reuses the
// provider's refresh token still counts as a newer grant.
func sameOAuthGrant(a, b OAuth2Credentials) bool {
	return a.ClientID == b.ClientID &&
		a.AccessToken == b.AccessToken &&
		a.RefreshToken == b.RefreshToken &&
		a.Expiry.Equal(b.Expiry)
}

func validOAuthCallbackURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path == "" {
		return false
	}
	switch strings.ToLower(u.Hostname()) {
	case "localhost", "127.0.0.1", "::1":
		return true
	default:
		return false
	}
}

var (
	errOAuthEndpointNotAllowed   = errors.New("OAuth endpoint address is not allowed")
	errOAuthEndpointUnresolvable = errors.New("OAuth endpoint host could not be resolved")
	oauthMetadataAddress         = netip.MustParseAddr("100.100.100.200")
	oauthBroadcastAddress        = netip.MustParseAddr("255.255.255.255")
)

// oauthEndpointPolicy prevents OAuth discovery, registration, token, and
// redirect requests from being steered into loopback, private, link-local, or
// metadata addresses when the connector itself is a public endpoint. A
// connector configured on a local/private host keeps access to local/private
// OAuth endpoints, which is needed for local development and internal hosts.
type oauthEndpointPolicy struct {
	connectorURL string
	resolve      func(context.Context, string) ([]netip.Addr, error)
}

func (p oauthEndpointPolicy) resolver() func(context.Context, string) ([]netip.Addr, error) {
	if p.resolve != nil {
		return p.resolve
	}
	return func(ctx context.Context, host string) ([]netip.Addr, error) {
		return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	}
}

func (p oauthEndpointPolicy) lookup(ctx context.Context, host string) ([]netip.Addr, error) {
	return p.resolver()(ctx, host)
}

func (p oauthEndpointPolicy) connectorIsLocal(ctx context.Context) bool {
	raw := strings.TrimSpace(p.connectorURL)
	if raw == "" {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if isLoopbackHostname(host) {
		return true
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		return isLocalOAuthAddr(addr.Unmap())
	}
	addrs, err := p.lookup(ctx, host)
	if err != nil || len(addrs) == 0 {
		return false
	}
	for _, addr := range addrs {
		addr = addr.Unmap()
		if isAlwaysBlockedOAuthAddr(addr) || !isLocalOAuthAddr(addr) {
			return false
		}
	}
	return true
}

func (p oauthEndpointPolicy) validate(ctx context.Context, u *url.URL) error {
	if err := validateOAuthEndpointURL(u); err != nil {
		return err
	}
	localAllowed := p.connectorIsLocal(ctx)
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host == "localhost" {
		if localAllowed {
			return nil
		}
		return errOAuthEndpointNotAllowed
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		return validateOAuthEndpointAddr(addr.Unmap(), localAllowed)
	}
	addrs, err := p.lookup(ctx, host)
	if err != nil || len(addrs) == 0 {
		return errOAuthEndpointUnresolvable
	}
	for _, addr := range addrs {
		if err := validateOAuthEndpointAddr(addr.Unmap(), localAllowed); err != nil {
			return err
		}
	}
	return nil
}

func validateOAuthEndpointAddr(addr netip.Addr, localAllowed bool) error {
	if !addr.IsValid() || isAlwaysBlockedOAuthAddr(addr) {
		return errOAuthEndpointNotAllowed
	}
	if isLocalOAuthAddr(addr) && !localAllowed {
		return errOAuthEndpointNotAllowed
	}
	return nil
}

func isAlwaysBlockedOAuthAddr(addr netip.Addr) bool {
	return !addr.IsValid() ||
		addr.IsUnspecified() ||
		addr.IsMulticast() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsInterfaceLocalMulticast() ||
		addr == oauthMetadataAddress ||
		addr == oauthBroadcastAddress
}

func isLocalOAuthAddr(addr netip.Addr) bool {
	if !addr.IsValid() {
		return false
	}
	if addr.IsLoopback() || addr.IsPrivate() {
		return true
	}
	if !addr.Is4() {
		return false
	}
	octets := addr.As4()
	return octets[0] == 100 && octets[1] >= 64 && octets[1] <= 127
}

// oauthRoundTripper applies the endpoint URL and address policy to every OAuth
// request, including each redirect hop and the initial request before any
// redirect happens. The OAuth transport itself dials only the addresses that
// were validated at connect time and bypasses environment proxies, because an
// HTTP proxy resolves the target hostname again and cannot preserve IP pinning.
type oauthRoundTripper struct {
	base   http.RoundTripper
	policy oauthEndpointPolicy
}

func (t *oauthRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if err := t.policy.validate(req.Context(), req.URL); err != nil {
		return nil, err
	}
	base := t.base
	if base == nil {
		base = http.DefaultTransport
	}
	return base.RoundTrip(req)
}

// oauthEndpointPolicy.dialContext resolves and validates the target again at
// connection time, then dials only those validated IPs. This closes the DNS
// rebinding window between URL validation and the socket connect.
func (p oauthEndpointPolicy) dialContext(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	localAllowed := p.connectorIsLocal(ctx)
	if isLoopbackHostname(host) {
		if !localAllowed {
			return nil, errOAuthEndpointNotAllowed
		}
		dialer := &net.Dialer{Timeout: oauthHTTPTimeout, KeepAlive: 30 * time.Second}
		return dialer.DialContext(ctx, network, address)
	}
	var addrs []netip.Addr
	if addr, err := netip.ParseAddr(host); err == nil {
		addr = addr.Unmap()
		if err := validateOAuthEndpointAddr(addr, localAllowed); err != nil {
			return nil, err
		}
		addrs = []netip.Addr{addr}
	} else {
		resolved, err := p.lookup(ctx, host)
		if err != nil || len(resolved) == 0 {
			return nil, errOAuthEndpointUnresolvable
		}
		for _, addr := range resolved {
			addr = addr.Unmap()
			if err := validateOAuthEndpointAddr(addr, localAllowed); err != nil {
				return nil, err
			}
			addrs = append(addrs, addr)
		}
	}
	dialer := &net.Dialer{Timeout: oauthHTTPTimeout, KeepAlive: 30 * time.Second}
	var firstErr error
	for _, addr := range addrs {
		conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(addr.String(), port))
		if err == nil {
			return conn, nil
		}
		if firstErr == nil {
			firstErr = err
		}
	}
	if firstErr == nil {
		firstErr = errOAuthEndpointUnresolvable
	}
	return nil, firstErr
}

func newOAuthHTTPTransport(policy oauthEndpointPolicy) *http.Transport {
	transport, ok := http.DefaultTransport.(*http.Transport)
	if ok {
		transport = transport.Clone()
	} else {
		transport = &http.Transport{ForceAttemptHTTP2: true}
	}
	transport.Proxy = nil
	transport.DialContext = policy.dialContext
	return transport
}

// oauthHTTPClient uses a direct, IP-pinned transport for OAuth discovery,
// registration, token, and redirect requests. OAuth token endpoints must use
// HTTPS, except loopback HTTP used by local development and tests.
func (s *Service) oauthHTTPClient(connectorURL string) *http.Client {
	policy := oauthEndpointPolicy{connectorURL: connectorURL}
	return &http.Client{
		Timeout: oauthHTTPTimeout,
		Transport: &oauthRoundTripper{
			base:   newOAuthHTTPTransport(policy),
			policy: policy,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > oauthMaxRedirects {
				return errors.New("too many OAuth redirects")
			}
			return validateOAuthEndpointURL(req.URL)
		},
	}
}

func validateOAuthEndpointURL(u *url.URL) error {
	if u == nil || u.Hostname() == "" || u.User != nil {
		return errors.New("invalid OAuth endpoint URL")
	}
	if u.Scheme == "http" && !isLoopbackHostname(u.Hostname()) {
		return errors.New("OAuth endpoints require HTTPS")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return errors.New("invalid OAuth endpoint scheme")
	}
	return nil
}

func isLoopbackHostname(host string) bool {
	switch strings.ToLower(host) {
	case "localhost", "127.0.0.1", "::1":
		return true
	default:
		return false
	}
}
