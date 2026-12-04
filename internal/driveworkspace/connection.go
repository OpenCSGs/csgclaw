package driveworkspace

import (
	"context"
	"errors"
	"net"
	"net/url"
	"strings"
)

type Connection struct {
	Address string `json:"address"`
	User    string `json:"user_id"`
	KeyRef  string `json:"key_ref,omitempty"`
}

var (
	ErrLoginRequired    = errors.New("drive_login_required")
	ErrLoginSite        = errors.New("drive_login_site_mismatch")
	ErrAccountChanged   = errors.New("drive_account_changed")
	ErrUnexpectedBucket = errors.New("drive_directory_denied")
	ErrInvalidAddress   = errors.New("drive_invalid_address")
)

func (c Selection) authorize(ctx context.Context) error {
	session, err := currentSession(ctx)
	if err != nil {
		return err
	}
	if c.User != session.UserID {
		return ErrAccountChanged
	}
	if c.KeyRef != "" {
		key, err := c.boundKey(session)
		if err != nil {
			return err
		}
		if c.Bucket != workspaceBucket(session.BaseURL, key) {
			return ErrUnexpectedBucket
		}
	}
	return nil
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
