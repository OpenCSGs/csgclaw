package auth

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

func (s Store) EnsureAIGatewayCredentials(ctx context.Context, client *http.Client) (baseURL, apiKey string, ok bool, err error) {
	return s.resolveAIGatewayCredentials(ctx, client, false)
}

// RefreshAIGatewayCredentials fetches the current built-in API key from
// OpenCSG even when a previously cached key is available.
func (s Store) RefreshAIGatewayCredentials(ctx context.Context, client *http.Client) (baseURL, apiKey string, ok bool, err error) {
	return s.resolveAIGatewayCredentials(ctx, client, true)
}

func (s Store) resolveAIGatewayCredentials(ctx context.Context, client *http.Client, refresh bool) (string, string, bool, error) {
	if s.usesSandboxEgress() {
		return s.AIGatewayCredentials()
	}
	record, cached, err := s.gatewayLogin()
	if err != nil {
		return "", "", false, err
	}
	baseURL := firstNonEmpty(cached.AIGatewayBaseURL, AIGatewayBaseURL(""))
	if !refresh && isBuiltinAIGatewayAPIKey(cached.AIGatewayBuiltinAPIKey) {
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

	apiKey, err := FetchBuiltinAPIKey(ctx, client, record.Account.BaseURL, record.Tokens.AccessToken, record.Account.UserID, record.Account.UserUUID)
	if err != nil {
		return baseURL, "", false, err
	}
	saved, err := s.saveGatewayKeyForLogin(record, cached.AIGatewayBaseURL, CSGHubProviderCredentials{
		AIGatewayBaseURL:       baseURL,
		AIGatewayBuiltinAPIKey: apiKey,
	})
	if err != nil || !saved {
		return "", "", false, err
	}
	return baseURL, apiKey, baseURL != "" && apiKey != "", nil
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
		return "", fmt.Errorf("get csghub ai gateway builtin api key: %w", err)
	}
	token := strings.TrimSpace(resp.Data.Token)
	if token == "" {
		return "", fmt.Errorf("get csghub ai gateway builtin api key: token not found")
	}
	return token, nil
}

func isBuiltinAIGatewayAPIKey(apiKey string) bool {
	return strings.HasPrefix(strings.TrimSpace(apiKey), "gk_")
}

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
		return fmt.Errorf("http %d: %s", resp.StatusCode, msg)
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	return nil
}
