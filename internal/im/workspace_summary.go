package im

import (
	"encoding/json"
	"strings"
)

// Project navigation rows before cloning. Tool output, thread contexts and attachments
// are available through the message and thread APIs when a reader opens the room.
func (s *Service) workspaceRoomLocked(room Room) Room {
	out := s.roomHeaderLocked(room)
	out.Messages = []Message{}
	threads := indexThreads(room, room.UsesUnreadNotifications())
	var last, lastPublic *Message
	for i := range room.Messages {
		m := &room.Messages[i]
		if m.Pending || isThreadReply(*m) {
			continue
		}
		last = m
		if !room.UsesUnreadNotifications() || !IsAutonomousCoordinationNotice(*m) {
			lastPublic = m
		}
		thread, isRoot := threads[m.ID]
		if !isRoot && !isPendingWorkspaceQuestion(*m) {
			continue
		}
		preview := workspaceMessagePreview(*m)
		if isRoot {
			summary := thread.summary(s, thread.replies, true)
			preview.Thread = &summary
		}
		out.SidebarMessages = append(out.SidebarMessages, preview)
	}
	if lastPublic != nil && lastPublic != last {
		out.Messages = append(out.Messages, workspaceMessagePreview(*lastPublic))
	}
	if last != nil {
		out.Messages = append(out.Messages, workspaceMessagePreview(*last))
	}
	return out
}

func workspaceMessagePreview(m Message) Message {
	return navigationPreview(m, excerpt(m.Content, 200))
}

func navigationPreview(m Message, content string) Message {
	preview := Message{ID: m.ID, SenderID: m.SenderID, CreatedAt: m.CreatedAt, Kind: m.Kind,
		Content: content, Event: cloneEventPayload(m.Event), ClientMessageID: m.ClientMessageID}
	if isPendingWorkspaceQuestion(m) {
		preview.Metadata = map[string]any{"csgclaw": map[string]any{"agent_activity": map[string]any{
			"type": "com.opencsg.csgclaw.agent.activity", "content": map[string]any{
				"msgtype": "com.opencsg.csgclaw.agent.question", "question": map[string]any{"status": "pending"},
			},
		}}}
	} else if IsAutonomousCoordinationNotice(m) {
		preview.Metadata = map[string]any{"csgclaw": map[string]any{"delivery_kind": "autonomous_task_update"}}
	}
	return preview
}

func isPendingWorkspaceQuestion(m Message) bool {
	meta, _ := m.Metadata["csgclaw"].(map[string]any)
	activity, _ := meta["agent_activity"].(map[string]any)
	if activity == nil && meta["agent_activity"] != nil {
		// Freshly emitted activities may still be typed Go values until the next reload.
		if raw, err := json.Marshal(meta["agent_activity"]); err == nil {
			_ = json.Unmarshal(raw, &activity)
		}
	}
	if activity == nil && strings.HasPrefix(strings.TrimSpace(m.Content), "{") && strings.Contains(m.Content, "com.opencsg.csgclaw.agent.question") {
		_ = json.Unmarshal([]byte(m.Content), &activity)
	}
	content, _ := activity["content"].(map[string]any)
	question, _ := content["question"].(map[string]any)
	return content["msgtype"] == "com.opencsg.csgclaw.agent.question" && question["status"] == "pending"
}
