package im

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"csgclaw/internal/diagnostics"
	"csgclaw/internal/migrations/retiredclaws"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	// Keep each jsonl line safely under bufio.Scanner's default 64KiB token limit.
	maxSessionJSONLLineBytes = 56 * 1024
	// Upper bound when reading a line (legacy oversized rows or manual edits).
	maxSessionReadLineBytes = 16 * 1024 * 1024
	sessionBlobsDirName     = "blobs"
)

// sessionMessageLine is the on-disk jsonl shape. blob_ref points at spillover payload.
type sessionMessageLine struct {
	ScionRecipientID string              `json:"scion_recipient_id,omitempty"`
	RelayTranscript  *bool               `json:"relay_transcript,omitempty"`
	MemoryExcluded   bool                `json:"memory_excluded,omitempty"`
	RoomSequence     uint64              `json:"room_sequence,omitempty"`
	ID               string              `json:"id"`
	ClientMessageID  string              `json:"client_message_id,omitempty"`
	SenderID         string              `json:"sender_id"`
	Kind             string              `json:"kind,omitempty"`
	Content          string              `json:"content"`
	Pending          bool                `json:"pending,omitempty"`
	Event            *EventPayload       `json:"event,omitempty"`
	Metadata         map[string]any      `json:"metadata,omitempty"`
	CreatedAt        string              `json:"created_at"`
	Mentions         []Mention           `json:"mentions"`
	RelatesTo        *MessageRelation    `json:"relates_to,omitempty"`
	Thread           *ThreadSummary      `json:"thread,omitempty"`
	Attachments      []MessageAttachment `json:"attachments,omitempty"`
	BlobRef          string              `json:"blob_ref,omitempty"`
}

type sessionMessageBlob struct {
	Content     string              `json:"content,omitempty"`
	Event       *EventPayload       `json:"event,omitempty"`
	Metadata    map[string]any      `json:"metadata,omitempty"`
	Thread      *ThreadSummary      `json:"thread,omitempty"`
	Attachments []MessageAttachment `json:"attachments,omitempty"`
}

func messageToSessionLine(message Message) sessionMessageLine {
	return sessionMessageLine{
		ScionRecipientID: message.ScionRecipientID,
		RelayTranscript:  message.RelayTranscript,
		MemoryExcluded:   message.MemoryExcluded,
		ID:               message.ID,
		RoomSequence:     message.RoomSequence,
		ClientMessageID:  message.ClientMessageID,
		SenderID:         message.SenderID,
		Kind:             message.Kind,
		Content:          message.Content,
		Pending:          message.Pending,
		Event:            message.Event,
		Metadata:         message.Metadata,
		CreatedAt:        message.CreatedAt.UTC().Format(timeRFC3339Nano),
		Mentions:         message.Mentions,
		RelatesTo:        message.RelatesTo,
		Thread:           message.Thread,
		Attachments:      message.Attachments,
	}
}

func sessionLineToMessage(line sessionMessageLine) (Message, error) {
	createdAt, err := parseSessionCreatedAt(line.CreatedAt)
	if err != nil {
		return Message{}, err
	}
	return Message{
		ScionRecipientID: line.ScionRecipientID,
		RelayTranscript:  line.RelayTranscript,
		MemoryExcluded:   line.MemoryExcluded,
		ID:               line.ID,
		RoomSequence:     line.RoomSequence,
		ClientMessageID:  line.ClientMessageID,
		SenderID:         line.SenderID,
		Kind:             line.Kind,
		Content:          line.Content,
		Pending:          line.Pending,
		Event:            line.Event,
		Metadata:         retiredclaws.MessageMetadata(line.Metadata),
		CreatedAt:        createdAt,
		Mentions:         line.Mentions,
		RelatesTo:        line.RelatesTo,
		Thread:           line.Thread,
		Attachments:      cloneMessageAttachments(line.Attachments),
	}, nil
}

const timeRFC3339Nano = "2006-01-02T15:04:05.999999999Z07:00"

func parseSessionCreatedAt(raw string) (time.Time, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, fmt.Errorf("missing created_at")
	}
	parsed, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		parsed, err = time.Parse(time.RFC3339, raw)
	}
	if err != nil {
		return time.Time{}, fmt.Errorf("parse created_at %q: %w", raw, err)
	}
	return parsed.UTC(), nil
}

func validateSessionPathSegment(segment string) error {
	segment = strings.TrimSpace(segment)
	switch {
	case segment == "":
		return fmt.Errorf("empty session path segment")
	case segment == "." || segment == "..":
		return fmt.Errorf("invalid session path segment %q", segment)
	case strings.Contains(segment, "/"), strings.Contains(segment, "\\"):
		return fmt.Errorf("invalid session path segment %q", segment)
	default:
		return nil
	}
}

func sessionBlobRelativePath(roomID, messageID string, data []byte) (string, error) {
	if err := validateSessionPathSegment(roomID); err != nil {
		return "", err
	}
	if err := validateSessionPathSegment(messageID); err != nil {
		return "", err
	}
	// Keep the committed blob intact until the new session file is published.
	name := fmt.Sprintf("%s-%x.json", messageID, sha256.Sum256(data))
	return filepath.ToSlash(filepath.Join(sessionBlobsDirName, roomID, name)), nil
}

func loadMessagesJSONL(path, roomID string) ([]Message, error) {
	file, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("open im session: %w", err)
	}
	defer file.Close()

	lines, err := readSessionJSONLLines(file)
	if err != nil {
		return nil, err
	}

	sessionsRoot := filepath.Dir(path)
	messages := make([]Message, 0, len(lines))
	for _, line := range lines {
		message, err := decodeSessionMessageLine(sessionsRoot, line)
		if err != nil {
			return nil, err
		}
		messages = append(messages, message)
	}
	return messages, nil
}

func readSessionJSONLLines(r io.Reader) ([][]byte, error) {
	reader := bufio.NewReader(r)
	var lines [][]byte
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			trimmed := bytes.TrimSpace(line)
			if len(trimmed) == 0 {
				if err == io.EOF {
					break
				}
				continue
			}
			if len(trimmed) > maxSessionReadLineBytes {
				return nil, fmt.Errorf("im session line exceeds %d bytes", maxSessionReadLineBytes)
			}
			// An interrupted append may leave an unfinished last record. Legacy
			// complete records without a trailing newline remain readable.
			if err == io.EOF && !json.Valid(trimmed) {
				var record json.RawMessage
				if decodeErr := json.NewDecoder(bytes.NewReader(trimmed)).Decode(&record); errors.Is(decodeErr, io.ErrUnexpectedEOF) {
					break
				}
			}
			lines = append(lines, bytes.Clone(trimmed))
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read im session: %w", err)
		}
	}
	return lines, nil
}

func decodeSessionMessageLine(sessionsRoot string, line []byte) (Message, error) {
	var record sessionMessageLine
	if err := json.Unmarshal(line, &record); err != nil {
		// Legacy rows are plain Message JSON without blob_ref.
		var legacy Message
		if legacyErr := json.Unmarshal(line, &legacy); legacyErr != nil {
			return Message{}, fmt.Errorf("decode im session line: %w", err)
		}
		legacy.Metadata = retiredclaws.MessageMetadata(legacy.Metadata)
		return legacy, nil
	}

	message, err := sessionLineToMessage(record)
	if err != nil {
		return Message{}, fmt.Errorf("decode im session line: %w", err)
	}
	if strings.TrimSpace(record.BlobRef) == "" {
		return message, nil
	}

	blob, err := loadSessionMessageBlob(sessionsRoot, record.BlobRef)
	if err != nil {
		return Message{}, err
	}
	message.Content = blob.Content
	message.Event = blob.Event
	// Legacy blobs keep metadata inline in the session record.
	if blob.Metadata != nil {
		message.Metadata = retiredclaws.MessageMetadata(blob.Metadata)
	}
	message.Thread = blob.Thread
	message.Attachments = cloneMessageAttachments(blob.Attachments)
	return message, nil
}

func loadSessionMessageBlob(sessionsRoot, relativeRef string) (sessionMessageBlob, error) {
	relativeRef = strings.TrimSpace(relativeRef)
	if relativeRef == "" {
		return sessionMessageBlob{}, fmt.Errorf("empty blob_ref")
	}
	if filepath.IsAbs(relativeRef) {
		return sessionMessageBlob{}, fmt.Errorf("blob_ref must be relative")
	}
	path := filepath.Join(sessionsRoot, filepath.FromSlash(relativeRef))
	sessionsRootClean := filepath.Clean(sessionsRoot)
	pathClean := filepath.Clean(path)
	if !strings.HasPrefix(pathClean, sessionsRootClean+string(os.PathSeparator)) && pathClean != sessionsRootClean {
		return sessionMessageBlob{}, fmt.Errorf("blob_ref escapes sessions dir")
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return sessionMessageBlob{}, fmt.Errorf("read im session blob: %w", err)
	}
	var blob sessionMessageBlob
	if err := json.Unmarshal(data, &blob); err != nil {
		return sessionMessageBlob{}, fmt.Errorf("decode im session blob: %w", err)
	}
	return blob, nil
}

func saveMessagesJSONL(path, roomID string, messages []Message, operations ...*diagnostics.Operation) error {
	return saveSessionSnapshot(path, roomID, messages, nil, operations...)
}

func saveSessionSnapshot(path, roomID string, messages []Message, cursor *sessionCursor, operations ...*diagnostics.Operation) error {
	if err := validateSessionPathSegment(roomID); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create im session dir: %w", err)
	}

	sessionsRoot := filepath.Dir(path)
	if len(messages) == 0 {
		if err := truncateSessionJSONL(path, operations...); err != nil {
			return err
		}
		return removeRoomSessionBlobs(sessionsRoot, roomID)
	}

	blobDir := filepath.Join(sessionsRoot, sessionBlobsDirName, roomID)
	if err := os.MkdirAll(blobDir, 0o755); err != nil {
		return fmt.Errorf("create im session blobs dir: %w", err)
	}

	var data bytes.Buffer
	keepBlobs := make(map[string]int)
	if cursor != nil {
		*cursor = sessionCursor{count: len(messages), clean: len(messages), blobs: keepBlobs, recent: make([]sessionRow, 0, min(len(messages), recentSessionRows))}
		cursor.clients.extend(messages[:max(0, len(messages)-recentSessionRows)])
	}
	for i, message := range messages {
		line, blobRef, err := encodeSessionMessageLine(sessionsRoot, roomID, message, operations...)
		if err != nil {
			return err
		}
		if blobRef != "" {
			keepBlobs[filepath.Base(blobRef)]++
		}
		if cursor != nil && i >= len(messages)-recentSessionRows {
			cursor.recent = append(cursor.recent, committedRow(int64(data.Len()), blobRef, line))
		}
		data.Write(line)
		data.WriteByte('\n')
	}

	appended, err := appendSessionJSONL(path, data.Bytes(), operations...)
	var replaced bool
	if err == nil && !appended {
		replaced, err = replaceIfChanged(path, data.Bytes(), 0o600, operations...)
	}
	if err != nil {
		return fmt.Errorf("write im session: %w", err)
	}
	// Once the transcript is committed, a cleanup error cannot roll it
	// back. Do not reject an acknowledged message or let retries duplicate it.
	if replaced && !syncSessionDir(sessionsRoot, true) {
		return nil
	}
	if err := cleanupRoomSessionBlobs(blobDir, keepBlobs); err != nil {
		slog.Warn("defer IM session blob cleanup", "error", err)
	}
	return nil
}

// Append only an exact extension of the committed snapshot. Updates, deletions,
// legacy encodings and externally changed files use atomic replacement instead.
func appendSessionJSONL(path string, data []byte, operations ...*diagnostics.Operation) (bool, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || !persistedModeMatches(info.Mode(), 0o600) || info.Size() >= int64(len(data)) {
		return false, nil
	}
	size := int(info.Size())
	// A partial batch append can make only some of a checkpoint visible.
	// Publish multiple rows via the atomic snapshot path instead.
	if (size > 0 && data[size-1] != '\n') || bytes.IndexByte(data[size:len(data)-1], '\n') >= 0 {
		return false, nil
	}
	file, err := os.OpenFile(path, os.O_RDWR|os.O_APPEND, 0)
	if err != nil {
		return false, nil
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) || opened.Size() != info.Size() || !opened.ModTime().Equal(info.ModTime()) {
		return false, nil
	}
	operation := diagnostics.OperationArg(operations)
	started := time.Now()
	var buffer [32 * 1024]byte
	matched, read := true, 0
	// Recent-message updates usually differ at the end. Reject those before
	// reading the rest of the history for the append-only fast path.
	for remaining := size; remaining > 0; {
		length := min(len(buffer), remaining)
		offset := remaining - length
		n, readErr := file.ReadAt(buffer[:length], int64(offset))
		matched = readErr == nil && n == length && bytes.Equal(buffer[:n], data[offset:offset+n])
		read += n
		if !matched {
			break
		}
		remaining = offset
	}
	operation.Observe("im.compare_read", time.Since(started), int64(read), 1)
	current, err := file.Stat()
	if !matched || err != nil || current.Size() != info.Size() || !current.ModTime().Equal(info.ModTime()) {
		return false, nil
	}
	return true, appendAndSync(file, info, data[size:], operation)
}

func appendAndSync(file *os.File, info os.FileInfo, delta []byte, operation *diagnostics.Operation) error {
	started := time.Now()
	written, writeErr := file.Write(delta)
	operation.Observe("im.write", time.Since(started), int64(written), 1)
	if writeErr == nil && written != len(delta) {
		writeErr = io.ErrShortWrite
	}
	if writeErr == nil {
		started = time.Now()
		writeErr = file.Sync()
		operation.Observe("im.fsync", time.Since(started), 0, 1)
	}
	if writeErr != nil {
		// A retry must start from the last committed prefix after a short write.
		return errors.Join(writeErr, rollbackSessionAppend(file, info, delta[:written]))
	}
	operation.Observe("im.append", 0, int64(written), 1)
	return file.Close()
}

func sessionAppendFlags() int {
	if runtime.GOOS == "windows" {
		return os.O_WRONLY | os.O_APPEND
	}
	return os.O_RDWR | os.O_APPEND
}

// Windows append handles lack FILE_WRITE_DATA, which is required to
// truncate. Keep the original handle open and acquire the extra rights only
// on failure. Never truncate a replacement file or a different writer's tail.
func rollbackSessionAppend(file *os.File, before os.FileInfo, written []byte) error {
	if len(written) == 0 {
		return nil
	}
	repair := file
	if runtime.GOOS == "windows" {
		var err error
		repair, err = os.OpenFile(file.Name(), os.O_RDWR, 0)
		if err != nil {
			return fmt.Errorf("open session for rollback: %w", err)
		}
		defer repair.Close()
	}
	current, err := repair.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(before, current) || current.Size() != before.Size()+int64(len(written)) {
		return fmt.Errorf("session changed before rollback")
	}
	tail := make([]byte, len(written))
	if _, err := repair.ReadAt(tail, before.Size()); err != nil {
		return err
	}
	if !bytes.Equal(tail, written) {
		return fmt.Errorf("session tail changed before rollback")
	}
	if err := repair.Truncate(before.Size()); err != nil {
		return err
	}
	return repair.Sync()
}

func truncateSessionJSONL(path string, operations ...*diagnostics.Operation) error {
	if err := writeFileIfChanged(path, nil, 0o600, operations...); err != nil {
		return fmt.Errorf("write empty im session: %w", err)
	}
	return nil
}

func encodeSessionMessageLine(sessionsRoot, roomID string, message Message, operations ...*diagnostics.Operation) ([]byte, string, error) {
	operation := diagnostics.OperationArg(operations)
	if err := validateSessionPathSegment(message.ID); err != nil {
		return nil, "", fmt.Errorf("encode im session message: %w", err)
	}

	line := messageToSessionLine(message)
	serializedata := operation.Measure("im.serialize")
	data, err := json.Marshal(line)
	serializedata()
	if err != nil {
		return nil, "", fmt.Errorf("encode im session message: %w", err)
	}
	if len(data) <= maxSessionJSONLLineBytes {
		return data, "", nil
	}

	blob := sessionMessageBlob{
		Content:     message.Content,
		Event:       message.Event,
		Metadata:    message.Metadata,
		Thread:      message.Thread,
		Attachments: message.Attachments,
	}
	serializeblobData := operation.Measure("im.serialize")
	blobData, err := json.Marshal(blob)
	serializeblobData()
	if err != nil {
		return nil, "", fmt.Errorf("encode im session blob: %w", err)
	}
	relativeRef, err := sessionBlobRelativePath(roomID, message.ID, blobData)
	if err != nil {
		return nil, "", err
	}

	line.Content = ""
	line.Event = nil
	line.Metadata = nil
	line.Thread = nil
	line.Attachments = nil
	line.BlobRef = relativeRef
	serializeAgain := operation.Measure("im.serialize")
	data, err = json.Marshal(line)
	serializeAgain()
	if err != nil {
		return nil, "", fmt.Errorf("encode im session message: %w", err)
	}
	if len(data) > maxSessionJSONLLineBytes {
		return nil, "", fmt.Errorf("encode im session message: metadata exceeds %d bytes for message %s", maxSessionJSONLLineBytes, message.ID)
	}
	blobPath := filepath.Join(sessionsRoot, filepath.FromSlash(relativeRef))
	changed, err := replaceIfChanged(blobPath, blobData, 0o600, operations...)
	if err != nil {
		return nil, "", fmt.Errorf("write im session blob: %w", err)
	}
	// Make a new blob durable before publishing its reference.
	if changed && !syncSessionDir(filepath.Dir(blobPath), true) {
		return nil, "", fmt.Errorf("sync im session blob directory")
	}
	return data, relativeRef, nil
}

func cleanupRoomSessionBlobs(blobDir string, keep map[string]int) error {
	entries, err := os.ReadDir(blobDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("read im session blobs dir: %w", err)
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		if _, ok := keep[entry.Name()]; ok {
			continue
		}
		if err := os.Remove(filepath.Join(blobDir, entry.Name())); err != nil {
			return fmt.Errorf("remove stale im session blob: %w", err)
		}
	}
	return nil
}

func removeRoomSessionBlobs(sessionsDir, roomID string) error {
	if err := validateSessionPathSegment(roomID); err != nil {
		return err
	}
	blobDir := filepath.Join(sessionsDir, sessionBlobsDirName, roomID)
	if err := os.RemoveAll(blobDir); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove im session blobs dir: %w", err)
	}
	return nil
}
