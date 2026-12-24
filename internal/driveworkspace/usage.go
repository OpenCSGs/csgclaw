package driveworkspace

import (
	"context"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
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
	sidecars   map[string]sidecarCheck
	modified   map[string]time.Time
	searchOnce sync.Once
	index      []indexedEntry
	total      int64
	children   map[string]map[string]int64
	at         time.Time
}

// DirectoryTimes is an immutable view of the last successful scan for one login.
type DirectoryTimes struct {
	modified map[string]time.Time
}

func (c *UsageCache) DirectoryTimes(session Session) DirectoryTimes {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e := c.entry; e != nil && e.owner == session.accountKey() && e.snapshot != nil {
		return DirectoryTimes{e.snapshot.modified}
	}
	return DirectoryTimes{}
}

// S3 prefixes have no timestamp. rclone supplies 2000-01-01 UTC for them.
// Keep a real mount time while a newly created folder is still being indexed.
func (t DirectoryTimes) apply(parent string, entries []FileEntry) {
	for i := range entries {
		e := &entries[i]
		if !e.IsDir {
			continue
		}
		if e.ModTime.Equal(time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)) {
			e.ModTime = time.Time{}
		}
		if modified := t.modified[path.Join(parent, e.Name)]; modified.After(e.ModTime) {
			e.ModTime = modified
		}
	}
}

// Read marker timestamps and sizes from the same object listing. rclone's
// directory listing discards LastModified even for explicit folder markers.
func (f *Files) scanUsage(ctx context.Context, previous *usageSnapshot) (*usageSnapshot, error) {
	a := f.account
	client := a.s3Client(driveHTTPClient)
	return readUsage(ctx, client, a.Bucket, sidecarScanner{client: client, previous: previous})
}

func (a account) s3Client(httpClient s3.HTTPClient) *s3.Client {
	return s3.New(s3.Options{
		Region: a.Region, BaseEndpoint: aws.String(a.S3Endpoint), UsePathStyle: true,
		HTTPClient: httpClient, Retryer: aws.NopRetryer{},
		Credentials: aws.CredentialsProviderFunc(func(ctx context.Context) (aws.Credentials, error) {
			c, err := currentDriveCredentials(ctx, a.owner, a.s3Target)
			if err != nil {
				return aws.Credentials{}, err
			}
			return aws.Credentials{
				AccessKeyID: c.Key, SecretAccessKey: c.Secret, SessionToken: c.Token,
				CanExpire: true, Expires: c.Expiration,
			}, nil
		}),
	})
}

func readUsage(ctx context.Context, client s3.ListObjectsV2APIClient, bucket string, scanner sidecarScanner) (*usageSnapshot, error) {
	s := &usageSnapshot{sidecars: make(map[string]sidecarCheck), children: make(map[string]map[string]int64), modified: make(map[string]time.Time)}
	req := &s3.ListObjectsV2Input{Bucket: &bucket}
	for {
		page, err := client.ListObjectsV2(ctx, req)
		if err != nil {
			return nil, err
		}
		if err := scanner.inspect(ctx, bucket, page.Contents, s.sidecars); err != nil {
			return nil, err
		}
		for _, obj := range page.Contents {
			key := aws.ToString(obj.Key)
			name, marker := strings.CutSuffix(key, "/")
			if !ValidFilePath(name) || obj.Size == nil || *obj.Size < 0 || (marker && *obj.Size != 0) {
				return nil, ErrFileTransfer
			}
			dir, size, modified := name, *obj.Size, aws.ToTime(obj.LastModified)
			if !marker {
				s.files = append(s.files, name)
				// A sidecar may be the only object keeping an S3 prefix visible.
				// Retain its ancestors without changing their usage or timestamps.
				if s.sidecars[name].metadata {
					size, modified = 0, time.Time{}
				}
				s.total += size
				dir = path.Dir(name)
			}
			for dir != "." {
				parent := path.Dir(dir)
				if s.children[parent] == nil {
					s.children[parent] = make(map[string]int64)
				}
				s.children[parent][path.Base(dir)] += size
				if modified.After(s.modified[dir]) {
					s.modified[dir] = modified
				}
				dir = parent
			}
		}
		if !aws.ToBool(page.IsTruncated) {
			break
		}
		next := aws.ToString(page.NextContinuationToken)
		if next == "" || next == aws.ToString(req.ContinuationToken) {
			return nil, ErrFileTransfer
		}
		req.ContinuationToken = &next
	}
	s.at = time.Now().UTC()
	return s, nil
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
			s, err := f.scanUsage(ctx, e.snapshot)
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
