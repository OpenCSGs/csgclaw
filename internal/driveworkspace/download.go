package driveworkspace

import (
	"archive/zip"
	"context"
	"errors"
	"io"
	"net/http"
	"path"
	"strings"
)

var (
	ErrDownloadTypeChanged = errors.New("drive_download_type_changed")
	ErrDownloadUnsupported = errors.New("drive_download_unsupported_entry")
)

// EntryError identifies the drive-relative entry that stopped a transfer.
type EntryError struct {
	Path string
	Err  error
}

func (e *EntryError) Error() string { return e.Path + ": " + e.Err.Error() }
func (e *EntryError) Unwrap() error { return e.Err }

type DownloadEntry struct {
	Name  string
	IsDir bool
}

// DownloadSource opens the reader used for the full selection.
type DownloadSource interface {
	openDownload(context.Context) (downloadReader, func(), error)
}

type downloadReader interface {
	serveContent(http.ResponseWriter, *http.Request, string) error
	stat(context.Context, string) (FileEntry, error)
	downloadChildren(context.Context, string) ([]FileEntry, error)
	DownloadFile(context.Context, string, io.Writer) error
}

// ServeFileContent streams one drive file from the same source used for downloads.
func ServeFileContent(w http.ResponseWriter, r *http.Request, files DownloadSource, rel string) error {
	if !ValidFilePath(rel) {
		return ErrFilePath
	}
	reader, closeDownload, err := files.openDownload(r.Context())
	if err != nil {
		return err
	}
	if closeDownload != nil {
		defer closeDownload()
	}
	return reader.serveContent(w, r, rel)
}

// WriteDownload preserves a single file verbatim and archives all other selections.
func WriteDownload(ctx context.Context, files DownloadSource, dir string, selected []DownloadEntry, dst io.Writer) (filename, mediaType string, err error) {
	if len(selected) == 0 || (dir != "" && !ValidFilePath(dir)) {
		return "", "", ErrFilePath
	}
	seen := make(map[string]bool, len(selected))
	for _, item := range selected {
		if !ValidFilePath(item.Name) || strings.Contains(item.Name, "/") || seen[item.Name] {
			return "", "", ErrFilePath
		}
		seen[item.Name] = true
	}
	reader, closeDownload, err := files.openDownload(ctx)
	if err != nil {
		return "", "", err
	}
	if closeDownload != nil {
		defer closeDownload()
	}
	return writeDownload(ctx, reader, dir, selected, dst)
}

func (f MountedFiles) openDownload(context.Context) (downloadReader, func(), error) {
	return f, nil, nil
}

func writeDownload(ctx context.Context, files downloadReader, dir string, selected []DownloadEntry, dst io.Writer) (filename, mediaType string, err error) {
	entries := make([]FileEntry, 0, len(selected))
	for _, item := range selected {
		rel := path.Join(dir, item.Name)
		entry, err := files.stat(ctx, rel)
		if err != nil {
			return "", "", &EntryError{Path: rel, Err: err}
		}
		if item.IsDir != entry.IsDir {
			return "", "", &EntryError{Path: rel, Err: ErrDownloadTypeChanged}
		}
		entry.Name = item.Name
		entries = append(entries, entry)
	}
	if len(entries) == 1 && !entries[0].IsDir {
		name := selected[0].Name
		rel := path.Join(dir, name)
		if err := files.DownloadFile(ctx, rel, dst); err != nil {
			return "", "", &EntryError{Path: rel, Err: err}
		}
		return name, "application/octet-stream", nil
	}
	archive := zip.NewWriter(dst)
	for _, entry := range entries {
		if err := addDownloadEntry(ctx, files, archive, dir, entry.Name, entry); err != nil {
			return "", "", err
		}
	}
	filename = "drive-download.zip"
	if len(entries) == 1 {
		filename = entries[0].Name + ".zip"
	}
	return filename, "application/zip", archive.Close()
}

func addDownloadEntry(ctx context.Context, files downloadReader, archive *zip.Writer, dir, name string, entry FileEntry) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	rel := path.Join(dir, name)
	header := &zip.FileHeader{Name: name, Modified: entry.ModTime, Method: zip.Deflate}
	if entry.IsDir {
		header.Name += "/"
	}
	dst, err := archive.CreateHeader(header)
	if err != nil {
		return err
	}
	if !entry.IsDir {
		if err := files.DownloadFile(ctx, rel, dst); err != nil {
			return &EntryError{Path: rel, Err: err}
		}
		return nil
	}
	children, err := files.downloadChildren(ctx, rel)
	if err != nil {
		var childError *EntryError
		if errors.As(err, &childError) {
			return err
		}
		return &EntryError{Path: rel, Err: err}
	}
	for _, child := range children {
		if err := addDownloadEntry(ctx, files, archive, dir, path.Join(name, child.Name), child); err != nil {
			return err
		}
	}
	return nil
}
