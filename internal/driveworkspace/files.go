package driveworkspace

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os/exec"
	"path"
	"strings"
	"sync"
	"time"
	"unicode"
)

var (
	ErrFilePath     = errors.New("drive_file_invalid_path")
	ErrFileExists   = errors.New("drive_file_exists")
	ErrFileMissing  = errors.New("drive_file_missing")
	ErrFileTransfer = errors.New("drive_file_transfer_failed")
)

type Files struct {
	DirectoryTimes
	account account
	binary  string
}

type FileEntry struct {
	Name     string    `json:"name"`
	Path     string    `json:"path"`
	IsDir    bool      `json:"isDir"`
	Size     int64     `json:"size"`
	ModTime  time.Time `json:"modTime"`
	MimeType string    `json:"mimeType"`
}

// OpenFiles opens remote file operations for the requested Drive.
func (session Session) OpenFiles(ctx context.Context, driveID string) (*Files, error) {
	if driveID != session.DriveID() {
		return nil, ErrAccountChanged
	}
	account, err := loadDriveAccount(ctx, session)
	if err != nil {
		return nil, err
	}
	binary, err := executable()
	if err != nil {
		return nil, err
	}
	return &Files{account: account, binary: binary}, nil
}

// ValidFilePath reports whether rel names an entry below the Drive root.
func ValidFilePath(rel string) bool {
	return rel != "." && fs.ValidPath(rel) && !strings.Contains(rel, "\\") && strings.IndexFunc(rel, unicode.IsControl) < 0
}

func (f *Files) run(ctx context.Context, dst io.Writer, args ...string) error {
	cmd := exec.CommandContext(ctx, f.binary, args...)
	stop, err := f.account.configureRclone(cmd)
	if err != nil {
		return err
	}
	defer stop()
	cmd.Stdout = dst
	return cmd.Run()
}

func remoteError(err error) error {
	if err == nil {
		return nil
	}
	var status *exec.ExitError
	if errors.As(err, &status) && (status.ExitCode() == 3 || status.ExitCode() == 4) {
		return ErrFileMissing
	}
	return ErrFileTransfer
}

func (f *Files) list(ctx context.Context, rel string, recursive bool, flags ...string) ([]FileEntry, error) {
	if rel != "" && !ValidFilePath(rel) {
		return nil, ErrFilePath
	}
	args := append([]string{"lsjson", "--retries", "1"}, flags...)
	if recursive {
		args = append(args, "--recursive")
	}
	var data bytes.Buffer
	err := f.run(ctx, &data, append(args, f.account.remote(rel))...)
	if err != nil {
		return nil, remoteError(err)
	}
	var entries []FileEntry
	if err = json.Unmarshal(data.Bytes(), &entries); err != nil {
		return nil, ErrFileTransfer
	}
	for _, entry := range entries {
		if !ValidFilePath(entry.Path) || path.Base(entry.Path) != entry.Name || (!recursive && entry.Path != entry.Name) {
			return nil, &EntryError{Path: path.Join(rel, entry.Path), Err: ErrFilePath}
		}
	}
	return entries, nil
}

func (f *Files) List(ctx context.Context, dir string) ([]FileEntry, error) {
	entries, err := f.list(ctx, dir, false)
	f.DirectoryTimes.apply(dir, entries)
	return entries, err
}

// ChildFolderCounts returns the counts of immediate subfolders, keyed by the parent folder name.
func (f *Files) ChildFolderCounts(ctx context.Context, dir string, hideHidden bool) (map[string]int, error) {
	entries, err := f.list(ctx, dir, true, "--dirs-only", "--max-depth", "2", "--no-mimetype", "--disable", "ListR")
	if err != nil {
		return nil, err
	}
	counts := map[string]int{}
	for _, entry := range entries {
		if hideHidden && hiddenPath(path.Join(dir, entry.Path)) {
			continue
		}
		parent, child, nested := strings.Cut(entry.Path, "/")
		if entry.IsDir && nested && !strings.Contains(child, "/") {
			counts[parent]++
		}
	}
	return counts, nil
}

func (f *Files) stat(ctx context.Context, rel string) (FileEntry, error) {
	if !ValidFilePath(rel) {
		return FileEntry{}, ErrFilePath
	}
	var data bytes.Buffer
	err := f.run(ctx, &data, "lsjson", "--stat", "--retries", "1", f.account.remote(rel))
	if err != nil {
		return FileEntry{}, remoteError(err)
	}
	return decodeFileStat(data.Bytes())
}

func decodeFileStat(data []byte) (FileEntry, error) {
	var entry *FileEntry
	if err := json.Unmarshal(data, &entry); err != nil {
		return FileEntry{}, ErrFileTransfer
	}
	if entry == nil {
		return FileEntry{}, ErrFileMissing
	}
	return *entry, nil
}

// Serialize competing writes at the same destination in this server.
var pendingCreates sync.Map

func (f *Files) write(ctx context.Context, rel string, overwrite bool, action func() error) error {
	if !ValidFilePath(rel) {
		return ErrFilePath
	}
	key := f.account.S3Endpoint + "/" + f.account.remote(rel)
	if _, busy := pendingCreates.LoadOrStore(key, struct{}{}); busy {
		return ErrFileExists
	}
	defer pendingCreates.Delete(key)
	entry, err := f.stat(ctx, rel)
	if err == nil && (!overwrite || entry.IsDir) {
		return ErrFileExists
	}
	if err != nil && !errors.Is(err, ErrFileMissing) {
		return err
	}
	return remoteError(action())
}

func (f *Files) Mkdir(ctx context.Context, rel string) error {
	return f.write(ctx, rel, false, func() error { return f.run(ctx, nil, "mkdir", f.account.remote(rel)) })
}

func (f *Files) Delete(ctx context.Context, rel string, directory bool) error {
	if !ValidFilePath(rel) {
		return ErrFilePath
	}
	entry, err := f.stat(ctx, rel)
	if err != nil {
		return err
	}
	if entry.IsDir != directory {
		return ErrFilePath
	}
	command := "deletefile"
	if directory {
		command = "purge"
	}
	return remoteError(f.run(ctx, nil, command, "--retries", "1", f.account.remote(rel)))
}

// EnsureDirectory creates the markers needed for a folder upload, including empty leaves.
func (f *Files) EnsureDirectory(ctx context.Context, dir string) error {
	if dir == "." {
		return nil
	}
	entry, err := f.stat(ctx, dir)
	if err == nil {
		if !entry.IsDir {
			return &EntryError{Path: dir, Err: ErrUploadParentFile}
		}
		return nil
	}
	if !errors.Is(err, ErrFileMissing) {
		return err
	}
	if err = f.EnsureDirectory(ctx, path.Dir(dir)); err != nil {
		return err
	}
	return remoteError(f.run(ctx, nil, "mkdir", f.account.remote(dir)))
}

func (f *Files) Upload(ctx context.Context, rel, localFile string) error {
	return f.upload(ctx, rel, localFile, false)
}

func (f *Files) Overwrite(ctx context.Context, rel, localFile string) error {
	return f.upload(ctx, rel, localFile, true)
}

func (f *Files) upload(ctx context.Context, rel, localFile string, overwrite bool) error {
	if !ValidFilePath(rel) {
		return ErrFilePath
	}
	if err := f.EnsureDirectory(ctx, path.Dir(rel)); err != nil {
		return err
	}
	return f.write(ctx, rel, overwrite, func() error {
		flag := "--immutable"
		if overwrite {
			flag = "--ignore-times"
		}
		return f.run(ctx, nil, "copyto", flag, "--no-traverse", localFile, f.account.remote(rel))
	})
}
