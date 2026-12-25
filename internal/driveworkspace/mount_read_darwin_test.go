package driveworkspace

import (
	"bytes"
	"crypto/rand"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func TestWorkspaceMountSharesReadCache(t *testing.T) {
	if os.Getenv("CSGCLAW_TEST_DRIVE_MOUNT") != "1" {
		t.Skip("host mount integration disabled")
	}
	login(t, "alice")
	host := t.TempDir()
	const key = "project/sample.bin"
	file := filepath.Join(host, testBucket, key)
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		t.Fatal(err)
	}
	// Exercise two complete 4 MiB chunks and a short final chunk.
	want := make([]byte, (8<<20)+17)
	rand.Read(want)
	if err := os.WriteFile(file, want, 0600); err != nil {
		t.Fatal(err)
	}
	upstream := httputil.NewSingleHostReverseProxy(&url.URL{Scheme: "http", Host: serveTestS3(t, host)})
	var gets atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/"+testBucket+"/"+key {
			gets.Add(1)
		}
		upstream.ServeHTTP(w, r)
	}))
	defer proxy.Close()
	serveDriveInfo(t, proxy.URL)
	session, err := CurrentSession()
	if err != nil {
		t.Fatal(err)
	}
	var m Manager
	defer func() {
		if err := m.Close(); err != nil {
			t.Error(err)
		}
	}()
	ctx := t.Context()
	m.StartPage(ctx)
	page, err := m.FilesRoot(ctx, session, session.DriveID(), false)
	if err != nil || page == nil {
		t.Fatalf("Drive page mount: %v, %v", page, err)
	}
	var download bytes.Buffer
	files := MountedFiles{Root: page}
	if err := files.DownloadFile(ctx, key, &download); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(download.Bytes(), want) {
		t.Fatal("Drive download differs from the stored file")
	}
	// Allow a retry per chunk while catching a new S3 request per NFS read.
	cold := gets.Load()
	if cold == 0 || cold > 6 {
		t.Fatalf("cold download made %d object GETs, want 1 to 6", cold)
	}
	workspace, err := m.FilesRoot(ctx, session, session.DriveID(), true)
	if err != nil || workspace != page {
		t.Fatalf("workspace did not reuse the Drive page mount: %v", err)
	}
	got, err := workspace.ReadFile(key)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("workspace read differs from the stored file")
	}
	if extra := gets.Load() - cold; extra != 0 {
		t.Fatalf("workspace reread made %d extra object GETs", extra)
	}
}
