package driveworkspace

import (
	"context"
	"io/fs"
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

func hiddenPath(name string) bool {
	return strings.HasPrefix(name, ".") || strings.Contains(name, "/.")
}

const searchPageSize = 100

func (c *UsageCache) Search(ctx context.Context, f *Files, query string, cursor int, hideHidden bool) (SearchResults, error) {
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
		if hideHidden && hiddenPath(entry.Path) {
			continue
		}
		if result.match(entry.EntryRef, entry.name, query, i) {
			break
		}
	}
	return result, nil
}

func (r *SearchResults) match(entry EntryRef, name, query string, index int) bool {
	if !strings.Contains(name, query) {
		return false
	}
	if len(r.Entries) == searchPageSize {
		r.NextCursor = index
		return true
	}
	r.Entries = append(r.Entries, entry)
	return false
}

func (f *Files) Search(ctx context.Context, cache *UsageCache, query string, cursor int) (SearchResults, error) {
	return cache.Search(ctx, f, query, cursor, false)
}

func (f MountedFiles) Search(ctx context.Context, _ *UsageCache, query string, cursor int) (SearchResults, error) {
	result := SearchResults{Status: "ready", Entries: []EntryRef{}}
	query = strings.ToLower(query)
	index := 0
	err := fs.WalkDir(f.Root.FS(), ".", func(rel string, entry fs.DirEntry, err error) error {
		if err != nil {
			return fileError(err)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		if !ValidFilePath(rel) {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if !entry.IsDir() && !entry.Type().IsRegular() {
			return nil
		}
		if index >= cursor && result.match(EntryRef{Path: rel, IsDir: entry.IsDir()}, strings.ToLower(entry.Name()), query, index) {
			return fs.SkipAll
		}
		index++
		return nil
	})
	if err != nil {
		return SearchResults{}, err
	}
	return result, nil
}
