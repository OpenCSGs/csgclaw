package api

import (
	"maps"
	"net/http"
	"slices"
	"sync"

	"csgclaw/internal/im"
)

// A response gets one lazy auth snapshot. Never cache it across SSE events.
type relayViewer func() string

func relayViewerFor(r *http.Request) relayViewer {
	return sync.OnceValue(func() string {
		status, err := appAuthStatus(r)
		if err != nil || !status.Authenticated {
			return ""
		}
		return status.UserUUID
	})
}

// Keep device-only Relay sources distinct from account-backed messages.
// Only change response copies: IM snapshots and event subscribers may share data.
func (v relayViewer) message(m im.Message) im.Message {
	if _, hasDevice := m.Metadata["relay_device"]; hasDevice {
		if raw, hasAccount := m.Metadata["relay_account"]; hasAccount {
			if account, ok := raw.(string); !ok || account == "" || account != v() {
				m.Metadata = maps.Clone(m.Metadata)
				delete(m.Metadata, "relay_device")
			}
		}
	}
	if m.Thread != nil && m.Thread.LatestReply != nil {
		summary := *m.Thread
		summary.LatestReply = v.messagePtr(summary.LatestReply)
		m.Thread = &summary
	}
	return m
}

func (v relayViewer) messagePtr(m *im.Message) *im.Message {
	if m == nil {
		return nil
	}
	out := v.message(*m)
	return &out
}

func (v relayViewer) messages(messages []im.Message) []im.Message {
	var out []im.Message
	for i, m := range messages {
		if m.Metadata["relay_device"] == nil && (m.Thread == nil || m.Thread.LatestReply == nil) {
			continue
		}
		if out == nil {
			out = slices.Clone(messages)
		}
		out[i] = v.message(m)
	}
	if out == nil {
		return messages
	}
	return out
}

func (v relayViewer) thread(t im.ThreadView) im.ThreadView {
	t.Root = v.message(t.Root)
	t.Context = v.messages(t.Context)
	t.Replies = v.messages(t.Replies)
	t.Summary.LatestReply = v.messagePtr(t.Summary.LatestReply)
	return t
}

func (v relayViewer) room(room im.Room) im.Room {
	room.Messages = v.messages(room.Messages)
	room.SidebarMessages = v.messages(room.SidebarMessages)
	room.Threads = slices.Clone(room.Threads)
	for i := range room.Threads {
		room.Threads[i].Context = v.messages(room.Threads[i].Context)
	}
	return room
}

func (v relayViewer) rooms(rooms []im.Room) []im.Room {
	out := slices.Clone(rooms)
	for i := range out {
		out[i] = v.room(out[i])
	}
	return out
}

func (v relayViewer) event(e imEventResponse) imEventResponse {
	e.Message = v.messagePtr(e.Message)
	if e.Thread != nil {
		t := v.thread(*e.Thread)
		e.Thread = &t
	}
	if e.Room != nil {
		room := v.room(*e.Room)
		e.Room = &room
	}
	return e
}
