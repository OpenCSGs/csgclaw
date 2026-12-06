package codex

import "testing"

// One observed turn ran 169 tool calls without producing a result. The counter
// must report the crossing exactly once per turn and reset when the turn ends.
func TestNoteToolCallReportsBudgetOncePerTurn(t *testing.T) {
	t.Setenv(toolCallBudgetEnv, "3")
	live := &liveSession{}
	const turn = "turn-1"

	for i := 1; i <= 4; i++ {
		count, over := live.noteToolCall(turn)
		if count != i {
			t.Fatalf("call %d: count = %d, want %d", i, count, i)
		}
		if want := i == 3; over != want {
			t.Fatalf("call %d: over budget = %v, want %v", i, over, want)
		}
	}

	live.clearToolCalls(turn)
	if count, over := live.noteToolCall(turn); count != 1 || over {
		t.Fatalf("after clear: count = %d, over = %v; want 1, false", count, over)
	}
}

func TestToolCallBudgetIgnoresInvalidOverride(t *testing.T) {
	t.Setenv(toolCallBudgetEnv, "0")
	if got := toolCallBudget(); got != defaultToolCallBudget {
		t.Fatalf("budget = %d, want default %d", got, defaultToolCallBudget)
	}
	t.Setenv(toolCallBudgetEnv, "not-a-number")
	if got := toolCallBudget(); got != defaultToolCallBudget {
		t.Fatalf("budget = %d, want default %d", got, defaultToolCallBudget)
	}
}

// The app-server speaks camelCase; a snake_case-only matcher would compile,
// pass its own unit test, and still count zero calls in production.
func TestAppServerItemIsToolCall(t *testing.T) {
	for _, itemType := range []string{"commandExecution", "mcpToolCall", "dynamicToolCall", "webSearch", "fileChange"} {
		if !appServerItemIsToolCall(itemType) {
			t.Fatalf("%q should count against the budget", itemType)
		}
	}
	for _, itemType := range []string{"command_execution", "mcp_tool_call", "dynamic_tool_call", "web_search", "file_change"} {
		if !appServerItemIsToolCall(itemType) {
			t.Fatalf("legacy %q should still count against the budget", itemType)
		}
	}
	for _, itemType := range []string{"reasoning", "agentMessage", "agent_message", "todoList", "contextCompaction", "error", ""} {
		if appServerItemIsToolCall(itemType) {
			t.Fatalf("%q should not count against the budget", itemType)
		}
	}
}

// Drift must fail open: an item type we have never seen is counted and
// reported, because counting zero is the failure mode that let a runaway turn
// spend 21M tokens unnoticed.
func TestUnknownItemTypeIsCountedAndReported(t *testing.T) {
	counted, known := appServerItemBudgetClass("someFutureToolItem")
	if !counted || known {
		t.Fatalf("unknown item: counted = %v, known = %v; want true, false", counted, known)
	}
	if !appServerItemIsToolCall("someFutureToolItem") {
		t.Fatal("unknown item types must count against the budget")
	}
	for _, itemType := range []string{"reasoning", "agentMessage", "todoList", ""} {
		if counted, known := appServerItemBudgetClass(itemType); counted || !known {
			t.Fatalf("%q: counted = %v, known = %v; want false, true", itemType, counted, known)
		}
	}
}
