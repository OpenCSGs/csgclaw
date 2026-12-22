package im

import (
	"fmt"
	"slices"
	"strings"
)

const MaxMessagePageSize = 200

type MessagePageOptions struct {
	Before               string
	Limit                int
	RefreshIDs           []string
	ThreadRootID         string
	IncludeThreadReplies bool
	IncludeSources       bool
	PublicAutonomousOnly bool
}

type MessagePage struct {
	Messages      []Message `json:"messages"`
	Refreshed     []Message `json:"refreshed,omitempty"`
	Sources       []Message `json:"sources,omitempty"`
	HasMore       bool      `json:"has_more"`
	CursorMissing bool      `json:"cursor_missing,omitempty"`
}

// ListMessagePage reads in transcript order. With no cursor it returns the
// newest page. Before is an exclusive message ID. RefreshIDs selects extra
// snapshots without affecting the page boundary.
func (s *Service) ListMessagePage(roomID string, opts MessagePageOptions) (MessagePage, error) {
	if opts.Limit < 1 || opts.Limit > MaxMessagePageSize || len(opts.RefreshIDs) > MaxMessagePageSize {
		return MessagePage{}, fmt.Errorf("invalid message page options")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	room, ok := s.rooms[strings.TrimSpace(roomID)]
	if !ok {
		return MessagePage{}, ErrRoomNotFound
	}
	page := MessagePage{Messages: make([]Message, 0, opts.Limit)}
	publicOnly := opts.PublicAutonomousOnly && room.UsesUnreadNotifications()
	inScope := func(message Message) bool {
		if message.Pending {
			return false
		}
		if publicOnly && IsAgentActivityMessage(message) {
			return false
		}
		if opts.ThreadRootID != "" {
			return message.ID == opts.ThreadRootID || (isThreadReply(message) && message.RelatesTo.EventID == opts.ThreadRootID)
		}
		return opts.IncludeThreadReplies || !isThreadReply(message)
	}
	readExtra := func(wanted map[string]struct{}) []Message {
		var extra []Message
		for i := len(room.Messages) - 1; i >= 0 && len(wanted) > 0; i-- {
			message := room.Messages[i]
			if _, ok := wanted[message.ID]; ok {
				delete(wanted, message.ID)
				if inScope(message) {
					extra = append(extra, message)
				}
			}
		}
		return extra
	}
	end := len(room.Messages)
	if opts.Before != "" {
		end--
		for end >= 0 && room.Messages[end].ID != opts.Before {
			end--
		}
		if end < 0 || !inScope(room.Messages[end]) {
			page.CursorMissing = true
			return page, nil
		}
	}
	for i := end - 1; i >= 0; i-- {
		message := room.Messages[i]
		if !inScope(message) {
			continue
		}
		if len(page.Messages) == opts.Limit {
			page.HasMore = true
			break
		}
		page.Messages = append(page.Messages, message)
	}
	slices.Reverse(page.Messages)
	if len(opts.RefreshIDs) > 0 {
		wanted := make(map[string]struct{}, len(opts.RefreshIDs))
		for _, id := range opts.RefreshIDs {
			wanted[id] = struct{}{}
		}
		for _, message := range page.Messages {
			delete(wanted, message.ID)
		}
		page.Refreshed = readExtra(wanted)
	}
	s.presentPageLocked(*room, publicOnly, page.Messages, page.Refreshed)
	if opts.IncludeSources {
		wanted := make(map[string]struct{})
		for _, messages := range [][]Message{page.Messages, page.Refreshed} {
			for _, message := range messages {
				if id := activitySourceID(message); id != "" {
					wanted[id] = struct{}{}
				}
			}
		}
		for _, messages := range [][]Message{page.Messages, page.Refreshed} {
			for _, message := range messages {
				delete(wanted, message.ID)
			}
		}
		page.Sources = readExtra(wanted)
		s.presentPageLocked(*room, publicOnly, page.Sources)
	}
	return page, nil
}

// Select the page before indexing. A page without roots needs no reply scan,
// even when the rest of the transcript contains thousands of threads.
func (s *Service) presentPageLocked(room Room, publicOnly bool, batches ...[]Message) {
	var threads roomThreads
	if !publicOnly && len(room.Threads) > 0 {
		threads = make(roomThreads)
		for _, batch := range batches {
			for i := range batch {
				if !isThreadReply(batch[i]) {
					threads[batch[i].ID] = nil
				}
			}
		}
		needed := false
		for i := range room.Threads {
			state := &room.Threads[i]
			id := strings.TrimSpace(state.RootMessageID)
			if t, ok := threads[id]; ok && t == nil && id != "" {
				threads[id] = &roomThread{state: state}
				needed = true
			}
		}
		if needed {
			threads.collect(room.Messages, false)
		}
	}
	for _, batch := range batches {
		for i := range batch {
			m := s.presentIndexedMessageLocked(room, batch[i], "", threads)
			if publicOnly {
				m = PublicMessageView(m)
			}
			batch[i] = m
		}
	}
}

// Activity records have used both the CSGClaw and Codex metadata namespaces.
// Match the source resolution used by collaboration turn grouping.
func activitySourceID(message Message) string {
	firstID := func(values ...any) string {
		for _, candidate := range values {
			if value, _ := candidate.(string); strings.TrimSpace(value) != "" {
				return strings.TrimSpace(value)
			}
		}
		return ""
	}
	csgclaw, _ := message.Metadata["csgclaw"].(map[string]any)
	codex, _ := message.Metadata["codex"].(map[string]any)
	if source := firstID(csgclaw["source_message_id"], csgclaw["request_id"], codex["source_message_id"], codex["request_id"], codex["requestId"]); source != "" {
		return source
	}
	diagnostics, _ := message.Metadata["diagnostics"].(map[string]any)
	progress, _ := csgclaw["turn_progress"].(map[string]any)
	if firstID(progress["id"], csgclaw["turn_id"], codex["turn_id"], diagnostics["turn_id"]) != "" {
		return firstID(diagnostics["source_id"])
	}
	return ""
}
