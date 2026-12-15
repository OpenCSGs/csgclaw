package driveworkspace

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
)

func TestMountedSearchAndInterruptedUpload(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	files := MountedFiles{Root: root}
	if err := root.Mkdir("nested", 0700); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < searchPageSize+1; i++ {
		if err := root.WriteFile(fmt.Sprintf("nested/Report-%03d", i), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	page, err := files.Search(t.Context(), nil, "REPORT", 0)
	if err != nil || len(page.Entries) != searchPageSize || page.NextCursor == 0 {
		t.Fatalf("first page = %d, %d, %v", len(page.Entries), page.NextCursor, err)
	}
	last, err := files.Search(t.Context(), nil, "report", page.NextCursor)
	if err != nil || len(last.Entries) != 1 || last.Entries[0].Path != "nested/Report-100" || last.NextCursor != 0 {
		t.Fatal(last, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := files.Search(ctx, nil, "report", 0); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := UploadReader(t.Context(), files, "partial/file", strings.NewReader("short"), 12); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatal(err)
	}
	if _, err := root.Stat("partial"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("published incomplete upload: %v", err)
	}
}
