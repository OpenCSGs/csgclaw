package driveworkspace

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

type objectListing func(token string) (*s3.ListObjectsV2Output, error)

func (list objectListing) ListObjectsV2(_ context.Context, input *s3.ListObjectsV2Input, _ ...func(*s3.Options)) (*s3.ListObjectsV2Output, error) {
	return list(aws.ToString(input.ContinuationToken))
}

func objectPage(objects ...types.Object) objectListing {
	return func(string) (*s3.ListObjectsV2Output, error) {
		return &s3.ListObjectsV2Output{Contents: objects}, nil
	}
}

func driveObject(key string, size int64, modified time.Time) types.Object {
	return types.Object{Key: &key, Size: &size, LastModified: &modified}
}

func TestUsageIncludesEmptyFoldersAndRootFiles(t *testing.T) {
	created := time.Date(2026, 12, 24, 2, 0, 0, 0, time.UTC)
	edited := created.Add(time.Hour)
	list := objectListing(func(token string) (*s3.ListObjectsV2Output, error) {
		switch token {
		case "":
			return &s3.ListObjectsV2Output{
				Contents:    []types.Object{driveObject("root.txt", 3, edited), driveObject("one/empty/", 0, created)},
				IsTruncated: aws.Bool(true), NextContinuationToken: aws.String("next"),
			}, nil
		case "next":
			return &s3.ListObjectsV2Output{Contents: []types.Object{
				driveObject("one/two/file", 7, edited), driveObject("one/two/older", 0, created),
			}}, nil
		default:
			t.Fatalf("unexpected token %q", token)
			return nil, nil
		}
	})
	s, err := readUsage(t.Context(), list, testBucket, sidecarScanner{})
	if err != nil {
		t.Fatal(err)
	}
	empty, ok := s.children["one"]["empty"]
	if s.total != 10 || s.children["."]["one"] != 7 || s.children["one"]["two"] != 7 || !ok || empty != 0 || len(s.files) != 3 {
		t.Fatal(s)
	}
	if s.modified["one/empty"] != created || s.modified["one/two"] != edited || s.modified["one"] != edited {
		t.Fatal(s.modified)
	}
}

func TestUsageDiscardsIncompleteListings(t *testing.T) {
	for _, list := range []objectListing{
		objectPage(driveObject("a", -1, time.Now())),
		objectPage(driveObject("../bad", 1, time.Now())),
		func(string) (*s3.ListObjectsV2Output, error) {
			return &s3.ListObjectsV2Output{IsTruncated: aws.Bool(true)}, nil
		},
		func(token string) (*s3.ListObjectsV2Output, error) {
			if token != "" {
				return nil, io.ErrUnexpectedEOF
			}
			return &s3.ListObjectsV2Output{Contents: []types.Object{driveObject("file", 3, time.Now())},
				IsTruncated: aws.Bool(true), NextContinuationToken: aws.String("next")}, nil
		},
	} {
		if s, err := readUsage(t.Context(), list, testBucket, sidecarScanner{}); err == nil || s != nil {
			t.Fatal(s, err)
		}
	}
}

func TestDirectoryTimesAreScopedAndLeaveFileTimestampsAlone(t *testing.T) {
	var session Session
	session.account.UserUUID = "alice"
	unknown := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	created := time.Now().UTC()
	cache := cachedSearch(&usageSnapshot{modified: map[string]time.Time{"project/docs": created}})
	cache.entry.owner = session.accountKey()
	entries := []FileEntry{
		{Name: "docs", IsDir: true, ModTime: unknown.Local()},
		{Name: "pending", IsDir: true, ModTime: unknown},
		{Name: "new", IsDir: true, ModTime: created},
		{Name: "file", ModTime: unknown},
	}
	cache.DirectoryTimes(session).apply("project", entries)
	if !entries[0].ModTime.Equal(created) || !entries[1].ModTime.IsZero() || entries[2].ModTime != created || entries[3].ModTime != unknown {
		t.Fatal(entries)
	}
	session.account.UserUUID = "bob"
	entries[0].ModTime = unknown
	cache.DirectoryTimes(session).apply("project", entries)
	if !entries[0].ModTime.IsZero() {
		t.Fatal("previous account time visible")
	}
}
