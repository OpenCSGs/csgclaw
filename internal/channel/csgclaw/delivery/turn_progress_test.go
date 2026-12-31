package delivery

import (
	"context"
	"csgclaw/internal/activity"
	"csgclaw/internal/agentengine"
	"csgclaw/internal/apitypes"
	"csgclaw/internal/channel"
	"csgclaw/internal/diagnostics"
	"csgclaw/internal/im"
	"csgclaw/internal/modelusage"
	"csgclaw/internal/roomtask"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestLargeProgressPersistsWithoutBlockingOtherRooms(t *testing.T) {
	for _, kind := range []string{"single tool", "multiple tools", "reasoning"} {
		t.Run(kind, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "state.json")
			bootstrap := im.Bootstrap{
				CurrentUserID: "user",
				Users:         []im.User{{ID: "user", Name: "User"}, {ID: "agent", Name: "Agent"}},
				Rooms: []im.Room{
					{ID: "room", Title: "Room", Members: []string{"user", "agent"}},
					{ID: "other", Title: "Other room", Members: []string{"user", "agent"}},
				},
			}
			if err := im.SaveBootstrap(path, bootstrap); err != nil {
				t.Fatal(err)
			}
			service, err := im.NewServiceFromPath(path)
			if err != nil {
				t.Fatal(err)
			}
			store, err := NewIMTranscriptStore(service, fixedParticipantResolver{item: apitypes.Participant{ID: "participant", ChannelUserRef: "agent"}}, nil)
			if err != nil {
				t.Fatal(err)
			}
			turn := channel.TurnContext{AgentID: "agent", RoomID: "room", ParticipantID: "participant", TurnID: "turn-csgclaw-large", ConversationKey: "room"}
			progress := activity.TurnProgress{ID: string(turn.TurnID), Status: "running", Items: []activity.ProgressItem{}}
			progress.Usage = &modelusage.Usage{Known: true, ModelID: "auto", Input: 1000, Output: 220, Total: 1220}
			if err := store.DeliverTurnProgress(context.Background(), turn, progress, "", true, nil); err != nil {
				t.Fatal(err)
			}
			switch kind {
			case "reasoning":
				progress.Items = append(progress.Items, activity.ProgressItem{ID: "thought", Kind: "reasoning", Text: strings.Repeat("R", 70*1024)})
			default:
				count, size := 1, 64*1024
				if kind == "multiple tools" {
					count, size = 8, 8*1024
				}
				for i := 0; i < count; i++ {
					tool := progressTool(agentengine.ToolActivity{Kind: "exec_command", Status: "completed", OutputSummary: strings.Repeat("X", size)}, nil)
					progress.Items = append(progress.Items, activity.ProgressItem{ID: fmt.Sprintf("tool-%d", i), Kind: "tool", Tool: tool})
				}
			}
			progress.Status = "succeeded"
			if err := store.DeliverTurnProgress(context.Background(), turn, progress, "Short answer", true, nil); err != nil {
				t.Fatalf("large progress delivery failed: %v", err)
			}
			if _, err := service.CreateMessage(im.CreateMessageRequest{RoomID: "other", SenderID: "user", Content: "你好"}); err != nil {
				t.Fatalf("unrelated room blocked: %v", err)
			}
			if _, err := service.CreateRoom(im.CreateRoomRequest{Type: apitypes.RoomTypeOnDemand, Title: "New on-demand room", CreatorID: "user", ManagerID: "agent"}); err != nil {
				t.Fatalf("room creation blocked: %v", err)
			}
			restarted, err := im.NewServiceFromPath(path)
			if err != nil {
				t.Fatal(err)
			}
			message, loaded := progressMessage(t, restarted)
			want, _ := json.Marshal(progress)
			got, _ := json.Marshal(loaded)
			if message.Content != "Short answer" || string(got) != string(want) {
				t.Fatal("restart lost answer or progress details")
			}
		})
	}
}

func TestAutonomousFinalFollowsTheOriginalTaskTopic(t *testing.T) {
	service := im.NewServiceFromBootstrap(im.Bootstrap{
		CurrentUserID: "user",
		Users:         []im.User{{ID: "user", Name: "User"}, {ID: "agent", Name: "Agent", Role: "agent"}},
		Rooms:         []im.Room{{ID: "room", Title: "Room", Type: apitypes.RoomTypeAutonomous, Members: []string{"user", "agent"}}},
	})
	root, err := service.CreateMessage(im.CreateMessageRequest{RoomID: "room", SenderID: "user", Content: "Build a game"})
	if err != nil {
		t.Fatal(err)
	}
	service.SetAutonomousTaskThreadResolver(func(roomID, sourceID string) string {
		if roomID == "room" && sourceID == root.ID {
			return root.ID
		}
		return ""
	})
	store, err := NewIMTranscriptStore(service, fixedParticipantResolver{item: apitypes.Participant{ID: "participant", ChannelUserRef: "agent"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	turn := channel.TurnContext{Autonomous: true, RoomID: "room", SourceMessageID: root.ID, ParticipantID: "participant", TurnID: "turn"}
	progress := activity.TurnProgress{ID: "turn", Status: "running", Items: []activity.ProgressItem{{ID: "note", Kind: "commentary", Text: "I will read the room"}}}
	if err := store.DeliverTurnProgress(t.Context(), turn, progress, "", false, nil); err != nil {
		t.Fatal(err)
	}
	progress.Status = "succeeded"
	if err := store.DeliverTurnProgress(t.Context(), turn, progress, "The game is ready", true, nil); err != nil {
		t.Fatal(err)
	}
	topic, err := service.GetThread("room", root.ID)
	if err != nil || len(topic.Replies) != 1 || topic.Replies[0].Content != "The game is ready" {
		t.Fatalf("topic should contain the automatic final answer: %+v, %v", topic.Replies, err)
	}
	main, err := service.ListMessages("room")
	if err != nil || len(main) != 1 || main[0].ID != root.ID {
		t.Fatalf("room should retain only the source: %+v, %v", main, err)
	}
}

func progressFixture(t *testing.T) (*TranscriptRenderer, *im.Service, channel.TurnContext) {
	t.Helper()
	service := im.NewServiceFromBootstrap(im.Bootstrap{CurrentUserID: "user", Users: []im.User{{ID: "user", Name: "User"}, {ID: "agent", Name: "Agent"}}, Rooms: []im.Room{{ID: "room", Title: "Room", Members: []string{"user", "agent"}}}})
	store, err := NewIMTranscriptStore(service, fixedParticipantResolver{item: apitypes.Participant{ID: "participant", ChannelUserRef: "agent"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return NewTranscriptRenderer(store), service, channel.TurnContext{AgentID: "agent", RoomID: "room", ParticipantID: "participant", TurnID: "turn", ConversationKey: "room", Locale: "en"}
}

func TestProgressUsageReplacesSnapshotsAndRetainsPartialFailure(t *testing.T) {
	for _, status := range []agentengine.TurnStatus{agentengine.TurnSucceeded, agentengine.TurnCanceled} {
		t.Run(string(status), func(t *testing.T) {
			renderer, service, turn := progressFixture(t)
			ctx := context.Background()
			for _, input := range []int64{100, 300, 300} {
				u := modelusage.Usage{Known: true, ModelID: "selected-model", Input: input, Output: 20, Total: input + 20}
				// The HTTP client decodes arbitrary activity payloads into maps.
				encoded, _ := json.Marshal(u)
				var payload map[string]any
				_ = json.Unmarshal(encoded, &payload)
				if err := renderer.Emit(ctx, turn, agentengine.TurnEvent{Kind: agentengine.TurnEventActivityUpdate, Activity: &agentengine.ActivityUpdate{Kind: modelusage.Kind, Payload: payload}}); err != nil {
					t.Fatal(err)
				}
			}
			if err := renderer.Complete(ctx, turn, agentengine.TurnResult{Status: status, Output: "done"}); err != nil {
				t.Fatal(err)
			}
			_, p := progressMessage(t, service)
			if p.Usage == nil || p.Usage.Total != 320 || p.Usage.ModelID != "selected-model" || p.Usage.Partial != (status != agentengine.TurnSucceeded) {
				t.Fatalf("usage=%+v", p.Usage)
			}
		})
	}
}

func TestProgressKeepsEveryScheduledModelRetryAfterRecovery(t *testing.T) {
	renderer, service, turn := progressFixture(t)
	record := diagnostics.New("").Begin(turn.RoomID, "source", "", turn.AgentID, string(turn.TurnID))
	record.Running()
	ctx := diagnostics.WithRecord(t.Context(), record)
	if err := renderer.Start(ctx, turn); err != nil {
		t.Fatal(err)
	}
	status := diagnostics.ModelRequestStatus{
		State: "retrying", RequestID: "fixture", Category: "rate_limit", Source: "gateway",
		HTTPStatus: 429, MaxAttempts: 5,
	}
	for index, wait := range []time.Duration{3 * time.Second, 7 * time.Second} {
		retryAt := time.Now().Add(wait)
		status.Attempt, status.RetryAt = index+2, &retryAt
		diagnostics.ReportModelRequest(ctx, status)
	}
	status.State, status.RetryAt = "recovered", nil
	diagnostics.ReportModelRequest(ctx, status)
	if err := renderer.Complete(ctx, turn, agentengine.TurnResult{Status: agentengine.TurnSucceeded, Output: "done"}); err != nil {
		t.Fatal(err)
	}
	_, progress := progressMessage(t, service)
	if progress.ModelRequest == nil || progress.ModelRequest.State != "recovered" || len(progress.ModelRetries) != 2 {
		t.Fatalf("unexpected final progress: %+v", progress)
	}
	for i, row := range progress.ModelRetries {
		wantMS := int64(3000 + 4000*i)
		wantOutcome := ""
		if i == 1 {
			wantOutcome = "recovered"
		}
		if row.RequestID != status.RequestID || row.Attempt != i+2 || row.HTTPStatus != 429 ||
			row.WaitMS < wantMS-100 || row.WaitMS > wantMS || row.Outcome != wantOutcome {
			t.Errorf("retry %d lost its scheduled delay: %+v", i, row)
		}
	}
}

func TestProgressKeepsRecoveryWhenAnotherModelRequestFails(t *testing.T) {
	renderer, service, turn := progressFixture(t)
	record := diagnostics.New("").Begin(turn.RoomID, "source", "", turn.AgentID, string(turn.TurnID))
	ctx := diagnostics.WithRecord(t.Context(), record)
	if err := renderer.Start(ctx, turn); err != nil {
		t.Fatal(err)
	}
	retryAt := time.Now().Add(time.Second)
	first := diagnostics.ModelRequestStatus{RequestID: "first", State: "retrying", Attempt: 2, MaxAttempts: 5, RetryAt: &retryAt}
	second := diagnostics.ModelRequestStatus{RequestID: "second", State: "failed", RetryAfterSeconds: 32, RetryWaitLimitSeconds: 30}
	diagnostics.ReportModelRequest(ctx, first)
	diagnostics.ReportModelRequest(ctx, second)
	first.State, first.RetryAt = "recovered", nil
	diagnostics.ReportModelRequest(ctx, first)
	if err := renderer.Complete(ctx, turn, agentengine.TurnResult{Status: agentengine.TurnFailed}); err != nil {
		t.Fatal(err)
	}
	_, progress := progressMessage(t, service)
	if progress.ModelRequest == nil || progress.ModelRequest.RequestID != second.RequestID ||
		progress.ModelRequest.RetryAfterSeconds != 32 || len(progress.ModelRetries) != 1 ||
		progress.ModelRetries[0].Outcome != "recovered" {
		t.Fatalf("lost request outcome: %+v", progress)
	}
}

func TestProgressRecordsTheFailedRetryCause(t *testing.T) {
	renderer, service, turn := progressFixture(t)
	record := diagnostics.New("").Begin(turn.RoomID, "source", "", turn.AgentID, string(turn.TurnID))
	ctx := diagnostics.WithRecord(t.Context(), record)
	if err := renderer.Start(ctx, turn); err != nil {
		t.Fatal(err)
	}
	retryAt := time.Now().Add(time.Second)
	diagnostics.ReportModelRequest(ctx, diagnostics.ModelRequestStatus{
		RequestID: "fixture", State: "retrying", Category: "rate_limit", Source: "gateway", Code: "queue_full", HTTPStatus: 429,
		Attempt: 2, MaxAttempts: 5, RetryAt: &retryAt,
	})
	diagnostics.ReportModelRequest(ctx, diagnostics.ModelRequestStatus{
		RequestID: "fixture", State: "failed", Category: "stream_interrupted", Source: "gateway", HTTPStatus: 200,
	})
	if err := renderer.Complete(ctx, turn, agentengine.TurnResult{Status: agentengine.TurnFailed}); err != nil {
		t.Fatal(err)
	}
	_, progress := progressMessage(t, service)
	want := activity.ModelRetryFailure{Category: "stream_interrupted", Source: "gateway", HTTPStatus: 200}
	if len(progress.ModelRetries) != 1 || progress.ModelRetries[0].Category != "rate_limit" ||
		progress.ModelRetries[0].Code != "queue_full" ||
		progress.ModelRetries[0].Outcome != "failed" || progress.ModelRetries[0].Failure == nil || *progress.ModelRetries[0].Failure != want {
		t.Fatalf("retries=%+v", progress.ModelRetries)
	}
}

func TestProgressPropagatesGatewayRateLimitCodeToError(t *testing.T) {
	renderer, service, turn := progressFixture(t)
	turn.Locale = "zh-CN"
	record := diagnostics.New("").Begin(turn.RoomID, "source", "", turn.AgentID, string(turn.TurnID))
	ctx := diagnostics.WithRecord(t.Context(), record)
	if err := renderer.Start(ctx, turn); err != nil {
		t.Fatal(err)
	}
	diagnostics.ReportModelRequest(ctx, diagnostics.ModelRequestStatus{
		RequestID: "fixture", State: "failed", Category: "rate_limit", Source: "gateway", Code: "token_plan_quota_exceeded", HTTPStatus: 429,
	})
	if err := renderer.Complete(ctx, turn, agentengine.TurnResult{
		Status: agentengine.TurnFailed,
		Error:  &agentengine.TurnError{Code: agentengine.ErrorRuntimeFailed, Message: "gateway HTTP 429"},
	}); err != nil {
		t.Fatal(err)
	}
	msg, progress := progressMessage(t, service)
	metadata := msg.Metadata["csgclaw"].(map[string]any)
	if metadata["error_code"] != "token_plan_quota_exceeded" || !strings.Contains(progress.Error, "Token Plan 额度已用尽") {
		t.Fatalf("error_code=%v error=%q", metadata["error_code"], progress.Error)
	}
}

func progressMessage(t *testing.T, service *im.Service) (im.Message, activity.TurnProgress) {
	t.Helper()
	room, ok := service.Room("room")
	if !ok || len(room.Messages) != 1 {
		t.Fatalf("room=%+v", room)
	}
	msg := room.Messages[0]
	meta := msg.Metadata["csgclaw"].(map[string]any)
	data, _ := json.Marshal(meta["turn_progress"])
	var p activity.TurnProgress
	if err := json.Unmarshal(data, &p); err != nil {
		t.Fatal(err)
	}
	return msg, p
}
func TestProgressStreamsThroughIMAndCommitsOneFinal(t *testing.T) {
	renderer, service, turn := progressFixture(t)
	ctx := context.Background()
	for _, event := range []agentengine.TurnEvent{
		{Sequence: 1, Kind: agentengine.TurnEventTextDelta, ItemID: "intro", Phase: "commentary", Text: "Checking files."},
		{Sequence: 2, Kind: agentengine.TurnEventToolCallStart, Tool: &agentengine.ToolActivity{ID: "read", Kind: "exec_command", Status: "started", Payload: map[string]any{"command": "cat README.md", "commandActions": []any{map[string]any{"type": "read", "path": "README.md"}}}}},
		{Sequence: 3, Kind: agentengine.TurnEventToolCallUpdate, Tool: &agentengine.ToolActivity{ID: "read", Kind: "exec_command", Status: "completed", Payload: map[string]any{"output": "contents", "exitCode": float64(0)}}},
		{Sequence: 4, Kind: agentengine.TurnEventTextDelta, ItemID: "answer", Phase: "final_answer", Text: "The answer"},
	} {
		if err := renderer.Emit(ctx, turn, event); err != nil {
			t.Fatal(err)
		}
	}
	msg, p := progressMessage(t, service)
	if msg.Content != "The answer" || !im.IsAgentActivityMessage(msg) || p.Status != "running" || len(p.Items) != 2 || p.Items[1].Tool.Actions[0] != "read" || p.Items[1].Tool.Command != "cat README.md" {
		t.Fatalf("stream=%+v progress=%+v", msg, p)
	}
	// Queue a trailing chunk, then finish before the timer. Completion must win.
	if err := renderer.Emit(ctx, turn, agentengine.TurnEvent{Sequence: 5, Kind: agentengine.TurnEventTextDelta, ItemID: "answer", Phase: "final_answer", Text: " is ready."}); err != nil {
		t.Fatal(err)
	}
	if err := renderer.Complete(ctx, turn, agentengine.TurnResult{Status: agentengine.TurnSucceeded}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(70 * time.Millisecond)
	msg, p = progressMessage(t, service)
	if msg.Content != "The answer is ready." || im.IsAgentActivityMessage(msg) || p.Status != "succeeded" || p.EndedAt == "" {
		t.Fatalf("final=%+v progress=%+v", msg, p)
	}
	if err := renderer.Emit(ctx, turn, agentengine.TurnEvent{Sequence: 6, Kind: agentengine.TurnEventTextDelta, Text: "late"}); err != nil {
		t.Fatal(err)
	}
	again, _ := progressMessage(t, service)
	if again.Content != msg.Content {
		t.Fatal("late update overwrote final")
	}
}

func TestProgressFinalReplyFollowsMessagesAddedDuringTurn(t *testing.T) {
	renderer, service, turn := progressFixture(t)
	if err := renderer.Emit(t.Context(), turn, agentengine.TurnEvent{Sequence: 1, Kind: agentengine.TurnEventTextDelta, ItemID: "answer", Phase: "final_answer", Text: "Working."}); err != nil {
		t.Fatal(err)
	}
	question, err := service.CreateMessage(im.CreateMessageRequest{RoomID: turn.RoomID, SenderID: "user", Content: "确认生成"})
	if err != nil {
		t.Fatal(err)
	}
	if err := renderer.Complete(t.Context(), turn, agentengine.TurnResult{Status: agentengine.TurnSucceeded, Output: "Generated."}); err != nil {
		t.Fatal(err)
	}
	messages, err := service.ListMessages(turn.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 2 {
		t.Fatalf("message count = %d, want 2", len(messages))
	}
	final := messages[1]
	if !final.CreatedAt.After(question.CreatedAt) {
		t.Fatalf("final timestamp = %s, want after confirmation at %s", final.CreatedAt, question.CreatedAt)
	}
}

func TestProgressUnphasedSegmentationAndCancellation(t *testing.T) {
	for _, status := range []agentengine.TurnStatus{agentengine.TurnSucceeded, agentengine.TurnCanceled, agentengine.TurnFailed} {
		t.Run(string(status), func(t *testing.T) {
			renderer, service, turn := progressFixture(t)
			ctx := context.Background()
			events := []agentengine.TurnEvent{{Sequence: 1, Kind: agentengine.TurnEventTextDelta, Text: "Working."}, {Sequence: 2, Kind: agentengine.TurnEventToolCallStart, Tool: &agentengine.ToolActivity{ID: "x", Kind: "custom_tool", Status: "started"}}, {Sequence: 3, Kind: agentengine.TurnEventTextDelta, Text: "Final result."}}
			for _, event := range events {
				if err := renderer.Emit(ctx, turn, event); err != nil {
					t.Fatal(err)
				}
			}
			result := agentengine.TurnResult{Status: status}
			if status == agentengine.TurnFailed {
				result.Error = &agentengine.TurnError{Message: "Test failure"}
			}
			if err := renderer.Complete(ctx, turn, result); err != nil {
				t.Fatal(err)
			}
			msg, p := progressMessage(t, service)
			if msg.Content != "Final result." || len(p.Items) != 2 || p.Items[0].Text != "Working." || p.Items[1].Tool.Actions[0] != "tool" || p.Status != string(status) {
				t.Fatalf("message=%+v p=%+v", msg, p)
			}
			if status != agentengine.TurnSucceeded && !im.IsAgentActivityMessage(msg) {
				t.Fatal("incomplete answer wakes agents")
			}
		})
	}
}
func TestCanceledProgressDoesNotPresentRuntimeFailure(t *testing.T) {
	renderer, service, turn := progressFixture(t)
	ctx := context.Background()
	if err := renderer.Emit(ctx, turn, agentengine.TurnEvent{Sequence: 1, Kind: agentengine.TurnEventToolCallStart, Tool: &agentengine.ToolActivity{ID: "cancel-tool", Kind: "custom_tool", Status: "started"}}); err != nil {
		t.Fatal(err)
	}
	if err := renderer.Complete(ctx, turn, agentengine.TurnResult{
		Status: agentengine.TurnCanceled,
		Error:  &agentengine.TurnError{Code: agentengine.ErrorRuntimeFailed, Message: context.Canceled.Error()},
	}); err != nil {
		t.Fatal(err)
	}
	msg, progress := progressMessage(t, service)
	metadata := msg.Metadata["csgclaw"].(map[string]any)
	if progress.Status != "canceled" || progress.Error != "" || progress.ErrorCode != "" || metadata["runtime_error"] != nil || metadata["error_detail"] != nil {
		t.Fatalf("cancellation presented as failure: progress=%+v metadata=%+v", progress, metadata)
	}
	if len(progress.Items) != 1 || progress.Items[0].Tool.Status != "interrupted" || !im.IsAgentActivityMessage(msg) {
		t.Fatalf("cancellation lost interrupted activity: message=%+v progress=%+v", msg, progress)
	}
}

func TestProgressCoalescesReasoningAndFlushesTail(t *testing.T) {
	renderer, service, turn := progressFixture(t)
	ctx := context.Background()
	for i := 1; i <= 10; i++ {
		if err := renderer.Emit(ctx, turn, agentengine.TurnEvent{Sequence: uint64(i), Kind: agentengine.TurnEventThoughtDelta, Thought: "x"}); err != nil {
			t.Fatal(err)
		}
	}
	deadline := time.Now().Add(time.Second)
	for {
		_, p := progressMessage(t, service)
		if len(p.Items) == 1 && p.Items[0].Text == strings.Repeat("x", 10) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("tail not flushed: %+v", p)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := renderer.Complete(ctx, turn, agentengine.TurnResult{Status: agentengine.TurnCanceled}); err != nil {
		t.Fatal(err)
	}
}

func TestProgressStreamsCodexReasoningInOrder(t *testing.T) {
	renderer, service, turn := progressFixture(t)
	ctx := context.Background()
	reasoning := func(id, text string) agentengine.TurnEvent {
		return agentengine.TurnEvent{
			Kind: agentengine.TurnEventActivityUpdate, ItemID: id,
			Activity: &agentengine.ActivityUpdate{Kind: string(activity.RuntimeEventReasoningSummary), Payload: text},
		}
	}
	completion := reasoning("r1", " thought")
	completion.TextSnapshot = true
	events := []agentengine.TurnEvent{
		reasoning("r1", "first"),
		completion,
		{Kind: agentengine.TurnEventTextDelta, ItemID: "c1", Phase: "commentary", Text: "Checking"},
		reasoning("r2", "next thought"),
		reasoning("r3", ""),
	}
	for _, event := range events {
		if err := renderer.Emit(ctx, turn, event); err != nil {
			t.Fatal(err)
		}
	}
	if err := renderer.Complete(ctx, turn, agentengine.TurnResult{Status: agentengine.TurnCanceled}); err != nil {
		t.Fatal(err)
	}
	_, progress := progressMessage(t, service)
	items := progress.Items
	if len(items) != 3 || items[0].Kind != "reasoning" || items[0].Text != "first thought" ||
		items[1].Kind != "commentary" || items[1].Text != "Checking" ||
		items[2].Kind != "reasoning" || items[2].Text != "next thought" {
		t.Fatalf("unexpected progress items: %+v", items)
	}
}

type checkpointStore struct {
	writes    []uint64
	revisions int
}

func (s *checkpointStore) DeliverTurnProgress(_ context.Context, _ channel.TurnContext, p activity.TurnProgress, _ string, persist bool, _ []agentengine.OutputFile) error {
	s.revisions++
	if persist {
		s.writes = append(s.writes, p.Revision)
	}
	return nil
}

func TestProgressCarriesStopCapabilityIntoSnapshots(t *testing.T) {
	p := newProgressState(&checkpointStore{}, channel.TurnContext{
		TurnID:       "turn",
		Capabilities: []string{"turn_stop_v1"},
	})
	if !slices.Equal(p.snapshot.Capabilities, []string{"turn_stop_v1"}) {
		t.Fatalf("snapshot capabilities = %v", p.snapshot.Capabilities)
	}
}

func TestProgressCoalescesDiskWritesAcrossToolAndUsageUpdates(t *testing.T) {
	store := &checkpointStore{}
	p := newProgressState(store, channel.TurnContext{TurnID: "turn"})
	if err := p.flush(t.Context(), true, nil); err != nil {
		t.Fatal(err)
	}
	for i := range 20 {
		usage := modelusage.Usage{Known: true, ModelID: "demo", Input: int64(i + 1), Total: int64(i + 1)}
		if err := p.observe(t.Context(), agentengine.TurnEvent{Kind: agentengine.TurnEventActivityUpdate, Activity: &agentengine.ActivityUpdate{Kind: modelusage.Kind, Payload: usage}}); err != nil {
			t.Fatal(err)
		}
	}
	if len(store.writes) != 1 || store.revisions < 2 {
		t.Fatalf("writes=%v, revisions=%d", store.writes, store.revisions)
	}
	p.lastPersist = time.Now().Add(-6 * time.Second)
	p.lastFlush = p.lastPersist
	if err := p.observe(t.Context(), agentengine.TurnEvent{Kind: agentengine.TurnEventToolCallStart, Tool: &agentengine.ToolActivity{ID: "read", Kind: "exec_command"}}); err != nil {
		t.Fatal(err)
	}
	if err := p.finish(t.Context(), agentengine.TurnResult{Status: agentengine.TurnFailed}, "", false); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(store.writes, []uint64{1, 22, 23}) {
		t.Fatalf("missing checkpoint or final write: %v", store.writes)
	}
}

func TestProgressKeepsAllToolsWithoutPublishingEveryUpdate(t *testing.T) {
	renderer, service, turn := progressFixture(t)
	ctx := context.Background()
	for i := 0; i < 1000; i++ {
		id := fmt.Sprintf("tool-%d", i)
		for j, status := range []string{"started", "completed"} {
			kind := agentengine.TurnEventToolCallStart
			if j == 1 {
				kind = agentengine.TurnEventToolCallUpdate
			}
			if err := renderer.Emit(ctx, turn, agentengine.TurnEvent{Sequence: uint64(i*2 + j + 1), Kind: kind, Tool: &agentengine.ToolActivity{ID: id, Kind: "exec_command", Status: status}}); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := renderer.Complete(ctx, turn, agentengine.TurnResult{Status: agentengine.TurnSucceeded, Output: "Done"}); err != nil {
		t.Fatal(err)
	}
	_, p := progressMessage(t, service)
	if len(p.Items) != 1000 || p.Revision >= 100 {
		t.Fatalf("items=%d revisions=%d", len(p.Items), p.Revision)
	}
}

func TestProgressKeepsLastUnphasedTextWhenTurnEndsWithTool(t *testing.T) {
	renderer, service, turn := progressFixture(t)
	ctx := context.Background()
	_ = renderer.Emit(ctx, turn, agentengine.TurnEvent{Sequence: 1, Kind: agentengine.TurnEventTextDelta, Text: "The useful result."})
	_ = renderer.Emit(ctx, turn, agentengine.TurnEvent{Sequence: 2, Kind: agentengine.TurnEventToolCallStart, Tool: &agentengine.ToolActivity{ID: "x", Kind: "exec_command", Status: "started"}})
	if err := renderer.Complete(ctx, turn, agentengine.TurnResult{Status: agentengine.TurnSucceeded}); err != nil {
		t.Fatal(err)
	}
	msg, p := progressMessage(t, service)
	if msg.Content != "The useful result." || len(p.Items) != 1 {
		t.Fatalf("msg=%+v p=%+v", msg, p)
	}
}

func TestProgressAppliesAuthoritativeMessageSnapshot(t *testing.T) {
	renderer, service, turn := progressFixture(t)
	ctx := context.Background()
	_ = renderer.Emit(ctx, turn, agentengine.TurnEvent{Sequence: 1, Kind: agentengine.TurnEventTextDelta, ItemID: "answer", Phase: "final_answer", Text: "Draft"})
	_ = renderer.Emit(ctx, turn, agentengine.TurnEvent{Sequence: 2, Kind: agentengine.TurnEventTextDelta, ItemID: "answer", Phase: "final_answer", Text: "Corrected", TextSnapshot: true})
	if err := renderer.Complete(ctx, turn, agentengine.TurnResult{Status: agentengine.TurnSucceeded, Output: "Corrected"}); err != nil {
		t.Fatal(err)
	}
	message, _ := progressMessage(t, service)
	if message.Content != "Corrected" {
		t.Fatal(message.Content)
	}
}

func TestProgressUsesCompletedTextWhenItExtendsAnUnphasedAnswer(t *testing.T) {
	for _, withTool := range []bool{false, true} {
		renderer, service, turn := progressFixture(t)
		ctx := context.Background()
		if err := renderer.Emit(ctx, turn, agentengine.TurnEvent{Sequence: 1, Kind: agentengine.TurnEventTextDelta, ItemID: "answer", Text: "Part"}); err != nil {
			t.Fatal(err)
		}
		if withTool {
			if err := renderer.Emit(ctx, turn, agentengine.TurnEvent{Sequence: 2, Kind: agentengine.TurnEventToolCallStart, Tool: &agentengine.ToolActivity{ID: "tool", Status: "started"}}); err != nil {
				t.Fatal(err)
			}
		}
		const completed = "Part of the final answer."
		if err := renderer.Complete(ctx, turn, agentengine.TurnResult{Status: agentengine.TurnSucceeded, Output: completed}); err != nil {
			t.Fatal(err)
		}
		msg, progress := progressMessage(t, service)
		if msg.Content != completed || progress.Status != "succeeded" {
			t.Fatalf("withTool=%t: message=%q status=%s", withTool, msg.Content, progress.Status)
		}
	}
}

func TestProgressOnlyTurnDoesNotWakeAnotherAgent(t *testing.T) {
	renderer, service, turn := progressFixture(t)
	ctx := context.Background()
	if err := renderer.Start(ctx, turn); err != nil {
		t.Fatal(err)
	}
	if err := renderer.Complete(ctx, turn, agentengine.TurnResult{Status: agentengine.TurnSucceeded}); err != nil {
		t.Fatal(err)
	}
	message, _ := progressMessage(t, service)
	if !im.IsAgentActivityMessage(message) {
		t.Fatal("empty progress completion became conversational input")
	}
}

func TestProgressFailureRetainsDiagnosticMetadata(t *testing.T) {
	renderer, service, turn := progressFixture(t)
	ctx := context.Background()
	if err := renderer.Start(ctx, turn); err != nil {
		t.Fatal(err)
	}
	if err := renderer.Complete(ctx, turn, agentengine.TurnResult{Status: agentengine.TurnFailed, Error: &agentengine.TurnError{Message: "specific runtime failure"}}); err != nil {
		t.Fatal(err)
	}
	message, _ := progressMessage(t, service)
	metadata := message.Metadata["csgclaw"].(map[string]any)
	if metadata["error_detail"] != "specific runtime failure" || metadata["runtime_error"] != true {
		t.Fatalf("missing diagnostics: %+v", metadata)
	}
}

func TestOutputLimitKeepsPartialTextOutOfFinalReplies(t *testing.T) {
	renderer, service, turn := progressFixture(t)
	turn.Locale = "zh-CN"
	const partial = "下面我来写一个学生信息管理系统。"
	if err := renderer.Emit(t.Context(), turn, agentengine.TurnEvent{Kind: agentengine.TurnEventTextDelta, Text: partial}); err != nil {
		t.Fatal(err)
	}
	if err := renderer.Complete(t.Context(), turn, agentengine.TurnResult{
		Status: agentengine.TurnFailed,
		Output: partial,
		Error:  &agentengine.TurnError{Code: "output_token_limit", Message: "output truncated"},
	}); err != nil {
		t.Fatal(err)
	}
	msg, progress := progressMessage(t, service)
	if progress.Status != "failed" || !strings.Contains(progress.Error, "回答未完成") || !im.IsAgentActivityMessage(msg) || msg.Content != partial {
		t.Fatalf("expected partial text in a failed activity, got %q with progress %+v", msg.Content, progress)
	}
}

func TestTerminalReasonTakesPrecedenceOverAnEarlierModelFailure(t *testing.T) {
	renderer, service, turn := progressFixture(t)
	turn.Locale = "zh"
	record := diagnostics.New("").Begin(turn.RoomID, "source", "", turn.AgentID, string(turn.TurnID))
	record.Running()
	ctx := diagnostics.WithRecord(t.Context(), record)
	if err := renderer.Start(ctx, turn); err != nil {
		t.Fatal(err)
	}
	diagnostics.ReportModelRequest(ctx, diagnostics.ModelRequestStatus{
		State: "failed", RequestID: "previous", Category: "rate_limit", Source: "upstream", HTTPStatus: 429,
	})
	if err := renderer.Complete(ctx, turn, agentengine.TurnResult{
		Status: agentengine.TurnFailed, Error: &agentengine.TurnError{Code: "runtime_exited", Message: "process exited private-path", ExitCode: new(137)},
	}); err != nil {
		t.Fatal(err)
	}
	msg, progress := progressMessage(t, service)
	if progress.ModelRequest != nil || !strings.Contains(progress.Error, "退出码 137") || strings.Contains(progress.Error, "private-path") || msg.Metadata["csgclaw"].(map[string]any)["error_code"] != "runtime_exited" {
		t.Fatalf("unexpected terminal failure: %+v", progress)
	}
}

func TestProgressIncludesTheActualWorkerLimit(t *testing.T) {
	for _, tc := range []struct {
		code  agentengine.ErrorCode
		limit int64
		want  string
	}{
		{"turn_usage_limit", 8000000, "8000000 token 上限（含缓存输入）"},
		{"tool_limit_exceeded", 80, "80 次"},
		{"turn_timeout", 1800, "1800 秒"},
	} {
		renderer, service, turn := progressFixture(t)
		turn.Locale = "zh"
		if err := renderer.Start(t.Context(), turn); err != nil {
			t.Fatal(err)
		}
		if err := renderer.Complete(t.Context(), turn, agentengine.TurnResult{Status: agentengine.TurnFailed,
			Error: &agentengine.TurnError{Code: tc.code, Limit: tc.limit, Message: "internal"}}); err != nil {
			t.Fatal(err)
		}
		_, p := progressMessage(t, service)
		if !strings.Contains(p.Error, tc.want) || strings.Contains(p.Error, "internal") {
			t.Fatal(p.Error)
		}
	}
}

func TestProgressPreservesStructuredFailures(t *testing.T) {
	for _, tc := range []struct {
		code   agentengine.ErrorCode
		zh, en string
	}{
		{"context_length_exceeded", "本次内容超过模型容量，请拆分输入、检查模型容量设置或选择容量更大的模型。已有对话已保留。", "This request exceeds the model context capacity."},
		{"context_compaction_failed", "暂时无法整理对话，已有记录已保留。请重试或选择容量更大的模型。", "The conversation could not be compacted."},
		{"empty_agent_response", "智能体没有返回回答。", "The agent did not return an answer."},
		{"output_token_limit", "模型达到输出上限，回答未完成。", "The model reached its output limit before completing the answer."},
	} {
		for _, locale := range []string{"zh-CN", "en"} {
			for _, raw := range []string{"unexpected status 400: provider diagnostic", ""} {
				t.Run(string(tc.code)+"/"+locale+"/"+raw, func(t *testing.T) {
					renderer, service, turn := progressFixture(t)
					turn.Locale = locale
					ctx := context.Background()
					const thought = "Thinking about the task."
					if err := renderer.Emit(ctx, turn, agentengine.TurnEvent{Kind: agentengine.TurnEventThoughtDelta, Thought: thought}); err != nil {
						t.Fatal(err)
					}
					if err := renderer.Complete(ctx, turn, agentengine.TurnResult{Status: agentengine.TurnFailed, Error: &agentengine.TurnError{Code: tc.code, Message: raw}}); err != nil {
						t.Fatal(err)
					}
					msg, progress := progressMessage(t, service)
					want := tc.en
					if locale == "zh-CN" {
						want = tc.zh
					}
					meta := msg.Metadata["csgclaw"].(map[string]any)
					if progress.Status != "failed" || !strings.HasPrefix(progress.Error, want) || meta["error_code"] != string(tc.code) {
						t.Fatalf("lost structured failure: progress=%+v metadata=%+v", progress, meta)
					}
					if !im.IsAgentActivityMessage(msg) || msg.Content != "\u200b" || len(progress.Items) != 1 ||
						progress.Items[0].Kind != "reasoning" || progress.Items[0].Text != thought {
						t.Fatalf("failed turn should keep reasoning in progress without publishing an answer: content=%q items=%+v", msg.Content, progress.Items)
					}
					if raw != "" && (meta["error_detail"] != raw || strings.Contains(progress.Error, raw) || strings.Contains(msg.Content, raw)) {
						t.Fatal("raw diagnostics must remain in activity metadata only")
					}
				})
			}
		}
	}
}

func TestProgressContinuesSameMessageAcrossTool(t *testing.T) {
	for _, tc := range []struct {
		name, phase, text, want string
		snapshot                bool
	}{
		{"unknown suffix", "unknown", " answer", "Partial answer", false},
		{"final suffix", "final_answer", " answer", "Partial answer", false},
		{"unknown snapshot", "unknown", "Revised answer", "Revised answer", true},
		{"final snapshot", "final_answer", "Revised answer", "Revised answer", true},
		{"phase only", "final_answer", "", "Partial", false},
		{"confirmed commentary", "commentary", "", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			renderer, service, turn := progressFixture(t)
			for i, event := range []agentengine.TurnEvent{
				{Kind: agentengine.TurnEventTextDelta, ItemID: "message", Phase: "unknown", Text: "Partial"},
				{Kind: agentengine.TurnEventToolCallStart, Tool: &agentengine.ToolActivity{ID: "tool", Status: "started"}},
				{Kind: agentengine.TurnEventTextDelta, ItemID: "message", Phase: tc.phase, Text: tc.text, TextSnapshot: tc.snapshot},
				{Kind: agentengine.TurnEventToolCallStart, Tool: &agentengine.ToolActivity{ID: "second", Status: "started"}},
				{Kind: agentengine.TurnEventToolCallUpdate, Tool: &agentengine.ToolActivity{ID: "tool", Status: "completed"}},
				{Kind: agentengine.TurnEventToolCallUpdate, Tool: &agentengine.ToolActivity{ID: "second", Status: "failed"}},
			} {
				event.Sequence = uint64(i + 1)
				if err := renderer.Emit(t.Context(), turn, event); err != nil {
					t.Fatal(err)
				}
			}
			if err := renderer.Complete(t.Context(), turn, agentengine.TurnResult{Status: agentengine.TurnSucceeded}); err != nil {
				t.Fatal(err)
			}
			msg, progress := progressMessage(t, service)
			if tc.want == "" {
				if !im.IsAgentActivityMessage(msg) {
					t.Fatalf("commentary was promoted to the reply: %q", msg.Content)
				}
			} else if msg.Content != tc.want {
				t.Fatalf("answer = %q, want %q", msg.Content, tc.want)
			}
			items := progress.Items
			if tc.phase == "commentary" {
				if len(items) != 3 || items[0].Kind != "commentary" || items[0].Text != "Partial" {
					t.Fatalf("commentary = %+v", items)
				}
				items = items[1:]
			}
			if len(items) != 2 || items[0].ID != "tool" || items[0].Tool == nil || items[0].Tool.Status != "completed" || items[1].ID != "second" || items[1].Tool == nil || items[1].Tool.Status != "failed" {
				t.Fatalf("progress items = %+v", progress.Items)
			}
		})
	}
}

func TestProgressKeepsDistinctNativeMessagesSeparate(t *testing.T) {
	for _, withTool := range []bool{false, true} {
		for _, phase := range []string{"unknown", "final_answer"} {
			t.Run(fmt.Sprintf("tool=%t/phase=%s", withTool, phase), func(t *testing.T) {
				renderer, service, turn := progressFixture(t)
				const earlier = "The answer is 42. Verifying it."
				const answer = "The answer is 42."
				events := []agentengine.TurnEvent{{Kind: agentengine.TurnEventTextDelta, ItemID: "earlier", Phase: "unknown", Text: earlier}}
				if withTool {
					events = append(events, agentengine.TurnEvent{Kind: agentengine.TurnEventToolCallStart, Tool: &agentengine.ToolActivity{ID: "verify", Status: "started"}})
				}
				events = append(events, agentengine.TurnEvent{Kind: agentengine.TurnEventTextDelta, ItemID: "answer", Phase: phase, Text: answer})
				for i, event := range events {
					event.Sequence = uint64(i + 1)
					if err := renderer.Emit(t.Context(), turn, event); err != nil {
						t.Fatal(err)
					}
				}
				if err := renderer.Complete(t.Context(), turn, agentengine.TurnResult{Status: agentengine.TurnSucceeded, Output: earlier + answer}); err != nil {
					t.Fatal(err)
				}
				msg, progress := progressMessage(t, service)
				if msg.Content != answer || len(progress.Items) == 0 || progress.Items[0].Text != earlier {
					t.Fatalf("answer=%q progress=%+v", msg.Content, progress.Items)
				}
			})
		}
	}
}

func TestProgressPublishesFinalMessagesOnce(t *testing.T) {
	for _, fallback := range []string{"", "First answer. Second answer."} {
		for _, secondTool := range []bool{false, true} {
			t.Run(fmt.Sprintf("fallback=%t/secondTool=%t", fallback != "", secondTool), func(t *testing.T) {
				renderer, service, turn := progressFixture(t)
				events := []agentengine.TurnEvent{
					{Kind: agentengine.TurnEventTextDelta, ItemID: "first", Phase: "unknown", Text: "First answer."},
					{Kind: agentengine.TurnEventToolCallStart, Tool: &agentengine.ToolActivity{ID: "first-tool", Status: "started"}},
					{Kind: agentengine.TurnEventTextDelta, ItemID: "first", Phase: "final_answer"},
					{Kind: agentengine.TurnEventTextDelta, ItemID: "second", Phase: "unknown", Text: " Second draft."},
				}
				if secondTool {
					events = append(events, agentengine.TurnEvent{Kind: agentengine.TurnEventToolCallStart, Tool: &agentengine.ToolActivity{ID: "second-tool", Status: "started"}})
				}
				events = append(events,
					agentengine.TurnEvent{Kind: agentengine.TurnEventTextDelta, ItemID: "second", Phase: "final_answer", Text: " Second answer.", TextSnapshot: true},
					agentengine.TurnEvent{Kind: agentengine.TurnEventToolCallUpdate, Tool: &agentengine.ToolActivity{ID: "first-tool", Status: "completed"}},
				)
				for i, event := range events {
					event.Sequence = uint64(i + 1)
					if err := renderer.Emit(t.Context(), turn, event); err != nil {
						t.Fatal(err)
					}
				}
				if err := renderer.Complete(t.Context(), turn, agentengine.TurnResult{Status: agentengine.TurnSucceeded, Output: fallback}); err != nil {
					t.Fatal(err)
				}
				msg, progress := progressMessage(t, service)
				wantItems := 1
				if secondTool {
					wantItems++
				}
				if msg.Content != "First answer. Second answer." || len(progress.Items) != wantItems {
					t.Fatalf("answer=%q progress=%+v", msg.Content, progress.Items)
				}
				for _, item := range progress.Items {
					if item.Kind != "tool" || item.Tool == nil || (item.ID == "first-tool" && item.Tool.Status != "completed") || (item.ID == "second-tool" && item.Tool.Status != "interrupted") {
						t.Fatalf("progress item=%+v", item)
					}
				}
			})
		}
	}
}

func TestProgressAppliesSnapshotsToEachFinalMessage(t *testing.T) {
	for _, withTools := range []bool{false, true} {
		t.Run(fmt.Sprintf("tools=%t", withTools), func(t *testing.T) {
			renderer, service, turn := progressFixture(t)
			var events []agentengine.TurnEvent
			for _, id := range []string{"first", "second"} {
				events = append(events, agentengine.TurnEvent{Kind: agentengine.TurnEventTextDelta, ItemID: id, Phase: "final_answer", Text: "Draft."})
				if withTools {
					events = append(events, agentengine.TurnEvent{Kind: agentengine.TurnEventToolCallStart, Tool: &agentengine.ToolActivity{ID: id, Status: "started"}})
				}
			}
			events = append(events,
				agentengine.TurnEvent{Kind: agentengine.TurnEventTextDelta, ItemID: "first", Text: "First. ", TextSnapshot: true},
				agentengine.TurnEvent{Kind: agentengine.TurnEventTextDelta, ItemID: "second", Text: "Second.", TextSnapshot: true},
			)
			for i, event := range events {
				event.Sequence = uint64(i + 1)
				if err := renderer.Emit(t.Context(), turn, event); err != nil {
					t.Fatal(err)
				}
			}
			if err := renderer.Complete(t.Context(), turn, agentengine.TurnResult{Status: agentengine.TurnSucceeded}); err != nil {
				t.Fatal(err)
			}
			msg, progress := progressMessage(t, service)
			if msg.Content != "First. Second." {
				t.Fatalf("answer=%q", msg.Content)
			}
			for _, item := range progress.Items {
				if item.Kind != "tool" || item.Tool == nil || item.Tool.Status != "interrupted" {
					t.Fatalf("progress item=%+v", item)
				}
			}
		})
	}
}

func TestProgressRetainsConfirmedCommentaryUpdates(t *testing.T) {
	renderer, service, turn := progressFixture(t)
	for i, event := range []agentengine.TurnEvent{
		{Kind: agentengine.TurnEventTextDelta, ItemID: "comment", Phase: "unknown", Text: "Checking."},
		{Kind: agentengine.TurnEventToolCallStart, Tool: &agentengine.ToolActivity{ID: "check", Status: "started"}},
		{Kind: agentengine.TurnEventTextDelta, ItemID: "comment", Phase: "commentary", Text: "Checked.", TextSnapshot: true},
		{Kind: agentengine.TurnEventTextDelta, ItemID: "comment", Text: " Done."},
		{Kind: agentengine.TurnEventToolCallUpdate, Tool: &agentengine.ToolActivity{ID: "check", Status: "completed"}},
		{Kind: agentengine.TurnEventTextDelta, ItemID: "answer", Phase: "final_answer", Text: "Answer."},
	} {
		event.Sequence = uint64(i + 1)
		if err := renderer.Emit(t.Context(), turn, event); err != nil {
			t.Fatal(err)
		}
	}
	if err := renderer.Complete(t.Context(), turn, agentengine.TurnResult{Status: agentengine.TurnSucceeded, Output: "Answer."}); err != nil {
		t.Fatal(err)
	}
	msg, progress := progressMessage(t, service)
	if msg.Content != "Answer." || len(progress.Items) != 2 || progress.Items[0].Text != "Checked. Done." || progress.Items[1].Tool == nil || progress.Items[1].Tool.Status != "completed" {
		t.Fatalf("answer=%q progress=%+v", msg.Content, progress.Items)
	}
}

func TestProgressDoesNotRestoreClearedTextFromAnotherMessage(t *testing.T) {
	renderer, service, turn := progressFixture(t)
	for i, event := range []agentengine.TurnEvent{
		{Kind: agentengine.TurnEventTextDelta, ItemID: "earlier", Phase: "unknown", Text: "Checking."},
		{Kind: agentengine.TurnEventToolCallStart, Tool: &agentengine.ToolActivity{ID: "check", Status: "started"}},
		{Kind: agentengine.TurnEventTextDelta, ItemID: "answer", Phase: "unknown", Text: "Draft."},
		{Kind: agentengine.TurnEventTextDelta, ItemID: "answer", Phase: "final_answer", TextSnapshot: true},
	} {
		event.Sequence = uint64(i + 1)
		if err := renderer.Emit(t.Context(), turn, event); err != nil {
			t.Fatal(err)
		}
	}
	if err := renderer.Complete(t.Context(), turn, agentengine.TurnResult{Status: agentengine.TurnSucceeded, Output: "Checking."}); err != nil {
		t.Fatal(err)
	}
	msg, progress := progressMessage(t, service)
	if !im.IsAgentActivityMessage(msg) || len(progress.Items) != 2 || progress.Items[0].Text != "Checking." {
		t.Fatalf("message=%+v progress=%+v", msg, progress.Items)
	}
}

func TestProgressUsesRecoveredNativeMessages(t *testing.T) {
	for _, withTool := range []bool{false, true} {
		t.Run(fmt.Sprintf("tool=%t", withTool), func(t *testing.T) {
			renderer, service, turn := progressFixture(t)
			events := []agentengine.TurnEvent{{Kind: agentengine.TurnEventTextDelta, Text: "First part"}}
			if withTool {
				events = append(events, agentengine.TurnEvent{Kind: agentengine.TurnEventToolCallStart, Tool: &agentengine.ToolActivity{ID: "tool", Status: "started"}})
			}
			events = append(events, agentengine.TurnEvent{Kind: agentengine.TurnEventTextDelta, ItemID: "answer", Phase: "final_answer", Text: " and final part."})
			for i, event := range events {
				event.Sequence = uint64(i + 1)
				if err := renderer.Emit(t.Context(), turn, event); err != nil {
					t.Fatal(err)
				}
			}
			const answer = "First part and final part."
			if err := renderer.Complete(t.Context(), turn, agentengine.TurnResult{
				Status: agentengine.TurnSucceeded, Output: answer,
				RuntimeText: []agentengine.TurnEvent{{Kind: agentengine.TurnEventTextDelta, ItemID: "answer", Phase: "final_answer", Text: answer, TextSnapshot: true}},
			}); err != nil {
				t.Fatal(err)
			}
			msg, progress := progressMessage(t, service)
			if msg.Content != answer {
				t.Fatalf("answer=%q progress=%+v", msg.Content, progress.Items)
			}
			for _, item := range progress.Items {
				if item.Kind != "tool" || item.Tool == nil || item.Tool.Status != "interrupted" {
					t.Fatalf("progress item=%+v", item)
				}
			}
		})
	}
}

func TestProgressUsesCompletedNativePhases(t *testing.T) {
	renderer, service, turn := progressFixture(t)
	for i, event := range []agentengine.TurnEvent{
		{Kind: agentengine.TurnEventTextDelta, ItemID: "comment", Phase: "unknown", Text: "Checking."},
		{Kind: agentengine.TurnEventToolCallStart, Tool: &agentengine.ToolActivity{ID: "tool", Status: "started"}},
		{Kind: agentengine.TurnEventTextDelta, ItemID: "answer", Phase: "unknown", Text: "Draft."},
	} {
		event.Sequence = uint64(i + 1)
		if err := renderer.Emit(t.Context(), turn, event); err != nil {
			t.Fatal(err)
		}
	}
	if err := renderer.Complete(t.Context(), turn, agentengine.TurnResult{
		Status: agentengine.TurnSucceeded, Output: "Answer.",
		RuntimeText: []agentengine.TurnEvent{
			{Kind: agentengine.TurnEventTextDelta, ItemID: "comment", Phase: "commentary", Text: "Checked.", TextSnapshot: true},
			{Kind: agentengine.TurnEventTextDelta, ItemID: "answer", Phase: "final_answer", Text: "Answer.", TextSnapshot: true},
		},
	}); err != nil {
		t.Fatal(err)
	}
	msg, progress := progressMessage(t, service)
	if msg.Content != "Answer." || len(progress.Items) != 2 || progress.Items[0].Text != "Checked." || progress.Items[1].Tool == nil || progress.Items[1].Tool.Status != "interrupted" {
		t.Fatalf("answer=%q progress=%+v", msg.Content, progress.Items)
	}
}

func TestProgressContinuesUnidentifiedMessageWhenIDArrives(t *testing.T) {
	renderer, service, turn := progressFixture(t)
	for i, event := range []agentengine.TurnEvent{
		{Kind: agentengine.TurnEventTextDelta, Text: "First "},
		{Kind: agentengine.TurnEventTextDelta, ItemID: "answer", Phase: "final_answer", Text: "answer."},
	} {
		event.Sequence = uint64(i + 1)
		if err := renderer.Emit(t.Context(), turn, event); err != nil {
			t.Fatal(err)
		}
	}
	if err := renderer.Complete(t.Context(), turn, agentengine.TurnResult{Status: agentengine.TurnSucceeded}); err != nil {
		t.Fatal(err)
	}
	msg, progress := progressMessage(t, service)
	if msg.Content != "First answer." || len(progress.Items) != 0 {
		t.Fatalf("answer=%q progress=%+v", msg.Content, progress.Items)
	}
}

func TestProgressRetainsUnidentifiedCommentaryAtCompletion(t *testing.T) {
	renderer, service, turn := progressFixture(t)
	for i, event := range []agentengine.TurnEvent{
		{Kind: agentengine.TurnEventTextDelta, Phase: "commentary", Text: "Checking."},
		{Kind: agentengine.TurnEventTextDelta, ItemID: "answer", Phase: "final_answer", Text: "Answer."},
	} {
		event.Sequence = uint64(i + 1)
		if err := renderer.Emit(t.Context(), turn, event); err != nil {
			t.Fatal(err)
		}
	}
	if err := renderer.Complete(t.Context(), turn, agentengine.TurnResult{
		Status: agentengine.TurnSucceeded, Output: "Answer.",
		RuntimeText: []agentengine.TurnEvent{{Kind: agentengine.TurnEventTextDelta, ItemID: "answer", Phase: "final_answer", Text: "Answer.", TextSnapshot: true}},
	}); err != nil {
		t.Fatal(err)
	}
	msg, progress := progressMessage(t, service)
	if msg.Content != "Answer." || len(progress.Items) != 1 || progress.Items[0].Text != "Checking." {
		t.Fatalf("answer=%q progress=%+v", msg.Content, progress.Items)
	}
}

func TestProgressSilenceIsScopedToCollaboration(t *testing.T) {
	for _, tc := range []struct {
		name, chatType, taskID string
		autonomous, private    bool
	}{
		{name: "autonomous", chatType: "group", autonomous: true, private: true},
		{name: "on-demand task", chatType: "group", taskID: "task-1", private: true},
		{name: "direct", chatType: "direct"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			renderer, service, turn := progressFixture(t)
			turn.Autonomous = tc.autonomous
			turn.ChatType = tc.chatType
			turn.TaskID = tc.taskID
			ctx := context.Background()
			if err := renderer.Emit(ctx, turn, agentengine.TurnEvent{Kind: agentengine.TurnEventTextDelta, Sequence: 1, Text: roomtask.AutonomousSilence}); err != nil {
				t.Fatal(err)
			}
			if err := renderer.Complete(ctx, turn, agentengine.TurnResult{Status: agentengine.TurnSucceeded, Output: roomtask.AutonomousSilence}); err != nil {
				t.Fatal(err)
			}
			message, progress := progressMessage(t, service)
			if progress.Status != "succeeded" || im.IsAgentActivityMessage(message) != tc.private ||
				strings.Contains(message.Content, roomtask.AutonomousSilence) == tc.private {
				t.Fatalf("unexpected delivery (want activity=%v): %+v", tc.private, message)
			}
		})
	}
}

func TestAutonomousFinalReplyReturnsToConversation(t *testing.T) {
	for _, tc := range []struct {
		name, sent, answer string
		thread, private    bool
		recovered          bool
	}{
		{name: "peer without mention", answer: "🔧 Looks good"},
		{name: "status after claim", sent: "I will check", answer: "Finished checking"},
		{name: "already published", sent: "Done", answer: "Done", private: true},
		{name: "explicit silence", answer: roomtask.AutonomousSilence, private: true},
		{name: "waiting note followed by silence", answer: "No new attachments; waiting for the implementation.\n\n" + roomtask.AutonomousSilence, private: true},
		{name: "waiting in a thread", answer: "Waiting for the file.\n" + roomtask.AutonomousSilence, thread: true, private: true},
		{name: "waiting note recovered from runtime", answer: "Waiting for the file.\n" + roomtask.AutonomousSilence, private: true, recovered: true},
		{name: "marker quoted in a reply", answer: "Use the " + roomtask.AutonomousSilence + " marker."},
		{name: "marker in a code block", answer: "```xml\n" + roomtask.AutonomousSilence + "\n```"},
		{name: "thread reply without mention", answer: "In thread", thread: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			renderer, service, turn := progressFixture(t)
			peer, _, err := service.EnsureAgentUser(im.EnsureAgentUserRequest{ID: "peer", Name: "Peer", Role: "worker"})
			if err != nil {
				t.Fatal(err)
			}
			room, err := service.CreateRoom(im.CreateRoomRequest{Type: apitypes.RoomTypeAutonomous, Title: "Collaboration", CreatorID: "user", MemberIDs: []string{"agent", peer.ID}})
			if err != nil {
				t.Fatal(err)
			}
			turn.RoomID = room.ID
			turn.Autonomous = true
			request := im.CreateMessageRequest{RoomID: room.ID, SenderID: peer.ID, Content: "Could you review this?"}
			if tc.thread {
				root, err := service.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: "user", Content: "Review"})
				if err != nil {
					t.Fatal(err)
				}
				turn.ThreadRootID = root.ID
				request.RelatesTo = &im.MessageRelation{RelType: "m.thread", EventID: root.ID}
			}
			source, err := service.CreateMessage(request)
			if err != nil {
				t.Fatal(err)
			}
			turn.SourceMessageID = source.ID
			if err := renderer.Start(ctx, turn); err != nil {
				t.Fatal(err)
			}
			if tc.sent != "" {
				if _, err := service.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: "agent", Content: tc.sent, RelatesTo: request.RelatesTo}); err != nil {
					t.Fatal(err)
				}
			}
			if err := renderer.Emit(ctx, turn, agentengine.TurnEvent{Sequence: 1, Kind: agentengine.TurnEventTextDelta, Phase: "commentary", Text: "Checking"}); err != nil {
				t.Fatal(err)
			}
			result := agentengine.TurnResult{Status: agentengine.TurnSucceeded, Output: tc.answer}
			if tc.recovered {
				result.Output = ""
				result.RuntimeText = []agentengine.TurnEvent{{
					Kind: agentengine.TurnEventTextDelta, ItemID: "answer", Phase: "final_answer", Text: tc.answer, TextSnapshot: true,
				}}
			}
			for range 2 {
				if err := renderer.Complete(ctx, turn, result); err != nil {
					t.Fatal(err)
				}
			}
			page, err := service.PrepareUnread(room.ID, peer.ID, turn.ThreadRootID, 50, true)
			if err != nil {
				t.Fatal(err)
			}
			var delivered int
			for _, message := range page.Messages {
				if message.ID == finalMessageID(turn) {
					delivered++
					if message.Content != tc.answer {
						t.Fatalf("wrong reply: %q", message.Content)
					}
				}
			}
			want := 1
			if tc.private {
				want = 0
			}
			if delivered != want {
				t.Fatalf("final reply appears %d times in the peer inbox, want %d", delivered, want)
			}
		})
	}
}

func TestDirectSkillSearchPreservesBatchArguments(t *testing.T) {
	queries := []string{"产品需求文档", "用户研究", "市场分析", "客户访谈", strings.Repeat("竞品分析", 32)}
	args := map[string]any{"queries": queries, "ack_token": "fixture-secret"}
	for _, tc := range []struct {
		name    string
		title   string
		payload map[string]any
	}{
		{"codex", "skill_search", map[string]any{"tool": "skill_search", "arguments": args}},
		{"dsh", "Search", map[string]any{"rawInput": map[string]any{"tool": "skill_search", "server": "csgclaw", "arguments": args}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			details := progressTool(agentengine.ToolActivity{
				Title: tc.title, Payload: tc.payload, InputSummary: `{"queries":["truncated`,
			}, nil)
			var input struct {
				Queries   []string
				Arguments struct{ Queries []string }
			}
			if err := json.Unmarshal([]byte(details.Input), &input); err != nil {
				t.Fatal(err)
			}
			if input.Queries == nil {
				input.Queries = input.Arguments.Queries
			}
			if !slices.Equal(input.Queries, queries) || strings.Contains(details.Input, "fixture-secret") {
				t.Fatalf("unexpected batch details: %s", details.Input)
			}
		})
	}
}

func TestCollaborationToolDetailsKeepNativeArgumentsAndResults(t *testing.T) {
	for _, schema := range []string{"codex", "dsh"} {
		t.Run(schema, func(t *testing.T) {
			input := map[string]any{"query": strings.Repeat("I", 500), "ack_token": "[redacted]"}
			output := map[string]any{"text": strings.Repeat("O", 2000), "tail": "END"}
			payload := map[string]any{"arguments": input, "result": output}
			if schema == "dsh" {
				payload = map[string]any{"rawInput": input, "content": output}
			}
			tool := agentengine.ToolActivity{Kind: "mcp_tool_call", Title: "messages_read", Status: "completed", InputSummary: "short input", OutputSummary: "short output", Payload: payload}
			full := progressToolDetails(tool, nil, true)
			if !strings.Contains(full.Input, strings.Repeat("I", 500)) || !strings.Contains(full.Output, "END") || full.Truncated || full.DetailsVersion != 1 {
				t.Fatalf("lost full details: %+v", full)
			}
			direct := progressTool(tool, nil)
			if direct.Input != "short input" || direct.Output != "short output" || direct.DetailsVersion != 0 {
				t.Fatalf("single agent presentation changed: %+v", direct)
			}
			payload["result"] = map[string]any{"text": strings.Repeat("界", 30000)}
			delete(payload, "content")
			truncated := progressToolDetails(tool, nil, true)
			if !truncated.Truncated || len(truncated.Output) > 64<<10 || !utf8.ValidString(truncated.Output) {
				t.Fatal("missing safe truncation")
			}
		})
	}
}

func TestCollaborationDetailProtectsEmbeddedCredentialsWithoutLosingLongResults(t *testing.T) {
	text := `{"record_id":9007199254740993,"ack_token":"fixture-ack-secret","result":"` + strings.Repeat("A", 2048) + `"}`
	detail := progressDetailJSON(map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}})
	if strings.Contains(detail, "fixture-ack-secret") || !strings.Contains(detail, "[redacted]") || !strings.Contains(detail, "9007199254740993") || !strings.Contains(detail, strings.Repeat("A", 2048)) {
		t.Fatal("credential protection or full detail preservation failed")
	}
}

func TestScionTurnProgressNotifiesFinalAddressee(t *testing.T) {
	for _, tc := range []struct {
		name       string
		progress   bool
		persist    bool
		answer     string
		wantNotify bool
	}{
		{"direct reply", false, false, "@qa please review", true},
		{"transient progress", true, false, "@qa please review", true},
		{"persisted progress", true, true, "@qa please review", true},
		{"incidental mention", true, true, "Later @qa will check", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := im.NewService()
			for _, id := range []string{"dev", "qa"} {
				if _, _, err := s.EnsureAgentUser(im.EnsureAgentUserRequest{ID: id, Name: id, Role: "worker"}); err != nil {
					t.Fatal(err)
				}
			}
			room, err := s.CreateRoom(im.CreateRoomRequest{
				Title: "Scion", CreatorID: s.CurrentUserID(), Type: apitypes.RoomTypeScion,
				MemberIDs: []string{"dev", "qa"}, ScionRepository: "acme/demo", CoordinatorID: "dev",
			})
			if err != nil {
				t.Fatal(err)
			}
			root, err := s.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: s.CurrentUserID(), Content: "Review"})
			if err != nil {
				t.Fatal(err)
			}
			store, err := NewIMTranscriptStore(s, fixedParticipantResolver{item: apitypes.Participant{ID: "participant", ChannelUserRef: "dev"}}, nil)
			if err != nil {
				t.Fatal(err)
			}
			turn := channel.TurnContext{
				AgentID: "dev", RoomID: room.ID, ParticipantID: "participant", TurnID: "turn-scion-review",
				ConversationKey: "room", SourceMessageID: root.ID, ThreadRootID: root.ID, Autonomous: true,
			}
			progress := activity.TurnProgress{ID: string(turn.TurnID), Status: "running", Items: []activity.ProgressItem{}}
			if tc.progress {
				if err := store.DeliverTurnProgress(t.Context(), turn, progress, "", tc.persist, nil); err != nil {
					t.Fatal(err)
				}
			}
			progress.Status = "succeeded"
			if err := store.DeliverTurnProgress(t.Context(), turn, progress, tc.answer, true, nil); err != nil {
				t.Fatal(err)
			}
			_, notify, err := s.AdmitAutonomousNotification(room.ID, finalMessageID(turn), "qa")
			if err != nil {
				t.Fatal(err)
			}
			if notify != tc.wantNotify {
				t.Fatalf("notify qa = %t, want %t", notify, tc.wantNotify)
			}
		})
	}
}

func TestProgressDescribesWorkerExitAndKeepsDiagnosticFields(t *testing.T) {
	for _, tc := range []struct{ reason, status, zh, en string }{
		{"access_violation", "0xC0000005", "非法内存访问", "invalid memory access"},
		{"missing_dll", "0xC0000135", "动态链接库", "Windows DLL"},
		{"rust_panic", "101", "内部异常", "Rust panic"},
		{"allocation_failed", "SIGABRT", "内存分配失败", "memory allocation failed"},
		{"killed", "SIGKILL", "强制终止", "forcibly terminated"},
		{"stop_requested", "SIGTERM", "请求关闭", "requested a Codex shutdown"},
		{"protocol_closed", "SIGKILL", "通信中断", "Communication with Codex"},
		{"unknown", "137", "原因尚未确定", "unknown reason"},
	} {
		for _, locale := range []string{"zh", "en"} {
			t.Run(tc.reason+"/"+locale, func(t *testing.T) {
				renderer, service, turn := progressFixture(t)
				turn.Locale = locale
				if err := renderer.Start(t.Context(), turn); err != nil {
					t.Fatal(err)
				}
				details := &diagnostics.ProcessExit{Reason: tc.reason, Status: tc.status, PID: 2345, Version: "0.167.1", At: time.Now().UTC()}
				err := renderer.Complete(t.Context(), turn, agentengine.TurnResult{Status: agentengine.TurnFailed, Error: &agentengine.TurnError{Code: "runtime_exited", Message: "internal failure", RuntimeExit: details}})
				if err != nil {
					t.Fatal(err)
				}
				_, p := progressMessage(t, service)
				want := tc.zh
				if locale == "en" {
					want = tc.en
				}
				if p.RuntimeExit == nil || *p.RuntimeExit != *details || !strings.Contains(p.Error, want) || !strings.Contains(p.Error, tc.status) || strings.Contains(p.Error, "internal failure") {
					t.Fatalf("lost failure details: %+v", p)
				}
			})
		}
	}
}

func TestGatewayQueueDoesNotOverrideRetryOrLatestFailure(t *testing.T) {
	renderer, service, turn := progressFixture(t)
	record := diagnostics.New("").Begin(turn.RoomID, "source", "", turn.AgentID, string(turn.TurnID))
	ctx := diagnostics.WithRecord(t.Context(), record)
	if err := renderer.Start(ctx, turn); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct{ id, state, want string }{
		{"request", "queued", "queued"}, {"other", "dispatched", "queued"}, {"request", "dispatched", ""},
		{"request", "retrying", "retrying"}, {"other", "queued", "retrying"}, {"other", "failed", "failed"}, {"request", "dispatched", "failed"},
	} {
		diagnostics.ReportModelRequest(ctx, diagnostics.ModelRequestStatus{RequestID: step.id, State: step.state, Category: "gateway_queue", Source: "client"})
		_, progress := progressMessage(t, service)
		got := ""
		if progress.ModelRequest != nil {
			got = progress.ModelRequest.State
		}
		if got != step.want {
			t.Fatalf("after %s %s got %s want %s", step.id, step.state, got, step.want)
		}
	}
	if err := renderer.Complete(ctx, turn, agentengine.TurnResult{Status: agentengine.TurnFailed}); err != nil {
		t.Fatal(err)
	}
}

func TestClearedCommentaryDoesNotLeaveEmptyProgress(t *testing.T) {
	renderer, service, turn := progressFixture(t)
	ctx := t.Context()
	for _, event := range []agentengine.TurnEvent{
		{Kind: agentengine.TurnEventTextDelta, ItemID: "partial", Phase: "commentary", Text: "Checking"},
		{Kind: agentengine.TurnEventToolCallStart, Tool: &agentengine.ToolActivity{ID: "tool", Status: "started"}},
		{Kind: agentengine.TurnEventTextDelta, ItemID: "partial", TextSnapshot: true},
	} {
		if err := renderer.Emit(ctx, turn, event); err != nil {
			t.Fatal(err)
		}
	}
	_, progress := progressMessage(t, service)
	if len(progress.Items) != 1 || progress.Items[0].Tool == nil {
		t.Fatalf("live items: %+v", progress.Items)
	}
	if err := renderer.Emit(ctx, turn, agentengine.TurnEvent{Kind: agentengine.TurnEventToolCallUpdate, Tool: &agentengine.ToolActivity{ID: "tool", Status: "completed"}}); err != nil {
		t.Fatal(err)
	}
	if err := renderer.Complete(ctx, turn, agentengine.TurnResult{Status: agentengine.TurnSucceeded, Output: "Done"}); err != nil {
		t.Fatal(err)
	}
	_, progress = progressMessage(t, service)
	if len(progress.Items) != 1 || progress.Items[0].Tool == nil || progress.Items[0].Tool.Status != "completed" {
		t.Fatalf("final items: %+v", progress.Items)
	}
}
