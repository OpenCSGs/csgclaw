package serve

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"csgclaw/cli/command"
)

func TestLogIndexAcrossLaunchers(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Chdir(home)
	root := filepath.Join(home, ".csgclaw")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "logs.json")
	desktop := filepath.Join(home, "Desktop 日志")
	relative := filepath.Join("custom logs", "服务.log")
	abs, err := filepath.Abs(relative)
	if err != nil {
		t.Fatal(err)
	}
	check := func(want map[string]any) {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var got map[string]any
		if err := json.Unmarshal(data, &got); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %s, want %v", data, want)
		}
	}
	want := map[string]any{"diagnostics": map[string]any{"directory": filepath.Join(root, "diagnostic-logs")}}
	recordLogLocations(logLocations{daemonLog: relative})
	want["server"] = map[string]any{"mode": "daemon", "log": abs}
	check(want)
	recordLogLocations(logLocations{desktopDir: desktop})
	want["desktop"] = map[string]any{
		"directory": desktop, "main": filepath.Join(desktop, "main.log"), "backend": filepath.Join(desktop, "backend.log"),
	}
	check(want)
	recordLogLocations(logLocations{foreground: true})
	want["server"] = map[string]any{"mode": "foreground", "output": "stdout/stderr"}
	check(want)
	if runtime.GOOS != "windows" {
		if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0600 {
			t.Fatalf("permissions: %v, %v", info, err)
		}
	}
}

func TestLogIndexRecovery(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "logs.json")
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := writeLogIndex(root, logLocations{foreground: true}); err == nil {
		t.Fatal("expected an index directory to be left intact")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	for _, original := range []string{"historical log\n", `{"server":`, `{"message":"event"}`, "null", "{}"} {
		if err := os.WriteFile(path, []byte(original), 0600); err != nil {
			t.Fatal(err)
		}
		for _, current := range []logLocations{{foreground: true}, {desktopDir: root}, {daemonLog: filepath.Join(root, "server.log")}} {
			if err := writeLogIndex(root, current); err == nil {
				t.Fatal("expected unrecognized file to be preserved")
			}
			if data, err := os.ReadFile(path); err != nil || string(data) != original {
				t.Fatalf("unexpected change to %q: %q, %v", original, data, err)
			}
		}
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := writeLogIndex(root, logLocations{foreground: true}); err != nil {
		t.Fatal(err)
	}
	if err := writeLogIndex(root, logLocations{daemonLog: path}); err == nil {
		t.Fatal("index must not replace the daemon's own log")
	}
}

func TestDaemonRejectsIndexPathsBeforeWriting(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Chdir(home)
	root := filepath.Join(home, ".csgclaw")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	index := filepath.Join(root, "logs.json")
	for _, existing := range []bool{false, true} {
		var original []byte
		if existing {
			if err := writeLogIndex(root, logLocations{desktopDir: home}); err != nil {
				t.Fatal(err)
			}
			var err error
			original, err = os.ReadFile(index)
			if err != nil {
				t.Fatal(err)
			}
		}
		for _, flag := range []string{"--pid", "--log"} {
			args := []string{flag, filepath.Join(".csgclaw", "logs.json")}
			// A directory as config stops startup safely if validation regresses.
			globals := command.GlobalOptions{Config: root}
			err := NewServeCmd().Run(t.Context(), testContext(), append(args, "--daemon"), globals)
			if err == nil || !strings.Contains(err.Error(), flag) {
				t.Fatalf("launcher %s: %v", flag, err)
			}
			err = NewInternalServeCmd().Run(t.Context(), testContext(), args, globals)
			if err == nil || !strings.Contains(err.Error(), flag) {
				t.Fatalf("child %s: %v", flag, err)
			}
			got, err := os.ReadFile(index)
			if !existing && os.IsNotExist(err) {
				continue
			}
			if !existing || err != nil || string(got) != string(original) {
				t.Fatalf("%s changed index (existing=%v): %q, %v", flag, existing, got, err)
			}
		}
	}
}

func TestLogIndexAliases(t *testing.T) {
	root := t.TempDir()
	index := filepath.Join(root, "logs.json")
	link := filepath.Join(root, "alias.log")
	if err := os.Symlink("logs.json", link); err != nil {
		t.Skip(err)
	}
	if !isLogIndexPath(index, link) {
		t.Fatal("missed a dangling link to the future index")
	}
	if err := writeLogIndex(root, logLocations{foreground: true}); err != nil {
		t.Fatal(err)
	}
	hard := filepath.Join(root, "hard.log")
	if err := os.Link(index, hard); err != nil {
		t.Fatal(err)
	}
	if !isLogIndexPath(index, link) || !isLogIndexPath(index, hard) {
		t.Fatal("missed an existing index alias")
	}
	if isLogIndexPath(index, filepath.Join(t.TempDir(), "logs.json")) {
		t.Fatal("rejected a separate file with the same name")
	}
}

func TestDaemonPathsTraverseSymlinkBeforeParent(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Win32 normalizes parent components before following directory links")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Chdir(home)
	root := filepath.Join(home, ".csgclaw")
	nested := filepath.Join(root, "nested")
	if err := os.MkdirAll(nested, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(nested, "alias"); err != nil {
		t.Fatal(err)
	}

	// Keep the raw path: filepath.Join would remove alias/.. before the test.
	target := "alias/../logs.json"
	if err := os.Symlink(target, "indirect"); err != nil {
		t.Fatal(err)
	}
	index := filepath.Join(root, "logs.json")
	for _, path := range []string{home + "/" + target, target, "indirect", "alias/../missing/../logs.json"} {
		for _, flag := range []string{"--pid", "--log"} {
			err := NewServeCmd().Run(t.Context(), testContext(), []string{"--daemon", flag, path}, command.GlobalOptions{Config: root})
			if err == nil || !strings.Contains(err.Error(), flag) {
				t.Errorf("expected %s %q to conflict with the missing index, got %v", flag, path, err)
			}
			if _, err := os.Lstat(index); !os.IsNotExist(err) {
				t.Fatalf("index created before rejecting %s %q: %v", flag, path, err)
			}
		}
	}

	logPath := "alias/../custom.log"
	if err := os.WriteFile(logPath, []byte("daemon output"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := writeLogIndex(root, logLocations{daemonLog: logPath}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(index)
	if err != nil {
		t.Fatal(err)
	}
	var got logIndex
	if err := json.Unmarshal(data, &got); err != nil || got.Server == nil {
		t.Fatalf("invalid index: %s, %v", data, err)
	}
	actual, err := os.Stat(logPath)
	if err != nil {
		t.Fatal(err)
	}
	indexed, err := os.Stat(got.Server.Log)
	if err != nil || !filepath.IsAbs(got.Server.Log) || !os.SameFile(actual, indexed) {
		t.Errorf("indexed path %q does not point to the daemon log: %v", got.Server.Log, err)
	}
}

func TestPIDDirectoryMakesLogLinkResolveToIndex(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	root := filepath.Join(home, ".csgclaw")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(root, "daemon.log")
	// Keep missing/.. intact: creating the PID directory changes link resolution.
	if err := os.Symlink(filepath.FromSlash("missing/../logs.json"), logPath); err != nil {
		t.Skip(err)
	}
	pidPath := filepath.Join(root, "missing", "server.pid")
	err := prepareDaemonPaths(logPath, pidPath)
	if err == nil || !strings.Contains(err.Error(), "--log") {
		t.Fatalf("expected a log index conflict after creating the PID directory, got %v", err)
	}
	if _, err := os.Lstat(filepath.Join(root, "logs.json")); !os.IsNotExist(err) {
		t.Fatalf("index created before conflict was rejected: %v", err)
	}
}
