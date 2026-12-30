package interaction

import (
	"context"
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"csgclaw/internal/activity"
	"csgclaw/internal/agentengine"
	"csgclaw/internal/agentengine/enginetest"
	"csgclaw/internal/agenttask"
	"csgclaw/internal/channel"
	"csgclaw/internal/channel/csgclaw/binding"
	"csgclaw/internal/channel/csgclaw/execution"
	"csgclaw/internal/im"
	"csgclaw/internal/scheduledtask"
	"csgclaw/internal/taskcore"
)

type transientSubmitter struct {
	manager  *binding.Manager
	attempts atomic.Int32
}

func (s *transientSubmitter) Submit(b channel.Binding, event channel.Event) error {
	if s.attempts.Add(1) == 1 {
		return errors.New("temporary queue failure")
	}
	return s.manager.Submit(b, event)
}
func (s *transientSubmitter) IsCurrent(id channel.BindingID, key agentengine.ConversationKey, source string) bool {
	return s.manager.IsCurrent(id, key, source)
}
func (s *transientSubmitter) ContinuationStatus(id channel.BindingID, key agentengine.ConversationKey, source string) (bool, bool, error) {
	return s.manager.ContinuationStatus(id, key, source)
}

func TestScheduledQuestionRestartDeliversContinuationToRealTaskService(t *testing.T) {
	now := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
	coreStore, err := taskcore.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	core := taskcore.NewService(taskcore.WithStore(coreStore))
	tasks := agenttask.NewService(core, im.NewService(), nil, nil)
	scheduleStore, err := scheduledtask.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	scheduler, err := scheduledtask.NewService(scheduleStore, tasks, scheduledtask.WithNowFunc(func() time.Time { return now }))
	if err != nil {
		t.Fatal(err)
	}
	_, err = scheduler.Create(scheduledtask.CreateInput{Title: "Check", AgentID: "agent-1", Prompt: "Check", Recurrence: scheduledtask.RecurrenceInterval, ScheduleDetail: &scheduledtask.ScheduleDetail{IntervalMinutes: 1}, FirstRunAt: now, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	runs := scheduler.TriggerDue(t.Context())
	if len(runs) != 1 {
		t.Fatalf("runs: %+v", runs)
	}
	task, _ := core.Get(runs[0].TaskID)
	source := "agent-task-" + task.ID + "-created"
	if ok, err := scheduler.BeginScheduledTurn(task.RoomID, source, "agent-1"); err != nil || !ok {
		t.Fatalf("begin: %t %v", ok, err)
	}
	_, engine, turn, request := detachedFixture(t)
	turn.RoomID, turn.AgentID, turn.ScheduledSourceID, turn.SourceMessageID = task.RoomID, "agent-1", source, source
	turn.ChatType, turn.BindingID, turn.ParticipantID = "direct", "binding-1", "participant-1"
	path := filepath.Join(t.TempDir(), "interactions.json")
	first := NewCoordinator(engine, staticParticipants{})
	if err := first.ConfigurePersistence(path); err != nil {
		t.Fatal(err)
	}
	if _, err := first.Bind(turn, request); err != nil {
		t.Fatal(err)
	}
	// Simulate a crash after persisting the detached question, but before the
	// producing turn's waiting outcome was saved.
	first.Close()

	core = taskcore.NewService(taskcore.WithStore(coreStore))
	tasks = agenttask.NewService(core, im.NewService(), nil, nil)
	scheduler, err = scheduledtask.NewService(scheduleStore, tasks, scheduledtask.WithNowFunc(func() time.Time { return now }))
	if err != nil {
		t.Fatal(err)
	}
	newEngine := enginetest.NewMemoryClient(agentengine.Agent{ID: "agent-1", Spec: agentengine.AgentSpec{Name: "worker", Runtime: agentengine.RuntimeSpec{Adapter: "codex"}}, Status: agentengine.AgentStatus{State: agentengine.AgentStateRunning, Ready: true}})
	newEngine.SetTurnBehavior(func(context.Context, string, agentengine.TurnRequest, agentengine.EventSink) agentengine.TurnResult {
		return agentengine.TurnResult{Status: agentengine.TurnSucceeded, Output: "continued", Dispatched: true}
	})
	restarted := NewCoordinator(newEngine, staticParticipants{})
	defer restarted.Close()
	if err := restarted.ConfigurePersistence(path); err != nil {
		t.Fatal(err)
	}
	restarted.SetScheduledWaitRecovery(scheduler.RecoverScheduledWait)
	adapter, err := execution.New(newEngine, nil, execution.WithScheduledTurnLifecycle(scheduler.BeginScheduledTurn, scheduler.EndScheduledTurn), execution.WithScheduledContinuationAdmitted(restarted.AcknowledgeContinuation))
	if err != nil {
		t.Fatal(err)
	}
	manager, err := binding.NewManager(adapter)
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Close()
	if err := manager.Ensure(channel.Binding{ID: string(turn.BindingID), AgentID: turn.AgentID, ParticipantID: turn.ParticipantID, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	submitter := &transientSubmitter{manager: manager}
	restarted.SetSubmitter(submitter)
	_, err = restarted.Respond(t.Context(), activity.UserInputResponseRequest{Channel: "csgclaw", RoomID: task.RoomID, ActivityID: request.ID, ResponderID: "user-admin", Response: activity.RequestUserInputResponse{Answers: map[string]activity.RequestUserInputAnswer{"choice": {Answers: []string{"user_note: proceed"}}}}})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		got, _ := core.Get(task.ID)
		if got.Status == taskcore.StatusCompleted && got.Result == "continued" {
			if submitter.attempts.Load() < 2 {
				t.Fatalf("submit attempts = %d", submitter.attempts.Load())
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	got, _ := core.Get(task.ID)
	t.Fatalf("scheduled task not completed: %+v", got)
}
