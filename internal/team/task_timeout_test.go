package team

import (
	"strings"
	"testing"
	"time"
)

// timeout_at was stored, propagated and never enforced. A worker that never
// returned left its task in_progress forever, and task-25 in the live room had
// to be abandoned because nothing could expire it.
func TestListTasksFailsTaskWhoseTimeoutHasPassed(t *testing.T) {
	svc := NewService()

	meta, err := svc.CreateTeam(CreateTeamInput{Title: "timeout", LeadAgentID: "agent-lead"})
	if err != nil {
		t.Fatalf("CreateTeam() error = %v", err)
	}
	past := time.Now().Add(-time.Minute)
	task, err := svc.CreateTask(CreateTaskInput{
		TeamID:           meta.ID,
		ExecutionChannel: "room",
		Title:            "never returns",
		Body:             "read only",
		CreatedBy:        "user-admin",
		TimeoutAt:        &past,
	})
	if err != nil {
		t.Fatalf("CreateTask() error = %v", err)
	}
	if task.Status == TaskStatusFailed {
		t.Fatal("task was already failed before the read")
	}

	tasks := svc.ListTasks(meta.ID)
	if len(tasks) != 1 {
		t.Fatalf("ListTasks() = %d tasks, want 1", len(tasks))
	}
	if tasks[0].Status != TaskStatusFailed {
		t.Fatalf("status = %q, want %q", tasks[0].Status, TaskStatusFailed)
	}
	if !strings.Contains(tasks[0].Error, "timed out") {
		t.Fatalf("error = %q, want it to explain the timeout", tasks[0].Error)
	}
	if events := svc.ListEvents(meta.ID); len(events) == 0 || events[len(events)-1].Type != EventTaskFailed {
		t.Fatalf("last event = %#v, want %q", events, EventTaskFailed)
	}
}

func TestListTasksKeepsTaskWithFutureTimeout(t *testing.T) {
	svc := NewService()

	meta, err := svc.CreateTeam(CreateTeamInput{Title: "timeout", LeadAgentID: "agent-lead"})
	if err != nil {
		t.Fatalf("CreateTeam() error = %v", err)
	}
	future := time.Now().Add(time.Hour)
	if _, err := svc.CreateTask(CreateTaskInput{
		TeamID:           meta.ID,
		ExecutionChannel: "room",
		Title:            "still running",
		Body:             "read only",
		CreatedBy:        "user-admin",
		TimeoutAt:        &future,
	}); err != nil {
		t.Fatalf("CreateTask() error = %v", err)
	}

	tasks := svc.ListTasks(meta.ID)
	if len(tasks) != 1 || tasks[0].Status == TaskStatusFailed {
		t.Fatalf("tasks = %#v, want one task that is not failed", tasks)
	}
}
