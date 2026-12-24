package auth

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/sync/singleflight"
)

const LoginMethodOAuth = "oauth"

// ID identifies a local authorization grant and survives token rotation.
type OAuthSession struct {
	ID                 string    `json:"id"`
	Issuer             string    `json:"issuer"`
	ClientID           string    `json:"client_id"`
	TokenEndpoint      string    `json:"token_endpoint"`
	RevocationEndpoint string    `json:"revocation_endpoint"`
	RefreshToken       string    `json:"refresh_token"`
	ExpiresAt          time.Time `json:"expires_at"`
}

// CanRefreshOAuth checks the stored grant without starting a token exchange.
func (r Record) CanRefreshOAuth() bool {
	return r.Account.LoginMethod == LoginMethodOAuth && r.OAuth.validFor(r.Account)
}

func (s *OAuthSession) validFor(account Account) bool {
	if s == nil || s.ID == "" || s.ClientID == "" || !validOAuthToken(s.RefreshToken) {
		return false
	}
	env := EnvironmentForHubBaseURL(account.BaseURL)
	return env.CSGHubBaseURL == account.BaseURL && (account.OpenCSGBaseURL == "" || env.OpenCSGBaseURL == account.OpenCSGBaseURL) &&
		s.Issuer == env.OpenCSGBaseURL &&
		validOAuthEndpoint(s.Issuer, s.TokenEndpoint) && validOAuthEndpoint(s.Issuer, s.RevocationEndpoint)
}

func validOAuthEndpoint(issuer, endpoint string) bool {
	base, err := url.Parse(issuer)
	if err != nil || base.Hostname() == "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" ||
		(base.Scheme != "https" && !(base.Scheme == "http" && isLocalHostname(base.Hostname()))) {
		return false
	}
	u, err := url.Parse(endpoint)
	return err == nil && u.Scheme == base.Scheme && u.Host == base.Host && u.Path != "" &&
		u.User == nil && u.RawQuery == "" && u.Fragment == ""
}

func oauthConfig(session *OAuthSession) oauth2.Config {
	return oauth2.Config{
		ClientID: session.ClientID,
		Endpoint: oauth2.Endpoint{TokenURL: session.TokenEndpoint, AuthStyle: oauth2.AuthStyleInParams},
	}
}

func oauthHTTPClient(client *http.Client) *http.Client {
	c := http.Client{}
	if client != nil {
		c = *client
	}
	if c.Timeout <= 0 || c.Timeout > 20*time.Second {
		c.Timeout = 20 * time.Second
	}
	c.Jar = nil
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &c
}

func oauthContext(ctx context.Context, client *http.Client) context.Context {
	return context.WithValue(ctx, oauth2.HTTPClient, oauthHTTPClient(client))
}

var errOAuthExpired = errors.New("OAuth session expired. Sign in again")

// RetrieveError and transport errors may contain credentials or response bodies.
func oauthTokenError(err error) error {
	var failure *oauth2.RetrieveError
	if errors.As(err, &failure) {
		switch failure.ErrorCode {
		case "invalid_grant":
			return errOAuthExpired
		case "invalid_client":
			return errors.New("OAuth client is unavailable for this site")
		}
		if failure.Response != nil {
			return fmt.Errorf("OAuth token request failed (HTTP %d)", failure.Response.StatusCode)
		}
	}
	if errors.Is(err, context.Canceled) {
		return context.Canceled
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return context.DeadlineExceeded
	}
	return errors.New("could not obtain OAuth token")
}

func validOAuthToken(value string) bool {
	return value != "" && len(value) <= 8192 && !strings.ContainsAny(value, " \r\n\t")
}

func (r *Record) setOAuthToken(token *oauth2.Token) error {
	if token == nil || r.OAuth == nil || !strings.EqualFold(token.TokenType, "Bearer") ||
		!validOAuthToken(token.AccessToken) || !validOAuthToken(token.RefreshToken) ||
		token.RefreshToken == r.OAuth.RefreshToken || !token.Expiry.After(time.Now()) {
		return errors.New("invalid OAuth token response")
	}
	r.Tokens.AccessToken = token.AccessToken
	r.OAuth.RefreshToken = token.RefreshToken
	r.OAuth.ExpiresAt = token.Expiry.UTC()
	return nil
}

func revokeOAuthSession(ctx context.Context, client *http.Client, session *OAuthSession) error {
	if session == nil || !validOAuthEndpoint(session.Issuer, session.RevocationEndpoint) {
		return errors.New("invalid OAuth revocation endpoint")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	form := url.Values{"client_id": {session.ClientID}, "token": {session.RefreshToken}, "token_type_hint": {"refresh_token"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, session.RevocationEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return errors.New("invalid OAuth revocation request")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := oauthHTTPClient(client).Do(req)
	if err != nil {
		return errors.New("could not reach OAuth revocation endpoint")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("OAuth revocation failed (HTTP %d)", resp.StatusCode)
	}
	return nil
}

// Revoke after the new account is committed. A failed account-change hook must
// leave the original grant usable. Local sign-out must also work offline.
func retireOAuthSession(ctx context.Context, client *http.Client, previous Record) {
	if previous.OAuth.validFor(previous.Account) {
		if err := revokeOAuthSession(ctx, client, previous.OAuth); err != nil {
			slog.Warn("could not revoke previous OpenCSG OAuth session", "error", err)
		}
	}
}

type sessionExpiryKey struct{}

// WithSessionExpiry lets the application coordinate invalidation with the
// same account consumers used by interactive logout, including on a model 401.
func WithSessionExpiry(ctx context.Context, change AccountChange) context.Context {
	return context.WithValue(ctx, sessionExpiryKey{}, change)
}

func (s Store) expireOAuth(ctx context.Context, current Record) error {
	// Do not run account hooks for a login replaced during the network call.
	active, found, err := s.Load()
	if err != nil || !found || !active.SameLogin(current) || active.Tokens != current.Tokens {
		return err
	}
	commit := func() error {
		_, err := s.replaceLogin(ctx, &current, nil, nil)
		return err
	}
	if change, _ := ctx.Value(sessionExpiryKey{}).(AccountChange); change != nil {
		err = change(ctx, Account{}, commit)
	} else {
		err = commit()
	}
	if errors.Is(err, errLoginChanged) {
		return nil
	}
	return err
}

var oauthRefreshes singleflight.Group

// ValidRecord resolves a credential for outbound requests. Passing a rejected
// access token forces renewal only if no other caller already replaced it.
func (s Store) ValidRecord(ctx context.Context, client *http.Client, rejected string) (Record, bool, error) {
	initial, ok, err := s.Load()
	if err != nil || !ok || initial.Account.LoginMethod != LoginMethodOAuth {
		return initial, ok, err
	}
	if !initial.OAuth.validFor(initial.Account) {
		return Record{}, false, errors.New("invalid stored OAuth session")
	}
	if initial.Tokens.AccessToken != rejected && time.Until(initial.OAuth.ExpiresAt) > time.Minute && initial.Status().Authenticated {
		return initial, true, nil
	}

	if err := ctx.Err(); err != nil {
		return Record{}, false, err
	}
	path, err := s.Path()
	if err != nil {
		return Record{}, false, err
	}
	// The file lock serializes rotations across processes, but a failed refresh
	// leaves the tokens unchanged. Share that attempt among concurrent callers.
	identity, _ := json.Marshal([]string{
		path, initial.OAuth.ID, initial.OAuth.Issuer, initial.OAuth.ClientID,
		initial.Account.UserUUID, initial.Tokens.AccessToken, initial.OAuth.RefreshToken,
	})
	key := sha256.Sum256(identity)
	done := oauthRefreshes.DoChan(string(key[:]), func() (any, error) {
		// Each caller may stop waiting. The rotation must still save its response.
		shared := context.WithoutCancel(ctx)
		wait, stop := context.WithTimeout(shared, 15*time.Second)
		lock, err := s.lockAuth(wait, ".refresh.lock")
		stop()
		if err != nil {
			return nil, err
		}
		defer lock.Close()
		rotation, cancel := context.WithTimeout(shared, 15*time.Second)
		defer cancel()
		record, found, err := s.refreshOAuth(rotation, client, initial)
		if !found {
			return nil, err
		}
		return record, err
	})
	select {
	case <-ctx.Done():
		return Record{}, false, ctx.Err()
	case res := <-done:
		record, found := res.Val.(Record)
		if res.Shared && record.OAuth != nil {
			session := *record.OAuth
			record.OAuth = &session
		}
		return record, found, res.Err
	}
}

// StarHub accepts a retry of a lost response for ten seconds. Keep both
// attempts inside a single, shorter deadline and never retry a protocol error.
func rotateOAuthToken(ctx context.Context, client *http.Client, session *OAuthSession) (*oauth2.Token, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	c := oauthHTTPClient(client)
	c.Timeout = min(c.Timeout, 4*time.Second)
	cfg := oauthConfig(session)
	source := cfg.TokenSource(oauthContext(ctx, c), &oauth2.Token{RefreshToken: session.RefreshToken})
	token, err := source.Token()
	var response *oauth2.RetrieveError
	if err != nil && ctx.Err() == nil && !errors.As(err, &response) {
		return source.Token()
	}
	return token, err
}

func (s Store) refreshOAuth(ctx context.Context, client *http.Client, initial Record) (Record, bool, error) {
	current, ok, err := s.Load()
	if err != nil || !ok || !initial.SameLogin(current) || !current.OAuth.validFor(current.Account) {
		return Record{}, false, err
	}
	if current.Tokens != initial.Tokens || current.OAuth.RefreshToken != initial.OAuth.RefreshToken {
		return current, true, nil
	}
	token, err := rotateOAuthToken(ctx, client, current.OAuth)
	if err != nil {
		err = oauthTokenError(err)
		if errors.Is(err, errOAuthExpired) {
			err = s.expireOAuth(ctx, current)
		}
		return Record{}, false, err
	}
	next, session := current, *current.OAuth
	next.OAuth = &session
	if err := next.setOAuthToken(token); err != nil {
		return Record{}, false, err
	}
	next.LastRefresh = time.Now().UTC()
	// A cancellation after successful rotation must not lose the new token.
	if _, err = s.replaceLogin(ctx, &current, &next, nil); err != nil {
		retireOAuthSession(ctx, client, next)
		if errors.Is(err, errLoginChanged) {
			return Record{}, false, nil
		}
		return Record{}, false, fmt.Errorf("save rotated OAuth session: %w", err)
	}
	return next, true, nil
}
