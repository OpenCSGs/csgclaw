package codex

import (
	"context"
	"csgclaw/internal/diagnostics"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"csgclaw/internal/activity"
)

var errContextCompaction = errors.New("Conversation compaction failed. Your history is preserved. Retry or choose a model with a larger context window.")

// Keep a failed compaction distinct from a regular turn overflow so it
// cannot start another recovery attempt.
var errCompactionContextLimit = fmt.Errorf("%w (context limit exceeded)", errContextCompaction)

type contextWindowError struct{}

func (*contextWindowError) Error() string {
	return "The conversation exceeds this model's context window. Split large inputs or check the model capacity."
}
func isContextWindowError(err error) bool {
	var target *contextWindowError
	return errors.As(err, &target)
}
func contextErrorInfo(value any) bool {
	switch v := value.(type) {
	case string:
		if strings.EqualFold(v, "contextWindowExceeded") || v == "context_length_exceeded" {
			return true
		}
		var decoded map[string]any
		return json.Unmarshal([]byte(v), &decoded) == nil && contextErrorInfo(decoded)
	case map[string]any:
		if code, ok := v["code"].(string); ok && code != "" {
			return contextErrorInfo(code)
		}
		if contextErrorInfo(v["codexErrorInfo"]) || contextErrorInfo(v["error"]) {
			return true
		}
		for key, value := range v {
			if strings.EqualFold(key, "contextWindowExceeded") {
				_, object := value.(map[string]any)
				return value == true || object
			}
		}
		// Older runtimes wrap the provider's JSON error in message.
		message, _ := v["message"].(string)
		return strings.HasPrefix(strings.TrimSpace(message), "{") && contextErrorInfo(message)
	}
	return false
}

// Recovery is only safe before assistant output or tool execution. Continue from
// the existing history with empty input, never append the user's request again.
func (m *appServerManager) recoverContext(ctx context.Context, live *liveSession, waiter **appServerTurnWaiter) (PromptResponse, error) {
	if err := ctx.Err(); err != nil {
		return PromptResponse{}, err
	}
	threadID := (*waiter).threadID
	selectedModel, modelOverride := (*waiter).model, (*waiter).modelOverride
	(*waiter).mu.RLock()
	visible := (*waiter).visibleActivity
	textOnlyUserInput := (*waiter).textOnlyUserInput
	streamReasoningSummary := (*waiter).streamReasoningSummary
	(*waiter).mu.RUnlock()
	if visible {
		return PromptResponse{}, &contextWindowError{}
	}
	newWaiter := func() error {
		live.mu.Lock()
		usage, pending := (*waiter).tokenUsage, (*waiter).pendingUsage
		if current, ok := pending[(*waiter).currentTurnID()]; ok {
			usage.Add(current)
			delete(pending, (*waiter).currentTurnID())
		}
		live.mu.Unlock()
		live.removeAppServerTurnWaiter(threadID, *waiter)
		next, err := live.registerAppServerTurnWaiterWithModel(threadID, selectedModel, modelOverride)
		if err != nil {
			return err
		}
		live.mu.Lock()
		next.tokenUsage, next.pendingUsage = usage, pending
		live.mu.Unlock()
		next.mu.Lock()
		next.diagnostic = diagnostics.From(ctx)
		next.textOnlyUserInput = textOnlyUserInput
		next.streamReasoningSummary = streamReasoningSummary
		next.mu.Unlock()
		*waiter = next
		live.setAppServerTurnContext(threadID, next, ctx)
		return nil
	}
	if err := newWaiter(); err != nil {
		return PromptResponse{}, err
	}
	live.mu.Lock()
	if live.compactingThreads == nil {
		live.compactingThreads = make(map[string]bool)
	}
	live.compactingThreads[threadID] = true
	live.mu.Unlock()
	defer func() {
		live.mu.Lock()
		delete(live.compactingThreads, threadID)
		pending := live.contextUsage[threadID].Compacting
		live.mu.Unlock()
		if pending {
			m.publishContextUsage(live.spec.RuntimeID, live, threadID, nil, "item/completed")
		}
	}()
	m.publishContextUsage(live.spec.RuntimeID, live, threadID, nil, "item/started")
	if _, err := live.appClient.request(ctx, "thread/compact/start", map[string]any{"threadId": threadID}); err != nil {
		if ctx.Err() != nil {
			return PromptResponse{}, ctx.Err()
		}
		return PromptResponse{}, errContextCompaction
	}
	if _, err := m.waitAppServerTurn(ctx, live, *waiter); err != nil {
		if ctx.Err() != nil {
			return PromptResponse{}, ctx.Err()
		}
		if errors.Is(err, errCompactionContextLimit) {
			return PromptResponse{}, &contextWindowError{}
		}
		return PromptResponse{}, errContextCompaction
	}
	live.mu.Lock()
	delete(live.compactingThreads, threadID)
	live.mu.Unlock()
	if err := newWaiter(); err != nil {
		return PromptResponse{}, err
	}
	params := appServerTurnStartParamsForContext(ctx, live.spec, threadID, []map[string]any{}, "")
	applyTurnModelParams(params, selectedModel)
	raw, err := live.appClient.request(ctx, "turn/start", params)
	if err != nil {
		return PromptResponse{}, err
	}
	(*waiter).setTurnID(appServerTurnIDFromResult(raw))
	live.telemetry.bind((*waiter).currentTurnID(), (*waiter).diagnostic)
	return m.waitAppServerTurn(ctx, live, *waiter)
}

func contextVisibleEvent(kind activity.RuntimeEventKind) bool {
	return kind == activity.RuntimeEventTextDelta || kind == activity.RuntimeEventReasoningSummary || kind == activity.RuntimeEventToolCallStart || kind == activity.RuntimeEventToolCallUpdate || kind == activity.RuntimeEventFileOutput || kind == activity.RuntimeEventStructuredOutput
}
