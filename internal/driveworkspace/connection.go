package driveworkspace

import (
	"errors"
	"net"
	"net/url"
	"strings"

	"csgclaw/internal/auth"
)

type Connection struct {
	Address   string `json:"address"`
	User      string `json:"user_id"`
	Workspace string `json:"workspace_name,omitempty"`
	identity  loginIdentity
}

var (
	ErrLoginRequired    = errors.New("drive_login_required")
	ErrLoginSite        = errors.New("drive_login_site_mismatch")
	ErrAccountChanged   = errors.New("drive_account_changed")
	ErrUnexpectedBucket = errors.New("drive_directory_denied")
	ErrWorkspaceName    = errors.New("drive_workspace_name_required")
	ErrUntrustedIAM     = errors.New("drive_untrusted_iam")
	ErrDriveDenied      = errors.New("drive_access_denied")
	ErrInvalidAddress   = errors.New("drive_invalid_address")
)

type loginIdentity struct{ site, userUUID string }

func (c Connection) session() (auth.Record, error) {
	r, err := currentSession()
	if err != nil {
		return auth.Record{}, err
	}
	if c.User != r.Account.UserID {
		return auth.Record{}, ErrAccountChanged
	}
	return r, nil
}

func (c Connection) workspaceName() string {
	if c.Workspace != "" {
		return c.Workspace
	}
	// Older profiles used the signed-in username as their Drive workspace.
	return c.User
}

func endpointURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.ForceQuery || strings.Contains(raw, "#") || u.RawPath != "" || strings.Contains(u.Path, "\\") {
		return nil, ErrInvalidAddress
	}
	for _, part := range strings.Split(u.Path, "/") {
		if part == "." || part == ".." {
			return nil, ErrInvalidAddress
		}
	}
	u.Path = strings.TrimRight(u.Path, "/")
	return u, nil
}

func iamAddress(raw string) (string, error) {
	u, err := endpointURL(raw)
	if err != nil {
		return "", err
	}
	u.Path = strings.TrimSuffix(strings.TrimSuffix(u.Path, "/opencsg/v1/getinfo"), "/opencsg/v1")
	return u.String(), nil
}

func DefaultAddress() (string, error) {
	return iamAddress(setting("CSGCLAW_DRIVE_IAM_URL", defaultIAM))
}

func driveBearer(address, workspace string, session auth.Record) (string, error) {
	// The existing ECS listener serves the signed-in user's personal bucket over HTTP.
	// Named workspaces use the authenticated IAM endpoint.
	if address == defaultIAM && workspace == session.Account.UserID {
		configured, err := DefaultAddress()
		if err != nil {
			return "", err
		}
		if configured == address {
			return "", nil
		}
	}
	if err := trustedIAM(address); err != nil {
		return "", err
	}
	return session.Tokens.AccessToken, nil
}

// Only deployment-configured IAM endpoints may receive the user's OpenCSG token.
func trustedIAM(address string) error {
	if !strings.HasPrefix(address, "https://") {
		return ErrUntrustedIAM
	}
	primary, err := DefaultAddress()
	if err != nil {
		return err
	}
	if address == primary {
		return nil
	}
	for _, raw := range strings.Split(setting("CSGCLAW_DRIVE_TRUSTED_IAM_URLS", ""), ",") {
		if allowed, err := iamAddress(raw); err == nil && address == allowed {
			return nil
		}
	}
	return ErrUntrustedIAM
}

// The configured deployment may put IAM and S3 on separate hosts. For a
// different Drive host, keep the S3 listener port and use the selected host.
func s3Address(iam string) (string, error) {
	defaultAddress, err := DefaultAddress()
	if err != nil {
		return "", err
	}
	s3, err := endpointURL(setting("CSGCLAW_DRIVE_S3_URL", defaultS3))
	if err != nil {
		return "", err
	}
	if iam == defaultAddress {
		return s3.String(), nil
	}
	source, err := endpointURL(iam)
	if err != nil {
		return "", err
	}
	host := source.Hostname()
	if port := s3.Port(); port != "" {
		host = net.JoinHostPort(host, port)
	} else if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	s3.Scheme, s3.Host = source.Scheme, host
	return s3.String(), nil
}
