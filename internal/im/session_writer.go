package im

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"csgclaw/internal/diagnostics"
)

// Writers take the barrier before the state lock. Structural changes (reload,
// deletion, full snapshots and asset collection) drain all session writers.
// Readers only take the state lock and see the last published messages during IO.
type serviceMutex struct {
	sync.RWMutex
	barrier sync.RWMutex
	busy    map[string]chan struct{}
}

func (m *serviceMutex) Lock() {
	m.barrier.Lock()
	m.RWMutex.Lock()
}

func (m *serviceMutex) Unlock() {
	m.RWMutex.Unlock()
	m.barrier.Unlock()
}

type messageWrite struct {
	s    *Service
	hold func()
	id   string // empty for a transaction that also needs the shared room index
}

// A waiting writer releases both locks before waiting on its room. In
// particular, it cannot block the current owner from publishing its result.
func (s *Service) lockMessage(id, locale string, sharedFiles, mayReplace bool) messageWrite {
	m := &s.mu
	for !sharedFiles && id != "" {
		m.barrier.RLock()
		m.RWMutex.Lock()
		if done := m.busy[id]; done != nil {
			m.RWMutex.Unlock()
			m.barrier.RUnlock()
			<-done
			continue
		}
		room := s.rooms[id]
		// Changes to the index, thread snapshots or shared assets retain the
		// existing exclusive commit. Cloud dispatch also distinguishes a
		// log-only checkpoint from a reply that commits the index.
		if room == nil || !s.diskStamp.initialized || !s.diskStamp.stateFile.exists || !s.diskStamp.roomFiles[id].exists ||
			room.CloudAgent != nil || room.UsesUnreadNotifications() || (mayReplace && len(room.Threads) > 0) ||
			(strings.TrimSpace(locale) != "" && messagePresentationLocale(locale) != room.Locale) {
			m.RWMutex.Unlock()
			m.barrier.RUnlock()
			break
		}
		if m.busy == nil {
			m.busy = make(map[string]chan struct{})
		}
		m.busy[id] = make(chan struct{})
		return messageWrite{s: s, id: id}
	}
	m.Lock()
	return messageWrite{s: s}
}

func (w *messageWrite) unlock() {
	if w.hold != nil {
		w.hold()
	}
	m := &w.s.mu
	if w.id == "" {
		m.Unlock()
		return
	}
	close(m.busy[w.id])
	delete(m.busy, w.id)
	m.RWMutex.Unlock()
	m.barrier.RUnlock()
}

// A negative index appends. The caller publishes only after a successful
// commit. For a move, all messages following the old position shift left.
type sessionEdit struct {
	at      int
	message Message
	move    bool
}

func (edit sessionEdit) apply(messages []Message) []Message {
	if edit.at < 0 {
		return append(messages, edit.message)
	}
	if edit.move {
		copy(messages[edit.at:], messages[edit.at+1:])
		messages[len(messages)-1] = edit.message
	} else {
		messages[edit.at] = edit.message
	}
	return messages
}

// The room stays immutable while the state lock is dropped. Only the owner
// of this room can use the spare capacity beyond the published slice length.
func (w *messageWrite) commit(room *Room, edit sessionEdit, transient bool, ops ...*diagnostics.Operation) error {
	s := w.s
	operation := diagnostics.OperationArg(ops)
	cursor := s.cursors[w.id]
	if transient {
		operation.Attribute("persistence", "transient")
		if edit.at >= 0 && edit.at < cursor.clean {
			cursor.clean = edit.at
			s.cursors[w.id] = cursor
		}
		room.Messages = edit.apply(room.Messages)
		return nil
	}
	operation.Attribute("persistence", "disk")
	defer operation.Measure("im.persist")()
	operation.Observe("im.rooms_saved", 0, 0, 1)
	snapshot := operation.Measure("im.snapshot")
	base := filepath.Dir(s.statePath)
	path := filepath.Join(base, sessionRelativePath(w.id))
	stamp := s.diskStamp.roomFiles[w.id]
	index := s.diskStamp.stateFile
	snapshot()
	var err error
	func() {
		if w.hold != nil {
			w.hold()
		}
		s.mu.RWMutex.Unlock()
		defer func() {
			wait := operation.Measure("im.lock_wait")
			s.mu.RWMutex.Lock()
			wait()
			w.hold = operation.Measure("im.lock_hold")
		}()
		started := time.Now()
		if statFileStamp(s.statePath) != index {
			err = fmt.Errorf("IM index changed externally, reload before writing")
			return
		}
		operation.Observe("im.file_skipped", time.Since(started), index.size, 1)
		cursor, err = writeSessionEdit(path, w.id, room.Messages, edit, stamp, cursor, ops...)
	}()
	if err != nil {
		return err
	}
	if s.cursors == nil {
		s.cursors = make(map[string]sessionCursor)
	}
	room.Messages = edit.apply(room.Messages)
	// Only rows that have left the editable window can enter the
	// immutable client-ID index. Publish it under the state lock.
	cursor.clients.extend(room.Messages[:cursor.count-len(cursor.recent)])
	s.cursors[w.id] = cursor
	s.diskStamp.roomFiles[w.id] = stampFromInfo(cursor.info)
	s.diskStamp.sessionsDir = statFileStamp(filepath.Join(base, sessionsDirName))
	return nil
}

// Populated lazily by a verified snapshot. Never infer a committed prefix
// from slice length: progress may exist only in memory, or have moved.
type sessionCursor struct {
	info    os.FileInfo
	count   int // rows on disk
	clean   int // unchanged prefix, excluding any in-memory edits
	recent  []sessionRow
	blobs   map[string]int
	clients clientIndex
}

// Index only client-supplied idempotency keys on the committed prefix.
// The tail remains a bounded scan and may be edited, moved or transient.
type clientKey struct{ sender, id string }
type clientIndex struct {
	count int
	first map[clientKey]int
}

func (x *clientIndex) extend(prefix []Message) {
	for i := x.count; i < len(prefix); i++ {
		m := &prefix[i]
		if m.ClientMessageID == "" {
			continue
		}
		if x.first == nil {
			x.first = make(map[clientKey]int)
		}
		key := clientKey{m.SenderID, m.ClientMessageID}
		if _, seen := x.first[key]; !seen {
			x.first[key] = i
		}
	}
	x.count = len(prefix)
}

func (s *Service) messageByClientIDLocked(room *Room, sender, key string) (Message, bool) {
	c := s.cursors[room.ID]
	start := 0
	if c.clients.count <= c.clean && c.clients.count <= len(room.Messages) {
		if i, ok := c.clients.first[clientKey{sender, key}]; ok {
			return s.presentMessageLocked(*room, room.Messages[i], ""), true
		}
		start = c.clients.count
	}
	for i := start; i < len(room.Messages); i++ {
		m := &room.Messages[i]
		if m.SenderID == sender && m.ClientMessageID == key {
			return s.presentMessageLocked(*room, *m, ""), true
		}
	}
	return Message{}, false
}

// Concurrent turns can each replace a different recent progress message.
// Bound offsets per room, regardless of the length of its transcript.
const recentSessionRows = 64

type sessionRow struct {
	offset int64
	blob   string
	digest [sha256.Size]byte
}

func committedRow(offset int64, blob string, line []byte) sessionRow {
	return sessionRow{offset: offset, blob: blob, digest: sha256.Sum256(line)}
}

func writeSessionEdit(path, id string, messages []Message, edit sessionEdit, stamp fileStamp, c sessionCursor, ops ...*diagnostics.Operation) (sessionCursor, error) {
	info, err := os.Lstat(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		// A failed publication may have lost its destination. Recreate it
		// from the complete live view, never by appending just the new row.
		c = sessionCursor{}
	case err != nil:
		return sessionCursor{}, err
	case !info.Mode().IsRegular():
		return sessionCursor{}, fmt.Errorf("IM session %q is not a regular file", id)
	case stampFromInfo(info) != stamp:
		// A metadata-only touch is harmless, but an external edit must not
		// be overwritten with a stale snapshot.
		if !sessionMatchesMessages(path, id, messages) {
			return sessionCursor{}, fmt.Errorf("IM session %q changed externally, reload before writing", id)
		}
		c = sessionCursor{}
	}
	start := c.clean
	if edit.at >= 0 {
		start = min(start, edit.at)
	}
	if c.info != nil && persistedModeMatches(info.Mode(), 0600) && c.count <= len(messages) && start >= c.count-len(c.recent) {
		suffix := messages[start:]
		if edit.at >= 0 {
			edit.at -= start
			suffix = slices.Clone(suffix)
		}
		return c.writeSuffix(path, id, start, edit.apply(suffix), ops...)
	}
	// writeSuffix checks identity on the open file. Only the snapshot
	// path also needs a path-based identity check, which on Windows opens
	// another handle to obtain the file ID.
	if c.info != nil && !os.SameFile(info, c.info) && !sessionMatchesMessages(path, id, messages) {
		return sessionCursor{}, fmt.Errorf("IM session %q replaced externally, reload before writing", id)
	}
	// First checkpoint after load, older edits and migrations use the original
	// validated snapshot path. No startup scan or on-disk cursor is required.
	if edit.at >= 0 {
		messages = slices.Clone(messages)
	}
	err = saveSessionSnapshot(path, id, edit.apply(messages), &c, ops...)
	if err != nil {
		return sessionCursor{}, err
	}
	c.info, err = committedSessionInfo(path)
	return c, err
}

func sessionMatchesMessages(path, id string, messages []Message) bool {
	saved, err := loadMessagesJSONL(path, id)
	if err != nil || len(messages) != len(saved) {
		return false
	}
	for i := range messages {
		a, err := json.Marshal(messageToSessionLine(saved[i]))
		if err != nil {
			return false
		}
		b, err := json.Marshal(messageToSessionLine(messages[i]))
		if err != nil || !bytes.Equal(a, b) {
			return false
		}
	}
	return true
}
