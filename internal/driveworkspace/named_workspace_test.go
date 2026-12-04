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
	"testing"

	"csgclaw/internal/auth"
)

func trustedTestIAM(t *testing.T, handler http.Handler) *httptest.Server {
	t.Helper()
	iam := httptest.NewTLSServer(handler)
	t.Cleanup(iam.Close)
	client := *iamClient
	client.Transport = iam.Client().Transport
	previous := iamClient
	iamClient = &client
	t.Cleanup(func() { iamClient = previous })
	t.Setenv("CSGCLAW_DRIVE_IAM_URL", iam.URL)
	return iam
}

func TestWorkspaceUsesLoginCredential(t *testing.T) {
	hub := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("unexpected Hub lookup") }))
	t.Cleanup(hub.Close)
	t.Setenv("CSGCLAW_DRIVE_HUB_URL", hub.URL)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	store, err := auth.DefaultStore()
	if err != nil {
		t.Fatal(err)
	}
	iam := trustedTestIAM(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.RequestURI() != "/opencsg/v1/getinfo?user_id=design-team" {
			t.Error("unexpected workspace lookup")
		}
		switch r.Header.Get("Authorization") {
		case "Bearer member-session":
			fmt.Fprint(w, `{"user_id":"design-team","bucket":"design-team","credentials":{"access_key_id":"fixture-ak","secret_access_key":"fixture-sk"}}`)
		case "Bearer outsider-session":
			w.WriteHeader(http.StatusForbidden)
		default:
			t.Error("unexpected login credential")
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	if _, err := Connect(t.Context(), iam.URL, "design-team"); !errors.Is(err, ErrLoginRequired) {
		t.Fatal(err)
	}
	for _, user := range []string{"member", "outsider"} {
		if err := store.Save(auth.Record{Tokens: auth.Tokens{AccessToken: user + "-session"}, Account: auth.Account{UserID: user, UserUUID: user, BaseURL: hub.URL}}); err != nil {
			t.Fatal(err)
		}
		listing, err := Connect(t.Context(), iam.URL, "design-team")
		if user == "outsider" {
			if !errors.Is(err, ErrDriveDenied) {
				t.Fatal(err)
			}
			continue
		}
		if err != nil || listing.User != user || listing.Workspace != "design-team" || len(listing.Roots) != 1 || listing.Roots[0].Bucket != listing.Workspace {
			t.Fatal("unexpected listing", err)
		}
		raw, _ := json.Marshal(listing)
		if strings.Contains(string(raw), "session") || strings.Contains(string(raw), "fixture-") {
			t.Fatal("credential in listing")
		}
		if _, err := Browse(t.Context(), BrowseRequest{Address: iam.URL, Workspace: "design-team"}); err != nil {
			t.Fatal(err)
		}
		// The address entered in the UI is used as-is, including plain HTTP.
		plainIAM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("user_id") != "design-team" || r.Header.Get("Authorization") != "Bearer member-session" {
				t.Error("unexpected lookup on entered address", r.URL, r.Header.Get("Authorization"))
			}
			fmt.Fprint(w, `{"user_id":"design-team","bucket":"design-team","credentials":{"access_key_id":"fixture-ak","secret_access_key":"fixture-sk"}}`)
		}))
		defer plainIAM.Close()
		if _, err := Connect(t.Context(), plainIAM.URL, "design-team"); err != nil {
			t.Fatal(err)
		}
	}
}

func TestOldKeyProfileKeepsProvisionedWorkspace(t *testing.T) {
	options := map[string]any{"local_workspace_dir": filepath.Join(t.TempDir(), "project"), Option: map[string]any{"user_id": "person", "key_ref": "old-local-reference", "bucket": "wk-existing", "prefix": "design"}}
	selection, err := Parse(options)
	if err != nil || selection.workspaceName() != "wk-existing" || selection.User != "person" {
		t.Fatal(selection, err)
	}
}

// A real rclone S3 server and independent mount points exercise reads and writes
// through the same mounts used by Workers on this platform.
func TestNamedWorkspaceMounts(t *testing.T) {
	if os.Getenv("CSGCLAW_TEST_DRIVE_MOUNT") != "1" {
		t.Skip("host mount integration disabled")
	}
	login(t, "worker-login")
	host := t.TempDir()
	for _, name := range []string{"shared-project", "private-project"} {
		if err := os.Mkdir(filepath.Join(host, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	addr := serveTestS3(t, host)
	t.Setenv("CSGCLAW_DRIVE_S3_URL", "http://"+addr)
	iam := trustedTestIAM(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bucket := r.URL.Query().Get("user_id")
		if r.Header.Get("Authorization") != "Bearer test-session" || (bucket != "shared-project" && bucket != "private-project") {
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
	mountWorkspace := func(worker, name string) string {
		t.Helper()
		l, err := Connect(t.Context(), iam.URL, name)
		if err != nil {
			t.Fatal(err)
		}
		point := filepath.Join(points, worker)
		opts := map[string]any{"local_workspace_dir": point, Option: map[string]any{"address": iam.URL, "user_id": l.User, "workspace_name": l.Workspace, "bucket": l.Roots[0].Bucket, "prefix": ""}}
		if err = m.Ensure(t.Context(), worker, opts); err != nil {
			t.Fatal(err)
		}
		return point
	}
	first := mountWorkspace("worker-one", "shared-project")
	second := mountWorkspace("worker-two", "shared-project")
	third := mountWorkspace("worker-three", "private-project")
	write := func(point, name, value string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(point, name), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(first, "workspace-check", "shared workspace")
	waitTestFile(t, filepath.Join(second, "workspace-check"), "shared workspace")
	if _, err := os.Stat(filepath.Join(third, "workspace-check")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("private workspace sees shared workspace file", err)
	}
	write(third, "workspace-check", "private workspace")
	write(second, "reply", "shared")
	waitTestFile(t, filepath.Join(first, "reply"), "shared")
	waitTestFile(t, filepath.Join(first, "workspace-check"), "shared workspace")
	waitTestFile(t, filepath.Join(third, "workspace-check"), "private workspace")
}

func TestExistingECSPersonalWorkspace(t *testing.T) {
	t.Setenv("CSGCLAW_DRIVE_IAM_URL", defaultIAM)
	r := auth.Record{Account: auth.Account{UserID: "alice"}, Tokens: auth.Tokens{AccessToken: "login-secret"}}
	if token, err := driveBearer(defaultIAM, "alice", r); err != nil || token != "" {
		t.Fatal("unexpected credentials on legacy endpoint", err)
	}
	if token, err := driveBearer(defaultIAM, "team-project", r); err != nil || token != "login-secret" {
		t.Fatal("named workspace must use the login token on the default endpoint", err)
	}
}
