package llm

import (
	"context"
	"slices"
	"strings"
)

// Tool images compete for one budget on the outgoing replay only. Never infer
// ownership from an image's position relative to a user message.
func imageHistoryTool(name, namespace any) bool {
	switch namespace {
	case nil, "":
		switch name {
		case "view_image", "mcp__csgclaw__computer_use", "mcp__csgclaw__browser_screenshot":
			return true
		}
	case "mcp__csgclaw":
		return name == "computer_use" || name == "browser_screenshot"
	}
	return false
}

type toolImageHistory struct {
	calls  map[string]bool
	frames []*any
}

func (h *toolImageHistory) call(id string, name, namespace any) {
	if id == "" {
		return
	}
	if !imageHistoryTool(name, namespace) {
		delete(h.calls, id)
		return
	}
	if h.calls == nil {
		h.calls = make(map[string]bool)
	}
	h.calls[id] = true
}

func (h *toolImageHistory) output(id string, content any, kind string) {
	if !h.calls[id] {
		return
	}
	delete(h.calls, id)
	parts, _ := content.([]any)
	for i, raw := range parts {
		part, _ := raw.(map[string]any)
		if part["type"] == kind && toolImageURL(part) != "" {
			h.frames = append(h.frames, &parts[i])
		}
	}
}

func toolImageURL(part map[string]any) string {
	value := part["image_url"]
	if nested, ok := value.(map[string]any); ok {
		value = nested["url"]
	}
	url, _ := value.(string)
	return url
}

func trimDesktopHistory(input []any) imageHistoryStats {
	var history toolImageHistory
	for _, raw := range input {
		item, _ := raw.(map[string]any)
		id, _ := item["call_id"].(string)
		switch item["type"] {
		case "function_call":
			history.call(id, item["name"], item["namespace"])
		case "function_call_output":
			history.output(id, item["output"], "input_image")
		}
	}
	return history.trim("input_text")
}

func trimChatDesktopHistory(messages []any) imageHistoryStats {
	var history toolImageHistory
	for _, raw := range messages {
		msg, _ := raw.(map[string]any)
		switch msg["role"] {
		case "assistant":
			tools, _ := msg["tool_calls"].([]any)
			for _, value := range tools {
				tool, _ := value.(map[string]any)
				id, _ := tool["id"].(string)
				fn, _ := tool["function"].(map[string]any)
				ns := tool["namespace"]
				if ns == nil || ns == "" {
					ns = fn["namespace"]
				}
				history.call(id, fn["name"], ns)
			}
		case "tool":
			id, _ := msg["tool_call_id"].(string)
			history.output(id, msg["content"], "image_url")
		}
	}
	return history.trim("text")
}

type imageHistoryStats struct {
	Before      int `json:"images_before"`
	After       int `json:"images_after"`
	BytesBefore int `json:"image_url_bytes_before"`
	BytesAfter  int `json:"image_url_bytes_after"`
	Duplicates  int `json:"duplicates_removed"`
	Evicted     int `json:"budget_evictions"`
}

func (h *toolImageHistory) trim(textType string) imageHistoryStats {
	const maxImages, batch, budget = 8, 4, 6 << 20
	stats := imageHistoryStats{Before: len(h.frames)}
	// Replay in order. Reopening an evicted image must not change earlier
	// placeholders or shift the batch boundary of the cached prompt prefix.
	type image struct {
		part *any
		url  string
	}
	active := make([]image, 0, maxImages+1)
	for _, frame := range h.frames {
		url := toolImageURL((*frame).(map[string]any))
		stats.BytesBefore += len(url)
		// Only inline URLs identify immutable content. Remove a previous
		// occurrence before charging the newest one against either budget.
		if strings.HasPrefix(url, "data:image/") {
			for i, old := range active {
				if old.url != url {
					continue
				}
				*old.part = map[string]any{"type": textType, "text": "[Duplicate tool image omitted.]"}
				active = slices.Delete(active, i, i+1)
				stats.BytesAfter -= len(url)
				stats.Duplicates++
				break
			}
		}
		active = append(active, image{frame, url})
		stats.BytesAfter += len(url)
		minimum := 0
		if len(active) > maxImages {
			minimum = batch
		}
		// Keep the latest image even when it alone exceeds the byte budget.
		cut := 0
		for cut < len(active)-1 && (cut < minimum || stats.BytesAfter > budget) {
			old := active[cut]
			*old.part = map[string]any{"type": textType, "text": "[Older tool image omitted. Reopen the original if needed.]"}
			stats.BytesAfter -= len(old.url)
			stats.Evicted++
			cut++
		}
		if cut > 0 {
			active = slices.Delete(active, 0, cut)
		}
	}
	stats.After = len(active)
	return stats
}

func recordImageHistory(ctx context.Context, history imageHistoryStats, size int) {
	if exchange, _ := ctx.Value(modelExchangeKey{}).(*modelExchange); exchange != nil {
		exchange.imageHistory, exchange.runtimeBytes = history, size
	}
}

func (s imageHistoryStats) addFields(fields map[string]any, before int, after int64) {
	if s.Before == 0 {
		return
	}
	fields["tool_image_history"] = s
	fields["runtime_request_bytes"] = before
	fields["upstream_request_bytes"] = after
}
