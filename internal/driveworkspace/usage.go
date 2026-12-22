package driveworkspace

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"path"
	"sync"
	"time"
)

type Usage struct {
	QuotaBytes     *uint64          `json:"quota_bytes,omitempty"`
	UsedBytes      *int64           `json:"used_bytes,omitempty"`
	DirectoryBytes map[string]int64 `json:"directory_bytes"`
	Status         string           `json:"status"`
	CalculatedAt   *time.Time       `json:"calculated_at,omitempty"`
}

type usageSnapshot struct {
	files      []string
	searchOnce sync.Once
	index      []indexedEntry
	total      int64
	children   map[string]map[string]int64
	at         time.Time
}

func readUsage(r io.Reader) (*usageSnapshot, error) {
	dec := json.NewDecoder(r)
	if token, err := dec.Token(); err != nil || token != json.Delim('[') {
		return nil, ErrFileTransfer
	}
	s := &usageSnapshot{children: make(map[string]map[string]int64)}
	for dec.More() {
		var entry struct {
			Path  string
			IsDir bool
			Size  int64
		}
		if err := dec.Decode(&entry); err != nil || !ValidFilePath(entry.Path) {
			return nil, ErrFileTransfer
		}
		dir, size := entry.Path, int64(0)
		if !entry.IsDir {
			if entry.Size < 0 {
				return nil, ErrFileTransfer
			}
			s.files = append(s.files, entry.Path)
			size = entry.Size
			s.total += size
			dir = path.Dir(dir)
		}
		for dir != "." {
			parent := path.Dir(dir)
			if s.children[parent] == nil {
				s.children[parent] = make(map[string]int64)
			}
			name := path.Base(dir)
			s.children[parent][name] += size
			dir = parent
		}
	}
	if _, err := dec.Token(); err != nil {
		return nil, err
	}
	// Wait for rclone to exit successfully before publishing even a complete JSON array.
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, ErrFileTransfer
	}
	s.at = time.Now().UTC()
	return s, nil
}

func (f *Files) scanUsage(ctx context.Context) (*usageSnapshot, error) {
	reader, writer := io.Pipe()
	defer reader.Close()
	go func() {
		err := f.run(ctx, writer, "lsjson", "--recursive", "--no-mimetype", "--no-modtime", "--retries", "1", f.account.remote(""))
		writer.CloseWithError(err)
	}()
	return readUsage(reader)
}

type usageEntry struct {
	owner, endpoint, bucket string
	snapshot                *usageSnapshot
	status                  string
	retryAt                 time.Time
	cancel                  context.CancelFunc
}

const usageRefreshInterval = 3 * time.Second

// UsageCache keeps the signed-in account's directory totals between page requests.
type UsageCache struct {
	mu    sync.Mutex
	entry *usageEntry
}

func (c *UsageCache) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e := c.entry; e != nil && e.cancel != nil {
		e.cancel()
	}
	c.entry = nil
}

func (c *UsageCache) Read(f *Files, dir string, refresh bool) (Usage, error) {
	if dir != "" && !ValidFilePath(dir) {
		return Usage{}, ErrFilePath
	}
	s, status := c.snapshot(f, refresh)
	result := Usage{QuotaBytes: f.account.QuotaBytes, Status: status}
	if s != nil {
		children := s.children[path.Clean(dir)]
		if children == nil {
			children = map[string]int64{}
		}
		result.UsedBytes, result.DirectoryBytes, result.CalculatedAt = &s.total, children, &s.at
	}
	return result, nil
}

func (c *UsageCache) snapshot(f *Files, refresh bool) (*usageSnapshot, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	a := f.account
	e := c.entry
	if e == nil || e.owner != a.owner || e.endpoint != a.S3Endpoint || e.bucket != a.Bucket {
		if e != nil && e.cancel != nil {
			e.cancel()
		}
		e = &usageEntry{owner: a.owner, endpoint: a.S3Endpoint, bucket: a.Bucket}
		c.entry = e
	}
	now := time.Now()
	if e.cancel == nil && (refresh || !now.Before(e.retryAt)) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		// Measure from the start so a completed scan is eligible at the next page poll.
		e.retryAt = now.Add(usageRefreshInterval)
		e.status, e.cancel = "calculating", cancel
		go func() {
			defer cancel()
			s, err := f.scanUsage(ctx)
			c.mu.Lock()
			defer c.mu.Unlock()
			e.cancel = nil
			if err != nil {
				e.status, e.retryAt = "unavailable", time.Now().Add(30*time.Second)
				return
			}
			e.snapshot, e.status = s, "ready"
		}()
	}
	return e.snapshot, e.status
}
