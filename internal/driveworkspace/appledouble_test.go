package driveworkspace

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"slices"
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

func sidecarFiles() map[string][]byte {
	invalid := appleDoubleFixture()
	binary.BigEndian.PutUint32(invalid[34:], 27) // Extends one byte past the file.
	return map[string][]byte{
		"readme": []byte("readme"), ".config": []byte("ok"),
		"._readme": appleDoubleFixture(), "._ordinary": bytes.Repeat([]byte("data"), 16),
		"._truncated": appleDoubleFixture()[:26], "._invalid": invalid,
	}
}

func TestAppleDoubleEntryBounds(t *testing.T) {
	// The third descriptor is outside the initial range request.
	data := appleDoubleFixture()
	binary.BigEndian.PutUint16(data[24:], 3)
	for i, id := range []uint32{9, 2, 3} {
		entry := data[26+i*12:]
		binary.BigEndian.PutUint32(entry, id)
		binary.BigEndian.PutUint32(entry[4:], uint32(62+i))
		binary.BigEndian.PutUint32(entry[8:], 1)
	}
	data = append(data, 'x')
	for _, tc := range []struct {
		name           string
		size           int64
		offset, length uint32
		valid          bool
	}{
		{"complete", 65, 64, 1, true},
		{"incomplete table", 61, 64, 1, false},
		{"inside table", 65, 60, 1, false},
		{"past end", 65, 64, 2, false},
		{"overflow", 65, 0xfffffff0, 32, false},
	} {
		binary.BigEndian.PutUint32(data[54:], tc.offset)
		binary.BigEndian.PutUint32(data[58:], tc.length)
		if got, err := isAppleDouble(bytes.NewReader(data), tc.size); err != nil || got != tc.valid {
			t.Errorf("%s: got %v, %v", tc.name, got, err)
		}
	}
	if valid, err := isAppleDouble(bytes.NewReader(data[:50]), 65); valid || !errors.Is(err, io.EOF) {
		t.Errorf("incomplete range response: %v, %v", valid, err)
	}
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
	for _, name := range []string{"docs/.config", "docs/._ordinary", "docs/readme", "docs/._truncated", "docs/._invalid"} {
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
	for name, body := range sidecarFiles() {
		if err := root.WriteFile("docs/"+name, body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	checkSidecarDownload(t, MountedFiles{Root: root})
}

func TestUsageChecksAppleDoubleByContentAndETag(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") != "bytes=0-49" {
			t.Error("expected a header range request")
		}
		calls.Add(1)
		body := sidecarFiles()[path.Base(r.URL.Path)]
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(body))
	}))
	defer server.Close()
	client := s3.New(s3.Options{Region: "us-east-1", BaseEndpoint: aws.String(server.URL), UsePathStyle: true, Credentials: aws.AnonymousCredentials{}})
	now := time.Now()
	metadata := driveObject("docs/._readme", 64, now.Add(time.Hour))
	ordinary := driveObject("docs/._ordinary", 64, now)
	invalid := driveObject("docs/._invalid", 64, now)
	truncated := driveObject("docs/._truncated", 26, now)
	metadata.ETag = aws.String("etag1")
	ordinary.ETag = aws.String("etag2")
	invalid.ETag = aws.String("invalid")
	var previous *usageSnapshot
	for i, want := range []int32{3, 3, 4} {
		if i == 2 {
			ordinary.ETag = aws.String("etag3")
		}
		list := objectPage(metadata, ordinary, invalid, truncated, driveObject("docs/readme", 1, now))
		s, err := readUsage(t.Context(), list, testBucket, sidecarScanner{client: client, previous: previous})
		if err != nil {
			t.Fatal(err)
		}
		const wantBytes = 64 + 64 + 26 + 1
		if s.total != wantBytes || s.children["."]["docs"] != wantBytes || len(s.files) != 5 || !s.modified["docs"].Equal(now) || calls.Load() != want {
			t.Fatalf("size=%d files=%v time=%v range requests=%d want=%d", s.total, s.files, s.modified, calls.Load(), want)
		}
		previous = s
	}
}

func TestUsageKeepsImplicitSidecarDirectories(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(appleDoubleFixture()))
	}))
	defer server.Close()
	client := s3.New(s3.Options{Region: "us-east-1", BaseEndpoint: aws.String(server.URL), UsePathStyle: true, Credentials: aws.AnonymousCredentials{}})
	list := objectPage(driveObject("alpha/sub/._gone.txt", 64, time.Now()))
	s, err := readUsage(t.Context(), list, testBucket, sidecarScanner{client: client})
	if err != nil {
		t.Fatal(err)
	}
	if size, ok := s.children["."]["alpha"]; !ok || size != 0 || s.total != 0 || len(s.modified) != 0 {
		t.Fatalf("sidecar-only prefix: %+v", s)
	}
	if size, ok := s.children["alpha"]["sub"]; !ok || size != 0 {
		t.Fatal(s.children)
	}
	cache := cachedSearch(s)
	for _, hide := range []bool{true, false} {
		result, err := cache.Search(t.Context(), &Files{}, "sub", 0, hide)
		if err != nil || !slices.Equal(result.Entries, []EntryRef{{"alpha/sub", true}}) {
			t.Fatalf("hide hidden = %v: %v, %v", hide, result, err)
		}
	}
}
