package codex

import "testing"

func TestDecodeNativeHistoryProjectsHistoryFieldsOnly(t *testing.T) {
	raw := []byte(`{"thread":{"id":"thread-1","turns":[{"id":"turn-1","items":[
		{"type":"userMessage","content":[{"type":"text","text":"hello"},{"type":"text","text":"Attached file probe is temporarily available for this turn at /home/.csgclaw/engine-inputs/probe"}]},
		{"type":"reasoning","content":["internal chain"]},
		{"type":"agentMessage","phase":"commentary","text":"working"},
		{"type":"mcpToolCall","id":"call","tool":"lookup","status":"completed","arguments":{"token":"hidden"}},
		{"type":"agentMessage","phase":"final_answer","text":"world"}
	]}]}}`)
	got, err := decodeNativeHistory(raw, "thread-1")
	if err != nil || len(got.Turns) != 1 || got.Turns[0].Input != "hello" || got.Turns[0].Output != "world" || len(got.Turns[0].Tools) != 1 {
		t.Fatalf("history = %#v, %v", got, err)
	}
	if _, err := decodeNativeHistory(raw, "thread-2"); err == nil {
		t.Fatal("accepted history from a different native thread")
	}
}
