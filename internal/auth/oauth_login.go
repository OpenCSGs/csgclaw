package auth

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"
)

const (
	oauthClientID     = "csgclaw"
	OAuthCallbackPath = "/oauth/callback"
	SSOCallbackPath   = "/api/v1/auth/callback"
)

// IsOAuthOrigin accepts the built-in origins and the issuer of the pending
// desktop login. Browser Origin headers contain no path, even for tenant sites.
func IsOAuthOrigin(origin string) bool {
	switch origin {
	case DefaultOpenCSGBaseURL, StageOpenCSGBaseURL, QACSGHubBaseURL:
		return true
	}
	return Default().pendingOAuthOrigin(origin)
}

func (s *Service) pendingOAuthOrigin(origin string) bool {
	browserLogins.Lock()
	defer browserLogins.Unlock()
	login := browserLogins.pending[s.Store.path]
	if login == nil || login.oauth == nil || login.claimed || !s.now().Before(login.expiresAt) {
		return false
	}
	issuer, err := url.Parse(login.oauth.Issuer)
	return err == nil && origin == issuer.Scheme+"://"+issuer.Host
}

type oauthMetadata struct {
	Issuer         string   `json:"issuer"`
	Authorize      string   `json:"authorization_endpoint"`
	Token          string   `json:"token_endpoint"`
	Revoke         string   `json:"revocation_endpoint"`
	Methods        []string `json:"code_challenge_methods_supported"`
	SupportsIssuer bool     `json:"authorization_response_iss_parameter_supported"`
}

// ProbeOAuthSite uses the same discovery and trust rules as Login. A false
// result without an error means the site uses the legacy SSO endpoint.
func ProbeOAuthSite(ctx context.Context, client *http.Client, baseURL string) (bool, error) {
	meta, err := discoverOAuth(ctx, client, EnvironmentForOpenCSGBaseURL(baseURL))
	return meta != nil, err
}

func discoverOAuth(ctx context.Context, client *http.Client, env Environment) (*oauthMetadata, error) {
	site := EnvironmentForOpenCSGBaseURL(env.OpenCSGBaseURL)
	if env.CSGHubBaseURL != site.CSGHubBaseURL || (env.AIGatewayBaseURL != "" && env.AIGatewayBaseURL != site.AIGatewayBaseURL) {
		return nil, errors.New("OAuth Hub or AI Gateway does not match the selected site")
	}
	c := oauthHTTPClient(client)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	for _, path := range []string{"/.well-known/oauth-authorization-server", "/api/v1/oauth/metadata"} {
		meta, err := fetchOAuthMetadata(ctx, c, site.CSGHubBaseURL+path)
		if err != nil {
			return nil, err
		}
		if meta == nil {
			continue
		}
		if meta.Issuer != site.OpenCSGBaseURL ||
			!validOAuthEndpoint(meta.Issuer, meta.Authorize) ||
			!validOAuthEndpoint(meta.Issuer, meta.Token) ||
			!validOAuthEndpoint(meta.Issuer, meta.Revoke) ||
			!meta.SupportsIssuer || !slices.Contains(meta.Methods, "S256") {
			return nil, errors.New("invalid OAuth issuer, endpoints or PKCE capabilities")
		}
		return meta, nil
	}
	return nil, nil
}

func fetchOAuthMetadata(ctx context.Context, client *http.Client, endpoint string) (*oauthMetadata, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, errors.New("could not reach the OAuth metadata service")
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound || (resp.StatusCode == http.StatusFound && resp.Header.Get("Location") == "/errors/not-found") {
		return nil, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("OAuth metadata request failed (HTTP %d)", resp.StatusCode)
	}
	var meta oauthMetadata
	data, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil || json.Unmarshal(data, &meta) != nil {
		return nil, errors.New("invalid OAuth metadata response")
	}
	return &meta, nil
}

type siteDiscovery struct {
	environment Environment
	metadata    *oauthMetadata
	expiresAt   time.Time
}

// PrepareDesktopLogin discovers the saved account's site without refreshing or
// replacing its credentials. A new installation starts with the default site.
func (s *Service) PrepareDesktopLogin(ctx context.Context) error {
	store, err := s.store()
	if err != nil {
		return err
	}
	record, _, err := store.Load()
	if err != nil {
		return err
	}
	env := EnvironmentForHubBaseURL(record.Account.BaseURL)
	if record.Account.OpenCSGBaseURL != "" {
		env = EnvironmentForOpenCSGBaseURL(record.Account.OpenCSGBaseURL)
	}
	meta, err := discoverOAuth(ctx, s.httpClient(), env)
	if err == nil && s.startupDiscovery != nil {
		s.startupDiscovery.Store(&siteDiscovery{env, meta, s.now().Add(time.Minute)})
	}
	return err
}

func (s *Service) loginMetadata(ctx context.Context, env Environment) (*oauthMetadata, error) {
	if s.startupDiscovery != nil {
		cached := s.startupDiscovery.Swap(nil)
		if cached != nil && cached.environment == env && s.now().Before(cached.expiresAt) {
			return cached.metadata, nil
		}
	}
	return discoverOAuth(ctx, s.httpClient(), env)
}

type browserLogin struct {
	claimed     bool
	state       string
	expiresAt   time.Time
	returnURL   string
	environment Environment
	oauth       *OAuthSession
	verifier    string
	redirectURI string
}

// Service is copied by the HTTP handler to supply account-change hooks.
// Share a single pending browser login per credential store across copies.
var browserLogins = struct {
	sync.Mutex
	pending map[string]*browserLogin
}{pending: make(map[string]*browserLogin)}

func (s *Service) finishBrowserLogin() {
	browserLogins.Lock()
	defer browserLogins.Unlock()
	if browserLogins.pending[s.Store.path] == s.callback {
		delete(browserLogins.pending, s.Store.path)
	}
}

func (s *Service) beginBrowserLogin(ctx context.Context, env Environment, callbackURL, returnURL string) (LoginResponse, error) {
	// Reserve the attempt before discovery. New logins and successful
	// account changes invalidate it even if metadata is still in flight.
	login := &browserLogin{environment: env, returnURL: returnURL}
	browserLogins.Lock()
	browserLogins.pending[s.Store.path] = login
	browserLogins.Unlock()

	meta, err := s.loginMetadata(ctx, env)
	browserLogins.Lock()
	defer browserLogins.Unlock()
	if browserLogins.pending[s.Store.path] != login {
		return LoginResponse{}, callbackValidationError("login was superseded")
	}
	if err != nil {
		delete(browserLogins.pending, s.Store.path)
		return LoginResponse{}, err
	}
	loginURL, err := s.browserLoginURL(login, meta, callbackURL)
	if err != nil {
		delete(browserLogins.pending, s.Store.path)
		return LoginResponse{}, err
	}
	login.expiresAt = s.now().Add(15 * time.Minute)
	return LoginResponse{LoginURL: loginURL}, nil
}

func (s *Service) browserLoginURL(login *browserLogin, meta *oauthMetadata, callbackURL string) (string, error) {
	if meta != nil {
		// Omit scope so StarHub applies the registered workspace defaults.
		return login.authorizationURL(meta, callbackURL)
	}
	if callbackURL == "" {
		return "", errors.New("SSO callback URL is required")
	}
	u, err := url.Parse(callbackURLWithAuthState(callbackURL, login.environment, login.returnURL, ""))
	if err != nil {
		return "", errors.New("invalid SSO callback URL")
	}
	login.state = u.Query().Get(callbackAuthStateParam)
	return s.buildLoginURL(u.String(), login.environment.OpenCSGBaseURL), nil
}

func (login *browserLogin) authorizationURL(meta *oauthMetadata, callbackURL string, scopes ...string) (string, error) {
	redirectURI, err := resolveOAuthRedirectURI(callbackURL)
	if err != nil {
		return "", err
	}
	login.redirectURI = redirectURI
	login.state = SandboxOAuthState(oauth2.GenerateVerifier())
	login.verifier = oauth2.GenerateVerifier()
	login.environment = EnvironmentForOpenCSGBaseURL(login.environment.OpenCSGBaseURL)
	login.oauth = &OAuthSession{
		ID: oauth2.GenerateVerifier(), ClientID: oauthClientID,
		Issuer: meta.Issuer, TokenEndpoint: meta.Token, RevocationEndpoint: meta.Revoke,
	}
	cfg := oauthConfig(login.oauth)
	cfg.Endpoint.AuthURL = meta.Authorize
	cfg.RedirectURL = login.redirectURI
	cfg.Scopes = scopes
	return cfg.AuthCodeURL(login.state, oauth2.S256ChallengeOption(login.verifier)), nil
}

func resolveOAuthRedirectURI(callbackURL string) (string, error) {
	if fixed, err := SandboxOAuthCallbackURL(); err != nil || fixed != "" {
		return fixed, err
	}
	u, err := url.Parse(callbackURL)
	if err != nil || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return "", errors.New("invalid OAuth callback URL")
	}
	if isLocalHostname(u.Hostname()) && u.Scheme == "http" {
		port := u.Port()
		u.Host = "127.0.0.1"
		if port != "" {
			u.Host = net.JoinHostPort(u.Host, port)
		}
	} else if u.Scheme != "https" {
		return "", errors.New("remote OAuth callback requires HTTPS")
	}
	// Keep the public server prefix when the callback goes through a reverse proxy.
	if prefix, ok := strings.CutSuffix(u.Path, SSOCallbackPath); ok {
		u.Path = prefix + OAuthCallbackPath
		u.RawPath = ""
	} else if !strings.HasSuffix(u.Path, OAuthCallbackPath) {
		return "", errors.New("invalid OAuth callback path")
	}
	return u.String(), nil
}

// IsOAuthCallback identifies success and failure responses before legacy SSO handling.
func IsOAuthCallback(values url.Values) bool {
	return values.Has("code") || values.Has("state") || values.Has("iss") || values.Has("error")
}

func (s *Service) takeBrowserLogin(values url.Values) (*browserLogin, error) {
	browserLogins.Lock()
	defer browserLogins.Unlock()
	login := browserLogins.pending[s.Store.path]
	if login == nil || login.state == "" {
		return nil, callbackValidationError("login is not ready")
	}
	if !s.now().Before(login.expiresAt) {
		delete(browserLogins.pending, s.Store.path)
		return nil, callbackValidationError("missing or expired login")
	}
	if login.claimed {
		return nil, callbackValidationError("login callback already used")
	}
	key := callbackAuthStateParam
	if login.oauth != nil {
		key = "state"
		if len(values["iss"]) != 1 || values.Get("iss") != login.oauth.Issuer ||
			values.Has("jwt") || values.Has("jwt_token") || values.Has(callbackAuthStateParam) {
			return nil, callbackValidationError("invalid OAuth callback")
		}
	} else if IsOAuthCallback(values) {
		return nil, callbackValidationError("unexpected OAuth callback")
	}
	if len(values[key]) != 1 || subtle.ConstantTimeCompare([]byte(login.state), []byte(values.Get(key))) != 1 {
		return nil, callbackValidationError("invalid login state")
	}
	// Consume before exchange. A second request with the same code would
	// cause StarHub to revoke the newly issued session.
	login.claimed = true
	return login, nil
}

func (s *Service) completeOAuth(ctx context.Context, login *browserLogin, values url.Values) error {
	if values.Has("error") || len(values["code"]) != 1 || strings.TrimSpace(values.Get("code")) == "" {
		return callbackValidationError("OAuth authorization declined or missing code")
	}
	store, err := s.store()
	if err != nil {
		return err
	}
	cfg := oauthConfig(login.oauth)
	cfg.RedirectURL = login.redirectURI
	token, err := cfg.Exchange(oauthContext(ctx, s.httpClient()), values.Get("code"), oauth2.VerifierOption(login.verifier))
	if err != nil {
		return oauthTokenError(err)
	}
	record := Record{OAuth: login.oauth}
	if err := record.setOAuthToken(token); err != nil {
		return err
	}
	env := login.environment
	profile, err := s.tokenUserProfile(ctx, env.CSGHubBaseURL, token.AccessToken)
	if err == nil {
		now := s.now().UTC()
		record.Account = Account{
			LoginMethod: LoginMethodOAuth, UserID: profile.Username, UserUUID: profile.UUID,
			Name: profile.Name, Avatar: profile.Avatar, LoggedInAt: now,
			OpenCSGBaseURL: env.OpenCSGBaseURL, BaseURL: env.CSGHubBaseURL,
		}
		record.LastRefresh = now
		err = s.saveAccount(ctx, store, record, &CSGHubProviderCredentials{AIGatewayBaseURL: env.AIGatewayBaseURL})
	}
	if err != nil {
		_ = revokeOAuthSession(context.WithoutCancel(ctx), s.httpClient(), record.OAuth)
	}
	return err
}
