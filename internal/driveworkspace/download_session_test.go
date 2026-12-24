package driveworkspace

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

func TestDownloadSessionResume(t *testing.T) {
	const id = "0123456789abcdef0123456789abcdef"
	data := bytes.Repeat([]byte{73}, int(DownloadPartSize)+3)
	var mu sync.Mutex
	tag := `"first"`
	var ranges []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Query().Get("list-type") == "2" {
			if r.URL.Query().Get("prefix") != "docs/" {
				t.Error("unscoped list")
			}
			fmt.Fprintf(w, `<ListBucketResult><Contents><Key>docs/nested/notes.bin</Key><ETag>%s</ETag><Size>%d</Size></Contents><Contents><Key>docs/empty/</Key><Size>0</Size></Contents></ListBucketResult>`, tag, len(data))
			return
		}
		if r.URL.Path != "/bucket/docs/nested/notes.bin" {
			t.Error(r.URL.Path)
		}
		if r.Method == http.MethodGet {
			ranges = append(ranges, r.Header.Get("Range"))
			if r.Header.Get("If-Match") != tag {
				w.WriteHeader(412)
				return
			}
		}
		w.Header().Set("ETag", tag)
		http.ServeContent(w, r, "notes.bin", time.Time{}, bytes.NewReader(data))
	}))
	defer server.Close()
	root := t.TempDir()
	req := DownloadRequest{ID: id, Path: "docs/nested/notes.bin"}
	var body bytes.Buffer
	run := func(op string, want error) DownloadProgress {
		body.Reset()
		req.WritePart = func(_ DownloadProgress, data []byte) error { _, err := body.Write(data); return err }
		t.Helper()
		client := s3.New(s3.Options{Region: "test", UsePathStyle: true, BaseEndpoint: &server.URL, Credentials: aws.AnonymousCredentials{}})
		store := downloadStore{client: client, bucket: "bucket", root: root}
		req.Action = op
		got, err := store.run(context.Background(), req)
		if !errors.Is(err, want) {
			t.Fatalf("%s: %v, want %v", op, err, want)
		}
		return got
	}
	req.Version = run("start", nil).Version
	req.End = DownloadPartSize
	run("part", ErrFilePath)
	req.End--
	if run("part", nil); !bytes.Equal(body.Bytes(), data[:DownloadPartSize]) {
		t.Fatal("first range")
	}
	if got := run("start", nil); got.Version != req.Version {
		t.Fatal("snapshot changed")
	}
	req.Offset, req.End = DownloadPartSize, int64(len(data))-1
	if run("part", nil); !bytes.Equal(body.Bytes(), data[DownloadPartSize:]) {
		t.Fatal("resumed tail")
	}
	mu.Lock()
	if !slices.Equal(ranges, []string{"bytes=0-8388607", "bytes=8388608-8388610"}) {
		t.Error(ranges)
	}
	tag = `"changed"`
	mu.Unlock()
	run("part", ErrDownloadChanged)
	run("start", ErrDownloadChanged)
	run("cancel", nil)
	run("cancel", nil)
	run("part", ErrDownloadExpired)
	req = DownloadRequest{ID: id, Path: "docs", IsDir: true}
	req.Version = run("start", nil).Version
	if got := run("prepare", nil); got.Prepared != DownloadPartSize || !got.Preparing {
		t.Fatal(got.Prepared)
	}
	if got := run("start", nil); got.Prepared != DownloadPartSize {
		t.Fatal("lost partial archive")
	}
	run("prepare", nil)
	ready := run("prepare", nil)
	if ready.Preparing || ready.Size <= 0 || ready.Prepared != 0 {
		t.Fatal(ready)
	}
	req.End = ready.Size / 2
	run("part", nil)
	first := bytes.Clone(body.Bytes())
	run("start", nil)
	req.Offset, req.End = req.End+1, ready.Size-1
	run("part", nil)
	last := body.Bytes()
	archive, err := zip.NewReader(bytes.NewReader(append(first, last...)), ready.Size)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range archive.File {
		names = append(names, f.Name)
		if f.FileInfo().IsDir() {
			continue
		}
		reader, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(reader)
		reader.Close()
		if err != nil || !bytes.Equal(data, b) {
			t.Fatal("wrong ZIP member")
		}
	}
	if strings.Join(names, ",") != "docs/,docs/empty/,docs/nested/,docs/nested/notes.bin" {
		t.Fatal(names)
	}
	mu.Lock()
	if !slices.Equal(ranges[3:], []string{"bytes=0-8388607", "bytes=8388608-8388610"}) {
		t.Error("repeated archive fetch", ranges)
	}
	tag = `"replacement"`
	mu.Unlock()
	run("start", ErrDownloadChanged)
	run("cancel", nil)
	if _, err := os.Stat(filepath.Join(root, id)); !os.IsNotExist(err) {
		t.Fatal("archive still present")
	}
	req = DownloadRequest{ID: id, Path: "docs", IsDir: true}
	run("start", nil)
	then := time.Now().Add(-25 * time.Hour)
	if err := os.Chtimes(filepath.Join(root, id), then, then); err != nil {
		t.Fatal(err)
	}
	req.ID = strings.Repeat("e", 32)
	run("start", nil)
	if _, err := os.Stat(filepath.Join(root, id)); !os.IsNotExist(err) {
		t.Fatal("expired cache still present")
	}
	req.ID = "../invalid"
	run("cancel", ErrFilePath)
}

func TestDownloadSessionMountedResume(t *testing.T) {
	const key = "project/file.bin"
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.MkdirAll("project/empty", 0700); err != nil {
		t.Fatal(err)
	}
	data := bytes.Repeat([]byte{75}, int(DownloadPartSize)+3)
	if err := root.WriteFile(key, data, 0600); err != nil {
		t.Fatal(err)
	}
	mounted := root
	store := downloadStore{root: t.TempDir(), resolveMount: func() (*os.Root, error) { return mounted, nil }}
	req := DownloadRequest{Path: key, ID: strings.Repeat("d", 32)}
	var body bytes.Buffer
	run := func(op string, want error) DownloadProgress {
		body.Reset()
		req.WritePart = func(_ DownloadProgress, data []byte) error { _, err := body.Write(data); return err }
		t.Helper()
		req.Action = op
		result, err := store.run(t.Context(), req)
		if !errors.Is(err, want) {
			t.Fatalf("%s: got %v, want %v", op, err, want)
		}
		return result
	}
	req.Version = run("start", nil).Version
	req.End = DownloadPartSize - 1
	if run("part", nil); !bytes.Equal(body.Bytes(), data[:DownloadPartSize]) {
		t.Fatal("wrong first range")
	}
	mounted = nil
	run("part", ErrFileTransfer)
	run("start", ErrFileTransfer)
	mounted, err = os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer mounted.Close()
	req.Offset, req.End = DownloadPartSize, int64(len(data))-1
	if run("start", nil).Version != req.Version {
		t.Fatal("changed on remount")
	}
	if run("part", nil); !bytes.Equal(body.Bytes(), data[DownloadPartSize:]) {
		t.Fatal("resume after remount")
	}
	then := time.Now().Add(-time.Hour)
	if err := root.Chtimes(key, then, then); err != nil {
		t.Fatal(err)
	}
	run("part", ErrDownloadChanged)
	run("start", ErrDownloadChanged)
	run("cancel", nil)

	req = DownloadRequest{Path: "project", IsDir: true, ID: req.ID}
	req.Version = run("start", nil).Version
	if run("prepare", nil).Prepared != DownloadPartSize || run("start", nil).Prepared != DownloadPartSize {
		t.Fatal("lost ZIP checkpoint")
	}
	run("prepare", nil)
	req.End = run("prepare", nil).Size - 1
	run("part", nil)
	buf := body.Bytes()
	z, err := zip.NewReader(bytes.NewReader(buf), int64(len(buf)))
	if err != nil {
		t.Fatal(err)
	}
	if len(z.File) != 3 || z.File[1].Name != "project/empty/" || z.File[2].Name != key {
		t.Fatal("unexpected ZIP members")
	}
	r, err := z.File[2].Open()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if got, err := io.ReadAll(r); err != nil || !bytes.Equal(got, data) {
		t.Fatal("wrong ZIP contents", err)
	}
	if err := root.WriteFile("project/new", nil, 0600); err != nil {
		t.Fatal(err)
	}
	run("start", ErrDownloadChanged)
	mounted = nil
	run("cancel", nil)
}

func TestDownloadRangeStreamsBeforeEOF(t *testing.T) {
	const block = 64 << 10
	input := bytes.NewReader(bytes.Repeat([]byte("a"), block+3))
	var received []int
	err := streamRange(t.Context(), input, block+3, ErrFileTransfer, func(data []byte) error {
		if len(received) == 0 && input.Len() != 3 {
			t.Fatalf("first update waited for %d bytes", block+3-input.Len())
		}
		received = append(received, len(data))
		return nil
	})
	if err != nil || !slices.Equal(received, []int{block, 3}) {
		t.Fatal(received, err)
	}
	input.Seek(0, io.SeekStart)
	n := 0
	err = streamRange(t.Context(), input, block+4, ErrFileTransfer, func(data []byte) error { n += len(data); return nil })
	if !errors.Is(err, ErrFileTransfer) || n != block {
		t.Fatalf("short stream wrote %d: %v", n, err)
	}
	input.Seek(0, io.SeekStart)
	err = streamRange(t.Context(), input, block+3, ErrFileTransfer, func(data []byte) error { return context.Canceled })
	if !errors.Is(err, context.Canceled) || input.Len() != 3 {
		t.Fatal("read past cancellation", err)
	}
}

func TestMountedRangeStopsWhenFileChanges(t *testing.T) {
	const size = 3 << 20
	const key = "item.bin"
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.WriteFile(key, make([]byte, size), 0600); err != nil {
		t.Fatal(err)
	}
	mounted := MountedFiles{Root: root}
	plan := downloadPlan{Path: key}
	if err := mounted.snapshotDownload(t.Context(), &plan); err != nil {
		t.Fatal(err)
	}
	var received int
	err = mounted.readDownloadRange(t.Context(), plan.Entries[0], 0, size-1, func(data []byte) error {
		received += len(data)
		stamp := time.Now().Add(-time.Hour)
		return root.Chtimes(key, stamp, stamp)
	})
	if !errors.Is(err, ErrDownloadChanged) || received != 64<<10 {
		t.Fatalf("received %d: %v", received, err)
	}
}
