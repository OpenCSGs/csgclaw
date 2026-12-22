package driveworkspace

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync/atomic"
	"testing"
)

func TestFilesRootUsesLatestMountWithoutRepeatingReadinessChecks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("workspace Ensure uses the installed WinFsp driver on Windows")
	}
	for _, startupOK := range []bool{true, false} {
		name := "startup failure"
		if startupOK {
			name = "startup success"
		}
		t.Run(name, func(t *testing.T) {
			login(t, "alice")
			session, err := CurrentSession()
			if err != nil {
				t.Fatal(err)
			}
			drive, err := session.PersonalDrive()
			if err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(drive.Point, 0700); err != nil {
				t.Fatal(err)
			}
			root, err := os.OpenRoot(drive.Point)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			var checks atomic.Int32
			var healthy atomic.Bool
			healthy.Store(startupOK)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/mount/listmounts" {
					t.Errorf("unexpected RPC %s", r.URL.Path)
					http.NotFound(w, r)
					return
				}
				checks.Add(1)
				if !healthy.Load() {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"mountPoints": []map[string]string{{"mountPoint": drive.Point}}})
			}))
			defer server.Close()
			m := Manager{mounts: map[string]*mount{session.accountKey(): {PersonalDrive: drive, root: root, rcloneControl: rcloneControl{address: server.URL, done: make(chan struct{})}}}}
			m.StartPage(t.Context())
			checkPage := func(wantMounted bool) {
				t.Helper()
				got, err := m.FilesRoot(t.Context(), session, drive.ID, false)
				if err != nil || (got == root) != wantMounted {
					t.Fatalf("page root=%v, err=%v", got, err)
				}
			}
			checkPage(startupOK)
			m.StartPage(t.Context())
			checkPage(startupOK)
			if n := checks.Load(); n != 1 {
				t.Fatalf("startup and page made %d checks", n)
			}
			healthy.Store(false)
			if _, err := m.FilesRoot(t.Context(), session, drive.ID, true); !errors.Is(err, ErrMountUnavailable) {
				t.Fatalf("workspace error=%v", err)
			}
			checkPage(false)
			healthy.Store(true)
			for range 2 {
				got, err := m.FilesRoot(t.Context(), session, drive.ID, true)
				if got != root || err != nil {
					t.Fatalf("workspace root=%v, err=%v", got, err)
				}
			}
			checkPage(true)
			if n := checks.Load(); n != 4 {
				t.Fatalf("got %d total checks", n)
			}
			login(t, "bob")
			next, err := PersonalTaskDrive()
			if err != nil {
				t.Fatal(err)
			}
			if _, err := m.FilesRoot(t.Context(), session, next.ID, false); !errors.Is(err, ErrAccountChanged) {
				t.Fatalf("account changed during request: %v", err)
			}
		})
	}
}

func TestMountedFilesUseBoundedPaths(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	files := MountedFiles{Root: root}
	if err := files.Mkdir(t.Context(), "one/two"); err != nil {
		t.Fatal(err)
	}
	if err := files.Mkdir(t.Context(), "one/two"); !errors.Is(err, ErrFileExists) {
		t.Fatalf("existing directory: %v", err)
	}
	counts, err := files.ChildFolderCounts(t.Context(), "")
	if err != nil || counts["one"] != 1 {
		t.Fatalf("counts: %v, %v", counts, err)
	}
	if err := files.Delete(t.Context(), "one", false); !errors.Is(err, ErrFilePath) {
		t.Fatalf("deleting directory as file: %v", err)
	}
	for _, rel := range []string{"", ".", "../outside", "/outside", "x\\y"} {
		if err := files.Delete(t.Context(), rel, true); !errors.Is(err, ErrFilePath) {
			t.Errorf("delete %q: %v", rel, err)
		}
	}
	if runtime.GOOS != "windows" {
		outside := t.TempDir()
		if err := os.Symlink(outside, filepath.Join(root.Name(), "link")); err != nil {
			t.Fatal(err)
		}
		if err := files.Mkdir(t.Context(), "link/outside"); err == nil {
			t.Fatal("created directory outside the drive")
		}
	}
}

func TestMountedMissingDirectories(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.MkdirAll("two/Archive", 0700); err != nil {
		t.Fatal(err)
	}
	if err := root.WriteFile("replaced", nil, 0600); err != nil {
		t.Fatal(err)
	}
	files := MountedFiles{Root: root}
	want := []string{"one/Archive", "replaced", "replaced/child"}
	got, err := files.MissingDirectories(t.Context(), append([]string{"", "two/Archive"}, want...))
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("missing directories = %v, %v", got, err)
	}
	got, err = files.MissingDirectories(t.Context(), []string{"missing", "../outside"})
	if !errors.Is(err, ErrFilePath) || got != nil {
		t.Fatalf("invalid path = %v, %v", got, err)
	}
	if err := root.Close(); err != nil {
		t.Fatal(err)
	}
	got, err = files.MissingDirectories(t.Context(), []string{"two/Archive"})
	if err == nil || got != nil {
		t.Fatalf("unavailable root = %v, %v", got, err)
	}
}
