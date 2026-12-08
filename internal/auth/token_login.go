package auth

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"unicode"
)

const LoginMethodToken = "token"

type TokenLoginOptions struct {
	Environment
	Username string
	UserUUID string
}

// LoginWithToken validates an existing access token without an OAuth callback.
// Use a private client copy to prevent redirects from forwarding the bearer token.
func (s Service) LoginWithToken(ctx context.Context, token string, opts TokenLoginOptions) error {
	token = strings.TrimSpace(token)
	if token == "" || strings.IndexFunc(token, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return fmt.Errorf("expected one non-empty access token")
	}
	if accessTokenExpiredAt(token, s.now()) {
		return fmt.Errorf("access token has expired")
	}
	username, uuid := strings.TrimSpace(opts.Username), strings.TrimSpace(opts.UserUUID)
	if username == "" || username == "." || username == ".." || strings.ContainsAny(username, "/\\") || uuid == "" {
		return fmt.Errorf("a valid username and user UUID are required")
	}
	site, err := tokenLoginURL(opts.OpenCSGBaseURL, "site URL")
	if err != nil {
		return err
	}
	hub, err := tokenLoginURL(opts.CSGHubBaseURL, "hub URL")
	if err != nil {
		return err
	}
	gateway, err := tokenLoginURL(opts.AIGatewayBaseURL, "gateway URL")
	if err != nil {
		return err
	}
	client := *s.httpClient()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	s.HTTPClient = &client
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, hub+"/hf/api/whoami-v2", nil)
	if err != nil {
		return fmt.Errorf("invalid hub URL")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	var identity struct {
		Name string `json:"name"`
	}
	// Never expose response bodies from authentication requests in CLI logs.
	if err := s.doJSON(req, &identity); err != nil {
		return fmt.Errorf("could not verify access token with the Hub")
	}
	if identity.Name != username {
		return fmt.Errorf("access token does not belong to the supplied username")
	}
	profile, err := s.fetchUserProfile(ctx, hub, username, token)
	if err != nil {
		return fmt.Errorf("could not verify Hub user profile")
	}
	if profile.Username != username || profile.UUID != uuid {
		return fmt.Errorf("Hub profile does not match the supplied username and user UUID")
	}
	store, err := s.store()
	if err != nil {
		return err
	}
	now := s.now().UTC()
	return store.save(Record{
		Tokens: Tokens{AccessToken: token},
		Account: Account{
			LoginMethod: LoginMethodToken, UserID: username, UserUUID: uuid,
			Name: profile.Name, Avatar: profile.Avatar, LoggedInAt: now,
			OpenCSGBaseURL: site, BaseURL: hub,
		},
		LastRefresh: now,
	}, &CSGHubProviderCredentials{AIGatewayBaseURL: normalizeAIGatewayBaseURL(gateway)})
}

func tokenLoginURL(raw, name string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.User != nil || u.Hostname() == "" || u.ForceQuery || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("%s must be an absolute HTTP(S) URL without credentials, query or fragment", name)
	}
	return normalizeAuthBaseURL(raw, name)
}
