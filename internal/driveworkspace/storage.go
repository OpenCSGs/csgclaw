// Package driveworkspace connects local agent workspaces to OpenCSG Drive.
package driveworkspace

import (
	"context"
	"crypto/sha256"
	"encoding/base32"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

func validBucket(userUUID, bucket string) bool {
	if userUUID == "" {
		return false
	}
	if bucket == userUUID {
		return bucket != "." && bucket != ".." && !strings.ContainsAny(bucket, "/\\:\x00")
	}
	// Drive derives mapped bucket names from the exact, case-sensitive account ID.
	sum := sha256.Sum256([]byte(userUUID))
	encoded := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(sum[:])
	return bucket == "drive-"+strings.ToLower(encoded)
}

type temporaryCredentials struct {
	Key        string    `json:"access_key_id"`
	Secret     string    `json:"secret_access_key"`
	Token      string    `json:"session_token"`
	Expiration time.Time `json:"expiration"`
}

// A running rclone process can renew credentials only for its original target.
type s3Target struct {
	Bucket     string `json:"bucket"`
	S3Endpoint string `json:"s3_endpoint"`
	Region     string `json:"region"`
}

type account struct {
	s3Target
	UserUUID    string               `json:"user_uuid"`
	QuotaBytes  *uint64              `json:"quota_bytes,omitempty"`
	Credentials temporaryCredentials `json:"sts_credentials"`
	owner       string
}

const refreshBefore = 5 * time.Minute

// Share the current session across file requests and mounts in this process.
var currentCredentials struct {
	sync.Mutex
	key     [sha256.Size]byte
	account account
}

var driveHTTPClient = &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func loadDriveAccount(ctx context.Context, session Session) (account, error) {
	if session.accessToken == "" {
		return account{}, ErrLoginRequired
	}
	owner := session.accountKey()
	key := sha256.Sum256([]byte(strings.Join([]string{owner, session.accessToken}, "\x00")))
	currentCredentials.Lock()
	defer currentCredentials.Unlock()
	if err := ctx.Err(); err != nil {
		return account{}, err
	}
	cached := account{}
	if currentCredentials.key == key {
		cached = currentCredentials.account
	}
	if time.Until(cached.Credentials.Expiration) > refreshBefore {
		return cached, nil
	}
	a, err := fetchDriveAccount(ctx, session)
	if err != nil {
		if errors.Is(err, errCredentialsUnavailable) {
			if ctx.Err() == nil && cached.Credentials.Expiration.After(time.Now()) {
				return cached, nil
			}
		} else if currentCredentials.key == key && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
			currentCredentials.account = account{}
		}
		return account{}, err
	}
	if err := ctx.Err(); err != nil {
		return account{}, err
	}
	a.owner = owner
	currentCredentials.key = key
	currentCredentials.account = a
	return a, nil
}

var errCredentialsUnavailable = errors.New("drive_iam_unavailable")
var ErrEndpointUnavailable = errors.New("drive_endpoint_unavailable")

func fetchDriveAccount(ctx context.Context, session Session) (account, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, session.endpoints.HubURL+"/api/v1/drive/iam/get-info", nil)
	if err != nil {
		return account{}, err
	}
	req.Header.Set("Authorization", "Bearer "+session.accessToken)
	req.Header.Set("Accept", "application/json")
	res, err := driveHTTPClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return account{}, ctx.Err()
		}
		return account{}, errCredentialsUnavailable
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden {
		return account{}, ErrDriveDenied
	}
	if res.StatusCode == http.StatusTooManyRequests || res.StatusCode >= 500 {
		return account{}, fmt.Errorf("%w: HTTP %d", errCredentialsUnavailable, res.StatusCode)
	}
	if res.StatusCode == http.StatusNotFound {
		return account{}, fmt.Errorf("%w: StarHub Drive returned HTTP %d", ErrEndpointUnavailable, res.StatusCode)
	}
	if res.StatusCode != http.StatusOK {
		return account{}, fmt.Errorf("StarHub Drive returned HTTP %d", res.StatusCode)
	}
	var response struct {
		Data account `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(&response); err != nil {
		if ctx.Err() != nil {
			return account{}, ctx.Err()
		}
		var timeout net.Error
		if errors.As(err, &timeout) && timeout.Timeout() {
			return account{}, errCredentialsUnavailable
		}
		return account{}, errors.New("invalid StarHub Drive response")
	}
	a := response.Data
	c := a.Credentials
	if a.UserUUID != session.account.UserUUID || !validBucket(a.UserUUID, a.Bucket) ||
		!validDriveURL(a.S3Endpoint) || strings.TrimSpace(a.Region) == "" ||
		c.Key == "" || c.Secret == "" || c.Token == "" || !c.Expiration.After(time.Now()) {
		return account{}, errors.New("invalid StarHub Drive account")
	}
	return a, nil
}

func executable() (string, error) {
	name := "rclone"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if exe, err := os.Executable(); err == nil {
		if target, err := filepath.EvalSymlinks(exe); err == nil {
			exe = target
		}
		bundled := filepath.Join(filepath.Dir(exe), name)
		if st, err := os.Stat(bundled); err == nil && st.Mode().IsRegular() {
			return bundled, nil
		}
	}
	if p, err := exec.LookPath(name); err == nil {
		return p, nil
	}
	return "", errors.New("drive_rclone_missing")
}

func (a account) remote(rel string) string { return "drive:" + path.Join(a.Bucket, rel) }
