package apps

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"csgclaw/internal/connectorcli"
	skillstate "csgclaw/internal/skill/state"
)

func TestSavedCLIInstallRefreshesLocationWithoutChangingPinnedBytes(t *testing.T) {
	s, _, _ := newCLIFixture(t)
	oldFallback := []string{"https://old.invalid/dws.zip"}
	for _, test := range []string{"same package", "different version", "different checksum"} {
		t.Run(test, func(t *testing.T) {
			spec := copyJSON(s.packages["dingtalk"].CLI.Install)
			archive := spec.Releases["windows-amd64"]
			archive.URL = "https://github.com/DingTalk-Real-AI/dingtalk-workspace-cli/old-location.zip"
			archive.FallbackURLs = slices.Clone(oldFallback)
			if test == "different checksum" {
				archive.SHA256 = "different"
			}
			spec.Releases["windows-amd64"] = archive
			if test == "different version" {
				spec.Version = "other-version"
			}
			got := s.currentCLIInstallSpec("dingtalk", spec)
			wantURL := archive.URL
			wantFallback := oldFallback
			if test == "same package" {
				current := s.packages["dingtalk"].CLI.Install.Releases["windows-amd64"]
				wantURL = current.URL
				wantFallback = current.FallbackURLs
			}
			gotArchive := got.Releases["windows-amd64"]
			if gotArchive.URL != wantURL || !slices.Equal(gotArchive.FallbackURLs, wantFallback) || gotArchive.SHA256 != archive.SHA256 || spec.Releases["windows-amd64"].URL != archive.URL || !slices.Equal(spec.Releases["windows-amd64"].FallbackURLs, oldFallback) {
				t.Fatalf("refreshed spec = %+v; original = %+v", got, spec)
			}
		})
	}
}

func TestSavedCLIInstallRefreshesSkillsLocationWithoutChangingPinnedBytes(t *testing.T) {
	s, _, _ := newCLIFixture(t)
	original := s.packages["feishu"].CLI.Install
	if original.Skills.URL == "" {
		t.Fatal("feishu fixture has no skills URL")
	}
	spec := copyJSON(original)
	spec.Skills.URL = "https://github.com/old/skills.tar.gz"
	spec.Skills.FallbackURLs = []string{"https://old.invalid/skills.tar.gz"}
	got := s.currentCLIInstallSpec("feishu", spec)
	if got.Skills.URL != original.Skills.URL || !slices.Equal(got.Skills.FallbackURLs, original.Skills.FallbackURLs) {
		t.Fatalf("refreshed skills = %+v; want %+v", got.Skills, original.Skills)
	}
	if spec.Skills.URL != "https://github.com/old/skills.tar.gz" || !slices.Equal(spec.Skills.FallbackURLs, []string{"https://old.invalid/skills.tar.gz"}) {
		t.Fatalf("original spec was mutated: %+v", spec.Skills)
	}
	spec.Skills.SHA256 = "different"
	got = s.currentCLIInstallSpec("feishu", spec)
	if got.Skills.URL != "https://github.com/old/skills.tar.gz" || !slices.Equal(got.Skills.FallbackURLs, []string{"https://old.invalid/skills.tar.gz"}) {
		t.Fatalf("refreshed skills with different checksum: %+v", got.Skills)
	}
}

func TestCLIDownloadFailureKeepsActionableCodeAndLogsDetail(t *testing.T) {
	s, _, id := newCLIFixture(t)
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	s.options.CLI.Install = func(_ context.Context, _ string, progress func(string)) (connectorcli.Package, error) {
		if progress != nil {
			progress("downloading_cli")
		}
		return connectorcli.Package{}, &connectorcli.OperationError{Code: "cli_download_failed", Detail: "gitee.com: connection reset by peer"}
	}
	op := startCLITest(t, s, id, "connect", "download-failure")
	got := waitCLIOperation(t, s, id, op)
	if got.Status != "failed" || got.ErrorCode != "cli_download_failed" || got.FailureStage != "downloading_cli" {
		t.Fatalf("operation=%+v", got)
	}
	item, err := s.Get(context.Background(), "", id)
	if err != nil {
		t.Fatal(err)
	}
	if item.LastErrorCode != "cli_download_failed" {
		t.Fatalf("resource last error code=%q message=%q", item.LastErrorCode, item.LastError)
	}
	if !strings.Contains(logs.String(), "code=cli_download_failed") || !strings.Contains(logs.String(), `detail="gitee.com: connection reset by peer"`) {
		t.Fatalf("logs=%s", logs.String())
	}
}

func TestCLIConnectAndMigrationImportPreinstalledPackageOffline(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell executable fixture")
	}
	for _, action := range []string{"connect", "migration"} {
		t.Run(action, func(t *testing.T) {
			var requests atomic.Int32
			previous := http.DefaultTransport
			http.DefaultTransport = platformRoundTripper(func(*http.Request) (*http.Response, error) {
				requests.Add(1)
				return nil, errors.New("network disabled")
			})
			t.Cleanup(func() { http.DefaultTransport = previous })
			seed := t.TempDir()
			t.Setenv("CSGCLAW_CONNECTOR_PACKAGES_DIR", seed)
			s, _, id := newCLIFixture(t)
			s.options.CLI.Install = nil
			spec := s.packages["feishu"].CLI.Install
			root := filepath.Join(seed, spec.Executable, spec.Version)
			binary := []byte("#!/bin/sh\nprintf 'lark-cli " + spec.Version + "\\n'\n")
			files := map[string][]byte{
				"bin/lark-cli":              binary,
				"skills/lark-test/SKILL.md": []byte("---\nname: lark-test\ndescription: Test connector skill\n---\nTest instructions\n"),
			}
			for name, data := range files {
				path := filepath.Join(root, name)
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, data, 0700); err != nil {
					t.Fatal(err)
				}
			}
			digest, err := skillstate.DirectoryDigest(filepath.Join(root, "skills"))
			if err != nil {
				t.Fatal(err)
			}
			sum := sha256.Sum256(binary)
			manifest, _ := json.Marshal(map[string]string{"version": spec.Version, "skills_commit": spec.Skills.Version, "executable_sha256": hex.EncodeToString(sum[:]), "skills_sha256": digest})
			if err := os.WriteFile(filepath.Join(root, "package.json"), manifest, 0600); err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			if action == "connect" {
				op := startCLITest(t, s, id, "connect", "offline-connect")
				if got := waitCLIOperation(t, s, id, op); got.Status != "completed" {
					t.Fatalf("operation=%+v", got)
				}
			} else {
				if err := s.PrepareCLIMigration(ctx, []LegacyWorker{{AgentID: "worker", ConfigFile: migrationInput(t)}}); err != nil {
					t.Fatal(err)
				}
				if err := s.RestoreCLIMigration(ctx); err != nil {
					t.Fatal(err)
				}
			}
			r, err := s.cliSnapshot(id)
			if err != nil {
				t.Fatal(err)
			}
			want := filepath.Join(s.dataRoot, id, "package", spec.Version, "bin", "lark-cli")
			if !r.CLI.Ready || r.CLI.Executable != want || requests.Load() != 0 {
				t.Fatalf("ready=%v executable=%s requests=%d", r.CLI.Ready, r.CLI.Executable, requests.Load())
			}
			if _, err := os.Stat(filepath.Join(r.CLI.SkillsDir, "lark-test", "SKILL.md")); err != nil {
				t.Fatal(err)
			}
		})
	}
}
