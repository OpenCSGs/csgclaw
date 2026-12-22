package workspace

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const MaxUploadBytes = 50 << 20

// Turn identifies the workspace and lifetime of one active runtime turn.
type Turn struct {
	Context   context.Context
	Directory string
}

func (t Turn) WithUpload(ctx context.Context, path string, consume func(context.Context, string, int64, io.Reader) error) error {
	operationCtx, cancel := context.WithCancel(t.Context)
	defer cancel()
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
		stop := context.AfterFunc(ctx, cancel)
		defer stop()
	}
	return WithUploadFile(t.Directory, path, func(file *os.File, size int64) error {
		if err := operationCtx.Err(); err != nil {
			return err
		}
		body := io.LimitReader(ContextReader{Context: operationCtx, Reader: file}, size)
		return consume(operationCtx, filepath.Base(filepath.Clean(strings.TrimSpace(path))), size, body)
	})
}

type ContextReader struct {
	Context context.Context
	Reader  io.Reader
}

func (r ContextReader) Read(p []byte) (int, error) {
	if err := r.Context.Err(); err != nil {
		return 0, err
	}
	return r.Reader.Read(p)
}

// Native and App-backed uploads share the same filesystem boundary, including
// nonblocking opens so a FIFO cannot stall a request before regular-file checks.
func WithUploadFile(directory, path string, consume func(*os.File, int64) error) error {
	path = strings.TrimSpace(path)
	cleaned := filepath.Clean(path)
	if path == "" || cleaned == "." || filepath.IsAbs(cleaned) || filepath.VolumeName(cleaned) != "" || cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) {
		return fmt.Errorf("path must stay within the Runtime workspace")
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		return fmt.Errorf("open Runtime workspace: %w", err)
	}
	defer root.Close()
	file, err := openUploadFile(root, cleaned)
	if err != nil {
		return fmt.Errorf("open upload file: %w", err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("upload path must reference a regular file")
	}
	if info.Size() > MaxUploadBytes {
		return fmt.Errorf("upload file exceeds %d bytes", MaxUploadBytes)
	}
	return consume(file, info.Size())
}
