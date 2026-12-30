package agenttask

import (
	"context"
	"csgclaw/internal/agentengine"
	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/apitypes"
	"csgclaw/internal/im"
	"csgclaw/internal/participant"
	"csgclaw/internal/taskcore"
	"errors"
	"fmt"
	"strings"
	"time"
)

type participantLookup interface {
	List(opts participant.ListOptions) []apitypes.Participant
}

type Service struct {
	core         *taskcore.Service
	im           *im.Service
	agents       agentengine.AgentInterface
	participants participantLookup
}

// Core shares the task repository with other assignment workflows at wiring time.
func (s *Service) Core() *taskcore.Service {
	if s == nil {
		return nil
	}
	return s.core
}

type CreateInput struct {
	ID             string
	AgentID        string
	Title          string
	Body           string
	CreatedBy      string
	NewTaskSession bool
}

type ClaimInput struct {
	TaskID        string
	ParticipantID string
}

type UpdateInput struct {
	TaskID  string
	ActorID string
	Status  string
	Result  string
	Error   string
	Reason  string
}

func NewService(core *taskcore.Service, imSvc *im.Service, engine agentengine.Interface, participantSvc participantLookup) *Service {
	var agents agentengine.AgentInterface
	if engine != nil {
		agents = engine.Agents()
	}
	return &Service{
		core:         core,
		im:           imSvc,
		agents:       agents,
		participants: participantSvc,
	}
}

func (s *Service) CreateAgentTask(ctx context.Context, input CreateInput) (taskcore.Task, error) {
	_ = ctx
	if s == nil || s.core == nil {
		return taskcore.Task{}, fmt.Errorf("task core service is not configured")
	}
	if s.im == nil {
		return taskcore.Task{}, fmt.Errorf("im service is not configured")
	}
	agentID := agent.CanonicalID(input.AgentID)
	if agentID == "" {
		return taskcore.Task{}, fmt.Errorf("agent_id is required")
	}
	title := strings.TrimSpace(input.Title)
	if title == "" {
		return taskcore.Task{}, fmt.Errorf("title is required")
	}

	name, description, err := s.agentIdentity(agentID)
	if err != nil {
		return taskcore.Task{}, err
	}
	role := agent.RoleWorker
	if agentID == agent.ManagerUserID {
		role = agent.RoleManager
	}
	user, room, err := s.im.EnsureAgentUser(im.EnsureAgentUserRequest{
		ID:             agentID,
		Name:           name,
		Description:    description,
		Role:           role,
		SkipDirectRoom: input.NewTaskSession,
	})
	if err != nil {
		return taskcore.Task{}, err
	}
	if input.NewTaskSession {
		session, err := s.im.CreateRoom(im.CreateRoomRequest{
			Title:       title,
			CreatorID:   im.AdminUserID,
			MemberIDs:   []string{user.ID},
			IsDirect:    true,
			TaskSession: true,
		})
		if err != nil {
			return taskcore.Task{}, err
		}
		room = &session
	}
	if room == nil {
		return taskcore.Task{}, fmt.Errorf("agent direct room was not created")
	}

	assignedTo := s.participantIDForAgentID(agentID)
	turnState := ""
	if input.NewTaskSession && strings.TrimSpace(input.CreatedBy) == "scheduler" {
		turnState = "pending"
	}
	task, err := s.core.CreateRoot(taskcore.CreateRootInput{
		ScheduledTurnState: turnState,
		ID:                 strings.TrimSpace(input.ID),
		AssignmentType:     taskcore.AssignmentTypeAgent,
		AssignmentID:       agentID,
		Title:              title,
		Body:               strings.TrimSpace(input.Body),
		CreatedBy:          firstNonEmpty(strings.TrimSpace(input.CreatedBy), im.AdminUserID),
		AssignedTo:         assignedTo,
		ExecutionChannel:   "csgclaw",
		RoomID:             room.ID,
	})
	if err != nil {
		if input.NewTaskSession {
			err = errors.Join(err, s.im.DeleteRoom(room.ID))
		}
		return taskcore.Task{}, err
	}

	if _, err := s.im.DeliverEvent(im.DeliverEventRequest{
		RoomID:    room.ID,
		SenderID:  im.AdminUserID,
		MentionID: user.ID,
		Content:   renderInitialMessage(task),
		MessageID: "agent-task-" + task.ID + "-created",
		Event: &im.EventPayload{
			Key:       "task_assigned",
			ActorID:   firstNonEmpty(strings.TrimSpace(input.CreatedBy), im.AdminUserID),
			Title:     renderTaskAssignmentEventTitle(task.ID, task.Title),
			TargetIDs: []string{user.ID},
		},
	}); err != nil {
		if input.NewTaskSession {
			// A task with no delivered assignment cannot run. Release the schedule
			// for its next trigger while retaining the failed run for inspection.
			markFailed := s.core.Mutate(task.ID, func(snapshot *taskcore.Snapshot, _ func() (string, error)) error {
				snapshot.Root.Status = taskcore.StatusFailed
				snapshot.Root.Error = err.Error()
				snapshot.Root.UpdatedAt = time.Now().UTC()
				snapshot.Events = append(snapshot.Events, taskcore.TaskEvent{
					Type: taskcore.EventTaskFailed, TaskID: task.ID, ActorID: task.CreatedBy, Summary: err.Error(),
				})
				return nil
			})
			err = errors.Join(err, markFailed)
		}
		return taskcore.Task{}, err
	}
	return task, nil
}

func (s *Service) List() []taskcore.Task {
	if s == nil || s.core == nil {
		return nil
	}
	tasks := s.core.ListGlobal()
	out := make([]taskcore.Task, 0, len(tasks))
	for _, task := range tasks {
		if task.AssignmentType == taskcore.AssignmentTypeAgent {
			out = append(out, task)
		}
	}
	return out
}

// FailScheduledTurn records a failed initial assignment turn without changing
// tasks belonging to other messages, agents, or already completed work.
func (s *Service) FailScheduledTurn(roomID, sourceID, agentID, failure string) error {
	if s == nil || s.core == nil || !strings.HasPrefix(sourceID, "agent-task-task-scheduled-run-") || !strings.HasSuffix(sourceID, "-created") {
		return nil
	}
	id := strings.TrimSuffix(strings.TrimPrefix(sourceID, "agent-task-"), "-created")
	if _, ok := s.core.Get(id); !ok {
		return nil
	}
	return s.core.Mutate(id, func(snapshot *taskcore.Snapshot, _ func() (string, error)) error {
		task := &snapshot.Root
		if task.ID != id || task.CreatedBy != "scheduler" || task.RoomID != roomID || task.AssignmentType != taskcore.AssignmentTypeAgent || task.AssignmentID != agent.CanonicalID(agentID) {
			return nil
		}
		if task.Status != taskcore.StatusAssigned && task.Status != taskcore.StatusInProgress && task.Status != taskcore.StatusBlocked {
			return nil
		}
		failure = strings.TrimSpace(failure)
		if failure == "" {
			failure = "Scheduled task execution failed"
		}
		task.Status = taskcore.StatusFailed
		task.Error = failure
		task.UpdatedAt = time.Now().UTC()
		snapshot.Events = append(snapshot.Events, taskcore.TaskEvent{Type: taskcore.EventTaskFailed, TaskID: id, ActorID: "scheduler", Summary: failure})
		return nil
	})
}

// BeginScheduledTurn serializes assignment delivery with timeout recovery.
// Non-scheduler messages are allowed through without changing task state.
func (s *Service) BeginScheduledTurn(roomID, sourceID, agentID string) (bool, error) {
	continuation := strings.HasPrefix(sourceID, "continuation:")
	continuationID := ""
	if continuation {
		encoded := strings.TrimPrefix(sourceID, "continuation:")
		separator := strings.LastIndex(encoded, ":")
		if separator <= 0 {
			return false, fmt.Errorf("invalid scheduled continuation")
		}
		continuationID, sourceID = encoded[:separator], encoded[separator+1:]
	}
	id := scheduledTaskID(sourceID)
	if id == "" {
		return true, nil
	}
	if s == nil || s.core == nil {
		return false, fmt.Errorf("task core service is not configured")
	}
	allowed := false
	err := s.core.Mutate(id, func(snapshot *taskcore.Snapshot, _ func() (string, error)) error {
		task := &snapshot.Root
		if !scheduledTurnMatches(task, id, roomID, agentID) {
			return taskcore.ErrTaskNotFound
		}
		if continuation {
			for _, seen := range task.ScheduledContinuationIDs {
				if seen == continuationID {
					return nil
				}
			}
			if task.ScheduledTurnState == "running" {
				return fmt.Errorf("scheduled turn has not reached its interaction wait state")
			}
			if (task.Status != taskcore.StatusAssigned && task.Status != taskcore.StatusInProgress && task.Status != taskcore.StatusBlocked) || task.ScheduledTurnState != "waiting" {
				return nil
			}
			task.ScheduledContinuationIDs = append(task.ScheduledContinuationIDs, continuationID)
		} else if task.Status != taskcore.StatusAssigned || (task.ScheduledTurnState != "" && task.ScheduledTurnState != "pending") {
			return nil
		}
		task.ScheduledTurnState = "running"
		task.UpdatedAt = time.Now().UTC()
		allowed = true
		return nil
	})
	return allowed && err == nil, err
}

// EndScheduledTurn records only confirmed terminal outcomes. A running or
// uncertain turn keeps its durable marker and continues to block redispatch.
func (s *Service) EndScheduledTurn(roomID, sourceID, agentID, outcome, summary string) error {
	id := scheduledTaskID(sourceID)
	if id == "" {
		return nil
	}
	if s == nil || s.core == nil {
		return fmt.Errorf("task core service is not configured")
	}
	return s.core.Mutate(id, func(snapshot *taskcore.Snapshot, _ func() (string, error)) error {
		task := &snapshot.Root
		if !scheduledTurnMatches(task, id, roomID, agentID) {
			return taskcore.ErrTaskNotFound
		}
		if task.ScheduledTurnState != "running" {
			return nil
		}
		if outcome == "waiting" {
			task.ScheduledTurnState = "waiting"
			task.UpdatedAt = time.Now().UTC()
			return nil
		}
		if outcome != "completed" && outcome != "failed" {
			return nil
		}
		if task.Status != taskcore.StatusAssigned && task.Status != taskcore.StatusInProgress && task.Status != taskcore.StatusBlocked {
			task.ScheduledTurnState = "finished"
			task.UpdatedAt = time.Now().UTC()
			return nil
		}
		if task.Status == taskcore.StatusBlocked && outcome == "completed" {
			outcome = "failed"
			summary = "Scheduled task ended while blocked: " + strings.TrimSpace(task.Error)
		}
		summary = strings.TrimSpace(summary)
		if summary == "" {
			if outcome == "completed" {
				summary = "Scheduled task execution completed"
			} else {
				summary = "Scheduled task execution failed"
			}
		}
		now := time.Now().UTC()
		task.ScheduledTurnState = "finished"
		task.UpdatedAt = now
		event := taskcore.EventTaskFailed
		if outcome == "completed" {
			task.Status, task.Result, task.Error, task.CompletedAt = taskcore.StatusCompleted, summary, "", &now
			event = taskcore.EventTaskCompleted
		} else {
			task.Status, task.Error, task.Result, task.CompletedAt = taskcore.StatusFailed, summary, "", nil
		}
		snapshot.Events = append(snapshot.Events, taskcore.TaskEvent{Type: event, TaskID: id, ActorID: "scheduler", Summary: summary})
		return nil
	})
}

func scheduledTaskID(sourceID string) string {
	if !strings.HasPrefix(sourceID, "agent-task-task-scheduled-run-") || !strings.HasSuffix(sourceID, "-created") {
		return ""
	}
	return strings.TrimSuffix(strings.TrimPrefix(sourceID, "agent-task-"), "-created")
}

func scheduledTurnMatches(task *taskcore.Task, id, roomID, agentID string) bool {
	return task.ID == id && task.CreatedBy == "scheduler" && task.RoomID == roomID && task.AssignmentType == taskcore.AssignmentTypeAgent && task.AssignmentID == agent.CanonicalID(agentID)
}

// RecoverScheduledWait uses a persisted detached question as evidence that the
// producing turn ended. Never reset a continuation that was already admitted.
func (s *Service) RecoverScheduledWait(roomID, sourceID, agentID, continuationID string) error {
	id := scheduledTaskID(sourceID)
	if id == "" || !strings.HasPrefix(continuationID, "structured-user-input-") {
		return fmt.Errorf("invalid scheduled interaction")
	}
	return s.core.Mutate(id, func(snapshot *taskcore.Snapshot, _ func() (string, error)) error {
		task := &snapshot.Root
		if !scheduledTurnMatches(task, id, roomID, agentID) {
			return taskcore.ErrTaskNotFound
		}
		for _, admitted := range task.ScheduledContinuationIDs {
			if admitted == continuationID {
				return nil
			}
		}
		if task.ScheduledTurnState == "running" && (task.Status == taskcore.StatusAssigned || task.Status == taskcore.StatusInProgress || task.Status == taskcore.StatusBlocked) {
			task.ScheduledTurnState = "waiting"
			task.UpdatedAt = time.Now().UTC()
		}
		return nil
	})
}

// FailStaleScheduledAssignment atomically retires an unstarted scheduler task.
// A task claimed while reconciliation was running must remain untouched.
func (s *Service) FailStaleScheduledAssignment(id, failure string) (taskcore.Task, error) {
	if s == nil || s.core == nil {
		return taskcore.Task{}, fmt.Errorf("task core service is not configured")
	}
	failure = strings.TrimSpace(failure)
	if failure == "" {
		return taskcore.Task{}, fmt.Errorf("error is required")
	}
	var result taskcore.Task
	err := s.core.Mutate(id, func(snapshot *taskcore.Snapshot, _ func() (string, error)) error {
		task := &snapshot.Root
		if task.ID != id || task.CreatedBy != "scheduler" || task.AssignmentType != taskcore.AssignmentTypeAgent {
			return taskcore.ErrTaskNotFound
		}
		if task.Status == taskcore.StatusAssigned && task.ScheduledTurnState == "pending" {
			task.Status = taskcore.StatusFailed
			task.Error = failure
			task.Result = ""
			task.CompletedAt = nil
			task.UpdatedAt = time.Now().UTC()
			snapshot.Events = append(snapshot.Events, taskcore.TaskEvent{Type: taskcore.EventTaskFailed, TaskID: id, ActorID: "scheduler", Summary: failure})
		}
		result = *task
		return nil
	})
	return result, err
}

func (s *Service) Claim(input ClaimInput) (taskcore.Task, error) {
	if s == nil || s.core == nil {
		return taskcore.Task{}, fmt.Errorf("task core service is not configured")
	}
	if task, ok := s.core.Get(input.TaskID); !ok || task.AssignmentType != taskcore.AssignmentTypeAgent {
		return taskcore.Task{}, taskcore.ErrTaskNotFound
	}
	task, err := s.core.Claim(taskcore.ClaimInput{
		TaskID:        input.TaskID,
		ParticipantID: strings.TrimSpace(input.ParticipantID),
	})
	if err != nil {
		return taskcore.Task{}, err
	}
	return task, nil
}

func (s *Service) Update(input UpdateInput) (taskcore.Task, error) {
	if s == nil || s.core == nil {
		return taskcore.Task{}, fmt.Errorf("task core service is not configured")
	}
	if task, ok := s.core.Get(input.TaskID); !ok || task.AssignmentType != taskcore.AssignmentTypeAgent {
		return taskcore.Task{}, taskcore.ErrTaskNotFound
	}
	var (
		task taskcore.Task
		err  error
	)
	switch strings.TrimSpace(input.Status) {
	case taskcore.StatusCompleted:
		task, err = s.core.Complete(taskcore.CompleteInput{
			TaskID:  input.TaskID,
			ActorID: strings.TrimSpace(input.ActorID),
			Result:  strings.TrimSpace(input.Result),
		})
	case taskcore.StatusFailed:
		task, err = s.core.Fail(taskcore.FailInput{
			TaskID:  input.TaskID,
			ActorID: strings.TrimSpace(input.ActorID),
			Error:   strings.TrimSpace(input.Error),
		})
	case taskcore.StatusBlocked:
		task, err = s.core.Block(taskcore.BlockInput{
			TaskID:  input.TaskID,
			ActorID: strings.TrimSpace(input.ActorID),
			Reason:  strings.TrimSpace(input.Reason),
		})
	default:
		return taskcore.Task{}, fmt.Errorf("unsupported status update %q", input.Status)
	}
	if err != nil {
		return taskcore.Task{}, err
	}
	return task, nil
}

func (s *Service) agentIdentity(agentID string) (string, string, error) {
	if s != nil && s.agents != nil {
		if got, err := s.agents.Get(context.Background(), agentID, agentengine.AgentGetOptions{}); err == nil {
			if got.ArchivedAt != nil {
				return "", "", fmt.Errorf("agent is archived")
			}
			return firstNonEmpty(strings.TrimSpace(got.Spec.Name), fallbackAgentName(agentID)), strings.TrimSpace(got.Spec.Description), nil
		}
		return "", "", fmt.Errorf("agent %q not found", agentID)
	}
	return fallbackAgentName(agentID), "", nil
}

func (s *Service) participantIDForAgentID(agentID string) string {
	agentID = strings.TrimSpace(agentID)
	if agentID == "" {
		return ""
	}
	if s != nil && s.participants != nil {
		for _, item := range s.participants.List(participant.ListOptions{Channel: participant.ChannelCSGClaw, AgentID: agentID}) {
			if participantID := strings.TrimSpace(item.ID); participantID != "" {
				return participantID
			}
		}
	}
	if agentID == agent.ManagerUserID {
		return agent.ManagerParticipantID
	}
	suffix := strings.TrimPrefix(agentID, agent.AgentIDPrefix)
	if suffix == "" {
		suffix = agentID
	}
	return "pt-" + suffix
}

func renderInitialMessage(task taskcore.Task) string {
	var b strings.Builder
	b.WriteString("Task ")
	b.WriteString(task.ID)
	b.WriteString(" assigned to you.\n\nTitle: ")
	b.WriteString(task.Title)
	if strings.TrimSpace(task.Body) != "" {
		b.WriteString("\n\nDescription:\n")
		b.WriteString(strings.TrimSpace(task.Body))
	}
	b.WriteString("\n\nClaim it with:\n")
	b.WriteString("csgclaw-cli task claim --task ")
	b.WriteString(task.ID)
	b.WriteString(" --actor-id ")
	b.WriteString(task.AssignedTo)
	b.WriteString("\nIf blocked, claim it again when ready to resume.")
	b.WriteString("\n\nWhen finished, update it with:\n")
	b.WriteString("csgclaw-cli task update --task ")
	b.WriteString(task.ID)
	b.WriteString(" --actor-id ")
	b.WriteString(task.AssignedTo)
	b.WriteString(" --status completed --result \"<summary>\"")
	return b.String()
}

func renderTaskAssignmentEventTitle(taskID, title string) string {
	taskLabel := strings.TrimSpace(taskID)
	if taskLabel == "" {
		taskLabel = "task"
	}
	title = compactTaskAssignmentTitle(title)
	if title == "" {
		return taskLabel
	}
	return taskLabel + " [" + title + "]"
}

func compactTaskAssignmentTitle(title string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(title)), " ")
}

func fallbackAgentName(agentID string) string {
	agentID = strings.TrimSpace(agentID)
	if agentID == agent.ManagerUserID {
		return agent.ManagerName
	}
	name := strings.TrimPrefix(agentID, agent.AgentIDPrefix)
	name = strings.TrimPrefix(name, "u-")
	if name == "" {
		name = "agent"
	}
	return name
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func (s *Service) CancelAgentTasks(agentID string) error {
	for _, task := range s.List() {
		if task.AssignmentID != agentID || task.Status == taskcore.StatusCompleted || task.Status == taskcore.StatusFailed || task.Status == taskcore.StatusCancelled {
			continue
		}
		if err := s.core.Mutate(task.ID, func(a *taskcore.Snapshot, _ func() (string, error)) error {
			if a.Root.Status == taskcore.StatusCompleted || a.Root.Status == taskcore.StatusFailed || a.Root.Status == taskcore.StatusCancelled {
				return nil
			}
			a.Root.Status = taskcore.StatusCancelled
			a.Root.Error = "agent archived"
			a.Root.UpdatedAt = time.Now().UTC()
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}
