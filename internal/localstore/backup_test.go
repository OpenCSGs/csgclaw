package localstore

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeJSON(t *testing.T, path string, value any) {
	t.Helper()
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		t.Fatalf("MarshalIndent(%s) error = %v", path, err)
	}
	writeFile(t, path, string(data)+"\n")
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("MkdirAll(%s) error = %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("WriteFile(%s) error = %v", path, err)
	}
}

func assertMissing(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected %s to be absent, err = %v", path, err)
	}
}

func TestCreateSiblingBackupExcludesRuntimeLock(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, ".csgclaw")
	writeFile(t, filepath.Join(root, "config.toml"), "version = 1\n")
	locks := []string{runtimeLockFileName, "state.json.lock", "state.json.auth.lock", "state.json.refresh.lock"}
	for _, name := range locks {
		writeFile(t, filepath.Join(root, name), "12345\n")
	}

	backupPath, err := CreateSiblingBackup(root, time.Date(2026, 8, 11, 12, 0, 0, 0, time.Local))
	if err != nil {
		t.Fatalf("CreateSiblingBackup() error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(backupPath, "config.toml")); err != nil {
		t.Fatalf("backup missing config.toml: %v", err)
	}
	for _, name := range locks {
		assertMissing(t, filepath.Join(backupPath, name))
	}
}

func TestSiblingBackupExcludesDSHSharedModuleFallback(t *testing.T) {
	root := filepath.Join(t.TempDir(), ".csgclaw")
	generated := filepath.Join("agents", "agent-bdcpxh", ".dsh", "home", "profiles", "node_modules")
	writeFile(t, filepath.Join(root, generated, "@agentclientprotocol", "sdk", "package.json"), "generated dependency")
	retained := []string{
		"config.toml",
		"state.json",
		"agents/agent-bdcpxh/.dsh/home/profiles/acp/package.json",
		"agents/agent-bdcpxh/.dsh/home/profiles/acp/cordis.patch.yml",
		"agents/agent-bdcpxh/.dsh/home/profiles/acp/node_modules/custom-plugin/package.json",
		"agents/agent-bdcpxh/.dsh/home/profiles/node_modules-custom/notes.txt",
		"agents/agent-bdcpxh/.dsh/home/memories/memory_summary.md",
		"agents/agent-bdcpxh/.dsh/workspace/node_modules/custom-plugin/package.json",
		"agents/agent-bdcpxh/.codex/home/profiles/node_modules/notes.txt",
		"agents/agent-bdcpxh/workspace/.dsh/home/profiles/node_modules/notes.txt",
		"workspace/agents/agent-bdcpxh/.dsh/home/profiles/node_modules/notes.txt",
	}
	for _, rel := range retained {
		writeFile(t, filepath.Join(root, filepath.FromSlash(rel)), "preserve "+rel)
	}
	backup, err := CreateSiblingBackup(root, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	assertMissing(t, filepath.Join(backup, generated))
	for _, rel := range retained {
		data, err := os.ReadFile(filepath.Join(backup, filepath.FromSlash(rel)))
		if err != nil || string(data) != "preserve "+rel {
			t.Fatalf("backup lost %s: %q, %v", rel, data, err)
		}
	}
	if _, err := os.Stat(filepath.Join(root, generated, "@agentclientprotocol", "sdk", "package.json")); err != nil {
		t.Fatalf("live dependency mirror changed: %v", err)
	}
}

func TestSiblingBackupExcludesBoxLiteExtractedImages(t *testing.T) {
	root := filepath.Join(t.TempDir(), ".csgclaw")
	extractedDirs := []string{
		filepath.Join("agents", "agent-telfyc", "boxlite", "images", "extracted"),
		filepath.Join("agents", "agent-dotbox", ".boxlite", "images", "extracted"),
	}
	var whiteouts []string
	for _, extracted := range extractedDirs {
		whiteout := filepath.Join(root, extracted, "sha256-21792bd8", "home", "node", ".config", ".wh.glab-cli")
		writeFile(t, whiteout, "")
		if err := os.Chmod(whiteout, 0o000); err != nil {
			t.Fatal(err)
		}
		whiteouts = append(whiteouts, whiteout)
	}
	t.Cleanup(func() {
		for _, whiteout := range whiteouts {
			os.Chmod(whiteout, 0o600)
		}
	})

	retained := []string{
		"config.toml",
		"agents/agent-telfyc/boxlite/config.json",
		"agents/agent-telfyc/boxlite/images/extracted-custom/notes.txt",
		"agents/agent-telfyc/workspace/boxlite/images/extracted/notes.txt",
		"workspace/agents/agent-telfyc/boxlite/images/extracted/notes.txt",
		"agents/agent-dotbox/.boxlite/config.json",
		"agents/agent-dotbox/.boxlite/images/extracted-custom/notes.txt",
		"agents/agent-dotbox/workspace/.boxlite/images/extracted/notes.txt",
		"workspace/agents/agent-dotbox/.boxlite/images/extracted/notes.txt",
	}
	for _, rel := range retained {
		writeFile(t, filepath.Join(root, filepath.FromSlash(rel)), "preserve "+rel)
	}

	backup, err := CreateSiblingBackup(root, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	for _, extracted := range extractedDirs {
		assertMissing(t, filepath.Join(backup, extracted))
	}
	for _, rel := range retained {
		data, err := os.ReadFile(filepath.Join(backup, filepath.FromSlash(rel)))
		if err != nil || string(data) != "preserve "+rel {
			t.Fatalf("backup lost %s: %q, %v", rel, data, err)
		}
	}
	for _, whiteout := range whiteouts {
		if _, err := os.Stat(whiteout); err != nil {
			t.Fatalf("live extracted image entry changed: %v", err)
		}
	}
}

func TestFailedSiblingBackupDoesNotLeavePartialDirectory(t *testing.T) {
	root := filepath.Join(t.TempDir(), ".csgclaw")
	writeFile(t, filepath.Join(root, "config.toml"), "config")
	blocked := filepath.Join(root, "unreadable")
	writeFile(t, blocked, "user data")
	if err := os.Chmod(blocked, 0000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(blocked, 0600) })
	if _, err := os.ReadFile(blocked); err == nil {
		t.Skip("filesystem does not enforce file permissions")
	}
	for i := 0; i < 2; i++ {
		if _, err := CreateSiblingBackup(root, time.Now()); err == nil {
			t.Fatal("backup silently ignored unreadable user data")
		}
		backups, _ := filepath.Glob(root + "_backup_*")
		if len(backups) != 0 {
			t.Fatalf("partial backups retained: %v", backups)
		}
	}
}

func TestCopyDirPropagatesDestinationErrorForGeneratedEntry(t *testing.T) {
	parent := t.TempDir()
	src, dst := filepath.Join(parent, "source"), filepath.Join(parent, "backup")
	rel := filepath.Join("agents", "agent-worker", ".openclaw", "plugin-skills", "plugin.json")
	writeFile(t, filepath.Join(src, rel), "source dependency")
	writeFile(t, filepath.Join(dst, rel), "existing backup entry")

	err := copyDir(src, dst, func(path string) bool { return path == rel })
	if !errors.Is(err, os.ErrExist) {
		t.Fatalf("copyDir() error = %v, want destination collision", err)
	}
	data, err := os.ReadFile(filepath.Join(dst, rel))
	if err != nil || string(data) != "existing backup entry" {
		t.Fatalf("existing backup entry = %q, error = %v", data, err)
	}
}

func TestSiblingBackupCopiesReadOnlyDirectory(t *testing.T) {
	root := filepath.Join(t.TempDir(), ".csgclaw")
	dir := filepath.Join(root, "read-only-workspace")
	writeFile(t, filepath.Join(dir, "notes.txt"), "user notes")
	if err := os.Chmod(dir, 0555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0755) })
	backup, err := CreateSiblingBackup(root, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(backup, "read-only-workspace", "notes.txt"))
	if err != nil || string(data) != "user notes" {
		t.Fatalf("backup lost read-only content: %s, %v", data, err)
	}
}

func TestSiblingBackupSnapshotsLinkedConfig(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "real.toml")
	link := filepath.Join(root, "config.toml")
	writeFile(t, target, "old config")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	backup, err := CreateSiblingBackup(link, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, target, "new config")
	data, err := os.ReadFile(backup)
	if err != nil || string(data) != "old config" {
		t.Fatalf("backup followed live changes: %s, %v", data, err)
	}
}
