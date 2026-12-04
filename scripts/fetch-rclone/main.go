// Fetch the upstream rclone binary for the target, including when cross-packaging.
package main

import (
	"archive/zip"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

const version = "v1.76.0"

var checksums = map[string]string{
	"osx-arm64":     "e72dc90b70f4947a7b72b61bde4a4fbba5777b2874fb448951ffdde67ebd0ab7",
	"osx-amd64":     "4f5835733d52b818340f97b1fc0348a70461534d123363a183ca2b660219595a",
	"linux-amd64":   "b00f00b3266c3764413afe599d3ec316f6f43b3e0ea8a0bc1d186d2133e46df7",
	"linux-arm64":   "ee169016675e23a69d77240565133ff7dbc9b33d16fa8f7053d4af39f1eaeb78",
	"windows-amd64": "8b4fd2737ade4e70c057ef4a49deb7cffe94b0fb9d7587c189d149823f21a1dc",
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
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	work, err := os.MkdirTemp(dir, ".rclone-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	name := "rclone-" + version + "-" + platform
	archive := filepath.Join(work, "download.zip")
	if err := download(archive, "https://downloads.rclone.org/"+version+"/"+name+".zip", want); err != nil {
		return err
	}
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
		dst, err := os.OpenFile(filepath.Join(work, item.dest), os.O_CREATE|os.O_EXCL|os.O_WRONLY, item.mode)
		if err != nil {
			src.Close()
			return err
		}
		_, err = io.Copy(dst, src)
		closeErr := dst.Close()
		src.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
		if err = os.Rename(filepath.Join(work, item.dest), filepath.Join(dir, item.dest)); err != nil {
			return err
		}
	}
	return nil
}
func download(file, address, want string) error {
	client := http.Client{Timeout: 4 * time.Minute}
	res, err := client.Get(address)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return fmt.Errorf("download rclone: HTTP %d", res.StatusCode)
	}
	f, err := os.Create(file)
	if err != nil {
		return err
	}
	digest := sha256.New()
	_, err = io.Copy(io.MultiWriter(f, digest), res.Body)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if fmt.Sprintf("%x", digest.Sum(nil)) != want {
		return fmt.Errorf("rclone archive checksum mismatch")
	}
	return nil
}
