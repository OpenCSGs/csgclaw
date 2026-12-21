package auth

import (
	"fmt"
	"os"
	"strings"
)

// UsesSandboxEgress identifies the platform's outbound credential replacement.
// Older CSGHub sandboxes supply a user access token and retain token login.
func UsesSandboxEgress() bool {
	return os.Getenv("OPENCSG_SANDBOX_TYPE") == "csgclaw" &&
		strings.TrimSpace(os.Getenv("CSGHUB_USER_TOKEN")) == "csghub-egress-injected"
}

// Only the default account is supplied by the sandbox. Explicit stores still
// describe their own files, including during migrations.
func (s Store) usesSandboxEgress() bool {
	if !UsesSandboxEgress() {
		return false
	}
	if s.path == "" {
		return true
	}
	path, err := DefaultPath()
	return err == nil && s.path == path
}

func sandboxAccount() (Record, bool, error) {
	hub, err := tokenLoginURL(os.Getenv("CSGHUB_API_BASE_URL"), "sandbox Hub URL")
	if err != nil {
		return Record{}, false, err
	}
	site, err := tokenLoginURL(os.Getenv("CSGHUB_BASE_URL"), "sandbox site URL")
	if err != nil {
		return Record{}, false, err
	}
	name := strings.TrimSpace(os.Getenv("CSGHUB_USER_NAME"))
	uuid := strings.TrimSpace(os.Getenv("CSGHUB_USER_UUID"))
	if hub == "" || name == "" || uuid == "" {
		return Record{}, false, fmt.Errorf("missing sandbox Hub URL or user identity")
	}
	return Record{
		Tokens: Tokens{AccessToken: strings.TrimSpace(os.Getenv("CSGHUB_USER_TOKEN"))},
		Account: Account{
			LoginMethod: LoginMethodToken, UserID: name, UserUUID: uuid,
			BaseURL: hub, OpenCSGBaseURL: firstNonEmpty(site, hub),
		},
	}, true, nil
}

// The outbound proxy replaces this bearer value at the configured gateway.
func sandboxGateway() (string, string, error) {
	baseURL, err := tokenLoginURL(os.Getenv("CSGCLAW_LLM_BASE_URL"), "sandbox gateway URL")
	if err != nil {
		return "", "", err
	}
	key := strings.TrimSpace(os.Getenv("CSGCLAW_LLM_API_KEY"))
	if baseURL == "" || key == "" {
		return "", "", fmt.Errorf("sandbox requires CSGCLAW_LLM_BASE_URL and CSGCLAW_LLM_API_KEY")
	}
	return baseURL, key, nil
}
