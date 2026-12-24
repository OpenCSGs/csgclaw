package driveworkspace

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"
)

func cachedSearch(s *usageSnapshot) *UsageCache {
	return &UsageCache{entry: &usageEntry{snapshot: s, status: "ready", retryAt: time.Now().Add(time.Hour)}}
}

func TestDriveSearchAllProjects(t *testing.T) {
	now := time.Now()
	s, err := readUsage(t.Context(), objectPage(
		driveObject("Alpha/设计/Readme.md", 8, now), driveObject("Beta/docs/README.md", 0, now),
		driveObject("Beta/设计稿/", 0, now), driveObject("根文件.md", 8, now),
	), testBucket, sidecarScanner{})
	if err != nil {
		t.Fatal(err)
	}
	cache := cachedSearch(s)
	for _, tc := range []struct {
		term string
		want []EntryRef
	}{
		{"readme", []EntryRef{{"Alpha/设计/Readme.md", false}, {"Beta/docs/README.md", false}}},
		{"设计", []EntryRef{{"Alpha/设计", true}, {"Beta/设计稿", true}}},
		{"ALPHA", []EntryRef{{"Alpha", true}}},
		{"根文件", []EntryRef{{"根文件.md", false}}},
		{"absent", nil},
	} {
		got, err := cache.Search(t.Context(), &Files{}, tc.term, 0, false)
		if err != nil || got.CalculatedAt == nil || !got.CalculatedAt.Equal(s.at) || !slices.Equal(got.Entries, tc.want) || got.NextCursor != 0 {
			t.Fatalf("%s: %+v, %v", tc.term, got, err)
		}
	}
}

func TestDriveSearchCursor(t *testing.T) {
	s := &usageSnapshot{}
	for i := range 211 {
		s.files = append(s.files, fmt.Sprintf("docs/report-%03d", i))
	}
	cache := cachedSearch(s)
	cursor := 0
	var all []EntryRef
	for {
		page, err := cache.Search(t.Context(), &Files{}, "REPORT", cursor, false)
		if err != nil || len(page.Entries) > searchPageSize {
			t.Fatal(page, err)
		}
		all = append(all, page.Entries...)
		if page.NextCursor == 0 {
			break
		}
		if page.NextCursor <= cursor {
			t.Fatal("cursor did not advance")
		}
		cursor = page.NextCursor
	}
	if len(all) != 211 {
		t.Fatal(len(all))
	}
	for i, entry := range all {
		if entry.Path != fmt.Sprintf("docs/report-%03d", i) {
			t.Fatal(i, entry)
		}
	}
}

func BenchmarkDriveSearch100K(b *testing.B) {
	files := make([]string, 100_000)
	for i := range files {
		files[i] = fmt.Sprintf("Project-%03d/docs/Report-%06d.md", i%100, i)
	}
	b.Run("build-index", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			s := &usageSnapshot{files: files}
			s.buildSearchIndex()
		}
	})
	for _, term := range []string{"REPORT", "not-present"} {
		b.Run(term, func(b *testing.B) {
			s := &usageSnapshot{files: files}
			s.searchOnce.Do(s.buildSearchIndex)
			cache := cachedSearch(s)
			b.ReportAllocs()
			for b.Loop() {
				if _, err := cache.Search(context.Background(), &Files{}, term, 0, false); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func TestSearchFiltersHiddenAncestorsBeforePagination(t *testing.T) {
	s := &usageSnapshot{files: []string{".root/report", "visible/normal/report", "visible/.report"}}
	for i := 0; i < searchPageSize+2; i++ {
		s.files = append(s.files, fmt.Sprintf("visible/.cache/report-%d", i))
	}
	cache := cachedSearch(s)
	visible, err := cache.Search(t.Context(), &Files{}, "report", 0, true)
	if err != nil || len(visible.Entries) != 1 || visible.Entries[0].Path != "visible/normal/report" || visible.NextCursor != 0 {
		t.Fatal(visible, err)
	}
	all, err := cache.Search(t.Context(), &Files{}, "report", 0, false)
	if err != nil || len(all.Entries) != searchPageSize || all.NextCursor == 0 {
		t.Fatal(all, err)
	}
}
