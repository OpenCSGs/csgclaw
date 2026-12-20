package api

import (
	"strings"
	"testing"

	"csgclaw/internal/im"
)

func TestStreamFramesAreScopedAndTerminalSnapshotsIndependent(t *testing.T) {
	enc := &streamEncoder{}
	text := strings.Repeat("界", 128)
	progress := map[string]any{"status": "running"}
	event := im.Event{RoomID: "one", Type: im.EventTypeMessageCreated, MessageOperation: im.MessageUpdate, Message: &im.Message{ID: "same", Content: text, Metadata: map[string]any{"csgclaw": map[string]any{"turn_progress": progress}}}}
	first := enc.encode(event)
	event.Message.Content += "🤖"
	second := enc.encode(event)
	if first.TextSequence == 0 || first.TextBase != 0 || second.TextBase != first.TextSequence || second.Message.Content != "🤖" || event.Message.Content != text+"🤖" {
		t.Fatal("bad delta")
	}
	event.RoomID = "two"
	if enc.encode(event).TextBase != 0 {
		t.Fatal("cross room base")
	}
	event.Message.Content = "other" + text
	if enc.encode(event).TextBase != 0 {
		t.Fatal("rewritten text sent as delta")
	}
	progress["status"] = "failed"
	event.Message.Content += "!"
	final := enc.encode(event)
	if final.TextBase != 0 || final.TextSequence != 0 || final.Message.Content != event.Message.Content {
		t.Fatal("failure needs a full snapshot")
	}
	if legacy := (*streamEncoder)(nil).encode(event); legacy.Message != event.Message || legacy.TextSequence != 0 {
		t.Fatal("legacy client changed")
	}
}
