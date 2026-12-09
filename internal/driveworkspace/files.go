package driveworkspace

import (
	"archive/zip"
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

// An empty resource ID selects the personal bucket returned by IAM.
func OpenFiles(ctx context.Context, resourceID string) (*Files, error) {
	session, err := currentSession()
	if err != nil {
		return nil, err
	}
	if resourceID != "" {
		drive, err := session.personalDrive()
		if err != nil {
			return nil, err
		}
		if drive.ID != resourceID {
			return nil, ErrAccountChanged
		}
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

func validFilePath(rel string) bool {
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
	if rel != "" && !validFilePath(rel) {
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
		if !validFilePath(entry.Path) || path.Base(entry.Path) != entry.Name || (!recursive && entry.Path != entry.Name) {
			return nil, ErrFilePath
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
	if !validFilePath(rel) {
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
	if !validFilePath(rel) {
		return ErrFilePath
	}
	key := f.account.s3 + "/" + f.account.remote(rel)
	if _, busy := pendingCreates.LoadOrStore(key, struct{}{}); busy {
		return ErrFileExists
	}
	defer pendingCreates.Delete(key)
	parent := path.Dir(rel)
	if parent == "." {
		parent = ""
	}
	entries, err := f.List(ctx, parent)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Name == path.Base(rel) {
			return ErrFileExists
		}
	}
	return remoteError(action())
}

func (f *Files) Mkdir(ctx context.Context, rel string) error {
	return f.create(ctx, rel, func() error { return f.run(ctx, nil, "mkdir", f.account.remote(rel)) })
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
	if !validFilePath(rel) {
		return ErrFilePath
	}
	if err := f.ensureDirectory(ctx, path.Dir(rel)); err != nil {
		return err
	}
	return f.create(ctx, rel, func() error {
		return f.run(ctx, nil, "copyto", "--immutable", "--no-traverse", localFile, f.account.remote(rel))
	})
}

func (f *Files) Content(ctx context.Context, rel string, dst io.Writer) error {
	entry, err := f.stat(ctx, rel)
	if err != nil {
		return err
	}
	if entry.IsDir {
		return ErrFilePath
	}
	return f.writeFile(ctx, rel, dst)
}

func (f *Files) writeFile(ctx context.Context, rel string, dst io.Writer) error {
	return remoteError(f.run(ctx, dst, "cat", "--retries", "1", f.account.remote(rel)))
}

// Archive paths are relative to the directory displayed in the browser.
func (f *Files) Archive(ctx context.Context, dir string, names []string, dst io.Writer) error {
	if (dir != "" && !validFilePath(dir)) || len(names) == 0 {
		return ErrFilePath
	}
	writer := zip.NewWriter(dst)
	seen := make(map[string]bool)
	for _, name := range names {
		if !validFilePath(name) || path.Base(name) != name || seen[name] {
			return ErrFilePath
		}
		seen[name] = true
		rel := path.Join(dir, name)
		entry, err := f.stat(ctx, rel)
		if err != nil {
			return err
		}
		entries := []FileEntry{entry}
		entries[0].Path = name
		if entry.IsDir {
			children, err := f.list(ctx, rel, true)
			if err != nil {
				return err
			}
			for _, child := range children {
				child.Path = path.Join(name, child.Path)
				entries = append(entries, child)
			}
		}
		for _, item := range entries {
			header := zip.FileHeader{Name: item.Path, Modified: item.ModTime, Method: zip.Store}
			if item.IsDir {
				header.Name += "/"
			}
			out, err := writer.CreateHeader(&header)
			if err != nil {
				return err
			}
			if !item.IsDir {
				if err = f.writeFile(ctx, path.Join(dir, item.Path), out); err != nil {
					return err
				}
			}
		}
	}
	return writer.Close()
}
