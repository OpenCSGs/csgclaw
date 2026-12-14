package im

import (
	"slices"
	"strings"
	"time"
)

// ConversationPreview retains the transcript's final message, even if an
// older line was edited later. Sorting uses the most recent activity instead.
type ConversationPreview struct {
	Room     Room
	Activity time.Time
}

// ConversationPreviews avoids projecting every message, attachment and thread
// when listing or counting conversations without a full-text search.
func (s *Service) ConversationPreviews(archived bool) []ConversationPreview {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]ConversationPreview, 0, len(s.rooms))
	for _, r := range s.rooms {
		if r.Archived != archived {
			continue
		}
		room := s.roomHeaderLocked(*r)
		if !slices.Contains(room.Members, s.currentUserID) {
			continue
		}
		visible := !room.IsDirect || room.TaskSession || room.CustomTitle || room.Pinned || room.Archived
		last := -1
		latest := room.CreatedAt
		for i := range r.Messages {
			m := &r.Messages[i]
			if room.UsesUnreadNotifications() && IsAutonomousCoordinationNotice(*m) {
				continue
			}
			if !visible {
				visible = conversationHistory(*m)
			}
			if m.CreatedAt.After(latest) {
				latest = m.CreatedAt
			}
			last = i
		}
		if !visible {
			continue
		}
		if last >= 0 {
			room.Messages = []Message{s.presentMessageLocked(*r, r.Messages[last], "")}
		}
		out = append(out, ConversationPreview{room, latest})
	}
	return out
}

func conversationHistory(m Message) bool {
	return m.Event != nil && m.Event.Key == "task_assigned" || m.Kind != "event" && m.Kind != "system" && m.Event == nil && !strings.HasPrefix(m.Content, "Bootstrap room created for admin and ")
}

func HasConversationHistory(room Room) bool {
	return slices.ContainsFunc(room.Messages, conversationHistory)
}

// MessageBody reads a source event without building unrelated thread previews.
func (s *Service) MessageBody(roomID, id string) (Message, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	room := s.rooms[roomID]
	if room == nil || id == "" {
		return Message{}, false
	}
	for i := len(room.Messages) - 1; i >= 0; i-- {
		if room.Messages[i].ID == id {
			return s.presentMessageBodyLocked(room.Messages[i], ""), true
		}
	}
	return Message{}, false
}

// ActivityCandidates limits startup recovery to agent activity and legacy
// JSON envelopes. The renderer validates the exact type and pending status.
func (s *Service) ActivityCandidates() []Room {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []Room
	for _, r := range s.rooms {
		room := Room{ID: r.ID}
		for i := range r.Messages {
			m := &r.Messages[i]
			meta, _ := m.Metadata["csgclaw"].(map[string]any)
			if meta["agent_activity"] != nil || strings.HasPrefix(strings.TrimSpace(m.Content), "{") {
				room.Messages = append(room.Messages, cloneMessage(*m))
			}
		}
		if len(room.Messages) > 0 {
			out = append(out, room)
		}
	}
	return out
}
