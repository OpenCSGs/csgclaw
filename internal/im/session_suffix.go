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
	"runtime"
	"sync"
	"time"

	"csgclaw/internal/diagnostics"
)

const smallSessionBytes = 128 << 10

// io.CopyN's generic fallback uses 32 KiB transfers. Large non-clonable
// Windows transcripts otherwise need hundreds of read/write round trips.
const sessionCopyBytes = 512 << 10

var sessionCopyBuffers = sync.Pool{New: func() any { return new([sessionCopyBytes]byte) }}

func copySessionPrefix(dst io.Writer, src io.Reader, size int64) (int64, error) {
	if runtime.GOOS != "windows" || size < smallSessionBytes {
		return io.CopyN(dst, src, size)
	}
	buf := sessionCopyBuffers.Get().(*[sessionCopyBytes]byte)
	defer func() {
		clear(buf[:min(size, sessionCopyBytes)])
		sessionCopyBuffers.Put(buf)
	}()
	// Hide ReaderFrom so the destination cannot bypass the supplied buffer.
	n, err := io.CopyBuffer(struct{ io.Writer }{dst}, io.LimitReader(src, size), buf[:])
	if err == nil && n != size {
		err = io.ErrUnexpectedEOF
	}
	return n, err
}

// Share scratch buffers only for the Windows small-file path. Never keep
// transcript bytes in the pool or pin one buffer per inactive room.
var smallSessionBuffers = sync.Pool{New: func() any { return new([smallSessionBytes]byte) }}

func releaseSessionBuffer(buf *[smallSessionBytes]byte, used int64) {
	clear(buf[:used])
	smallSessionBuffers.Put(buf)
}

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
	next := sessionCursor{count: count, clean: count, blobs: c.blobs, clients: c.clients}
	// Keep the old offsets available until publication succeeds.
	appendOnly := len(replaced) == 0 && len(messages) == 1
	keep := min(k, max(0, recentSessionRows-len(messages)))
	var delta []byte
	var addedBlobs []string
	if !appendOnly {
		next.recent = append(make([]sessionRow, 0, min(count, recentSessionRows)), c.recent[k-keep:k]...)
	}
	var appended sessionRow
	for i, m := range messages {
		line, blob, err := encodeSessionMessageLine(filepath.Dir(path), id, m, ops...)
		if err != nil {
			return sessionCursor{}, err
		}
		if blob != "" {
			addedBlobs = append(addedBlobs, filepath.Base(blob))
		}
		if appendOnly {
			appended = committedRow(offset, blob, line)
			delta = append(line, '\n')
			break
		}
		if i >= len(messages)-recentSessionRows {
			next.recent = append(next.recent, committedRow(offset+int64(len(delta)), blob, line))
		}
		delta = append(delta, line...)
		delta = append(delta, '\n')
	}
	flags := os.O_RDONLY
	if appendOnly {
		// The verified append path never reads history. Requesting read
		// access as well can be expensive when reopening a large NTFS file.
		flags = sessionAppendFlags()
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
		// NTFS uses the streaming fallback. For small files read the
		// prefix and tail together, then reuse the buffer for one write.
		readFrom := offset
		var buf []byte
		if size := max(info.Size(), offset+int64(len(delta))); runtime.GOOS == "windows" && offset > 0 && size <= smallSessionBytes {
			scratch := smallSessionBuffers.Get().(*[smallSessionBytes]byte)
			defer releaseSessionBuffer(scratch, size)
			buf = scratch[:info.Size()]
			readFrom = 0
		} else {
			buf = make([]byte, info.Size()-offset)
		}
		if _, err := file.ReadAt(buf, readFrom); err != nil {
			return sessionCursor{}, err
		}
		operation.Observe("im.compare_read", time.Since(started), int64(len(buf)), 1)
		saved := buf[offset-readFrom:]
		end := info.Size()
		for i := len(replaced) - 1; i >= 0; i-- {
			row := replaced[i]
			if row.offset < offset || row.offset >= end || saved[end-offset-1] != '\n' || sha256.Sum256(saved[row.offset-offset:end-offset-1]) != row.digest {
				return sessionCursor{}, fmt.Errorf("IM session %q changed externally, reload before writing", id)
			}
			end = row.offset
		}
		unchanged = bytes.Equal(saved, delta)
		if !unchanged && readFrom < offset {
			delta = append(buf[:offset], delta...)
			offset = 0
		}
	}
	switch {
	case unchanged:
		operation.Observe("im.file_skipped", 0, int64(len(delta)), 1)
	case appendOnly:
		err = appendAndSync(file, info, delta, operation)
	default:
		err = replaceSessionSuffix(file, info, offset, delta, operation)
	}
	if err != nil {
		return sessionCursor{}, fmt.Errorf("write im session: %w", err)
	}
	synced := unchanged || appendOnly || syncSessionDir(filepath.Dir(path), len(c.blobs) > 0 || len(addedBlobs) > 0)
	next.info, err = committedSessionInfo(path)
	if err != nil {
		return sessionCursor{}, err
	}
	// The previous window must stay usable until every fallible step
	// has succeeded. Advance it in place only for a committed append.
	if appendOnly {
		next.recent = c.recent
		if len(next.recent) == recentSessionRows {
			copy(next.recent, next.recent[1:])
			next.recent = next.recent[:recentSessionRows-1]
		}
		next.recent = append(next.recent, appended)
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

// On Windows Lstat resolves the file ID lazily by reopening the path.
// Pin it before returning the cursor so later replacements cannot inherit it.
func committedSessionInfo(path string) (os.FileInfo, error) {
	if runtime.GOOS != "windows" {
		return os.Lstat(path)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return f.Stat()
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
	if offset < smallSessionBytes {
		tmp, err = newSessionTemp(tmpName)
	} else {
		tmp, cloned, err = copySessionFile(src, tmpName)
	}
	if err != nil {
		return err
	}
	published := false
	defer func() {
		if !published {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
		}
	}()
	if cloned {
		if err := tmp.Truncate(offset); err != nil {
			return err
		}
		if _, err := tmp.Seek(offset, io.SeekStart); err != nil {
			return err
		}
		operation.Observe("im.clone", 0, offset, 1)
	} else if offset > 0 {
		started := time.Now()
		n, err := copySessionPrefix(tmp, src, offset)
		elapsed := time.Since(started)
		operation.Observe("im.write", elapsed, n, 1)
		operation.Observe("im.prefix_copy", elapsed, n, 1)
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
	renameStart := time.Now()
	err = os.Rename(tmpName, path)
	operation.Observe("im.rename", time.Since(renameStart), 0, 1)
	if err != nil {
		return err
	}
	published = true
	return nil
}

func newSessionTemp(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
}
