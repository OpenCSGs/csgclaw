package driveworkspace

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"syscall"
	"time"

	"csgclaw/internal/utils/filebrowse"
)

// MountedFiles uses the directory handle acquired when rclone mounted the
// drive. If it is detached, operations cannot write to the directory beneath it.
type MountedFiles struct {
	Root *os.Root
	DirectoryTimes
}

func mountedName(rel string) (string, error) {
	if !ValidFilePath(rel) {
		return "", ErrFilePath
	}
	name, err := filepath.Localize(rel)
	if err != nil {
		return "", ErrFilePath
	}
	return name, nil
}

func fileError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, fs.ErrNotExist):
		return ErrFileMissing
	case errors.Is(err, fs.ErrExist):
		return ErrFileExists
	default:
		return ErrFileTransfer
	}
}

func (f MountedFiles) readDir(rel string) ([]fs.DirEntry, error) {
	var dir *os.File
	var err error
	if rel == "" {
		dir, err = f.Root.Open(".")
	} else {
		if !ValidFilePath(rel) {
			return nil, ErrFilePath
		}
		dir, err = filebrowse.OpenRelativeRootEntry(f.Root, rel)
	}
	if err != nil {
		return nil, fileError(err)
	}
	defer dir.Close()
	items, err := dir.ReadDir(-1)
	if err != nil {
		return nil, fileError(err)
	}
	return items, nil
}

func (f MountedFiles) List(ctx context.Context, rel string) ([]FileEntry, error) {
	items, err := f.readDir(rel)
	if err != nil {
		return nil, err
	}
	entries := make([]FileEntry, 0, len(items))
	for _, item := range items {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !ValidFilePath(item.Name()) {
			continue
		}
		info, err := f.Root.Lstat(filepath.FromSlash(path.Join(rel, item.Name())))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fileError(err)
		}
		if !info.IsDir() && !info.Mode().IsRegular() {
			continue
		}
		entry := FileEntry{Name: info.Name(), Path: info.Name(), IsDir: info.IsDir(), Size: info.Size(), ModTime: info.ModTime()}
		if entry.IsDir {
			entry.Size, entry.MimeType = -1, "inode/directory"
		} else {
			entry.MimeType = mime.TypeByExtension(filepath.Ext(entry.Name))
			if entry.MimeType == "" {
				entry.MimeType = "application/octet-stream"
			}
		}
		entries = append(entries, entry)
	}
	f.DirectoryTimes.apply(rel, entries)
	return entries, nil
}

// MissingDirectories checks only the requested paths. An incomplete check never
// returns a list that callers could mistake for deleted directories.
func (f MountedFiles) MissingDirectories(ctx context.Context, paths []string) ([]string, error) {
	missing := []string{}
	for _, rel := range paths {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if rel == "" {
			continue // The root is the verified workspace mount.
		}
		name, err := mountedName(rel)
		if err != nil {
			return nil, err
		}
		info, err := f.Root.Lstat(name)
		switch {
		case errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ENOTDIR):
			missing = append(missing, rel)
		case err != nil:
			return nil, fileError(err)
		case !info.IsDir():
			missing = append(missing, rel)
		}
	}
	return missing, nil
}

func (f MountedFiles) ChildFolderCounts(ctx context.Context, rel string) (map[string]int, error) {
	entries, err := f.readDir(rel)
	if err != nil {
		return nil, err
	}
	counts := map[string]int{}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !entry.IsDir() || !ValidFilePath(entry.Name()) {
			continue
		}
		children, err := f.readDir(path.Join(rel, entry.Name()))
		if errors.Is(err, ErrFileMissing) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, child := range children {
			if child.IsDir() && ValidFilePath(child.Name()) {
				counts[entry.Name()]++
			}
		}
	}
	return counts, nil
}

func (f MountedFiles) directoryError(dir string, cause error) error {
	for dir != "." {
		info, err := f.Root.Lstat(filepath.FromSlash(dir))
		if err == nil {
			if !info.IsDir() {
				return &EntryError{Path: dir, Err: ErrUploadParentFile}
			}
			break
		}
		dir = path.Dir(dir)
	}
	// A parent error cannot be resolved by renaming the leaf.
	if errors.Is(cause, fs.ErrExist) {
		return ErrFileTransfer
	}
	return fileError(cause)
}

func (f MountedFiles) EnsureDirectory(ctx context.Context, rel string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if rel == "." {
		return nil
	}
	name, err := mountedName(rel)
	if err != nil {
		return err
	}
	if err = f.Root.MkdirAll(name, 0700); err != nil {
		return f.directoryError(rel, err)
	}
	return nil
}

func (f MountedFiles) Mkdir(ctx context.Context, rel string) error {
	name, err := mountedName(rel)
	if err != nil {
		return err
	}
	parent := filepath.Dir(name)
	if err = f.EnsureDirectory(ctx, path.Dir(rel)); err != nil {
		return err
	}
	if err = f.Root.Mkdir(name, 0700); !errors.Is(err, fs.ErrExist) {
		return fileError(err)
	}
	_, err = f.Root.Lstat(name)
	if err == nil {
		return ErrFileExists
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return fileError(err)
	}
	// NFS can retain the name after the last object under a prefix disappears.
	// Updating the parent mtime makes the client look up the name again.
	if err = f.Root.Chtimes(parent, time.Time{}, time.Now()); err != nil {
		return fileError(err)
	}
	return fileError(f.Root.Mkdir(name, 0700))
}

func (f MountedFiles) Delete(_ context.Context, rel string, directory bool) error {
	name, err := mountedName(rel)
	if err != nil {
		return err
	}
	info, err := f.Root.Lstat(name)
	if err != nil {
		return fileError(err)
	}
	if info.IsDir() != directory {
		return ErrFilePath
	}
	if directory {
		return fileError(f.Root.RemoveAll(name))
	}
	return fileError(f.Root.Remove(name))
}

func (f MountedFiles) Upload(ctx context.Context, rel, localFile string) error {
	name, err := mountedName(rel)
	if err != nil {
		return err
	}
	src, err := os.Open(localFile)
	if err != nil {
		return fileError(err)
	}
	defer src.Close()
	if err := f.EnsureDirectory(ctx, path.Dir(rel)); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	dst, err := f.Root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return fileError(err)
	}
	_, copyErr := io.Copy(dst, src)
	if err := errors.Join(copyErr, dst.Close()); err != nil {
		_ = f.Root.Remove(name)
		return fileError(err)
	}
	return nil
}

func (f MountedFiles) Overwrite(ctx context.Context, rel, localFile string) error {
	name, err := mountedName(rel)
	if err != nil {
		return err
	}
	info, err := f.Root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return f.Upload(ctx, rel, localFile)
	}
	if err != nil {
		return f.directoryError(path.Dir(rel), err)
	}
	if !info.Mode().IsRegular() {
		return ErrFileExists
	}
	// Keep the original intact until the replacement has been written and closed.
	tmp := path.Join(path.Dir(rel), ".csgclaw-upload-"+rand.Text())
	if err := f.Upload(ctx, tmp, localFile); err != nil {
		return err
	}
	tmpName := filepath.FromSlash(tmp)
	defer f.Root.Remove(tmpName)
	if err := ctx.Err(); err != nil {
		return err
	}
	return fileError(f.Root.Rename(tmpName, name))
}

func (f MountedFiles) stat(_ context.Context, rel string) (FileEntry, error) {
	name, err := mountedName(rel)
	if err != nil {
		return FileEntry{}, ErrDownloadUnsupported
	}
	info, err := f.Root.Lstat(name)
	if err != nil {
		return FileEntry{}, fileError(err)
	}
	if !info.IsDir() && !info.Mode().IsRegular() {
		return FileEntry{}, ErrDownloadUnsupported
	}
	return FileEntry{Name: filepath.Base(name), IsDir: info.IsDir(), ModTime: info.ModTime()}, nil
}

// Check the type on the open handle so a replaced path cannot change the transfer.
func (f MountedFiles) openDownloadEntry(ctx context.Context, rel string, wantDir bool) (*os.File, error) {
	file, err := filebrowse.OpenRelativeRootEntry(f.Root, rel)
	if err != nil {
		// The bounded open can reject an entry that changed type during its checks.
		if entry, statErr := f.stat(ctx, rel); statErr != nil {
			return nil, statErr
		} else if entry.IsDir != wantDir {
			return nil, ErrDownloadTypeChanged
		}
		return nil, fileError(err)
	}
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return nil, fileError(err)
	}
	if info.IsDir() != wantDir {
		file.Close()
		return nil, ErrDownloadTypeChanged
	}
	return file, nil
}

func (f MountedFiles) downloadChildren(ctx context.Context, rel string) ([]FileEntry, error) {
	dir, err := f.openDownloadEntry(ctx, rel, true)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	names, err := dir.Readdirnames(-1)
	if err != nil {
		return nil, fileError(err)
	}
	children := make([]FileEntry, 0, len(names))
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		child := path.Join(rel, name)
		entry, err := f.stat(ctx, child)
		if err != nil {
			return nil, &EntryError{Path: child, Err: err}
		}
		if !entry.IsDir && mayBeAppleDouble(name) {
			if file, err := f.openDownloadEntry(ctx, child, false); err == nil {
				metadata, _ := isAppleDouble(file)
				file.Close()
				if metadata {
					continue
				}
			}
		}
		children = append(children, entry)
	}
	return children, nil
}

func (f MountedFiles) DownloadFile(ctx context.Context, rel string, dst io.Writer) error {
	file, err := f.openDownloadEntry(ctx, rel, false)
	if err != nil {
		return err
	}
	defer file.Close()
	stop := context.AfterFunc(ctx, func() { file.Close() })
	defer stop()
	_, err = io.Copy(dst, file)
	return fileError(err)
}

func (f MountedFiles) serveContent(w http.ResponseWriter, r *http.Request, rel string) error {
	file, err := f.openDownloadEntry(r.Context(), rel, false)
	if err != nil {
		return err
	}
	defer file.Close()
	return fileError(filebrowse.ServeContent(w, r, file))
}
