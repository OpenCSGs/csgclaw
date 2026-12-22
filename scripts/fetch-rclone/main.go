// Fetch the upstream rclone binary for the target, including when cross-packaging.
package main

import (
	"archive/zip"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"csgclaw/internal/winfsp"
)

const version = "v1.76.0"

// The ZIP and executable digests come from the same pinned upstream release.
type rcloneChecksums struct {
	archive string
	binary  string
}

const readmeSHA256 = "4a027cfdcc784dc5164a6c67a4c98df7e37ec40ce893b22c6fc676da3068d88a"

var checksums = map[string]rcloneChecksums{
	"osx-arm64":     {"e72dc90b70f4947a7b72b61bde4a4fbba5777b2874fb448951ffdde67ebd0ab7", "da7c43d491e41966f4af7f5f4ac34f7dac2c8866e3675393ef0316ebc57ccd42"},
	"osx-amd64":     {"4f5835733d52b818340f97b1fc0348a70461534d123363a183ca2b660219595a", "bb30e446216e1d9f2a3121ea81e61e0627672087d0445be91e120373cd4968cf"},
	"linux-amd64":   {"b00f00b3266c3764413afe599d3ec316f6f43b3e0ea8a0bc1d186d2133e46df7", "62e4d3e5432f2c685f1834b8bb342058ff0611c99d048aeb44bb8d8fd611527e"},
	"linux-arm64":   {"ee169016675e23a69d77240565133ff7dbc9b33d16fa8f7053d4af39f1eaeb78", "ee07f4d157b53d7b3e4f428aa292b30c1958525eb43afa49291b9b6e988a0ea3"},
	"windows-amd64": {"8b4fd2737ade4e70c057ef4a49deb7cffe94b0fb9d7587c189d149823f21a1dc", "acd80683e23151e93bbe0d6ffa74d26e542ec510332f630beecb9944f8d1a623"},
}

func main() {
	if len(os.Args) != 4 {
		fmt.Fprintln(os.Stderr, "usage: fetch-rclone GOOS GOARCH OUTPUT_DIR")
		os.Exit(2)
	}
	if err := install(os.Args[1], os.Args[2], os.Args[3]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func install(goos, arch, dir string) error {
	binary := "rclone"
	if goos == "windows" {
		binary += ".exe"
	}
	if goos == "darwin" {
		goos = "osx"
	}
	platform := goos + "-" + arch
	want, ok := checksums[platform]
	if !ok {
		return fmt.Errorf("unsupported rclone target %s", platform)
	}
	needRclone := !matchesFile(filepath.Join(dir, binary), want.binary, true) || !matchesFile(filepath.Join(dir, "rclone-README.txt"), readmeSHA256, false)
	needWinFsp := goos == "windows" && !matchesFile(filepath.Join(dir, winfsp.InstallerName), winfsp.InstallerSHA256, false)
	if needRclone || needWinFsp {
		name := "rclone-" + version + "-" + platform
		if err := installArtifacts(dir, name, binary, want.archive, needRclone, needWinFsp); err != nil {
			return err
		}
	}
	if goos == "windows" && runtime.GOOS == "windows" && runtime.GOARCH == arch {
		exe, err := filepath.Abs(filepath.Join(dir, binary))
		if err != nil {
			return err
		}
		if err := exec.Command(exe, "version").Run(); err != nil {
			return fmt.Errorf("verify bundled rclone.exe: %w", err)
		}
	}
	return nil
}

func installArtifacts(dir, name, binary, archiveSHA string, needRclone, needWinFsp bool) error {
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	work, err := os.MkdirTemp(dir, ".rclone-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	cache := work
	if root, err := os.UserCacheDir(); err == nil {
		shared := filepath.Join(root, "csgclaw", "drive-downloads")
		if os.MkdirAll(shared, 0700) == nil {
			cache = shared
		}
	}
	if needRclone {
		archive, err := cachedArtifact(cache, "https://downloads.rclone.org/"+version+"/"+name+".zip", archiveSHA)
		if err != nil {
			return err
		}
		if err := extractRclone(archive, name, binary, work, dir); err != nil {
			return err
		}
	}
	if needWinFsp {
		installer, err := cachedArtifact(cache, winfsp.InstallerURL, winfsp.InstallerSHA256)
		if err != nil {
			return fmt.Errorf("fetch WinFsp installer: %w", err)
		}
		src, err := os.Open(installer)
		if err != nil {
			return err
		}
		defer src.Close()
		if err := installFile(work, dir, winfsp.InstallerName, 0644, src); err != nil {
			return err
		}
	}
	return nil
}

func extractRclone(archive, name, binary, work, dir string) error {
	zr, err := zip.OpenReader(archive)
	if err != nil {
		return err
	}
	defer zr.Close()
	for _, item := range []struct {
		source, dest string
		mode         os.FileMode
	}{{binary, binary, 0755}, {"README.txt", "rclone-README.txt", 0644}} {
		src, err := zr.Open(name + "/" + item.source)
		if err != nil {
			return err
		}
		err = installFile(work, dir, item.dest, item.mode, src)
		src.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func installFile(work, dir, name string, mode os.FileMode, src io.Reader) error {
	temp := filepath.Join(work, name)
	dst, err := os.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(dst, src)
	closeErr := dst.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(temp, filepath.Join(dir, name))
}

func matchesFile(file, want string, executable bool) bool {
	info, err := os.Lstat(file)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	if executable && runtime.GOOS != "windows" && info.Mode().Perm()&0100 == 0 {
		return false
	}
	f, err := os.Open(file)
	if err != nil {
		return false
	}
	defer f.Close()
	digest := sha256.New()
	_, err = io.Copy(digest, f)
	return err == nil && fmt.Sprintf("%x", digest.Sum(nil)) == want
}

func cachedArtifact(cache, address, want string) (string, error) {
	file := filepath.Join(cache, want+"-"+filepath.Base(address))
	if matchesFile(file, want, false) {
		return file, nil
	}
	src, err := openArtifact(address)
	if err != nil {
		return "", err
	}
	defer src.Close()
	tmp, err := os.CreateTemp(cache, ".download-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	digest := sha256.New()
	_, err = io.Copy(io.MultiWriter(tmp, digest), src)
	closeErr := tmp.Close()
	if err != nil {
		return "", err
	}
	if closeErr != nil {
		return "", closeErr
	}
	if fmt.Sprintf("%x", digest.Sum(nil)) != want {
		return "", fmt.Errorf("checksum mismatch for %s", address)
	}
	if err := os.Rename(tmp.Name(), file); err != nil && !matchesFile(file, want, false) {
		return "", err
	}
	return file, nil
}

// Builders can use a local mirror of the pinned archives, including for offline releases.
func openArtifact(address string) (io.ReadCloser, error) {
	if dir := os.Getenv("CSGCLAW_DRIVE_DOWNLOAD_DIR"); dir != "" {
		return os.Open(filepath.Join(dir, filepath.Base(address)))
	}
	client := http.Client{Timeout: 4 * time.Minute}
	res, err := client.Get(address)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		return nil, fmt.Errorf("download %s: HTTP %d", address, res.StatusCode)
	}
	return res.Body, nil
}
