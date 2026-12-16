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
