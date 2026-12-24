package driveworkspace

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os/exec"
	"path"
	"strings"

	"csgclaw/internal/utils/filebrowse"
)

// One authenticated rclone process serves metadata and literal object reads for this download.
type remoteDownload struct {
	control *rcloneControl
	account account
}

func (f *Files) openDownload(ctx context.Context) (downloadReader, func(), error) {
	cmd := exec.Command(f.binary, "rcd", "--rc-addr", "127.0.0.1:0", "--rc-serve", "--rc-server-write-timeout", "0s", "--retries", "1")
	control, err := startRcloneControl(ctx, cmd, f.account)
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
	_, err := currentDriveCredentials(ctx, d.account.owner, d.account.s3Target)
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
	children := result.List[:0]
	for _, child := range result.List {
		if !ValidFilePath(child.Name) || strings.Contains(child.Name, "/") || child.Path != path.Join(rel, child.Name) {
			return nil, &EntryError{Path: child.Path, Err: ErrFilePath}
		}
		if !child.IsDir && mayBeAppleDouble(child.Name) {
			read := sidecarRange(func(byteRange string) (io.ReadCloser, error) {
				res, err := d.openFile(ctx, child.Path, http.MethodGet, byteRange)
				if err != nil {
					return nil, err
				}
				return res.Body, nil
			})
			if metadata, _ := isAppleDouble(read, child.Size); metadata {
				continue
			}
		}
		children = append(children, child)
	}
	return children, nil
}

func (d *remoteDownload) openFile(ctx context.Context, rel, method, byteRange string) (*http.Response, error) {
	if err := d.checkAccount(ctx); err != nil {
		return nil, err
	}
	// The RC file endpoint without a trailing slash opens exactly one object.
	res, err := d.control.request(ctx, method, "[drive:]/"+d.account.Bucket+"/"+rel, nil, byteRange)
	if err != nil {
		return nil, downloadRequestError(ctx)
	}
	switch res.StatusCode {
	case http.StatusOK:
		return res, nil
	case http.StatusPartialContent, http.StatusRequestedRangeNotSatisfiable, http.StatusBadRequest:
		if byteRange != "" {
			return res, nil
		}
	}
	res.Body.Close()
	entry, err := d.stat(ctx, rel)
	if err != nil {
		return nil, err
	}
	if entry.IsDir {
		return nil, ErrDownloadTypeChanged
	}
	return nil, ErrFileTransfer
}

func (d *remoteDownload) DownloadFile(ctx context.Context, rel string, dst io.Writer) error {
	res, err := d.openFile(ctx, rel, http.MethodGet, "")
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if _, err := io.Copy(dst, res.Body); err != nil {
		return downloadRequestError(ctx)
	}
	return nil
}

func (d *remoteDownload) serveContent(w http.ResponseWriter, r *http.Request, rel string) error {
	byteRange := r.Header.Get("Range")
	// rclone serves single ranges. A full response also honors conditional range requests.
	if strings.Contains(byteRange, ",") || r.Header.Get("If-Range") != "" {
		byteRange = ""
	}
	res, err := d.openFile(r.Context(), rel, r.Method, byteRange)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if value := res.Header.Get("Content-Range"); value != "" {
		w.Header().Set("Content-Range", value)
	}
	if res.StatusCode == http.StatusRequestedRangeNotSatisfiable || res.StatusCode == http.StatusBadRequest {
		w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
		return nil
	}
	for _, field := range []string{"Accept-Ranges", "Content-Length", "Content-Type", "Last-Modified"} {
		if value := res.Header.Get(field); value != "" {
			w.Header().Set(field, value)
		}
	}
	filebrowse.SetContentHeaders(w.Header(), path.Base(rel))
	w.WriteHeader(res.StatusCode)
	if r.Method == http.MethodHead {
		return nil
	}
	if _, err := io.Copy(w, res.Body); err != nil {
		panic(http.ErrAbortHandler)
	}
	return nil
}
