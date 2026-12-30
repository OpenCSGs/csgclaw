package agenttask

import (
	"context"
	"csgclaw/internal/agentengine"
	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/config"
	"csgclaw/internal/im"
	"csgclaw/internal/taskcore"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCreateAgentTaskBindsDirectRoomAndSendsInitialMessage(t *testing.T) {
	core := taskcore.NewService()
	imSvc := im.NewService()
	agentSvc := newTestAgentService(t, []agent.Agent{testWorkerAgent("agent-dev", "dev")})
	svc := NewService(core, imSvc, agentengine.New(agentSvc), nil)

	task, err := svc.CreateAgentTask(context.Background(), CreateInput{
		AgentID:   "agent-dev",
		Title:     "Fix flaky test",
		Body:      "Investigate the failure.",
		CreatedBy: im.AdminUserID,
	})
	if err != nil {
		t.Fatalf("CreateAgentTask() error = %v", err)
	}
	if task.AssignmentType != taskcore.AssignmentTypeAgent || task.AssignmentID != "agent-dev" {
		t.Fatalf("task assignment = %s/%s, want agent/agent-dev", task.AssignmentType, task.AssignmentID)
	}
	if task.RoomID == "" {
		t.Fatal("task.RoomID = empty, want direct room")
	}
	room, ok := imSvc.Room(task.RoomID)
	if !ok {
		t.Fatalf("Room(%s) found = false", task.RoomID)
	}
	if !room.IsDirect || room.TaskSession {
		t.Fatalf("room = %+v, want default direct room", room)
	}
	if len(room.Messages) < 2 {
		t.Fatalf("room messages len = %d, want bootstrap and task message", len(room.Messages))
	}
	last := room.Messages[len(room.Messages)-1]
	if last.Kind != im.MessageKindEvent || last.Event == nil || last.Event.Key != "task_assigned" {
		t.Fatalf("initial message event = kind %q payload %+v, want task_assigned event", last.Kind, last.Event)
	}
	if last.Event.Title != "task-1 [Fix flaky test]" || len(last.Event.TargetIDs) != 1 || last.Event.TargetIDs[0] != "user-dev" {
		t.Fatalf("initial message event = %+v, want full task title and user-dev target", last.Event)
	}
	if !strings.Contains(last.Content, task.ID) || !strings.Contains(last.Content, "Fix flaky test") {
		t.Fatalf("initial message content = %q, want task id and title", last.Content)
	}
	for _, want := range []string{
		"csgclaw-cli task claim --task " + task.ID + " --actor-id pt-dev",
		"If blocked, claim it again when ready to resume.",
		"csgclaw-cli task update --task " + task.ID,
	} {
		if !strings.Contains(last.Content, want) {
			t.Fatalf("initial message content = %q, want %q", last.Content, want)
		}
	}
	if strings.Contains(last.Content, "POST /api/v1/agent-tasks") || strings.Contains(last.Content, "PATCH /api/v1/agent-tasks") {
		t.Fatalf("initial message still contains raw HTTP guidance: %q", last.Content)
	}
	if len(last.Mentions) != 1 || last.Mentions[0].ID != "user-dev" {
		t.Fatalf("mentions = %+v, want user-dev", last.Mentions)
	}
}

func TestCreateAgentTaskRemovesNewSessionWhenTaskCreationFails(t *testing.T) {
	imSvc := im.NewService()
	svc := NewService(taskcore.NewService(), imSvc, nil, nil)
	input := CreateInput{ID: "task-scheduled-run-1", AgentID: "agent-dev", Title: "Check build", NewTaskSession: true}
	created, err := svc.CreateAgentTask(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateAgentTask(t.Context(), input); err == nil {
		t.Fatal("duplicate task ID accepted")
	}
	if rooms := imSvc.ListRooms(); len(rooms) != 1 || rooms[0].ID != created.RoomID {
		t.Fatalf("rooms = %+v, want only original session %q", rooms, created.RoomID)
	}
}

func TestFailScheduledTurnChecksIdentityAndTerminalState(t *testing.T) {
	core := taskcore.NewService()
	svc := NewService(core, im.NewService(), nil, nil)
	task, err := svc.CreateAgentTask(t.Context(), CreateInput{ID: "task-scheduled-run-1", AgentID: "agent-dev", Title: "Check", CreatedBy: "scheduler", NewTaskSession: true})
	if err != nil {
		t.Fatal(err)
	}
	source := "agent-task-" + task.ID + "-created"
	for _, input := range [][3]string{{"other-room", source, "agent-dev"}, {task.RoomID, source, "agent-other"}, {task.RoomID, "other-message", "agent-dev"}} {
		if err := svc.FailScheduledTurn(input[0], input[1], input[2], "failed"); err != nil {
			t.Fatal(err)
		}
		got, _ := core.Get(task.ID)
		if got.Status != taskcore.StatusAssigned {
			t.Fatalf("unrelated event changed task: %+v", got)
		}
	}
	if _, err := svc.Claim(ClaimInput{TaskID: task.ID, ParticipantID: task.AssignedTo}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Update(UpdateInput{TaskID: task.ID, ActorID: task.AssignedTo, Status: taskcore.StatusCompleted, Result: "done"}); err != nil {
		t.Fatal(err)
	}
	if err := svc.FailScheduledTurn(task.RoomID, source, "agent-dev", "late failure"); err != nil {
		t.Fatal(err)
	}
	got, _ := core.Get(task.ID)
	if got.Status != taskcore.StatusCompleted {
		t.Fatalf("late failure changed completed task: %+v", got)
	}
}

func TestFailStaleScheduledAssignmentPreservesClaimedAndUnrelatedTasks(t *testing.T) {
	core := taskcore.NewService()
	svc := NewService(core, im.NewService(), nil, nil)
	for _, createdBy := range []string{"scheduler", "user"} {
		task, err := svc.CreateAgentTask(t.Context(), CreateInput{AgentID: "agent-dev", Title: "Check", CreatedBy: createdBy, NewTaskSession: true})
		if err != nil {
			t.Fatal(err)
		}
		if createdBy == "scheduler" {
			if _, err := svc.Claim(ClaimInput{TaskID: task.ID, ParticipantID: task.AssignedTo}); err != nil {
				t.Fatal(err)
			}
			got, err := svc.FailStaleScheduledAssignment(task.ID, "timeout")
			if err != nil || got.Status != taskcore.StatusInProgress {
				t.Fatalf("claimed task: %+v, %v", got, err)
			}
		} else {
			if _, err := svc.FailStaleScheduledAssignment(task.ID, "timeout"); !errors.Is(err, taskcore.ErrTaskNotFound) {
				t.Fatalf("unrelated task error = %v", err)
			}
			got, _ := core.Get(task.ID)
			if got.Status != taskcore.StatusAssigned {
				t.Fatalf("unrelated task changed: %+v", got)
			}
		}
	}
}

func TestScheduledTurnAdmissionAndTimeoutAreExclusive(t *testing.T) {
	for _, startFirst := range []bool{false, true} {
		t.Run(fmt.Sprintf("startFirst=%t", startFirst), func(t *testing.T) {
			core := taskcore.NewService()
			svc := NewService(core, im.NewService(), nil, nil)
			task, err := svc.CreateAgentTask(t.Context(), CreateInput{ID: "task-scheduled-run-1", AgentID: "agent-dev", Title: "Check", CreatedBy: "scheduler", NewTaskSession: true})
			if err != nil {
				t.Fatal(err)
			}
			source := "agent-task-" + task.ID + "-created"
			if startFirst {
				allowed, err := svc.BeginScheduledTurn(task.RoomID, source, "agent-dev")
				if err != nil || !allowed {
					t.Fatalf("start: %t %v", allowed, err)
				}
			}
			got, err := svc.FailStaleScheduledAssignment(task.ID, "timeout")
			if err != nil {
				t.Fatal(err)
			}
			if startFirst && (got.Status != taskcore.StatusAssigned || got.ScheduledTurnState != "running") {
				t.Fatalf("active task retired: %+v", got)
			}
			if !startFirst {
				if got.Status != taskcore.StatusFailed {
					t.Fatalf("task not retired: %+v", got)
				}
				allowed, err := svc.BeginScheduledTurn(task.RoomID, source, "agent-dev")
				if err != nil || allowed {
					t.Fatalf("late start: %t %v", allowed, err)
				}
			}
		})
	}
}

func TestScheduledTurnAdmissionRacesTimeout(t *testing.T) {
	for i := 0; i < 20; i++ {
		core := taskcore.NewService()
		svc := NewService(core, im.NewService(), nil, nil)
		task, err := svc.CreateAgentTask(t.Context(), CreateInput{ID: "task-scheduled-run-1", AgentID: "agent-dev", Title: "Check", CreatedBy: "scheduler", NewTaskSession: true})
		if err != nil {
			t.Fatal(err)
		}
		start := make(chan struct{})
		type result struct {
			allowed bool
			err     error
		}
		admission := make(chan result, 1)
		retirement := make(chan error, 1)
		go func() {
			<-start
			allowed, err := svc.BeginScheduledTurn(task.RoomID, "agent-task-"+task.ID+"-created", "agent-dev")
			admission <- result{allowed, err}
		}()
		go func() { <-start; _, err := svc.FailStaleScheduledAssignment(task.ID, "timeout"); retirement <- err }()
		close(start)
		a := <-admission
		if a.err != nil {
			t.Fatal(a.err)
		}
		if err := <-retirement; err != nil {
			t.Fatal(err)
		}
		got, _ := core.Get(task.ID)
		if a.allowed && (got.Status != taskcore.StatusAssigned || got.ScheduledTurnState != "running") {
			t.Fatalf("admitted task retired: %+v", got)
		}
		if !a.allowed && got.Status != taskcore.StatusFailed {
			t.Fatalf("rejected task not retired: %+v", got)
		}
	}
}

func TestRecoverScheduledWaitDoesNotResetAdmittedContinuation(t *testing.T) {
	core := taskcore.NewService()
	svc := NewService(core, im.NewService(), nil, nil)
	task, err := svc.CreateAgentTask(t.Context(), CreateInput{ID: "task-scheduled-run-1", AgentID: "agent-dev", Title: "Check", CreatedBy: "scheduler", NewTaskSession: true})
	if err != nil {
		t.Fatal(err)
	}
	source := "agent-task-" + task.ID + "-created"
	if ok, err := svc.BeginScheduledTurn(task.RoomID, source, "agent-dev"); err != nil || !ok {
		t.Fatalf("begin: %t %v", ok, err)
	}
	continuation := "structured-user-input-question"
	if err := svc.RecoverScheduledWait(task.RoomID, source, "agent-dev", continuation); err != nil {
		t.Fatal(err)
	}
	if ok, err := svc.BeginScheduledTurn(task.RoomID, "continuation:"+continuation+":"+source, "agent-dev"); err != nil || !ok {
		t.Fatalf("continuation: %t %v", ok, err)
	}
	if err := svc.RecoverScheduledWait(task.RoomID, source, "agent-dev", continuation); err != nil {
		t.Fatal(err)
	}
	got, _ := core.Get(task.ID)
	if got.ScheduledTurnState != "running" {
		t.Fatalf("admitted continuation reset: %+v", got)
	}
}

func TestEndScheduledTurnFinishesClaimedAndBlockedTasks(t *testing.T) {
	for _, blocked := range []bool{false, true} {
		t.Run(fmt.Sprintf("blocked=%t", blocked), func(t *testing.T) {
			core := taskcore.NewService()
			svc := NewService(core, im.NewService(), nil, nil)
			task, err := svc.CreateAgentTask(t.Context(), CreateInput{ID: "task-scheduled-run-1", AgentID: "agent-dev", Title: "Check", CreatedBy: "scheduler", NewTaskSession: true})
			if err != nil {
				t.Fatal(err)
			}
			source := "agent-task-" + task.ID + "-created"
			if allowed, err := svc.BeginScheduledTurn(task.RoomID, source, "agent-dev"); err != nil || !allowed {
				t.Fatalf("start: %t %v", allowed, err)
			}
			if _, err := svc.Claim(ClaimInput{TaskID: task.ID, ParticipantID: task.AssignedTo}); err != nil {
				t.Fatal(err)
			}
			if blocked {
				if _, err := svc.Update(UpdateInput{TaskID: task.ID, ActorID: task.AssignedTo, Status: taskcore.StatusBlocked, Reason: "missing input"}); err != nil {
					t.Fatal(err)
				}
			}
			if err := svc.EndScheduledTurn(task.RoomID, source, "agent-dev", "completed", "done"); err != nil {
				t.Fatal(err)
			}
			got, _ := core.Get(task.ID)
			if !blocked && (got.Status != taskcore.StatusCompleted || got.Result != "done") {
				t.Fatalf("claimed task: %+v", got)
			}
			if blocked && (got.Status != taskcore.StatusFailed || !strings.Contains(got.Error, "missing input")) {
				t.Fatalf("blocked task: %+v", got)
			}
		})
	}
}

func TestCreateAgentTaskRejectsMissingAgentWhenAgentServiceConfigured(t *testing.T) {
	core := taskcore.NewService()
	imSvc := im.NewService()
	agentSvc := newTestAgentService(t, nil)
	svc := NewService(core, imSvc, agentengine.New(agentSvc), nil)

	_, err := svc.CreateAgentTask(context.Background(), CreateInput{
		AgentID:   "agent-missing",
		Title:     "Fix flaky test",
		CreatedBy: im.AdminUserID,
	})
	if err == nil {
		t.Fatal("CreateAgentTask() error = nil, want missing agent error")
	}
	if !strings.Contains(err.Error(), `agent "agent-missing" not found`) {
		t.Fatalf("CreateAgentTask() error = %v, want missing agent context", err)
	}
	if _, ok := imSvc.User("user-missing"); ok {
		t.Fatal("User(user-missing) exists, want no IM user for missing agent")
	}
	if rooms := imSvc.ListRooms(); len(rooms) != 0 {
		t.Fatalf("ListRooms() len = %d, want no IM rooms for missing agent", len(rooms))
	}
}

func TestClaimAndCompleteAgentTask(t *testing.T) {
	core := taskcore.NewService()
	imSvc := im.NewService()
	svc := NewService(core, imSvc, nil, nil)
	task, err := svc.CreateAgentTask(context.Background(), CreateInput{
		AgentID:   "agent-dev",
		Title:     "Fix flaky test",
		CreatedBy: im.AdminUserID,
	})
	if err != nil {
		t.Fatalf("CreateAgentTask() error = %v", err)
	}
	claimed, err := svc.Claim(ClaimInput{TaskID: task.ID, ParticipantID: "pt-dev"})
	if err != nil {
		t.Fatalf("Claim() error = %v", err)
	}
	if claimed.Status != taskcore.StatusInProgress || claimed.ClaimedBy != "pt-dev" {
		t.Fatalf("Claim() = %+v, want in_progress by pt-dev", claimed)
	}
	completed, err := svc.Update(UpdateInput{
		TaskID:  task.ID,
		ActorID: "pt-dev",
		Status:  taskcore.StatusCompleted,
		Result:  "done",
	})
	if err != nil {
		t.Fatalf("Update(completed) error = %v", err)
	}
	if completed.Status != taskcore.StatusCompleted || completed.Result != "done" {
		t.Fatalf("Update(completed) = %+v, want completed", completed)
	}
}

func newTestAgentService(t *testing.T, agents []agent.Agent) *agent.Controller {
	t.Helper()

	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	statePath := filepath.Join(dir, "agents.json")
	data, err := json.Marshal(map[string]any{"agents": agents})
	if err != nil {
		t.Fatalf("marshal seeded agents: %v", err)
	}
	if err := os.WriteFile(statePath, append(data, '\n'), 0o600); err != nil {
		t.Fatalf("write seeded agents: %v", err)
	}
	svc, err := agent.NewController(config.ModelConfig{
		Provider: config.ProviderLLMAPI,
		BaseURL:  "http://127.0.0.1:4000",
		APIKey:   "sk-test",
		ModelID:  "model-1",
	}, config.ServerConfig{}, "manager-image:test", statePath)
	if err != nil {
		t.Fatalf("agent.NewService() error = %v", err)
	}
	return svc
}

func testWorkerAgent(id, name string) agent.Agent {
	return agent.Agent{
		ID:          id,
		Name:        name,
		Description: "Test worker",
		Role:        agent.RoleWorker,
		RuntimeKind: agent.RuntimeKindCodex,
		RuntimeID:   "rt-" + id,
		Image:       "agent-image:test",
		Status:      "running",
		AgentProfile: agent.AgentProfile{
			Provider:        agent.ProviderAPI,
			BaseURL:         "http://127.0.0.1:4000",
			APIKey:          "sk-test",
			ModelID:         "model-1",
			ProfileComplete: true,
		},
		ProfileComplete: true,
	}
}

func TestManagerAgentTaskCanClaimExecuteAndComplete(t *testing.T) {
	core := taskcore.NewService()
	imSvc := im.NewService()
	svc := NewService(core, imSvc, nil, nil)
	task, err := svc.CreateAgentTask(context.Background(), CreateInput{AgentID: agent.ManagerUserID, Title: "Summarize", Body: "Report work", CreatedBy: "scheduler"})
	if err != nil {
		t.Fatal(err)
	}
	if task.AssignedTo != agent.ManagerParticipantID {
		t.Fatalf("assigned=%s", task.AssignedTo)
	}
	room, ok := imSvc.Room(task.RoomID)
	if !ok || !room.IsDirect {
		t.Fatalf("room=%+v", room)
	}
	message := room.Messages[len(room.Messages)-1]
	if !strings.Contains(message.Content, "--actor-id pt-manager") || message.Event == nil || message.Event.Key != "task_assigned" {
		t.Fatalf("assignment=%+v", message)
	}
	if _, err := svc.Claim(ClaimInput{TaskID: task.ID, ParticipantID: agent.ManagerParticipantID}); err != nil {
		t.Fatal(err)
	}
	done, err := svc.Update(UpdateInput{TaskID: task.ID, ActorID: agent.ManagerParticipantID, Status: taskcore.StatusCompleted, Result: "Summary ready"})
	if err != nil || done.Status != taskcore.StatusCompleted {
		t.Fatalf("done=%+v err=%v", done, err)
	}
}
