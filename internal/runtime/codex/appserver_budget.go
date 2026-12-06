package codex

import (
	"context"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"sync"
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

// appServerItemBudgetClass splits item types into "counts against the budget"
// and "known and ignored". Anything unrecognized is counted *and* reported:
// failing open is deliberate, because a silent zero is exactly how a runaway
// turn escaped the budget before (snake_case matcher, camelCase wire format).
func appServerItemBudgetClass(itemType string) (count bool, known bool) {
	switch strings.TrimSpace(itemType) {
	case "":
		return false, true
	case "commandExecution", "mcpToolCall", "dynamicToolCall", "webSearch", "fileChange",
		"command_execution", "mcp_tool_call", "dynamic_tool_call", "web_search", "file_change":
		return true, true
	case "reasoning", "agentMessage", "userMessage", "todoList", "contextCompaction", "error", "plan",
		"agent_message", "user_message", "todo_list", "context_compaction":
		return false, true
	default:
		return true, false
	}
}

func appServerItemIsToolCall(itemType string) bool {
	count, _ := appServerItemBudgetClass(itemType)
	return count
}

var (
	unknownItemWarnMu sync.Mutex
	unknownItemWarned = map[string]struct{}{}
)

// warnUnknownAppServerItem makes item-type drift visible instead of letting it
// disable the budget quietly. One line per runtime and type is enough to
// diagnose; repeating it every call would bury the signal.
func warnUnknownAppServerItem(runtimeID, itemType string) {
	key := runtimeID + "\x00" + itemType
	unknownItemWarnMu.Lock()
	if _, seen := unknownItemWarned[key]; seen {
		unknownItemWarnMu.Unlock()
		return
	}
	unknownItemWarned[key] = struct{}{}
	unknownItemWarnMu.Unlock()
	slog.Warn("unrecognized app-server item type counted against the tool budget",
		"runtime_id", runtimeID,
		"item_type", itemType,
	)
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
