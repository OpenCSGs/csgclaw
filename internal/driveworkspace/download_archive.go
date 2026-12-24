package driveworkspace

import (
	"archive/zip"
	"context"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

func (d downloadStore) list(ctx context.Context, plan *downloadPlan) error {
	prefix := plan.Path + "/"
	pages := s3.NewListObjectsV2Paginator(d.client, &s3.ListObjectsV2Input{Bucket: &d.bucket, Prefix: &prefix})
	entries := map[string]downloadObject{}
	found := false
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return downloadError(err)
		}
		metadata := map[string]sidecarCheck{}
		if err := (sidecarScanner{client: d.client}).inspect(ctx, d.bucket, page.Contents, metadata); err != nil {
			return err
		}
		for _, obj := range page.Contents {
			key := aws.ToString(obj.Key)
			name, dir := strings.CutSuffix(key, "/")
			if !strings.HasPrefix(key, prefix) || !ValidFilePath(name) || obj.Size == nil || *obj.Size < 0 || dir && *obj.Size != 0 {
				return &EntryError{Path: key, Err: ErrDownloadUnsupported}
			}
			found = true
			if metadata[key].metadata {
				continue
			}
			entry := downloadObject{key, aws.ToString(obj.ETag), *obj.Size, aws.ToTime(obj.LastModified)}
			if !dir && entry.Tag == "" {
				return ErrFileTransfer
			}
			entries[key] = entry
			plan.Size += entry.Size
			if plan.Size < 0 {
				return ErrDownloadUnsupported
			}
			for parent := path.Dir(name); strings.HasPrefix(parent+"/", prefix); parent = path.Dir(parent) {
				if _, ok := entries[parent+"/"]; ok {
					break
				}
				entries[parent+"/"] = downloadObject{Key: parent + "/"}
			}
		}
	}
	if !found {
		return ErrFileMissing
	}
	if _, ok := entries[prefix]; !ok {
		entries[prefix] = downloadObject{Key: prefix}
	}
	for _, e := range entries {
		plan.Entries = append(plan.Entries, e)
	}
	slices.SortFunc(plan.Entries, func(a, b downloadObject) int { return strings.Compare(a.Key, b.Key) })
	return nil
}

func (d downloadStore) archive(ctx context.Context, dir string, plan *downloadPlan, advance bool, out *DownloadProgress) error {
	archive := filepath.Join(dir, "archive.zip")
	if info, err := os.Stat(archive); err == nil {
		out.Size = info.Size()
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return ErrDownloadCache
	}
	// The staged data is a concatenation in manifest order. Its length is
	// the checkpoint, including a partial last member of the archive.
	staged := filepath.Join(dir, "source.part")
	f, err := os.OpenFile(staged, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return ErrDownloadCache
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.Size() > plan.Size {
		return ErrDownloadCache
	}
	out.Preparing = true
	out.Prepared = info.Size()
	if !advance {
		return nil
	}
	if out.Prepared < plan.Size {
		var base int64
		budget := DownloadPartSize
		for _, obj := range plan.Entries {
			if out.Prepared < base+obj.Size {
				start := out.Prepared - base
				end := min(start+budget, obj.Size) - 1
				err := d.read(ctx, obj, start, end, func(data []byte) error {
					if _, err := f.WriteAt(data, out.Prepared); err != nil {
						_ = f.Truncate(out.Prepared)
						return ErrDownloadCache
					}
					out.Prepared += int64(len(data))
					budget -= int64(len(data))
					return nil
				})
				if err != nil {
					return &EntryError{Path: obj.Key, Err: err}
				}
				if budget == 0 {
					break
				}
			}
			base += obj.Size
		}
		if f.Sync() != nil {
			return ErrDownloadCache
		}
		return nil
	}
	if err := buildArchive(ctx, plan, f, archive); err != nil {
		return err
	}
	_ = f.Close()
	_ = os.Remove(staged)
	info, err = os.Stat(archive)
	if err != nil {
		return ErrDownloadCache
	}
	out.Size = info.Size()
	out.Prepared = 0
	out.Preparing = false
	return nil
}

func buildArchive(ctx context.Context, plan *downloadPlan, source io.ReaderAt, target string) error {
	f, err := os.OpenFile(target+".tmp", os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return ErrDownloadCache
	}
	defer os.Remove(f.Name())
	defer f.Close()
	archive := zip.NewWriter(f)
	var offset int64
	parent := path.Dir(plan.Path)
	if parent == "." {
		parent = ""
	} else {
		parent += "/"
	}
	for _, obj := range plan.Entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		header := &zip.FileHeader{Name: strings.TrimPrefix(obj.Key, parent), Modified: obj.Modified, Method: zip.Deflate}
		writer, err := archive.CreateHeader(header)
		if err != nil {
			return ErrDownloadCache
		}
		for pos := int64(0); pos < obj.Size; {
			if err := ctx.Err(); err != nil {
				return err
			}
			size := min(obj.Size-pos, 1<<20)
			n, err := io.Copy(writer, io.NewSectionReader(source, offset+pos, size))
			if err != nil || n != size {
				return ErrDownloadCache
			}
			pos += n
		}
		offset += obj.Size
	}
	if archive.Close() != nil || f.Sync() != nil || f.Close() != nil || os.Rename(f.Name(), target) != nil {
		return ErrDownloadCache
	}
	return nil
}
