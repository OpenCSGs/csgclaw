package driveworkspace

import (
	"context"
	"errors"
	"io"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
)

// Run an action after io.Copy has written the previous chunk.
type uploadStep func()

func (step uploadStep) Read([]byte) (int, error) {
	step()
	return 0, io.EOF
}

func TestCanceledUploadStopsReading(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	tail := strings.NewReader("unused")
	src := io.MultiReader(uploadStep(cancel), strings.NewReader("first"), tail)
	err := UploadReader(ctx, MountedFiles{}, "target", src, -1)
	if !errors.Is(err, context.Canceled) || tail.Len() != len("unused") {
		t.Fatalf("remaining bytes = %d, err = %v", tail.Len(), err)
	}
}

func TestMountedCanceledUpload(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	files := MountedFiles{Root: root}
	if err := root.WriteFile("original", []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"new", "original"} {
		ctx, cancel := context.WithCancel(t.Context())
		src := io.MultiReader(strings.NewReader("partial"), uploadStep(cancel))
		err := files.writeUpload(ctx, name, src, name == "original")
		cancel()
		if !errors.Is(err, context.Canceled) {
			t.Errorf("upload %q: %v", name, err)
		}
	}
	entries, err := files.List(t.Context(), "")
	if err != nil || len(entries) != 1 || entries[0].Name != "original" {
		t.Fatalf("leftover upload: %+v, %v", entries, err)
	}
	if got, err := root.ReadFile("original"); err != nil || string(got) != "keep" {
		t.Fatalf("original: %q, %v", got, err)
	}
}

func TestMountedCancellationPreservesReplacement(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not allow renaming over an open destination")
	}
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	files := MountedFiles{Root: root}
	if err := root.WriteFile("replacement", []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	src := io.MultiReader(strings.NewReader("partial"), uploadStep(func() {
		if err := root.Rename("replacement", "target"); err != nil {
			t.Error(err)
		}
		cancel()
	}))
	if err := files.writeUpload(ctx, "target", src, false); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if got, err := root.ReadFile("target"); err != nil || string(got) != "keep" {
		t.Fatalf("replacement: %q, %v", got, err)
	}
}

func TestMountedCanceledDelete(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	files := MountedFiles{Root: root}
	if err := files.EnsureDirectory(t.Context(), "docs"); err != nil {
		t.Fatal(err)
	}
	if err := root.WriteFile("docs/file", []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, name := range []string{"docs/file", "docs"} {
		if err := files.Delete(ctx, name, name == "docs"); !errors.Is(err, context.Canceled) {
			t.Errorf("delete %q: %v", name, err)
		}
	}
	if got, err := root.ReadFile("docs/file"); err != nil || string(got) != "keep" {
		t.Fatalf("deleted contents: %q, %v", got, err)
	}
}

func TestConcurrentUploadDirectories(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	files := MountedFiles{Root: root}
	var group sync.WaitGroup
	for range 8 {
		group.Go(func() {
			if err := files.EnsureDirectory(t.Context(), "one/two/empty"); err != nil {
				t.Error(err)
			}
		})
	}
	group.Wait()
	if err := files.Mkdir(t.Context(), "one/two/empty"); !errors.Is(err, ErrFileExists) {
		t.Fatalf("ordinary mkdir: %v", err)
	}
	if err := root.WriteFile("one/file", nil, 0600); err != nil {
		t.Fatal(err)
	}
	var entry *EntryError
	err = files.EnsureDirectory(t.Context(), "one/file/empty")
	if !errors.Is(err, ErrUploadParentFile) || !errors.As(err, &entry) || entry.Path != "one/file" {
		t.Fatalf("parent conflict: %v", err)
	}
}
