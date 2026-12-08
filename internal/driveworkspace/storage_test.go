package driveworkspace

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"csgclaw/internal/auth"
	"csgclaw/internal/config"
)

func login(t *testing.T, user string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	store, err := auth.DefaultStore()
	if err != nil {
		t.Fatal(err)
	}
	if err = store.Save(auth.Record{Tokens: auth.Tokens{AccessToken: "test-session"}, Account: auth.Account{UserID: user, Name: "Display Name", UserUUID: "account-uuid", BaseURL: auth.StageCSGHubBaseURL}}); err != nil {
		t.Fatal(err)
	}
}

func TestDirectoriesUseCurrentLogin(t *testing.T) {
	login(t, "alice")
	iam := trustedTestIAM(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/opencsg/v1/getinfo" || r.URL.Query().Get("user_id") != "alice" {
			t.Error(r.URL)
		}
		if r.Header.Get("Authorization") != "Bearer test-session" {
			t.Error("missing current login token")
		}
		_, _ = w.Write([]byte(`{"user_id":"alice","bucket":"personal-bucket","credentials":{"access_key_id":"test-key","secret_access_key":"test-secret"},"received_shares":[{"bucket":"other","type":"directory","path":"work/","permission":"rw"},{"bucket":"other","type":"directory","path":"readonly/","permission":"r"}]}`))
	}))
	defer iam.Close()
	t.Setenv("CSGCLAW_DRIVE_IAM_URL", iam.URL)
	listing, err := Browse(t.Context(), BrowseRequest{Address: iam.URL})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(listing)
	if strings.Contains(string(raw), "test-secret") || strings.Contains(string(raw), "test-key") || len(listing.Roots) != 2 || listing.Roots[0].Bucket != "personal-bucket" || listing.Roots[1] != (Directory{"other", "work"}) {
		t.Fatal("invalid public listing")
	}
	session, err := currentSession()
	if err != nil {
		t.Fatal(err)
	}
	a, err := loadIAM(t.Context(), iam.URL, "alice", session)
	if err != nil {
		t.Fatal(err)
	}
	for _, prefix := range []string{"work-old", "work/../else", "../work", "readonly", "/work", "work//file"} {
		if a.allows(Directory{"other", prefix}) {
			t.Errorf("accepted %q", prefix)
		}
	}
	if !a.allows(Directory{"other", "work/sub"}) {
		t.Fatal("expected writable subdirectory")
	}
	var m Manager
	options := map[string]any{"local_workspace_dir": filepath.Join(t.TempDir(), "workspace"), Option: map[string]any{"user_id": "bob", "bucket": "alice", "prefix": ""}}
	if err = m.Ensure(t.Context(), "agent", options); err == nil || err.Error() != "drive_account_changed" {
		t.Fatalf("cross-account mount: %v", err)
	}
}
func TestWorkspaceServerModTime(t *testing.T) {
	drive := map[string]any{"user_id": "alice", "bucket": "project", "prefix": ""}
	options := map[string]any{Option: drive, "local_workspace_dir": t.TempDir()}
	for _, value := range []any{nil, true, false, "true"} {
		if value != nil {
			drive["use_server_modtime"] = value
		}
		selected, err := Parse(options)
		if (err != nil) != (value == "true") || selected.UseServerModTime != (value == true) {
			t.Fatalf("use_server_modtime=%v: selected=%v, err=%v", value, selected.UseServerModTime, err)
		}
	}
}

func TestMountOptions(t *testing.T) {
	for _, test := range []struct{ os, method, dir string }{{"darwin", "nfsmount", "1s"}, {"linux", "mount2", "250ms"}, {"windows", "cmount", "250ms"}} {
		method, _, vfs, err := mountOptions(test.os)
		if err != nil || method != test.method || vfs["DirCacheTime"] != test.dir || vfs["CacheMode"] != "writes" || vfs["WriteBack"] != "0s" {
			t.Fatal(test.os, method, vfs, err)
		}
	}
}

func TestPrepareMountParent(t *testing.T) {
	login(t, "alice")
	root := t.TempDir()
	options := map[string]any{Option: map[string]any{"user_id": "alice", "bucket": "alice", "prefix": ""}}
	point := filepath.Join(root, "missing", "nested", "workspace")
	options["local_workspace_dir"] = point
	var m Manager
	for range 2 {
		if err := m.PrepareParent(t.Context(), options); err != nil {
			t.Fatal(err)
		}
	}
	if info, err := os.Stat(filepath.Dir(point)); err != nil || !info.IsDir() {
		t.Fatalf("expected parent directories: %v", err)
	}
	if _, err := os.Lstat(point); !os.IsNotExist(err) {
		t.Fatalf("mount directory should be left for the mount driver: %v", err)
	}
}

func TestPrepareMountParentOutsideManagedDirectories(t *testing.T) {
	login(t, "alice")
	home, err := config.DefaultDir()
	if err != nil {
		t.Fatal(err)
	}
	active, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m := Manager{agents: map[string]*mount{"worker": {Selection: Selection{Point: active}}}}
	for _, root := range []string{home, active} {
		point := filepath.Join(root, "missing", "workspace")
		if _, err := m.prepareMountParent(point); err == nil {
			t.Fatalf("accepted path inside %s", root)
		}
		if _, err := os.Lstat(filepath.Dir(point)); !os.IsNotExist(err) {
			t.Fatalf("unexpected parent directory in %s: %v", root, err)
		}
	}
}

func TestMountNeverHidesFiles(t *testing.T) {
	point := t.TempDir()
	if err := os.WriteFile(filepath.Join(point, "keep"), []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := preparePoint(point); err == nil {
		t.Fatal("accepted nonempty mount directory")
	}
	var m Manager
	if err := m.Ensure(context.Background(), "local-agent", map[string]any{"local_workspace_dir": point}); err != nil {
		t.Fatal(err)
	}
}

func TestDriveLookupUsesEnteredAddress(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Query().Get("user_id") != "alice" || r.Header.Get("Authorization") != "Bearer test-session" {
			t.Error("named workspace lookup must use the entered address with the login token", r.URL, r.Header.Get("Authorization"))
		}
		_, _ = w.Write([]byte(`{"user_id":"alice","bucket":"personal-bucket","credentials":{"access_key_id":"test-key","secret_access_key":"test-secret"}}`))
	}))
	defer server.Close()
	req := BrowseRequest{Address: server.URL, Workspace: "alice"}
	if _, err := Browse(t.Context(), req); !errors.Is(err, ErrLoginRequired) {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Fatal("IAM lookup before login")
	}
	login(t, "other")
	if _, err := Browse(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatal("named workspace lookup did not use the entered address")
	}
	parent := filepath.Join(home, "new")
	opts := map[string]any{"local_workspace_dir": filepath.Join(parent, "workspace"), Option: map[string]any{"user_id": "alice", "address": server.URL, "bucket": "alice", "prefix": ""}}
	var m Manager
	if err := m.PrepareParent(t.Context(), opts); !errors.Is(err, ErrAccountChanged) {
		t.Fatal(err)
	}
	if _, err := os.Stat(parent); !os.IsNotExist(err) {
		t.Fatal("created unauthorized workspace parent")
	}
}

func TestDriveAddresses(t *testing.T) {
	t.Setenv("CSGCLAW_DRIVE_IAM_URL", "https://iam.example.test:82")
	t.Setenv("CSGCLAW_DRIVE_S3_URL", "https://storage.example.test:8181")
	for _, tc := range []struct{ input, iam, s3 string }{
		{"https://iam.example.test:82/opencsg/v1/getinfo", "https://iam.example.test:82", "https://storage.example.test:8181"},
		{"http://[::1]:8282/", "http://[::1]:8282", "http://[::1]:8181"},
	} {
		got, err := iamAddress(tc.input)
		if err != nil || got != tc.iam {
			t.Fatalf("IAM = %q, %v", got, err)
		}
		got, err = s3Address(got)
		if err != nil || got != tc.s3 {
			t.Fatalf("S3 = %q, %v", got, err)
		}
	}
	for _, raw := range []string{"", "file:///tmp", "https://user:pass@host", "https://host/?secret=123", "https://host/#fragment", "https://host/../other"} {
		if _, err := iamAddress(raw); !errors.Is(err, ErrInvalidAddress) {
			t.Errorf("accepted invalid address: %v", err)
		}
	}
}
