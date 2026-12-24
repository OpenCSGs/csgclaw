package codex

import (
	"encoding/json"
	"strings"
	"testing"
)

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

func TestNativeToolDisplay(t *testing.T) {
	raw := []byte(`{"thread":{"id":"t","turns":[{"id":"turn","items":[
 {"type":"commandExecution","id":"c1","status":"completed","command":"printf hello","aggregatedOutput":"hello","cwd":"hidden"},
 {"type":"mcpToolCall","id":"m1","status":"completed","tool":"lookup","arguments":{"q":"weather","token":"hidden"},"result":{"content":[{"type":"text","text":"sunny"},{"type":"image","data":"hidden"}],"metadata":"hidden"}}
 ]}]}}`)
	got, err := decodeNativeHistory(raw, "t")
	if err != nil || len(got.Turns) != 1 || len(got.Turns[0].Tools) != 2 {
		t.Fatal("missing tools", err)
	}
	b, _ := json.Marshal(got.Turns[0].Tools)
	for _, want := range []string{"printf hello", "Run shell command", "commandExecution", "weather", "sunny", "lookup"} {
		if !strings.Contains(string(b), want) || strings.Contains(string(b), "hidden") {
			t.Fatalf("missing %q or leaked private field", want)
		}
	}
}
