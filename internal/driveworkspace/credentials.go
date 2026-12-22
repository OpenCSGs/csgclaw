package driveworkspace

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Each rclone process has its own loopback AWS container credentials endpoint.
// The SDK can sign later parts and range requests with the renewed session.
type credentialProvider struct {
	owner, bucket, s3 string
	token             string
}

func (a account) configureRclone(cmd *exec.Cmd) (func(), error) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	p := &credentialProvider{owner: a.owner, bucket: a.Bucket, s3: a.s3, token: "Bearer " + rand.Text()}
	server := &http.Server{Handler: p, ReadHeaderTimeout: 5 * time.Second}
	go server.Serve(listener)

	// Isolate this backend from the host's rclone profiles and AWS credential chain.
	env := make([]string, 0)
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		name = strings.ToUpper(name)
		if !strings.HasPrefix(name, "RCLONE_") && !strings.HasPrefix(name, "AWS_") {
			env = append(env, entry)
		}
	}
	cmd.Env = append(env,
		"RCLONE_CONFIG="+os.DevNull, "RCLONE_CONFIG_DRIVE_TYPE=s3", "RCLONE_CONFIG_DRIVE_PROVIDER=Other",
		"RCLONE_CONFIG_DRIVE_REGION=us-east-1", "RCLONE_CONFIG_DRIVE_FORCE_PATH_STYLE=true", "RCLONE_CONFIG_DRIVE_NO_CHECK_BUCKET=true",
		"RCLONE_CONFIG_DRIVE_ENDPOINT="+a.s3, "RCLONE_CONFIG_DRIVE_ENV_AUTH=true",
		"AWS_SHARED_CREDENTIALS_FILE="+os.DevNull, "AWS_CONFIG_FILE="+os.DevNull, "AWS_EC2_METADATA_DISABLED=true",
		"AWS_CONTAINER_CREDENTIALS_FULL_URI=http://"+listener.Addr().String()+"/credentials",
		"AWS_CONTAINER_AUTHORIZATION_TOKEN="+p.token,
	)
	return func() { _ = server.Close() }, nil
}

func (p *credentialProvider) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet || r.URL.Path != "/credentials" || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte(p.token)) != 1 {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	c, err := currentDriveCredentials(r.Context(), p.owner, p.bucket, p.s3)
	if err != nil {
		if errors.Is(err, ErrDriveDenied) || errors.Is(err, ErrLoginRequired) {
			w.WriteHeader(http.StatusForbidden)
		} else {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(struct {
		AccessKeyID     string `json:"AccessKeyId"`
		SecretAccessKey string
		Token           string
		Expiration      time.Time
	}{c.Key, c.Secret, c.Token, c.Expiration})
}

func currentDriveCredentials(ctx context.Context, owner, bucket, s3 string) (temporaryCredentials, error) {
	session, err := CurrentSession()
	if err != nil || session.accountKey() != owner || session.endpoints.S3 != s3 {
		return temporaryCredentials{}, ErrDriveDenied
	}
	home, err := loadIAM(ctx, session)
	if err != nil {
		return temporaryCredentials{}, err
	}
	if home.Bucket != bucket {
		return temporaryCredentials{}, ErrDriveDenied
	}
	return home.Credentials, nil
}
