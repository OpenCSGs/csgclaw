package driveworkspace

import (
	"context"
	"encoding/binary"
	"io"
	"path"
	"strings"
	"sync"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

// A dot-underscore name alone is not enough to identify a macOS sidecar.
// Confirm the AppleDouble magic, version and a nonempty entry table.
func isAppleDouble(r io.Reader) (bool, error) {
	var header [26]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return false, err
	}
	return binary.BigEndian.Uint32(header[:4]) == 0x00051607 && binary.BigEndian.Uint32(header[4:8]) == 0x00020000 && binary.BigEndian.Uint16(header[24:]) > 0, nil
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
		if aws.ToInt64(obj.Size) < 26 || !mayBeAppleDouble(key) || strings.HasSuffix(key, "/") || !ValidFilePath(key) {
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
			obj, err := scanner.client.GetObject(ctx, &s3.GetObjectInput{Bucket: &bucket, Key: &key, Range: aws.String("bytes=0-25")})
			if err != nil {
				return
			}
			defer obj.Body.Close()
			// An unreadable header must never exclude a regular file or be cached.
			if metadata, err := isAppleDouble(obj.Body); err == nil {
				mu.Lock()
				results[key] = sidecarCheck{tag, metadata}
				mu.Unlock()
			}
		})
	}
	group.Wait()
	return ctx.Err()
}
