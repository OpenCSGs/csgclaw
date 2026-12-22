package im

import (
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"

	"csgclaw/internal/apitypes"
)

// ListRoomAttachments uses the same live references as attachment garbage collection.
// It includes thread replies and retained context, regardless of transcript paging.
func (s *Service) ListRoomAttachments(roomID string, opts apitypes.RoomAttachmentListOptions) (apitypes.RoomAttachmentList, error) {
	if opts.From < 0 || opts.Limit < 0 || opts.Limit > 200 {
		return apitypes.RoomAttachmentList{}, fmt.Errorf("from must be nonnegative and limit must be between 1 and 200")
	}
	if opts.Limit == 0 {
		opts.Limit = 50
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	room, ok := s.rooms[strings.TrimSpace(roomID)]
	if !ok {
		return apitypes.RoomAttachmentList{}, ErrRoomNotFound
	}
	items := roomAttachmentReferences(room)
	query, messageID := strings.ToLower(strings.TrimSpace(opts.Query)), strings.TrimSpace(opts.MessageID)
	filtered := make([]apitypes.RoomAttachment, 0, len(items))
	for _, item := range items {
		if (query == "" || strings.Contains(strings.ToLower(item.Name), query)) && (messageID == "" || item.MessageID == messageID) {
			filtered = append(filtered, item)
		}
	}
	sort.Slice(filtered, func(i, j int) bool {
		a, b := filtered[i], filtered[j]
		switch opts.Sort {
		case "name-asc", "name-desc":
			cmp := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
			if cmp != 0 {
				if opts.Sort == "name-desc" {
					return cmp > 0
				}
				return cmp < 0
			}
		default:
			if !a.CreatedAt.Equal(b.CreatedAt) {
				if a.CreatedAt.IsZero() || b.CreatedAt.IsZero() {
					return !a.CreatedAt.IsZero()
				}
				if opts.Sort == "updated-asc" {
					return a.CreatedAt.Before(b.CreatedAt)
				}
				return a.CreatedAt.After(b.CreatedAt)
			}
		}
		return a.ID > b.ID
	})
	start := min(opts.From, len(filtered))
	end := start + min(opts.Limit, len(filtered)-start)
	return apitypes.RoomAttachmentList{Items: filtered[start:end], Total: len(filtered), From: opts.From, Limit: opts.Limit}, nil
}

// RoomAttachmentFile rejects an ID unless it is still referenced by this room.
func (s *Service) RoomAttachmentFile(roomID, attachmentID string) (AttachmentFile, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	room, ok := s.rooms[strings.TrimSpace(roomID)]
	if !ok {
		return AttachmentFile{}, ErrRoomNotFound
	}
	attachmentID = strings.TrimSpace(attachmentID)
	if attachmentID == "" || !roomReferencesAttachment(room, attachmentID) {
		return AttachmentFile{}, ErrRoomAttachmentNotFound
	}
	if strings.TrimSpace(s.statePath) == "" {
		return AttachmentFile{}, fmt.Errorf("attachment storage is not configured")
	}
	return s.attachmentFileLocked(attachmentID, true)
}

func (s *Service) hasRoomAttachmentReferenceLocked(originID, attachmentID string) bool {
	if room := s.rooms[originID]; room != nil && roomReferencesAttachment(room, attachmentID) {
		return true
	}
	for id, room := range s.rooms {
		if id != originID && roomReferencesAttachment(room, attachmentID) {
			return true
		}
	}
	return false
}

func roomReferencesAttachment(room *Room, attachmentID string) bool {
	contains := func(messages []Message) bool {
		for _, message := range messages {
			for _, attachment := range message.Attachments {
				if attachment.ID == attachmentID {
					return true
				}
			}
		}
		return false
	}
	return contains(room.Messages) || slices.ContainsFunc(room.Threads, func(thread ThreadState) bool {
		return contains(thread.Context)
	})
}

func roomAttachmentReferences(room *Room) []apitypes.RoomAttachment {
	seen := make(map[string]bool)
	items := make([]apitypes.RoomAttachment, 0)
	collect := func(messages []Message) {
		for _, message := range messages {
			// A pending outbox row is not part of the transcript yet, so its
			// attachments must not show up in a surface the transcript hides.
			// roomReferencesAttachment still counts them, so the blob survives
			// until the row is delivered.
			if message.Pending {
				continue
			}
			for _, a := range message.Attachments {
				if a.ID == "" || seen[a.ID] {
					continue
				}
				seen[a.ID] = true
				items = append(items, apitypes.RoomAttachment{ID: a.ID, Name: a.Name, Kind: a.Kind, MediaType: a.MediaType, SizeBytes: a.SizeBytes, SHA256: a.SHA256, CreatedAt: a.CreatedAt, MessageID: message.ID, SenderID: message.SenderID})
			}
		}
	}
	collect(room.Messages)
	for _, thread := range room.Threads {
		collect(thread.Context)
	}
	return items
}

var ErrRoomAttachmentNotFound = errors.New("attachment not found in room")

// DeleteRoomAttachment removes only this room's references. The existing asset
// collector retains blobs used by other attachment IDs or rooms.
func (s *Service) DeleteRoomAttachment(roomID, attachmentID string) error {
	roomID, attachmentID = strings.TrimSpace(roomID), strings.TrimSpace(attachmentID)
	s.mu.Lock()
	defer s.mu.Unlock()
	room, ok := s.rooms[roomID]
	if !ok {
		return ErrRoomNotFound
	}
	found := false
	remove := func(messages []Message) []Message {
		result := append([]Message(nil), messages...)
		for i, message := range result {
			attachments := make([]MessageAttachment, 0, len(message.Attachments))
			for _, attachment := range message.Attachments {
				if attachment.ID == attachmentID {
					found = true
					continue
				}
				attachments = append(attachments, attachment)
			}
			result[i].Attachments = attachments
		}
		return result
	}
	next := *room
	next.Messages = remove(room.Messages)
	next.Threads = append([]ThreadState(nil), room.Threads...)
	for i := range next.Threads {
		next.Threads[i].Context = remove(next.Threads[i].Context)
	}
	if !found {
		return ErrRoomAttachmentNotFound
	}
	// Persist references before collecting bytes. The room index and message IDs
	// are unchanged, so only the message and retained-context files need updating.
	persist := func(value Room) error {
		if s.statePath == "" {
			return nil
		}
		if err := saveRoomMessagesForState(s.statePath, value); err != nil {
			return err
		}
		return saveRoomThreadsForState(s.statePath, value)
	}
	if err := persist(next); err != nil {
		return errors.Join(err, persist(*room))
	}
	*room = next
	s.recordSessionStampLocked(roomID)
	cleanupErr := cleanupAssetFilesForState(s.statePath, s.bootstrapLocked().Rooms)
	if s.bus != nil {
		s.bus.Publish(Event{Type: EventTypeRoomAttachmentDeleted, RoomID: roomID, AttachmentID: attachmentID})
	}
	return cleanupErr
}
