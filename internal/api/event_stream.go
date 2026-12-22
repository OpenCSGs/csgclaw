package api

import (
	"strings"
	"unicode/utf8"

	"csgclaw/internal/im"
)

// The browser opts in per connection. Deltas only compress growing answer text;
// metadata and all terminal events are independent, authoritative snapshots.
type streamMessageKey struct{ room, message string }
type textFrame struct {
	text  string
	seq   uint64
	depth int
}
type streamEncoder struct {
	frames map[streamMessageKey]textFrame
	seq    uint64
}

func (s *streamEncoder) encode(evt im.Event) imEventResponse {
	v := presentEvent(evt)
	if s == nil || evt.Type != im.EventTypeMessageCreated || evt.Message == nil || evt.RoomID == "" || evt.Message.ID == "" {
		return v
	}
	m := evt.Message
	key := streamMessageKey{evt.RoomID, m.ID}
	last := s.frames[key]
	delete(s.frames, key)
	meta, _ := m.Metadata["csgclaw"].(map[string]any)
	progress, _ := meta["turn_progress"].(map[string]any)
	if progress["status"] != "running" || len(m.Content) < 256 || len(m.Content) > 512<<10 || !utf8.ValidString(m.Content) {
		return v
	}
	if len(s.frames) >= 16 {
		return v
	}
	if s.frames == nil {
		s.frames = make(map[streamMessageKey]textFrame)
	}
	s.seq++
	v.TextSequence = s.seq
	frame := textFrame{text: m.Content, seq: s.seq}
	if evt.MessageOperation == im.MessageUpdate && last.seq != 0 && last.depth < 24 && strings.HasPrefix(m.Content, last.text) {
		v.TextBase = last.seq
		partial := *m
		partial.Content = m.Content[len(last.text):]
		v.Message = &partial
		frame.depth = last.depth + 1
	}
	s.frames[key] = frame
	return v
}
