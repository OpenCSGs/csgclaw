package driveworkspace

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

const DownloadPartSize int64 = 8 << 20

var (
	ErrDownloadChanged = errors.New("drive_download_changed")
	ErrDownloadExpired = errors.New("drive_download_expired")
	ErrDownloadCache   = errors.New("drive_download_cache_failed")
	downloadLocks      [256]sync.Mutex
	downloadHTTP       = &http.Client{Timeout: 3 * time.Minute, CheckRedirect: driveHTTPClient.CheckRedirect}
)

type DownloadRequest struct {
	ID, Action, Version string
	Path                string
	IsDir               bool
	Offset, End         int64
	// WritePart consumes a borrowed buffer before the next read.
	WritePart func(DownloadProgress, []byte) error
}

type DownloadProgress struct {
	Version   string `json:"version"`
	Size      int64  `json:"size"`
	Prepared  int64  `json:"prepared"`
	Preparing bool   `json:"preparing"`
}

type downloadObject struct {
	Key, Tag string
	Size     int64
	Modified time.Time
}

type downloadPlan struct {
	Source  string
	Path    string
	IsDir   bool
	Entries []downloadObject
	Size    int64
}

type downloadStore struct {
	session      Session
	resolveMount func() (*os.Root, error)
	mounted      *MountedFiles
	client       *s3.Client
	bucket, root string
}

func (s Session) DownloadRange(ctx context.Context, driveID string, req DownloadRequest, resolveMount func() (*os.Root, error)) (DownloadProgress, error) {
	if driveID != s.DriveID() {
		return DownloadProgress{}, ErrAccountChanged
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return DownloadProgress{}, ErrDownloadCache
	}
	root := filepath.Join(cache, "csgclaw", "drive-downloads", s.accountKey())
	store := downloadStore{session: s, resolveMount: resolveMount, root: root}
	return store.run(ctx, req)
}

// Pin the source for the lifetime of a transfer. A visible mounted write
// may not exist remotely yet, or the bucket may still contain an older copy.
func (d *downloadStore) selectSource(ctx context.Context, previous string) (string, error) {
	const mount = "mount"
	if (previous == "" || previous == mount) && d.resolveMount != nil {
		root, err := d.resolveMount()
		if err != nil {
			return "", err
		}
		if root != nil {
			d.mounted = &MountedFiles{Root: root}
			return mount, nil
		}
	}
	if previous == mount {
		return "", ErrFileTransfer
	}
	if d.client == nil {
		a, err := loadDriveAccount(ctx, d.session)
		if err != nil {
			return "", err
		}
		d.client, d.bucket = a.s3Client(downloadHTTP), a.Bucket
	}
	source := identityHash(d.bucket, aws.ToString(d.client.Options().BaseEndpoint), d.client.Options().Region)
	if previous != "" && source != previous {
		return "", ErrDownloadChanged
	}
	return source, nil
}

func downloadLock(id string) *sync.Mutex {
	key, err := hex.DecodeString(id)
	if err != nil || len(key) != 16 || strings.ToLower(id) != id {
		return nil
	}
	return &downloadLocks[key[0]]
}

// Reclaim abandoned downloads on the next use of this account. Never evict
// a directory while a preparation or range read owns it.
func (d downloadStore) expire() {
	entries, _ := os.ReadDir(d.root)
	for _, e := range entries {
		lock := downloadLock(e.Name())
		if !e.IsDir() || lock == nil || !lock.TryLock() {
			continue
		}
		if info, err := e.Info(); err == nil && time.Since(info.ModTime()) > 24*time.Hour {
			_ = os.RemoveAll(filepath.Join(d.root, e.Name()))
		}
		lock.Unlock()
	}
}

func (d downloadStore) run(ctx context.Context, req DownloadRequest) (DownloadProgress, error) {
	var result DownloadProgress
	lock := downloadLock(req.ID)
	if lock == nil {
		return result, ErrFilePath
	}
	if req.Action == "start" {
		d.expire()
	}
	lock.Lock()
	defer lock.Unlock()
	if err := ctx.Err(); err != nil {
		return result, err
	}
	dir := filepath.Join(d.root, req.ID)
	if req.Action == "cancel" {
		if os.RemoveAll(dir) != nil {
			return result, ErrDownloadCache
		}
		return result, nil
	}
	file := filepath.Join(dir, "plan.json")
	raw, err := os.ReadFile(file)
	if err != nil && !os.IsNotExist(err) {
		return result, ErrDownloadCache
	}
	var plan downloadPlan
	if raw != nil {
		if json.Unmarshal(raw, &plan) != nil || plan.Source == "" || len(plan.Entries) == 0 {
			return result, ErrDownloadCache
		}
	} else if req.Action != "start" {
		return result, ErrDownloadExpired
	}
	source, err := d.selectSource(ctx, plan.Source)
	if err != nil {
		return result, err
	}
	if req.Action == "start" {
		if !ValidFilePath(req.Path) {
			return result, ErrFilePath
		}
		plan, err = d.snapshot(ctx, req.Path, req.IsDir)
		if err != nil {
			return result, err
		}
		plan.Source = source
		encoded, err := json.Marshal(plan)
		if err != nil {
			return result, ErrDownloadCache
		}
		if req.Version != "" && req.Version != identityHash(string(encoded)) || len(raw) > 0 && !bytes.Equal(raw, encoded) {
			return result, ErrDownloadChanged
		}
		if raw == nil {
			if os.MkdirAll(dir, 0700) != nil || os.WriteFile(file+".tmp", encoded, 0600) != nil || os.Rename(file+".tmp", file) != nil {
				return result, ErrDownloadCache
			}
			raw = encoded
		}
	}
	result.Version = identityHash(string(raw))
	if req.Action != "start" && req.Version != result.Version {
		return result, ErrDownloadChanged
	}
	now := time.Now()
	_ = os.Chtimes(dir, now, now)
	result.Size = plan.Size
	if plan.IsDir {
		if err := d.archive(ctx, dir, &plan, req.Action == "prepare", &result); err != nil {
			return result, err
		}
	}
	if req.Action == "start" || req.Action == "prepare" {
		return result, nil
	}
	if req.Action != "part" || result.Preparing || req.Offset < 0 || req.End < req.Offset || req.End >= result.Size || req.End-req.Offset >= DownloadPartSize {
		return result, ErrFilePath
	}
	if req.WritePart == nil {
		return result, ErrFilePath
	}
	emit := func(data []byte) error { return req.WritePart(result, data) }
	if plan.IsDir {
		f, err := os.Open(filepath.Join(dir, "archive.zip"))
		if err != nil {
			return result, ErrDownloadExpired
		}
		defer f.Close()
		size := req.End - req.Offset + 1
		return result, streamRange(ctx, io.NewSectionReader(f, req.Offset, size), size, ErrDownloadCache, emit)
	}
	return result, d.read(ctx, plan.Entries[0], req.Offset, req.End, emit)
}

func downloadError(err error) error {
	var res interface{ HTTPStatusCode() int }
	if errors.As(err, &res) {
		switch res.HTTPStatusCode() {
		case 404:
			return ErrFileMissing
		case 412, 416:
			return ErrDownloadChanged
		}
	}
	return ErrFileTransfer
}

func (d downloadStore) snapshot(ctx context.Context, key string, isDir bool) (downloadPlan, error) {
	plan := downloadPlan{Path: key, IsDir: isDir}
	if d.mounted != nil {
		err := d.mounted.snapshotDownload(ctx, &plan)
		return plan, err
	}
	if isDir {
		err := d.list(ctx, &plan)
		return plan, err
	}
	head, err := d.client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: &d.bucket, Key: &key})
	if err != nil {
		return plan, downloadError(err)
	}
	if head.ContentLength == nil || *head.ContentLength < 0 || aws.ToString(head.ETag) == "" {
		return plan, ErrFileTransfer
	}
	plan.Size = *head.ContentLength
	plan.Entries = []downloadObject{{key, *head.ETag, plan.Size, aws.ToTime(head.LastModified)}}
	return plan, nil
}

// A partial response is usable only if it describes exactly the requested
// bytes of the object that was selected when the transfer began.
func (d downloadStore) read(ctx context.Context, obj downloadObject, start, end int64, emit func([]byte) error) error {
	if d.mounted != nil {
		return d.mounted.readDownloadRange(ctx, obj, start, end, emit)
	}
	part := fmt.Sprintf("%d-%d", start, end)
	res, err := d.client.GetObject(ctx, &s3.GetObjectInput{Bucket: &d.bucket, Key: &obj.Key, IfMatch: &obj.Tag, Range: aws.String("bytes=" + part)})
	if err != nil {
		return downloadError(err)
	}
	defer res.Body.Close()
	if aws.ToString(res.ETag) != obj.Tag || aws.ToString(res.ContentRange) != fmt.Sprintf("bytes %s/%d", part, obj.Size) {
		return ErrDownloadChanged
	}
	if aws.ToInt64(res.ContentLength) != end-start+1 {
		return ErrFileTransfer
	}
	return streamRange(ctx, res.Body, end-start+1, ErrFileTransfer, emit)
}

// A range is the retry boundary, not the progress reporting interval.
// Keep the final bytes back until the source has supplied the entire range.
func streamRange(ctx context.Context, src io.Reader, remaining int64, readErr error, emit func([]byte) error) error {
	buf := make([]byte, min(remaining, 64<<10))
	for remaining > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		block := buf[:min(int64(len(buf)), remaining)]
		if _, err := io.ReadFull(src, block); err != nil {
			return readErr
		}
		if err := emit(block); err != nil {
			return err
		}
		remaining -= int64(len(block))
	}
	return nil
}
