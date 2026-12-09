package driveworkspace

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"io"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// The first session expires while an upload part or an object GET is in flight.
// The S3 fixture accepts its replacement only with the matching signed access key.
type transferRotation struct {
	upload       bool
	mu           sync.Mutex
	expiration   time.Time
	started      bool
	renewed      bool
	uploadID     string
	resumedRange string
}

func (s *transferRotation) getInfo(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer test-session" || r.URL.RawQuery != "user_uuid="+testUserUUID {
		w.WriteHeader(403)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.started {
		s.expiration = time.Now().Add(2 * time.Second)
	}
	c := temporaryCredentials{Key: "old-key", Secret: "old-secret", Token: "old-token", Expiration: s.expiration}
	if s.started && !time.Now().Before(s.expiration) {
		c = temporaryCredentials{Key: "new-key", Secret: "new-secret", Token: "new-token", Expiration: time.Now().Add(time.Hour)}
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"user_uuid": testUserUUID, "bucket": testBucket, "sts_credentials": c})
}

func (s *transferRotation) proxy(t *testing.T, upstream string) *httptest.Server {
	t.Helper()
	addr, err := url.Parse("http://" + upstream)
	if err != nil {
		t.Fatal(err)
	}
	backend := httputil.NewSingleHostReverseProxy(addr)
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := r.Header.Get("X-Amz-Security-Token")
		old := token == "old-token"
		auth := r.Header.Get("Authorization")
		part := s.upload && r.Method == "PUT" && r.URL.Query().Get("partNumber") != ""
		get := !s.upload && r.Method == "GET" && r.URL.Path == "/"+testBucket+"/large.bin"
		s.mu.Lock()
		expiry := s.expiration
		valid := old && strings.Contains(auth, "Credential=old-key/") && time.Now().Before(expiry) ||
			token == "new-token" && strings.Contains(auth, "Credential=new-key/") && !time.Now().Before(expiry)
		if !valid {
			s.mu.Unlock()
			http.Error(w, "invalid or expired test session", 403)
			return
		}
		if part {
			id := r.URL.Query().Get("uploadId")
			if s.uploadID == "" {
				s.uploadID = id
			}
			if id != s.uploadID || id == "" {
				t.Error("multipart upload restarted")
			}
		}
		if part || get {
			if old {
				s.started = true
			} else {
				s.renewed = true
				if get {
					s.resumedRange = r.Header.Get("Range")
				}
			}
		}
		s.mu.Unlock()
		if old && (part || get) {
			// Keep the request that was signed before expiration open across it.
			select {
			case <-r.Context().Done():
				return
			case <-time.After(time.Until(expiry) + 20*time.Millisecond):
			}
			if get {
				// A short body forces rclone to reconnect from the last byte read.
				truncated := *backend
				truncated.ModifyResponse = func(res *http.Response) error {
					res.Body = struct {
						io.Reader
						io.Closer
					}{io.LimitReader(res.Body, 2<<20), res.Body}
					return nil
				}
				truncated.ServeHTTP(w, r)
				return
			}
		}
		backend.ServeHTTP(w, r)
	}))
}

func TestFileTransfersAcrossSessionExpiration(t *testing.T) {
	if _, err := executable(); err != nil {
		t.Skip("requires rclone")
	}
	login(t, "alice")
	const size = 201 << 20 // exceeds rclone's default 200 MiB multipart cutoff
	source := filepath.Join(t.TempDir(), "source.bin")
	out, err := os.Create(source)
	if err != nil {
		t.Fatal(err)
	}
	expected := sha256.New()
	_, err = io.CopyN(io.MultiWriter(out, expected), rand.New(rand.NewSource(21)), size)
	closeErr := out.Close()
	if err != nil || closeErr != nil {
		t.Fatal(err, closeErr)
	}

	for _, op := range []string{"upload", "download"} {
		t.Run(op, func(t *testing.T) {
			host := t.TempDir()
			if err := os.Mkdir(filepath.Join(host, testBucket), 0700); err != nil {
				t.Fatal(err)
			}
			object := filepath.Join(host, testBucket, "large.bin")
			if op == "download" {
				if err := os.Link(source, object); err != nil {
					t.Fatal(err)
				}
			}
			state := &transferRotation{upload: op == "upload"}
			backend := serveTestS3(t, host, "old-key,old-secret", "new-key,new-secret")
			proxy := state.proxy(t, backend)
			defer proxy.Close()
			testDriveService(t, proxy.URL, http.HandlerFunc(state.getInfo))
			f, err := OpenFiles(t.Context(), "")
			if err != nil {
				t.Fatal(err)
			}
			actual := sha256.New()
			if op == "upload" {
				if err = f.Upload(t.Context(), "large.bin", source); err != nil {
					t.Fatal(err)
				}
				saved, err := os.Open(object)
				if err != nil {
					t.Fatal(err)
				}
				defer saved.Close()
				if _, err = io.Copy(actual, saved); err != nil {
					t.Fatal(err)
				}
			} else if err = f.Content(t.Context(), "large.bin", actual); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(actual.Sum(nil), expected.Sum(nil)) {
				t.Fatal("transferred content differs")
			}
			state.mu.Lock()
			defer state.mu.Unlock()
			if !state.started || !state.renewed {
				t.Fatal("expected data requests signed with both sessions")
			}
			if op == "download" && !strings.HasPrefix(state.resumedRange, "bytes=2097152-") {
				t.Errorf("unexpected resumed range %q", state.resumedRange)
			}
		})
	}
}
