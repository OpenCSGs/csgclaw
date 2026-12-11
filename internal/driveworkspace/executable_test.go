package driveworkspace

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

// Run the package's real lookup from a relocated executable with an empty PATH.
func TestBundledRcloneWithoutPath(t *testing.T) {
	if os.Getenv("CSGCLAW_TEST_BUNDLED_RCLONE") == "1" {
		path, err := executable()
		if err != nil {
			t.Fatal(err)
		}
		if !filepath.IsAbs(path) {
			t.Fatalf("expected absolute rclone path, got %q", path)
		}
		if err := exec.Command(path, "-test.run=^$").Run(); err != nil {
			t.Fatal(err)
		}
		return
	}
	dir := filepath.Join(t.TempDir(), "CSGClaw package", "bin")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	suffix := ""
	if runtime.GOOS == "windows" {
		suffix = ".exe"
	}
	backend := filepath.Join(dir, "csgclaw"+suffix)
	image, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(backend, image, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(backend, filepath.Join(dir, "rclone"+suffix)); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(backend, "-test.run=^TestBundledRcloneWithoutPath$")
	cmd.Dir = t.TempDir()
	cmd.Env = append(os.Environ(), "PATH=", "CSGCLAW_TEST_BUNDLED_RCLONE=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("bundled launch: %v: %s", err, out)
	}
}
