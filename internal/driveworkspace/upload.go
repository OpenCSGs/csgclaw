package driveworkspace

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
)

var (
	ErrUploadFolderExists = errors.New("drive_upload_folder_exists")
	ErrUploadParentFile   = errors.New("drive_upload_parent_file")
)

type UploadTarget interface {
	Upload(context.Context, string, string) error
	Overwrite(context.Context, string, string) error
	stat(context.Context, string) (FileEntry, error)
}

// Check cancellation between chunks both while staging the request and
// while copying the staged file to the mount.
type uploadReader struct {
	ctx context.Context
	src io.Reader
}

func (r uploadReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.src.Read(p)
}

// UploadReader stages a complete source before publishing it on either backend.
// A negative size means the source length is unknown (for example chunked HTTP).
func UploadReader(ctx context.Context, files UploadTarget, rel string, src io.Reader, size int64) error {
	_, err := UploadWithConflict(ctx, files, rel, src, size, "")
	return err
}

// UploadWithConflict applies the user's choice to one file and returns its saved path.
func UploadWithConflict(ctx context.Context, files UploadTarget, rel string, src io.Reader, size int64, conflict string) (string, error) {
	if !ValidFilePath(rel) || (conflict != "" && conflict != "overwrite" && conflict != "rename") {
		return "", ErrFilePath
	}
	tmp, err := os.CreateTemp("", "csgclaw-drive-upload-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	n, copyErr := io.Copy(tmp, uploadReader{ctx, src})
	closeErr := tmp.Close()
	if copyErr != nil {
		return "", copyErr
	}
	if closeErr != nil {
		return "", closeErr
	}
	if size >= 0 && n != size {
		return "", io.ErrUnexpectedEOF
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	switch conflict {
	case "overwrite":
		err = files.Overwrite(ctx, rel, tmp.Name())
	case "rename":
		ext := path.Ext(rel)
		if ext == path.Base(rel) {
			ext = ""
		}
		stem := strings.TrimSuffix(rel, ext)
		for i := 1; ; i++ {
			if err := ctx.Err(); err != nil {
				return "", err
			}
			candidate := fmt.Sprintf("%s (%d)%s", stem, i, ext)
			if err := files.Upload(ctx, candidate, tmp.Name()); !errors.Is(err, ErrFileExists) {
				return candidate, err
			}
		}
	default:
		err = files.Upload(ctx, rel, tmp.Name())
	}
	if errors.Is(err, ErrFileExists) {
		if entry, statErr := files.stat(ctx, rel); statErr == nil && entry.IsDir {
			return "", ErrUploadFolderExists
		}
	}
	return rel, err
}
