package toolpreview

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"csgclaw/internal/agentengine/contract"
)

func TestAllowlistedPreviews(t *testing.T) {
	for _, tc := range []struct {
		kind          string
		payload       map[string]any
		input, output string
	}{
		{"exec_command", map[string]any{"command": "true", "exitCode": 0, "cwd": "hidden"}, "true", `{"exitCode":0}`},
		{"exec_command", map[string]any{"command": "show --password hidden", "aggregatedOutput": "Bearer hidden"}, "[redacted]", "[redacted]"},
		{"exec_command", map[string]any{"sessionUpdate": "tool_call_update", "rawInput": map[string]any{"command": "pwd", "headers": map[string]any{"x": "hidden"}}, "content": []any{map[string]any{"type": "content", "content": map[string]any{"type": "text", "text": "work"}}}}, `{"command":"pwd"}`, "work"},
		{"dynamic_tool_call", map[string]any{"arguments": map[string]any{"key": "val", "nested": map[string]any{"API_KEY": "hidden"}}, "contentItems": []any{map[string]any{"type": "inputText", "text": "ok"}, map[string]any{"type": "reasoning", "text": "hidden"}}}, `{"key":"val","nested":{}}`, "ok"},
		{"patch_apply", map[string]any{"changes": []any{map[string]any{"path": "file.txt", "diff": "hidden"}}}, "file.txt", ""},
		{"web_search", map[string]any{"query": "weather", "metadata": "hidden"}, "weather", ""},
	} {
		got := Project(contract.ToolActivity{Kind: tc.kind, Payload: tc.payload})
		b, _ := json.Marshal(got)
		if got.Input != tc.input || got.Output != tc.output || strings.Contains(string(b), "hidden") {
			t.Errorf("bad %s projection", tc.kind)
		}
	}
	s := strings.Repeat("中文", 1500)
	got := Project(contract.ToolActivity{Kind: "exec_command", Payload: map[string]any{"command": s, "aggregatedOutput": s}})
	if len(got.Input) > 1024 || len(got.Output) > 2048 || !utf8.ValidString(got.Input+got.Output) || !strings.HasSuffix(got.Output, "…") {
		t.Fatal("preview size or encoding")
	}
}
