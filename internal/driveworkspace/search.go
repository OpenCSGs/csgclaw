package driveworkspace

import (
	"context"
	"path"
	"slices"
	"strings"
	"time"
)

type EntryRef struct {
	Path  string `json:"path"`
	IsDir bool   `json:"is_dir"`
}

type indexedEntry struct {
	EntryRef
	name string
}

type SearchResults struct {
	Status       string     `json:"status"`
	CalculatedAt *time.Time `json:"calculated_at,omitempty"`
	Entries      []EntryRef `json:"entries"`
	NextCursor   int        `json:"next_cursor,omitempty"`
}

// Only build the name index when a snapshot is searched. Directory totals can
// be served while the first search prepares the index.
func (s *usageSnapshot) buildSearchIndex() {
	count := len(s.files)
	for _, children := range s.children {
		count += len(children)
	}
	s.index = make([]indexedEntry, 0, count)
	for _, file := range s.files {
		s.index = append(s.index, indexedEntry{EntryRef{Path: file}, strings.ToLower(path.Base(file))})
	}
	s.files = nil
	for parent, children := range s.children {
		for name := range children {
			s.index = append(s.index, indexedEntry{EntryRef{Path: path.Join(parent, name), IsDir: true}, strings.ToLower(name)})
		}
	}
	slices.SortFunc(s.index, func(a, b indexedEntry) int { return strings.Compare(a.Path, b.Path) })
}

const searchPageSize = 100

func (c *UsageCache) Search(ctx context.Context, f *Files, query string, cursor int) (SearchResults, error) {
	s, status := c.snapshot(f, false)
	result := SearchResults{Status: status, Entries: []EntryRef{}}
	if s == nil {
		return result, nil
	}
	result.CalculatedAt = &s.at
	s.searchOnce.Do(s.buildSearchIndex)
	query = strings.ToLower(query)
	for i := cursor; i < len(s.index); i++ {
		if (i-cursor)%256 == 0 && ctx.Err() != nil {
			return SearchResults{}, ctx.Err()
		}
		entry := &s.index[i]
		if !strings.Contains(entry.name, query) {
			continue
		}
		if len(result.Entries) == searchPageSize {
			result.NextCursor = i
			break
		}
		result.Entries = append(result.Entries, entry.EntryRef)
	}
	return result, nil
}
