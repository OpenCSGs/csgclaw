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

// resolveTokenLoginEnvironment uses the same site mappings as interactive login.
// An empty environment means there is no identifiable Hub.
func resolveTokenLoginEnvironment(endpoints Environment) (Environment, error) {
	site, err := tokenLoginURL(endpoints.OpenCSGBaseURL, "site URL")
	if err != nil {
		return Environment{}, err
	}
	hub, err := tokenLoginURL(endpoints.CSGHubBaseURL, "hub URL")
	if err != nil {
		return Environment{}, err
	}
	gateway, err := tokenLoginURL(endpoints.AIGatewayBaseURL, "gateway URL")
	if err != nil {
		return Environment{}, err
	}
	gateway = normalizeAIGatewayBaseURL(gateway)
	if site == "" {
		// The Hub API may be internal even when the gateway identifies a public site.
		switch gateway {
		case DefaultAIGatewayBaseURL:
			site = DefaultOpenCSGBaseURL
		case StageAIGatewayBaseURL:
			site = StageOpenCSGBaseURL
		default:
			site = hub
			if site == "" && strings.HasSuffix(gateway, customAIGatewayPathName+"/v1") {
				site = authBaseURLFromAIGatewayBaseURL(gateway)
			}
		}
	}
	if site == "" {
		return Environment{}, nil
	}
	env := EnvironmentForHubBaseURL(site)
	env.CSGHubBaseURL = firstNonEmpty(hub, env.CSGHubBaseURL)
	env.AIGatewayBaseURL = firstNonEmpty(gateway, env.AIGatewayBaseURL)
	return env, nil
}

// EnsureTokenLogin preserves an existing login. It returns the account only when
// the supplied token and Hub own the session, so startup can refresh its models.
func (s Service) EnsureTokenLogin(ctx context.Context, token string, endpoints Environment) (Status, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return Status{}, nil
	}
	env, err := resolveTokenLoginEnvironment(endpoints)
	if err != nil || env.CSGHubBaseURL == "" {
		return Status{}, err
	}
	store, err := s.store()
	if err != nil {
		return Status{}, err
	}
	record, _, err := store.Load()
	if err != nil {
		return Status{}, err
	}
	if status := record.Status(); status.Authenticated {
		if status.LoginMethod == LoginMethodToken && status.BaseURL == env.CSGHubBaseURL && record.Tokens.AccessToken == token {
			return status, nil
		}
		return Status{}, nil
	}
	profile, err := s.tokenUserProfile(ctx, env.CSGHubBaseURL, token)
	if err != nil {
		return Status{}, err
	}
	now := s.now().UTC()
	record = Record{
		Tokens: Tokens{AccessToken: token},
		Account: Account{
			LoginMethod: LoginMethodToken, UserID: profile.Username, UserUUID: profile.UUID,
			Name: profile.Name, Avatar: profile.Avatar, LoggedInAt: now,
			OpenCSGBaseURL: env.OpenCSGBaseURL, BaseURL: env.CSGHubBaseURL,
		},
		LastRefresh: now,
	}
	if err := s.saveAccount(ctx, store, record, &CSGHubProviderCredentials{AIGatewayBaseURL: env.AIGatewayBaseURL}); err != nil {
		return Status{}, err
	}
	return record.Status(), nil
}

// AccountTokenMatches checks a caller's Hub identity without changing the saved login.
func (s Service) AccountTokenMatches(ctx context.Context, account Account, token string) bool {
	profile, err := s.tokenUserProfile(ctx, account.BaseURL, token)
	return err == nil && profile.UUID == account.UserUUID
}

func (s Service) tokenUserProfile(ctx context.Context, hub, token string) (userProfile, error) {
	if strings.IndexFunc(token, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return userProfile{}, fmt.Errorf("expected one access token")
	}
	if accessTokenExpiredAt(token, s.now()) {
		return userProfile{}, fmt.Errorf("access token has expired")
	}
	client := *s.httpClient()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	s.HTTPClient = &client
	// Share the client timeout across both identity requests.
	if client.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, client.Timeout)
		defer cancel()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, hub+"/hf/api/whoami-v2", nil)
	if err != nil {
		return userProfile{}, fmt.Errorf("invalid hub URL")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	var identity struct {
		Name string `json:"name"`
	}
	// Never expose response bodies from authentication requests in CLI logs.
	if err := s.doJSON(req, &identity); err != nil {
		return userProfile{}, fmt.Errorf("could not verify access token with the Hub")
	}
	username := strings.TrimSpace(identity.Name)
	if username == "" || username == "." || username == ".." || strings.ContainsAny(username, "/\\") {
		return userProfile{}, fmt.Errorf("Hub returned an invalid username for the access token")
	}
	profile, err := s.fetchUserProfile(ctx, hub, username, token)
	if err != nil {
		return userProfile{}, fmt.Errorf("could not verify Hub user profile")
	}
	if profile.Username != username || profile.UUID == "" {
		return userProfile{}, fmt.Errorf("Hub profile is missing the verified account identity")
	}
	return profile, nil
}

func tokenLoginURL(raw, name string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Hostname() == "" || u.ForceQuery || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("%s must be an absolute HTTP(S) URL without credentials, query or fragment", name)
	}
	return normalizeAuthBaseURL(raw, name)
}
