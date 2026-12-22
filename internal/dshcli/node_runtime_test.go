package dshcli

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type httpDoFunc func(*http.Request) (*http.Response, error)

func (f httpDoFunc) Do(request *http.Request) (*http.Response, error) {
	return f(request)
}

func TestInstallManagedNodeDownloadsAndVerifiesOfficialArchiveShape(t *testing.T) {
	const filename = "node-v24.21.0-linux-x64.tar.gz"
	archive := testNodeArchive(t, map[string]struct {
		mode    int64
		content string
	}{
		"node-v24.21.0-linux-x64/bin/node":                                       {mode: 0o755, content: "node"},
		"node-v24.21.0-linux-x64/lib/node_modules/npm/bin/npm-cli.js":            {mode: 0o644, content: "npm"},
		"node-v24.21.0-linux-x64/lib/node_modules/npm/package.json":              {mode: 0o644, content: "{}"},
		"node-v24.21.0-linux-x64/lib/node_modules/npm/node_modules/.placeholder": {mode: 0o644, content: ""},
	})
	checksum := sha256.Sum256(archive)
	manifest := []byte(fmt.Sprintf("%x  %s\n", checksum, filename))
	client := httpDoFunc(func(request *http.Request) (*http.Response, error) {
		var body []byte
		switch filepath.Base(request.URL.Path) {
		case "SHASUMS256.txt":
			body = manifest
		case filename:
			body = archive
		default:
			return nil, fmt.Errorf("unexpected URL %s", request.URL)
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Status:     "200 OK",
			Body:       io.NopCloser(bytes.NewReader(body)),
			Header:     make(http.Header),
			Request:    request,
		}, nil
	})
	installRoot := t.TempDir()
	installer := Installer{
		HTTPClient:     client,
		NodeReleaseURL: "https://node.test/latest-v24.x",
		GOOS:           "linux",
		GOARCH:         "amd64",
		Run: func(_ context.Context, path string, args ...string) ([]byte, error) {
			if filepath.Base(path) != "node" || len(args) != 1 || args[0] != "--version" {
				return nil, fmt.Errorf("unexpected command %s %v", path, args)
			}
			return []byte("v24.21.0"), nil
		},
	}
	runtime, err := installer.installManagedNode(context.Background(), installRoot, nil)
	if err != nil {
		t.Fatalf("installManagedNode() error = %v", err)
	}
	if runtime.NodePath != filepath.Join(installRoot, "node-v24.21.0-linux-amd64", "bin", "node") ||
		runtime.NPMCLI != filepath.Join(installRoot, "node-v24.21.0-linux-amd64", "lib", "node_modules", "npm", "bin", "npm-cli.js") {
		t.Fatalf("managed runtime = %+v", runtime)
	}
	for _, path := range []string{runtime.NodePath, runtime.NPMCLI} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("managed runtime file %s: %v", path, err)
		}
	}
}

func TestInstallManagedNodePrefersDomesticMirrorAndFallsBackToOfficial(t *testing.T) {
	const filename = "node-v24.21.0-linux-x64.tar.gz"
	archive := testNodeArchive(t, map[string]struct {
		mode    int64
		content string
	}{
		"node-v24.21.0-linux-x64/bin/node":                            {mode: 0o755, content: "node"},
		"node-v24.21.0-linux-x64/lib/node_modules/npm/bin/npm-cli.js": {mode: 0o644, content: "npm"},
	})
	checksum := sha256.Sum256(archive)
	manifest := []byte(fmt.Sprintf("%x  %s\n", checksum, filename))
	var requests []string
	client := httpDoFunc(func(request *http.Request) (*http.Response, error) {
		requests = append(requests, request.URL.String())
		if strings.HasPrefix(request.URL.String(), DefaultNodeMirrorURL+"/") {
			return &http.Response{
				StatusCode: http.StatusBadGateway,
				Status:     "502 Bad Gateway",
				Body:       io.NopCloser(strings.NewReader("mirror unavailable")),
				Header:     make(http.Header),
				Request:    request,
			}, nil
		}
		var body []byte
		switch filepath.Base(request.URL.Path) {
		case "SHASUMS256.txt":
			body = manifest
		case filename:
			body = archive
		default:
			return nil, fmt.Errorf("unexpected URL %s", request.URL)
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Status:     "200 OK",
			Body:       io.NopCloser(bytes.NewReader(body)),
			Header:     make(http.Header),
			Request:    request,
		}, nil
	})
	installer := Installer{
		HTTPClient: client,
		GOOS:       "linux",
		GOARCH:     "amd64",
		Run: func(_ context.Context, path string, args ...string) ([]byte, error) {
			if filepath.Base(path) != "node" || len(args) != 1 || args[0] != "--version" {
				return nil, fmt.Errorf("unexpected command %s %v", path, args)
			}
			return []byte("v24.21.0"), nil
		},
	}
	managed, err := installer.installManagedNode(context.Background(), t.TempDir(), nil)
	if err != nil {
		t.Fatalf("installManagedNode() error = %v", err)
	}
	if managed.Version != "" {
		t.Fatalf("managed runtime version = %q, want validation to remain external", managed.Version)
	}
	wantRequests := []string{
		DefaultNodeMirrorURL + "/SHASUMS256.txt",
		OfficialNodeReleaseURL + "/SHASUMS256.txt",
		OfficialNodeReleaseURL + "/" + filename,
	}
	if len(requests) != len(wantRequests) {
		t.Fatalf("requests = %q, want %q", requests, wantRequests)
	}
	for index := range wantRequests {
		if requests[index] != wantRequests[index] {
			t.Fatalf("requests[%d] = %q, want %q", index, requests[index], wantRequests[index])
		}
	}
}

func TestDownloadNodeArchiveRejectsChecksumMismatch(t *testing.T) {
	client := httpDoFunc(func(request *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Status:     "200 OK",
			Body:       io.NopCloser(bytes.NewReader([]byte("not the expected archive"))),
			Header:     make(http.Header),
			Request:    request,
		}, nil
	})
	err := (Installer{HTTPClient: client}).downloadNodeArchive(
		context.Background(),
		"https://node.test/node.tar.gz",
		filepath.Join(t.TempDir(), "node.tar.gz"),
		sha256.Sum256([]byte("expected")),
	)
	if err == nil {
		t.Fatal("downloadNodeArchive() error = nil, want checksum mismatch")
	}
}

func testNodeArchive(t *testing.T, files map[string]struct {
	mode    int64
	content string
}) []byte {
	t.Helper()
	var output bytes.Buffer
	gzipWriter := gzip.NewWriter(&output)
	tarWriter := tar.NewWriter(gzipWriter)
	for name, file := range files {
		contents := []byte(file.content)
		if err := tarWriter.WriteHeader(&tar.Header{Name: name, Mode: file.mode, Size: int64(len(contents)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tarWriter.Write(contents); err != nil {
			t.Fatal(err)
		}
	}
	if err := tarWriter.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gzipWriter.Close(); err != nil {
		t.Fatal(err)
	}
	return output.Bytes()
}

func TestSelectNodeReleaseRespectsEnginesRange(t *testing.T) {
	const platform = "linux-x64"
	manifest := fmt.Sprintf(
		"%x  node-v24.9.0-%s.tar.gz\n%x  node-v24.22.3-%s.tar.gz\n%x  node-v26.0.0-%s.tar.gz\n",
		sha256.Sum256([]byte("a")), platform,
		sha256.Sum256([]byte("b")), platform,
		sha256.Sum256([]byte("c")), platform,
	)
	requirement, err := parseNodeRange("^24.22.3 || >=26.13.1")
	if err != nil {
		t.Fatalf("parseNodeRange() error = %v", err)
	}
	release, err := selectNodeRelease(manifest, "linux", "amd64", requirement)
	if err != nil {
		t.Fatalf("selectNodeRelease() error = %v", err)
	}
	if release.Version != "24.22.3" {
		t.Fatalf("selected version = %q, want 24.22.3", release.Version)
	}

	if _, err := selectNodeRelease(manifest, "linux", "amd64", mustNodeRange(t, ">=26.13.1")); err == nil ||
		!strings.Contains(err.Error(), ">=26.13.1") || !strings.Contains(err.Error(), "24.22.3") {
		t.Fatalf("selectNodeRelease() error = %v, want unsatisfied range listing available releases", err)
	}
}

func TestNodeReleaseURLsFollowEnginesMajors(t *testing.T) {
	installer := Installer{nodeRequirements: mustNodeRange(t, "^24.22.3 || >=26.13.1")}
	urls := installer.nodeReleaseURLs()
	want := []string{
		NodeMirrorBaseURL + "/latest-v26.x",
		NodeMirrorBaseURL + "/latest-v24.x",
		OfficialNodeDistURL + "/latest-v26.x",
		OfficialNodeDistURL + "/latest-v24.x",
	}
	if len(urls) != len(want) {
		t.Fatalf("nodeReleaseURLs() = %q, want %q", urls, want)
	}
	for index := range want {
		if urls[index] != want[index] {
			t.Fatalf("nodeReleaseURLs()[%d] = %q, want %q", index, urls[index], want[index])
		}
	}
}

func TestNodeEnginesLookupFailureIsNotSilentlyFallback(t *testing.T) {
	for _, test := range []struct {
		name   string
		output string
		err    error
	}{
		{name: "registry error", err: errors.New("registry unreachable")},
		{name: "malformed metadata", output: "not json"},
		{name: "missing engines", output: `{}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			installer := Installer{
				LookPath: func(name string) (string, error) { return "/test/bin/" + name, nil },
				Run: func(context.Context, string, ...string) ([]byte, error) {
					return []byte(test.output), test.err
				},
			}
			if _, err := installer.resolveNodeEnginesRange(context.Background(), "pkg@1.2.3", "https://registry.example"); err == nil ||
				!errors.Is(err, ErrNodeUnsupported) {
				t.Fatalf("resolveNodeEnginesRange() error = %v, want ErrNodeUnsupported", err)
			}
		})
	}
}

func TestManagedNodeInstallUsesEnginesRange(t *testing.T) {
	const filename = "node-v24.22.3-linux-x64.tar.gz"
	archive := testNodeArchive(t, map[string]struct {
		mode    int64
		content string
	}{
		"node-v24.22.3-linux-x64/bin/node":                            {mode: 0o755, content: "node"},
		"node-v24.22.3-linux-x64/lib/node_modules/npm/bin/npm-cli.js": {mode: 0o644, content: "npm"},
	})
	manifest := []byte(fmt.Sprintf("%x  node-v24.9.0-linux-x64.tar.gz\n%x  %s\n",
		sha256.Sum256([]byte("old")), sha256.Sum256(archive), filename))
	var downloaded []string
	client := httpDoFunc(func(request *http.Request) (*http.Response, error) {
		var body []byte
		switch filepath.Base(request.URL.Path) {
		case "SHASUMS256.txt":
			body = manifest
		case filename:
			downloaded = append(downloaded, filename)
			body = archive
		default:
			return nil, fmt.Errorf("unexpected URL %s", request.URL)
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Status:     "200 OK",
			Body:       io.NopCloser(bytes.NewReader(body)),
			Header:     make(http.Header),
			Request:    request,
		}, nil
	})
	installer := Installer{
		HTTPClient:       client,
		NodeReleaseURL:   "https://node.test/latest-v24.x",
		GOOS:             "linux",
		GOARCH:           "amd64",
		nodeRequirements: mustNodeRange(t, "^24.22.3"),
		Run: func(_ context.Context, path string, args ...string) ([]byte, error) {
			if filepath.Base(path) != "node" || len(args) != 1 || args[0] != "--version" {
				return nil, fmt.Errorf("unexpected command %s %v", path, args)
			}
			return []byte("v24.22.3"), nil
		},
	}
	installRoot := t.TempDir()
	managed, err := installer.installManagedNode(context.Background(), installRoot, nil)
	if err != nil {
		t.Fatalf("installManagedNode() error = %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(installRoot, "node-v24.22.3-linux-amd64", "bin", "node")); statErr != nil {
		t.Fatalf("managed Node.js 24.22.3 was not extracted: %v", statErr)
	}
	if _, statErr := os.Stat(filepath.Join(installRoot, "node-v24.9.0-linux-x64")); !os.IsNotExist(statErr) {
		t.Fatalf("unsatisfying Node.js 24.9.0 must not be extracted: %v", statErr)
	}
	if managed.NodePath == "" {
		t.Fatalf("managed runtime = %+v, want a resolved Node.js path", managed)
	}
	if len(downloaded) != 1 || downloaded[0] != filename {
		t.Fatalf("downloaded = %q, want %q", downloaded, filename)
	}
}

func mustNodeRange(t *testing.T, spec string) nodeRange {
	t.Helper()
	requirement, err := parseNodeRange(spec)
	if err != nil {
		t.Fatalf("parseNodeRange(%q) error = %v", spec, err)
	}
	return requirement
}
