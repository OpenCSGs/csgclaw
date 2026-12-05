package codex

import (
	"context"
	"os"
	"strconv"
	"strings"
)

// A single runaway turn burned 21M input tokens and 169 tool calls without
// producing a result: nothing counted the calls, so nothing could stop them.
// The budget below is a hard stop per turn, not a hint.
const (
	toolCallBudgetEnv     = "CSGCLAW_MAX_TOOL_CALLS_PER_TURN"
	defaultToolCallBudget = 80
)

func toolCallBudget() int {
	raw := strings.TrimSpace(os.Getenv(toolCallBudgetEnv))
	if raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			return n
		}
	}
	return defaultToolCallBudget
}

// appServerItemIsToolCall lists item types that represent real work against the
// repository or the network. Reasoning and message items do not count.
//
// The app-server wire format uses camelCase ("commandExecution"); the
// snake_case spellings are kept because older builds emitted those. Getting
// this wrong is silent: the counter stays at zero and a runaway turn never
// trips the budget, which is exactly what a live run on 2026-12-06 showed.
func appServerItemIsToolCall(itemType string) bool {
	switch strings.TrimSpace(itemType) {
	case "commandExecution", "mcpToolCall", "dynamicToolCall", "webSearch", "fileChange":
		return true
	case "command_execution", "mcp_tool_call", "dynamic_tool_call", "web_search", "file_change":
		return true
	default:
		return false
	}
}

// noteToolCall counts tool items started in one turn and reports the first time
// the count reaches the budget, so the caller interrupts exactly once.
func (l *liveSession) noteToolCall(turnID string) (int, bool) {
	if l == nil || strings.TrimSpace(turnID) == "" {
		return 0, false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.toolCallsByTurn == nil {
		l.toolCallsByTurn = make(map[string]int)
	}
	l.toolCallsByTurn[turnID]++
	count := l.toolCallsByTurn[turnID]
	return count, count == toolCallBudget()
}

func (l *liveSession) clearToolCalls(turnID string) {
	if l == nil || strings.TrimSpace(turnID) == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.toolCallsByTurn, turnID)
}

// enforceToolCallBudget stops the turn and leaves a trace both in the log and in
// the session event stream. The interrupt is asynchronous because this runs on
// the app-server reader goroutine that must stay free to deliver the reply.
func (m *appServerManager) enforceToolCallBudget(live *liveSession, threadID, turnID string, count int) {
	if live == nil || live.appClient == nil || strings.TrimSpace(turnID) == "" {
		return
	}
	limit := toolCallBudget()
	live.appClient.logInfo("tool call budget exceeded; interrupting turn",
		"runtime_id", live.spec.RuntimeID,
		"thread_id", threadID,
		"turn_id", turnID,
		"tool_calls", count,
		"limit", limit,
	)
	m.publishAppServerEvent(SessionEvent{
		RuntimeID:   live.spec.RuntimeID,
		SessionID:   threadID,
		TurnID:      turnID,
		Kind:        SessionEventToolCallUpdate,
		ToolCallID:  "tool-call-budget",
		ToolKind:    "budget",
		ToolStatus:  "exceeded",
		Payload:     map[string]any{"tool_calls": count, "limit": limit},
	})
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), appServerTurnInterruptTimeout)
		defer cancel()
		if _, err := live.appClient.request(ctx, "turn/interrupt", map[string]any{
			"threadId": threadID,
			"turnId":   turnID,
		}); err != nil {
			live.appClient.logInfo("tool call budget interrupt failed",
				"runtime_id", live.spec.RuntimeID,
				"thread_id", threadID,
				"turn_id", turnID,
				"error", err,
			)
		}
	}()
}
