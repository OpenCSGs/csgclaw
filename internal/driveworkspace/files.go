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
	if driveID != session.driveID() {
		return nil, ErrAccountChanged
	}
	account, err := loadIAM(ctx, session)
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
	return f.runWithInput(ctx, nil, dst, args...)
}

func (f *Files) runWithInput(ctx context.Context, src io.Reader, dst io.Writer, args ...string) error {
	cmd := exec.CommandContext(ctx, f.binary, args...)
	cmd.Stdin = src
	stop, err := f.account.configureRclone(cmd)
	if err != nil {
		return err
	}
	defer stop()
	// Standalone mkdir must make an empty folder visible to the next command.
	cmd.Env = append(cmd.Env, "RCLONE_CONFIG_DRIVE_DIRECTORY_MARKERS=true")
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
	return f.list(ctx, dir, false)
}

// ChildFolderCounts returns the counts of immediate subfolders, keyed by the parent folder name.
func (f *Files) ChildFolderCounts(ctx context.Context, dir string) (map[string]int, error) {
	entries, err := f.list(ctx, dir, true, "--dirs-only", "--max-depth", "2", "--no-mimetype", "--disable", "ListR")
	if err != nil {
		return nil, err
	}
	counts := map[string]int{}
	for _, entry := range entries {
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

// Serialize competing creates at the same destination in this server.
var pendingCreates sync.Map

func (f *Files) create(ctx context.Context, rel string, action func() error) error {
	if !ValidFilePath(rel) {
		return ErrFilePath
	}
	key := f.account.s3 + "/" + f.account.remote(rel)
	if _, busy := pendingCreates.LoadOrStore(key, struct{}{}); busy {
		return ErrFileExists
	}
	defer pendingCreates.Delete(key)
	_, err := f.stat(ctx, rel)
	if err == nil {
		return ErrFileExists
	}
	if !errors.Is(err, ErrFileMissing) {
		return err
	}
	return remoteError(action())
}

func (f *Files) Mkdir(ctx context.Context, rel string) error {
	return f.create(ctx, rel, func() error { return f.run(ctx, nil, "mkdir", f.account.remote(rel)) })
}

func (f *Files) Delete(ctx context.Context, rel string, directory bool) error {
	if !ValidFilePath(rel) {
		return ErrFilePath
	}
	command := "deletefile"
	if directory {
		command = "purge"
	}
	return remoteError(f.run(ctx, nil, command, "--retries", "1", f.account.remote(rel)))
}

// Folder uploads carry browser-relative paths. Create missing parent markers
// from the root down, and reject any file already occupying a parent path.
func (f *Files) ensureDirectory(ctx context.Context, dir string) error {
	if dir == "." {
		return nil
	}
	entry, err := f.stat(ctx, dir)
	if err == nil {
		if !entry.IsDir {
			return ErrFileExists
		}
		return nil
	}
	if !errors.Is(err, ErrFileMissing) {
		return err
	}
	if err = f.ensureDirectory(ctx, path.Dir(dir)); err != nil {
		return err
	}
	return remoteError(f.run(ctx, nil, "mkdir", f.account.remote(dir)))
}

func (f *Files) Upload(ctx context.Context, rel, localFile string) error {
	if !ValidFilePath(rel) {
		return ErrFilePath
	}
	if err := f.ensureDirectory(ctx, path.Dir(rel)); err != nil {
		return err
	}
	return f.create(ctx, rel, func() error {
		return f.run(ctx, nil, "copyto", "--immutable", "--no-traverse", localFile, f.account.remote(rel))
	})
}

func (f *Files) downloadChildren(ctx context.Context, rel string) ([]FileEntry, error) {
	children, err := f.List(ctx, rel)
	if err != nil {
		return nil, err
	}
	// lsjson can return an empty listing for a missing prefix or list a single input file.
	entry, err := f.stat(ctx, rel)
	if err != nil {
		return nil, err
	}
	if !entry.IsDir {
		return nil, ErrDownloadTypeChanged
	}
	return children, nil
}

func (f *Files) DownloadFile(ctx context.Context, rel string, dst io.Writer) error {
	if !ValidFilePath(rel) {
		return ErrFilePath
	}
	// Request one literal object even if the selected file has become a directory.
	err := f.runWithInput(ctx, strings.NewReader(rel+"\n"), dst, "cat", "--files-from-raw", "-", "--no-traverse", "--error-on-no-transfer", "--retries", "1", f.account.remote(""))
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 9 {
		err = ErrFileMissing
	} else {
		err = remoteError(err)
	}
	if errors.Is(err, ErrFileMissing) {
		if entry, statErr := f.stat(ctx, rel); statErr == nil && entry.IsDir {
			return ErrDownloadTypeChanged
		}
	}
	return err
}
