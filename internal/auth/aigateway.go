package auth

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"golang.org/x/sync/singleflight"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

var gatewayKeys singleflight.Group
var ErrGatewayLoginRequired = errors.New("OpenCSG login expired; sign in again")

func (s Store) EnsureAIGatewayCredentials(ctx context.Context, client *http.Client) (baseURL, apiKey string, ok bool, err error) {
	return s.resolveAIGatewayCredentials(ctx, client, gatewayRefresh{})
}

// RefreshAIGatewayCredentials forces lookup even when credentials are cached.
func (s Store) RefreshAIGatewayCredentials(ctx context.Context, client *http.Client) (baseURL, apiKey string, ok bool, err error) {
	return s.resolveAIGatewayCredentials(ctx, client, gatewayRefresh{force: true})
}

type gatewayRefresh struct {
	force             bool
	baseURL, rejected string
}

// RetryAIGatewayKey returns a replacement only for the original gateway. A
// concurrent rotation may already have replaced the rejected credential.
func (s Store) RetryAIGatewayKey(ctx context.Context, client *http.Client, baseURL, rejected string) (string, error) {
	if baseURL == "" || rejected == "" || s.usesSandboxEgress() {
		return "", nil
	}
	_, key, ok, err := s.resolveAIGatewayCredentials(ctx, client, gatewayRefresh{baseURL: baseURL, rejected: rejected})
	if err != nil || !ok || key == rejected {
		return "", err
	}
	return key, nil
}

func gatewayBaseURL(record Record, cached CSGHubProviderCredentials) string {
	if record.Account.LoginMethod == LoginMethodOAuth {
		// Send a Hub bearer only to the gateway associated with the login
		// site. Legacy provider overrides may belong to another account.
		return EnvironmentForHubBaseURL(record.Account.BaseURL).AIGatewayBaseURL
	}
	return firstNonEmpty(cached.AIGatewayBaseURL, AIGatewayBaseURL(""))
}

func (s Store) resolveAIGatewayCredentials(ctx context.Context, client *http.Client, refresh gatewayRefresh) (string, string, bool, error) {
	if s.usesSandboxEgress() {
		return s.AIGatewayCredentials()
	}
	record, cached, err := s.gatewayLogin()
	if err != nil {
		return "", "", false, err
	}
	baseURL := gatewayBaseURL(record, cached)
	if refresh.baseURL != "" && refresh.baseURL != baseURL {
		return "", "", false, nil
	}
	if record.Account.LoginMethod == LoginMethodOAuth {
		return s.oauthGatewayCredentials(ctx, client, record, baseURL, refresh)
	}
	if refresh.rejected != "" && !isBuiltinAIGatewayAPIKey(refresh.rejected) {
		return "", "", false, nil
	}
	if !refresh.force && cached.AIGatewayBuiltinAPIKey != refresh.rejected && isBuiltinAIGatewayAPIKey(cached.AIGatewayBuiltinAPIKey) {
		return baseURL, cached.AIGatewayBuiltinAPIKey, true, nil
	}
	if strings.TrimSpace(record.Tokens.AccessToken) == "" {
		return baseURL, "", false, nil
	}
	if strings.TrimSpace(record.Account.BaseURL) == "" {
		return baseURL, "", false, fmt.Errorf("csghub base url is required to fetch aigateway api key")
	}
	if strings.TrimSpace(record.Account.UserID) == "" {
		return baseURL, "", false, fmt.Errorf("csghub user id is required to fetch aigateway api key")
	}
	if strings.TrimSpace(record.Account.UserUUID) == "" {
		return baseURL, "", false, fmt.Errorf("csghub user uuid is required to fetch aigateway api key")
	}

	if err := ctx.Err(); err != nil {
		return baseURL, "", false, err
	}
	identity, _ := json.Marshal([]string{s.path, s.csgHubProviderAuthPath, record.Account.BaseURL, record.Account.UserID, record.Account.UserUUID, record.Tokens.AccessToken, baseURL, cached.AIGatewayBuiltinAPIKey})
	key := sha256.Sum256(identity)
	// Fetch and conditionally persist once. Repeating the write for each
	// waiter would mistake the first save of an empty gateway URL for a login change.
	type gatewayResult struct {
		key   string
		saved bool
	}
	result := gatewayKeys.DoChan(string(key[:]), func() (any, error) {
		shared, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		apiKey, err := FetchBuiltinAPIKey(shared, client, record.Account.BaseURL, record.Tokens.AccessToken, record.Account.UserID, record.Account.UserUUID)
		if err != nil {
			return nil, err
		}
		saved, err := s.saveGatewayKeyForLogin(record, cached.AIGatewayBaseURL, CSGHubProviderCredentials{AIGatewayBaseURL: baseURL, AIGatewayBuiltinAPIKey: apiKey})
		return gatewayResult{key: apiKey, saved: saved}, err
	})
	select {
	case <-ctx.Done():
		return baseURL, "", false, ctx.Err()
	case r := <-result:
		if r.Err != nil {
			return baseURL, "", false, r.Err
		}
		resolved := r.Val.(gatewayResult)
		if !resolved.saved {
			return "", "", false, nil
		}
		return baseURL, resolved.key, baseURL != "" && resolved.key != "", nil
	}
}

func (s Store) oauthGatewayCredentials(ctx context.Context, client *http.Client, login Record, baseURL string, refresh gatewayRefresh) (string, string, bool, error) {
	rejected := refresh.rejected
	if refresh.force {
		rejected = login.Tokens.AccessToken
	}
	if rejected != "" && rejected != login.Tokens.AccessToken {
		// An old request must not be replayed with credentials from a new
		// login. The JWT fields are only a concurrency check on two tokens
		// obtained from the Hub, never a source of account identity.
		prior, _ := JWTClaims(rejected)
		active, _ := JWTClaims(login.Tokens.AccessToken)
		if sid := stringClaim(prior, "sid"); sid == "" || sid != stringClaim(active, "sid") || stringClaim(prior, "iss") != stringClaim(active, "iss") {
			return "", "", false, nil
		}
	}
	current, found, err := s.ValidRecord(ctx, client, rejected)
	if err != nil || !found || !login.SameLogin(current) {
		return "", "", false, err
	}
	return baseURL, current.Tokens.AccessToken, baseURL != "" && current.Tokens.AccessToken != "", nil
}

// FetchBuiltinAPIKey obtains the current AI Gateway key using a CSGHub credential.
func FetchBuiltinAPIKey(ctx context.Context, client *http.Client, baseURL, authToken, userID, namespaceUUID string) (string, error) {
	authToken = strings.TrimSpace(authToken)
	if authToken == "" {
		return "", fmt.Errorf("csghub auth token is required")
	}
	namespaceUUID = strings.TrimSpace(namespaceUUID)
	if namespaceUUID == "" {
		return "", fmt.Errorf("namespace uuid is required")
	}
	endpoint, err := joinAPIPath(baseURL, "/api/v1/namespaces/"+url.PathEscape(namespaceUUID)+"/apikeys/builtin")
	if err != nil {
		return "", err
	}
	if userID = strings.TrimSpace(userID); userID != "" {
		q := endpoint.Query()
		q.Set("current_user", userID)
		endpoint.RawQuery = q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+authToken)

	var resp struct {
		Msg  string `json:"msg"`
		Data struct {
			Token string `json:"token"`
		} `json:"data"`
	}
	if err := doJSONWithClient(client, req, &resp); err != nil {
		var status *responseError
		if errors.As(err, &status) && status.status == http.StatusUnauthorized {
			return "", ErrGatewayLoginRequired
		}
		return "", fmt.Errorf("get csghub ai gateway builtin api key: %w", err)
	}
	token := strings.TrimSpace(resp.Data.Token)
	if token == "" || strings.Contains(token, "********") {
		return "", fmt.Errorf("get csghub ai gateway builtin api key: token not found")
	}
	return token, nil
}

func isBuiltinAIGatewayAPIKey(apiKey string) bool {
	return strings.HasPrefix(strings.TrimSpace(apiKey), "gk_")
}

type responseError struct {
	status  int
	message string
}

func (e *responseError) Error() string { return fmt.Sprintf("http %d: %s", e.status, e.message) }

func doJSONWithClient(client *http.Client, req *http.Request, out any) error {
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		msg := strings.TrimSpace(string(body))
		if msg == "" {
			msg = resp.Status
		}
		return &responseError{resp.StatusCode, msg}
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	return nil
}
