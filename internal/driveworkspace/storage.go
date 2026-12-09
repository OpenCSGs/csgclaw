// Package driveworkspace connects local agent workspaces to OpenCSG Drive.
package driveworkspace

import (
	"context"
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
	"time"
)

func validBucket(bucket string) bool {
	return bucket != "" && bucket != "." && bucket != ".." && !strings.ContainsAny(bucket, "/\\:\x00")
}

type account struct {
	User        string `json:"user_id"`
	Bucket      string `json:"bucket"`
	Credentials struct {
		Key    string `json:"access_key_id"`
		Secret string `json:"secret_access_key"`
	} `json:"credentials"`
	s3 string
}

var iamClient = &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func loadIAM(ctx context.Context, session driveSession) (account, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, session.IAM+"/opencsg/v1/getinfo?"+url.Values{"user_id": {session.UserID}}.Encode(), nil)
	if err != nil {
		return account{}, err
	}
	res, err := iamClient.Do(req)
	if err != nil {
		return account{}, errors.New("drive_iam_unavailable")
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden {
		return account{}, ErrDriveDenied
	}
	if res.StatusCode != http.StatusOK {
		return account{}, fmt.Errorf("Drive IAM returned HTTP %d", res.StatusCode)
	}
	var a account
	if err = json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(&a); err != nil || a.User != session.UserID || !validBucket(a.Bucket) || a.Credentials.Key == "" || a.Credentials.Secret == "" {
		return account{}, errors.New("invalid Drive IAM account response")
	}
	a.s3 = session.S3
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

func (a account) environment() []string {
	// A host rclone configuration may reference unrelated storage or enable logging.
	env := make([]string, 0)
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if !strings.HasPrefix(strings.ToUpper(key), "RCLONE_") {
			env = append(env, entry)
		}
	}
	return append(env, "RCLONE_CONFIG="+os.DevNull, "RCLONE_CONFIG_DRIVE_TYPE=s3", "RCLONE_CONFIG_DRIVE_PROVIDER=Other", "RCLONE_CONFIG_DRIVE_REGION=us-east-1", "RCLONE_CONFIG_DRIVE_FORCE_PATH_STYLE=true", "RCLONE_CONFIG_DRIVE_NO_CHECK_BUCKET=true", "RCLONE_CONFIG_DRIVE_DIRECTORY_MARKERS=true", "RCLONE_CONFIG_DRIVE_ENDPOINT="+a.s3, "RCLONE_CONFIG_DRIVE_ACCESS_KEY_ID="+a.Credentials.Key, "RCLONE_CONFIG_DRIVE_SECRET_ACCESS_KEY="+a.Credentials.Secret)
}

func (a account) remote(rel string) string { return "drive:" + path.Join(a.Bucket, rel) }
