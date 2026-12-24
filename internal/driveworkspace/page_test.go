package driveworkspace

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"csgclaw/internal/auth"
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
			// start() receives the canonical mount path, even when HOME is an alias.
			drive.Point, err = filepath.EvalSymlinks(drive.Point)
			if err != nil {
				t.Fatal(err)
			}
			root, err := os.OpenRoot(drive.Point)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			var checks atomic.Int32
			var healthy, detached atomic.Bool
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
				if detached.Load() {
					io.WriteString(w, `{"mountPoints":[]}`)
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
			// The kernel can lose a mount while rclone still lists it.
			p := m.mounts[session.accountKey()]
			p.verifyHost = func() error { return errDetached }
			p.checkedAt = time.Time{}
			checkPage(false)
			checkPage(false)
			p.verifyHost = nil
			detached.Store(true)
			m.mounts[session.accountKey()].checkedAt = time.Time{}
			checkPage(false)
			checkPage(false)
			if n := checks.Load(); n != 6 {
				t.Fatalf("expected one check per external unmount, got %d total", n)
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

func TestDetachedMountDrainsWritesWithoutUnmountingAnotherVolume(t *testing.T) {
	done := make(chan struct{})
	var drained atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/mount/listmounts":
			io.WriteString(w, `{"mountPoints":[{"mountPoint":"/drive"}]}`)
		case "/vfs/stats":
			drained.Store(true)
			io.WriteString(w, `{"diskCache":{}}`)
		case "/core/quit":
			close(done)
			io.WriteString(w, `{}`)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	p := mount{
		PersonalDrive: PersonalDrive{Point: "/drive"},
		rcloneControl: rcloneControl{address: server.URL, done: done},
		verifyHost:    func() error { return errDetached },
	}
	if err := p.stop(t.Context()); err != nil || !drained.Load() {
		t.Fatalf("stop: %v, drained: %t", err, drained.Load())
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
	if err := files.Mkdir(t.Context(), "one/.private"); err != nil {
		t.Fatal(err)
	}
	counts, err := files.ChildFolderCounts(t.Context(), "", false)
	if err != nil || counts["one"] != 2 {
		t.Fatalf("all folders: %v, %v", counts, err)
	}
	counts, err = files.ChildFolderCounts(t.Context(), "", true)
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

type pageOAuthTransport func(*http.Request) (int, string)

func (f pageOAuthTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	status, body := f(r)
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func TestDrivePageRefreshesBeforeAcquiringMountLock(t *testing.T) {
	for _, revoked := range []bool{false, true} {
		name := "renewed"
		if revoked {
			name = "revoked"
		}
		t.Run(name, func(t *testing.T) {
			login(t, "alice")
			svc := auth.Default()
			previous := svc.HTTPClient
			t.Cleanup(func() { svc.HTTPClient = previous })
			session, err := CurrentSession()
			if err != nil {
				t.Fatal(err)
			}
			record, _, err := svc.Store.Load()
			if err != nil {
				t.Fatal(err)
			}
			site := record.Account.BaseURL
			record.Account.LoginMethod = auth.LoginMethodOAuth
			record.OAuth = &auth.OAuthSession{
				ID: "grant", Issuer: site, ClientID: "drive",
				TokenEndpoint: site + "/token", RevocationEndpoint: site + "/revoke",
				RefreshToken: "test-refresh", ExpiresAt: time.Now().Add(-time.Minute),
			}
			if err := svc.Store.Save(record); err != nil {
				t.Fatal(err)
			}
			var refreshes atomic.Int32
			svc.HTTPClient = &http.Client{Transport: pageOAuthTransport(func(r *http.Request) (int, string) {
				if r.URL.Path != "/token" {
					t.Errorf("unexpected OAuth request %s", r.URL.Path)
				}
				refreshes.Add(1)
				if revoked {
					return http.StatusBadRequest, `{"error":"invalid_grant"}`
				}
				return http.StatusOK, `{"access_token":"new-access","token_type":"Bearer","refresh_token":"new-refresh","expires_in":1800}`
			})}
			m := new(Manager)
			if !revoked {
				drive, err := session.PersonalDrive()
				if err != nil {
					t.Fatal(err)
				}
				drive.Point, err = m.prepareMountParent(drive.Point)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(drive.Point, 0700); err != nil {
					t.Fatal(err)
				}
				root, err := os.OpenRoot(drive.Point)
				if err != nil {
					t.Fatal(err)
				}
				defer root.Close()
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path != "/mount/listmounts" {
						t.Errorf("unexpected RPC %s", r.URL.Path)
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"mountPoints": []map[string]string{{"mountPoint": drive.Point}}})
				}))
				defer server.Close()
				m.mounts = map[string]*mount{session.accountKey(): {PersonalDrive: drive, root: root, rcloneControl: rcloneControl{address: server.URL, done: make(chan struct{})}}}
			}
			// The expiry callback enters ChangeAccount from the startup refresh itself.
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			m.StartPage(auth.WithSessionExpiry(ctx, m.ChangeAccount))
			if err := m.waitForPage(ctx); err != nil {
				t.Fatal(err)
			}
			_, found, err := svc.Store.Load()
			if err != nil || found == revoked || m.page.Load().mounted == revoked || refreshes.Load() != 1 {
				t.Fatalf("login=%v mounted=%v refreshes=%d err=%v", found, m.page.Load().mounted, refreshes.Load(), err)
			}
		})
	}
}
