package render

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"csgclaw/internal/activity"
)

func TestTurnRendererMergesToolUpdateDeltas(t *testing.T) {
	t.Parallel()

	renderer := NewTurnRenderer()
	now := time.Now().UTC()
	start := activity.RuntimeEvent{
		RuntimeID:        "rt-1",
		SessionID:        "sess-1",
		Kind:             activity.RuntimeEventToolCallStart,
		ReceivedAt:       now,
		ToolCallID:       "tool-1",
		ToolKind:         "execute",
		ToolTitle:        "Run shell command",
		ToolStatus:       "in_progress",
		ToolInputSummary: `{"cmd":"go test ./..."}`,
	}
	startRendered, ok := renderer.RenderActivity(start, "csgclaw", "room-1", "u-runtime")
	if !ok {
		t.Fatal("tool start was not rendered")
	}

	update := activity.RuntimeEvent{
		RuntimeID:         "rt-1",
		SessionID:         "sess-1",
		Kind:              activity.RuntimeEventToolCallUpdate,
		ReceivedAt:        now.Add(time.Second),
		ToolCallID:        "tool-1",
		ToolOutputSummary: `{"output":"ok"}`,
	}
	rendered, ok := renderer.RenderActivity(update, "csgclaw", "room-1", "u-runtime")
	if !ok {
		t.Fatal("tool output delta was not rendered")
	}
	if rendered.MessageID != startRendered.MessageID {
		t.Fatalf("tool activity message id changed from %q to %q", startRendered.MessageID, rendered.MessageID)
	}
	if strings.Contains(rendered.Text, "rt-1") || strings.Contains(rendered.Text, "sess-1") || strings.Contains(rendered.Text, "tool-1") {
		t.Fatalf("rendered tool activity leaked execution identity: %s", rendered.Text)
	}

	var payload struct {
		Type    string `json:"type"`
		Version int    `json:"version"`
		EventID string `json:"event_id"`
		Content struct {
			Tool struct {
				ID            string `json:"id"`
				Title         string `json:"title"`
				Status        string `json:"status"`
				InputSummary  string `json:"input_summary"`
				OutputSummary string `json:"output_summary"`
			} `json:"tool"`
		} `json:"content"`
	}
	if err := json.Unmarshal([]byte(rendered.Text), &payload); err != nil {
		t.Fatalf("decode rendered activity: %v", err)
	}
	if payload.Type != AgentActivityType {
		t.Fatalf("type = %q, want %q", payload.Type, AgentActivityType)
	}
	if payload.Version != AgentActivityVersion {
		t.Fatalf("version = %d, want %d", payload.Version, AgentActivityVersion)
	}
	if payload.EventID != rendered.MessageID {
		t.Fatalf("event_id = %q, want message id %q", payload.EventID, rendered.MessageID)
	}
	if payload.Content.Tool.ID == "" || payload.Content.Tool.ID == "tool-1" {
		t.Fatalf("tool id = %q, want non-empty opaque id", payload.Content.Tool.ID)
	}
	if payload.Content.Tool.Title != "Run shell command" {
		t.Fatalf("title = %q, want prior title", payload.Content.Tool.Title)
	}
	if payload.Content.Tool.Status != "running" {
		t.Fatalf("status = %q, want running", payload.Content.Tool.Status)
	}
	if payload.Content.Tool.InputSummary == "" || payload.Content.Tool.OutputSummary == "" {
		t.Fatalf("tool summaries = input %q output %q, want both retained", payload.Content.Tool.InputSummary, payload.Content.Tool.OutputSummary)
	}

	completed := activity.RuntimeEvent{
		RuntimeID:  "rt-1",
		SessionID:  "sess-1",
		Kind:       activity.RuntimeEventToolCallUpdate,
		ReceivedAt: now.Add(2 * time.Second),
		ToolCallID: "tool-1",
		ToolStatus: "completed",
	}
	if _, ok := renderer.RenderActivity(completed, "csgclaw", "room-1", "u-runtime"); !ok {
		t.Fatal("tool completed delta was not rendered")
	}

	laterOutput := activity.RuntimeEvent{
		RuntimeID:         "rt-1",
		SessionID:         "sess-1",
		Kind:              activity.RuntimeEventToolCallUpdate,
		ReceivedAt:        now.Add(3 * time.Second),
		ToolCallID:        "tool-1",
		ToolOutputSummary: `{"output":"done"}`,
	}
	rendered, ok = renderer.RenderActivity(laterOutput, "csgclaw", "room-1", "u-runtime")
	if !ok {
		t.Fatal("post-completion output delta was not rendered")
	}
	if err := json.Unmarshal([]byte(rendered.Text), &payload); err != nil {
		t.Fatalf("decode post-completion activity: %v", err)
	}
	if payload.Content.Tool.Status != "completed" {
		t.Fatalf("post-completion status = %q, want completed", payload.Content.Tool.Status)
	}
}

func TestTurnRendererUsesCurrentTimestampForZeroReceivedAt(t *testing.T) {
	t.Parallel()

	renderer := NewTurnRenderer()
	rendered, ok := renderer.RenderActivity(activity.RuntimeEvent{
		RuntimeID:  "rt-1",
		SessionID:  "sess-1",
		Kind:       activity.RuntimeEventToolCallStart,
		ToolCallID: "tool-1",
	}, "csgclaw", "room-1", "u-runtime")
	if !ok {
		t.Fatal("tool activity was not rendered")
	}

	var payload struct {
		OriginServerTS int64 `json:"origin_server_ts"`
	}
	if err := json.Unmarshal([]byte(rendered.Text), &payload); err != nil {
		t.Fatalf("decode rendered activity: %v", err)
	}
	if payload.OriginServerTS <= 0 {
		t.Fatalf("origin_server_ts = %d, want current positive timestamp", payload.OriginServerTS)
	}
}

func TestTurnRendererIdentifiesOnlyItsPromptErrorMessage(t *testing.T) {
	t.Parallel()

	renderer := NewTurnRenderer()
	if renderer.IsPromptErrorMessage("消息处理失败，请稍后重试或前往「活动记录」查看具体原因。") {
		t.Fatal("ordinary model text was identified as a prompt error")
	}
	renderer.SetPromptError("boom")
	if !renderer.IsPromptErrorMessage("消息处理失败，请稍后重试或前往「活动记录」查看具体原因。") {
		t.Fatal("generated prompt error was not identified")
	}
	if renderer.IsPromptErrorMessage("another failure") {
		t.Fatal("unrelated runtime error text was identified as the renderer prompt error")
	}
}

func TestTurnRendererLocalizesAndRedactsPromptError(t *testing.T) {
	t.Parallel()

	renderer := NewTurnRenderer()
	renderer.SetLocale("en")
	renderer.SetPromptError("unexpected status 402 Payment Required, url: http://127.0.0.1/private, request id: secret")
	messages := renderer.FinalMessages()
	if len(messages) != 1 || messages[0] != "The model service balance is insufficient. Add funds or contact an administrator." {
		t.Fatalf("FinalMessages() = %#v", messages)
	}
	if got := renderer.PromptError().Code; got != "insufficient_balance" {
		t.Fatalf("PromptError().Code = %q", got)
	}
}

func TestTurnRendererDoesNotMisclassifyLocalRuntimeErrorAsUpstreamFailure(t *testing.T) {
	t.Parallel()

	renderer := NewTurnRenderer()
	renderer.SetLocale("en")
	renderer.SetPromptError("Runtime error: sandbox process exited unexpectedly: session not found")
	if got := renderer.PromptError(); got.Code != "internal_error" || got.Message != "An error occurred while processing the message. Try again later." {
		t.Fatalf("PromptError() = %#v, want safe generic runtime error", got)
	}
}

func TestPromptErrorHTTPMappingRequiresParsedUnexpectedStatus(t *testing.T) {
	t.Parallel()

	tests := []struct {
		error string
		code  string
	}{
		{error: "authentication failed", code: "internal_error"},
		{error: "resource not found", code: "internal_error"},
		{error: "unexpected status 401 Unauthorized", code: "authentication_error"},
		{error: "unexpected status 413 Payload Too Large", code: "request_too_large"},
		{error: "HTTP 429 Too Many Requests", code: "rate_limit_exceeded"},
		{error: "HTTP status: 429", code: "rate_limit_exceeded"},
		{error: "unexpected status 503 Service Unavailable", code: "upstream_unavailable"},
	}
	for _, test := range tests {
		renderer := NewTurnRenderer()
		renderer.SetPromptError(test.error)
		if got := renderer.PromptError().Code; got != test.code {
			t.Errorf("PromptError(%q).Code = %q, want %q", test.error, got, test.code)
		}
	}
}

func TestTurnRendererRendersGenericActionActivity(t *testing.T) {
	t.Parallel()

	renderer := NewTurnRenderer()
	now := time.Now().UTC()
	rendered, ok := renderer.RenderActivity(activity.RuntimeEvent{
		RuntimeKind:  "codex",
		RuntimeID:    "rt-1",
		SessionID:    "sess-1",
		Kind:         activity.RuntimeEventActionRequest,
		ReceivedAt:   now,
		ToolCallID:   "tool-1",
		ToolTitle:    "Run shell command",
		ActionID:     "act-1",
		ActionStatus: string(activity.ActionStatusPending),
		Payload: activity.ActivitySnapshot{
			ID:          "act-1",
			Kind:        activity.ActionKindPermission,
			Title:       "Run shell command",
			Status:      activity.ActionStatusPending,
			RequestedAt: now,
			ExpiresAt:   now.Add(time.Minute),
			Options: []activity.ActionOptionSnapshot{
				{ID: "once", Kind: "allow_once", Label: "Allow once"},
			},
		},
	}, "csgclaw", "room-1", "u-runtime")
	if !ok {
		t.Fatal("action activity was not rendered")
	}
	if strings.Contains(rendered.Text, "runtime_id") || strings.Contains(rendered.Text, "session_id") || strings.Contains(rendered.Text, "tool_call_id") {
		t.Fatalf("rendered action leaked execution fields: %s", rendered.Text)
	}

	var payload struct {
		Content struct {
			MsgType string `json:"msgtype"`
			Action  struct {
				ID      string `json:"id"`
				Kind    string `json:"kind"`
				Status  string `json:"status"`
				Options []struct {
					ID string `json:"id"`
				} `json:"options"`
			} `json:"action"`
		} `json:"content"`
	}
	if err := json.Unmarshal([]byte(rendered.Text), &payload); err != nil {
		t.Fatalf("decode rendered action: %v", err)
	}
	if payload.Content.MsgType != AgentActionMsgType {
		t.Fatalf("msgtype = %q, want %q", payload.Content.MsgType, AgentActionMsgType)
	}
	if payload.Content.Action.ID != "act-1" || payload.Content.Action.Kind != activity.ActionKindPermission || payload.Content.Action.Status != "pending" || len(payload.Content.Action.Options) != 1 {
		t.Fatalf("action payload = %+v", payload.Content.Action)
	}
}

func TestTurnRendererUsesStableMessageIDForQuestionResolution(t *testing.T) {
	t.Parallel()

	renderer := NewTurnRenderer()
	now := time.Now().UTC()
	pending := activity.UserInputSnapshot{
		ID: "question-1", Status: activity.UserInputStatusPending, RequestedAt: now,
		Questions: []activity.UserInputQuestionSnapshot{{ID: "color", Header: "Color", Question: "Choose a color"}},
	}
	request, ok := renderer.RenderActivity(activity.RuntimeEvent{
		RuntimeKind: "codex", RuntimeID: "runtime-1", SessionID: "thread-1", TurnID: "turn-1",
		Kind: activity.RuntimeEventUserInputRequest, UserInputID: pending.ID, ToolCallID: "item-1", Payload: pending, ReceivedAt: now,
	}, "csgclaw", "room-1", "u-agent")
	if !ok {
		t.Fatal("question request was not rendered")
	}
	resolved := pending
	resolved.Status = activity.UserInputStatusAnswered
	resolvedAt := now.Add(time.Second)
	resolved.ResolvedAt = &resolvedAt
	resolved.Answers = map[string]activity.UserInputAnswerSnapshot{"color": {Answered: true, Text: "Blue"}}
	answer, ok := renderer.RenderActivity(activity.RuntimeEvent{
		RuntimeKind: "codex", RuntimeID: "runtime-1", SessionID: "thread-1", TurnID: "turn-1",
		Kind: activity.RuntimeEventUserInputResolved, UserInputID: pending.ID, ToolCallID: "item-1", Payload: resolved, ReceivedAt: resolvedAt,
	}, "csgclaw", "room-1", "u-agent")
	if !ok {
		t.Fatal("question resolution was not rendered")
	}
	if request.MessageID != answer.MessageID || request.MessageID != "question-question-1" {
		t.Fatalf("question message IDs = %q and %q, want stable ID", request.MessageID, answer.MessageID)
	}
	if request.Text != "## Questions\n\n- color：Choose a color" || answer.Text != request.Text {
		t.Fatalf("question markdown = %q then %q", request.Text, answer.Text)
	}
	var payload struct {
		Content struct {
			MsgType  string                     `json:"msgtype"`
			Question activity.UserInputSnapshot `json:"question"`
		} `json:"content"`
	}
	activityPayload, ok := agentActivityMetadata(answer.Metadata)
	if !ok {
		t.Fatalf("question metadata = %#v, want agent activity", answer.Metadata)
	}
	data, err := json.Marshal(activityPayload)
	if err != nil {
		t.Fatalf("marshal question activity: %v", err)
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		t.Fatalf("decode question activity: %v", err)
	}
	if payload.Content.MsgType != AgentQuestionMsgType || payload.Content.Question.Status != activity.UserInputStatusAnswered {
		t.Fatalf("question activity = %+v", payload.Content)
	}
}

func TestInterruptPendingQuestionActivity(t *testing.T) {
	t.Parallel()

	renderer := NewTurnRenderer()
	now := time.Now().UTC()
	rendered, ok := renderer.RenderActivity(activity.RuntimeEvent{
		Kind: activity.RuntimeEventUserInputRequest,
		Payload: activity.UserInputSnapshot{
			ID: "question-1", Status: activity.UserInputStatusPending, RequestedAt: now,
			Questions: []activity.UserInputQuestionSnapshot{{ID: "q", Header: "Q", Question: "Answer?"}},
		},
		UserInputID: "question-1",
		ReceivedAt:  now,
	}, "csgclaw", "room-1", "u-agent")
	if !ok {
		t.Fatal("question request was not rendered")
	}
	reconciled, metadata, changed := InterruptPendingQuestionActivity(rendered.Text, rendered.Metadata, now.Add(time.Minute))
	if !changed {
		t.Fatal("pending question was not reconciled")
	}
	if !strings.HasSuffix(reconciled, "\n\nStatus: Request interrupted.") {
		t.Fatalf("reconciled question = %q", reconciled)
	}
	payload, ok := agentActivityMetadata(metadata)
	if !ok {
		t.Fatalf("reconciled metadata = %#v", metadata)
	}
	data, _ := json.Marshal(payload)
	if !strings.Contains(string(data), `"status":"interrupted"`) || strings.Contains(string(data), `"status":"pending"`) {
		t.Fatalf("reconciled activity = %s", data)
	}
	if _, _, changed := InterruptPendingQuestionActivity(reconciled, metadata, now.Add(2*time.Minute)); changed {
		t.Fatal("terminal question was reconciled twice")
	}
}

func TestActivityIDsSeparateAnonymousEventsButKeepUpdatesTogether(t *testing.T) {
	e := activity.RuntimeEvent{MessageID: "legacy-123", ReceivedAt: time.Unix(123, 0)}
	if activityEventID(e) == activityEventID(e) {
		t.Fatal("two events with identical timestamps were merged")
	}
	e.UserInputID = "old-question-123"
	if got := activityEventID(e); got != "question-old-question-123" {
		t.Fatalf("question identity changed: %q", got)
	}
	e.UserInputID = ""
	e.ToolCallID = "call-17"
	if activityEventID(e) != activityEventID(e) {
		t.Fatal("updates of the same tool lost their stable identity")
	}
}
