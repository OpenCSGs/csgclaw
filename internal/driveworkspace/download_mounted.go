package driveworkspace

import (
	"context"
	"io"
	"path"
	"slices"
	"strings"
)

// Use the same bounded opens and AppleDouble filtering as a direct download.
// Directory timestamps can change when the mount is recreated. Only member
// paths, file lengths and file modification times identify a mounted snapshot.
func (f MountedFiles) snapshotDownload(ctx context.Context, plan *downloadPlan) error {
	if !plan.IsDir {
		file, err := f.openDownloadEntry(ctx, plan.Path, false)
		if err != nil {
			return err
		}
		defer file.Close()
		info, err := file.Stat()
		if err != nil {
			return fileError(err)
		}
		plan.Size = info.Size()
		plan.Entries = []downloadObject{{Key: plan.Path, Size: plan.Size, Modified: info.ModTime().UTC()}}
		return nil
	}
	dirs := []string{plan.Path}
	for len(dirs) > 0 {
		dir := dirs[len(dirs)-1]
		dirs = dirs[:len(dirs)-1]
		entries, err := f.downloadChildren(ctx, dir)
		if err != nil {
			return err
		}
		plan.Entries = append(plan.Entries, downloadObject{Key: dir + "/"})
		for _, entry := range entries {
			key := path.Join(dir, entry.Name)
			if !ValidFilePath(key) || entry.Size < 0 {
				return &EntryError{Path: key, Err: ErrDownloadUnsupported}
			}
			if entry.IsDir {
				dirs = append(dirs, key)
				continue
			}
			plan.Size += entry.Size
			if plan.Size < 0 {
				return ErrDownloadUnsupported
			}
			plan.Entries = append(plan.Entries, downloadObject{Key: key, Size: entry.Size, Modified: entry.ModTime.UTC()})
		}
	}
	slices.SortFunc(plan.Entries, func(a, b downloadObject) int { return strings.Compare(a.Key, b.Key) })
	return nil
}

func (f MountedFiles) readDownloadRange(ctx context.Context, obj downloadObject, start, end int64, emit func([]byte) error) error {
	file, err := f.openDownloadEntry(ctx, obj.Key, false)
	if err != nil {
		return err
	}
	defer file.Close()
	stop := context.AfterFunc(ctx, func() { file.Close() })
	defer stop()
	check := func() error {
		info, err := file.Stat()
		if err != nil {
			return fileError(err)
		}
		if info.Size() != obj.Size || !info.ModTime().Equal(obj.Modified) {
			return ErrDownloadChanged
		}
		return nil
	}
	if err := check(); err != nil {
		return err
	}
	size := end - start + 1
	return streamRange(ctx, io.NewSectionReader(file, start, size), size, ErrFileTransfer, func(block []byte) error {
		if err := check(); err != nil {
			return err
		}
		return emit(block)
	})
}
