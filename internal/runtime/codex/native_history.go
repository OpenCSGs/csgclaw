package codex

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"csgclaw/internal/agentengine/contract"
	"csgclaw/internal/toolpreview"
)

// Archive only displaced bindings. The shared owner index independently
// enforces the Agent boundary when the thread is restored.
func (meta *sessionMetadata) archiveThread(key, id string) {
	logical := contract.LogicalRuntimeSessionKey(key)
	if logical == "" || id == "" {
		return
	}
	if meta.HistoricalThreads == nil {
		meta.HistoricalThreads = make(map[string]string)
	}
	meta.HistoricalThreads[id] = logical
}

func (r *Runtime) ReadNativeHistory(ctx context.Context, runtimeID string, key contract.ConversationKey, bound string) (contract.NativeHistory, error) {
	manager, ok := r.SessionManager().(*appServerManager)
	if !ok {
		return contract.NativeHistory{}, errors.New("Codex native history unavailable")
	}
	live, err := manager.ensureLiveSession(ctx, SessionHandle{RuntimeID: runtimeID})
	if err != nil {
		return contract.NativeHistory{}, err
	}
	ctx, end, err := live.beginCall(ctx)
	if err != nil {
		return contract.NativeHistory{}, err
	}
	defer end()
	if bound == "" {
		live.mu.Lock()
		bound = live.conversationSessions[string(key)]
		live.mu.Unlock()
	}
	if bound == "" {
		return contract.NativeHistory{}, nil
	}
	if live.shared != nil {
		live.mu.Lock()
		logical := contract.LogicalRuntimeSessionKey(string(key))
		owned := logical != "" && live.session.historicalThreads[bound] == logical
		for k, thread := range live.conversationSessions {
			if thread == bound {
				owned = logical != "" && contract.LogicalRuntimeSessionKey(k) == logical
				break
			}
		}
		live.mu.Unlock()
		if !owned {
			return contract.NativeHistory{}, errors.New("Codex history belongs to another conversation")
		}
		if err := live.shared.restore(ctx, live, bound); err != nil {
			return contract.NativeHistory{}, err
		}
	}
	raw, err := live.appClient.request(ctx, "thread/read", map[string]any{"threadId": bound, "includeTurns": true})
	if err != nil {
		return contract.NativeHistory{}, err
	}
	return decodeNativeHistory(raw, bound)
}

func decodeNativeHistory(raw json.RawMessage, wanted string) (contract.NativeHistory, error) {
	var result struct {
		Thread struct {
			ID    string
			Turns []struct {
				ID    string
				Items []json.RawMessage
			}
		}
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return contract.NativeHistory{}, err
	}
	if result.Thread.ID != wanted {
		return contract.NativeHistory{}, errors.New("Codex returned a different thread")
	}
	history := contract.NativeHistory{Session: wanted}
	for _, turn := range result.Thread.Turns {
		item := contract.NativeTurn{ID: turn.ID}
		if item.ID == "" {
			continue
		}
		var prompts, replies []string
		for _, rawItem := range turn.Items {
			var native struct {
				ID, Type, Text, Phase, Tool, Status string
				Content                             json.RawMessage
			}
			if err := json.Unmarshal(rawItem, &native); err != nil {
				return contract.NativeHistory{}, err
			}
			switch native.Type {
			case "userMessage":
				var content []struct {
					Type string
					Text string
				}
				if err := json.Unmarshal(native.Content, &content); err != nil {
					continue
				}
				for _, block := range content {
					if block.Type == "text" && !isManagedAttachmentNote(block.Text) {
						prompts = append(prompts, block.Text)
					}
				}
			case "agentMessage":
				if native.Phase != "commentary" {
					replies = append(replies, native.Text)
				}
			case "mcpToolCall", "commandExecution", "fileChange", "webSearch", "dynamicToolCall":
				var payload map[string]any
				if err := json.Unmarshal(rawItem, &payload); err != nil {
					return contract.NativeHistory{}, err
				}
				if native.Type == "commandExecution" {
					if output, ok := payload["aggregatedOutput"].(string); ok && strings.Contains(output, structuredOutputPrefix) {
						payload["aggregatedOutput"], _, _ = decodeStructuredCommandOutput(output)
					}
				}
				event, ok := nativeToolEvent(payload, true)
				if !ok {
					continue
				}
				tool := toolpreview.Project(*toolActivity(event))
				// Preserve the native kind for existing history consumers.
				tool.Kind, tool.Name = native.Type, native.Tool
				if native.Status != "" {
					tool.Status = native.Status
				}
				item.Tools = append(item.Tools, tool)
			}
		}
		item.Input, item.Output = strings.Join(prompts, "\n"), strings.Join(replies, "\n")
		history.Turns = append(history.Turns, item)
	}
	return history, nil
}

func isManagedAttachmentNote(text string) bool {
	return strings.HasPrefix(text, "Attached file ") && strings.Contains(text, "temporarily available for this turn at ") && strings.Contains(text, ".csgclaw/engine-inputs/")
}
