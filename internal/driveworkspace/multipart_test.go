package driveworkspace

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

func TestMultipartResumeAndCleanup(t *testing.T) {
	const id = "0123456789abcdef0123456789abcdef"
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.Mkdir("project", 0700); err != nil {
		t.Fatal(err)
	}
	files := MountedFiles{Root: root}
	var requests []string
	var mu sync.Mutex
	var published bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		q := r.URL.Query()
		if r.URL.Path != "/bucket/project/report.bin" {
			t.Errorf("unexpected target %s", r.URL.Path)
		}
		if r.Method == "HEAD" {
			if !published {
				w.WriteHeader(404)
				return
			}
			w.Header().Set("Content-Length", fmt.Sprint(UploadPartSize+4))
			w.Header().Set("X-Amz-Meta-Csgclaw-Upload", id)
			return
		}
		requests = append(requests, r.Method+q.Get("partNumber"))
		if q.Has("uploads") {
			if r.Header.Get("X-Amz-Meta-Csgclaw-Upload") != id {
				t.Error("missing upload marker")
			}
			fmt.Fprint(w, "<InitiateMultipartUploadResult><UploadId>opaque</UploadId></InitiateMultipartUploadResult>")
			return
		}
		if q.Get("uploadId") != "opaque" {
			t.Error("upload ID changed")
		}
		switch r.Method {
		case "PUT":
			n, _ := io.Copy(io.Discard, r.Body)
			if (q.Get("partNumber") == "1" && n != UploadPartSize) || (q.Get("partNumber") == "2" && n != 4) {
				t.Errorf("incorrect part length %d", n)
			}
			w.Header().Set("ETag", "part-"+q.Get("partNumber"))
		case "POST":
			body, _ := io.ReadAll(r.Body)
			if r.Header.Get("If-None-Match") != "*" || !bytes.Contains(body, []byte("part-1")) || !bytes.Contains(body, []byte("part-2")) {
				t.Errorf("incomplete publication: %s", body)
			}
			published = true
			fmt.Fprint(w, "<CompleteMultipartUploadResult><ETag>result</ETag></CompleteMultipartUploadResult>")
		case "DELETE":
			w.WriteHeader(204)
		default:
			t.Errorf("unexpected operation %s", r.Method)
		}
	}))
	defer server.Close()
	dir := t.TempDir()
	spec := UploadSpec{Path: "project/report.bin", Size: UploadPartSize + 4}
	// Recreate the client for each call. The journal is the only shared state.
	run := func(action string, number int, data []byte, want error) UploadProgress {
		t.Helper()
		client := s3.New(s3.Options{Region: "test", UsePathStyle: true, BaseEndpoint: &server.URL, Credentials: aws.AnonymousCredentials{}})
		store := multipartStore{client, "bucket", dir}
		result, err := store.run(context.Background(), files, MultipartRequest{ID: id, Action: action, Spec: spec, Number: number, Body: bytes.NewReader(data)})
		if !errors.Is(err, want) {
			t.Fatalf("%s %d: got %v, want %v", action, number, err, want)
		}
		return result
	}
	spec.Path = "../bad"
	run("start", 0, nil, ErrFilePath)
	spec.Path = "project/report.bin"
	run("part", 1, nil, ErrUploadExpired)
	run("start", 0, nil, nil)
	run("part", 2, []byte("last"), ErrFilePath)
	run("part", 1, nil, ErrFilePath)
	first := make([]byte, UploadPartSize)
	if got := run("part", 1, first, nil); got.Offset != UploadPartSize {
		t.Fatal(got)
	}
	run("complete", 0, nil, ErrFilePath)
	spec.Size++
	run("start", 0, nil, ErrUploadChanged)
	spec.Size--
	if got := run("start", 0, nil, nil); len(got.Digests) != 1 || got.Offset != UploadPartSize || got.Done {
		t.Fatal(got)
	}
	run("part", 1, first, nil)
	first[1] = 1
	run("part", 1, first, ErrUploadChanged)
	run("part", 2, []byte("last"), nil)
	if err := root.WriteFile(spec.Path, []byte("concurrent writer"), 0600); err != nil {
		t.Fatal(err)
	}
	run("complete", 0, nil, ErrFileExists)
	if err := root.Remove(spec.Path); err != nil {
		t.Fatal(err)
	}
	// Replaying a lost response must not publish twice.
	journal := filepath.Join(dir, id+".json")
	before, _ := os.ReadFile(journal)
	if got := run("complete", 0, nil, nil); !got.Done || got.Offset != spec.Size {
		t.Fatal(got)
	}
	if err := os.WriteFile(journal, before, 0600); err != nil {
		t.Fatal(err)
	}
	run("complete", 0, nil, nil)
	run("cancel", 0, nil, nil)
	mu.Lock()
	published = false
	mu.Unlock()
	run("start", 0, nil, nil)
	run("cancel", 0, nil, nil)
	run("cancel", 0, nil, nil)
	if _, err := os.Stat(journal); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("cleanup did not remove journal")
	}
	mu.Lock()
	defer mu.Unlock()
	if got := strings.Join(requests, " "); got != "POST PUT1 PUT2 POST POST DELETE" {
		t.Fatal(got)
	}
}
