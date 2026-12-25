package driveworkspace

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"testing"
	"time"
)

// Replace or remove an entry after enumeration but before its data is opened.
type changingDownloadSource struct {
	downloadReader
	beforeFile      func(string)
	beforeDirectory func(string)
}

func (f changingDownloadSource) DownloadFile(ctx context.Context, rel string, dst io.Writer) error {
	if f.beforeFile != nil {
		f.beforeFile(rel)
	}
	return f.downloadReader.DownloadFile(ctx, rel, dst)
}
func (f changingDownloadSource) downloadChildren(ctx context.Context, rel string) ([]FileEntry, error) {
	if f.beforeDirectory != nil {
		f.beforeDirectory(rel)
	}
	return f.downloadReader.downloadChildren(ctx, rel)
}
func TestDownloadChangedChild(t *testing.T) {
	for _, tc := range []struct {
		name           string
		isDir, replace bool
		want           error
	}{
		{"file disappears", false, false, ErrFileMissing},
		{"file becomes a directory", false, true, ErrDownloadTypeChanged},
		{"directory disappears", true, false, ErrFileMissing},
		{"directory becomes a file", true, true, ErrDownloadTypeChanged},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, err := os.OpenRoot(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			if err := root.Mkdir("Project", 0700); err != nil {
				t.Fatal(err)
			}
			const child = "Project/child"
			if tc.isDir {
				err = root.Mkdir(child, 0700)
			} else {
				err = root.WriteFile(child, []byte("original"), 0600)
			}
			if err != nil {
				t.Fatal(err)
			}
			source := changingDownloadSource{downloadReader: MountedFiles{Root: root}}
			change := func(rel string) {
				if rel != child {
					return
				}
				if err := root.Remove(child); err != nil {
					t.Fatal(err)
				}
				if tc.replace {
					if tc.isDir {
						err = root.WriteFile(child, []byte("replacement"), 0600)
					} else {
						err = root.Mkdir(child, 0700)
					}
					if err != nil {
						t.Fatal(err)
					}
				}
			}
			if tc.isDir {
				source.beforeDirectory = change
			} else {
				source.beforeFile = change
			}
			var staged bytes.Buffer
			name, kind, err := writeDownload(t.Context(), source, "", []DownloadEntry{{Name: "Project", IsDir: true}}, &staged)
			var item *EntryError
			if name != "" || kind != "" || !errors.Is(err, tc.want) || !errors.As(err, &item) || item.Path != child {
				t.Fatalf("download: %q %q %v", name, kind, err)
			}
		})
	}
}

type downloadWriteFunc func([]byte) (int, error)

func (f downloadWriteFunc) Write(b []byte) (int, error) { return f(b) }

func TestMountedDownloadRejectsChangesDuringCopy(t *testing.T) {
	for _, size := range []int{128 << 10, 1} {
		t.Run(fmt.Sprintf("new_size_%d", size), func(t *testing.T) {
			root, err := os.OpenRoot(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			const key = "file.bin"
			if err := root.WriteFile(key, bytes.Repeat([]byte("a"), 128<<10), 0600); err != nil {
				t.Fatal(err)
			}
			// Change the open file after the first block, including an overwrite
			// that preserves the length. Use a distinct timestamp on every OS.
			written := 0
			dst := downloadWriteFunc(func(p []byte) (int, error) {
				if written == 0 {
					if err := root.WriteFile(key, bytes.Repeat([]byte("b"), size), 0600); err != nil {
						t.Fatal(err)
					}
					modified := time.Now().Add(-time.Hour)
					if err := root.Chtimes(key, modified, modified); err != nil {
						t.Fatal(err)
					}
				}
				written += len(p)
				return len(p), nil
			})
			name, kind, err := WriteDownload(t.Context(), MountedFiles{Root: root}, "", []DownloadEntry{{Name: key}}, dst)
			if written == 0 || name != "" || kind != "" || !errors.Is(err, ErrFileTransfer) {
				t.Fatalf("changed download after %d bytes: %q %q %v", written, name, kind, err)
			}
		})
	}
}
