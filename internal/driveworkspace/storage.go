// Package driveworkspace connects local agent workspaces to OpenCSG Drive.
package driveworkspace

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

func validBucket(bucket string) bool {
	return bucket != "" && bucket != "." && bucket != ".." && !strings.ContainsAny(bucket, "/\\:\x00")
}

type temporaryCredentials struct {
	Key        string    `json:"access_key_id"`
	Secret     string    `json:"secret_access_key"`
	Token      string    `json:"session_token"`
	Expiration time.Time `json:"expiration"`
}

type account struct {
	UserUUID    string               `json:"user_uuid"`
	Bucket      string               `json:"bucket"`
	QuotaBytes  *uint64              `json:"quota_bytes,omitempty"`
	Credentials temporaryCredentials `json:"sts_credentials"`
	owner       string
	s3          string
}

const refreshBefore = 5 * time.Minute

// Share the current session across file requests and mounts in this process.
var currentCredentials struct {
	sync.Mutex
	key     [sha256.Size]byte
	account account
}

var driveHTTPClient = &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func loadIAM(ctx context.Context, session Session) (account, error) {
	if session.accessKey == "" {
		return account{}, ErrLoginRequired
	}
	owner := session.accountKey()
	key := sha256.Sum256([]byte(strings.Join([]string{owner, session.endpoints.S3, session.accessKey}, "\x00")))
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
	a, err := fetchIAM(ctx, session)
	if err != nil {
		if errors.Is(err, errIAMUnavailable) {
			if cached.Credentials.Expiration.After(time.Now()) {
				return cached, nil
			}
		} else if currentCredentials.key == key && ctx.Err() == nil {
			currentCredentials.account = account{}
		}
		return account{}, err
	}
	a.s3 = session.endpoints.S3
	a.owner = owner
	currentCredentials.key = key
	currentCredentials.account = a
	return a, nil
}

var errIAMUnavailable = errors.New("drive_iam_unavailable")

func fetchIAM(ctx context.Context, session Session) (account, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, session.endpoints.IAM+"/opencsg/v1/getinfo?"+url.Values{"user_uuid": {session.account.UserUUID}}.Encode(), nil)
	if err != nil {
		return account{}, err
	}
	req.Header.Set("Authorization", "Bearer "+session.accessKey)
	req.Header.Set("Accept", "application/json")
	res, err := driveHTTPClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return account{}, ctx.Err()
		}
		return account{}, errIAMUnavailable
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden {
		return account{}, ErrDriveDenied
	}
	if res.StatusCode == http.StatusTooManyRequests || res.StatusCode >= 500 {
		return account{}, fmt.Errorf("%w: HTTP %d", errIAMUnavailable, res.StatusCode)
	}
	if res.StatusCode != http.StatusOK {
		return account{}, fmt.Errorf("Drive IAM returned HTTP %d", res.StatusCode)
	}
	var a account
	if err = json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(&a); err != nil || a.UserUUID != session.account.UserUUID || !validBucket(a.Bucket) || a.Credentials.Key == "" || a.Credentials.Secret == "" || a.Credentials.Token == "" || !a.Credentials.Expiration.After(time.Now()) {
		return account{}, errors.New("invalid Drive IAM account response")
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
