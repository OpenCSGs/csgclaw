package team

import (
	"strings"
	"testing"
	"time"
)

// A task with no deadline used to have no safety net at all: it stayed
// in_progress forever. The default is an idle window rather than a hard
// wall-clock deadline, so a turn that keeps reporting progress is never cut
// off mid-thought, while a stalled task still dies.
func newIdleTask(t *testing.T, status string, timeoutAt *time.Time) (*Service, TeamMeta, string) {
	t.Helper()
	svc := NewService()
	meta, err := svc.CreateTeam(CreateTeamInput{Title: "idle", LeadAgentID: "agent-lead"})
	if err != nil {
		t.Fatalf("CreateTeam() error = %v", err)
	}
	task, err := svc.CreateTask(CreateTaskInput{
		TeamID:           meta.ID,
		ExecutionChannel: "room",
		Title:            "no deadline",
		Body:             "read only",
		CreatedBy:        "user-admin",
		TimeoutAt:        timeoutAt,
	})
	if err != nil {
		t.Fatalf("CreateTask() error = %v", err)
	}
	svc.mu.Lock()
	live := svc.tasksForTeamLocked(meta.ID)[task.ID]
	live.Status = status
	svc.mu.Unlock()
	return svc, meta, task.ID
}

func ageTask(t *testing.T, svc *Service, teamID, taskID string, age time.Duration) {
	t.Helper()
	svc.mu.Lock()
	defer svc.mu.Unlock()
	if task := svc.tasksForTeamLocked(teamID)[taskID]; task != nil {
		task.UpdatedAt = time.Now().Add(-age)
	}
}

func findTask(tasks []TeamTask, id string) (TeamTask, bool) {
	for _, task := range tasks {
		if task.ID == id {
			return task, true
		}
	}
	return TeamTask{}, false
}

func TestQueuedTaskExpiresAfterQueueWindow(t *testing.T) {
	svc, meta, taskID := newIdleTask(t, TaskStatusPending, nil)
	ageTask(t, svc, meta.ID, taskID, 31*time.Minute)

	task, ok := findTask(svc.ListTasks(meta.ID), taskID)
	if !ok {
		t.Fatal("task missing after ListTasks")
	}
	if task.Status != TaskStatusFailed {
		t.Fatalf("status = %q, want %q", task.Status, TaskStatusFailed)
	}
	if !strings.Contains(task.Error, "idle") {
		t.Fatalf("error = %q, want it to explain idleness", task.Error)
	}
}

// 31 minutes of silence is a dead queue entry, but not a dead running task:
// the run window is deliberately longer so long turns survive.
func TestRunningTaskSurvivesQueueWindow(t *testing.T) {
	svc, meta, taskID := newIdleTask(t, TaskStatusInProgress, nil)
	ageTask(t, svc, meta.ID, taskID, 31*time.Minute)

	task, _ := findTask(svc.ListTasks(meta.ID), taskID)
	if task.Status == TaskStatusFailed {
		t.Fatalf("in_progress task expired after the queue window: %q", task.Error)
	}
}

func TestRunningTaskExpiresAfterIdleWindow(t *testing.T) {
	svc, meta, taskID := newIdleTask(t, TaskStatusInProgress, nil)
	ageTask(t, svc, meta.ID, taskID, 91*time.Minute)

	task, _ := findTask(svc.ListTasks(meta.ID), taskID)
	if task.Status != TaskStatusFailed {
		t.Fatalf("status = %q, want %q", task.Status, TaskStatusFailed)
	}
}

// Progress refreshes UpdatedAt, which postpones the idle deadline. This is what
// keeps "timeout, retry, timeout again" from turning into a loop.
func TestRecentProgressPostponesIdleExpiry(t *testing.T) {
	svc, meta, taskID := newIdleTask(t, TaskStatusInProgress, nil)
	ageTask(t, svc, meta.ID, taskID, 89*time.Minute)

	if task, _ := findTask(svc.ListTasks(meta.ID), taskID); task.Status == TaskStatusFailed {
		t.Fatalf("task expired one minute before the idle window: %q", task.Error)
	}

	ageTask(t, svc, meta.ID, taskID, 91*time.Minute)
	if task, _ := findTask(svc.ListTasks(meta.ID), taskID); task.Status != TaskStatusFailed {
		t.Fatalf("status = %q after the idle window, want %q", task.Status, TaskStatusFailed)
	}
}

// An explicit TimeoutAt is a promise to the caller and is not extended by
// activity, unlike the idle fallback.
func TestExplicitTimeoutIsAbsolute(t *testing.T) {
	past := time.Now().Add(-time.Minute)
	svc, meta, taskID := newIdleTask(t, TaskStatusInProgress, &past)
	ageTask(t, svc, meta.ID, taskID, 0)

	task, _ := findTask(svc.ListTasks(meta.ID), taskID)
	if task.Status != TaskStatusFailed {
		t.Fatalf("status = %q, want %q", task.Status, TaskStatusFailed)
	}
	if !strings.Contains(task.Error, "timed out at") {
		t.Fatalf("error = %q, want the explicit deadline message", task.Error)
	}
}

// Upgrading must not fail a month-old backlog in a single read. Anything that
// has been silent for more than a week is history, not running work.
func TestHistoricalTaskIsLeftAlone(t *testing.T) {
	svc, meta, taskID := newIdleTask(t, TaskStatusInProgress, nil)
	ageTask(t, svc, meta.ID, taskID, 8*24*time.Hour)

	if task, _ := findTask(svc.ListTasks(meta.ID), taskID); task.Status == TaskStatusFailed {
		t.Fatalf("historical task was failed by the idle rule: %q", task.Error)
	}
}

func TestIdleWindowHonoursEnvOverride(t *testing.T) {
	t.Setenv(taskIdleTimeoutEnv, "1")
	svc, meta, taskID := newIdleTask(t, TaskStatusInProgress, nil)
	ageTask(t, svc, meta.ID, taskID, 2*time.Minute)

	if task, _ := findTask(svc.ListTasks(meta.ID), taskID); task.Status != TaskStatusFailed {
		t.Fatalf("status = %q with a 1 minute override, want %q", task.Status, TaskStatusFailed)
	}
}

func TestQueueWindowHonoursEnvOverride(t *testing.T) {
	t.Setenv(taskQueueTimeoutEnv, "512")
	svc, meta, taskID := newIdleTask(t, TaskStatusPending, nil)
	ageTask(t, svc, meta.ID, taskID, 100*time.Minute)

	if task, _ := findTask(svc.ListTasks(meta.ID), taskID); task.Status == TaskStatusFailed {
		t.Fatalf("task expired inside a 512 minute queue window: %q", task.Error)
	}
}
