package driveworkspace

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"csgclaw/internal/auth"
)

const testKeyA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
const testKeyB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

func keyIssuer(t *testing.T) (string, func(string), *atomic.Bool) {
	t.Helper()
	var revoked atomic.Bool
	issuer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RequestURI() != "/hf/api/whoami-v2" || r.Method != http.MethodGet {
			t.Error("unexpected issuer request")
		}
		if revoked.Load() {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.Header.Get("Authorization") {
		case "Bearer " + testKeyA, "Bearer " + testKeyB:
			fmt.Fprint(w, `{"name":"key-owner","auth":{"type":"Bearer"}}`)
		default:
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	t.Cleanup(issuer.Close)
	client := *issuerClient
	client.Transport = issuer.Client().Transport
	prev := issuerClient
	issuerClient = &client
	t.Cleanup(func() { issuerClient = prev })
	t.Setenv("CSGCLAW_DRIVE_HUB_URL", issuer.URL)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	return issuer.URL, func(user string) {
		t.Helper()
		store, err := auth.DefaultStore()
		if err != nil {
			t.Fatal(err)
		}
		if err = store.Save(auth.Record{Tokens: auth.Tokens{AccessToken: "local-login"}, Account: auth.Account{UserID: user, UserUUID: "uuid-" + user, BaseURL: issuer.URL}}); err != nil {
			t.Fatal(err)
		}
	}, &revoked
}

func TestKeyWorkspaceBinding(t *testing.T) {
	site, signIn, revoked := keyIssuer(t)
	iam := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.URL.Query().Get("user_id")
		if (id != workspaceBucket(site, testKeyA) && id != workspaceBucket(site, testKeyB)) || r.Header.Get("Authorization") != "" {
			t.Error("unexpected IAM credential or workspace")
		}
		fmt.Fprintf(w, `{"user_id":%q,"bucket":%q,"credentials":{"access_key_id":"fixture-ak","secret_access_key":"fixture-sk"},"received_shares":[{"type":"directory","permission":"rw","bucket":"other"}]}`, id, id)
	}))
	defer iam.Close()
	if _, err := Connect(t.Context(), iam.URL, testKeyA); !errors.Is(err, ErrLoginRequired) {
		t.Fatal(err)
	}
	signIn("alice")
	for _, key := range []string{"alice", strings.Repeat("c", 32)} {
		if _, err := Connect(t.Context(), iam.URL, key); !errors.Is(err, ErrAccessKey) {
			t.Fatal("accepted unissued key", err)
		}
	}
	connect := func(key string) Listing {
		t.Helper()
		l, err := Connect(t.Context(), iam.URL, key)
		if err != nil {
			t.Fatal(err)
		}
		data, _ := json.Marshal(l)
		if len(l.Roots) != 1 || l.Roots[0].Bucket != workspaceBucket(site, key) || strings.Contains(string(data), key) || strings.Contains(string(data), "fixture-") {
			t.Fatal("unexpected public workspace")
		}
		return l
	}
	a := connect(testKeyA)
	b := connect(testKeyB)
	if a.Roots[0] == b.Roots[0] || a.KeyRef == b.KeyRef {
		t.Fatal("two keys share one workspace")
	}
	selection := Selection{Connection: Connection{Address: iam.URL, User: "alice", KeyRef: a.KeyRef}, Directory: b.Roots[0]}
	if err := selection.authorize(t.Context()); !errors.Is(err, ErrUnexpectedBucket) {
		t.Fatal("other workspace accepted", err)
	}
	if _, err := Browse(t.Context(), BrowseRequest{Connection: selection.Connection, Directory: b.Roots[0]}); !errors.Is(err, ErrUnexpectedBucket) {
		t.Fatal(err)
	}
	selection.Address = "https://other.example"
	if err := selection.authorize(t.Context()); !errors.Is(err, ErrKeyMissing) {
		t.Fatal(err)
	}
	signIn("bob")
	if _, err := Browse(t.Context(), BrowseRequest{Connection: Connection{Address: iam.URL, User: "bob", KeyRef: a.KeyRef}}); !errors.Is(err, ErrKeyMissing) {
		t.Fatal(err)
	}
	shared := connect(testKeyA)
	if shared.Roots[0] != a.Roots[0] || shared.KeyRef == a.KeyRef || shared.User != "bob" {
		t.Fatal("unexpected cross-login binding")
	}
	revoked.Store(true)
	if _, err := Browse(t.Context(), BrowseRequest{Connection: Connection{Address: iam.URL, User: "bob", KeyRef: shared.KeyRef}}); !errors.Is(err, ErrAccessKey) {
		t.Fatal("revoked key was accepted", err)
	}
}

// A real rclone S3 server and independent mount points exercise reads and writes
// through the same mounts used by Workers on this platform.
func TestSeparateKeyWorkspaceMounts(t *testing.T) {
	if os.Getenv("CSGCLAW_TEST_DRIVE_MOUNT") != "1" {
		t.Skip("host mount integration disabled")
	}
	site, signIn, _ := keyIssuer(t)
	signIn("worker-login")
	host := t.TempDir()
	for _, key := range []string{testKeyA, testKeyB} {
		if err := os.Mkdir(filepath.Join(host, workspaceBucket(site, key)), 0700); err != nil {
			t.Fatal(err)
		}
	}
	addr := serveTestS3(t, host)
	t.Setenv("CSGCLAW_DRIVE_S3_URL", "http://"+addr)
	iam := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bucket := r.URL.Query().Get("user_id")
		if !validDirectory(bucket, "") {
			w.WriteHeader(400)
			return
		}
		fmt.Fprintf(w, `{"user_id":%q,"bucket":%q,"credentials":{"access_key_id":"test-key","secret_access_key":"test-secret"}}`, bucket, bucket)
	}))
	defer iam.Close()
	t.Setenv("CSGCLAW_DRIVE_IAM_URL", iam.URL)
	m := new(Manager)
	points := t.TempDir()
	// Release mounts before TempDir removes files from any mounted workspace.
	defer func() {
		if err := m.Close(); err != nil {
			t.Error(err)
		}
	}()
	mountKey := func(worker, key string) string {
		t.Helper()
		l, err := Connect(t.Context(), iam.URL, key)
		if err != nil {
			t.Fatal(err)
		}
		point := filepath.Join(points, worker)
		opts := map[string]any{"local_workspace_dir": point, Option: map[string]any{"address": iam.URL, "user_id": l.User, "key_ref": l.KeyRef, "bucket": l.Roots[0].Bucket, "prefix": ""}}
		if err = m.Ensure(t.Context(), worker, opts); err != nil {
			t.Fatal(err)
		}
		return point
	}
	first := mountKey("worker-one", testKeyA)
	second := mountKey("worker-two", testKeyA)
	third := mountKey("worker-three", testKeyB)
	write := func(point, name, value string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(point, name), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(first, "workspace-check", "first key")
	waitTestFile(t, filepath.Join(second, "workspace-check"), "first key")
	if _, err := os.Stat(filepath.Join(third, "workspace-check")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("second key sees first key file", err)
	}
	write(third, "workspace-check", "second key")
	write(second, "reply", "shared")
	waitTestFile(t, filepath.Join(first, "reply"), "shared")
	waitTestFile(t, filepath.Join(first, "workspace-check"), "first key")
	waitTestFile(t, filepath.Join(third, "workspace-check"), "second key")
}
