package im

import (
	"encoding/json"
	"slices"
	"strings"
)

// Project navigation rows before cloning. Tool output, thread contexts and attachments
// are available through the message and thread APIs when a reader opens the room.
func (s *Service) workspaceRoomLocked(room Room) Room {
	header := room
	header.Messages, header.Threads = nil, nil
	out := s.presentRoomLocked(header, "")
	states := make(map[string]ThreadState, len(room.Threads))
	for _, state := range room.Threads {
		states[state.RootMessageID] = state
	}
	// Group only reply references once. Heavy reply payloads and thread context stay in the store.
	replies := make(map[string][]Message, len(states))
	if len(states) > 0 {
		for i := range room.Messages {
			m := &room.Messages[i]
			if m.Pending {
				continue
			}
			root := threadRootID(*m)
			if _, ok := states[root]; !ok || (room.UsesUnreadNotifications() && (!publicAutonomousMessage(*m) || IsAutonomousCoordinationNotice(*m))) {
				continue
			}
			replies[root] = append(replies[root], *m)
		}
	}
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
		state, isRoot := states[m.ID]
		if !isRoot && !isPendingWorkspaceQuestion(*m) {
			continue
		}
		preview := workspaceMessagePreview(*m)
		if isRoot {
			items := replies[m.ID]
			slices.SortFunc(items, func(a, b Message) int { return a.CreatedAt.Compare(b.CreatedAt) })
			var latest *Message
			if len(items) > 0 {
				msg := workspaceMessagePreview(items[len(items)-1])
				latest = &msg
			}
			// Participant lookup only needs the root sender and this thread's replies.
			summary := s.summarizeThreadLocked(Room{Messages: room.Messages[i : i+1]}, state, items, latest)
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
	preview := Message{ID: m.ID, SenderID: m.SenderID, CreatedAt: m.CreatedAt, Kind: m.Kind,
		Content: excerpt(m.Content, 200), Event: cloneEventPayload(m.Event), ClientMessageID: m.ClientMessageID}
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
