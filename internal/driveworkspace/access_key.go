package driveworkspace

import (
	"context"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"csgclaw/internal/auth"
	"csgclaw/internal/config"
)

var (
	ErrAccessKey  = errors.New("drive_invalid_access_key")
	ErrIssuer     = errors.New("drive_key_verification_unavailable")
	ErrKeyMissing = errors.New("drive_key_not_configured")
	personalKey   = regexp.MustCompile("^[0-9a-f]{32}$")
	validKeyRef   = regexp.MustCompile("^[0-9a-f]{64}$")
)

// StarHub personal access tokens are issued as UUIDs without separators.
// Only the trusted login site receives the token, including when IAM is customized.
func verifyAccessKey(ctx context.Context, site, key string) error {
	if !personalKey.MatchString(key) {
		return ErrAccessKey
	}
	u, err := endpointURL(site)
	if err != nil || u.Scheme != "https" {
		return ErrIssuer
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, site+"/hf/api/whoami-v2", nil)
	if err != nil {
		return ErrIssuer
	}
	req.Header.Set("Authorization", "Bearer "+key)
	res, err := issuerClient.Do(req)
	if err != nil {
		return ErrIssuer
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden {
		return ErrAccessKey
	}
	var identity struct {
		Name string
		Auth struct{ Type string }
	}
	if res.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&identity) != nil || identity.Name == "" || identity.Auth.Type != "Bearer" {
		return ErrIssuer
	}
	return nil
}

var issuerClient = &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// A workspace belongs to the issued key across hosts and Worker accounts.
// The local reference is scoped separately to the login and selected IAM endpoint.
func workspaceBucket(site, key string) string {
	sum := sha256.Sum256([]byte("csgclaw-drive-workspace-v1\x00" + site + "\x00" + key))
	return "wk-" + strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(sum[:]))
}

func keyRef(s auth.Status, address, key string) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{"csgclaw-drive-binding-v1", s.BaseURL, s.UserUUID, s.UserID, address, key}, "\x00")))
	return hex.EncodeToString(sum[:])
}

func keyFile(ref string) (string, error) {
	if !validKeyRef.MatchString(ref) {
		return "", ErrKeyMissing
	}
	root, err := config.DefaultDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "auth", "drive", ref), nil
}

func (c Connection) boundKey(s auth.Status) (string, error) {
	name, err := keyFile(c.KeyRef)
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(name)
	if err != nil || keyRef(s, c.Address, string(data)) != c.KeyRef {
		return "", ErrKeyMissing
	}
	return string(data), nil
}

func saveKey(ref, key string) error {
	name, err := keyFile(ref)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(name), 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(name), ".key-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = io.WriteString(tmp, key)
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(tmp.Name(), name)
}

func Connect(ctx context.Context, address, key string) (Listing, error) {
	s, err := currentSession(ctx)
	if err != nil {
		return Listing{}, err
	}
	address, err = iamAddress(address)
	if err != nil {
		return Listing{}, err
	}
	key = strings.TrimSpace(key)
	a, err := loadKeyWorkspace(ctx, s.BaseURL, address, key)
	if err != nil {
		return Listing{}, err
	}
	ref := keyRef(s, address, key)
	if err = saveKey(ref, key); err != nil {
		return Listing{}, err
	}
	return a.listing(s.UserID, ref), nil
}

func loadKeyWorkspace(ctx context.Context, site, address, key string) (account, error) {
	if err := verifyAccessKey(ctx, site, key); err != nil {
		return account{}, err
	}
	bucket := workspaceBucket(site, key)
	a, err := loadIAM(ctx, address, bucket)
	if err != nil {
		return account{}, err
	}
	if a.Bucket != bucket {
		return account{}, ErrUnexpectedBucket
	}
	a.Shares = nil
	return a, nil
}
