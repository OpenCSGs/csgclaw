package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeCompleteApp(t *testing.T, root, directory string) string {
	t.Helper()
	appDir := filepath.Join(root, directory)
	if err := os.MkdirAll(filepath.Join(appDir, "resources"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, "CSGClaw.exe"), []byte("exe"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, "resources", "app.asar"), []byte("asar"), 0o644); err != nil {
		t.Fatal(err)
	}
	return appDir
}

func writeUnpackedApp(t *testing.T, root, directory string) string {
	t.Helper()
	appDir := filepath.Join(root, directory)
	unpacked := filepath.Join(appDir, "resources", "app")
	if err := os.MkdirAll(unpacked, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, "CSGClaw.exe"), []byte("exe"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(unpacked, "package.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	return appDir
}

func TestCompareSemanticVersionsNormalizesFlattenedBeta(t *testing.T) {
	cases := []struct {
		left, right string
		want        int
	}{
		{"0.13.0-beta9", "0.13.0-beta10", -1},
		{"0.13.0-beta10", "0.13.0-beta11", -1},
		{"0.13.0-beta11", "0.13.0", -1},
		{"0.13.0-beta.9", "0.13.0-beta9", 0},
		{"0.13.0-beta.10", "0.13.0-beta10", 0},
		{"0.13.0-beta.09", "0.13.0-beta.9", 0},
		{"0.13.0-beta.9", "0.13.0-beta.09", 0},
		{"0.13.0-beta-9", "0.13.0-beta.9", 0},
		{"0.13.0-beta9-2", "0.13.0-beta10", -1},
		{"0.13.0-alpha1beta2", "0.13.0-alpha1beta10", -1},
		{"0.13.0-beta9x", "0.13.0-beta10", -1},
		{"0.13.0", "0.12.9", 1},
	}
	for _, tc := range cases {
		got, err := compareSemanticVersions(tc.left, tc.right)
		if err != nil {
			t.Fatalf("compare %s %s: %v", tc.left, tc.right, err)
		}
		if got != tc.want {
			t.Fatalf("compare %s %s = %d, want %d", tc.left, tc.right, got, tc.want)
		}
	}
	if _, err := compareSemanticVersions("not-a-version", "0.13.0"); err == nil {
		t.Fatal("expected invalid version error")
	}
}

func TestFindLatestAppDirSkipsDeadAndIncompleteResiduals(t *testing.T) {
	root := t.TempDir()
	// The #464 state: only a .dead marker and Squirrel files remain for beta9.
	residual := filepath.Join(root, "app-0.13.0-beta9")
	if err := os.MkdirAll(residual, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{".dead", "squirrel.exe", "v8_context_snapshot.bin"} {
		if err := os.WriteFile(filepath.Join(residual, name), []byte("residual"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	deadComplete := writeCompleteApp(t, root, "app-0.13.0-beta10")
	if err := os.WriteFile(filepath.Join(deadComplete, ".dead"), []byte("dead"), 0o644); err != nil {
		t.Fatal(err)
	}
	beta11 := writeCompleteApp(t, root, "app-0.13.0-beta11")

	beta12 := writeCompleteApp(t, root, "app-0.13.0-beta12")
	if err := os.Remove(filepath.Join(beta12, "resources", "app.asar")); err != nil {
		t.Fatal(err)
	}
	beta13 := writeCompleteApp(t, root, "app-0.13.0-beta13")
	if err := os.WriteFile(filepath.Join(beta13, ".not-finished"), []byte("pending"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, ".csgclaw-removing-abc-app-0.13.0-beta99"), 0o755); err != nil {
		t.Fatal(err)
	}

	got, err := findLatestAppDir(root, "CSGClaw.exe")
	if err != nil {
		t.Fatalf("findLatestAppDir: %v", err)
	}
	if got != beta11 {
		t.Fatalf("findLatestAppDir = %s, want %s", got, beta11)
	}
}

func TestFindLatestAppDirAcceptsDottedPrereleaseNames(t *testing.T) {
	root := t.TempDir()
	writeCompleteApp(t, root, "app-0.13.0-beta.9")
	beta10 := writeCompleteApp(t, root, "app-0.13.0-beta10")

	got, err := findLatestAppDir(root, "CSGClaw.exe")
	if err != nil {
		t.Fatalf("findLatestAppDir: %v", err)
	}
	if got != beta10 {
		t.Fatalf("findLatestAppDir = %s, want %s", got, beta10)
	}
}

func TestFindLatestAppDirBreaksEquivalentPrereleaseTiesDeterministically(t *testing.T) {
	root := t.TempDir()
	writeCompleteApp(t, root, "app-0.13.0-beta.9")
	writeCompleteApp(t, root, "app-0.13.0-beta-9")
	expected := writeCompleteApp(t, root, "app-0.13.0-beta9")

	got, err := findLatestAppDir(root, "CSGClaw.exe")
	if err != nil {
		t.Fatalf("findLatestAppDir: %v", err)
	}
	if got != expected {
		t.Fatalf("findLatestAppDir = %s, want deterministic tie-break %s", got, expected)
	}
}

func TestFindLatestAppDirSkipsUnpackedAppWithoutAsar(t *testing.T) {
	root := t.TempDir()
	// The packaged Electron build enables OnlyLoadAppFromAsar, so an unpacked
	// resources/app directory is not runnable even when its higher version
	// makes it look newer.
	writeUnpackedApp(t, root, "app-0.13.0-beta12")
	beta11 := writeCompleteApp(t, root, "app-0.13.0-beta11")

	got, err := findLatestAppDir(root, "CSGClaw.exe")
	if err != nil {
		t.Fatalf("findLatestAppDir: %v", err)
	}
	if got != beta11 {
		t.Fatalf("findLatestAppDir = %s, want %s", got, beta11)
	}
}

func TestFindLatestAppDirFallsBackForOnlyUnparseableCompleteDir(t *testing.T) {
	root := t.TempDir()
	// The major component overflows uint64, so semantic parsing fails even
	// though the directory is a complete app-* installation.
	fallback := writeCompleteApp(t, root, "app-999999999999999999999999999999.0.0")

	got, err := findLatestAppDir(root, "CSGClaw.exe")
	if err != nil {
		t.Fatalf("findLatestAppDir: %v", err)
	}
	if got != fallback {
		t.Fatalf("findLatestAppDir = %s, want %s", got, fallback)
	}
}

func TestFindLatestAppDirReportsMissingApplicationPayload(t *testing.T) {
	root := t.TempDir()
	appDir := writeCompleteApp(t, root, "app-0.13.0-beta12")
	if err := os.Remove(filepath.Join(appDir, "resources", "app.asar")); err != nil {
		t.Fatal(err)
	}

	_, err := findLatestAppDir(root, "CSGClaw.exe")
	if err == nil {
		t.Fatal("expected an error when no complete installation exists")
	}
	if !strings.Contains(err.Error(), "missing resources/app.asar") {
		t.Fatalf("error did not explain the missing payload: %v", err)
	}
}

func TestFindLatestAppDirReportsUnpackedAppWithoutAsar(t *testing.T) {
	root := t.TempDir()
	writeUnpackedApp(t, root, "app-0.13.0-beta11")

	_, err := findLatestAppDir(root, "CSGClaw.exe")
	if err == nil {
		t.Fatal("expected an error when only an unpacked app directory exists")
	}
	if !strings.Contains(err.Error(), "missing resources/app.asar") {
		t.Fatalf("error did not explain the missing asar payload: %v", err)
	}
}

func TestFindLatestAppDirRejectsSymlinkedExecutable(t *testing.T) {
	root := t.TempDir()
	realDir := writeCompleteApp(t, root, "real-app")
	appDir := writeCompleteApp(t, root, "app-0.13.0-beta11")
	executable := filepath.Join(appDir, "CSGClaw.exe")
	if err := os.Remove(executable); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(realDir, "CSGClaw.exe"), executable); err != nil {
		t.Skipf("symlink is unavailable in this environment: %v", err)
	}

	if _, err := findLatestAppDir(root, "CSGClaw.exe"); err == nil {
		t.Fatal("expected a symlinked executable to be rejected")
	}
}

func TestFindLatestAppDirPrefersStableOverPrerelease(t *testing.T) {
	root := t.TempDir()
	writeCompleteApp(t, root, "app-0.13.0-beta11")
	stable := writeCompleteApp(t, root, "app-0.13.0")
	got, err := findLatestAppDir(root, "CSGClaw.exe")
	if err != nil {
		t.Fatalf("findLatestAppDir: %v", err)
	}
	if got != stable {
		t.Fatalf("findLatestAppDir = %s, want %s", got, stable)
	}
}

func TestFindLatestAppDirNoCompleteInstall(t *testing.T) {
	root := t.TempDir()
	residual := filepath.Join(root, "app-0.13.0-beta9")
	if err := os.MkdirAll(residual, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(residual, ".dead"), []byte("dead"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := findLatestAppDir(root, "CSGClaw.exe"); err == nil {
		t.Fatal("expected an error when no complete installation exists")
	}
}
