package driveworkspace

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os/exec"
	"path"
	"strings"
)

// One authenticated rclone process serves metadata and literal object reads for this download.
type remoteDownload struct {
	control *rcloneControl
	account account
}

func (f *Files) openDownload(ctx context.Context) (downloadReader, func(), error) {
	cmd := exec.Command(f.binary, "rcd", "--rc-addr", "127.0.0.1:0", "--rc-serve", "--rc-server-write-timeout", "0s", "--retries", "1")
	control, err := startRcloneControl(ctx, cmd, f.account, true)
	if err != nil {
		return nil, nil, downloadRequestError(ctx)
	}
	return &remoteDownload{control: control, account: f.account}, control.terminate, nil
}

func downloadRequestError(ctx context.Context) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return ErrFileTransfer
}

// An rclone session caches its AWS credentials. Recheck the active account between entries.
func (d *remoteDownload) checkAccount(ctx context.Context) error {
	_, err := currentDriveCredentials(ctx, d.account.owner, d.account.Bucket, d.account.s3)
	if err != nil {
		return downloadRequestError(ctx)
	}
	return nil
}

func (d *remoteDownload) metadata(ctx context.Context, method, rel string, result any) error {
	if err := d.checkAccount(ctx); err != nil {
		return err
	}
	params := map[string]any{
		"fs":     d.account.remote(""),
		"remote": rel,
		"opt":    map[string]bool{"noMimeType": true},
	}
	res, err := d.control.post(ctx, method, params)
	if err != nil {
		return downloadRequestError(ctx)
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusOK:
		if err := json.NewDecoder(res.Body).Decode(result); err != nil {
			return downloadRequestError(ctx)
		}
		return nil
	case http.StatusNotFound:
		return ErrFileMissing
	default:
		return ErrFileTransfer
	}
}

func (d *remoteDownload) stat(ctx context.Context, rel string) (FileEntry, error) {
	var result struct{ Item *FileEntry }
	if err := d.metadata(ctx, "operations/stat", rel, &result); err != nil {
		return FileEntry{}, err
	}
	if result.Item == nil {
		return FileEntry{}, ErrFileMissing
	}
	return *result.Item, nil
}

func (d *remoteDownload) downloadChildren(ctx context.Context, rel string) ([]FileEntry, error) {
	var result struct{ List []FileEntry }
	listErr := d.metadata(ctx, "operations/list", rel, &result)
	// S3 may return an empty listing when a prefix disappears. Verify the directory after listing.
	entry, err := d.stat(ctx, rel)
	if err != nil {
		return nil, err
	}
	if !entry.IsDir {
		return nil, ErrDownloadTypeChanged
	}
	if listErr != nil {
		return nil, listErr
	}
	for _, child := range result.List {
		if !ValidFilePath(child.Name) || strings.Contains(child.Name, "/") || child.Path != path.Join(rel, child.Name) {
			return nil, &EntryError{Path: child.Path, Err: ErrFilePath}
		}
	}
	return result.List, nil
}

func (d *remoteDownload) DownloadFile(ctx context.Context, rel string, dst io.Writer) error {
	if err := d.checkAccount(ctx); err != nil {
		return err
	}
	// The RC file endpoint without a trailing slash opens exactly one object.
	res, err := d.control.request(ctx, http.MethodGet, "[drive:]/"+d.account.Bucket+"/"+rel, nil)
	if err != nil {
		return downloadRequestError(ctx)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		entry, err := d.stat(ctx, rel)
		if err != nil {
			return err
		}
		if entry.IsDir {
			return ErrDownloadTypeChanged
		}
		return ErrFileTransfer
	}
	if _, err := io.Copy(dst, res.Body); err != nil {
		return downloadRequestError(ctx)
	}
	return nil
}
