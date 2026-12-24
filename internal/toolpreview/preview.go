// Package toolpreview projects runtime-specific calls onto the small display
// surface shared by Worker progress and native history.
package toolpreview

import (
	"encoding/json"
	"regexp"
	"strings"

	"csgclaw/internal/agentengine/contract"
)

var credential = regexp.MustCompile(`(?i)bearer\s+|authorization|cookie|password|passwd|secret|token|api[-_ ]?key|private[-_ ]?key|://[^/\s]+@|\b(sk-|ghp_|github_pat_|scn_pat_)|::csgclaw-output::|\.csgclaw/engine-inputs/`)
var privateField = regexp.MustCompile(`(?i)credential|headers?|environment|^env$|reasoning|thought|signature|base64|^_?meta(data)?$|^payload$|^raw$|^data$`)

func text(value string, limit int) string {
	if credential.MatchString(value) {
		return "[redacted]"
	}
	if len(value) > limit {
		return strings.ToValidUTF8(value[:limit-3], "") + "…"
	}
	return strings.ToValidUTF8(value, "")
}

// Arguments may be an object or a JSON-encoded object (DSH). Omit internal
// fields before formatting. Never stringify the whole runtime event.
func arguments(v any, depth int) any {
	if depth > 6 {
		return "…"
	}
	switch x := v.(type) {
	case map[string]any:
		result := make(map[string]any)
		for k, value := range x {
			if credential.MatchString(k) || privateField.MatchString(k) {
				continue
			}
			result[k] = arguments(value, depth+1)
		}
		return result
	case []any:
		out := make([]any, 0, min(16, len(x)))
		for _, value := range x[:min(16, len(x))] {
			out = append(out, arguments(value, depth+1))
		}
		return out
	case string:
		var decoded any
		if depth == 0 && json.Unmarshal([]byte(x), &decoded) == nil {
			switch decoded.(type) {
			case map[string]any, []any:
				return arguments(decoded, depth+1)
			}
		}
		return text(x, 1024)
	case bool, float64, json.Number, int:
		return v
	}
	return nil
}

func inputText(value any) string {
	v := arguments(value, 0)
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// Content blocks may include binary data, internal reasoning or resources.
// Only plain text is suitable for the conversation.
func Content(v any) string {
	switch x := v.(type) {
	case string:
		return text(x, 2048)
	case []any:
		var parts []string
		for _, part := range x {
			if s := Content(part); s != "" {
				parts = append(parts, s)
			}
		}
		return text(strings.Join(parts, "\n"), 2048)
	case map[string]any:
		switch x["type"] {
		case "text", "inputText", "outputText":
			s, _ := x["text"].(string)
			return text(s, 2048)
		case "content", nil:
			return Content(x["content"])
		}
	}
	return ""
}

// Call projects a DSH call before its matching tool/result arrives.
func Call(id, name string, input any) contract.NativeTool {
	name = text(name, 128)
	return contract.NativeTool{ID: id, Kind: "tool_result", Name: name, Title: name, Status: "pending", Input: text(inputText(input), 1024)}
}

func Project(tool contract.ToolActivity) contract.NativeTool {
	p, _ := tool.Payload.(map[string]any)
	t := contract.NativeTool{ID: tool.ID, Kind: tool.Kind, Title: tool.Title, Status: tool.Status}
	if _, ok := p["sessionUpdate"]; ok {
		t.Input = inputText(p["rawInput"])
		t.Output = Content(p["content"])
		if t.Output == "" {
			t.Output = Content(p["rawOutput"])
		}
	} else {
		switch tool.Kind {
		case "exec_command", "commandExecution":
			if t.Title == "" {
				t.Title = "Run shell command"
			}
			t.Input, _ = p["command"].(string)
			t.Output, _ = p["aggregatedOutput"].(string)
			if t.Output == "" {
				t.Output, _ = p["output"].(string)
			}
			if t.Output == "" && p["exitCode"] != nil {
				t.Output = inputText(map[string]any{"exitCode": p["exitCode"]})
			}
		case "mcp_tool_call", "dynamic_tool_call":
			t.Input = inputText(p["arguments"])
			t.Output = Content(p["result"])
			if t.Output == "" {
				t.Output = Content(p["contentItems"])
			}
			if t.Output == "" {
				e, _ := p["error"].(map[string]any)
				t.Output, _ = e["message"].(string)
			}
		case "web_search":
			t.Input, _ = p["query"].(string)
		case "patch_apply":
			changes, _ := p["changes"].([]any)
			for _, change := range changes {
				file, _ := change.(map[string]any)
				if path, ok := file["path"].(string); ok {
					t.Input += path + "\n"
					if len(t.Input) > 1024 {
						break
					}
				}
			}
			t.Input = strings.TrimSpace(t.Input)
		default:
			t.Input, t.Output = tool.InputSummary, tool.OutputSummary
		}
	}
	if len(p) == 0 || p["call_id"] != nil || (tool.Kind == "exec_command" && p["sessionUpdate"] == nil) {
		if t.Input == "" && tool.InputSummary != `{"command":""}` {
			t.Input = tool.InputSummary
		}
		if t.Output == "" && tool.OutputSummary != `{"output":""}` {
			t.Output = tool.OutputSummary
		}
	}
	t.Title = text(t.Title, 128)
	t.Input = text(t.Input, 1024)
	t.Output = text(t.Output, 2048)
	return t
}
