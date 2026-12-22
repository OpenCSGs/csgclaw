// Fetch the pinned Cua Driver for the target, running on the build host.
package main

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const version = "0.76.7"

// Digests from https://github.com/trycua/cua/releases/tag/cua-driver-rs-v0.76.7
var digests = map[string]string{
	"darwin-universal": "71958881656f428ef9eb868fc7ef5add47199fdfe432fb942b557714dff6a7da",
	"linux-arm64":      "f50338aee93549956285210db69fb0b67dc26d95fe919cdb78deef0d2e2435ae",
	"linux-x86_64":     "6a6a4a4227b36a8e3e68f1ca7baa3fec38353622ec0d8b8694fbf74a9ef922f8",
	"windows-arm64":    "4f4c10d8b0b7ab237542d306a3e87d86511005f3a1554ebacdfaa9e04d922fb2",
	"windows-x86_64":   "56dd30a79899235662e46a2d4f7f01339921391a97fa405c92775e8c75546824",
}

func main() {
	if len(os.Args) != 4 {
		fmt.Fprintln(os.Stderr, "usage: fetch-cua-driver GOOS GOARCH OUTPUT_DIR")
		os.Exit(2)
	}
	if err := install(os.Args[1], os.Args[2], os.Args[3]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func target(platform, arch string) (string, string, error) {
	if arch != "amd64" && arch != "arm64" {
		return "", "", fmt.Errorf("unsupported Cua Driver architecture %s", arch)
	}
	if arch == "amd64" {
		arch = "x86_64"
	}
	if platform == "darwin" {
		arch = "universal"
	}
	key := platform + "-" + arch
	digest, ok := digests[key]
	if !ok {
		return "", "", fmt.Errorf("unsupported Cua Driver target %s", key)
	}
	ext := ".tar.gz"
	if platform == "windows" {
		ext = ".zip"
	}
	return "cua-driver-rs-" + version + "-" + key + "-binary" + ext, digest, nil
}

func verified(path, digest string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	sum := sha256.New()
	_, err = io.Copy(sum, f)
	return err == nil && fmt.Sprintf("%x", sum.Sum(nil)) == digest
}

func install(platform, arch, dir string) error {
	name, digest, err := target(platform, arch)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	work, err := os.MkdirTemp(dir, ".cua-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	cache := work
	if root, err := os.UserCacheDir(); err == nil {
		shared := filepath.Join(root, "csgclaw", "cua-downloads")
		if os.MkdirAll(shared, 0700) == nil {
			cache = shared
		}
	}
	path := filepath.Join(cache, name)
	if !verified(path, digest) {
		tmp, err := os.CreateTemp(cache, ".download-")
		if err != nil {
			return err
		}
		tmp.Close()
		defer os.Remove(tmp.Name())
		url := "https://github.com/trycua/cua/releases/download/cua-driver-rs-v" + version + "/" + name
		cmd := exec.Command("curl", "-fsSL", "--retry", "3", "-o", tmp.Name(), url)
		cmd.Stderr = os.Stderr
		if err = cmd.Run(); err != nil {
			return fmt.Errorf("download %s: %w", name, err)
		}
		if !verified(tmp.Name(), digest) {
			return fmt.Errorf("checksum mismatch for %s", name)
		}
		if err = os.Rename(tmp.Name(), path); err != nil && !verified(path, digest) {
			return err
		}
	}
	binaries := []string{"cua-driver", "cua-cursor-theme"}
	suffix := ""
	if platform == "windows" {
		suffix = ".exe"
		binaries = append(binaries, "cua-driver-uia")
	}
	for _, base := range binaries {
		binary := base + suffix
		out := filepath.Join(work, binary)
		if err := extract(path, binary, out); err != nil {
			return err
		}
		if err := os.Rename(out, filepath.Join(dir, binary)); err != nil {
			return err
		}
	}
	return nil
}

func extract(path, name, out string) error {
	save := func(r io.Reader) error {
		f, err := os.OpenFile(out, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0755)
		if err != nil {
			return err
		}
		_, err = io.Copy(f, r)
		closeErr := f.Close()
		if err != nil {
			return err
		}
		return closeErr
	}
	if strings.HasSuffix(path, ".zip") {
		z, err := zip.OpenReader(path)
		if err != nil {
			return err
		}
		defer z.Close()
		r, err := z.Open(name)
		if err != nil {
			return err
		}
		defer r.Close()
		return save(r)
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err != nil {
			return fmt.Errorf("extract %s: %w", name, err)
		}
		if h.Name == name && h.Typeflag == tar.TypeReg {
			return save(tr)
		}
	}
}
