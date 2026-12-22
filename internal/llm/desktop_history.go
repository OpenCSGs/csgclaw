package llm

// Trim only our own desktop observations in the outgoing replay. Keep text,
// revision metadata, user attachments and the stored conversation intact.
// Retire frames in groups so the prompt prefix stays cacheable between groups.
func trimDesktopHistory(input []any) {
	const recent, batch = 4, 8
	var frames [][]any
	var calls map[string]bool
	for _, raw := range input {
		item, _ := raw.(map[string]any)
		id, _ := item["call_id"].(string)
		if id == "" {
			continue
		}
		switch item["type"] {
		case "function_call":
			if item["name"] == "mcp__csgclaw__computer_use" || (item["namespace"] == "mcp__csgclaw" && item["name"] == "computer_use") {
				if calls == nil {
					calls = make(map[string]bool)
				}
				calls[id] = true
			}
		case "function_call_output":
			if !calls[id] {
				continue
			}
			delete(calls, id)
			output, _ := item["output"].([]any)
			for i, raw := range output {
				part, _ := raw.(map[string]any)
				if part["type"] == "input_image" {
					frames = append(frames, output[i:i+1])
				}
			}
		}
	}
	if len(frames) < recent+batch {
		return
	}
	for _, frame := range frames[:(len(frames)-recent)/batch*batch] {
		frame[0] = map[string]any{"type": "input_text", "text": "[Older desktop screenshot omitted. Use the latest frame for input.]"}
	}
}
