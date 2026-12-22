package delivery

import (
	"context"
	"testing"

	"csgclaw/internal/activity"
	"csgclaw/internal/agentengine"
	"csgclaw/internal/agentengine/contract"
	"csgclaw/internal/channel"
)

type recordingStore struct {
	messages   []deliveredMessage
	activities int
}

type videoRecordingStore struct {
	recordingStore
	tasks []contract.VideoGenerationTask
}

func (s *videoRecordingStore) DeliverVideoGeneration(_ context.Context, _ channel.TurnContext, task contract.VideoGenerationTask) error {
	s.tasks = append(s.tasks, task)
	return nil
}

func TestTranscriptRendererDeliversVideoEventsAfterTurnCompletes(t *testing.T) {
	store := &videoRecordingStore{}
	renderer := NewTranscriptRenderer(store)
	turn := channel.TurnContext{RoomID: "room-video", SourceMessageID: "message-video", TurnID: "turn-video"}
	if err := renderer.Complete(context.Background(), turn, agentengine.TurnResult{Status: agentengine.TurnSucceeded}); err != nil {
		t.Fatal(err)
	}
	for sequence, state := range []string{"generating", "completed"} {
		event := agentengine.TurnEvent{Kind: agentengine.TurnEventOutputItem, Sequence: uint64(sequence + 1), Output: &agentengine.OutputItem{Kind: contract.OutputItemVideoGeneration, Payload: contract.VideoGenerationTask{ID: "video-1", State: state}}}
		if err := renderer.Emit(context.Background(), turn, event); err != nil {
			t.Fatal(err)
		}
	}
	if len(store.tasks) != 2 || store.tasks[0].State != "generating" || store.tasks[1].State != "completed" {
		t.Fatalf("late video tasks = %#v", store.tasks)
	}
}

func TestTranscriptRendererPreservesStructuredQuestionText(t *testing.T) {
	for _, text := range []string{"## Step 1\n\nChoose the workflow branch.", "## 交互式输出演示 - 第 2/3 步\n\n请配置验证方式。", ""} {
		t.Run(text, func(t *testing.T) {
			store := &recordingStore{}
			renderer := NewTranscriptRenderer(store)
			turn := channel.TurnContext{RoomID: "room-demo", SourceMessageID: "message-demo"}
			for _, event := range []agentengine.TurnEvent{
				{Kind: agentengine.TurnEventTextDelta, Text: "Earlier model commentary."},
				{Kind: agentengine.TurnEventOutputItem, Text: text, Output: &agentengine.OutputItem{
					Kind:    agentengine.OutputItemRequestUserInput,
					Payload: activity.RequestUserInputArgs{Questions: []activity.RequestUserInputQuestion{{ID: "demo_kind", Header: "Demo", Question: "Which workflow?"}}},
				}},
				{Kind: agentengine.TurnEventOutputItem, Output: &agentengine.OutputItem{
					Kind:    agentengine.OutputItemResourceLink,
					Payload: activity.ResourceLink{Type: "resource_link", Name: "docs", URI: "https://example.com/docs"},
				}},
			} {
				if err := renderer.Emit(context.Background(), turn, event); err != nil {
					t.Fatal(err)
				}
			}
			if err := renderer.Complete(context.Background(), turn, agentengine.TurnResult{Status: agentengine.TurnSucceeded}); err != nil {
				t.Fatal(err)
			}
			want := text
			if want == "" {
				want = "Earlier model commentary."
			}
			want += "\n\nLinks\n- [docs](<https://example.com/docs>)"
			if len(store.messages) != 1 || store.messages[0].text != want {
				t.Fatalf("messages = %+v, want %q", store.messages, want)
			}
		})
	}
}

type deliveredMessage struct {
	turn channel.TurnContext
	text string
}

func (s *recordingStore) DeliverMessage(_ context.Context, turn channel.TurnContext, text string) error {
	s.messages = append(s.messages, deliveredMessage{turn: turn, text: text})
	return nil
}

func (s *recordingStore) DeliverActivity(_ context.Context, _ channel.TurnContext, _ agentengine.TurnEvent) error {
	s.activities++
	return nil
}

func TestTranscriptRendererWritesFinalTextAndSkipsCanceled(t *testing.T) {
	store := &recordingStore{}
	renderer := NewTranscriptRenderer(store)
	turn := channel.TurnContext{RoomID: "room-1", SourceMessageID: "m1"}

	if err := renderer.Emit(context.Background(), turn, agentengine.TurnEvent{Kind: agentengine.TurnEventTextDelta, Text: "hel"}); err != nil {
		t.Fatalf("Emit() error = %v", err)
	}
	if err := renderer.Emit(context.Background(), turn, agentengine.TurnEvent{Kind: agentengine.TurnEventTextDelta, Text: "lo"}); err != nil {
		t.Fatalf("Emit() error = %v", err)
	}
	if err := renderer.Emit(context.Background(), turn, agentengine.TurnEvent{Kind: agentengine.TurnEventToolCallStart}); err != nil {
		t.Fatalf("Emit tool error = %v", err)
	}
	if err := renderer.Complete(context.Background(), turn, agentengine.TurnResult{Status: agentengine.TurnSucceeded}); err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	if store.activities != 1 || len(store.messages) != 1 || store.messages[0].text != "hello" {
		t.Fatalf("store = %+v", store)
	}

	if err := renderer.Complete(context.Background(), turn, agentengine.TurnResult{Status: agentengine.TurnCanceled}); err != nil {
		t.Fatalf("canceled Complete() error = %v", err)
	}
	if len(store.messages) != 1 {
		t.Fatalf("canceled turn wrote transcript: %+v", store.messages)
	}

	if err := renderer.Complete(context.Background(), turn, agentengine.TurnResult{
		Status: agentengine.TurnFailed,
		Error:  &agentengine.TurnError{Message: "runtime exploded"},
	}); err != nil {
		t.Fatalf("failed Complete() error = %v", err)
	}
	if len(store.messages) != 2 || store.messages[1].text != "runtime exploded" {
		t.Fatalf("failed transcript = %+v", store.messages)
	}
}

func TestTranscriptRendererIsolatesInterleavedTurns(t *testing.T) {
	store := &recordingStore{}
	renderer := NewTranscriptRenderer(store)
	first := channel.TurnContext{
		BindingID:       "binding-1",
		AgentID:         "agent-1",
		SourceMessageID: "message-1",
		ConversationKey: "conversation-1",
		TurnID:          "turn-1",
	}
	second := channel.TurnContext{
		BindingID:       "binding-2",
		AgentID:         "agent-2",
		SourceMessageID: "message-2",
		ConversationKey: "conversation-2",
		TurnID:          "turn-2",
	}

	for _, item := range []struct {
		turn channel.TurnContext
		text string
	}{
		{turn: first, text: "first "},
		{turn: second, text: "second "},
		{turn: first, text: "answer"},
		{turn: second, text: "answer"},
	} {
		if err := renderer.Emit(context.Background(), item.turn, agentengine.TurnEvent{
			Kind: agentengine.TurnEventTextDelta,
			Text: item.text,
		}); err != nil {
			t.Fatalf("Emit() error = %v", err)
		}
	}

	if err := renderer.Complete(context.Background(), first, agentengine.TurnResult{Status: agentengine.TurnSucceeded}); err != nil {
		t.Fatalf("first Complete() error = %v", err)
	}
	if err := renderer.Complete(context.Background(), second, agentengine.TurnResult{Status: agentengine.TurnSucceeded}); err != nil {
		t.Fatalf("second Complete() error = %v", err)
	}

	if len(store.messages) != 2 {
		t.Fatalf("messages = %+v, want two isolated results", store.messages)
	}
	if store.messages[0].turn.TurnID != first.TurnID || store.messages[0].text != "first answer" {
		t.Fatalf("first message = %+v", store.messages[0])
	}
	if store.messages[1].turn.TurnID != second.TurnID || store.messages[1].text != "second answer" {
		t.Fatalf("second message = %+v", store.messages[1])
	}
}

func TestTranscriptRendererExcludesThoughtsFromChatTranscript(t *testing.T) {
	store := &recordingStore{}
	renderer := NewTranscriptRenderer(store)
	turn := channel.TurnContext{TurnID: "turn-thought", SourceMessageID: "message-thought"}

	if err := renderer.Emit(context.Background(), turn, agentengine.TurnEvent{
		Kind: agentengine.TurnEventThoughtDelta, Thought: "internal reasoning",
	}); err != nil {
		t.Fatalf("thought Emit() error = %v", err)
	}
	if err := renderer.Emit(context.Background(), turn, agentengine.TurnEvent{
		Kind: agentengine.TurnEventTextDelta, Text: "final answer",
	}); err != nil {
		t.Fatalf("text Emit() error = %v", err)
	}
	if err := renderer.Complete(context.Background(), turn, agentengine.TurnResult{Status: agentengine.TurnSucceeded}); err != nil {
		t.Fatalf("Complete() error = %v", err)
	}
	if len(store.messages) != 1 || store.messages[0].text != "final answer" {
		t.Fatalf("messages = %#v, want final answer only", store.messages)
	}
}

func TestTranscriptRendererOffersTitleOnlyAfterSuccessfulDelivery(t *testing.T) {
	for _, tt := range []struct {
		name   string
		result agentengine.TurnResult
		want   bool
	}{
		{name: "answered", result: agentengine.TurnResult{Status: agentengine.TurnSucceeded, Output: "Final answer"}, want: true},
		{name: "failed", result: agentengine.TurnResult{Status: agentengine.TurnFailed}},
		{name: "canceled", result: agentengine.TurnResult{Status: agentengine.TurnCanceled}},
		{name: "empty", result: agentengine.TurnResult{Status: agentengine.TurnSucceeded}},
		{name: "waiting", result: agentengine.TurnResult{Status: agentengine.TurnSucceeded, Output: "Please confirm",
			Interactions: []agentengine.InteractionRequest{{ID: "question", Kind: agentengine.InteractionUserInput}}}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			store := &recordingStore{}
			called := false
			renderer := NewTranscriptRenderer(store, WithTaskTitleCallback(func(turn channel.TurnContext, answer string) {
				called = true
				if len(store.messages) != 1 || turn.SourceMessageID != "question" || answer != tt.result.Output {
					t.Fatalf("callback saw %d messages, source %q, answer %q", len(store.messages), turn.SourceMessageID, answer)
				}
			}))
			if err := renderer.Complete(context.Background(), channel.TurnContext{AgentTurn: true, RoomID: "room", SourceMessageID: "question"}, tt.result); err != nil {
				t.Fatal(err)
			}
			if called != tt.want {
				t.Fatalf("title callback called = %v, want %v", called, tt.want)
			}
		})
	}
}

func TestLocalFileLinksAfterStreaming(t *testing.T) {
	store := &recordingStore{}
	renderer := NewTranscriptRenderer(store)
	turn := channel.TurnContext{RoomID: "room", SourceMessageID: "message"}
	if err := renderer.Emit(context.Background(), turn, agentengine.TurnEvent{Kind: agentengine.TurnEventTextDelta, Text: "Done"}); err != nil {
		t.Fatal(err)
	}
	path := "docs/合同 (1)#.docx"
	if err := renderer.Complete(context.Background(), turn, agentengine.TurnResult{Status: agentengine.TurnSucceeded, Output: "Done", WorkspacePaths: []string{path, path}}); err != nil {
		t.Fatal(err)
	}
	if len(store.messages) != 1 || store.messages[0].text != "Done\n\n[合同 (1)#.docx](./docs/%E5%90%88%E5%90%8C%20%281%29%23.docx)" {
		t.Fatalf("messages=%+v", store.messages)
	}
}
