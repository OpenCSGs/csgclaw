package driveworkspace

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"csgclaw/internal/auth"
)

// Requires rclone and the host mount driver. Run with CSGCLAW_TEST_DRIVE_MOUNT=1.
func TestWorkspaceMountReadWrite(t *testing.T) {
	if os.Getenv("CSGCLAW_TEST_DRIVE_MOUNT") != "1" {
		t.Skip("host mount integration disabled")
	}
	login(t, "alice")
	host := t.TempDir()
	if err := os.MkdirAll(filepath.Join(host, testBucket, "project"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(host, testBucket, "project", "existing.txt"), []byte("existing"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"implicit", "folder-upload"} {
		prefix := filepath.Join(host, testBucket, name)
		if err := os.Mkdir(prefix, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(prefix, "last.txt"), []byte("last"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	addr := serveTestS3(t, host)
	upstream := httputil.NewSingleHostReverseProxy(&url.URL{Scheme: "http", Host: addr})
	var uploadedParts atomic.Int32
	var existingFileHeads atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead && r.URL.Path == "/"+testBucket+"/project/existing.txt" {
			existingFileHeads.Add(1)
		}
		if r.Method == http.MethodPut && r.URL.Path == "/"+testBucket+"/project/from-agent" && r.URL.Query().Has("partNumber") {
			uploadedParts.Add(1)
		}
		upstream.ServeHTTP(w, r)
	}))
	defer proxy.Close()
	serveDriveInfo(t, proxy.URL)

	session, err := CurrentSession()
	if err != nil {
		t.Fatal(err)
	}
	drive, err := session.PersonalDrive()
	if err != nil {
		t.Fatal(err)
	}
	m := new(Manager)
	defer func() {
		if err := m.Close(); err != nil {
			t.Error(err)
		}
	}()
	m.StartPage(t.Context())
	root, err := m.FilesRoot(t.Context(), session, drive.ID, false)
	if err != nil || root == nil {
		t.Fatalf("startup page root: %v, %v", root, err)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(home, "CSGDrive", "opencsg-stg", "alice")
	if drive.Point != want {
		t.Fatalf("reported mount point %q, want %q", drive.Point, want)
	}
	if runtime.GOOS == "windows" && preparePoint(drive.Point) == nil {
		t.Fatal("accepted a live WinFsp mount for replacement")
	}
	reported, err := os.Stat(want)
	if err != nil {
		t.Fatal(err)
	}
	mounted, err := root.Stat(".")
	if err != nil || !os.SameFile(reported, mounted) {
		t.Fatalf("reported path and mounted root differ: %v", err)
	}
	files := MountedFiles{Root: root}
	removeLastObject := func(t *testing.T, name string) {
		t.Helper()
		ctx := t.Context()
		if _, err := root.Lstat(name); err != nil {
			t.Fatal(err)
		}
		if err := files.Delete(ctx, name+"/last.txt", false); err != nil {
			t.Fatal(err)
		}
		for deadline := time.Now().Add(12 * time.Second); ; {
			if _, err := root.Lstat(name); errors.Is(err, os.ErrNotExist) {
				break
			} else if err != nil || time.Now().After(deadline) {
				t.Fatalf("expected the empty prefix to disappear: %v", err)
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	t.Run("recreate after the last object is deleted", func(t *testing.T) {
		ctx := t.Context()
		removeLastObject(t, "implicit")
		if err := files.Mkdir(ctx, "implicit"); err != nil {
			t.Fatalf("recreate vanished prefix: %v", err)
		}
		if err := files.Mkdir(ctx, "implicit"); !errors.Is(err, ErrFileExists) {
			t.Fatalf("mkdir against an existing folder: %v", err)
		}
		if err := files.Mkdir(ctx, "project/existing.txt"); !errors.Is(err, ErrFileExists) {
			t.Fatalf("mkdir against an existing file: %v", err)
		}
	})
	t.Run("upload an empty folder under a vanished prefix", func(t *testing.T) {
		removeLastObject(t, "folder-upload")
		if err := files.EnsureDirectory(t.Context(), "folder-upload/empty"); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("cancel after writing the first chunk", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		src := io.MultiReader(strings.NewReader("partial"), uploadStep(cancel))
		if err := files.writeUpload(ctx, "canceled.txt", src, false); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		if _, err := root.Stat("canceled.txt"); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("canceled upload left a file: %v", err)
		}
	})
	created := time.Now().Truncate(time.Second)
	if err := files.Mkdir(t.Context(), "project/empty"); err != nil {
		t.Fatal(err)
	}
	point := filepath.Join(drive.Point, "project")
	for range 2 {
		if err = m.Ensure(t.Context(), drive.ID); err != nil {
			t.Fatal(err)
		}
	}
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		info, err := os.Stat(filepath.Join(point, "existing.txt"))
		if err != nil {
			t.Fatal(err)
		}
		if info.ModTime().IsZero() || existingFileHeads.Load() != 0 {
			t.Fatalf("expected modification time from listing, got %v and %d HEAD requests", info.ModTime(), existingFileHeads.Load())
		}
	}
	// Exercise a page deletion followed immediately by mkdir through the agent's mount.
	if err := files.Mkdir(t.Context(), "project/recreate"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(point, "recreate")); err != nil {
		t.Fatal(err)
	}
	if err := files.Delete(t.Context(), "project/recreate", true); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(point, "recreate"), 0700); err != nil {
		t.Fatalf("recreate after page deletion: %v", err)
	}
	src := filepath.Join(t.TempDir(), "source")
	if err := os.WriteFile(src, []byte("from page"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := files.Upload(t.Context(), "project/recreate/upload.txt", src); err != nil {
		t.Fatal(err)
	}
	if err := files.Upload(t.Context(), "project/recreate/upload.txt", src); !errors.Is(err, ErrFileExists) {
		t.Fatalf("duplicate upload: %v", err)
	}
	waitTestFile(t, filepath.Join(point, "recreate", "upload.txt"), "from page")
	if _, err := UploadWithConflict(t.Context(), files, "project/existing.txt", strings.NewReader("replaced"), 8, "overwrite"); err != nil {
		t.Fatal(err)
	}
	waitTestFile(t, filepath.Join(host, testBucket, "project", "existing.txt"), "replaced")
	waitTestFile(t, filepath.Join(point, "existing.txt"), "replaced")
	a, err := loadDriveAccount(t.Context(), session)
	if err != nil {
		t.Fatal(err)
	}
	content := strings.Repeat("x", 33<<20)
	if err = os.WriteFile(filepath.Join(point, "from-agent"), []byte(content), 0600); err != nil {
		t.Fatal(err)
	}

	waitTestFile(t, filepath.Join(host, testBucket, "project", "from-agent"), content)
	if uploadedParts.Load() < 2 {
		t.Fatal("expected a multipart upload for the 33 MiB file")
	}
	exe, err := executable()
	if err != nil {
		t.Fatal(err)
	}
	put := exec.Command(exe, "rcat", a.remote("project/from-drive"))
	stop, err := a.configureRclone(put)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	put.Stdin = strings.NewReader("storage")
	if err = put.Run(); err != nil {
		t.Fatal(err)
	}
	waitTestFile(t, filepath.Join(point, "from-drive"), "storage")
	store, err := auth.DefaultStore()
	if err != nil {
		t.Fatal(err)
	}
	old, _, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	next := old
	next.Account.UserID = "bob"
	next.Account.UserUUID = "uuid-bob"
	previous := m.mounts[session.accountKey()]
	if err := previous.hostReady(); err != nil {
		t.Fatalf("active host mount: %v", err)
	}
	if err = m.ChangeAccount(t.Context(), next.Account, func() error {
		if _, err := os.Stat(filepath.Join(point, "from-drive")); !os.IsNotExist(err) {
			t.Fatal("previous drive still available during account change")
		}
		return store.Save(next)
	}); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(point, "from-drive")); !os.IsNotExist(err) {
		t.Fatalf("still mounted: %v", err)
	}
	if runtime.GOOS == "darwin" && !errors.Is(previous.hostReady(), errDetached) {
		t.Fatal("macOS still reports the previous mount as attached")
	}
	if err = m.Ensure(t.Context(), drive.ID); !errors.Is(err, ErrAccountChanged) {
		t.Fatalf("old room after account change: %v", err)
	}
	if err = m.ChangeAccount(t.Context(), old.Account, func() error { return store.Save(old) }); err != nil {
		t.Fatal(err)
	}
	if err = m.Ensure(t.Context(), drive.ID); err != nil {
		t.Fatal(err)
	}
	waitTestFile(t, filepath.Join(point, "from-agent"), content)
	// Rebuild the listing from a fresh mount and the remote object timestamps.
	root, err = m.FilesRoot(t.Context(), session, drive.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	remote, err := session.OpenFiles(t.Context(), drive.ID)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := remote.scanUsage(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	remounted := MountedFiles{Root: root, DirectoryTimes: DirectoryTimes{snapshot.modified}}
	if info, err := root.Stat("folder-upload/empty"); err != nil || !info.IsDir() {
		t.Fatalf("empty uploaded folder after remount: %v, %v", info, err)
	}
	if _, err := root.Stat("canceled.txt"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("canceled upload reappeared after remount: %v", err)
	}
	entries, err := remounted.List(t.Context(), "project")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"empty", "recreate"} {
		var modified time.Time
		for _, entry := range entries {
			if entry.Name == name && entry.IsDir {
				modified = entry.ModTime
			}
		}
		if modified.IsZero() {
			t.Fatalf("directory %q missing or undated after remount", name)
		}
		if modified.Before(created) || modified.After(time.Now()) {
			t.Fatalf("directory %q modified at %v, created at %v", name, modified, created)
		}
	}
}

func serveTestS3(t *testing.T, host string, keys ...string) string {
	t.Helper()
	exe, err := executable()
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	args := []string{"serve", "s3", host, "--addr", addr, "--config", os.DevNull}
	if len(keys) == 0 {
		keys = []string{"test-key,test-secret"}
	}
	for _, key := range keys {
		args = append(args, "--auth-key", key)
	}
	s3 := exec.Command(exe, args...)
	if err = s3.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s3.Process.Kill(); _ = s3.Wait() })
	for deadline := time.Now().Add(5 * time.Second); ; {
		c, e := net.DialTimeout("tcp", addr, 100*time.Millisecond)
		if e == nil {
			c.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("S3 startup failed")
		}
		time.Sleep(50 * time.Millisecond)
	}
	return addr
}

func waitTestFile(t *testing.T, p, content string) {
	t.Helper()
	for deadline := time.Now().Add(12 * time.Second); ; {
		b, e := os.ReadFile(p)
		if e == nil && string(b) == content {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("file did not propagate: %s %v", p, e)
		}
		time.Sleep(120 * time.Millisecond)
	}
}
