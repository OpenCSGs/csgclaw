package serve

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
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
	if err := os.WriteFile(path, []byte(`{"server":`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := writeLogIndex(root, logLocations{daemonLog: path}); err == nil {
		t.Fatal("index must not replace the daemon's own log")
	}
	if err := writeLogIndex(root, logLocations{foreground: true}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || !json.Valid(data) {
		t.Fatalf("rebuilding a broken index: %q, %v", data, err)
	}
}
