package interaction

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"csgclaw/internal/activity"
	"csgclaw/internal/agentengine"
	"csgclaw/internal/agentengine/contract"
	"csgclaw/internal/agentengine/enginetest"
	"csgclaw/internal/apitypes"
	"csgclaw/internal/channel"
)

type staticParticipants struct{}

func (staticParticipants) Get(_ string, id string) (apitypes.Participant, bool) {
	return apitypes.Participant{ID: id, ChannelUserRef: "user-" + id}, true
}

func detachedFixture(t *testing.T) (*Coordinator, agentengine.Interface, channel.TurnContext, agentengine.InteractionRequest) {
	t.Helper()
	engine := enginetest.NewMemoryClient(agentengine.Agent{ID: "agent-1", Spec: agentengine.AgentSpec{Name: "worker", Runtime: agentengine.RuntimeSpec{Adapter: "codex"}}, Status: agentengine.AgentStatus{State: agentengine.AgentStateRunning, Ready: true}})
	engine.SetTurnBehavior(func(ctx context.Context, _ string, _ agentengine.TurnRequest, sink agentengine.EventSink) agentengine.TurnResult {
		err := sink.Emit(ctx, agentengine.TurnEvent{Kind: agentengine.TurnEventOutputItem, Output: &agentengine.OutputItem{Kind: agentengine.OutputItemRequestUserInput, Payload: activity.RequestUserInputArgs{Questions: []activity.RequestUserInputQuestion{{ID: "choice", Header: "Choice", Question: "Continue?", IsOther: true}}}}})
		if err != nil {
			t.Fatal(err)
		}
		return agentengine.TurnResult{Status: agentengine.TurnSucceeded, Dispatched: true}
	})
	turn := channel.TurnContext{AgentID: "agent-1", BindingID: "binding-1", ParticipantID: "participant-1", RoomID: "room-1", SourceMessageID: "message-1", ConversationKey: "conversation-1", TurnID: "turn-1"}
	result := engine.Conversations(turn.AgentID).Run(context.Background(), agentengine.TurnRequest{ID: turn.TurnID, ConversationKey: turn.ConversationKey, Interaction: agentengine.InteractionResolve, Input: []agentengine.InputPart{{Kind: agentengine.InputPartText, Text: "question"}}}, nil)
	if len(result.Interactions) != 1 {
		t.Fatalf("Run=%+v, want Engine-owned detached question", result)
	}
	coordinator := NewCoordinator(engine, staticParticipants{})
	request, err := coordinator.Bind(turn, result.Interactions[0])
	if err != nil {
		t.Fatal(err)
	}
	return coordinator, engine, turn, request
}

func TestDetachedAnswerResolvesThroughEngine(t *testing.T) {
	coordinator, engine, turn, request := detachedFixture(t)
	calls := 0
	response := activity.UserInputResponseRequest{Channel: "csgclaw", RoomID: turn.RoomID, ActivityID: request.ID, ResponderID: "user-admin", Response: activity.RequestUserInputResponse{Answers: map[string]activity.RequestUserInputAnswer{"choice": {Answers: []string{"user_note: continue"}}}}, RecordTranscript: func(_ context.Context, snapshot activity.UserInputSnapshot) error {
		calls++
		if snapshot.RoomID != turn.RoomID || snapshot.RequesterID != "user-participant-1" {
			t.Fatalf("unbound transcript: %+v", snapshot)
		}
		return nil
	}}
	snapshot, err := coordinator.Respond(context.Background(), response)
	if err != nil || snapshot.Status != activity.UserInputStatusAnswered {
		t.Fatalf("Respond=(%+v,%v)", snapshot, err)
	}
	stored, err := engine.Conversations(turn.AgentID).GetInteraction(context.Background(), turn.ConversationKey, request.ID)
	if err != nil || stored.Payload.(activity.UserInputSnapshot).Status != activity.UserInputStatusAnswered {
		t.Fatalf("Engine did not receive resolution: %+v %v", stored, err)
	}
	if _, err := coordinator.Respond(context.Background(), response); !errors.Is(err, activity.ErrUserInputAlreadyResolved) {
		t.Fatalf("duplicate=%v", err)
	}
	if calls != 1 {
		t.Fatalf("transcript calls=%d", calls)
	}
}

func TestDetachedTranscriptFailureLeavesEngineRequestPending(t *testing.T) {
	coordinator, engine, turn, request := detachedFixture(t)
	_, err := coordinator.Respond(context.Background(), activity.UserInputResponseRequest{Channel: "csgclaw", RoomID: turn.RoomID, ActivityID: request.ID, ResponderID: "user-admin", Response: activity.RequestUserInputResponse{Answers: map[string]activity.RequestUserInputAnswer{"choice": {Answers: []string{"user_note: continue"}}}}, RecordTranscript: func(context.Context, activity.UserInputSnapshot) error { return errors.New("store unavailable") }})
	if err == nil || !strings.Contains(err.Error(), "store unavailable") {
		t.Fatalf("error=%v", err)
	}
	item, _ := engine.Conversations(turn.AgentID).GetInteraction(context.Background(), turn.ConversationKey, request.ID)
	if item.Payload.(activity.UserInputSnapshot).Status != activity.UserInputStatusPending {
		t.Fatalf("not pending: %+v", item)
	}
}

type taskContinuationRecorder struct {
	events []channel.Event
}

func (r *taskContinuationRecorder) Submit(_ channel.Binding, event channel.Event) error {
	r.events = append(r.events, event)
	return nil
}

func (*taskContinuationRecorder) IsCurrent(channel.BindingID, agentengine.ConversationKey, string) bool {
	return true
}

func TestDetachedContinuationRetainsTaskSessionAfterEngineRefactor(t *testing.T) {
	c, _, turn, request := detachedFixture(t)
	turn.TaskID = "task-2"
	turn.ScheduledSourceID = "agent-task-task-scheduled-run-1-created"
	if _, err := c.Bind(turn, request); err != nil {
		t.Fatal(err)
	}
	recorder := &taskContinuationRecorder{}
	c.SetSubmitter(recorder)
	event := agentengine.TurnEvent{Activity: &agentengine.ActivityUpdate{
		ID: request.ID, Kind: string(activity.RuntimeEventUserInputResolved),
		Payload: activity.UserInputSnapshot{Status: activity.UserInputStatusAnswered},
	}}
	c.Observe(turn, event)
	c.Observe(turn, event)
	if len(recorder.events) != 1 {
		t.Fatalf("continuations = %d, want exactly one", len(recorder.events))
	}
	if got := recorder.events[0]; got.TaskID != turn.TaskID || got.RoomID != turn.RoomID || got.ScheduledSourceID != turn.ScheduledSourceID {
		t.Fatalf("continuation lost task/room identity: %+v", got)
	}
}

type failingContinuationSubmitter struct {
	attempts atomic.Int32
	accepted chan channel.Event
}

func (s *failingContinuationSubmitter) Submit(_ channel.Binding, event channel.Event) error {
	if s.attempts.Add(1) == 1 {
		return errors.New("temporary failure")
	}
	s.accepted <- event
	return nil
}
func (*failingContinuationSubmitter) IsCurrent(channel.BindingID, agentengine.ConversationKey, string) bool {
	return true
}

func TestDetachedContinuationRetriesSubmissionAndDeduplicatesNotifications(t *testing.T) {
	c, _, turn, request := detachedFixture(t)
	submitter := &failingContinuationSubmitter{accepted: make(chan channel.Event, 2)}
	c.SetSubmitter(submitter)
	event := agentengine.TurnEvent{Activity: &agentengine.ActivityUpdate{ID: request.ID, Kind: string(activity.RuntimeEventUserInputResolved), Payload: activity.UserInputSnapshot{Status: activity.UserInputStatusAnswered}}}
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); c.Observe(turn, event) }()
	}
	wg.Wait()
	select {
	case got := <-submitter.accepted:
		if got.MessageID != "structured-user-input-"+request.ID {
			t.Fatalf("continuation = %+v", got)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("continuation was not retried")
	}
	if attempts := submitter.attempts.Load(); attempts != 2 {
		t.Fatalf("attempts = %d, want 2", attempts)
	}
	select {
	case duplicate := <-submitter.accepted:
		t.Fatalf("duplicate continuation: %+v", duplicate)
	default:
	}
}

type persistedSubmitter struct{ events chan channel.Event }

func (s *persistedSubmitter) Submit(_ channel.Binding, event channel.Event) error {
	select {
	case s.events <- event:
	default:
	}
	return nil
}
func (*persistedSubmitter) IsCurrent(channel.BindingID, agentengine.ConversationKey, string) bool {
	return true
}

func TestScheduledInteractionAndOutboxRecoverAcrossRestart(t *testing.T) {
	_, engine, turn, request := detachedFixture(t)
	turn.ScheduledSourceID = "agent-task-task-scheduled-run-1-created"
	path := filepath.Join(t.TempDir(), "interactions.json")
	c1 := NewCoordinator(engine, staticParticipants{})
	if err := c1.ConfigurePersistence(path); err != nil {
		t.Fatal(err)
	}
	if _, err := c1.Bind(turn, request); err != nil {
		t.Fatal(err)
	}
	c1.Close()
	newEngine := enginetest.NewMemoryClient(agentengine.Agent{ID: turn.AgentID, Spec: agentengine.AgentSpec{Name: "worker", Runtime: agentengine.RuntimeSpec{Adapter: "codex"}}, Status: agentengine.AgentStatus{State: agentengine.AgentStateRunning, Ready: true}})
	c2 := NewCoordinator(newEngine, staticParticipants{})
	if err := c2.ConfigurePersistence(path); err != nil {
		t.Fatal(err)
	}
	if got, ok := c2.Get(request.ID); !ok || got.Status != activity.UserInputStatusPending {
		t.Fatalf("restored question: %+v, %t", got, ok)
	}
	c2.SetScheduledWaitRecovery(func(string, string, string, string) error { return nil })
	volatileQueue := &persistedSubmitter{events: make(chan channel.Event, 1)}
	c2.SetSubmitter(volatileQueue)
	response := activity.UserInputResponseRequest{Channel: "csgclaw", RoomID: turn.RoomID, ActivityID: request.ID, ResponderID: "user-admin", Response: activity.RequestUserInputResponse{Answers: map[string]activity.RequestUserInputAnswer{"choice": {Answers: []string{"user_note: proceed"}}}}}
	var succeeded atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := c2.Respond(t.Context(), response)
			if err == nil {
				succeeded.Add(1)
			} else if !errors.Is(err, activity.ErrUserInputAlreadyResolved) {
				t.Errorf("respond: %v", err)
			}
		}()
	}
	wg.Wait()
	if succeeded.Load() != 1 {
		t.Fatalf("accepted answers = %d", succeeded.Load())
	}
	select {
	case <-volatileQueue.events:
	case <-time.After(3 * time.Second):
		t.Fatal("continuation was not enqueued")
	}
	// The queue accepted the event but the worker has not acknowledged it.
	// A process restart must replay it rather than treating enqueue as durable.
	c2.Close()
	c3 := NewCoordinator(newEngine, staticParticipants{})
	if err := c3.ConfigurePersistence(path); err != nil {
		t.Fatal(err)
	}
	c3.SetScheduledWaitRecovery(func(string, string, string, string) error { return nil })
	submitter := &persistedSubmitter{events: make(chan channel.Event, 4)}
	c3.SetSubmitter(submitter)
	select {
	case event := <-submitter.events:
		if event.ScheduledSourceID != turn.ScheduledSourceID || !strings.Contains(event.Text, "proceed") {
			t.Fatalf("restored continuation: %+v", event)
		}
		if err := c3.AcknowledgeContinuation(event.MessageID); err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("persisted continuation was not replayed")
	}
	c3.Close()
	c4 := NewCoordinator(newEngine, staticParticipants{})
	defer c4.Close()
	if err := c4.ConfigurePersistence(path); err != nil {
		t.Fatal(err)
	}
	submitter2 := &persistedSubmitter{events: make(chan channel.Event, 1)}
	c4.SetSubmitter(submitter2)
	select {
	case got := <-submitter2.events:
		t.Fatalf("acknowledged continuation replayed: %+v", got)
	case <-time.After(100 * time.Millisecond):
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("permissions = %o", info.Mode().Perm())
	}
}

func TestPersistedScheduledInteractionDoesNotStoreSecretAnswer(t *testing.T) {
	_, engine, turn, _ := detachedFixture(t)
	turn.ScheduledSourceID = "agent-task-task-scheduled-run-1-created"
	path := filepath.Join(t.TempDir(), "interactions.json")
	c := NewCoordinator(engine, staticParticipants{})
	defer c.Close()
	if err := c.ConfigurePersistence(path); err != nil {
		t.Fatal(err)
	}
	snapshot := activity.UserInputSnapshot{ID: "question-secret", Status: activity.UserInputStatusPending, Questions: []activity.UserInputQuestionSnapshot{{ID: "secret", Header: "Secret", Question: "Enter value", IsSecret: true}}}
	c.mu.Lock()
	c.routes[snapshot.ID] = route{turn: turn, detached: true, snapshot: &snapshot}
	if err := c.saveRoutesLocked(); err != nil {
		c.mu.Unlock()
		t.Fatal(err)
	}
	c.mu.Unlock()
	_, err := c.Respond(t.Context(), activity.UserInputResponseRequest{Channel: "csgclaw", RoomID: turn.RoomID, ActivityID: snapshot.ID, ResponderID: "user-admin", Response: activity.RequestUserInputResponse{Answers: map[string]activity.RequestUserInputAnswer{"secret": {Answers: []string{"user_note: sensitive-test-value"}}}}})
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "sensitive-test-value") {
		t.Fatal("secret answer persisted")
	}
}

func TestCanceledScheduledQuestionStaysCanceledAfterRestart(t *testing.T) {
	_, engine, turn, request := detachedFixture(t)
	turn.ScheduledSourceID = "agent-task-task-scheduled-run-1-created"
	path := filepath.Join(t.TempDir(), "interactions.json")
	c := NewCoordinator(engine, staticParticipants{})
	if err := c.ConfigurePersistence(path); err != nil {
		t.Fatal(err)
	}
	bound, err := c.Bind(turn, request)
	if err != nil {
		t.Fatal(err)
	}
	snapshot := bound.Payload.(activity.UserInputSnapshot)
	snapshot.Status = activity.UserInputStatusInterrupted
	c.Observe(turn, agentengine.TurnEvent{Activity: &agentengine.ActivityUpdate{ID: request.ID, Kind: string(activity.RuntimeEventUserInputResolved), Payload: snapshot}})
	c.Close()
	restarted := NewCoordinator(engine, staticParticipants{})
	defer restarted.Close()
	if err := restarted.ConfigurePersistence(path); err != nil {
		t.Fatal(err)
	}
	got, ok := restarted.Get(request.ID)
	if !ok || got.Status != activity.UserInputStatusInterrupted {
		t.Fatalf("restored status = %+v %t", got, ok)
	}
	_, err = restarted.Respond(t.Context(), activity.UserInputResponseRequest{Channel: "csgclaw", RoomID: turn.RoomID, ActivityID: request.ID, ResponderID: "user-admin"})
	if !errors.Is(err, activity.ErrUserInputGone) {
		t.Fatalf("respond to canceled question: %v", err)
	}
}

func TestPersistedScheduledAnswerUpdatesLiveEngine(t *testing.T) {
	_, engine, turn, request := detachedFixture(t)
	turn.ScheduledSourceID = "agent-task-task-scheduled-run-1-created"
	c := NewCoordinator(engine, staticParticipants{})
	defer c.Close()
	if err := c.ConfigurePersistence(filepath.Join(t.TempDir(), "interactions.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Bind(turn, request); err != nil {
		t.Fatal(err)
	}
	_, err := c.Respond(t.Context(), activity.UserInputResponseRequest{Channel: "csgclaw", RoomID: turn.RoomID, ActivityID: request.ID, ResponderID: "user-admin", Response: activity.RequestUserInputResponse{Answers: map[string]activity.RequestUserInputAnswer{"choice": {Answers: []string{"user_note: proceed"}}}}})
	if err != nil {
		t.Fatal(err)
	}
	got, err := engine.Conversations(turn.AgentID).GetInteraction(t.Context(), turn.ConversationKey, request.ID)
	if err != nil || got.Payload.(activity.UserInputSnapshot).Status != activity.UserInputStatusAnswered {
		t.Fatalf("engine interaction: %+v %v", got, err)
	}
}

func TestVideoFeedbackContinuationRetainsRoomAndTask(t *testing.T) {
	c, _, turn, _ := detachedFixture(t)
	turn.TaskID = "task-2"
	recorder := &taskContinuationRecorder{}
	c.SetSubmitter(recorder)
	event := agentengine.TurnEvent{Output: &agentengine.OutputItem{
		Kind:    contract.OutputItemVideoFeedback,
		Payload: contract.VideoGenerationFeedback{Retry: contract.VideoGenerationRetry{AttemptID: "attempt-1", Seconds: 3}, Message: "duration rejected"},
	}}
	c.Observe(turn, event)
	if len(recorder.events) != 1 {
		t.Fatalf("continuations = %d, want one", len(recorder.events))
	}
	got := recorder.events[0]
	if got.RoomID != turn.RoomID || got.TaskID != turn.TaskID || got.ContinuationOf != turn.SourceMessageID || got.VideoRetry == nil || !strings.Contains(got.Text, "duration rejected") || !strings.Contains(got.Text, "attempt-1") {
		t.Fatalf("continuation lost failure context: %+v", got)
	}
	turn.SourceMessageID = got.MessageID
	c.Observe(turn, event)
	if len(recorder.events) != 1 {
		t.Fatal("video feedback restarted its own continuation")
	}
}
