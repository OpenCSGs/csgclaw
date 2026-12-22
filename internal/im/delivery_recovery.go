package im

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"time"
)

// The receipt is stored in the same commit as the user message. Never infer
// recipients from an old transcript, or replay a possibly side-effecting action.
func (s *Service) deliveryTargetsLocked(room *Room, m Message) []string {
	sender := s.users[m.SenderID]
	if m.RelayTranscript != nil && *m.RelayTranscript || sender.ID == "" || room.CloudAgent != nil || room.UsesUnreadNotifications() || strings.HasPrefix(strings.TrimSpace(m.Content), "/") {
		return nil
	}
	switch sender.Role {
	case "human", "admin", "user":
	default:
		return nil
	}
	var targets []string
	for _, member := range room.Members {
		u := s.users[member]
		if u.ID == "" || u.ID == m.SenderID || u.AgentID == "" || u.LegacyNotifier || u.DeletedAt != nil {
			continue
		}
		if shouldNotifyParticipant(*room, sender, m, canonicalIMParticipantID(member)) {
			targets = append(targets, u.ID)
		}
	}
	return targets
}

// MissingDeliveryReceipts is read only during startup, before the HTTP listener
// accepts work. A receipt is evidence of admission, not success. Never infer
// that a missing receipt means a command is safe to execute again.
func (s *Service) MissingDeliveryReceipts() []DeliverMessageRequest {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []DeliverMessageRequest
	type delivery struct{ source, sender string }
	for _, r := range s.rooms {
		if r.Archived || r.CloudAgent != nil || r.UsesUnreadNotifications() {
			continue
		}
		pending := map[delivery]*Message{}
		var order []delivery
		for i := range r.Messages {
			m := &r.Messages[i]
			if m.Pending {
				continue
			}
			diag, _ := m.Metadata["diagnostics"].(map[string]any)
			if diag["source_id"] == m.ID && diag["room_id"] == r.ID {
				targets, _ := diag["delivery_targets"].([]any)
				for _, item := range targets {
					id, ok := item.(string)
					user := s.users[id]
					if !ok || user.ID == "" || user.DeletedAt != nil || user.AgentID == "" || !containsUserIDInRoom(*r, id) {
						continue
					}
					key := delivery{m.ID, id}
					pending[key] = m
					order = append(order, key)
				}
			}
			if len(pending) > 0 {
				if source := activitySourceID(*m); source != "" {
					delete(pending, delivery{source, m.SenderID})
				}
			}
		}
		for _, key := range order {
			m := pending[key]
			if m == nil {
				continue
			}
			id := fmt.Sprintf("unconfirmed-%x", sha256.Sum256([]byte(r.ID+"\x00"+key.source+"\x00"+key.sender)))
			if messageIndexByID(r.Messages, id) >= 0 {
				continue
			}
			detail := "消息已保存，但重启前未确认执行。请检查已有结果，再决定是否重发。"
			if strings.HasPrefix(strings.ToLower(r.Locale), "en") {
				detail = "Message saved. Execution was not confirmed before restart. Check existing work before resending."
			}
			ts := m.CreatedAt.UTC().Format(time.RFC3339Nano)
			progress := map[string]any{"id": id, "status": "interrupted", "revision": 1, "started_at": ts, "updated_at": ts, "ended_at": ts, "items": []any{}, "error_code": "delivery_unconfirmed", "error": detail}
			meta := map[string]any{"delivery_kind": "activity", "source_message_id": key.source, "turn_progress": progress}
			req := DeliverMessageRequest{RoomID: r.ID, MessageID: id, SenderID: key.sender, Content: detail, Metadata: map[string]any{"csgclaw": meta}}
			if m.RelatesTo != nil && m.RelatesTo.RelType == RelationTypeThread {
				req.ThreadRootID = m.RelatesTo.EventID
			}
			out = append(out, req)
		}
	}
	return out
}
