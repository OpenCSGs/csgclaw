package driveworkspace

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"time"
)

// Each rclone process has its own loopback AWS container credentials endpoint.
// The SDK can sign later parts and range requests with the renewed session.
type credentialProvider struct {
	home   account
	token  string
	active atomic.Pointer[temporaryCredentials]
}

func (a account) configureRclone(cmd *exec.Cmd) (func(), error) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	p := &credentialProvider{home: a, token: "Bearer " + rand.Text()}
	p.active.Store(&a.Credentials)
	ctx, cancel := context.WithCancel(context.Background())
	server := &http.Server{Handler: p, ReadHeaderTimeout: 5 * time.Second, BaseContext: func(net.Listener) context.Context { return ctx }}
	go server.Serve(listener)
	stopped := make(chan struct{})
	go func() { defer close(stopped); p.refresh(ctx) }()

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
		"RCLONE_CONFIG_DRIVE_DIRECTORY_MARKERS=true", "RCLONE_CONFIG_DRIVE_ENDPOINT="+a.s3, "RCLONE_CONFIG_DRIVE_ENV_AUTH=true",
		"AWS_SHARED_CREDENTIALS_FILE="+os.DevNull, "AWS_CONFIG_FILE="+os.DevNull, "AWS_EC2_METADATA_DISABLED=true",
		"AWS_CONTAINER_CREDENTIALS_FULL_URI=http://"+listener.Addr().String()+"/credentials",
		"AWS_CONTAINER_AUTHORIZATION_TOKEN="+p.token,
	)
	return func() {
		cancel()
		_ = server.Close()
		<-stopped
	}, nil
}

func (p *credentialProvider) currentLogin() (driveSession, error) {
	s, err := currentSession()
	if err != nil {
		return driveSession{}, err
	}
	if s.accountKey() != p.home.owner || s.S3 != p.home.s3 {
		return driveSession{}, ErrAccountChanged
	}
	return s, nil
}

func (p *credentialProvider) renew(ctx context.Context, session driveSession) (*temporaryCredentials, error) {
	home, err := loadIAM(ctx, session)
	if err != nil {
		return nil, err
	}
	if home.Bucket != p.home.Bucket {
		return nil, ErrAccountChanged
	}
	p.active.Store(&home.Credentials)
	return &home.Credentials, nil
}

func (p *credentialProvider) refresh(ctx context.Context) {
	delay := time.Until(p.active.Load().Expiration.Add(-refreshBefore))
	for {
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		delay = 15 * time.Second
		session, err := p.currentLogin()
		if err != nil {
			continue
		}
		if c, err := p.renew(ctx, session); err == nil {
			delay = max(time.Until(c.Expiration.Add(-refreshBefore)), time.Second)
		}
	}
}

func (p *credentialProvider) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet || r.URL.Path != "/credentials" || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte(p.token)) != 1 {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	session, err := p.currentLogin()
	if err != nil {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	c := p.active.Load()
	if !c.Expiration.After(time.Now()) {
		c, err = p.renew(r.Context(), session)
		if err != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(struct {
		AccessKeyID     string `json:"AccessKeyId"`
		SecretAccessKey string
		Token           string
		Expiration      time.Time
	}{c.Key, c.Secret, c.Token, c.Expiration})
}
