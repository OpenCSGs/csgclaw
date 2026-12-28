//go:build windows

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func readFailureRecord(t *testing.T, logPath string) launcherFailureRecord {
	t.Helper()
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read launcher log %s: %v", logPath, err)
	}
	var record launcherFailureRecord
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(data))), &record); err != nil {
		t.Fatalf("parse launcher log %s: %v", logPath, err)
	}
	return record
}

func TestWriteLauncherFailureLogUsesLocalAppData(t *testing.T) {
	cache := t.TempDir()
	installRoot := t.TempDir()
	t.Setenv("LOCALAPPDATA", cache)

	writeLauncherFailureLog(installRoot, "boom")

	record := readFailureRecord(t, filepath.Join(cache, "CSGClaw", "launcher.log"))
	if record.Event != "launcher-startup-failed" || record.Level != "ERROR" || record.Message != "boom" {
		t.Fatalf("unexpected launcher failure record: %+v", record)
	}
	if _, err := os.Stat(filepath.Join(installRoot, "csgclaw-launcher.log")); err == nil {
		t.Fatal("install-root fallback should not be written when LocalAppData succeeds")
	}
}

func TestWriteLauncherFailureLogFallsBackToInstallRoot(t *testing.T) {
	installRoot := t.TempDir()
	t.Setenv("LOCALAPPDATA", "")

	writeLauncherFailureLog(installRoot, "fallback")

	record := readFailureRecord(t, filepath.Join(installRoot, "csgclaw-launcher.log"))
	if record.Message != "fallback" {
		t.Fatalf("unexpected fallback record: %+v", record)
	}
}

func TestWriteLauncherFailureLogRotatesAtSizeLimit(t *testing.T) {
	cache := t.TempDir()
	installRoot := t.TempDir()
	t.Setenv("LOCALAPPDATA", cache)
	logDirectory := filepath.Join(cache, "CSGClaw")
	if err := os.MkdirAll(logDirectory, 0o755); err != nil {
		t.Fatalf("create launcher log directory: %v", err)
	}
	logPath := filepath.Join(logDirectory, "launcher.log")
	previousData := []byte(strings.Repeat("x", launcherLogMaxBytes))
	if err := os.WriteFile(logPath, previousData, 0o600); err != nil {
		t.Fatalf("seed launcher log: %v", err)
	}

	writeLauncherFailureLog(installRoot, "rotated")

	previousPath := filepath.Join(logDirectory, "launcher.previous.log")
	previous, err := os.ReadFile(previousPath)
	if err != nil {
		t.Fatalf("read rotated launcher log: %v", err)
	}
	if len(previous) != len(previousData) {
		t.Fatalf("rotated launcher log size = %d, want %d", len(previous), len(previousData))
	}
	record := readFailureRecord(t, logPath)
	if record.Message != "rotated" {
		t.Fatalf("unexpected record after rotation: %+v", record)
	}
}
