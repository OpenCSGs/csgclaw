package auth

import (
	"context"
	"crypto/subtle"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/oauth2"
)

// ExternalOAuthLogin is an independent browser grant. It never changes the
// workspace login or its stored credentials.
type ExternalOAuthLogin struct {
	login *browserLogin
}

// BeginExternalOAuth starts a public PKCE grant for a connector on OpenCSG.
func (s *Service) BeginExternalOAuth(ctx context.Context, callbackURL string) (*ExternalOAuthLogin, string, error) {
	env := DefaultEnvironment()
	meta, err := discoverOAuth(ctx, s.httpClient(), env)
	if err != nil {
		return nil, "", err
	}
	if meta == nil {
		return nil, "", errors.New("OpenCSG OAuth is unavailable")
	}
	login := &browserLogin{environment: env}
	loginURL, err := login.authorizationURL(meta, callbackURL, "user:read")
	if err != nil {
		return nil, "", err
	}
	login.expiresAt = s.now().Add(15 * time.Minute)
	return &ExternalOAuthLogin{login: login}, loginURL, nil
}

func (l *ExternalOAuthLogin) State() string {
	if l == nil || l.login == nil {
		return ""
	}
	return l.login.state
}

// ExternalOAuthCredential contains a short-lived credential for a connector.
// Close it after the connector has exchanged it for its own credential.
type ExternalOAuthCredential struct {
	AccessToken string
	Username    string
	session     *OAuthSession
	client      *http.Client
}

func (c *ExternalOAuthCredential) Close(ctx context.Context) error {
	return revokeOAuthSession(ctx, c.client, c.session)
}

// CompleteExternalOAuth verifies the callback and the account without saving
// a workspace session. The caller must consume the pending login once.
func (s *Service) CompleteExternalOAuth(ctx context.Context, pending *ExternalOAuthLogin, values url.Values) (*ExternalOAuthCredential, error) {
	if pending == nil || pending.login == nil {
		return nil, callbackValidationError("missing login")
	}
	login := pending.login
	if !s.now().Before(login.expiresAt) || len(values["state"]) != 1 ||
		subtle.ConstantTimeCompare([]byte(login.state), []byte(values.Get("state"))) != 1 ||
		len(values["iss"]) != 1 || values.Get("iss") != login.oauth.Issuer ||
		values.Has("jwt") || values.Has("jwt_token") || values.Has(callbackAuthStateParam) ||
		values.Has("error") || len(values["code"]) != 1 || strings.TrimSpace(values.Get("code")) == "" {
		return nil, callbackValidationError("invalid OAuth callback")
	}
	cfg := oauthConfig(login.oauth)
	cfg.RedirectURL = login.redirectURI
	token, err := cfg.Exchange(oauthContext(ctx, s.httpClient()), values.Get("code"), oauth2.VerifierOption(login.verifier))
	if err != nil {
		return nil, oauthTokenError(err)
	}
	if err := (&Record{OAuth: login.oauth}).setOAuthToken(token); err != nil {
		return nil, err
	}
	profile, err := s.tokenUserProfile(ctx, login.environment.CSGHubBaseURL, token.AccessToken)
	if err != nil {
		_ = revokeOAuthSession(context.WithoutCancel(ctx), s.httpClient(), login.oauth)
		return nil, err
	}
	return &ExternalOAuthCredential{AccessToken: token.AccessToken, Username: profile.Username, session: login.oauth, client: s.httpClient()}, nil
}
