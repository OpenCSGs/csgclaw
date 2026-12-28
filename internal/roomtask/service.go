// Package roomtask coordinates room work over the shared task aggregate.
// It owns no teams or member store: every decision reads the current room roster.
package roomtask

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"csgclaw/internal/taskcore"
)

var ErrRoomHasActiveTasks = errors.New("finish or stop active room tasks before deleting the room")

const (
	EventDispatched = "task.dispatched"
	EventFeedback   = "task.feedback"
	EventReported   = "task.reported"
	EventPlanned    = "task.planned"
	EventExtended   = "task.plan_extended"
	EventReviewed   = "task.reviewed"
)

type Roster struct {
	RoomID, ManagerID string
	WorkerIDs         []string
}
type Projection struct {
	ID, RoomID, TaskID, SenderID, TargetID, Kind, Title, Content string
	Attempt                                                      int
}
type WorkerTurnEnd struct {
	RoomID, TaskID, ParticipantID string
	StartedAt                     time.Time
	Attempt                       int
	Stopped                       bool
	RecoveryRequired              bool
	Succeeded                     bool
	Result                        string
	Failure                       string
}

type Service struct {
	mu           sync.Mutex
	core         *taskcore.Service
	roster       func(string) (Roster, bool)
	send         func(Projection) error
	closingRooms map[string]bool
	// pendingDelivery marks rooms whose durable events have not been fully
	// projected yet. A no-op mutation must still retry delivery while this is
	// set (for example, retrying a report whose first delivery failed), but
	// must not replay an already-delivered room.
	pendingDelivery map[string]bool
	// deliveryGeneration changes whenever an event is added or a delivery
	// attempt fails. A replay clears pendingDelivery only if the generation it
	// started with is still current; otherwise a newer failed replay would be
	// erased by the older successful one.
	deliveryGeneration map[string]uint64
	// delivered remembers which projections this process already handed to the
	// sink, so a new event does not replay the whole room history. The map is
	// intentionally empty on restart: the first mutation then replays once,
	// which is how a crash between ledger commit and delivery is repaired.
	delivered map[string]map[string]bool
}

func NewService(core *taskcore.Service, roster func(string) (Roster, bool), send func(Projection) error) *Service {
	return &Service{core: core, roster: roster, send: send, closingRooms: make(map[string]bool), pendingDelivery: make(map[string]bool), deliveryGeneration: make(map[string]uint64), delivered: make(map[string]map[string]bool)}
}

func (s *Service) List(roomID string) []taskcore.Task {
	out := []taskcore.Task{}
	for _, t := range s.core.ListGlobal() {
		if t.AssignmentType == taskcore.AssignmentTypeRoom && t.RoomMode != taskcore.RoomModeAutonomous && (roomID == "" || t.RoomID == roomID) {
			out = append(out, t)
		}
	}
	return out
}
func (s *Service) Get(roomID, id string) (taskcore.Task, bool) {
	t, ok := s.core.Get(id)
	return t, ok && t.AssignmentType == taskcore.AssignmentTypeRoom && t.RoomMode != taskcore.RoomModeAutonomous && t.RoomID == roomID
}

// Resolve looks up a room task by its globally unique task id. Room-scoped
// mutations still receive the resolved room id and validate it in Get/change.
func (s *Service) Resolve(id string) (taskcore.Task, bool) {
	if s == nil || s.core == nil {
		return taskcore.Task{}, false
	}
	t, ok := s.core.Get(id)
	return t, ok && t.AssignmentType == taskcore.AssignmentTypeRoom && t.RoomMode != taskcore.RoomModeAutonomous
}
func (s *Service) members(room string) (Roster, error) {
	if s.roster == nil {
		return Roster{}, fmt.Errorf("room roster unavailable")
	}
	r, ok := s.roster(room)
	if !ok || r.RoomID != room || r.ManagerID == "" {
		return Roster{}, fmt.Errorf("collaboration room or manager unavailable")
	}
	return r, nil
}
func worker(r Roster, id string) bool {
	if id == "" || id == r.ManagerID {
		return false
	}
	for _, member := range r.WorkerIDs {
		if id == member {
			return true
		}
	}
	return false
}
func Terminal(status string) bool {
	return status == taskcore.StatusCompleted || status == taskcore.StatusFailed || status == taskcore.StatusCancelled
}

func (s *Service) Create(room, source, requester, title, body string) (taskcore.Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closingRooms[room] {
		return taskcore.Task{}, fmt.Errorf("room is being deleted")
	}
	r, err := s.members(room)
	if err != nil {
		return taskcore.Task{}, err
	}
	if worker(r, requester) {
		return taskcore.Task{}, fmt.Errorf("workers cannot create parent tasks")
	}
	if strings.TrimSpace(source) == "" {
		return taskcore.Task{}, fmt.Errorf("source message is required")
	}
	for _, t := range s.List(room) {
		if t.ParentID != "" {
			continue
		}
		if t.SourceMessageID == source {
			return t, nil
		}
	}
	if len(r.WorkerIDs) == 0 {
		return taskcore.Task{}, fmt.Errorf("add an available room worker before starting")
	}
	return s.core.CreateRoot(taskcore.CreateRootInput{AssignmentType: taskcore.AssignmentTypeRoom, AssignmentID: room, RoomID: room, ExecutionChannel: "csgclaw", AssignedTo: r.ManagerID, CreatedBy: requester, SourceMessageID: source, Title: title, Body: body})
}

// The manager supplies the plan it has reasoned about. Planning does not start
// a second hidden model turn, and never guesses assignees from global agents.
type PlanItem struct {
	ScionPath     string   `json:"scion_path,omitempty"`
	IDRef         string   `json:"id_ref"`
	Title         string   `json:"title"`
	Body          string   `json:"body,omitempty"`
	AssignedTo    string   `json:"assigned_to"`
	DependsOnRefs []string `json:"depends_on_refs,omitempty"`
}

func validatePlan(items []PlanItem, roster Roster, existing ...taskcore.Task) error {
	if len(items) == 0 {
		return fmt.Errorf("tasks must contain at least one concrete worker subtask")
	}
	refs := map[string]PlanItem{}
	paths := map[string]bool{}
	for _, task := range existing {
		refs[task.ID] = PlanItem{IDRef: task.ID}
		paths[task.ScionPath] = true
	}
	for _, item := range items {
		if strings.TrimSpace(item.IDRef) == "" || strings.TrimSpace(item.Title) == "" || !worker(roster, item.AssignedTo) {
			return fmt.Errorf("each task needs id_ref, title and an assigned_to from current room workers")
		}
		if _, exists := refs[item.IDRef]; exists {
			return fmt.Errorf("duplicate id_ref %q", item.IDRef)
		}
		if item.ScionPath != "" {
			if paths[item.ScionPath] {
				return fmt.Errorf("duplicate Scion path %q", item.ScionPath)
			}
			paths[item.ScionPath] = true
		}
		refs[item.IDRef] = item
	}
	visiting, done := map[string]bool{}, map[string]bool{}
	var visit func(string) error
	visit = func(ref string) error {
		if visiting[ref] {
			return fmt.Errorf("cyclic task dependency %q", ref)
		}
		if done[ref] {
			return nil
		}
		item, ok := refs[ref]
		if !ok {
			return fmt.Errorf("unknown dependency %q", ref)
		}
		visiting[ref] = true
		for _, dep := range item.DependsOnRefs {
			if err := visit(dep); err != nil {
				return err
			}
		}
		visiting[ref], done[ref] = false, true
		return nil
	}
	for ref := range refs {
		if err := visit(ref); err != nil {
			return err
		}
	}
	return nil
}

// change delivers projections when the durable mutation produced a new event,
// or when an earlier mutation still has undelivered events. A no-op mutation
// in a fully delivered room (for example, reporting the same parent result
// twice) must not trigger a room-wide delivery replay.
func (s *Service) change(room, id string, fn func(Roster, *taskcore.Snapshot, func() (string, error)) error) error {
	eventsBefore, eventsAfter := 0, 0
	err := s.changeState(room, id, func(r Roster, a *taskcore.Snapshot, allocate func() (string, error)) error {
		eventsBefore = len(a.Events)
		if err := fn(r, a, allocate); err != nil {
			return err
		}
		eventsAfter = len(a.Events)
		return nil
	})
	if err != nil {
		return err
	}
	s.mu.Lock()
	if eventsAfter > eventsBefore {
		s.deliveryGeneration[room]++
		s.pendingDelivery[room] = true
	}
	pending := s.pendingDelivery[room]
	s.mu.Unlock()
	if !pending {
		return nil
	}
	return s.RetryDelivery(room)
}

// changeState serializes mutations with room deletion and recovery.
// A claim has no outgoing projection and must not depend on replaying old messages.
func (s *Service) changeState(room, id string, fn func(Roster, *taskcore.Snapshot, func() (string, error)) error) error {
	s.mu.Lock()
	var err error
	if s.closingRooms[room] {
		err = fmt.Errorf("room is being deleted")
	}
	var roster Roster
	if err == nil {
		roster, err = s.members(room)
	}
	if err == nil {
		if _, ok := s.Get(room, id); !ok {
			err = fmt.Errorf("room task not found")
		}
	}
	if err == nil {
		err = s.core.Mutate(id, func(a *taskcore.Snapshot, allocate func() (string, error)) error {
			return fn(roster, a, allocate)
		})
	}
	s.mu.Unlock()
	return err
}

// BeginRoomDeletion prevents new room-task mutations while the caller removes
// the room. A room with unfinished work must be stopped and reported first so
// no persisted execution can become an orphan.
func (s *Service) BeginRoomDeletion(room string) (func(), error) {
	room = strings.TrimSpace(room)
	if room == "" {
		return nil, fmt.Errorf("room is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closingRooms[room] {
		return nil, fmt.Errorf("room is already being deleted")
	}
	for _, task := range s.List(room) {
		if !Terminal(task.Status) || task.RecoveryRequired {
			return nil, ErrRoomHasActiveTasks
		}
	}
	s.closingRooms[room] = true
	var once sync.Once
	return func() {
		once.Do(func() {
			s.mu.Lock()
			delete(s.closingRooms, room)
			s.mu.Unlock()
		})
	}, nil
}

func (s *Service) Plan(room, id, summary string, items []PlanItem, autoStart bool) error {
	return s.change(room, id, func(r Roster, a *taskcore.Snapshot, allocate func() (string, error)) error {
		if a.Root.UserPaused || a.Root.ID != id || Terminal(a.Root.Status) || a.Root.Status == taskcore.StatusStopping {
			return fmt.Errorf("only a manager parent task can be planned")
		}
		if err := validatePlan(items, r); err != nil {
			return err
		}
		if len(a.Children) > 0 {
			return fmt.Errorf("task already planned; inspect existing tasks")
		}
		ids := map[string]string{}
		for _, item := range items {
			value, err := allocate()
			if err != nil {
				return err
			}
			ids[item.IDRef] = value
		}
		now := time.Now().UTC()
		for i, item := range items {
			t := taskcore.Task{ID: ids[item.IDRef], ParentID: id, AssignmentType: a.Root.AssignmentType, AssignmentID: a.Root.AssignmentID, RoomID: room, ExecutionChannel: "csgclaw", Title: strings.TrimSpace(item.Title), Body: item.Body, ScionPath: item.ScionPath, AssignedTo: item.AssignedTo, CreatedBy: r.ManagerID, Status: taskcore.StatusPending, Priority: len(items) - i, CreatedAt: now, UpdatedAt: now}
			for _, dep := range item.DependsOnRefs {
				t.DependsOn = append(t.DependsOn, ids[dep])
			}
			a.Children = append(a.Children, t)
			appendEvent(a, taskcore.EventTaskCreated, &t, r.ManagerID, t.Title)
		}
		a.Root.PlanSummary, a.Root.UpdatedAt = summary, now
		if autoStart {
			a.Root.Status = taskcore.StatusInProgress
		}
		appendEvent(a, EventPlanned, &a.Root, r.ManagerID, first(summary, a.Root.Title))
		return nil
	})
}

// Start activates a planned parent. Only explicit Manager Dispatch starts workers.
func (s *Service) Start(room, id string) error {
	return s.StartFromMessage(room, id, time.Time{})
}

// StartFromMessage requires a newer human instruction to resume a paused goal.
// The caller resolves the timestamp from the room, never from the Manager.
func (s *Service) StartFromMessage(room, id string, sourceAt time.Time) error {
	return s.change(room, id, func(r Roster, a *taskcore.Snapshot, _ func() (string, error)) error {
		if a.Root.UserPaused && a.Root.ID == id {
			if !sourceAt.After(a.Root.LastUserPauseAt) {
				return fmt.Errorf("task paused by user; resume with the latest explicit user instruction as source_message_id")
			}
			a.Root.UserPaused, a.Root.UpdatedAt = false, time.Now().UTC()
			return nil
		}
		if a.Root.ID != id || Terminal(a.Root.Status) || a.Root.Status == taskcore.StatusStopping || len(a.Children) == 0 {
			return fmt.Errorf("a planned parent is required")
		}
		if a.Root.Status == taskcore.StatusAssigned || a.Root.Status == taskcore.StatusQueued {
			a.Root.Status = taskcore.StatusInProgress
		}
		return nil
	})
}

func appendEvent(a *taskcore.Snapshot, kind string, t *taskcore.Task, actor, summary string) {
	a.Events = append(a.Events, taskcore.TaskEvent{Type: kind, TaskID: t.ID, TargetID: t.AssignedTo, ActorID: actor, Summary: summary, Attempt: t.Attempt, CreatedAt: time.Now().UTC()})
}
func feedback(a *taskcore.Snapshot, r Roster, t *taskcore.Task, summary string) {
	if a.Root.UserPaused {
		return
	}
	a.Events = append(a.Events, taskcore.TaskEvent{Type: EventFeedback, TaskID: t.ID, TargetID: r.ManagerID, ActorID: t.AssignedTo, Summary: summary, Attempt: t.Attempt, CreatedAt: time.Now().UTC()})
}
func child(a *taskcore.Snapshot, id string) *taskcore.Task {
	for i := range a.Children {
		if a.Children[i].ID == id {
			return &a.Children[i]
		}
	}
	return nil
}
func dependenciesReady(a *taskcore.Snapshot, t *taskcore.Task) bool {
	for _, id := range t.DependsOn {
		dep := child(a, id)
		if dep == nil || dep.Status != taskcore.StatusCompleted {
			return false
		}
	}
	return true
}
func running(t taskcore.Task) bool {
	return t.Status == taskcore.StatusInProgress || t.Status == taskcore.StatusAssigned && t.DispatchedAt != nil
}

// Dispatch is a Manager decision. A dependency becoming ready never calls it.
func (s *Service) Dispatch(room, id, assignee string) error {
	return s.change(room, id, func(r Roster, a *taskcore.Snapshot, _ func() (string, error)) error {
		t := child(a, id)
		if t == nil || t.ParentID != a.Root.ID {
			return fmt.Errorf("first-version dispatch requires a direct worker child")
		}
		if a.Root.UserPaused {
			return fmt.Errorf("task paused by user; wait for explicit permission to resume with room_task_start")
		}
		if Terminal(a.Root.Status) || a.Root.Status == taskcore.StatusStopping {
			return fmt.Errorf("parent task is stopping or has ended")
		}
		if t.ScionPath != "" && (!t.ScionApproved || t.ScionIssue == 0) {
			return fmt.Errorf("confirm the Scion plan in the room first")
		}
		if t.RecoveryRequired {
			return fmt.Errorf("verify the previous execution and resolve recovery before dispatch")
		}
		if assignee == "" {
			assignee = t.AssignedTo
		}
		if !worker(r, assignee) {
			return fmt.Errorf("assignee must be a current room worker")
		}
		if running(*t) {
			if assignee == t.AssignedTo {
				return nil
			}
			return fmt.Errorf("stop the active execution before reassignment")
		}
		if t.Status == taskcore.StatusCompleted || t.Status == taskcore.StatusReview {
			return fmt.Errorf("review the submitted result before dispatching again")
		}
		if !dependenciesReady(a, t) {
			return fmt.Errorf("waiting for predecessor acceptance by the manager")
		}
		now := time.Now().UTC()
		t.AssignedTo, t.ClaimedBy, t.Status = assignee, "", taskcore.StatusAssigned
		t.Attempt++
		t.DispatchedAt, t.CompletedAt, t.UpdatedAt = &now, nil, now
		t.Error, t.Review, t.ReviewedBy, t.WaitingOnTaskID = "", "", "", ""
		clearWaiting(t)
		a.Root.Status = taskcore.StatusInProgress
		appendEvent(a, EventDispatched, t, r.ManagerID, t.Title)
		return nil
	})
}

// Update is used only by trusted local stop handling and tests. Remote callers
// must supply the attempt from their dispatch through UpdateExecution.
func (s *Service) Update(room, id, actor, status, result, reason string) (taskcore.Task, error) {
	t, ok := s.Get(room, id)
	if !ok {
		return taskcore.Task{}, fmt.Errorf("task not found")
	}
	return s.UpdateExecution(room, id, actor, status, result, reason, t.Attempt)
}
func (s *Service) UpdateExecution(room, id, actor, status, result, reason string, attempt int) (taskcore.Task, error) {
	return s.UpdateWithCheckpoint(room, id, actor, status, result, reason, attempt, "")
}
func (s *Service) UpdateWithCheckpoint(room, id, actor, status, result, reason string, attempt int, commit string) (taskcore.Task, error) {
	if status == taskcore.StatusCompleted {
		status = taskcore.StatusReview
	}
	change := s.change
	if status == taskcore.StatusInProgress {
		change = s.changeState
	}
	err := change(room, id, func(r Roster, a *taskcore.Snapshot, _ func() (string, error)) error {
		t := child(a, id)
		if t == nil || !worker(r, actor) || actor != t.AssignedTo {
			return fmt.Errorf("only the assigned current room worker can update a subtask")
		}
		if attempt < 1 || attempt != t.Attempt {
			return fmt.Errorf("stale or missing execution attempt")
		}
		if (t.Status == status || t.Status == taskcore.StatusCompleted && status == taskcore.StatusReview) && t.Result == result && t.Error == reason {
			if status == taskcore.StatusInProgress && (t.WaitingOnManager || len(t.WaitingOnMessageIDs) > 0) {
				// The resumed worker re-claims the same active attempt. Treat
				// this idempotent claim as the point where the manager's answer
				// has been received.
				clearWaiting(t)
				t.UpdatedAt = time.Now().UTC()
			}
			return nil
		}
		if Terminal(a.Root.Status) || t.RecoveryRequired {
			return fmt.Errorf("parent execution has ended or execution requires recovery")
		}
		if status == taskcore.StatusInProgress {
			if a.Root.UserPaused || a.Root.Status == taskcore.StatusStopping || t.Status != taskcore.StatusAssigned || t.DispatchedAt == nil || !dependenciesReady(a, t) {
				return fmt.Errorf("only a valid dispatched task with accepted dependencies can be claimed")
			}
			t.ClaimedBy = actor
			// A successful re-claim means the worker received the manager's
			// answer. Clearing here, not on delivery, keeps a late turn-end from
			// the previous attempt from being reviewed as the answer.
			clearWaiting(t)
		} else {
			if t.Status != taskcore.StatusInProgress || t.ClaimedBy != actor {
				return fmt.Errorf("claim the current dispatch before reporting")
			}
			switch status {
			case taskcore.StatusReview:
				if strings.TrimSpace(result) == "" {
					return fmt.Errorf("result is required")
				}
			case taskcore.StatusFailed, taskcore.StatusBlocked, taskcore.StatusCancelled:
				if strings.TrimSpace(reason) == "" {
					return fmt.Errorf("reason is required")
				}
			default:
				return fmt.Errorf("unsupported worker status")
			}
		}
		if status == taskcore.StatusReview && t.ScionPath != "" {
			if t.ScionIssue == 0 || commit == "" {
				return fmt.Errorf("Scion checkpoint required")
			}
			t.ScionCommit = commit
		}
		t.Status, t.Result, t.Error, t.UpdatedAt = status, result, reason, time.Now().UTC()
		if status != taskcore.StatusInProgress {
			clearWaiting(t)
		}
		appendEvent(a, "task."+status, t, actor, first(result, reason))
		if status != taskcore.StatusInProgress {
			feedback(a, r, t, fmt.Sprintf("%s: %s. %s", id, status, first(result, reason)))
		}
		return nil
	})
	t, _ := s.Get(room, id)
	return t, err
}

func (s *Service) Review(room, id string, attempt int, accept bool, summary string) error {
	return s.change(room, id, func(r Roster, a *taskcore.Snapshot, _ func() (string, error)) error {
		t := child(a, id)
		if t == nil || attempt != t.Attempt || attempt < 1 || strings.TrimSpace(summary) == "" {
			return fmt.Errorf("task, current attempt and review summary are required")
		}
		if t.Review == summary && t.ReviewedBy == r.ManagerID && ((accept && t.Status == taskcore.StatusCompleted) || (!accept && t.Status == taskcore.StatusBlocked)) {
			return nil
		}
		// A Worker may classify failing tests as failed even though it delivered
		// a complete defect report. Manager can explicitly accept that work.
		reportedFailure := t.Status == taskcore.StatusFailed && strings.TrimSpace(t.Result) != ""
		if a.Root.UserPaused || Terminal(a.Root.Status) || a.Root.Status == taskcore.StatusStopping || t.RecoveryRequired || (t.Status != taskcore.StatusReview && !reportedFailure) {
			return fmt.Errorf("only submitted results can be reviewed")
		}
		t.Review, t.ReviewedBy = summary, r.ManagerID
		clearWaiting(t)
		now := time.Now().UTC()
		t.UpdatedAt = now
		if accept {
			t.Status, t.CompletedAt = taskcore.StatusCompleted, &now
			t.Error = ""
		} else {
			t.Status, t.Error = taskcore.StatusBlocked, summary
		}
		appendEvent(a, EventReviewed, t, r.ManagerID, summary)
		all := len(a.Children) > 0
		for _, c := range a.Children {
			all = all && c.Status == taskcore.StatusCompleted
		}
		if all {
			a.Root.Status = taskcore.StatusReview
		}
		return nil
	})
}

func (s *Service) Report(room, id, outcome, summary string) (taskcore.Task, error) {
	err := s.change(room, id, func(r Roster, a *taskcore.Snapshot, _ func() (string, error)) error {
		if a.Root.ID != id || strings.TrimSpace(summary) == "" {
			return fmt.Errorf("parent task and summary are required")
		}
		if a.Root.Report != "" {
			if a.Root.Report != summary || a.Root.GoalOutcome != outcome {
				return fmt.Errorf("parent already has a different final report")
			}
			return nil
		}
		if a.Root.UserPaused {
			return fmt.Errorf("task paused by user; resume or explicitly stop before reporting")
		}
		if a.Root.Status == taskcore.StatusStopping && outcome != "stopped" {
			return fmt.Errorf("stopping parent requires a stopped outcome")
		}
		switch outcome {
		case "succeeded", "issues", "failed", "stopped":
		default:
			return fmt.Errorf("invalid goal outcome")
		}
		for _, c := range a.Children {
			if running(c) || c.RecoveryRequired {
				return fmt.Errorf("stop or verify previous workers before closing the parent")
			}
			if (outcome == "succeeded" || outcome == "issues") && c.ScionPath != "" && !c.ScionClosed {
				return fmt.Errorf("sync all Scion deliveries before closing the plan")
			}
			if (outcome == "succeeded" || outcome == "issues") && c.Status != taskcore.StatusCompleted {
				return fmt.Errorf("all child tasks must be accepted before closing with succeeded/issues; review submitted work and append repair/regression tasks to this parent while work remains")
			}
		}
		if outcome == "succeeded" && len(a.Children) == 0 {
			return fmt.Errorf("a worker plan is required before success")
		}
		now := time.Now().UTC()
		for i := range a.Children {
			c := &a.Children[i]
			if !Terminal(c.Status) {
				c.Status, c.Error = taskcore.StatusCancelled, "parent closed by manager"
				clearWaiting(c)
				appendEvent(a, taskcore.EventTaskCancelled, c, r.ManagerID, c.Error)
			}
		}
		a.Root.Status = taskcore.StatusCompleted
		if outcome == "failed" {
			a.Root.Status = taskcore.StatusFailed
		}
		if outcome == "stopped" {
			a.Root.Status = taskcore.StatusCancelled
		}
		a.Root.CompletedAt, a.Root.UpdatedAt = &now, now
		a.Root.GoalOutcome, a.Root.Report, a.Root.ReportStatus = outcome, summary, "pending"
		appendEvent(a, EventReported, &a.Root, r.ManagerID, summary)
		return nil
	})
	t, _ := s.Get(room, id)
	return t, err
}

func (s *Service) MembersChanged(room string) error {
	for _, root := range s.List(room) {
		if root.ParentID != "" || Terminal(root.Status) {
			continue
		}
		if err := s.change(room, root.ID, func(r Roster, a *taskcore.Snapshot, _ func() (string, error)) error {
			for i := range a.Children {
				t := &a.Children[i]
				if memberRemovalBlocks(t.Status) && !worker(r, t.AssignedTo) {
					t.Status, t.Error = taskcore.StatusBlocked, "assigned worker is no longer a room member"
					clearWaiting(t)
					feedback(a, r, t, t.ID+": "+t.Error)
				}
			}
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}

func memberRemovalBlocks(status string) bool {
	switch status {
	case taskcore.StatusPending, taskcore.StatusAssigned, taskcore.StatusInProgress:
		return true
	default:
		return false
	}
}
func (s *Service) WorkerStopped(room, id, actor string, attempt int) error {
	return s.workerTurnEnded(room, id, actor, attempt, taskcore.StatusCancelled, "", "stopped by user")
}

func (s *Service) WorkerFailed(room, id, actor string, attempt int, result, reason string) error {
	return s.workerTurnEnded(room, id, actor, attempt, taskcore.StatusFailed, result, reason)
}

// WorkerUncertain records the verification requirement with the task outcome.
// The previous checkpoint may be absent or stale after a persistence failure.
func (s *Service) WorkerUncertain(room, id, actor string, attempt int, reason string) error {
	return s.workerTurnEnded(room, id, actor, attempt, taskcore.StatusBlocked, "", reason)
}

// WorkerSucceeded closes a worker turn that produced a final answer without
// calling the task report tool. The result is submitted for Manager review,
// not accepted: a Worker must never self-accept its own work.
func (s *Service) WorkerSucceeded(room, id, actor string, attempt int, result string) error {
	return s.workerTurnEnded(room, id, actor, attempt, taskcore.StatusReview, result, "")
}

// MarkWorkerQuestion records a task-scoped question before the room message is
// delivered. Keeping the claimed attempt active is what lets ResolveMention
// route the Manager's answer back to the same Worker. The boolean reports
// whether this call recorded a new pending question, so a failed delivery
// removes only the question it added and never one that already reached the
// room. A message from a task that is not in a claimed attempt is still allowed
// as ordinary room feedback; it simply does not change task state.
func (s *Service) MarkWorkerQuestion(room, id, actor string, attempt int, messageID string) (bool, error) {
	messageID = strings.TrimSpace(messageID)
	marked := false
	err := s.changeState(room, id, func(_ Roster, a *taskcore.Snapshot, _ func() (string, error)) error {
		t := child(a, id)
		if t == nil || t.AssignedTo != actor || t.Attempt != attempt || attempt < 1 {
			// Task-scoped messages can still be ordinary feedback before a
			// dispatch or after a terminal outcome. Only an active claimed
			// attempt needs the waiting marker.
			return nil
		}
		if t.Status != taskcore.StatusInProgress || t.ClaimedBy != actor || t.RecoveryRequired ||
			a.Root.Status == taskcore.StatusStopping || Terminal(a.Root.Status) {
			return nil
		}
		if messageID == "" {
			if t.WaitingOnManager {
				return nil
			}
		} else {
			for _, pending := range t.WaitingOnMessageIDs {
				if pending == messageID {
					// Retrying an already recorded question must not turn a
					// later delivery error into a rollback of that question.
					return nil
				}
			}
			t.WaitingOnMessageIDs = append(t.WaitingOnMessageIDs, messageID)
		}
		t.WaitingOnManager = true
		t.UpdatedAt = time.Now().UTC()
		marked = true
		return nil
	})
	return marked, err
}

// ClearWorkerQuestion removes one pending question when the message that was
// about to be delivered failed. A failed second question leaves an earlier
// question (and the attempt) waiting, which is what the per-message list is
// for. It is deliberately separate from MarkManagerReply so the API can restore
// the previous state on a send error.
func (s *Service) ClearWorkerQuestion(room, id, actor string, attempt int, messageID string) error {
	messageID = strings.TrimSpace(messageID)
	return s.changeState(room, id, func(_ Roster, a *taskcore.Snapshot, _ func() (string, error)) error {
		t := child(a, id)
		if t == nil || t.AssignedTo != actor || t.Attempt != attempt {
			return nil
		}
		if messageID == "" {
			if !t.WaitingOnManager && len(t.WaitingOnMessageIDs) == 0 {
				return nil
			}
			clearWaiting(t)
			t.UpdatedAt = time.Now().UTC()
			return nil
		}
		if len(t.WaitingOnMessageIDs) == 0 {
			return nil
		}
		kept := t.WaitingOnMessageIDs[:0]
		for _, pending := range t.WaitingOnMessageIDs {
			if pending != messageID {
				kept = append(kept, pending)
			}
		}
		t.WaitingOnMessageIDs = kept
		if len(t.WaitingOnMessageIDs) == 0 {
			t.WaitingOnManager = false
		}
		t.UpdatedAt = time.Now().UTC()
		return nil
	})
}

func clearWaiting(t *taskcore.Task) {
	t.WaitingOnManager = false
	t.WaitingOnMessageIDs = nil
}

func (s *Service) workerTurnEnded(room, id, actor string, attempt int, status, result, reason string) error {
	if id == "" {
		return nil
	}
	return s.change(room, id, func(r Roster, a *taskcore.Snapshot, _ func() (string, error)) error {
		t := child(a, id)
		if t == nil || t.AssignedTo != actor || t.Attempt != attempt || attempt < 1 {
			return fmt.Errorf("stale worker turn outcome")
		}
		if t.RecoveryRequired || Terminal(a.Root.Status) {
			return nil
		}
		// A Worker can submit a result through the task API before its
		// runtime finishes. Hold that submission for verification without
		// discarding its artifacts or reopening an already accepted attempt.
		if !running(*t) {
			if status != taskcore.StatusBlocked || t.Status != taskcore.StatusReview {
				return nil
			}
			t.RecoveryRequired = true
			t.Error, t.UpdatedAt = reason, time.Now().UTC()
			feedback(a, r, t, t.ID+": "+reason+". Verify the tool effects before reviewing this result.")
			return nil
		}
		if status == taskcore.StatusBlocked || (t.CheckpointAttempt == attempt && t.CheckpointPending > 0) {
			// Block automatic Manager reassignment until outstanding effects
			// have been checked through the existing recovery workflow.
			status = taskcore.StatusBlocked
			t.RecoveryRequired = true
			if reason == "" {
				reason = "Worker finished with unconfirmed tool effects"
			}
			reason += ". Verify outstanding tool effects and saved work before task recovery."
		} else if status != taskcore.StatusCancelled && (t.WaitingOnManager || len(t.WaitingOnMessageIDs) > 0) {
			// A delivered question survives a crash unless verification must come first.
			return nil
		}
		if status == taskcore.StatusReview {
			if !worker(r, actor) {
				return fmt.Errorf("worker is no longer a room member")
			}
			if t.Status != taskcore.StatusInProgress || t.ClaimedBy != actor {
				status, reason, result = taskcore.StatusFailed, "worker ended the turn before claiming the task", ""
			} else if strings.TrimSpace(result) == "" || strings.TrimSpace(result) == AutonomousSilence {
				status, reason, result = taskcore.StatusFailed, "worker ended the turn without a result", ""
			}
		}
		if t.Status != taskcore.StatusInProgress || t.ClaimedBy != actor {
			// The claim check also applies to failed turns. Otherwise a failed
			// turn before claim can retain a deliverable and Review can accept
			// an attempt that never claimed the task.
			result = ""
		}
		t.Status, t.Result, t.Error = status, result, reason
		clearWaiting(t)
		t.UpdatedAt = time.Now().UTC()
		appendEvent(a, "task."+status, t, actor, first(result, reason))
		feedback(a, r, t, fmt.Sprintf("%s: %s. %s", id, status, first(result, reason)))
		return nil
	})
}
func first(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// DiagnosticSnapshot restricts aggregate evidence to the requested room.
func (s *Service) DiagnosticSnapshot(room, id string) (taskcore.Snapshot, bool) {
	if _, ok := s.Get(room, id); !ok {
		return taskcore.Snapshot{}, false
	}
	snapshot, ok := s.core.DiagnosticSnapshot(id)
	if !ok || snapshot.Root.RoomID != room {
		return taskcore.Snapshot{}, false
	}
	for _, task := range snapshot.Children {
		if task.RoomID != room {
			return taskcore.Snapshot{}, false
		}
	}
	return snapshot, true
}
