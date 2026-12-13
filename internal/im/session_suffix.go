package im

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"csgclaw/internal/diagnostics"
)

// The durable format remains a conventional JSONL transcript. Appends have
// one record per commit; replacements never overwrite a live record in place.
func (c sessionCursor) writeSuffix(path, id string, start int, messages []Message, ops ...*diagnostics.Operation) (sessionCursor, error) {
	operation := diagnostics.OperationArg(ops)
	offset := c.info.Size()
	k := len(c.recent) - (c.count - start)
	replaced := c.recent[k:]
	if len(replaced) > 0 {
		offset = replaced[0].offset
	}
	count := start + len(messages)
	next := sessionCursor{count: count, clean: count, blobs: c.blobs}
	// Keep the old offsets available until publication succeeds.
	keep := min(k, max(0, recentSessionRows-len(messages)))
	next.recent = append(make([]sessionRow, 0, min(count, recentSessionRows)), c.recent[k-keep:k]...)
	var data bytes.Buffer
	var addedBlobs []string
	for i, m := range messages {
		line, blob, err := encodeSessionMessageLine(filepath.Dir(path), id, m, ops...)
		if err != nil {
			return sessionCursor{}, err
		}
		if blob != "" {
			addedBlobs = append(addedBlobs, filepath.Base(blob))
		}
		if i >= len(messages)-recentSessionRows {
			next.recent = append(next.recent, committedRow(offset+int64(data.Len()), blob, line))
		}
		data.Write(line)
		data.WriteByte('\n')
	}
	appendOnly := len(replaced) == 0 && len(messages) == 1
	flags := os.O_RDONLY
	if appendOnly {
		flags = os.O_RDWR | os.O_APPEND
	}
	file, err := os.OpenFile(path, flags, 0)
	if err != nil {
		return sessionCursor{}, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !sameSessionFile(c.info, info) {
		return sessionCursor{}, fmt.Errorf("IM session %q changed during write", id)
	}
	// Verify the exact rows being replaced, even if an editor preserved
	// timestamps. A pure append neither reads nor rewrites the prefix.
	unchanged := false
	if len(replaced) > 0 {
		started := time.Now()
		if offset < 0 || offset >= info.Size() || info.Size()-offset > recentSessionRows*(maxSessionJSONLLineBytes+1) {
			return sessionCursor{}, fmt.Errorf("invalid committed range for session %q", id)
		}
		saved := make([]byte, info.Size()-offset)
		if _, err := file.ReadAt(saved, offset); err != nil {
			return sessionCursor{}, err
		}
		operation.Observe("im.compare_read", time.Since(started), int64(len(saved)), 1)
		end := info.Size()
		for i := len(replaced) - 1; i >= 0; i-- {
			row := replaced[i]
			if row.offset < offset || row.offset >= end || saved[end-offset-1] != '\n' || sha256.Sum256(saved[row.offset-offset:end-offset-1]) != row.digest {
				return sessionCursor{}, fmt.Errorf("IM session %q changed externally, reload before writing", id)
			}
			end = row.offset
		}
		unchanged = bytes.Equal(saved, data.Bytes())
	}
	switch {
	case unchanged:
		operation.Observe("im.file_skipped", 0, int64(data.Len()), 1)
	case appendOnly:
		err = appendAndSync(file, info, data.Bytes(), operation)
	default:
		err = replaceSessionSuffix(file, info, offset, data.Bytes(), operation)
	}
	if err != nil {
		return sessionCursor{}, fmt.Errorf("write im session: %w", err)
	}
	synced := unchanged || appendOnly || syncSessionDir(filepath.Dir(path), len(c.blobs) > 0 || len(addedBlobs) > 0)
	next.info, err = os.Lstat(path)
	if err != nil {
		return sessionCursor{}, err
	}
	// Only update shared counts after publication. A rejected edit must
	// leave the original cursor intact for retries.
	for _, name := range addedBlobs {
		next.blobs[name]++
	}
	// Content-addressed blobs may be shared by duplicate historical rows.
	for _, row := range replaced {
		if row.blob == "" {
			continue
		}
		name := filepath.Base(row.blob)
		next.blobs[name]--
		if next.blobs[name] == 0 {
			delete(next.blobs, name)
			if synced {
				if err := os.Remove(filepath.Join(filepath.Dir(path), filepath.FromSlash(row.blob))); err != nil && !os.IsNotExist(err) {
					slog.Warn("defer IM session blob cleanup", "error", err)
				}
			}
		}
	}
	return next, nil
}

func sameSessionFile(a, b os.FileInfo) bool {
	return b != nil && os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime()) && a.Mode() == b.Mode()
}

// Clone the old file where supported. Otherwise stream the unchanged bytes
// into the temporary file with bounded memory. In both cases publish only
// after a successful sync, leaving the original intact on every earlier error.
func replaceSessionSuffix(src *os.File, info os.FileInfo, offset int64, data []byte, operation *diagnostics.Operation) error {
	path := src.Name()
	tmpName := filepath.Join(filepath.Dir(path), ".session-"+rand.Text()+".tmp")
	// For short prefixes streaming is cheaper than cloning the complete file.
	var tmp *os.File
	var cloned bool
	var err error
	if offset < 128<<10 {
		tmp, err = newSessionTemp(tmpName)
	} else {
		tmp, cloned, err = copySessionFile(src, tmpName)
	}
	if err != nil {
		return err
	}
	defer os.Remove(tmpName)
	defer tmp.Close()
	if cloned {
		if err := tmp.Truncate(offset); err != nil {
			return err
		}
		if _, err := tmp.Seek(offset, io.SeekStart); err != nil {
			return err
		}
		operation.Observe("im.clone", 0, offset, 1)
	} else {
		started := time.Now()
		n, err := io.CopyN(tmp, src, offset)
		operation.Observe("im.write", time.Since(started), n, 1)
		if err != nil {
			return err
		}
	}
	if err := writeAndSyncAttachmentTemp(tmp, bytes.NewReader(data), 0o600, operation); err != nil {
		return err
	}
	if err := src.Close(); err != nil {
		return err
	}
	current, err := os.Lstat(path)
	if err != nil || !sameSessionFile(info, current) {
		return fmt.Errorf("session changed during replacement")
	}
	return os.Rename(tmpName, path)
}

func newSessionTemp(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
}
