package driveworkspace

import (
	"context"
	"io"
	"os"
)

// UploadReader stages a complete source before publishing it on either backend.
// A negative size means the source length is unknown (for example chunked HTTP).
func UploadReader(ctx context.Context, files interface {
	Upload(context.Context, string, string) error
}, rel string, src io.Reader, size int64) error {
	if !ValidFilePath(rel) {
		return ErrFilePath
	}
	tmp, err := os.CreateTemp("", "csgclaw-drive-upload-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	n, copyErr := io.Copy(tmp, src)
	closeErr := tmp.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	if size >= 0 && n != size {
		return io.ErrUnexpectedEOF
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return files.Upload(ctx, rel, tmp.Name())
}
