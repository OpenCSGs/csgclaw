package driveworkspace

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Requires rclone and the host mount driver. Run with CSGCLAW_TEST_DRIVE_MOUNT=1.
func TestWorkspaceMountReadWrite(t *testing.T) {
	if os.Getenv("CSGCLAW_TEST_DRIVE_MOUNT") != "1" {
		t.Skip("host mount integration disabled")
	}
	login(t, "alice")
	host := t.TempDir()
	if err := os.MkdirAll(filepath.Join(host, "alice", "project"), 0700); err != nil {
		t.Fatal(err)
	}
	addr := serveTestS3(t, host)
	iam := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"user_id":"alice","bucket":"alice","credentials":{"access_key_id":"test-key","secret_access_key":"test-secret"}}`)
	}))
	defer iam.Close()
	t.Setenv("CSGCLAW_DRIVE_IAM_URL", "http://127.0.0.1:1")
	connection := Connection{Address: iam.URL, User: "alice"}
	t.Setenv("CSGCLAW_DRIVE_S3_URL", "http://"+addr)
	dirs, err := Browse(t.Context(), BrowseRequest{Connection: connection, Directory: Directory{"alice", ""}})
	if err != nil || len(dirs.Children) != 1 || dirs.Children[0] != "project" {
		t.Fatalf("browse: %v %v", dirs, err)
	}
	m := new(Manager)
	defer func() {
		if err := m.Close(); err != nil {
			t.Error(err)
		}
	}()
	point := filepath.Join(t.TempDir(), "missing", "nested", "workspace")
	opts := map[string]any{"local_workspace_dir": point, Option: map[string]any{"user_id": "alice", "address": iam.URL, "bucket": "alice", "prefix": "project"}}
	for _, id := range []string{"agent-a", "agent-b"} {
		if err = m.Ensure(t.Context(), id, opts); err != nil {
			t.Fatal(err)
		}
	}
	if err = m.Release(t.Context(), "agent-a"); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(point, "from-agent"), []byte("worker"), 0600); err != nil {
		t.Fatal(err)
	}

	waitTestFile(t, filepath.Join(host, "alice", "project", "from-agent"), "worker")
	a, err := load(t.Context(), connection)
	if err != nil {
		t.Fatal(err)
	}
	exe, err := executable()
	if err != nil {
		t.Fatal(err)
	}
	put := exec.Command(exe, "rcat", "drive:alice/project/from-drive")
	put.Env = a.environment()
	put.Stdin = strings.NewReader("storage")
	if err = put.Run(); err != nil {
		t.Fatal(err)
	}
	waitTestFile(t, filepath.Join(point, "from-drive"), "storage")
	if err = m.Release(t.Context(), "agent-b"); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(point, "from-drive")); !os.IsNotExist(err) {
		t.Fatalf("still mounted: %v", err)
	}
	if err = m.Ensure(t.Context(), "agent-b", opts); err != nil {
		t.Fatal(err)
	}
	waitTestFile(t, filepath.Join(point, "from-agent"), "worker")
}

func serveTestS3(t *testing.T, host string) string {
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
	s3 := exec.Command(exe, "serve", "s3", host, "--addr", addr, "--auth-key", "test-key,test-secret", "--config", os.DevNull)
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
