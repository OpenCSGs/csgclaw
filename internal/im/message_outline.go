package im

import (
	"slices"
	"strings"
	"time"
)

// MessageOutlineEntry describes one human turn without loading its transcript.
type MessageOutlineEntry struct {
	ID         string    `json:"id"`
	SenderID   string    `json:"sender_id"`
	CreatedAt  time.Time `json:"created_at"`
	Label      string    `json:"label"`
	Attachment string    `json:"attachment,omitempty"`
	Preview    string    `json:"preview,omitempty"`
}

func (s *Service) MessageOutline(roomID string) ([]MessageOutlineEntry, error) {
	return s.MessageOutlineBefore(roomID, "", 0)
}

// MessageOutlineBefore scans backwards to avoid materializing older labels on
// the first paint. A reply belongs to the preceding visible human message.
func (s *Service) MessageOutlineBefore(roomID, before string, limit int) ([]MessageOutlineEntry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	room, ok := s.rooms[strings.TrimSpace(roomID)]
	if !ok {
		return nil, ErrRoomNotFound
	}
	entries := make([]MessageOutlineEntry, 0)
	end := len(room.Messages)
	if before != "" {
		end = messageIndexByID(room.Messages, before)
		if end < 0 {
			return nil, ErrMessageNotFound
		}
	}
	var preview string
	for i := end - 1; i >= 0; i-- {
		m := &room.Messages[i]
		if m.Pending || m.ID == "" || isThreadReply(*m) || m.Kind == MessageKindEvent || m.Event != nil || IsAutonomousCoordinationNotice(*m) {
			continue
		}
		user, ok := s.userForLocalIDLocked(m.SenderID)
		if !ok {
			continue
		}
		meta, _ := m.Metadata["csgclaw"].(map[string]any)
		input, _ := meta["request_user_input"].(map[string]any)
		if input["kind"] == "answer" || meta["agent_activity"] != nil || messageTurnProgress(*m) != nil {
			continue
		}
		if user.Role == "agent" || user.Role == "worker" || user.Role == "manager" || user.AgentID != "" || user.LegacyNotifier {
			if !IsAgentActivityMessage(*m) && strings.TrimSpace(m.Content) != "" {
				preview = m.Content
			}
			continue
		}
		if IsAgentActivityMessage(*m) {
			continue
		}
		entry := MessageOutlineEntry{ID: m.ID, SenderID: m.SenderID, CreatedAt: m.CreatedAt, Label: outlineExcerpt(m.Content, 320)}
		if len(m.Attachments) > 0 {
			entry.Attachment = outlineExcerpt(m.Attachments[0].Name, 160)
		}
		entry.Preview = outlineExcerpt(preview, 480)
		preview = ""
		entries = append(entries, entry)
		if limit > 0 && len(entries) >= limit {
			break
		}
	}
	slices.Reverse(entries)
	return entries, nil
}

// Stop at a rune boundary without copying or decoding the rest of a long message.
func outlineExcerpt(content string, limit int) string {
	content = strings.TrimSpace(content)
	for offset := range content {
		if limit == 0 {
			return content[:offset]
		}
		limit--
	}
	return content
}
