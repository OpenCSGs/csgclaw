package im

import (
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
	s.mu.RLock()
	defer s.mu.RUnlock()
	room, ok := s.rooms[strings.TrimSpace(roomID)]
	if !ok {
		return nil, ErrRoomNotFound
	}
	entries := make([]MessageOutlineEntry, 0)
	for i := range room.Messages {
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
			if len(entries) > 0 && entries[len(entries)-1].Preview == "" && !IsAgentActivityMessage(*m) {
				entries[len(entries)-1].Preview = outlineExcerpt(m.Content, 480)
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
		entries = append(entries, entry)
	}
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
