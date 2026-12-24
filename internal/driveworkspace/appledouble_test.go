package driveworkspace

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

func appleDoubleFixture() []byte {
	data := make([]byte, 64)
	binary.BigEndian.PutUint32(data, 0x00051607)
	binary.BigEndian.PutUint32(data[4:], 0x00020000)
	binary.BigEndian.PutUint16(data[24:], 1)
	binary.BigEndian.PutUint32(data[26:], 9)
	binary.BigEndian.PutUint32(data[30:], 38)
	binary.BigEndian.PutUint32(data[34:], 26)
	return data
}

func checkSidecarDownload(t *testing.T, source DownloadSource) {
	t.Helper()
	var out bytes.Buffer
	if _, _, err := WriteDownload(t.Context(), source, "", []DownloadEntry{{Name: "docs", IsDir: true}}, &out); err != nil {
		t.Fatal(err)
	}
	archive, err := zip.NewReader(bytes.NewReader(out.Bytes()), int64(out.Len()))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"docs/.config", "docs/._ordinary", "docs/readme"} {
		f, err := archive.Open(name)
		if err != nil {
			t.Errorf("expected %s: %v", name, err)
			continue
		}
		f.Close()
	}
	if _, err := archive.Open("docs/._readme"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("AppleDouble found in folder ZIP: %v", err)
	}
	out.Reset()
	if _, _, err := WriteDownload(t.Context(), source, "docs", []DownloadEntry{{Name: "._readme"}}, &out); err != nil || !bytes.Equal(out.Bytes(), appleDoubleFixture()) {
		t.Fatalf("explicit metadata download: %v", err)
	}
}

func TestAppleDoubleDownloads(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.Mkdir("docs", 0700); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string][]byte{"readme": []byte("readme"), ".config": []byte("ok"), "._readme": appleDoubleFixture(), "._ordinary": bytes.Repeat([]byte("data"), 16)} {
		if err := root.WriteFile("docs/"+name, body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	checkSidecarDownload(t, MountedFiles{Root: root})
}

func TestUsageChecksAppleDoubleByContentAndETag(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") != "bytes=0-25" {
			t.Error("expected a header range request")
		}
		calls.Add(1)
		w.Header().Set("Content-Range", "bytes 0-25/64")
		w.WriteHeader(http.StatusPartialContent)
		if r.URL.Path == "/"+testBucket+"/docs/._readme" {
			w.Write(appleDoubleFixture()[:26])
		} else {
			w.Write(make([]byte, 26))
		}
	}))
	defer server.Close()
	client := s3.New(s3.Options{Region: "us-east-1", BaseEndpoint: aws.String(server.URL), UsePathStyle: true, Credentials: aws.AnonymousCredentials{}})
	now := time.Now()
	metadata := driveObject("docs/._readme", 64, now.Add(time.Hour))
	ordinary := driveObject("docs/._ordinary", 64, now)
	metadata.ETag = aws.String("etag1")
	ordinary.ETag = aws.String("etag2")
	var previous *usageSnapshot
	for i, want := range []int32{2, 2, 3} {
		if i == 2 {
			ordinary.ETag = aws.String("etag3")
		}
		list := objectPage(metadata, ordinary, driveObject("docs/readme", 1, now))
		s, err := readUsage(t.Context(), list, testBucket, sidecarScanner{client: client, previous: previous})
		if err != nil {
			t.Fatal(err)
		}
		if s.total != 65 || s.children["."]["docs"] != 65 || len(s.files) != 3 || !s.modified["docs"].Equal(now) || calls.Load() != want {
			t.Fatalf("size=%d files=%v time=%v range requests=%d want=%d", s.total, s.files, s.modified, calls.Load(), want)
		}
		previous = s
	}
}
