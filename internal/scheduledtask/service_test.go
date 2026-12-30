package scheduledtask

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"csgclaw/internal/agenttask"
	"csgclaw/internal/im"
	"csgclaw/internal/taskcore"
)

func TestFailedAssignmentTurnAllowsNextMinute(t *testing.T) {
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	core := taskcore.NewService()
	agentTasks := agenttask.NewService(core, im.NewService(), nil, nil)
	store, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(store, agentTasks, WithNowFunc(func() time.Time { return now }))
	if err != nil {
		t.Fatal(err)
	}
	item, err := svc.Create(CreateInput{Title: "Check", AgentID: "agent-worker", Prompt: "Check", Recurrence: RecurrenceInterval, ScheduleDetail: &ScheduleDetail{IntervalMinutes: 1}, FirstRunAt: now, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	runs := svc.TriggerDue(t.Context())
	if len(runs) != 1 {
		t.Fatalf("first runs = %+v", runs)
	}
	task, ok := core.Get(runs[0].TaskID)
	if !ok {
		t.Fatal("generated task missing")
	}
	if err := agentTasks.FailScheduledTurn(task.RoomID, "agent-task-"+task.ID+"-created", "agent-worker", "model failed"); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Minute)
	runs = svc.TriggerDue(t.Context())
	if len(runs) != 1 || runs[0].TaskID == task.ID {
		t.Fatalf("next minute runs = %+v", runs)
	}
	history := svc.Runs(item.ID)
	if len(history) != 2 || history[1].Status != StatusFailed || history[1].Error != "model failed" {
		t.Fatalf("history = %+v", history)
	}
	if len(svc.TriggerDue(t.Context())) != 0 {
		t.Fatal("duplicate run")
	}
}

func TestCreateAndTriggerDueAdvancesSchedule(t *testing.T) {
	now := time.Date(2026, 7, 7, 10, 40, 0, 0, time.Local)
	svc := newTestService(t, now)
	item, err := svc.Create(CreateInput{
		Title:      "Daily check",
		AgentID:    "u-worker",
		Prompt:     "Summarize open work.",
		Recurrence: RecurrenceDaily,
		FirstRunAt: now.Add(-time.Minute),
		Enabled:    true,
	})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	runs := svc.TriggerDue(context.Background())
	if len(runs) != 1 {
		t.Fatalf("TriggerDue() runs len = %d, want 1", len(runs))
	}
	if runs[0].Status != StatusFailed || runs[0].ScheduledTaskID != item.ID {
		t.Fatalf("TriggerDue() run = %+v, want failed run for scheduled task", runs[0])
	}
	got := svc.List()[0]
	if !got.Enabled {
		t.Fatalf("scheduled task enabled = false, want true")
	}
	if !got.NextRunAt.After(now) {
		t.Fatalf("NextRunAt = %s, want after %s", got.NextRunAt, now)
	}
	if got.LastRunAt == nil || !got.LastRunAt.Equal(now) {
		t.Fatalf("LastRunAt = %v, want %s", got.LastRunAt, now)
	}
}

func TestTriggerDueSkipsOccurrenceChangedBeforeDispatch(t *testing.T) {
	now := time.Date(2026, 7, 7, 10, 40, 0, 0, time.UTC)
	for _, action := range []string{"delete", "disable", "reschedule"} {
		t.Run(action, func(t *testing.T) {
			svc := newTestService(t, now)
			item, err := svc.Create(CreateInput{
				Title: "Daily check", AgentID: "u-worker", Prompt: "Summarize open work.",
				Recurrence: RecurrenceDaily, FirstRunAt: now, Enabled: true,
			})
			if err != nil {
				t.Fatal(err)
			}

			// Agent validation runs after collecting due tasks and before reserving a run.
			var changed bool
			svc.SetAgentCheck(func(string) error {
				if changed {
					return nil
				}
				changed = true
				switch action {
				case "delete":
					err = svc.Delete(item.ID)
				case "disable":
					enabled := false
					_, err = svc.Update(UpdateInput{ID: item.ID, Enabled: &enabled})
				case "reschedule":
					next := now.Add(time.Hour)
					_, err = svc.Update(UpdateInput{ID: item.ID, NextRunAt: &next})
				}
				if err != nil {
					t.Fatal(err)
				}
				return nil
			})
			if runs := svc.TriggerDue(t.Context()); len(runs) != 0 {
				t.Fatalf("TriggerDue dispatched an obsolete occurrence: %+v", runs)
			}
			if runs := svc.Runs(item.ID); len(runs) != 0 {
				t.Fatalf("obsolete occurrence left a persisted run: %+v", runs)
			}
		})
	}
}

func TestRunNowDoesNotAdvanceSchedule(t *testing.T) {
	now := time.Date(2026, 7, 7, 10, 40, 0, 0, time.Local)
	svc := newTestService(t, now)
	nextRunAt := now.Add(time.Hour)
	item, err := svc.Create(CreateInput{
		Title:      "Weekly check",
		AgentID:    "worker",
		Prompt:     "Report status.",
		Recurrence: RecurrenceWeekly,
		FirstRunAt: nextRunAt,
		Enabled:    true,
	})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if _, err := svc.RunNow(context.Background(), item.ID); err != nil {
		t.Fatalf("RunNow() error = %v", err)
	}
	got := svc.List()[0]
	if !got.NextRunAt.Equal(nextRunAt) {
		t.Fatalf("NextRunAt = %s, want unchanged %s", got.NextRunAt, nextRunAt)
	}
	if runs := svc.Runs(item.ID); len(runs) != 1 {
		t.Fatalf("Runs() len = %d, want 1", len(runs))
	}
}

func TestCreateRejectsExpirationBeforeFirstRun(t *testing.T) {
	now := time.Date(2026, 7, 7, 10, 40, 0, 0, time.Local)
	svc := newTestService(t, now)
	expiresAt := now.Add(time.Hour)
	if _, err := svc.Create(CreateInput{
		Title:      "Daily check",
		AgentID:    "worker",
		Prompt:     "Report status.",
		Recurrence: RecurrenceDaily,
		FirstRunAt: now.Add(2 * time.Hour),
		ExpiresAt:  &expiresAt,
		Enabled:    true,
	}); err == nil {
		t.Fatal("Create() error = nil, want expiration validation error")
	}
	if got := svc.List(); len(got) != 0 {
		t.Fatalf("List() len = %d, want 0 after rejected create", len(got))
	}
}

func TestUpdateRejectsExpirationBeforeNextRun(t *testing.T) {
	now := time.Date(2026, 7, 7, 10, 40, 0, 0, time.Local)
	svc := newTestService(t, now)
	item, err := svc.Create(CreateInput{
		Title:      "Daily check",
		AgentID:    "worker",
		Prompt:     "Report status.",
		Recurrence: RecurrenceDaily,
		FirstRunAt: now.Add(time.Hour),
		Enabled:    true,
	})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	expiresAt := now.Add(30 * time.Minute)
	expiresAtUpdate := &expiresAt
	if _, err := svc.Update(UpdateInput{ID: item.ID, ExpiresAt: &expiresAtUpdate}); err == nil {
		t.Fatal("Update() error = nil, want expiration validation error")
	}
	got := svc.List()[0]
	if got.ExpiresAt != nil {
		t.Fatalf("ExpiresAt = %v, want unchanged nil after rejected update", got.ExpiresAt)
	}
}

func TestUpdateAllowsDisabledCompletedOnceTask(t *testing.T) {
	now := time.Date(2026, 7, 7, 10, 40, 0, 0, time.Local)
	svc := newTestService(t, now)
	item, err := svc.Create(CreateInput{
		Title:      "One shot",
		AgentID:    "worker",
		Prompt:     "Report once.",
		Recurrence: RecurrenceOnce,
		FirstRunAt: now.Add(-time.Minute),
		Enabled:    true,
	})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	svc.TriggerDue(context.Background())

	disabled := false
	if _, err := svc.Update(UpdateInput{ID: item.ID, Enabled: &disabled}); err != nil {
		t.Fatalf("Update(disabled completed once) error = %v", err)
	}
}

func TestRunNowDueOnceTaskAdvancesScheduleAndPreventsAutoDuplicate(t *testing.T) {
	now := time.Date(2026, 7, 7, 10, 40, 0, 0, time.Local)
	runner := &fakeAgentTaskRunner{}
	svc := newTestServiceWithRunner(t, now, runner)
	item, err := svc.Create(CreateInput{
		Title:      "One shot",
		AgentID:    "worker",
		Prompt:     "Report once.",
		Recurrence: RecurrenceOnce,
		FirstRunAt: now.Add(-time.Minute),
		Enabled:    true,
	})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if _, err := svc.RunNow(context.Background(), item.ID); err != nil {
		t.Fatalf("RunNow() error = %v", err)
	}
	got := svc.List()[0]
	if got.Enabled {
		t.Fatalf("scheduled task enabled = true, want false")
	}
	if !got.NextRunAt.IsZero() {
		t.Fatalf("NextRunAt = %s, want zero", got.NextRunAt)
	}
	if runs := svc.TriggerDue(context.Background()); len(runs) != 0 {
		t.Fatalf("TriggerDue() runs len = %d, want 0", len(runs))
	}
	if len(runner.tasks) != 1 {
		t.Fatalf("created tasks len = %d, want 1", len(runner.tasks))
	}
}

func TestRunNowRejectsWhenGeneratedTaskIsActive(t *testing.T) {
	now := time.Date(2026, 7, 7, 10, 40, 0, 0, time.Local)
	runner := &fakeAgentTaskRunner{}
	svc := newTestServiceWithRunner(t, now, runner)
	item, err := svc.Create(CreateInput{
		Title:      "Manual check",
		AgentID:    "worker",
		Prompt:     "Report status.",
		Recurrence: RecurrenceDaily,
		FirstRunAt: now.Add(time.Hour),
		Enabled:    true,
	})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if _, err := svc.RunNow(context.Background(), item.ID); err != nil {
		t.Fatalf("RunNow(first) error = %v", err)
	}
	if _, err := svc.RunNow(context.Background(), item.ID); err != ErrActiveTask {
		t.Fatalf("RunNow(second) error = %v, want ErrActiveTask", err)
	}
}

func TestMigratedGeneratedTaskPreventsScheduledDuplicate(t *testing.T) {
	now := time.Date(2026, 8, 3, 10, 0, 0, 0, time.UTC)
	taskRoot := t.TempDir()
	taskID := "task-scheduled-run-1"
	dir := filepath.Join(taskRoot, taskID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	legacyTask := taskcore.Task{
		ID:             taskID,
		AssignmentType: taskcore.AssignmentTypeAgent,
		AssignmentID:   "agent-worker",
		Title:          "Scheduled work",
		Status:         taskcore.StatusInProgress,
		CreatedBy:      schedulerCreatedBy,
		AssignedTo:     "pt-worker",
		CreatedAt:      now.Add(-time.Hour),
		UpdatedAt:      now.Add(-time.Hour),
	}
	data, err := json.MarshalIndent(legacyTask, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "root.json"), append(data, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	taskStore, err := taskcore.NewStore(taskRoot)
	if err != nil {
		t.Fatalf("NewStore() legacy migration error = %v", err)
	}
	core := taskcore.NewService(taskcore.WithStore(taskStore))
	agentTasks := agenttask.NewService(core, nil, nil, nil)
	if tasks := agentTasks.List(); len(tasks) != 1 || tasks[0].ID != taskID {
		t.Fatalf("migrated Agent tasks = %+v", tasks)
	}

	scheduledID := "scheduled-task-1"
	scheduleStore := &flakyStore{state: state{
		NextTaskID: 2,
		NextRunID:  2,
		Tasks: []Task{{
			ID: scheduledID, Title: "Scheduled work", AgentID: "agent-worker",
			Prompt: "Continue work", Recurrence: RecurrenceDaily, Enabled: true,
			NextRunAt: now.Add(-time.Minute), CreatedAt: now.Add(-time.Hour), UpdatedAt: now.Add(-time.Hour),
		}},
		Runs: []Run{{ID: "scheduled-run-1", ScheduledTaskID: scheduledID, TriggeredAt: now.Add(-time.Hour), Status: StatusTriggered, TaskID: taskID}},
	}}
	svc, err := NewService(scheduleStore, agentTasks, WithNowFunc(func() time.Time { return now }))
	if err != nil {
		t.Fatal(err)
	}
	if runs := svc.TriggerDue(context.Background()); len(runs) != 0 {
		t.Fatalf("TriggerDue() created duplicate runs after migration: %+v", runs)
	}
	if len(scheduleStore.state.Runs) != 1 {
		t.Fatalf("stored runs = %+v, want original run only", scheduleStore.state.Runs)
	}
}

func TestRestartRecoversStaleAssignedRunAndDoesNotDuplicate(t *testing.T) {
	now := time.Date(2026, 12, 21, 16, 45, 0, 0, time.UTC)
	triggeredAt := now.Add(-5 * 24 * time.Hour)
	nextRunAt := triggeredAt.Add(15 * time.Minute)
	runner := &fakeAgentTaskRunner{tasks: []taskcore.Task{{
		ID: "task-scheduled-run-1", AssignmentType: taskcore.AssignmentTypeAgent,
		AssignmentID: "worker", Status: taskcore.StatusAssigned,
		CreatedAt: triggeredAt, UpdatedAt: triggeredAt,
	}}}
	store := &flakyStore{state: state{
		NextTaskID: 2,
		NextRunID:  2,
		Tasks: []Task{{
			ID: "scheduled-task-1", Title: "Daily check", AgentID: "worker", Prompt: "Check",
			Recurrence: RecurrenceDaily, Enabled: true, NextRunAt: nextRunAt,
			CreatedAt: triggeredAt, UpdatedAt: triggeredAt,
		}},
		Runs: []Run{{ID: "scheduled-run-1", ScheduledTaskID: "scheduled-task-1", TriggeredAt: triggeredAt, Status: StatusTriggered, TaskID: "task-scheduled-run-1"}},
	}}
	svc, err := NewService(store, nil, WithNowFunc(func() time.Time { return now }), WithAgentTaskRunner(runner))
	if err != nil {
		t.Fatal(err)
	}
	runs := svc.TriggerDue(t.Context())
	if len(runs) != 1 || runs[0].TaskID == "task-scheduled-run-1" {
		t.Fatalf("TriggerDue(restart) = %+v, want one new run after retiring the stale task", runs)
	}
	if len(runner.tasks) != 2 || runner.tasks[0].Status != taskcore.StatusFailed {
		t.Fatalf("generated tasks after recovery = %+v, want one failed legacy task and one new task", runner.tasks)
	}
	if got := svc.Runs("scheduled-task-1"); len(got) != 2 || got[1].Status != StatusFailed || got[1].Error == "" {
		t.Fatalf("runs after recovery = %+v, want failed legacy run and one new run", got)
	}
	updated := svc.List()[0]
	if updated.LastRunAt == nil || !updated.LastRunAt.Equal(now) || !updated.NextRunAt.After(now) {
		t.Fatalf("schedule after recovery = %+v, want new run recorded and next occurrence advanced", updated)
	}
	if runs := svc.TriggerDue(t.Context()); len(runs) != 0 || len(runner.tasks) != 2 {
		t.Fatalf("second recovery created a duplicate: runs=%+v tasks=%d", runs, len(runner.tasks))
	}
}

func TestRealServiceRecoversAllStaleAssignmentsAfterRestart(t *testing.T) {
	now := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
	coreStore, err := taskcore.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	core := taskcore.NewService(taskcore.WithStore(coreStore))
	agentTasks := agenttask.NewService(core, im.NewService(), nil, nil)
	store, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	initial := state{
		NextTaskID: 2, NextRunID: 4,
		Tasks: []Task{{ID: "scheduled-task-1", Title: "Check", AgentID: "agent-worker", Prompt: "Check", Recurrence: RecurrenceInterval, ScheduleDetail: &ScheduleDetail{IntervalMinutes: 1}, Enabled: true, NextRunAt: now.Add(-time.Minute)}},
	}
	for i := 1; i <= 3; i++ {
		id := fmt.Sprintf("task-scheduled-run-%d", i)
		if _, err := agentTasks.CreateAgentTask(t.Context(), agenttask.CreateInput{ID: id, AgentID: "agent-worker", Title: "Check", CreatedBy: "scheduler", NewTaskSession: true}); err != nil {
			t.Fatal(err)
		}
		initial.Runs = append(initial.Runs, Run{ID: fmt.Sprintf("scheduled-run-%d", i), ScheduledTaskID: "scheduled-task-1", TaskID: id, Status: StatusTriggered, TriggeredAt: now.Add(-time.Duration(34-i) * time.Minute)})
	}
	if err := store.Save(initial); err != nil {
		t.Fatal(err)
	}
	core = taskcore.NewService(taskcore.WithStore(coreStore))
	agentTasks = agenttask.NewService(core, im.NewService(), nil, nil)
	svc, err := NewService(store, agentTasks, WithNowFunc(func() time.Time { return now }))
	if err != nil {
		t.Fatal(err)
	}
	runs := svc.TriggerDue(t.Context())
	if len(runs) != 1 || runs[0].TaskID != "task-scheduled-run-4" {
		t.Fatalf("recovered schedule should trigger once: %+v", runs)
	}
	for i := 1; i <= 3; i++ {
		id := fmt.Sprintf("task-scheduled-run-%d", i)
		task, ok := core.Get(id)
		if !ok || task.Status != taskcore.StatusFailed || task.Error != "scheduled task timed out before execution started" {
			t.Fatalf("legacy task %s = %+v", id, task)
		}
		events := core.Events(id)
		if len(events) == 0 || events[len(events)-1].Type != taskcore.EventTaskFailed {
			t.Fatalf("missing failed event for %s: %+v", id, events)
		}
	}
	for _, run := range svc.Runs("scheduled-task-1") {
		if run.ID != runs[0].ID && (run.Status != StatusFailed || run.Error == "") {
			t.Fatalf("legacy run not reconciled: %+v", run)
		}
	}
	core = taskcore.NewService(taskcore.WithStore(coreStore))
	agentTasks = agenttask.NewService(core, im.NewService(), nil, nil)
	restarted, err := NewService(store, agentTasks, WithNowFunc(func() time.Time { return now }))
	if err != nil {
		t.Fatal(err)
	}
	if duplicate := restarted.TriggerDue(t.Context()); len(duplicate) != 0 {
		t.Fatalf("restart created duplicate: %+v", duplicate)
	}
	for i := 1; i <= 3; i++ {
		got, ok := core.Get(fmt.Sprintf("task-scheduled-run-%d", i))
		if !ok || got.Status != taskcore.StatusFailed {
			t.Fatalf("reloaded legacy task = %+v", got)
		}
	}
}

func TestRealServiceOlderRunningTaskBlocksNewRun(t *testing.T) {
	now := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
	core := taskcore.NewService()
	agentTasks := agenttask.NewService(core, im.NewService(), nil, nil)
	first, err := agentTasks.CreateAgentTask(t.Context(), agenttask.CreateInput{ID: "task-scheduled-run-1", AgentID: "agent-worker", Title: "Check", CreatedBy: "scheduler", NewTaskSession: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := agentTasks.Claim(agenttask.ClaimInput{TaskID: first.ID, ParticipantID: first.AssignedTo}); err != nil {
		t.Fatal(err)
	}
	if _, err := agentTasks.CreateAgentTask(t.Context(), agenttask.CreateInput{ID: "task-scheduled-run-2", AgentID: "agent-worker", Title: "Check", CreatedBy: "scheduler", NewTaskSession: true}); err != nil {
		t.Fatal(err)
	}
	store := &flakyStore{state: state{NextTaskID: 2, NextRunID: 3,
		Tasks: []Task{{ID: "scheduled-task-1", Title: "Check", AgentID: "agent-worker", Prompt: "Check", Recurrence: RecurrenceInterval, ScheduleDetail: &ScheduleDetail{IntervalMinutes: 1}, Enabled: true, NextRunAt: now.Add(-time.Minute)}},
		Runs:  []Run{{ID: "scheduled-run-1", ScheduledTaskID: "scheduled-task-1", TaskID: first.ID, Status: StatusTriggered, TriggeredAt: now.Add(-time.Hour)}, {ID: "scheduled-run-2", ScheduledTaskID: "scheduled-task-1", TaskID: "task-scheduled-run-2", Status: StatusTriggered, TriggeredAt: now.Add(-40 * time.Minute)}},
	}}
	svc, err := NewService(store, agentTasks, WithNowFunc(func() time.Time { return now }))
	if err != nil {
		t.Fatal(err)
	}
	if runs := svc.TriggerDue(t.Context()); len(runs) != 0 {
		t.Fatalf("running historical task must block dispatch: %+v", runs)
	}
	got, _ := core.Get(first.ID)
	if got.Status != taskcore.StatusInProgress {
		t.Fatalf("running task changed: %+v", got)
	}
	other, _ := core.Get("task-scheduled-run-2")
	if other.Status != taskcore.StatusFailed {
		t.Fatalf("stale task not retired: %+v", other)
	}
}

func TestFailedRunWithPendingAssignmentRecovers(t *testing.T) {
	now := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
	core := taskcore.NewService()
	tasks := agenttask.NewService(core, im.NewService(), nil, nil)
	if _, err := tasks.CreateAgentTask(t.Context(), agenttask.CreateInput{ID: "task-scheduled-run-1", AgentID: "agent-worker", Title: "Check", CreatedBy: "scheduler", NewTaskSession: true}); err != nil {
		t.Fatal(err)
	}
	store := &flakyStore{state: state{NextTaskID: 2, NextRunID: 2,
		Tasks: []Task{{ID: "scheduled-task-1", Title: "Check", AgentID: "agent-worker", Prompt: "Check", Recurrence: RecurrenceInterval, ScheduleDetail: &ScheduleDetail{IntervalMinutes: 1}, Enabled: true, NextRunAt: now.Add(-time.Minute)}},
		Runs:  []Run{{ID: "scheduled-run-1", ScheduledTaskID: "scheduled-task-1", TaskID: "task-scheduled-run-1", Status: StatusFailed, Error: "delivery failed", TriggeredAt: now.Add(-time.Hour)}},
	}}
	svc, err := NewService(store, tasks, WithNowFunc(func() time.Time { return now }))
	if err != nil {
		t.Fatal(err)
	}
	if runs := svc.TriggerDue(t.Context()); len(runs) != 1 {
		t.Fatalf("failed run blocked schedule: %+v", runs)
	}
	got, _ := core.Get("task-scheduled-run-1")
	if got.Status != taskcore.StatusFailed {
		t.Fatalf("task = %+v", got)
	}
	if history := svc.Runs("scheduled-task-1"); history[1].Error != "delivery failed" {
		t.Fatalf("original run error lost: %+v", history)
	}
}

func TestLegacyAssignmentWithUnknownExecutionIsNotRetired(t *testing.T) {
	now := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
	core := taskcore.NewService()
	tasks := agenttask.NewService(core, im.NewService(), nil, nil)
	task, err := tasks.CreateAgentTask(t.Context(), agenttask.CreateInput{ID: "task-scheduled-run-1", AgentID: "agent-worker", Title: "Check", CreatedBy: "scheduler", NewTaskSession: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := core.Mutate(task.ID, func(s *taskcore.Snapshot, _ func() (string, error)) error { s.Root.ScheduledTurnState = ""; return nil }); err != nil {
		t.Fatal(err)
	}
	store := &flakyStore{state: state{NextTaskID: 2, NextRunID: 2,
		Tasks: []Task{{ID: "scheduled-task-1", Title: "Check", AgentID: "agent-worker", Prompt: "Check", Recurrence: RecurrenceInterval, ScheduleDetail: &ScheduleDetail{IntervalMinutes: 1}, Enabled: true, NextRunAt: now.Add(-time.Minute)}},
		Runs:  []Run{{ID: "scheduled-run-1", ScheduledTaskID: "scheduled-task-1", TaskID: task.ID, Status: StatusTriggered, TriggeredAt: now.Add(-time.Hour)}},
	}}
	svc, err := NewService(store, tasks, WithNowFunc(func() time.Time { return now }))
	if err != nil {
		t.Fatal(err)
	}
	if runs := svc.TriggerDue(t.Context()); len(runs) != 0 {
		t.Fatalf("unknown legacy task dispatched duplicate: %+v", runs)
	}
	got, _ := core.Get(task.ID)
	if got.Status != taskcore.StatusAssigned {
		t.Fatalf("unknown legacy task changed: %+v", got)
	}
}

func TestScheduledOutcomeSurvivesTaskStoreFailureAndRestart(t *testing.T) {
	now := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
	root := t.TempDir()
	coreStore, err := taskcore.NewStore(root)
	if err != nil {
		t.Fatal(err)
	}
	core := taskcore.NewService(taskcore.WithStore(coreStore))
	tasks := agenttask.NewService(core, im.NewService(), nil, nil)
	store, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(store, tasks, WithNowFunc(func() time.Time { return now }))
	if err != nil {
		t.Fatal(err)
	}
	_, err = svc.Create(CreateInput{Title: "Check", AgentID: "agent-worker", Prompt: "Check", Recurrence: RecurrenceInterval, ScheduleDetail: &ScheduleDetail{IntervalMinutes: 1}, FirstRunAt: now, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	runs := svc.TriggerDue(t.Context())
	if len(runs) != 1 {
		t.Fatalf("initial runs: %+v", runs)
	}
	task, _ := core.Get(runs[0].TaskID)
	source := "agent-task-" + task.ID + "-created"
	if ok, err := svc.BeginScheduledTurn(task.RoomID, source, "agent-worker"); err != nil || !ok {
		t.Fatalf("begin: %t %v", ok, err)
	}
	events := filepath.Join(root, task.ID, "events.jsonl")
	backup := events + ".backup"
	if err := os.Rename(events, backup); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(events, 0700); err != nil {
		t.Fatal(err)
	}
	if err := svc.EndScheduledTurn(task.RoomID, source, "agent-worker", "completed", "done"); err == nil {
		t.Fatal("task store failure was not returned")
	}
	if got := svc.Runs(runs[0].ScheduledTaskID); len(got) != 1 || got[0].PendingOutcome == nil {
		t.Fatalf("outcome not journaled: %+v", got)
	}
	if err := os.Remove(events); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(backup, events); err != nil {
		t.Fatal(err)
	}
	core = taskcore.NewService(taskcore.WithStore(coreStore))
	tasks = agenttask.NewService(core, im.NewService(), nil, nil)
	svc, err = NewService(store, tasks, WithNowFunc(func() time.Time { return now }))
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Minute)
	if next := svc.TriggerDue(t.Context()); len(next) != 1 {
		t.Fatalf("retry did not resume schedule: %+v", next)
	}
	got, _ := core.Get(task.ID)
	if got.Status != taskcore.StatusCompleted || got.Result != "done" {
		t.Fatalf("replayed task: %+v", got)
	}
	for _, run := range svc.Runs(runs[0].ScheduledTaskID) {
		if run.PendingOutcome != nil {
			t.Fatalf("outcome not cleared: %+v", run)
		}
	}
}

func TestScheduledOutcomeRetriesScheduleStoreFailure(t *testing.T) {
	now := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
	core := taskcore.NewService()
	tasks := agenttask.NewService(core, im.NewService(), nil, nil)
	store := &flakyStore{}
	svc, err := NewService(store, tasks, WithNowFunc(func() time.Time { return now }))
	if err != nil {
		t.Fatal(err)
	}
	_, err = svc.Create(CreateInput{Title: "Check", AgentID: "agent-worker", Prompt: "Check", Recurrence: RecurrenceInterval, ScheduleDetail: &ScheduleDetail{IntervalMinutes: 1}, FirstRunAt: now, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	runs := svc.TriggerDue(t.Context())
	task, _ := core.Get(runs[0].TaskID)
	source := "agent-task-" + task.ID + "-created"
	if ok, err := svc.BeginScheduledTurn(task.RoomID, source, "agent-worker"); err != nil || !ok {
		t.Fatalf("begin: %t %v", ok, err)
	}
	store.failOnSave = store.saveCount + 1
	if err := svc.EndScheduledTurn(task.RoomID, source, "agent-worker", "completed", "done"); err != nil {
		t.Fatalf("task store fallback failed: %v", err)
	}
	now = now.Add(time.Minute)
	if next := svc.TriggerDue(t.Context()); len(next) != 1 {
		t.Fatalf("retry did not resume schedule: %+v", next)
	}
	got, _ := core.Get(task.ID)
	if got.Status != taskcore.StatusCompleted {
		t.Fatalf("task: %+v", got)
	}
}

type failingOutcomeRunner struct {
	*agenttask.Service
	fail   bool
	failID string
}

type blockingCreateRunner struct {
	*failingOutcomeRunner
	created chan taskcore.Task
	release chan struct{}
}

func (r *blockingCreateRunner) CreateAgentTask(ctx context.Context, input agenttask.CreateInput) (taskcore.Task, error) {
	task, err := r.Service.CreateAgentTask(ctx, input)
	if err == nil {
		r.created <- task
		<-r.release
	}
	return task, err
}

func (r *failingOutcomeRunner) EndScheduledTurn(room, source, agent, outcome, summary string) error {
	if r.fail && (r.failID == "" || strings.Contains(source, r.failID)) {
		return fmt.Errorf("task store unavailable")
	}
	return r.Service.EndScheduledTurn(room, source, agent, outcome, summary)
}

func TestFailedOutcomeRetryDoesNotBlockOtherSchedules(t *testing.T) {
	now := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
	core := taskcore.NewService()
	runner := &failingOutcomeRunner{Service: agenttask.NewService(core, im.NewService(), nil, nil)}
	store := &flakyStore{}
	svc, err := NewService(store, nil, WithAgentTaskRunner(runner), WithNowFunc(func() time.Time { return now }))
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, err := svc.Create(CreateInput{Title: "Check", AgentID: "agent-worker", Prompt: "Check", Recurrence: RecurrenceInterval, ScheduleDetail: &ScheduleDetail{IntervalMinutes: 1}, FirstRunAt: now, Enabled: true}); err != nil {
			t.Fatal(err)
		}
	}
	runs := svc.TriggerDue(t.Context())
	if len(runs) != 2 {
		t.Fatalf("runs: %+v", runs)
	}
	first, _ := core.Get(runs[0].TaskID)
	second, _ := core.Get(runs[1].TaskID)
	firstSource, secondSource := "agent-task-"+first.ID+"-created", "agent-task-"+second.ID+"-created"
	if ok, err := svc.BeginScheduledTurn(first.RoomID, firstSource, "agent-worker"); err != nil || !ok {
		t.Fatalf("first begin: %t %v", ok, err)
	}
	runner.fail, runner.failID = true, first.ID
	if err := svc.EndScheduledTurn(first.RoomID, firstSource, "agent-worker", "completed", "done"); err == nil {
		t.Fatal("first outcome should fail")
	}
	if ok, err := svc.BeginScheduledTurn(second.RoomID, secondSource, "agent-worker"); err != nil || !ok {
		t.Fatalf("second begin: %t %v", ok, err)
	}
	if err := svc.EndScheduledTurn(second.RoomID, secondSource, "agent-worker", "completed", "done"); err != nil {
		t.Fatalf("second outcome: %v", err)
	}
	got, _ := core.Get(second.ID)
	if got.Status != taskcore.StatusCompleted {
		t.Fatalf("second task: %+v", got)
	}
}

func TestScheduledOutcomeRetriesWhenBothStoresTemporarilyFail(t *testing.T) {
	now := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
	core := taskcore.NewService()
	runner := &failingOutcomeRunner{Service: agenttask.NewService(core, im.NewService(), nil, nil)}
	store := &flakyStore{}
	svc, err := NewService(store, nil, WithAgentTaskRunner(runner), WithNowFunc(func() time.Time { return now }))
	if err != nil {
		t.Fatal(err)
	}
	_, err = svc.Create(CreateInput{Title: "Check", AgentID: "agent-worker", Prompt: "Check", Recurrence: RecurrenceInterval, ScheduleDetail: &ScheduleDetail{IntervalMinutes: 1}, FirstRunAt: now, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	runs := svc.TriggerDue(t.Context())
	task, _ := core.Get(runs[0].TaskID)
	source := "agent-task-" + task.ID + "-created"
	if ok, err := svc.BeginScheduledTurn(task.RoomID, source, "agent-worker"); err != nil || !ok {
		t.Fatalf("begin: %t %v", ok, err)
	}
	runner.fail = true
	store.failOnSave = store.saveCount + 1
	if err := svc.EndScheduledTurn(task.RoomID, source, "agent-worker", "completed", "done"); err == nil {
		t.Fatal("both failures were not reported")
	}
	runner.fail = false
	now = now.Add(time.Minute)
	if next := svc.TriggerDue(t.Context()); len(next) != 1 {
		t.Fatalf("retry did not resume schedule: %+v", next)
	}
	got, _ := core.Get(task.ID)
	if got.Status != taskcore.StatusCompleted {
		t.Fatalf("task: %+v", got)
	}
}

func TestOutcomeJournalSurvivesConcurrentTaskCreation(t *testing.T) {
	now := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
	core := taskcore.NewService()
	runner := &blockingCreateRunner{failingOutcomeRunner: &failingOutcomeRunner{Service: agenttask.NewService(core, im.NewService(), nil, nil), fail: true}, created: make(chan taskcore.Task, 1), release: make(chan struct{})}
	store := &flakyStore{}
	svc, err := NewService(store, nil, WithAgentTaskRunner(runner), WithNowFunc(func() time.Time { return now }))
	if err != nil {
		t.Fatal(err)
	}
	item, err := svc.Create(CreateInput{Title: "Check", AgentID: "agent-worker", Prompt: "Check", Recurrence: RecurrenceInterval, ScheduleDetail: &ScheduleDetail{IntervalMinutes: 1}, FirstRunAt: now, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan []Run, 1)
	go func() { done <- svc.TriggerDue(t.Context()) }()
	task := <-runner.created
	source := "agent-task-" + task.ID + "-created"
	if ok, err := svc.BeginScheduledTurn(task.RoomID, source, "agent-worker"); err != nil || !ok {
		t.Fatalf("begin: %t %v", ok, err)
	}
	if err := svc.EndScheduledTurn(task.RoomID, source, "agent-worker", "completed", "done"); err == nil {
		t.Fatal("task store failure not reported")
	}
	close(runner.release)
	if runs := <-done; len(runs) != 1 {
		t.Fatalf("created runs: %+v", runs)
	}
	if history := svc.Runs(item.ID); len(history) != 1 || history[0].PendingOutcome == nil {
		t.Fatalf("journal lost during creation: %+v", history)
	}
	runner.fail = false
	now = now.Add(time.Minute)
	// Disable the schedule while replaying so the blocking runner is not called again.
	enabled := false
	if _, err := svc.Update(UpdateInput{ID: item.ID, Enabled: &enabled}); err != nil {
		t.Fatal(err)
	}
	svc.TriggerDue(t.Context())
	got, _ := core.Get(task.ID)
	if got.Status != taskcore.StatusCompleted {
		t.Fatalf("replayed task: %+v", got)
	}
}

func TestReconciledFailureSurvivesConcurrentTaskCreation(t *testing.T) {
	now := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
	core := taskcore.NewService()
	runner := &blockingCreateRunner{failingOutcomeRunner: &failingOutcomeRunner{Service: agenttask.NewService(core, im.NewService(), nil, nil)}, created: make(chan taskcore.Task, 1), release: make(chan struct{})}
	store := &flakyStore{}
	svc, err := NewService(store, nil, WithAgentTaskRunner(runner), WithNowFunc(func() time.Time { return now }))
	if err != nil {
		t.Fatal(err)
	}
	item, err := svc.Create(CreateInput{Title: "Check", AgentID: "agent-worker", Prompt: "Check", Recurrence: RecurrenceInterval, ScheduleDetail: &ScheduleDetail{IntervalMinutes: 1}, FirstRunAt: now, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan []Run, 1)
	go func() { done <- svc.TriggerDue(t.Context()) }()
	task := <-runner.created
	source := "agent-task-" + task.ID + "-created"
	if ok, err := svc.BeginScheduledTurn(task.RoomID, source, "agent-worker"); err != nil || !ok {
		t.Fatalf("begin: %t %v", ok, err)
	}
	if err := svc.EndScheduledTurn(task.RoomID, source, "agent-worker", "failed", "model failed"); err != nil {
		t.Fatal(err)
	}
	svc.reconcileRuns(now)
	close(runner.release)
	if runs := <-done; len(runs) != 1 || runs[0].Status != StatusFailed {
		t.Fatalf("returned runs: %+v", runs)
	}
	if history := svc.Runs(item.ID); len(history) != 1 || history[0].Status != StatusFailed || history[0].Error != "model failed" {
		t.Fatalf("failure lost: %+v", history)
	}
}

func TestWaitingOutcomeReplayedBeforeContinuationAdmission(t *testing.T) {
	now := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
	core := taskcore.NewService()
	runner := &failingOutcomeRunner{Service: agenttask.NewService(core, im.NewService(), nil, nil)}
	svc, err := NewService(&flakyStore{}, nil, WithAgentTaskRunner(runner), WithNowFunc(func() time.Time { return now }))
	if err != nil {
		t.Fatal(err)
	}
	_, err = svc.Create(CreateInput{Title: "Check", AgentID: "agent-worker", Prompt: "Check", Recurrence: RecurrenceInterval, ScheduleDetail: &ScheduleDetail{IntervalMinutes: 1}, FirstRunAt: now, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	runs := svc.TriggerDue(t.Context())
	task, _ := core.Get(runs[0].TaskID)
	source := "agent-task-" + task.ID + "-created"
	if ok, err := svc.BeginScheduledTurn(task.RoomID, source, "agent-worker"); err != nil || !ok {
		t.Fatalf("begin: %t %v", ok, err)
	}
	runner.fail = true
	if err := svc.EndScheduledTurn(task.RoomID, source, "agent-worker", "waiting", ""); err == nil {
		t.Fatal("waiting write failure not returned")
	}
	continuation := "continuation:answer-1:" + source
	if ok, err := svc.BeginScheduledTurn(task.RoomID, continuation, "agent-worker"); err == nil || ok {
		t.Fatalf("continuation admitted before replay: %t %v", ok, err)
	}
	runner.fail = false
	if ok, err := svc.BeginScheduledTurn(task.RoomID, continuation, "agent-worker"); err != nil || !ok {
		t.Fatalf("continuation not admitted after replay: %t %v", ok, err)
	}
	if err := svc.EndScheduledTurn(task.RoomID, source, "agent-worker", "completed", "done"); err != nil {
		t.Fatal(err)
	}
	got, _ := core.Get(task.ID)
	if got.Status != taskcore.StatusCompleted {
		t.Fatalf("task: %+v", got)
	}
}

func TestEarlyContinuationRetriesUntilPriorTurnWaits(t *testing.T) {
	now := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
	core := taskcore.NewService()
	tasks := agenttask.NewService(core, im.NewService(), nil, nil)
	svc, err := NewService(&flakyStore{}, tasks, WithNowFunc(func() time.Time { return now }))
	if err != nil {
		t.Fatal(err)
	}
	_, err = svc.Create(CreateInput{Title: "Check", AgentID: "agent-worker", Prompt: "Check", Recurrence: RecurrenceInterval, ScheduleDetail: &ScheduleDetail{IntervalMinutes: 1}, FirstRunAt: now, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	runs := svc.TriggerDue(t.Context())
	task, _ := core.Get(runs[0].TaskID)
	source := "agent-task-" + task.ID + "-created"
	if ok, err := svc.BeginScheduledTurn(task.RoomID, source, "agent-worker"); err != nil || !ok {
		t.Fatalf("begin: %t %v", ok, err)
	}
	continuation := "continuation:answer-1:" + source
	if ok, err := svc.BeginScheduledTurn(task.RoomID, continuation, "agent-worker"); err == nil || ok {
		t.Fatalf("early continuation was not retried: %t %v", ok, err)
	}
	if err := svc.EndScheduledTurn(task.RoomID, source, "agent-worker", "waiting", ""); err != nil {
		t.Fatal(err)
	}
	if ok, err := svc.BeginScheduledTurn(task.RoomID, continuation, "agent-worker"); err != nil || !ok {
		t.Fatalf("continuation: %t %v", ok, err)
	}
	if ok, err := svc.BeginScheduledTurn(task.RoomID, continuation, "agent-worker"); err != nil || ok {
		t.Fatalf("duplicate continuation: %t %v", ok, err)
	}
}

func TestCompletedTaskWaitsForTurnToFinishBeforeNextRun(t *testing.T) {
	now := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
	core := taskcore.NewService()
	tasks := agenttask.NewService(core, im.NewService(), nil, nil)
	svc, err := NewService(&flakyStore{}, tasks, WithNowFunc(func() time.Time { return now }))
	if err != nil {
		t.Fatal(err)
	}
	_, err = svc.Create(CreateInput{Title: "Check", AgentID: "agent-worker", Prompt: "Check", Recurrence: RecurrenceInterval, ScheduleDetail: &ScheduleDetail{IntervalMinutes: 1}, FirstRunAt: now, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	runs := svc.TriggerDue(t.Context())
	task, _ := core.Get(runs[0].TaskID)
	source := "agent-task-" + task.ID + "-created"
	if ok, err := svc.BeginScheduledTurn(task.RoomID, source, "agent-worker"); err != nil || !ok {
		t.Fatalf("begin: %t %v", ok, err)
	}
	if _, err := tasks.Claim(agenttask.ClaimInput{TaskID: task.ID, ParticipantID: task.AssignedTo}); err != nil {
		t.Fatal(err)
	}
	if _, err := tasks.Update(agenttask.UpdateInput{TaskID: task.ID, ActorID: task.AssignedTo, Status: taskcore.StatusCompleted, Result: "agent result"}); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Minute)
	if next := svc.TriggerDue(t.Context()); len(next) != 0 {
		t.Fatalf("running turn duplicated: %+v", next)
	}
	if err := svc.EndScheduledTurn(task.RoomID, source, "agent-worker", "completed", "turn result"); err != nil {
		t.Fatal(err)
	}
	got, _ := core.Get(task.ID)
	if got.Result != "agent result" || got.ScheduledTurnState != "finished" {
		t.Fatalf("task result changed: %+v", got)
	}
	if next := svc.TriggerDue(t.Context()); len(next) != 1 {
		t.Fatalf("next run: %+v", next)
	}
}

func TestCreateDoesNotCommitMemoryStateWhenSaveFails(t *testing.T) {
	now := time.Date(2026, 7, 7, 10, 40, 0, 0, time.Local)
	store := &flakyStore{failOnSave: 1}
	svc, err := NewService(store, nil, WithNowFunc(func() time.Time { return now }))
	if err != nil {
		t.Fatalf("NewService() error = %v", err)
	}
	if _, err := svc.Create(CreateInput{
		Title:      "Daily check",
		AgentID:    "worker",
		Prompt:     "Report status.",
		Recurrence: RecurrenceDaily,
		FirstRunAt: now,
		Enabled:    true,
	}); err != errFlakyStoreSave {
		t.Fatalf("Create() error = %v, want %v", err, errFlakyStoreSave)
	}
	if got := svc.List(); len(got) != 0 {
		t.Fatalf("List() len = %d, want 0 after failed save", len(got))
	}
}

func TestUpdateDoesNotCommitMemoryStateWhenSaveFails(t *testing.T) {
	now := time.Date(2026, 7, 7, 10, 40, 0, 0, time.Local)
	store := &flakyStore{failOnSave: 2}
	svc, err := NewService(store, nil, WithNowFunc(func() time.Time { return now }))
	if err != nil {
		t.Fatalf("NewService() error = %v", err)
	}
	item, err := svc.Create(CreateInput{
		Title:      "Daily check",
		AgentID:    "worker",
		Prompt:     "Report status.",
		Recurrence: RecurrenceDaily,
		FirstRunAt: now,
		Enabled:    true,
	})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	title := "Updated check"
	if _, err := svc.Update(UpdateInput{ID: item.ID, Title: &title}); err != errFlakyStoreSave {
		t.Fatalf("Update() error = %v, want %v", err, errFlakyStoreSave)
	}
	got := svc.List()[0]
	if got.Title != item.Title {
		t.Fatalf("Title = %q, want unchanged %q after failed save", got.Title, item.Title)
	}
}

func TestDeleteDoesNotCommitMemoryStateWhenSaveFails(t *testing.T) {
	now := time.Date(2026, 7, 7, 10, 40, 0, 0, time.Local)
	store := &flakyStore{failOnSave: 2}
	svc, err := NewService(store, nil, WithNowFunc(func() time.Time { return now }))
	if err != nil {
		t.Fatalf("NewService() error = %v", err)
	}
	item, err := svc.Create(CreateInput{
		Title:      "Daily check",
		AgentID:    "worker",
		Prompt:     "Report status.",
		Recurrence: RecurrenceDaily,
		FirstRunAt: now,
		Enabled:    true,
	})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if err := svc.Delete(item.ID); err != errFlakyStoreSave {
		t.Fatalf("Delete() error = %v, want %v", err, errFlakyStoreSave)
	}
	if got := svc.List(); len(got) != 1 || got[0].ID != item.ID {
		t.Fatalf("List() = %+v, want original task after failed save", got)
	}
}

func TestTriggerDueDoesNotDuplicateWhenFinalSaveFailsAfterTaskCreate(t *testing.T) {
	now := time.Date(2026, 7, 7, 10, 40, 0, 0, time.Local)
	store := &flakyStore{failOnSave: 3}
	runner := &fakeAgentTaskRunner{}
	svc, err := NewService(store, nil, WithNowFunc(func() time.Time { return now }), WithAgentTaskRunner(runner))
	if err != nil {
		t.Fatalf("NewService() error = %v", err)
	}
	item, err := svc.Create(CreateInput{
		Title:      "Daily check",
		AgentID:    "worker",
		Prompt:     "Report status.",
		Recurrence: RecurrenceDaily,
		FirstRunAt: now.Add(-time.Minute),
		Enabled:    true,
	})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	if runs := svc.TriggerDue(context.Background()); len(runs) != 0 {
		t.Fatalf("TriggerDue() runs len = %d, want 0 when final save fails", len(runs))
	}
	if len(runner.tasks) != 1 {
		t.Fatalf("created tasks len = %d, want 1", len(runner.tasks))
	}
	if storedRuns := store.state.Runs; len(storedRuns) != 1 || storedRuns[0].TaskID != runner.tasks[0].ID {
		t.Fatalf("stored runs = %+v, want pre-saved run with generated task id %q", storedRuns, runner.tasks[0].ID)
	}
	got := svc.List()[0]
	if got.LastRunAt != nil {
		t.Fatalf("LastRunAt = %v, want nil after failed final save", got.LastRunAt)
	}
	if !got.NextRunAt.Equal(item.NextRunAt) {
		t.Fatalf("NextRunAt = %s, want unchanged %s after failed final save", got.NextRunAt, item.NextRunAt)
	}

	restarted, err := NewService(store, nil, WithNowFunc(func() time.Time { return now }), WithAgentTaskRunner(runner))
	if err != nil {
		t.Fatalf("NewService(restarted) error = %v", err)
	}
	if runs := restarted.TriggerDue(context.Background()); len(runs) != 0 {
		t.Fatalf("TriggerDue(restarted) runs len = %d, want 0 while generated task is active", len(runs))
	}
	if len(runner.tasks) != 1 {
		t.Fatalf("created tasks after restart len = %d, want 1", len(runner.tasks))
	}
	if stored := restarted.Runs(item.ID); len(stored) != 1 || stored[0].TaskID != runner.tasks[0].ID {
		t.Fatalf("Runs() = %+v, want original generated task id %q", stored, runner.tasks[0].ID)
	}
}

func newTestService(t *testing.T, now time.Time) *Service {
	return newTestServiceWithRunner(t, now, nil)
}

func newTestServiceWithRunner(t *testing.T, now time.Time, runner agentTaskRunner) *Service {
	t.Helper()
	store, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStore() error = %v", err)
	}
	svc, err := NewService(store, nil, WithNowFunc(func() time.Time { return now }), WithAgentTaskRunner(runner))
	if err != nil {
		t.Fatalf("NewService() error = %v", err)
	}
	return svc
}

type fakeAgentTaskRunner struct {
	tasks []taskcore.Task
}

func (r *fakeAgentTaskRunner) CreateAgentTask(_ context.Context, input agenttask.CreateInput) (taskcore.Task, error) {
	id := input.ID
	if id == "" {
		id = "task-" + string(rune('1'+len(r.tasks)))
	}
	task := taskcore.Task{
		ID:             id,
		AssignmentType: taskcore.AssignmentTypeAgent,
		AssignmentID:   input.AgentID,
		Title:          input.Title,
		Body:           input.Body,
		Status:         taskcore.StatusAssigned,
		CreatedBy:      input.CreatedBy,
	}
	r.tasks = append(r.tasks, task)
	return task, nil
}

func (r *fakeAgentTaskRunner) List() []taskcore.Task {
	return append([]taskcore.Task(nil), r.tasks...)
}

func (r *fakeAgentTaskRunner) FailStaleScheduledAssignment(id, failure string) (taskcore.Task, error) {
	for idx := range r.tasks {
		if r.tasks[idx].ID == id {
			if r.tasks[idx].Status == taskcore.StatusAssigned {
				r.tasks[idx].Status = taskcore.StatusFailed
				r.tasks[idx].Error = failure
			}
			return r.tasks[idx], nil
		}
	}
	return taskcore.Task{}, taskcore.ErrTaskNotFound
}

type flakyStore struct {
	state      state
	saveCount  int
	failOnSave int
}

func (s *flakyStore) Load() (state, error) {
	if s.state.NextTaskID == 0 {
		s.state.NextTaskID = 1
	}
	if s.state.NextRunID == 0 {
		s.state.NextRunID = 1
	}
	return s.state, nil
}

func (s *flakyStore) Save(next state) error {
	s.saveCount++
	if s.failOnSave > 0 && s.saveCount == s.failOnSave {
		return errFlakyStoreSave
	}
	s.state = cloneState(next)
	return nil
}

var errFlakyStoreSave = errTestStoreSave{}

type errTestStoreSave struct{}

func (errTestStoreSave) Error() string { return "test store save failed" }

func cloneState(input state) state {
	out := input
	out.Tasks = append([]Task(nil), input.Tasks...)
	out.Runs = append([]Run(nil), input.Runs...)
	return out
}

func TestArchivedAgentSchedulesStayPausedAndCannotRun(t *testing.T) {
	now := time.Now()
	svc := newTestService(t, now)
	item, err := svc.Create(CreateInput{Title: "test", AgentID: "worker", Prompt: "run", Recurrence: RecurrenceDaily, FirstRunAt: now.Add(-time.Minute), Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	archived := true
	svc.SetAgentCheck(func(string) error {
		if archived {
			return fmt.Errorf("archived")
		}
		return nil
	})
	if err = svc.DisableAgent(item.AgentID); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.RunNow(context.Background(), item.ID); err == nil {
		t.Fatal("archived schedule ran")
	}
	enabled := true
	if _, err = svc.Update(UpdateInput{ID: item.ID, Enabled: &enabled}); err == nil {
		t.Fatal("enabled archived agent schedule")
	}
	archived = false
	if svc.List()[0].Enabled {
		t.Fatal("restore reenabled schedule")
	}
	if _, err = svc.Update(UpdateInput{ID: item.ID, Enabled: &enabled}); err != nil {
		t.Fatal(err)
	}
}

func TestUnsupportedSchedulesAreRejectedWithoutSaving(t *testing.T) {
	svc := newTestService(t, time.Now())
	for _, input := range []CreateInput{
		{Title: "Workdays", AgentID: "u-manager", Prompt: "Report", Recurrence: "workdays", FirstRunAt: time.Now(), Enabled: true},
	} {
		if _, err := svc.Create(input); err == nil {
			t.Fatalf("accepted unsupported schedule: %+v", input)
		}
	}
	if len(svc.List()) != 0 {
		t.Fatal("invalid schedule persisted")
	}
}
