package driveworkspace

import (
	"context"
	"encoding/json"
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
	iam := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/opencsg/v1/getinfo" || r.URL.Query().Get("user_id") != "alice" {
			t.Error(r.URL)
		}
		if r.Header.Get("Authorization") != "" {
			t.Error("unexpected login token")
		}
		_, _ = w.Write([]byte(`{"user_id":"alice","bucket":"personal-bucket","credentials":{"access_key_id":"test-key","secret_access_key":"test-secret"},"received_shares":[{"bucket":"other","type":"directory","path":"work/","permission":"rw"},{"bucket":"other","type":"directory","path":"readonly/","permission":"r"}]}`))
	}))
	defer iam.Close()
	t.Setenv("CSGCLAW_DRIVE_IAM_URL", iam.URL)
	listing, err := Browse(t.Context(), Directory{})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(listing)
	if strings.Contains(string(raw), "test-secret") || strings.Contains(string(raw), "test-key") || len(listing.Roots) != 2 || listing.Roots[0].Bucket != "personal-bucket" || listing.Roots[1] != (Directory{"other", "work"}) {
		t.Fatal("invalid public listing")
	}
	a, err := load(t.Context(), "alice")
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
func TestMountOptions(t *testing.T) {
	for _, test := range []struct{ os, method, dir string }{{"darwin", "nfsmount", "1s"}, {"linux", "mount2", "250ms"}, {"windows", "cmount", "250ms"}} {
		method, _, vfs, err := mountOptions(test.os)
		if err != nil || method != test.method || vfs["DirCacheTime"] != test.dir || vfs["CacheMode"] != "writes" || vfs["WriteBack"] != "0s" {
			t.Fatal(test.os, method, vfs, err)
		}
	}
}

func TestPrepareMountParent(t *testing.T) {
	root := t.TempDir()
	options := map[string]any{Option: map[string]any{"user_id": "alice", "bucket": "alice", "prefix": ""}}
	point := filepath.Join(root, "missing", "nested", "workspace")
	options["local_workspace_dir"] = point
	var m Manager
	for range 2 {
		if err := m.PrepareParent(options); err != nil {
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
