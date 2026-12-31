package execution

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"csgclaw/internal/agentengine"
	"csgclaw/internal/agenttask"
	"csgclaw/internal/apitypes"
	"csgclaw/internal/channel"
	"csgclaw/internal/channel/csgclaw/delivery"
	"csgclaw/internal/im"
	"csgclaw/internal/roomtask"
	agentruntime "csgclaw/internal/runtime"
	"csgclaw/internal/scheduledtask"
	"csgclaw/internal/taskconfig"
	"csgclaw/internal/taskcore"
	"csgclaw/internal/worklease"
)

func TestWorkerShutdownAndRequestedStopAreDistinct(t *testing.T) {
	var ends []roomtask.WorkerTurnEnd
	a := &Adapter{workerTurnEnd: func(e roomtask.WorkerTurnEnd) error {
		ends = append(ends, e)
		return nil
	}}
	turn := channel.TurnContext{TaskID: "task", TaskAttempt: 2}
	result := agentengine.TurnResult{Status: agentengine.TurnCanceled}
	a.reportWorkerTurnEnd(turn, result, false, time.Now())
	a.reportWorkerTurnEnd(turn, result, true, time.Now())
	if len(ends) != 1 || !ends[0].Stopped || ends[0].Failure != "" || ends[0].Attempt != 2 {
		t.Fatalf("incorrect worker outcomes: %+v", ends)
	}
}

func TestScheduledFailureReportedFromAssignmentTurn(t *testing.T) {
	for _, tc := range []struct {
		name   string
		result agentengine.TurnResult
		want   bool
	}{
		{"failed", agentengine.TurnResult{Status: agentengine.TurnFailed, Error: &agentengine.TurnError{Message: "model failed"}}, true},
		{"success", agentengine.TurnResult{Status: agentengine.TurnSucceeded}, false},
		{"uncertain", agentengine.TurnResult{Status: agentengine.TurnFailed, WorkerRecoveryRequired: true}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			adapter, err := New(&fakeEngine{run: func(context.Context, agentengine.TurnRequest, agentengine.EventSink) agentengine.TurnResult {
				return tc.result
			}}, &fakeRenderer{}, WithParticipantWorkReporter(newRecordingWorkReporter()), WithScheduledTurnFailedHandler(func(room, source, agent, failure string) error {
				got = []string{room, source, agent, failure}
				return nil
			}))
			if err != nil {
				t.Fatal(err)
			}
			_, err = adapter.Run(t.Context(), channel.Binding{ID: "binding", ParticipantID: "pt-worker", AgentID: "agent-worker"}, channel.Event{RoomID: "room", MessageID: "agent-task-task-scheduled-run-1-created", Text: "work"})
			if err != nil {
				t.Fatal(err)
			}
			if tc.want && !slices.Equal(got, []string{"room", "agent-task-task-scheduled-run-1-created", "agent-worker", "model failed"}) {
				t.Fatalf("reported = %v", got)
			}
			if !tc.want && len(got) != 0 {
				t.Fatalf("unexpected report = %v", got)
			}
		})
	}
}

func TestScheduledTurnLifecycleWithRealServices(t *testing.T) {
	for _, tc := range []struct {
		name       string
		result     agentengine.TurnResult
		wantStatus string
		wantNext   bool
	}{
		{"success without task update", agentengine.TurnResult{Status: agentengine.TurnSucceeded, Output: "done"}, taskcore.StatusCompleted, true},
		{"failure", agentengine.TurnResult{Status: agentengine.TurnFailed, Error: &agentengine.TurnError{Message: "failed"}}, taskcore.StatusFailed, true},
		{"confirmed cancellation", agentengine.TurnResult{Status: agentengine.TurnCanceled}, taskcore.StatusFailed, true},
		{"stop unconfirmed", agentengine.TurnResult{Status: agentengine.TurnCanceled, StopUnconfirmed: true}, taskcore.StatusAssigned, false},
		{"recovery required", agentengine.TurnResult{Status: agentengine.TurnFailed, WorkerRecoveryRequired: true}, taskcore.StatusAssigned, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
			coreStore, err := taskcore.NewStore(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			core := taskcore.NewService(taskcore.WithStore(coreStore))
			tasks := agenttask.NewService(core, im.NewService(), nil, nil)
			store, err := scheduledtask.NewStore(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			schedules, err := scheduledtask.NewService(store, tasks, scheduledtask.WithNowFunc(func() time.Time { return now }))
			if err != nil {
				t.Fatal(err)
			}
			_, err = schedules.Create(scheduledtask.CreateInput{Title: "Check", AgentID: "agent-worker", Prompt: "Check", Recurrence: scheduledtask.RecurrenceInterval, ScheduleDetail: &scheduledtask.ScheduleDetail{IntervalMinutes: 1}, FirstRunAt: now, Enabled: true})
			if err != nil {
				t.Fatal(err)
			}
			runs := schedules.TriggerDue(t.Context())
			if len(runs) != 1 {
				t.Fatalf("initial runs: %+v", runs)
			}
			task, _ := core.Get(runs[0].TaskID)
			started, release, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
			adapter, err := New(&fakeEngine{run: func(context.Context, agentengine.TurnRequest, agentengine.EventSink) agentengine.TurnResult {
				close(started)
				<-release
				return tc.result
			}}, &fakeRenderer{}, WithParticipantWorkReporter(newRecordingWorkReporter()), WithScheduledTurnLifecycle(tasks.BeginScheduledTurn, tasks.EndScheduledTurn))
			if err != nil {
				t.Fatal(err)
			}
			go func() {
				_, err := adapter.Run(t.Context(), channel.Binding{ID: "binding", ParticipantID: "pt-worker", AgentID: "agent-worker"}, channel.Event{RoomID: task.RoomID, MessageID: "agent-task-" + task.ID + "-created", Text: "work"})
				done <- err
			}()
			<-started
			now = now.Add(31 * time.Minute)
			if next := schedules.TriggerDue(t.Context()); len(next) != 0 {
				t.Fatalf("running turn produced duplicate: %+v", next)
			}
			close(release)
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			// Reload task state to verify that the admission marker survives restart.
			core = taskcore.NewService(taskcore.WithStore(coreStore))
			tasks = agenttask.NewService(core, im.NewService(), nil, nil)
			schedules, err = scheduledtask.NewService(store, tasks, scheduledtask.WithNowFunc(func() time.Time { return now }))
			if err != nil {
				t.Fatal(err)
			}
			got, _ := core.Get(task.ID)
			if got.Status != tc.wantStatus {
				t.Fatalf("task = %+v", got)
			}
			next := schedules.TriggerDue(t.Context())
			if (len(next) == 1) != tc.wantNext {
				t.Fatalf("next runs = %+v, want next %t", next, tc.wantNext)
			}
		})
	}
}

func TestScheduledTurnCanceledBeforeEngineIsRetired(t *testing.T) {
	core := taskcore.NewService()
	tasks := agenttask.NewService(core, im.NewService(), nil, nil)
	task, err := tasks.CreateAgentTask(t.Context(), agenttask.CreateInput{ID: "task-scheduled-run-1", AgentID: "agent-worker", Title: "Check", CreatedBy: "scheduler", NewTaskSession: true})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	called := false
	adapter, err := New(&fakeEngine{run: func(context.Context, agentengine.TurnRequest, agentengine.EventSink) agentengine.TurnResult {
		called = true
		return agentengine.TurnResult{Status: agentengine.TurnSucceeded}
	}}, &fakeRenderer{}, WithParticipantWorkReporter(newRecordingWorkReporter()), WithScheduledTurnLifecycle(func(room, source, agent string) (bool, error) {
		allowed, err := tasks.BeginScheduledTurn(room, source, agent)
		cancel()
		return allowed, err
	}, tasks.EndScheduledTurn))
	if err != nil {
		t.Fatal(err)
	}
	_, _ = adapter.Run(ctx, channel.Binding{ID: "binding", ParticipantID: "pt-worker", AgentID: "agent-worker"}, channel.Event{RoomID: task.RoomID, MessageID: "agent-task-" + task.ID + "-created", Text: "work"})
	got, _ := core.Get(task.ID)
	if called || got.Status != taskcore.StatusFailed {
		t.Fatalf("called=%t task=%+v", called, got)
	}
}

func TestScheduledInteractionContinuationCompletesTask(t *testing.T) {
	now := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
	core := taskcore.NewService()
	tasks := agenttask.NewService(core, im.NewService(), nil, nil)
	store, err := scheduledtask.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	svc, err := scheduledtask.NewService(store, tasks, scheduledtask.WithNowFunc(func() time.Time { return now }))
	if err != nil {
		t.Fatal(err)
	}
	_, err = svc.Create(scheduledtask.CreateInput{Title: "Check", AgentID: "agent-worker", Prompt: "Check", Recurrence: scheduledtask.RecurrenceInterval, ScheduleDetail: &scheduledtask.ScheduleDetail{IntervalMinutes: 1}, FirstRunAt: now, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	runs := svc.TriggerDue(t.Context())
	if len(runs) != 1 {
		t.Fatalf("initial runs: %+v", runs)
	}
	task, _ := core.Get(runs[0].TaskID)
	var count int
	adapter, err := New(&fakeEngine{run: func(context.Context, agentengine.TurnRequest, agentengine.EventSink) agentengine.TurnResult {
		count++
		if count <= 2 {
			return agentengine.TurnResult{Status: agentengine.TurnSucceeded, Interactions: []agentengine.InteractionRequest{{ID: "question"}}}
		}
		return agentengine.TurnResult{Status: agentengine.TurnSucceeded, Output: "answer processed"}
	}}, &fakeRenderer{}, WithParticipantWorkReporter(newRecordingWorkReporter()), WithScheduledTurnLifecycle(svc.BeginScheduledTurn, svc.EndScheduledTurn))
	if err != nil {
		t.Fatal(err)
	}
	binding := channel.Binding{ID: "binding", ParticipantID: "pt-worker", AgentID: "agent-worker"}
	source := "agent-task-" + task.ID + "-created"
	first, err := adapter.Run(t.Context(), binding, channel.Event{RoomID: task.RoomID, MessageID: source, Text: "work"})
	if err != nil {
		t.Fatal(err)
	}
	if first.Turn.ScheduledSourceID != source {
		t.Fatalf("source = %q", first.Turn.ScheduledSourceID)
	}
	got, _ := core.Get(task.ID)
	if got.ScheduledTurnState != "waiting" {
		t.Fatalf("waiting task = %+v", got)
	}
	now = now.Add(time.Minute)
	if next := svc.TriggerDue(t.Context()); len(next) != 0 {
		t.Fatalf("waiting task duplicated: %+v", next)
	}
	_, err = adapter.Run(t.Context(), binding, channel.Event{RoomID: task.RoomID, MessageID: "structured-user-input-question", ScheduledSourceID: source, Text: "answer"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = adapter.Run(t.Context(), binding, channel.Event{RoomID: task.RoomID, MessageID: "structured-user-input-question", ScheduledSourceID: source, Text: "answer"})
	if err != nil || count != 2 {
		t.Fatalf("duplicate continuation ran: count=%d err=%v", count, err)
	}
	_, err = adapter.Run(t.Context(), binding, channel.Event{RoomID: task.RoomID, MessageID: "structured-user-input-question-2", ScheduledSourceID: source, Text: "answer"})
	if err != nil {
		t.Fatal(err)
	}
	got, _ = core.Get(task.ID)
	if got.Status != taskcore.StatusCompleted || got.Result != "answer processed" || count != 3 {
		t.Fatalf("completed task = %+v, calls=%d", got, count)
	}
	if next := svc.TriggerDue(t.Context()); len(next) != 1 {
		t.Fatalf("next run: %+v", next)
	}
}

type fakeEngine struct {
	agentID     string
	request     agentengine.TurnRequest
	run         func(context.Context, agentengine.TurnRequest, agentengine.EventSink) agentengine.TurnResult
	reset       func(context.Context, agentengine.ConversationKey) error
	resetKey    agentengine.ConversationKey
	cancel      func(context.Context, agentengine.ConversationKey, agentengine.TurnID) error
	cancelCalls atomic.Int32
	resolve     func(context.Context, agentengine.InteractionResolution) error
}

func (f *fakeEngine) Conversations(agentID string) agentengine.ConversationInterface {
	f.agentID = agentID
	return fakeConversation{engine: f}
}

type fakeConversation struct {
	engine *fakeEngine
}

func (fakeConversation) Files() agentengine.FileInterface {
	return nil
}

func (f fakeConversation) Run(ctx context.Context, request agentengine.TurnRequest, sink agentengine.EventSink) agentengine.TurnResult {
	f.engine.request = request
	if f.engine.run != nil {
		return f.engine.run(ctx, request, sink)
	}
	return agentengine.TurnResult{Status: agentengine.TurnSucceeded, Output: "done"}
}

func (f fakeConversation) Cancel(ctx context.Context, key agentengine.ConversationKey, turnID agentengine.TurnID) error {
	f.engine.cancelCalls.Add(1)
	if f.engine.cancel != nil {
		return f.engine.cancel(ctx, key, turnID)
	}
	return nil
}

func (f fakeConversation) Reset(ctx context.Context, key agentengine.ConversationKey) error {
	f.engine.resetKey = key
	if f.engine.reset != nil {
		return f.engine.reset(ctx, key)
	}
	return nil
}

func (f fakeConversation) Resolve(ctx context.Context, resolution agentengine.InteractionResolution) error {
	if f.engine.resolve != nil {
		return f.engine.resolve(ctx, resolution)
	}
	return nil
}

type fakeRenderer struct {
	events   []agentengine.TurnEvent
	complete []agentengine.TurnResult
}

type transcriptRecorder struct {
	messages []string
}

func (r *transcriptRecorder) DeliverMessage(_ context.Context, _ channel.TurnContext, text string) error {
	r.messages = append(r.messages, text)
	return nil
}

func (*transcriptRecorder) DeliverActivity(context.Context, channel.TurnContext, agentengine.TurnEvent) error {
	return nil
}

func (f *fakeRenderer) Emit(_ context.Context, _ channel.TurnContext, event agentengine.TurnEvent) error {
	f.events = append(f.events, event)
	return nil
}

func (f *fakeRenderer) Complete(_ context.Context, _ channel.TurnContext, result agentengine.TurnResult) error {
	f.complete = append(f.complete, result)
	return nil
}

type fakeAttachmentResolver struct {
	released int
}

func (f *fakeAttachmentResolver) Resolve(
	_ context.Context,
	_ channel.Binding,
	_ channel.Event,
	attachment channel.MessageAttachment,
) (agentengine.InputFile, func(), error) {
	return agentengine.InputFile{ID: attachment.ID}, func() { f.released++ }, nil
}

type failingRenderer struct {
	emitErr error
}

type recordingWorkReporter struct {
	mu             sync.Mutex
	starts         []worklease.ParticipantWorkLease
	statuses       []apitypes.ParticipantWorkStatusPatchRequest
	statusLeaseIDs []string
	finishes       []string
	finishedLeases []string
	stopRequests   []apitypes.ParticipantWorkStopRequest
	controller     agentruntime.TurnController
	unregisters    int
	firstStarted   chan struct{}
	startOnce      sync.Once
}

func newRecordingWorkReporter() *recordingWorkReporter {
	return &recordingWorkReporter{firstStarted: make(chan struct{})}
}

func (r *recordingWorkReporter) StartOrRenew(_ context.Context, lease worklease.ParticipantWorkLease) (apitypes.ParticipantWorkUpdate, error) {
	r.mu.Lock()
	r.starts = append(r.starts, lease)
	r.mu.Unlock()
	r.startOnce.Do(func() { close(r.firstStarted) })
	return apitypes.ParticipantWorkUpdate{LeaseID: lease.LeaseID}, nil
}

func (r *recordingWorkReporter) Stop(context.Context, string, string) error {
	r.mu.Lock()
	r.finishes = append(r.finishes, apitypes.ParticipantWorkOutcomeReleased)
	r.mu.Unlock()
	return nil
}

func (r *recordingWorkReporter) Finish(_ context.Context, _, leaseID, outcome string) error {
	r.mu.Lock()
	r.finishes = append(r.finishes, outcome)
	r.finishedLeases = append(r.finishedLeases, leaseID)
	r.mu.Unlock()
	return nil
}

func (r *recordingWorkReporter) RequestStop(_ context.Context, participantID string, request apitypes.ParticipantWorkStopRequest) (apitypes.ParticipantWorkStopResponse, error) {
	r.mu.Lock()
	r.stopRequests = append(r.stopRequests, request)
	r.mu.Unlock()
	return apitypes.ParticipantWorkStopResponse{
		Accepted: true, ParticipantID: participantID, LeaseID: request.LeaseID,
		RoomID: request.RoomID, RequestID: request.RequestID,
	}, nil
}

func (r *recordingWorkReporter) UpdateStatus(
	_ context.Context,
	_, leaseID string,
	request apitypes.ParticipantWorkStatusPatchRequest,
) (apitypes.ParticipantWorkUpdate, bool, error) {
	r.mu.Lock()
	r.statuses = append(r.statuses, request)
	r.statusLeaseIDs = append(r.statusLeaseIDs, leaseID)
	r.mu.Unlock()
	return apitypes.ParticipantWorkUpdate{}, true, nil
}

func (r *recordingWorkReporter) RegisterTurnController(_ string, controller agentruntime.TurnController) func() {
	r.mu.Lock()
	r.controller = controller
	r.mu.Unlock()
	return func() {
		r.mu.Lock()
		if r.controller == controller {
			r.controller = nil
		}
		r.unregisters++
		r.mu.Unlock()
	}
}

func (r *recordingWorkReporter) snapshot() (
	[]worklease.ParticipantWorkLease,
	[]apitypes.ParticipantWorkStatusPatchRequest,
	[]string,
	agentruntime.TurnController,
	int,
) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]worklease.ParticipantWorkLease(nil), r.starts...),
		append([]apitypes.ParticipantWorkStatusPatchRequest(nil), r.statuses...),
		append([]string(nil), r.finishes...), r.controller, r.unregisters
}

func (f *failingRenderer) Emit(context.Context, channel.TurnContext, agentengine.TurnEvent) error {
	return f.emitErr
}

func (f *failingRenderer) Complete(context.Context, channel.TurnContext, agentengine.TurnResult) error {
	return nil
}

func TestAdapterRunBuildsRuntimeNeutralTurn(t *testing.T) {
	engine := &fakeEngine{}
	renderer := &fakeRenderer{}
	attachments := &fakeAttachmentResolver{}
	engine.run = func(ctx context.Context, _ agentengine.TurnRequest, sink agentengine.EventSink) agentengine.TurnResult {
		if err := sink.Emit(ctx, agentengine.TurnEvent{Kind: agentengine.TurnEventTextDelta, Text: "answer"}); err != nil {
			t.Fatalf("Emit() error = %v", err)
		}
		return agentengine.TurnResult{Status: agentengine.TurnSucceeded, Output: "answer"}
	}
	adapter, err := New(
		engine,
		renderer,
		WithAttachmentResolver(attachments),
		WithTurnIDGenerator(func() (agentengine.TurnID, error) { return "turn-fixed", nil }),
	)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	outcome, err := adapter.Run(context.Background(), channel.Binding{
		ID: "binding:manager", ParticipantID: "manager", AgentID: "u-manager",
	}, channel.Event{
		Channel:       string(channel.ChannelCSGClaw),
		ParticipantID: "manager",
		MessageID:     "message-1",
		RoomID:        "room/1",
		ThreadRootID:  "root-1",
		Text:          "please inspect this",
		ThreadContext: &channel.ThreadContext{
			RootMessageID: "root-1",
			Context: []channel.ThreadContextMessage{{
				ID: "root-1", SenderID: "u-admin", Content: "original question",
			}},
		},
		Attachments: []channel.MessageAttachment{{
			ID: "attachment-1", Name: "report.pdf", MediaType: "application/pdf", SizeBytes: 42, SHA256: "sha",
		}},
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if outcome.Result.Status != agentengine.TurnSucceeded || engine.agentID != "u-manager" {
		t.Fatalf("outcome = %+v, agentID = %q", outcome, engine.agentID)
	}
	if got, want := string(engine.request.ConversationKey), "csgclaw-im:binding%3Amanager:room:room%2F1:thread:root-1"; got != want {
		t.Fatalf("ConversationKey = %q, want %q", got, want)
	}
	if engine.request.ID != "turn-fixed" || outcome.Turn.SourceMessageID != "message-1" {
		t.Fatalf("turn = %+v, request = %+v", outcome.Turn, engine.request)
	}
	if engine.request.Admission != agentengine.AdmissionWait ||
		engine.request.Continuation != agentengine.ContinuationCreateOrResume ||
		engine.request.Interaction != agentengine.InteractionResolve || !engine.request.StreamReasoningSummary {
		t.Fatalf("turn policies = %+v", engine.request)
	}
	if len(engine.request.Input) != 3 {
		t.Fatalf("Input = %#v, want hidden text, current text, and file", engine.request.Input)
	}
	if !strings.Contains(engine.request.Input[0].Text, "Hidden thread context") || !strings.Contains(engine.request.Input[1].Text, "Current thread message") {
		t.Fatalf("text input = %#v", engine.request.Input)
	}
	if file := engine.request.Input[2].File; file == nil || file.ID != "attachment-1" {
		t.Fatalf("file input = %#v", engine.request.Input[2])
	}
	if attachments.released != 1 {
		t.Fatalf("release count = %d, want 1", attachments.released)
	}
	if len(renderer.events) != 1 || len(renderer.complete) != 1 {
		t.Fatalf("renderer events = %#v, complete = %#v", renderer.events, renderer.complete)
	}
}

func TestAdapterOverridesPreviousScionRepositoryAfterClearing(t *testing.T) {
	const repository = "https://scion.opencsg.com/owner/repo"
	room := apitypes.Room{ID: "room-a", IsDirect: true, Configuration: &taskconfig.Config{ScionRepository: repository}}
	engine := &fakeEngine{}
	adapter, err := New(engine, &fakeRenderer{}, WithTaskRooms(func(string) (apitypes.Room, bool) {
		return room, true
	}))
	if err != nil {
		t.Fatal(err)
	}
	binding := channel.Binding{ID: "worker", ParticipantID: "worker", AgentID: "agent-worker"}
	run := func(messageID string) (agentengine.ConversationKey, string) {
		t.Helper()
		outcome, err := adapter.Run(context.Background(), binding, channel.Event{
			MessageID: messageID, RoomID: room.ID, ChatType: "direct", Text: "Continue",
		})
		if err != nil {
			t.Fatal(err)
		}
		input := engine.request.Input
		if len(input) < 2 {
			t.Fatalf("repository context missing from input: %#v", input)
		}
		return outcome.Turn.ConversationKey, input[len(input)-1].Text
	}
	before, selected := run("message-one")
	room.Configuration.ScionRepository = ""
	after, cleared := run("message-two")
	if before != after || !strings.Contains(selected, repository) ||
		strings.Contains(cleared, repository) || !strings.Contains(cleared, "Do not carry forward") {
		t.Fatalf("expected repository selection and clearing on the same thread, got %q and %q", selected, cleared)
	}
}

func TestDirectScionWorkspaceOnlyRefreshesAfterCompaction(t *testing.T) {
	engine := &fakeEngine{}
	room := apitypes.Room{ID: "dm", IsDirect: true, ScionRepository: "acme/demo", Configuration: &taskconfig.Config{WorkspaceDir: "/drafts"}}
	var inputs []string
	engine.run = func(ctx context.Context, request agentengine.TurnRequest, sink agentengine.EventSink) agentengine.TurnResult {
		var input string
		for _, part := range request.Input {
			input += part.Text
		}
		inputs = append(inputs, input)
		if len(inputs) == 2 {
			err := sink.Emit(ctx, agentengine.TurnEvent{Kind: agentengine.TurnEventActivityUpdate, Activity: &agentengine.ActivityUpdate{
				Kind: "context_usage", Payload: map[string]any{"compacting": true},
			}})
			if err != nil {
				t.Fatal(err)
			}
		}
		return agentengine.TurnResult{Status: agentengine.TurnSucceeded}
	}
	adapter, err := New(engine, &fakeRenderer{}, WithTaskRooms(func(string) (apitypes.Room, bool) { return room, true }),
		WithRoomContextProvider(func(roomtask.TurnContextRequest) (roomtask.PrivateTurnContext, error) {
			current := roomtask.PrivateTurnContext{
				Role: roomtask.TurnRoleDirect, PolicyID: roomtask.TurnPolicyID(roomtask.TurnRoleDirect),
				ScopeJSON: `{"room_id":"dm"}`, SnapshotJSON: `{}`, TurnJSON: `{}`,
			}
			if room.ScionRepository != "" {
				current.ScionWorkspace = true
				current.ScopeJSON = `{"room_id":"dm","scion_repository":"acme/demo"}`
			}
			return current, nil
		}))
	if err != nil {
		t.Fatal(err)
	}
	binding := channel.Binding{ID: "manager", ParticipantID: "manager", AgentID: "manager"}
	for i, want := range []bool{true, false, true, false, false} {
		if i == 4 {
			room.ScionRepository = ""
		}
		_, err := adapter.Run(t.Context(), binding, channel.Event{MessageID: fmt.Sprint(i), RoomID: room.ID, ChatType: "direct", Text: "Which repo?"})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(inputs[i], "No conversation-specific") || strings.Contains(inputs[i], "room_scion_inspect") != want ||
			strings.Contains(inputs[i], "acme/demo") != want || (!want && strings.Contains(inputs[i], "Scion")) {
			t.Fatalf("unexpected direct turn %d: %s", i, inputs[i])
		}
	}
}

func TestAdapterProjectsRoomContextOnceAndRefreshesAfterReset(t *testing.T) {
	engine := &fakeEngine{}
	inputs := []string{}
	engine.run = func(_ context.Context, request agentengine.TurnRequest, _ agentengine.EventSink) agentengine.TurnResult {
		inputs = append(inputs, request.Input[0].Text)
		return agentengine.TurnResult{Status: agentengine.TurnSucceeded}
	}
	adapter, err := New(engine, &fakeRenderer{}, WithRoomContextProvider(func(request roomtask.TurnContextRequest) (roomtask.PrivateTurnContext, error) {
		return roomtask.PrivateTurnContext{
			Role: roomtask.TurnRoleManager, PolicyID: roomtask.ManagerPolicyID,
			ScopeJSON: `{"room_id":"room-a"}`, SnapshotJSON: `{"tasks":[]}`,
			TurnJSON: `{"source_message_id":"` + request.SourceID + `"}`,
		}, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	binding := channel.Binding{ID: "manager", ParticipantID: "manager", AgentID: "agent-manager"}
	var conversationKey agentengine.ConversationKey
	for _, messageID := range []string{"message-one", "message-two"} {
		outcome, runErr := adapter.Run(context.Background(), binding, channel.Event{
			MessageID: messageID, RoomID: "room-a", RoomManager: true, Text: "continue",
		})
		if runErr != nil {
			t.Fatal(runErr)
		}
		conversationKey = outcome.Turn.ConversationKey
	}
	if len(inputs) != 2 || !strings.Contains(inputs[0], `mode="full"`) || !strings.Contains(inputs[0], `room_type="on_demand"`) || !strings.Contains(inputs[0], `role="manager"`) || !strings.Contains(inputs[0], `policy_id="on-demand-manager/v1"`) {
		t.Fatalf("first room context was not full: %#v", inputs)
	}
	if !strings.Contains(inputs[1], `mode="steady"`) || !strings.Contains(inputs[1], `policy_id="on-demand-manager/v1"`) || strings.Contains(inputs[1], `kind="room-scope"`) || strings.Contains(inputs[1], `kind="task-snapshot"`) {
		t.Fatalf("second room context omitted its policy ID or repeated stable facts: %s", inputs[1])
	}
	if err := adapter.Reset(context.Background(), binding.AgentID, conversationKey); err != nil {
		t.Fatal(err)
	}
	if _, err := adapter.Run(context.Background(), binding, channel.Event{
		MessageID: "message-three", RoomID: "room-a", RoomManager: true, Text: "continue",
	}); err != nil {
		t.Fatal(err)
	}
	if len(inputs) != 3 || !strings.Contains(inputs[2], `mode="full"`) || !strings.Contains(inputs[2], `policy_id="on-demand-manager/v1"`) {
		t.Fatalf("context after reset was not full: %#v", inputs)
	}
}

func TestAdapterRefreshesRoomContextAfterFailedTurn(t *testing.T) {
	inputs := []string{}
	engine := &fakeEngine{run: func(_ context.Context, request agentengine.TurnRequest, _ agentengine.EventSink) agentengine.TurnResult {
		inputs = append(inputs, request.Input[0].Text)
		if len(inputs) == 1 {
			return agentengine.TurnResult{Status: agentengine.TurnFailed}
		}
		return agentengine.TurnResult{Status: agentengine.TurnSucceeded}
	}}
	adapter, err := New(engine, &fakeRenderer{}, WithRoomContextProvider(func(request roomtask.TurnContextRequest) (roomtask.PrivateTurnContext, error) {
		return roomtask.PrivateTurnContext{
			Role: roomtask.TurnRoleManager, PolicyID: roomtask.ManagerPolicyID,
			ScopeJSON: `{"room_id":"room-a"}`, SnapshotJSON: `{"tasks":[]}`,
			TurnJSON: `{"source_message_id":"` + request.SourceID + `"}`,
		}, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	binding := channel.Binding{ID: "manager", ParticipantID: "manager", AgentID: "agent-manager"}
	for _, messageID := range []string{"failed", "retry"} {
		if _, err := adapter.Run(context.Background(), binding, channel.Event{
			MessageID: messageID, RoomID: "room-a", RoomManager: true, Text: "continue",
		}); err != nil {
			t.Fatal(err)
		}
	}
	if len(inputs) != 2 || !strings.Contains(inputs[0], `mode="full"`) || !strings.Contains(inputs[1], `mode="full"`) {
		t.Fatalf("failed turn did not force a full fact refresh: %#v", inputs)
	}
}

func TestAdapterRunReportsParticipantWorkLeaseLifecycle(t *testing.T) {
	reporter := newRecordingWorkReporter()
	adapter, err := New(
		&fakeEngine{},
		&fakeRenderer{},
		WithParticipantWorkReporter(reporter),
		WithTurnControllerRegistrar(reporter),
		WithTurnIDGenerator(func() (agentengine.TurnID, error) { return "turn-work", nil }),
	)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	outcome, err := adapter.Run(context.Background(), channel.Binding{
		ParticipantID: "pt-worker", AgentID: "agent-worker",
	}, channel.Event{
		MessageID: "message-work", RoomID: "room-work", ThreadRootID: "thread-work", TaskID: "task-7", TaskAttempt: 2, Text: "handle this",
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if outcome.Result.Status != agentengine.TurnSucceeded {
		t.Fatalf("result = %+v", outcome.Result)
	}

	starts, statuses, finishes, controller, unregisters := reporter.snapshot()
	if len(starts) != 1 {
		t.Fatalf("StartOrRenew calls = %#v, want one start", starts)
	}
	lease := starts[0]
	if lease.ParticipantID != "pt-worker" || lease.RoomID != "room-work" || lease.ThreadRootID != "thread-work" ||
		lease.RequestID != "message-work" || lease.TaskID != "task-7" || lease.TaskAttempt != 2 || lease.Kind != apitypes.ParticipantWorkKindAgentTurn ||
		!lease.TTLExplicit || lease.TTLSeconds != defaultWorkLeaseTTL || !worklease.ValidID(lease.LeaseID) {
		t.Fatalf("lease = %+v", lease)
	}
	if len(lease.Capabilities) != 3 ||
		lease.Capabilities[0] != apitypes.ParticipantWorkCapabilityThinkingStatusV1 ||
		lease.Capabilities[1] != apitypes.ParticipantWorkCapabilityStageV1 ||
		lease.Capabilities[2] != apitypes.ParticipantWorkCapabilityTurnStopV1 {
		t.Fatalf("lease capabilities = %#v", lease.Capabilities)
	}
	if len(statuses) != 1 || statuses[0].Sequence != 1 || statuses[0].Phase != apitypes.ParticipantWorkPhaseThinking ||
		statuses[0].Stage != apitypes.ParticipantWorkStagePreparingReply || len(statuses[0].Capabilities) != 3 ||
		statuses[0].Capabilities[0] != apitypes.ParticipantWorkCapabilityThinkingStatusV1 ||
		statuses[0].Capabilities[1] != apitypes.ParticipantWorkCapabilityStageV1 ||
		statuses[0].Capabilities[2] != apitypes.ParticipantWorkCapabilityTurnStopV1 {
		t.Fatalf("status updates = %#v", statuses)
	}
	if len(finishes) != 1 || finishes[0] != apitypes.ParticipantWorkOutcomeReleased {
		t.Fatalf("finish outcomes = %#v", finishes)
	}
	if controller != nil || unregisters != 1 {
		t.Fatalf("controller = %T, unregisters = %d", controller, unregisters)
	}
}

func TestAdapterMapsRuntimeThoughtsToParticipantWorkStatus(t *testing.T) {
	reporter := newRecordingWorkReporter()
	engine := &fakeEngine{run: func(ctx context.Context, _ agentengine.TurnRequest, sink agentengine.EventSink) agentengine.TurnResult {
		if err := sink.Emit(ctx, agentengine.TurnEvent{Kind: agentengine.TurnEventThoughtDelta, Thought: "checking configuration"}); err != nil {
			t.Fatalf("emit thought: %v", err)
		}
		if err := sink.Emit(ctx, agentengine.TurnEvent{Kind: agentengine.TurnEventTextDelta, Text: "done"}); err != nil {
			t.Fatalf("emit text: %v", err)
		}
		return agentengine.TurnResult{Status: agentengine.TurnSucceeded, Output: "done"}
	}}
	adapter, err := New(
		engine,
		&fakeRenderer{},
		WithParticipantWorkReporter(reporter),
		WithTurnIDGenerator(func() (agentengine.TurnID, error) { return "turn-thinking", nil }),
	)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	outcome, err := adapter.Run(context.Background(), channel.Binding{
		ParticipantID: "pt-worker", AgentID: "agent-worker",
	}, channel.Event{MessageID: "message-thinking", RoomID: "room-thinking", Text: "inspect"})
	if err != nil || outcome.Result.Status != agentengine.TurnSucceeded {
		t.Fatalf("Run() = %+v, %v", outcome, err)
	}

	_, statuses, _, _, _ := reporter.snapshot()
	if len(statuses) != 3 {
		t.Fatalf("status updates = %#v, want preparing, thinking, and generating", statuses)
	}
	if status := statuses[0]; status.Sequence != 1 || status.Phase != apitypes.ParticipantWorkPhaseThinking ||
		status.Stage != apitypes.ParticipantWorkStagePreparingReply || status.Thinking != nil {
		t.Fatalf("preparing status = %#v", status)
	}
	if status := statuses[1]; status.Sequence != 2 || status.Phase != apitypes.ParticipantWorkPhaseThinking ||
		status.Stage != apitypes.ParticipantWorkStageThinking || status.Thinking == nil ||
		status.Thinking.Text != "checking configuration" || status.Thinking.Truncated {
		t.Fatalf("thinking status = %#v", status)
	}
	if status := statuses[2]; status.Sequence != 3 || status.Phase != apitypes.ParticipantWorkPhaseWorking ||
		status.Stage != apitypes.ParticipantWorkStageGeneratingReply || status.Thinking != nil {
		t.Fatalf("generating status = %#v", status)
	}
}

func TestAppendThinkingTailPreservesUTF8AndTruncation(t *testing.T) {
	text, truncated := appendThinkingTail("prefix", strings.Repeat("界", worklease.MaxThinkingBytes), false)
	if !truncated {
		t.Fatal("appendThinkingTail() did not report truncation")
	}
	if len(text) > worklease.MaxThinkingBytes || !utf8.ValidString(text) {
		t.Fatalf("thinking tail bytes = %d, valid UTF-8 = %v", len(text), utf8.ValidString(text))
	}
}

func TestAdapterWorkStopCancelsTurnAndFinishesStopped(t *testing.T) {
	reporter := newRecordingWorkReporter()
	engineStarted := make(chan struct{})
	engine := &fakeEngine{run: func(ctx context.Context, _ agentengine.TurnRequest, _ agentengine.EventSink) agentengine.TurnResult {
		close(engineStarted)
		<-ctx.Done()
		return agentengine.TurnResult{Status: agentengine.TurnCanceled, Error: &agentengine.TurnError{
			Code: agentengine.ErrorRuntimeFailed, Message: ctx.Err().Error(),
		}}
	}}
	adapter, err := New(
		engine,
		&fakeRenderer{},
		WithParticipantWorkReporter(reporter),
		WithTurnControllerRegistrar(reporter),
		WithTurnIDGenerator(func() (agentengine.TurnID, error) { return "turn-stop", nil }),
	)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	result := make(chan channel.Outcome, 1)
	go func() {
		outcome, _ := adapter.Run(context.Background(), channel.Binding{
			ParticipantID: "pt-worker", AgentID: "agent-worker",
		}, channel.Event{MessageID: "message-stop", RoomID: "room-stop", Text: "keep working"})
		result <- outcome
	}()
	select {
	case <-engineStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Engine turn")
	}
	starts, _, _, controller, _ := reporter.snapshot()
	if len(starts) != 1 || controller == nil {
		t.Fatalf("starts = %#v, controller = %T", starts, controller)
	}
	lease := starts[0]
	if err := controller.StopTurn(context.Background(), agentruntime.TurnRef{
		ParticipantID: lease.ParticipantID,
		RoomID:        lease.RoomID,
		LeaseID:       lease.LeaseID,
		RequestID:     lease.RequestID,
	}); err != nil {
		t.Fatalf("StopTurn() error = %v", err)
	}

	select {
	case outcome := <-result:
		if outcome.Result.Status != agentengine.TurnCanceled {
			t.Fatalf("result = %+v", outcome.Result)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("stopped turn did not return")
	}
	_, _, finishes, controller, unregisters := reporter.snapshot()
	if len(finishes) != 1 || finishes[0] != apitypes.ParticipantWorkOutcomeStopped {
		t.Fatalf("finish outcomes = %#v", finishes)
	}
	if controller != nil || unregisters != 1 {
		t.Fatalf("controller = %T, unregisters = %d", controller, unregisters)
	}
	if engine.cancelCalls.Load() != 1 {
		t.Fatalf("Engine Cancel calls = %d, want 1", engine.cancelCalls.Load())
	}
}

func TestAdapterRenewsParticipantWorkLeaseUntilTurnCompletes(t *testing.T) {
	reporter := newRecordingWorkReporter()
	release := make(chan struct{})
	engine := &fakeEngine{run: func(context.Context, agentengine.TurnRequest, agentengine.EventSink) agentengine.TurnResult {
		<-release
		return agentengine.TurnResult{Status: agentengine.TurnSucceeded, Output: "done"}
	}}
	adapter, err := New(
		engine,
		&fakeRenderer{},
		WithParticipantWorkReporter(reporter),
		WithTurnIDGenerator(func() (agentengine.TurnID, error) { return "turn-renew", nil }),
	)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	adapter.work.renewEvery = 5 * time.Millisecond

	done := make(chan struct{})
	go func() {
		_, _ = adapter.Run(context.Background(), channel.Binding{
			ParticipantID: "pt-worker", AgentID: "agent-worker",
		}, channel.Event{MessageID: "message-renew", RoomID: "room-renew", Text: "keep working"})
		close(done)
	}()
	select {
	case <-reporter.firstStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for work lease start")
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		starts, _, _, _, _ := reporter.snapshot()
		if len(starts) >= 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("StartOrRenew calls = %d, want at least one renewal", len(starts))
		}
		time.Sleep(time.Millisecond)
	}
	close(release)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("turn did not complete")
	}
	_, _, finishes, _, _ := reporter.snapshot()
	if len(finishes) != 1 || finishes[0] != apitypes.ParticipantWorkOutcomeReleased {
		t.Fatalf("finish outcomes = %#v", finishes)
	}
}

type rotatingWorkReporter struct {
	*recordingWorkReporter
	mu         sync.Mutex
	renewals   int
	rotated    chan struct{}
	rotateOnce sync.Once
}

func (r *rotatingWorkReporter) Renew(_ context.Context, lease worklease.ParticipantWorkLease) (apitypes.ParticipantWorkUpdate, error) {
	r.mu.Lock()
	r.renewals++
	renewal := r.renewals
	r.mu.Unlock()
	if renewal == 1 {
		return apitypes.ParticipantWorkUpdate{}, worklease.ErrLeaseNotFound
	}
	return apitypes.ParticipantWorkUpdate{LeaseID: lease.LeaseID, Revision: 2}, nil
}

func (r *rotatingWorkReporter) StartOrRenew(ctx context.Context, lease worklease.ParticipantWorkLease) (apitypes.ParticipantWorkUpdate, error) {
	update, err := r.recordingWorkReporter.StartOrRenew(ctx, lease)
	if err == nil {
		starts, _, _, _, _ := r.recordingWorkReporter.snapshot()
		if len(starts) > 1 {
			r.rotateOnce.Do(func() { close(r.rotated) })
		}
	}
	return update, err
}

func TestAdapterRotatesLeaseAfterExplicitRenewMissAndKeepsStopBound(t *testing.T) {
	base := newRecordingWorkReporter()
	reporter := &rotatingWorkReporter{recordingWorkReporter: base, rotated: make(chan struct{})}
	engineStarted := make(chan struct{})
	engine := &fakeEngine{run: func(ctx context.Context, _ agentengine.TurnRequest, _ agentengine.EventSink) agentengine.TurnResult {
		close(engineStarted)
		<-ctx.Done()
		return agentengine.TurnResult{Status: agentengine.TurnCanceled}
	}}
	adapter, err := New(
		engine,
		&fakeRenderer{},
		WithParticipantWorkReporter(reporter),
		WithTurnControllerRegistrar(reporter),
		WithTurnIDGenerator(func() (agentengine.TurnID, error) { return "turn-rotate", nil }),
	)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	adapter.work.renewEvery = 5 * time.Millisecond

	result := make(chan channel.Outcome, 1)
	go func() {
		outcome, _ := adapter.Run(context.Background(), channel.Binding{
			ParticipantID: "pt-worker", AgentID: "agent-worker",
		}, channel.Event{MessageID: "message-rotate", RoomID: "room-rotate", Text: "keep working"})
		result <- outcome
	}()
	select {
	case <-engineStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Engine turn")
	}
	select {
	case <-reporter.rotated:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for lease rotation")
	}

	starts, _, _, controller, _ := base.snapshot()
	if len(starts) < 2 || controller == nil {
		t.Fatalf("starts = %#v controller = %T", starts, controller)
	}
	oldLease, newLease := starts[0], starts[1]
	if oldLease.LeaseID == newLease.LeaseID || !worklease.ValidID(newLease.LeaseID) {
		t.Fatalf("lease rotation reused id: old=%s new=%s", oldLease.LeaseID, newLease.LeaseID)
	}
	if len(newLease.Capabilities) != 3 ||
		newLease.Capabilities[2] != apitypes.ParticipantWorkCapabilityTurnStopV1 {
		t.Fatalf("replacement capabilities = %#v", newLease.Capabilities)
	}

	deadline := time.Now().Add(2 * time.Second)
	for {
		base.mu.Lock()
		statusLeaseIDs := append([]string(nil), base.statusLeaseIDs...)
		base.mu.Unlock()
		if slices.Contains(statusLeaseIDs, newLease.LeaseID) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("replacement status not republished: %#v", statusLeaseIDs)
		}
		time.Sleep(time.Millisecond)
	}

	if err := controller.StopTurn(context.Background(), agentruntime.TurnRef{
		ParticipantID: oldLease.ParticipantID, RoomID: oldLease.RoomID, LeaseID: oldLease.LeaseID, RequestID: oldLease.RequestID,
	}); !errors.Is(err, agentruntime.ErrTurnNotFound) {
		t.Fatalf("old lease ref stop error = %v, want turn not found", err)
	}
	if err := controller.StopTurn(context.Background(), agentruntime.TurnRef{
		ParticipantID: newLease.ParticipantID, RoomID: newLease.RoomID, LeaseID: newLease.LeaseID, RequestID: newLease.RequestID,
	}); err != nil {
		t.Fatalf("replacement lease stop error = %v", err)
	}
	select {
	case outcome := <-result:
		if outcome.Result.Status != agentengine.TurnCanceled {
			t.Fatalf("result = %+v", outcome.Result)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("rotated turn did not stop")
	}
	_, _, finishes, _, unregisters := base.snapshot()
	if len(finishes) != 1 || finishes[0] != apitypes.ParticipantWorkOutcomeStopped || unregisters != 1 {
		t.Fatalf("finishes = %#v unregisters = %d", finishes, unregisters)
	}
	base.mu.Lock()
	finishedLeaseIDs := append([]string(nil), base.finishedLeases...)
	base.mu.Unlock()
	if len(finishedLeaseIDs) != 1 || finishedLeaseIDs[0] != newLease.LeaseID {
		t.Fatalf("finished leases = %#v, want %s", finishedLeaseIDs, newLease.LeaseID)
	}
}

func TestAdapterStopBeforeFinishRecordsStopOnCurrentLease(t *testing.T) {
	base := newRecordingWorkReporter()
	engineStarted := make(chan struct{})
	engine := &fakeEngine{run: func(ctx context.Context, _ agentengine.TurnRequest, _ agentengine.EventSink) agentengine.TurnResult {
		close(engineStarted)
		<-ctx.Done()
		return agentengine.TurnResult{Status: agentengine.TurnCanceled}
	}}
	adapter, err := New(
		engine,
		&fakeRenderer{},
		WithParticipantWorkReporter(base),
		WithTurnControllerRegistrar(base),
		WithTurnIDGenerator(func() (agentengine.TurnID, error) { return "turn-stop-before-finish", nil }),
	)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	result := make(chan channel.Outcome, 1)
	go func() {
		outcome, _ := adapter.Run(context.Background(), channel.Binding{
			ParticipantID: "pt-worker", AgentID: "agent-worker",
		}, channel.Event{MessageID: "message-finish-stop", RoomID: "room-finish-stop", Text: "keep working"})
		result <- outcome
	}()
	select {
	case <-engineStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Engine turn")
	}
	starts, _, _, controller, _ := base.snapshot()
	if len(starts) != 1 || controller == nil {
		t.Fatalf("starts = %#v controller = %T", starts, controller)
	}
	lease := starts[0]
	// Simulate a stop that reached the registered controller without first
	// recording stop_requested on the lease (the rotation race).
	if err := controller.StopTurn(context.Background(), agentruntime.TurnRef{
		ParticipantID: lease.ParticipantID, RoomID: lease.RoomID, LeaseID: lease.LeaseID, RequestID: lease.RequestID,
	}); err != nil {
		t.Fatalf("StopTurn() error = %v", err)
	}
	select {
	case outcome := <-result:
		if outcome.Result.Status != agentengine.TurnCanceled {
			t.Fatalf("result = %+v", outcome.Result)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("turn did not stop")
	}
	_, _, finishes, _, _ := base.snapshot()
	if len(finishes) != 1 || finishes[0] != apitypes.ParticipantWorkOutcomeStopped {
		t.Fatalf("finishes = %#v", finishes)
	}
	base.mu.Lock()
	stopRequests := append([]apitypes.ParticipantWorkStopRequest(nil), base.stopRequests...)
	base.mu.Unlock()
	if len(stopRequests) != 1 || stopRequests[0].LeaseID != lease.LeaseID {
		t.Fatalf("stop requests = %#v, want current lease %s", stopRequests, lease.LeaseID)
	}
}

func TestAdapterRunRejectsAttachmentsWithoutResolver(t *testing.T) {
	engine := &fakeEngine{}
	renderer := &fakeRenderer{}
	adapter, err := New(engine, renderer, WithTurnIDGenerator(func() (agentengine.TurnID, error) { return "turn-fixed", nil }))
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	outcome, err := adapter.Run(context.Background(), channel.Binding{ParticipantID: "manager", AgentID: "u-manager"}, channel.Event{
		MessageID: "message-1",
		RoomID:    "room-1",
		Text:      "see file",
		Attachments: []channel.MessageAttachment{{
			ID: "attachment-1", Name: "report.pdf",
		}},
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if outcome.Result.Error == nil || outcome.Result.Error.Code != agentengine.ErrorFileUnavailable {
		t.Fatalf("result = %+v", outcome.Result)
	}
	if engine.request.ID != "" {
		t.Fatalf("engine unexpectedly called with request %+v", engine.request)
	}
	if len(renderer.complete) != 1 {
		t.Fatalf("complete calls = %d, want 1", len(renderer.complete))
	}
}

func TestAdapterRunKeepsRendererFailureOnEnginePath(t *testing.T) {
	engine := &fakeEngine{}
	renderer := &failingRenderer{emitErr: errors.New("store unavailable")}
	engine.run = func(ctx context.Context, _ agentengine.TurnRequest, sink agentengine.EventSink) agentengine.TurnResult {
		if err := sink.Emit(ctx, agentengine.TurnEvent{Kind: agentengine.TurnEventTextDelta, Text: "partial"}); err != nil {
			return agentengine.TurnResult{
				Status: agentengine.TurnFailed,
				Error:  &agentengine.TurnError{Code: agentengine.ErrorRuntimeFailed, Message: err.Error()},
			}
		}
		return agentengine.TurnResult{Status: agentengine.TurnSucceeded}
	}
	adapter, err := New(engine, renderer, WithTurnIDGenerator(func() (agentengine.TurnID, error) { return "turn-fixed", nil }))
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	outcome, err := adapter.Run(context.Background(), channel.Binding{ParticipantID: "manager", AgentID: "u-manager"}, channel.Event{
		MessageID: "message-1", RoomID: "room-1", Text: "hello",
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if outcome.Result.Error == nil || !strings.Contains(outcome.Result.Error.Message, "store unavailable") {
		t.Fatalf("result = %+v", outcome.Result)
	}
}

func TestAdapterHandleResetUsesEngineConversation(t *testing.T) {
	engine := &fakeEngine{}
	store := &transcriptRecorder{}
	var titleSources []string
	renderer := delivery.NewTranscriptRenderer(store, delivery.WithTaskTitleCallback(func(turn channel.TurnContext, _ string) {
		titleSources = append(titleSources, turn.SourceMessageID)
	}))
	adapter, err := New(engine, renderer)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	ctx := context.Background()
	binding := channel.Binding{ParticipantID: "manager", AgentID: "u-manager"}
	outcome, err := adapter.Handle(ctx, binding, channel.Event{
		MessageID: "message-new",
		RoomID:    "room-1",
		ChatType:  "direct",
		Text:      `<slash-command name="new" arg="conversation"></slash-command>`,
	})
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if outcome.Result.Status != agentengine.TurnSucceeded {
		t.Fatalf("result = %+v", outcome.Result)
	}
	if engine.request.ID != "" {
		t.Fatalf("engine unexpectedly ran request %+v", engine.request)
	}
	if string(engine.resetKey) == "" {
		t.Fatal("Reset conversation key is empty")
	}
	if len(store.messages) != 1 || !strings.Contains(store.messages[0], "Cleared my internal history") {
		t.Fatalf("reset acknowledgment was not delivered: %q", store.messages)
	}
	if len(titleSources) != 0 {
		t.Fatalf("reset offered title sources %v", titleSources)
	}

	if _, err := adapter.Handle(ctx, binding, channel.Event{
		MessageID: "message-question", RoomID: "room-1", ChatType: "direct", Text: "Inspect the login error",
	}); err != nil {
		t.Fatal(err)
	}
	if len(titleSources) != 1 || titleSources[0] != "message-question" {
		t.Fatalf("title sources = %v, want only the agent turn's prompt", titleSources)
	}
}

func TestAdapterHandleResetMapsEngineError(t *testing.T) {
	engine := &fakeEngine{reset: func(context.Context, agentengine.ConversationKey) error {
		return &agentengine.TurnError{Code: agentengine.ErrorRuntimeAdapterUnavailable, Message: "reset unavailable"}
	}}
	renderer := &fakeRenderer{}
	adapter, err := New(engine, renderer, WithTurnIDGenerator(func() (agentengine.TurnID, error) {
		return "turn-reset", nil
	}))
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	outcome, err := adapter.Handle(context.Background(), channel.Binding{ParticipantID: "manager", AgentID: "u-manager"}, channel.Event{
		MessageID: "message-new",
		RoomID:    "room-1",
		Text:      `<slash-command name="new" arg="conversation"></slash-command>`,
	})
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if outcome.Result.Status != agentengine.TurnFailed || outcome.Result.Error == nil ||
		outcome.Result.Error.Code != agentengine.ErrorRuntimeAdapterUnavailable {
		t.Fatalf("result = %+v", outcome.Result)
	}
	if len(renderer.complete) != 1 {
		t.Fatalf("complete calls = %d, want 1", len(renderer.complete))
	}
}

func TestAdapterDerivesStableScopedTurnIDFromSourceMessage(t *testing.T) {
	adapter, err := New(&fakeEngine{}, &fakeRenderer{})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	binding := channel.Binding{ID: "binding-a", ParticipantID: "pt-a", AgentID: "agent-a"}
	event := channel.Event{MessageID: "message-1", RoomID: "room-1", Text: "hello"}
	first, err := adapter.turnContext(binding, event)
	if err != nil {
		t.Fatal(err)
	}
	second, err := adapter.turnContext(binding, event)
	if err != nil {
		t.Fatal(err)
	}
	if first.TurnID == "" || first.TurnID != second.TurnID {
		t.Fatalf("Turn IDs = %q and %q, want one stable non-empty ID", first.TurnID, second.TurnID)
	}
	event.MessageID = "message-2"
	different, err := adapter.turnContext(binding, event)
	if err != nil {
		t.Fatal(err)
	}
	if different.TurnID == first.TurnID {
		t.Fatalf("different source messages shared Turn ID %q", first.TurnID)
	}
}

func TestAdapterHandleSkipsEmptyEvents(t *testing.T) {
	engine := &fakeEngine{}
	adapter, err := New(engine, &fakeRenderer{})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	outcome, err := adapter.Handle(context.Background(), channel.Binding{ParticipantID: "manager", AgentID: "u-manager"}, channel.Event{
		MessageID: "message-empty",
		RoomID:    "room-1",
	})
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if outcome.Turn.TurnID != "" || engine.request.ID != "" {
		t.Fatalf("empty event was executed: outcome=%+v request=%+v", outcome, engine.request)
	}
}

func (fakeConversation) PendingInteractions(context.Context, agentengine.ConversationKey) ([]agentengine.InteractionRequest, error) {
	return nil, nil
}
func (fakeConversation) GetInteraction(context.Context, agentengine.ConversationKey, string) (agentengine.InteractionRequest, error) {
	return agentengine.InteractionRequest{}, &agentengine.TurnError{Code: agentengine.ErrorInteractionNotFound, Message: "no interaction in this test fixture"}
}

func TestAdapterIncludesInheritedFilesAndDeduplicates(t *testing.T) {
	for _, current := range []bool{false, true} {
		t.Run(fmt.Sprint(current), func(t *testing.T) {
			engine := &fakeEngine{}
			resolver := &fakeAttachmentResolver{}
			adapter, err := New(engine, &fakeRenderer{}, WithAttachmentResolver(resolver))
			if err != nil {
				t.Fatal(err)
			}
			image := channel.MessageAttachment{ID: "image", Name: "drawing.png", MediaType: "image/png"}
			doc := channel.MessageAttachment{ID: "document", Name: "contract.docx"}
			event := channel.Event{RoomID: "room", MessageID: "reply", Text: "Read the attachments", ThreadContext: &channel.ThreadContext{Context: []channel.ThreadContextMessage{{ID: "root", Attachments: []channel.MessageAttachment{image, doc}}, {ID: "other", Attachments: []channel.MessageAttachment{image}}}}}
			if current {
				event.Attachments = []channel.MessageAttachment{image}
			}
			out, err := adapter.Run(context.Background(), channel.Binding{ID: "binding", AgentID: "worker", ParticipantID: "worker"}, event)
			if err != nil || out.Result.Status != agentengine.TurnSucceeded {
				t.Fatalf("run: %+v %v", out, err)
			}
			var ids []string
			for _, part := range engine.request.Input {
				if part.Kind == agentengine.InputPartFile {
					ids = append(ids, part.File.ID)
				}
			}
			if strings.Join(ids, ",") != "image,document" || resolver.released != 2 {
				t.Fatalf("file inputs: %v releases: %d", ids, resolver.released)
			}
		})
	}
}

func TestAdapterRejectsInheritedFilesWithoutResolver(t *testing.T) {
	engine := &fakeEngine{}
	adapter, _ := New(engine, &fakeRenderer{})
	out, err := adapter.Run(context.Background(), channel.Binding{ID: "binding", AgentID: "worker", ParticipantID: "worker"}, channel.Event{RoomID: "room", MessageID: "reply", Text: "Read", ThreadContext: &channel.ThreadContext{Context: []channel.ThreadContextMessage{{ID: "root", Attachments: []channel.MessageAttachment{{ID: "file"}}}}}})
	if err != nil || out.Result.Status != agentengine.TurnFailed || len(engine.request.Input) != 0 {
		t.Fatalf("missing resolver silently ignored inherited file: %+v %v", out, err)
	}
}

func TestAutonomousNotificationDoesNotPushBodyOrAttachments(t *testing.T) {
	engine := &fakeEngine{}
	adapter, err := New(engine, &fakeRenderer{}, WithRoomContextProvider(func(request roomtask.TurnContextRequest) (roomtask.PrivateTurnContext, error) {
		return roomtask.PrivateTurnContext{Role: roomtask.TurnRoleAutonomous, PolicyID: roomtask.TurnPolicyID(roomtask.TurnRoleAutonomous), Notification: &apitypes.UnreadNotification{RoomID: "r", ParticipantID: "pt-dev", Count: 2}, ScopeJSON: `{"room_id":"r"}`, SnapshotJSON: `{"unread":{"unread_count":2}}`, TurnJSON: `{"source_message_id":"m"}`, CollaborationGuide: "Review contributions before publishing"}, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	outcome, err := adapter.Run(context.Background(), channel.Binding{ID: "b", ParticipantID: "pt-dev", AgentID: "dev"}, channel.Event{MessageID: "m", RoomID: "r", Text: "private source body", Attachments: []channel.MessageAttachment{{ID: "file"}}})
	if err != nil {
		t.Fatal(err)
	}
	if !outcome.Turn.Autonomous {
		t.Fatalf("autonomous room mode lost: %+v", outcome.Turn)
	}
	text := ""
	for _, part := range engine.request.Input {
		if part.Kind == agentengine.InputPartFile {
			t.Fatal("eager attachment input")
		}
		text += part.Text
	}
	if strings.Contains(text, "private source body") || strings.Contains(text, "Current message:") || !strings.Contains(text, "messages_read") || !strings.Contains(text, "Review contributions before publishing") {
		t.Fatalf("input=%s", text)
	}
}

func TestRoomGuideIsRefreshedAfterNativeCompaction(t *testing.T) {
	engine := &fakeEngine{}
	inputs := []string{}
	engine.run = func(ctx context.Context, request agentengine.TurnRequest, sink agentengine.EventSink) agentengine.TurnResult {
		inputs = append(inputs, request.Input[0].Text)
		if len(inputs) == 2 {
			if err := sink.Emit(ctx, agentengine.TurnEvent{Kind: agentengine.TurnEventActivityUpdate, Activity: &agentengine.ActivityUpdate{Kind: "context_usage", Payload: map[string]any{"compacting": true}}}); err != nil {
				t.Fatal(err)
			}
		}
		return agentengine.TurnResult{Status: agentengine.TurnSucceeded}
	}
	adapter, _ := New(engine, &fakeRenderer{}, WithRoomContextProvider(func(roomtask.TurnContextRequest) (roomtask.PrivateTurnContext, error) {
		return roomtask.PrivateTurnContext{Role: roomtask.TurnRoleAutonomous, PolicyID: roomtask.TurnPolicyID(roomtask.TurnRoleAutonomous), ScopeJSON: `{}`, SnapshotJSON: `{}`, TurnJSON: `{}`, CollaborationGuide: "Review before publishing"}, nil
	}))
	binding := channel.Binding{ID: "dev", ParticipantID: "dev", AgentID: "dev"}
	for i := range 3 {
		if _, err := adapter.Run(context.Background(), binding, channel.Event{MessageID: fmt.Sprint(i), RoomID: "room", Text: "continue"}); err != nil {
			t.Fatal(err)
		}
	}
	if !strings.Contains(inputs[0], "Review before publishing") || strings.Contains(inputs[1], "Review before publishing") || !strings.Contains(inputs[2], "Review before publishing") {
		t.Fatal(inputs)
	}
}

// The steer capability follows the runtime: only an agent whose runtime reads
// the turn input updates may advertise that guidance will reach its turn.
type fakeEngineWithAgents struct {
	fakeEngine
	runtimeKind string
}

func (f *fakeEngineWithAgents) Agents() agentengine.AgentInterface {
	return fakeAgents{AgentInterface: nil, runtimeKind: f.runtimeKind}
}

type fakeAgents struct {
	agentengine.AgentInterface
	runtimeKind string
}

func (f fakeAgents) Get(context.Context, string, agentengine.AgentGetOptions) (agentengine.Agent, error) {
	return agentengine.Agent{Status: agentengine.AgentStatus{RuntimeKind: f.runtimeKind}}, nil
}

func TestAdapterRunAdvertisesSteerOnlyForARuntimeThatReadsTurnInputs(t *testing.T) {
	for _, tc := range []struct {
		name string
		kind string
		want bool
	}{
		{name: "codex", kind: agentruntime.KindCodex, want: true},
		{name: "dsh", kind: agentruntime.KindDSH, want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reporter := newRecordingWorkReporter()
			adapter, err := New(
				&fakeEngineWithAgents{runtimeKind: tc.kind},
				&fakeRenderer{},
				WithParticipantWorkReporter(reporter),
				WithTurnIDGenerator(func() (agentengine.TurnID, error) { return "turn-steer", nil }),
			)
			if err != nil {
				t.Fatalf("New() error = %v", err)
			}
			if _, err := adapter.Run(context.Background(), channel.Binding{
				ParticipantID: "pt-worker", AgentID: "agent-worker",
			}, channel.Event{MessageID: "message-steer", RoomID: "room-steer", Text: "handle this"}); err != nil {
				t.Fatalf("Run() error = %v", err)
			}
			_, statuses, _, _, _ := reporter.snapshot()
			if len(statuses) != 1 {
				t.Fatalf("status updates = %#v", statuses)
			}
			if got := slices.Contains(statuses[0].Capabilities, apitypes.ParticipantWorkCapabilitySteerV1); got != tc.want {
				t.Fatalf("steer capability advertised = %v for runtime %q, capabilities = %#v", got, tc.kind, statuses[0].Capabilities)
			}
		})
	}
}

// The closing sentence of the unread notice is shared with #1083. Rewriting this
// file during a merge dropped it once already, so it is asserted here.
func TestUnreadNoticeKeepsTheSharedReplyAndSilenceRule(t *testing.T) {
	adapter := &Adapter{
		unreadUpdates: func(string, string, string, uint64) (apitypes.UnreadNotification, bool) {
			return apitypes.UnreadNotification{Through: 1, Count: 2}, true
		},
	}

	_, input := adapter.unreadLatest(channel.Binding{ParticipantID: "pt-worker"}, channel.Event{RoomID: "room-1", MessageID: "message-1"})(0)
	if !strings.Contains(input, "Follow the shared reply and silence rules after reading.") {
		t.Fatalf("notice lost the shared rule sentence: %q", input)
	}
}
