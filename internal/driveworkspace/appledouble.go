package driveworkspace

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"path"
	"strings"
	"sync"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

const (
	appleDoubleHeader = 26
	appleDoubleEntry  = 12
)

// Fetch the usual two descriptors with the header. Larger tables require
// only one additional range, bounded by the 16-bit descriptor count.
func isAppleDouble(r io.ReaderAt, size int64) (bool, error) {
	if size < appleDoubleHeader+appleDoubleEntry {
		return false, nil
	}
	var header [appleDoubleHeader + 2*appleDoubleEntry]byte
	if _, err := r.ReadAt(header[:min(size, int64(len(header)))], 0); err != nil {
		return false, err
	}
	if binary.BigEndian.Uint32(header[:4]) != 0x00051607 || binary.BigEndian.Uint32(header[4:8]) != 0x00020000 {
		return false, nil
	}
	count := int(binary.BigEndian.Uint16(header[24:]))
	tableEnd := appleDoubleHeader + count*appleDoubleEntry
	if count == 0 || int64(tableEnd) > size {
		return false, nil
	}
	entries := header[appleDoubleHeader:]
	if count > 2 {
		entries = make([]byte, count*appleDoubleEntry)
		n := copy(entries, header[appleDoubleHeader:])
		if _, err := r.ReadAt(entries[n:], int64(len(header))); err != nil {
			return false, err
		}
	}
	for range count {
		offset := int64(binary.BigEndian.Uint32(entries[4:]))
		length := int64(binary.BigEndian.Uint32(entries[8:]))
		if offset < int64(tableEnd) || offset+length > size {
			return false, nil
		}
		entries = entries[appleDoubleEntry:]
	}
	return true, nil
}

type sidecarRange func(string) (io.ReadCloser, error)

func (open sidecarRange) ReadAt(p []byte, off int64) (int, error) {
	body, err := open(fmt.Sprintf("bytes=%d-%d", off, off+int64(len(p))-1))
	if err != nil {
		return 0, err
	}
	defer body.Close()
	return io.ReadFull(body, p)
}

func mayBeAppleDouble(name string) bool { return strings.HasPrefix(path.Base(name), "._") }

type sidecarCheck struct {
	tag      string
	metadata bool
}

type sidecarScanner struct {
	client   *s3.Client
	previous *usageSnapshot
}

// Only new or changed candidates require a range request. Bound concurrency
// per page so directories with many macOS files do not stall the usage scan.
func (scanner sidecarScanner) inspect(ctx context.Context, bucket string, objects []types.Object, results map[string]sidecarCheck) error {
	if scanner.client == nil {
		return ctx.Err()
	}
	var group sync.WaitGroup
	slots := make(chan struct{}, 6)
	var mu sync.Mutex
	for _, obj := range objects {
		if ctx.Err() != nil {
			break
		}
		key := aws.ToString(obj.Key)
		size := aws.ToInt64(obj.Size)
		if size < appleDoubleHeader+appleDoubleEntry || !mayBeAppleDouble(key) || strings.HasSuffix(key, "/") || !ValidFilePath(key) {
			continue
		}
		tag := aws.ToString(obj.ETag)
		if scanner.previous != nil && tag != "" {
			if c, ok := scanner.previous.sidecars[key]; ok && c.tag == tag {
				mu.Lock()
				results[key] = c
				mu.Unlock()
				continue
			}
		}
		slots <- struct{}{}
		group.Go(func() {
			defer func() { <-slots }()
			read := sidecarRange(func(byteRange string) (io.ReadCloser, error) {
				obj, err := scanner.client.GetObject(ctx, &s3.GetObjectInput{Bucket: &bucket, Key: &key, Range: &byteRange})
				if err != nil {
					return nil, err
				}
				return obj.Body, nil
			})
			// Unreadable metadata must never exclude a regular file or be cached.
			if metadata, err := isAppleDouble(read, size); err == nil {
				mu.Lock()
				results[key] = sidecarCheck{tag, metadata}
				mu.Unlock()
			}
		})
	}
	group.Wait()
	return ctx.Err()
}
