package connectorcli

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func skillArchive(t *testing.T, name string, kind byte) []byte {
	t.Helper()
	var data bytes.Buffer
	gz := gzip.NewWriter(&data)
	tw := tar.NewWriter(gz)
	body := []byte("---\nname: lark-test\ndescription: Test skill\n---\nOfficial test instructions\n")
	if kind != tar.TypeReg {
		body = nil
	}
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0600, Typeflag: kind, Size: int64(len(body)), Linkname: "/tmp/unrelated"}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}
func TestDownloadChecksIntegrityAndSize(t *testing.T) {
	body := []byte("official archive")
	sum := sha256.Sum256(body)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(body) }))
	defer server.Close()
	installer := Installer{Client: server.Client()}
	for _, tc := range []struct {
		name, digest string
		limit        int64
		ok           bool
	}{{"valid", hex.EncodeToString(sum[:]), 1024, true}, {"checksum", "invalid", 1024, false}, {"size", hex.EncodeToString(sum[:]), 2, false}} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := installer.download(context.Background(), server.URL, tc.digest, tc.limit)
			if (err == nil) != tc.ok {
				t.Fatalf("error=%v", err)
			}
		})
	}
}
func TestSkillsArchiveRejectsTraversalAndSymlinks(t *testing.T) {
	for _, tc := range []struct {
		name string
		kind byte
	}{{"repo/skills/lark-test/../../outside", tar.TypeReg}, {"repo/skills/lark-test/SKILL.md", tar.TypeSymlink}} {
		if err := installSkills(t.TempDir(), skillArchive(t, tc.name, tc.kind), "lark-"); err == nil {
			t.Fatalf("accepted %s", tc.name)
		}
	}
	root := t.TempDir()
	if err := installSkills(root, skillArchive(t, "repo/skills/lark-test/SKILL.md", tar.TypeReg), "lark-"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "lark-test", "SKILL.md")); err != nil {
		t.Fatal(err)
	}
}
func TestInstalledPackageDetectsModifiedSkills(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell executable fixture")
	}
	root := t.TempDir()
	p := Package{Executable: filepath.Join(root, "bin", "lark-cli"), SkillsDir: filepath.Join(root, "skills"), Version: testVersion, VersionArgs: []string{"-v"}}
	if err := os.MkdirAll(filepath.Dir(p.Executable), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.Executable, []byte("#!/bin/sh\nprintf 'lark-cli "+testVersion+"\\n'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := installSkills(p.SkillsDir, skillArchive(t, "repo/skills/lark-test/SKILL.md", tar.TypeReg), "lark-"); err != nil {
		t.Fatal(err)
	}
	if err := writePackageManifest(p); err != nil {
		t.Fatal(err)
	}
	if err := verifyPackage(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	recordPath := filepath.Join(p.SkillsDir, ".skillhub-lock.json")
	record, err := os.ReadFile(recordPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(recordPath, append(record, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	if err := verifyPackage(context.Background(), p); err == nil {
		t.Fatal("modified installation records were accepted")
	}
	if err := os.WriteFile(recordPath, record, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.SkillsDir, "lark-test", "SKILL.md"), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := verifyPackage(context.Background(), p); err == nil {
		t.Fatal("modified Skills were accepted")
	}
}

const testVersion = "1.0.97"

func TestCLIInstallVersionHelper(t *testing.T) {
	delay := os.Getenv("CSGCLAW_TEST_CLI_VERSION_DELAY")
	if delay == "" {
		return
	}
	duration, err := time.ParseDuration(delay)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(duration)
	fmt.Println("fixture " + testVersion)
	os.Exit(0)
}

func TestVerifyPackageColdCLIStartupAndCallerDeadline(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	p := Package{
		Executable: executable,
		SkillsDir:  filepath.Join(t.TempDir(), "skills"),
		Version:    testVersion,
		VersionArgs: []string{
			"-test.run=^TestCLIInstallVersionHelper$",
		},
	}
	if err := os.MkdirAll(p.SkillsDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := writePackageManifest(p); err != nil {
		t.Fatal(err)
	}
	t.Run("cold startup", func(t *testing.T) {
		t.Setenv("CSGCLAW_TEST_CLI_VERSION_DELAY", "11s")
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := verifyPackage(ctx, p); err != nil {
			t.Fatalf("valid CLI rejected during cold startup: %v", err)
		}
	})
	t.Run("caller deadline", func(t *testing.T) {
		t.Setenv("CSGCLAW_TEST_CLI_VERSION_DELAY", "1m")
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		defer cancel()
		started := time.Now()
		if err := verifyPackage(ctx, p); err == nil || ctx.Err() != context.DeadlineExceeded {
			t.Fatalf("caller deadline was not honored: %v (context: %v)", err, ctx.Err())
		}
		if elapsed := time.Since(started); elapsed > 30*time.Second {
			t.Fatalf("CLI cancellation took %s", elapsed)
		}
	})
}

func TestInstallerUsesDeclaredDistribution(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell executable fixture")
	}
	var archive bytes.Buffer
	gz := gzip.NewWriter(&archive)
	writer := tar.NewWriter(gz)
	binary := []byte("#!/bin/sh\nprintf 'fixture 2.0.0\\n'\n")
	if err := writer.WriteHeader(&tar.Header{Name: "release/fixture-macOS-Intel", Mode: 0700, Typeflag: tar.TypeReg, Size: int64(len(binary))}); err != nil {
		t.Fatal(err)
	}
	if _, err := writer.Write(binary); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	var downloads atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { downloads.Add(1); _, _ = w.Write(archive.Bytes()) }))
	defer server.Close()
	digest := sha256.Sum256(archive.Bytes())
	spec := InstallSpec{Version: "2.0.0", Executable: "fixture", VersionArgs: []string{"--version"}, Releases: map[string]Archive{runtime.GOOS + "-" + runtime.GOARCH: {Binary: "fixture-macOS-Intel", URL: server.URL + "/fixture.tar.gz", SHA256: hex.EncodeToString(digest[:])}}}
	installer := Installer{Root: t.TempDir(), Client: server.Client(), Spec: spec}
	installed, err := installer.Install(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(installed.Executable) != "fixture" || installed.Version != "2.0.0" {
		t.Fatalf("package=%+v", installed)
	}
	if _, err := installer.Install(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if downloads.Load() != 1 {
		t.Fatal("unchanged package was downloaded again")
	}
	if err := os.WriteFile(installed.Executable, []byte("changed"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := installer.Install(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if downloads.Load() != 2 {
		t.Fatal("modified executable was not repaired")
	}
}

func TestArchiveBinaryAndLocalLogoutValidation(t *testing.T) {
	spec := Spec{Install: InstallSpec{Executable: "tool", Version: "1.0", VersionArgs: []string{"--version"}, Releases: map[string]Archive{"test": {URL: "https://example.test/tool.tgz", SHA256: fmt.Sprintf("%064d", 0), Binary: "tool-linux"}}}, Auth: Commands{{Args: []string{"login"}}}, Status: []string{"status"}, StatusMatch: "^ok$", LogoutFile: "credentials.enc"}
	if err := spec.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"..", "../outside", "a/b", `a\b`, "/tmp/token", "."} {
		spec.LogoutFile = name
		if err := spec.Validate(); err == nil {
			t.Errorf("accepted logout path %q", name)
		}
	}
	spec.LogoutFile = "credentials.enc"
	archive := spec.Install.Releases["test"]
	archive.Binary = "../tool"
	spec.Install.Releases["test"] = archive
	if err := spec.Validate(); err == nil {
		t.Error("accepted binary path")
	}
	archive.Binary = "tool-linux"
	for _, fallback := range [][]string{{""}, {"http://mirror.example/tool.tgz"}, {"https://user:pass@mirror.example/tool.tgz"}} {
		archive.FallbackURLs = fallback
		spec.Install.Releases["test"] = archive
		if err := spec.Validate(); err == nil {
			t.Errorf("accepted invalid fallback URL %q", fallback)
		}
	}
	archive.FallbackURLs = []string{"https://mirror.example/tool.tgz"}
	spec.Install.Releases["test"] = archive
	if err := spec.Validate(); err != nil {
		t.Fatalf("rejected valid fallback URL: %v", err)
	}
}

func TestDownloadArchiveFallsBackToNextVerifiedSource(t *testing.T) {
	payload := []byte("official archive")
	sum := sha256.Sum256(payload)
	var primaryHits, mirrorHits atomic.Int32
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		primaryHits.Add(1)
		http.Error(w, "unavailable", http.StatusBadGateway)
	}))
	defer primary.Close()
	mirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mirrorHits.Add(1)
		_, _ = w.Write(payload)
	}))
	defer mirror.Close()
	archive := Archive{URL: primary.URL + "/fixture", FallbackURLs: []string{mirror.URL + "/fixture"}, SHA256: hex.EncodeToString(sum[:])}
	got, err := (Installer{Client: primary.Client()}).downloadArchive(context.Background(), archive, 1024)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("downloaded %q", got)
	}
	if primaryHits.Load() != 1 || mirrorHits.Load() != 1 {
		t.Fatalf("primary hits=%d mirror hits=%d", primaryHits.Load(), mirrorHits.Load())
	}
}

func TestDownloadArchiveFallsBackAfterChecksumMismatch(t *testing.T) {
	payload := []byte("verified archive")
	sum := sha256.Sum256(payload)
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("corrupted archive"))
	}))
	defer bad.Close()
	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(payload)
	}))
	defer good.Close()
	archive := Archive{URL: bad.URL + "/fixture", FallbackURLs: []string{good.URL + "/fixture"}, SHA256: hex.EncodeToString(sum[:])}
	got, err := (Installer{Client: bad.Client()}).downloadArchive(context.Background(), archive, 1024)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("downloaded %q", got)
	}
}

func TestDownloadArchiveReportsOperationFailureDetailForTransportErrors(t *testing.T) {
	transport := &offlineTransport{}
	archive := Archive{URL: "https://example.test/cli.tar.gz?token=secret", SHA256: strings.Repeat("0", 64)}
	_, err := (Installer{Client: &http.Client{Transport: transport}}).downloadArchive(context.Background(), archive, 1024)
	var operationErr *OperationError
	if !errors.As(err, &operationErr) || operationErr.Code != "cli_download_failed" || err.Error() != "cli_download_failed" {
		t.Fatalf("error=%v", err)
	}
	if operationErr.Detail != "example.test: network disabled" {
		t.Fatalf("detail=%q", operationErr.Detail)
	}
	if transport.calls != 1 {
		t.Fatalf("requests=%d", transport.calls)
	}
}

func TestInstallReportsDownloadFailureContract(t *testing.T) {
	transport := &offlineTransport{}
	spec := InstallSpec{
		Version:     "1.0.0",
		Executable:  "tool",
		VersionArgs: []string{"--version"},
		Releases: map[string]Archive{
			runtime.GOOS + "-" + runtime.GOARCH: {
				URL:    "https://example.test/cli.tar.gz?token=secret",
				SHA256: strings.Repeat("0", 64),
			},
		},
	}
	installer := Installer{Root: t.TempDir(), Spec: spec, Client: &http.Client{Transport: transport}, PreinstalledDir: t.TempDir()}
	_, err := installer.Install(context.Background(), nil)
	var operationErr *OperationError
	if !errors.As(err, &operationErr) || operationErr.Code != "cli_download_failed" || err.Error() != "cli_download_failed" {
		t.Fatalf("error=%v", err)
	}
	if operationErr.Detail != "example.test: network disabled" {
		t.Fatalf("detail=%q", operationErr.Detail)
	}
	if transport.calls != 1 {
		t.Fatalf("requests=%d", transport.calls)
	}
}

func TestDownloadArchiveReportsAllSourceFailures(t *testing.T) {
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "unavailable", http.StatusBadGateway)
	}))
	defer primary.Close()
	mirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "missing", http.StatusNotFound)
	}))
	defer mirror.Close()
	archive := Archive{
		URL:          primary.URL + "/fixture?token=primary-secret",
		FallbackURLs: []string{mirror.URL + "/fixture?token=mirror-secret"},
		SHA256:       strings.Repeat("0", 64),
	}
	_, err := (Installer{Client: primary.Client()}).downloadArchive(context.Background(), archive, 1024)
	var operationErr *OperationError
	if !errors.As(err, &operationErr) || operationErr.Code != "cli_download_failed" {
		t.Fatalf("error=%v", err)
	}
	if strings.Count(operationErr.Detail, "127.0.0.1") != 2 || !strings.Contains(operationErr.Detail, "HTTP 502") || !strings.Contains(operationErr.Detail, "HTTP 404") {
		t.Fatalf("detail=%q", operationErr.Detail)
	}
	if strings.Contains(operationErr.Detail, "token") || strings.Contains(operationErr.Detail, "secret") {
		t.Fatalf("detail leaked URL query: %q", operationErr.Detail)
	}
}

func TestDownloadArchiveReportsChecksumMismatchWhenNoSourceMatches(t *testing.T) {
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("corrupted primary"))
	}))
	defer primary.Close()
	mirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("corrupted mirror"))
	}))
	defer mirror.Close()
	archive := Archive{URL: primary.URL + "/fixture", FallbackURLs: []string{mirror.URL + "/fixture"}, SHA256: strings.Repeat("0", 64)}
	_, err := (Installer{Client: primary.Client()}).downloadArchive(context.Background(), archive, 1024)
	var operationErr *OperationError
	if !errors.As(err, &operationErr) || operationErr.Code != "cli_checksum_mismatch" {
		t.Fatalf("error=%v", err)
	}
	if strings.Count(operationErr.Detail, "checksum mismatch") != 2 {
		t.Fatalf("detail=%q", operationErr.Detail)
	}
}

func TestDownloadArchiveReportsDownloadFailureForMixedFailures(t *testing.T) {
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("corrupted primary"))
	}))
	defer primary.Close()
	mirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
	}))
	defer mirror.Close()
	archive := Archive{URL: primary.URL + "/fixture?token=secret", FallbackURLs: []string{mirror.URL + "/fixture"}, SHA256: strings.Repeat("0", 64)}
	_, err := (Installer{Client: primary.Client()}).downloadArchive(context.Background(), archive, 1024)
	var operationErr *OperationError
	if !errors.As(err, &operationErr) || operationErr.Code != "cli_download_failed" {
		t.Fatalf("error=%v", err)
	}
	if !strings.Contains(operationErr.Detail, "checksum mismatch") || !strings.Contains(operationErr.Detail, "HTTP 503") {
		t.Fatalf("detail=%q", operationErr.Detail)
	}
	if strings.Contains(operationErr.Detail, "token") || strings.Contains(operationErr.Detail, "secret") {
		t.Fatalf("detail leaked URL query: %q", operationErr.Detail)
	}
}

func TestDownloadArchiveReservesBudgetForStalledPrimary(t *testing.T) {
	payload := []byte("fallback archive")
	sum := sha256.Sum256(payload)
	var primaryHits, mirrorHits atomic.Int32
	primary := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		primaryHits.Add(1)
		<-r.Context().Done()
	}))
	defer primary.Close()
	mirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mirrorHits.Add(1)
		_, _ = w.Write(payload)
	}))
	defer mirror.Close()
	archive := Archive{URL: primary.URL + "/fixture", FallbackURLs: []string{mirror.URL + "/fixture"}, SHA256: hex.EncodeToString(sum[:])}
	start := time.Now()
	got, err := (Installer{Client: primary.Client(), downloadBudget: 500 * time.Millisecond}).downloadArchive(context.Background(), archive, 1024)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("downloaded %q", got)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("download took %s; budget was not enforced", elapsed)
	}
	if primaryHits.Load() != 1 || mirrorHits.Load() != 1 {
		t.Fatalf("primary hits=%d mirror hits=%d", primaryHits.Load(), mirrorHits.Load())
	}
}

func TestDownloadArchiveEnforcesOverallBudget(t *testing.T) {
	var primaryHits, mirrorHits atomic.Int32
	stalled := func(hits *atomic.Int32) http.HandlerFunc {
		return func(_ http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			<-r.Context().Done()
		}
	}
	primary := httptest.NewServer(stalled(&primaryHits))
	defer primary.Close()
	mirror := httptest.NewServer(stalled(&mirrorHits))
	defer mirror.Close()
	archive := Archive{URL: primary.URL + "/fixture", FallbackURLs: []string{mirror.URL + "/fixture"}, SHA256: strings.Repeat("0", 64)}
	start := time.Now()
	_, err := (Installer{Client: primary.Client(), downloadBudget: time.Second}).downloadArchive(context.Background(), archive, 1024)
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("download took %s; budget was not enforced", elapsed)
	}
	var operationErr *OperationError
	if !errors.As(err, &operationErr) || operationErr.Code != "cli_download_failed" {
		t.Fatalf("error=%v", err)
	}
	if strings.Count(operationErr.Detail, "127.0.0.1") != 2 || !strings.Contains(operationErr.Detail, "deadline") {
		t.Fatalf("detail=%q", operationErr.Detail)
	}
	if primaryHits.Load() != 1 || mirrorHits.Load() != 1 {
		t.Fatalf("primary hits=%d mirror hits=%d", primaryHits.Load(), mirrorHits.Load())
	}
}

func TestDownloadFailureDetailSanitizesDNSResolverAddress(t *testing.T) {
	err := fmt.Errorf("download: %w", &net.DNSError{Err: "no such host", Name: "mirror.example", Server: "192.168.1.53:53"})
	detail := downloadFailureDetail("https://mirror.example/file.zip?token=secret", err)
	if detail != "mirror.example: no such host" {
		t.Fatalf("detail=%q", detail)
	}
	if strings.Contains(detail, "192.168.1.53") || strings.Contains(detail, "secret") {
		t.Fatalf("detail leaked internal resolver or query: %q", detail)
	}
}

func TestArchiveCandidateURLsDeduplicates(t *testing.T) {
	archive := Archive{URL: "https://a.example/x", FallbackURLs: []string{"https://a.example/x", "", "https://b.example/y"}}
	if got := strings.Join(archive.candidateURLs(), "|"); got != "https://a.example/x|https://b.example/y" {
		t.Fatalf("candidate URLs = %q", got)
	}
}

func TestDownloadArchiveStopsOnCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started := make(chan struct{})
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
	}))
	defer primary.Close()
	var mirrorHits atomic.Int32
	mirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mirrorHits.Add(1)
		_, _ = w.Write([]byte("unexpected"))
	}))
	defer mirror.Close()
	archive := Archive{URL: primary.URL + "/fixture", FallbackURLs: []string{mirror.URL + "/fixture"}, SHA256: strings.Repeat("0", 64)}
	result := make(chan error, 1)
	go func() {
		_, err := (Installer{Client: primary.Client()}).downloadArchive(ctx, archive, 1024)
		result <- err
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("primary download did not start")
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("error=%v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancelled download did not stop")
	}
	if mirrorHits.Load() != 0 {
		t.Fatalf("mirror hits=%d after cancellation", mirrorHits.Load())
	}
}

func TestDownloadArchiveHonorsParentDeadline(t *testing.T) {
	stalled := func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}
	primary := httptest.NewServer(http.HandlerFunc(stalled))
	defer primary.Close()
	mirror := httptest.NewServer(http.HandlerFunc(stalled))
	defer mirror.Close()
	archive := Archive{URL: primary.URL + "/fixture", FallbackURLs: []string{mirror.URL + "/fixture"}, SHA256: strings.Repeat("0", 64)}
	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := (Installer{Client: primary.Client(), downloadBudget: time.Hour}).downloadArchive(ctx, archive, 1024)
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("download took %s; parent deadline was not enforced", elapsed)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error=%v", err)
	}
	var operationErr *OperationError
	if errors.As(err, &operationErr) {
		t.Fatalf("parent deadline was replaced by operation error: %v", err)
	}
}

func TestDownloadFailureDetailDropsURLQueryAndKeepsRootCause(t *testing.T) {
	err := fmt.Errorf(`Get "https://mirror.example/file.zip?token=top-secret": %w`, errors.New("connection reset by peer"))
	detail := downloadFailureDetail("https://mirror.example/file.zip?token=url-secret", err)
	if detail != "mirror.example: connection reset by peer" {
		t.Fatalf("detail=%q", detail)
	}
}
