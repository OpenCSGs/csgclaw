package driveworkspace

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"mime"
	"os"
	"path"
	"path/filepath"
	"syscall"
)

// MountedFiles uses the directory handle acquired when rclone mounted the
// drive. If it is detached, operations cannot write to the directory beneath it.
type MountedFiles struct{ Root *os.Root }

func mountedName(rel string) (string, error) {
	if !validFilePath(rel) {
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
	name := "."
	if rel != "" {
		var err error
		if name, err = mountedName(rel); err != nil {
			return nil, err
		}
	}
	dir, err := f.Root.Open(name)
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
		if !validFilePath(item.Name()) {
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
		if !entry.IsDir() || !validFilePath(entry.Name()) {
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
			if child.IsDir() && validFilePath(child.Name()) {
				counts[entry.Name()]++
			}
		}
	}
	return counts, nil
}

func (f MountedFiles) Mkdir(_ context.Context, rel string) error {
	name, err := mountedName(rel)
	if err != nil {
		return err
	}
	if err = f.Root.MkdirAll(filepath.Dir(name), 0700); err != nil {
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
	if err := f.Root.MkdirAll(filepath.Dir(name), 0700); err != nil {
		return fileError(err)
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
