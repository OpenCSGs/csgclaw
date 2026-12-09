package driveworkspace

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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
	point := filepath.Join(root, "missing", "nested", "workspace")
	var m Manager
	for range 2 {
		if _, err := m.prepareMountParent(point); err != nil {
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
	m := Manager{mounts: map[string]*mount{"worker": {PersonalDrive: PersonalDrive{Point: active}}}}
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
}

func testDriveService(t *testing.T, s3 string, handler http.Handler) {
	t.Helper()
	iam := httptest.NewServer(handler)
	t.Cleanup(iam.Close)
	old := endpointsBySite[auth.StageCSGHubBaseURL]
	endpointsBySite[auth.StageCSGHubBaseURL] = endpoints{IAM: iam.URL, S3: s3}
	t.Cleanup(func() { endpointsBySite[auth.StageCSGHubBaseURL] = old })
}
