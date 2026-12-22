package llm

// Trim only our own desktop observations in the outgoing replay. Keep text,
// revision metadata, user attachments and the stored conversation intact.
// Retire frames in groups so the prompt prefix stays cacheable between groups.
func trimDesktopHistory(input []any) {
	var frames []*any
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
					frames = append(frames, &output[i])
				}
			}
		}
	}
	trimDesktopFrames(frames, "input_text")
}

// Chat Completions identifies tool outputs by tool_call_id. Never trim
// images in user messages, even when adjacent to a desktop tool result.
func trimChatDesktopHistory(messages []any) {
	calls := make(map[string]bool)
	var frames []*any
	for _, raw := range messages {
		msg, _ := raw.(map[string]any)
		switch msg["role"] {
		case "assistant":
			tools, _ := msg["tool_calls"].([]any)
			for _, value := range tools {
				tool, _ := value.(map[string]any)
				id, _ := tool["id"].(string)
				fn, _ := tool["function"].(map[string]any)
				if id != "" {
					calls[id] = fn["name"] == "mcp__csgclaw__computer_use"
				}
			}
		case "tool":
			id, _ := msg["tool_call_id"].(string)
			if !calls[id] {
				continue
			}
			delete(calls, id)
			parts, _ := msg["content"].([]any)
			for i, val := range parts {
				part, _ := val.(map[string]any)
				if part["type"] == "image_url" {
					frames = append(frames, &parts[i])
				}
			}
		}
	}
	trimDesktopFrames(frames, "text")
}

func trimDesktopFrames(frames []*any, textType string) {
	const recent, batch = 4, 8
	// Keep at least the latest observation even for a very large native frame.
	// Evict in groups when possible to avoid rewriting history on every turn.
	const budget = 6 << 20
	if len(frames) < 2 {
		return
	}
	cut := max(0, (len(frames)-recent)/batch*batch)
	bytes := 0
	for i := len(frames) - 1; i >= cut; i-- {
		part := (*frames[i]).(map[string]any)
		url, _ := part["image_url"].(string)
		if image, ok := part["image_url"].(map[string]any); ok {
			url, _ = image["url"].(string)
		}
		bytes += len(url)
		if bytes > budget {
			// Evict pairs, retaining two recent images when they fit.
			cut = min(i+1, len(frames)-1)
			if cut%2 == 1 && len(frames)-cut > 2 {
				cut++
			}
			break
		}
	}
	for _, frame := range frames[:cut] {
		*frame = map[string]any{"type": textType, "text": "[Older desktop screenshot omitted. Use the latest frame for input.]"}
	}
}
