package scheduledtask

import (
	"context"
	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/agenttask"
	"csgclaw/internal/taskcore"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

const schedulerCreatedBy = "scheduler"
const staleAssignedTaskTimeout = 30 * time.Minute

var ErrActiveTask = errors.New("scheduled task already has an active generated task")

type agentTaskRunner interface {
	CreateAgentTask(context.Context, agenttask.CreateInput) (taskcore.Task, error)
	List() []taskcore.Task
}

type taskStore interface {
	Load() (state, error)
	Save(state) error
}

type staleAssignmentRetirer interface {
	FailStaleScheduledAssignment(string, string) (taskcore.Task, error)
}

type scheduledTurnHandler interface {
	BeginScheduledTurn(string, string, string) (bool, error)
	EndScheduledTurn(string, string, string, string, string) error
}

type Service struct {
	checkAgent      func(string) error
	mu              sync.Mutex
	store           taskStore
	agentTask       agentTaskRunner
	now             func() time.Time
	state           state
	inFlight        map[string]struct{}
	pendingOutcomes map[string]PendingOutcome
}

func NewService(store taskStore, agentTask *agenttask.Service, opts ...Option) (*Service, error) {
	if store == nil {
		return nil, fmt.Errorf("scheduled task store is required")
	}
	current, err := store.Load()
	if err != nil {
		return nil, err
	}
	s := &Service{
		store:           store,
		agentTask:       agentTask,
		now:             time.Now,
		state:           current,
		inFlight:        make(map[string]struct{}),
		pendingOutcomes: make(map[string]PendingOutcome),
	}
	for _, opt := range opts {
		opt(s)
	}
	return s, nil
}

type Option func(*Service)

func WithNowFunc(now func() time.Time) Option {
	return func(s *Service) {
		if now != nil {
			s.now = now
		}
	}
}

func WithAgentTaskRunner(runner agentTaskRunner) Option {
	return func(s *Service) {
		s.agentTask = runner
	}
}

func (s *Service) List() []Task {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := append([]Task(nil), s.state.Tasks...)
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].NextRunAt.Equal(out[j].NextRunAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].NextRunAt.Before(out[j].NextRunAt)
	})
	return out
}

func (s *Service) Runs(taskID string) []Run {
	taskID = strings.TrimSpace(taskID)
	if s == nil || taskID == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Run, 0)
	for _, run := range s.state.Runs {
		if run.ScheduledTaskID == taskID {
			if run.PendingOutcome != nil {
				pending := *run.PendingOutcome
				run.PendingOutcome = &pending
			}
			out = append(out, run)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].TriggeredAt.After(out[j].TriggeredAt)
	})
	return out
}

func (s *Service) Create(input CreateInput) (Task, error) {
	if s == nil {
		return Task{}, fmt.Errorf("scheduled task service is required")
	}
	if s.checkAgent != nil {
		if err := s.checkAgent(input.AgentID); err != nil {
			return Task{}, err
		}
	}
	title := strings.TrimSpace(input.Title)
	agentID := agent.CanonicalID(input.AgentID)
	prompt := strings.TrimSpace(input.Prompt)
	if !validRecurrence(input.Recurrence) {
		return Task{}, fmt.Errorf("invalid recurrence")
	}
	recurrence := normalizeRecurrence(input.Recurrence)
	if title == "" {
		return Task{}, fmt.Errorf("title is required")
	}
	if agentID == "" {
		return Task{}, fmt.Errorf("agent_id is required")
	}
	if prompt == "" {
		return Task{}, fmt.Errorf("prompt is required")
	}
	if input.FirstRunAt.IsZero() {
		return Task{}, fmt.Errorf("first_run_at is required")
	}
	now := s.now()
	item := Task{
		Title:          title,
		AgentID:        agentID,
		Prompt:         prompt,
		Recurrence:     recurrence,
		ScheduleDetail: cloneScheduleDetail(input.ScheduleDetail),
		StartsAt:       cloneTime(input.StartsAt),
		Enabled:        input.Enabled,
		NextRunAt:      input.FirstRunAt,
		ExpiresAt:      cloneTime(input.ExpiresAt),
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	if err := validateSchedule(&item); err != nil {
		return Task{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	next := cloneServiceState(s.state)
	item.ID = fmt.Sprintf("scheduled-task-%d", next.NextTaskID)
	next.NextTaskID++
	next.Tasks = append(next.Tasks, item)
	if err := s.store.Save(next); err != nil {
		return Task{}, err
	}
	s.state = next
	return item, nil
}

func (s *Service) Update(input UpdateInput) (Task, error) {
	if s == nil {
		return Task{}, fmt.Errorf("scheduled task service is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := s.indexLocked(input.ID)
	if idx < 0 {
		return Task{}, fmt.Errorf("scheduled task not found")
	}
	item := s.state.Tasks[idx]
	if input.Title != nil {
		item.Title = strings.TrimSpace(*input.Title)
	}
	if input.AgentID != nil {
		item.AgentID = agent.CanonicalID(*input.AgentID)
	}
	if input.Prompt != nil {
		item.Prompt = strings.TrimSpace(*input.Prompt)
	}
	if input.Recurrence != nil {
		if !validRecurrence(*input.Recurrence) {
			return Task{}, fmt.Errorf("invalid recurrence")
		}
		recurrence := normalizeRecurrence(*input.Recurrence)
		if item.Recurrence != recurrence {
			item.ScheduleDetail = nil
		}
		item.Recurrence = recurrence
	}
	if input.NextRunAt != nil {
		item.NextRunAt = *input.NextRunAt
	}
	if input.ScheduleDetail != nil {
		item.ScheduleDetail = cloneScheduleDetail(input.ScheduleDetail)
	} else if item.Recurrence == RecurrenceInterval && item.ScheduleDetail != nil {
		// Legacy interval schedules could be saved with an invalid time zone.
		if _, err := scheduleLocation(item.ScheduleDetail); err != nil {
			item.ScheduleDetail = cloneScheduleDetail(item.ScheduleDetail)
			item.ScheduleDetail.TimeZone = ""
		}
	}
	if input.StartsAt != nil {
		item.StartsAt = cloneTime(*input.StartsAt)
	}
	if input.ExpiresAt != nil {
		item.ExpiresAt = cloneTime(*input.ExpiresAt)
	}
	if input.Enabled != nil {
		item.Enabled = *input.Enabled
	}
	if item.Title == "" {
		return Task{}, fmt.Errorf("title is required")
	}
	if item.AgentID == "" {
		return Task{}, fmt.Errorf("agent_id is required")
	}
	if item.Prompt == "" {
		return Task{}, fmt.Errorf("prompt is required")
	}
	if item.Enabled && s.checkAgent != nil {
		if err := s.checkAgent(item.AgentID); err != nil {
			return Task{}, err
		}
	}
	if item.Enabled && item.NextRunAt.IsZero() {
		return Task{}, fmt.Errorf("next_run_at is required")
	}
	if err := validateSchedule(&item); err != nil {
		return Task{}, err
	}
	item.UpdatedAt = s.now()
	next := cloneServiceState(s.state)
	next.Tasks[idx] = item
	if err := s.store.Save(next); err != nil {
		return Task{}, err
	}
	s.state = next
	return item, nil
}

func (s *Service) Delete(id string) error {
	if s == nil {
		return fmt.Errorf("scheduled task service is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := s.indexLocked(id)
	if idx < 0 {
		return fmt.Errorf("scheduled task not found")
	}
	next := cloneServiceState(s.state)
	next.Tasks = append(next.Tasks[:idx], next.Tasks[idx+1:]...)
	if err := s.store.Save(next); err != nil {
		return err
	}
	s.state = next
	return nil
}

func (s *Service) RunNow(ctx context.Context, id string) (Run, error) {
	if s == nil {
		return Run{}, fmt.Errorf("scheduled task service is required")
	}
	s.mu.Lock()
	idx := s.indexLocked(id)
	if idx < 0 {
		s.mu.Unlock()
		return Run{}, fmt.Errorf("scheduled task not found")
	}
	item := s.state.Tasks[idx]
	advanceSchedule := item.Enabled && !item.NextRunAt.IsZero() && !item.NextRunAt.After(s.now()) && !expired(item, s.now())
	s.mu.Unlock()
	return s.trigger(ctx, item, advanceSchedule, false)
}

func (s *Service) TriggerDue(ctx context.Context) []Run {
	now := s.now()
	s.retryScheduledOutcomes()
	s.reconcileRuns(now)
	s.mu.Lock()
	due := make([]Task, 0)
	for _, item := range s.state.Tasks {
		if dueAt(item, now) && !s.hasActiveRunLocked(item.ID) && !s.inFlightLocked(item.ID) {
			due = append(due, item)
		}
	}
	s.mu.Unlock()
	runs := make([]Run, 0, len(due))
	for _, item := range due {
		run, err := s.trigger(ctx, item, true, true)
		if err == nil {
			runs = append(runs, run)
		}
	}
	return runs
}

// reconcileRuns repairs persisted scheduler runs whose generated task has
// already failed, and retires old assigned tasks that never started. This is
// intentionally limited to assigned tasks: an in-progress task may still be
// doing useful work and must continue to block another occurrence.
func (s *Service) reconcileRuns(now time.Time) {
	if s == nil || s.agentTask == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	tasks := make(map[string]taskcore.Task)
	for _, task := range s.agentTask.List() {
		tasks[task.ID] = task
	}
	next := cloneServiceState(s.state)
	changed := false
	latestRunBySchedule := make(map[string]int)
	for idx, run := range next.Runs {
		if previous, ok := latestRunBySchedule[run.ScheduledTaskID]; !ok || next.Runs[previous].TriggeredAt.Before(run.TriggeredAt) {
			latestRunBySchedule[run.ScheduledTaskID] = idx
		}
	}
	for runIdx, run := range next.Runs {
		scheduledID := run.ScheduledTaskID
		if (run.Status != StatusTriggered && run.Status != StatusFailed) || strings.TrimSpace(run.TaskID) == "" {
			continue
		}
		generated, ok := tasks[run.TaskID]
		if !ok {
			continue
		}
		if generated.Status == taskcore.StatusAssigned && now.Sub(run.TriggeredAt) >= staleAssignedTaskTimeout {
			if retirer, ok := s.agentTask.(staleAssignmentRetirer); ok {
				updated, err := retirer.FailStaleScheduledAssignment(generated.ID, "scheduled task timed out before execution started")
				if err == nil {
					generated = updated
					tasks[generated.ID] = generated
				} else {
					slog.Warn("failed to retire stale scheduled assignment", "task_id", generated.ID, "run_id", run.ID, "error", err)
				}
			}
		}
		if generated.Status != taskcore.StatusFailed {
			continue
		}
		if run.Status == StatusFailed {
			continue
		}
		run.Status = StatusFailed
		run.Error = strings.TrimSpace(generated.Error)
		if run.Error == "" {
			run.Error = "scheduled task execution failed"
		}
		next.Runs[runIdx] = run
		if taskIdx := indexTask(next.Tasks, scheduledID); taskIdx >= 0 && latestRunBySchedule[scheduledID] == runIdx {
			item := next.Tasks[taskIdx]
			triggeredAt := run.TriggeredAt
			item.LastRunAt = &triggeredAt
			item.UpdatedAt = now
			// The scheduler advances next_run_at when it successfully creates a
			// generated task. Only advance here when the failed run still owns the
			// scheduled occurrence; RunNow and legacy runs may already have advanced
			// it, in which case TriggerDue should dispatch that next occurrence.
			if item.Enabled && !item.NextRunAt.IsZero() && !item.NextRunAt.After(run.TriggeredAt) {
				scheduledNext, keepEnabled := nextRunAt(item, now)
				item.NextRunAt = scheduledNext
				item.Enabled = keepEnabled && !expired(item, scheduledNext)
			}
			next.Tasks[taskIdx] = item
		}
		changed = true
	}
	if changed {
		if err := s.store.Save(next); err == nil {
			s.state = next
		} else {
			slog.Warn("failed to save reconciled scheduled runs", "error", err)
		}
	}
}

func dueAt(item Task, now time.Time) bool {
	return item.Enabled && !item.NextRunAt.IsZero() && !item.NextRunAt.After(now) &&
		started(item, now) && !expired(item, now)
}

func (s *Service) Start(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	s.TriggerDue(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.TriggerDue(ctx)
		}
	}
}

func (s *Service) trigger(ctx context.Context, item Task, advanceSchedule bool, automatic bool) (Run, error) {
	if s.checkAgent != nil {
		if err := s.checkAgent(item.AgentID); err != nil {
			return Run{}, err
		}
	}

	s.mu.Lock()
	now := s.now()
	if s.inFlightLocked(item.ID) || s.hasActiveRunLocked(item.ID) {
		s.mu.Unlock()
		return Run{}, ErrActiveTask
	}
	if automatic {
		idx := s.indexLocked(item.ID)
		if idx < 0 {
			s.mu.Unlock()
			return Run{}, fmt.Errorf("scheduled task no longer exists")
		}
		current := s.state.Tasks[idx]
		if !dueAt(current, now) || !current.NextRunAt.Equal(item.NextRunAt) || current.AgentID != item.AgentID {
			s.mu.Unlock()
			return Run{}, fmt.Errorf("scheduled occurrence changed before dispatch")
		}
		// Reserve the occurrence using the latest task content.
		item = current
	}
	run := Run{
		ID:              fmt.Sprintf("scheduled-run-%d", s.state.NextRunID),
		ScheduledTaskID: item.ID,
		TriggeredAt:     now,
		Status:          StatusTriggered,
		TaskID:          taskIDForRunID(fmt.Sprintf("scheduled-run-%d", s.state.NextRunID)),
	}
	next := cloneServiceState(s.state)
	next.NextRunID++
	next.Runs = append(next.Runs, run)
	if err := s.store.Save(next); err != nil {
		s.mu.Unlock()
		return Run{}, err
	}
	s.state = next
	s.inFlight[item.ID] = struct{}{}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.inFlight, item.ID)
		s.mu.Unlock()
	}()

	if s.agentTask == nil {
		run.Status = StatusFailed
		run.Error = "agent task service is not configured"
	} else {
		task, err := s.agentTask.CreateAgentTask(ctx, agenttask.CreateInput{
			ID:             run.TaskID,
			AgentID:        item.AgentID,
			Title:          item.Title,
			Body:           item.Prompt,
			CreatedBy:      schedulerCreatedBy,
			NewTaskSession: true,
		})
		if err != nil {
			run.Status = StatusFailed
			run.Error = err.Error()
		} else {
			run.TaskID = task.ID
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if automatic && run.Status == StatusFailed && s.hasActiveRunLocked(item.ID) {
		return Run{}, ErrActiveTask
	}
	next = cloneServiceState(s.state)
	if idx := indexTask(next.Tasks, item.ID); idx >= 0 {
		updated := next.Tasks[idx]
		updated.LastRunAt = &now
		updated.UpdatedAt = now
		if advanceSchedule && updated.Enabled && updated.NextRunAt.Equal(item.NextRunAt) && !updated.NextRunAt.After(now) {
			scheduledNext, ok := nextRunAt(updated, now)
			updated.NextRunAt = scheduledNext
			updated.Enabled = ok && !expired(updated, scheduledNext)
		}
		next.Tasks[idx] = updated
	}
	for idx := len(next.Runs) - 1; idx >= 0; idx-- {
		if next.Runs[idx].ID == run.ID {
			// The assignment can finish before CreateAgentTask returns. Preserve
			// an outcome journal written by its execution callback meanwhile.
			run.PendingOutcome = next.Runs[idx].PendingOutcome
			if run.Status == StatusTriggered && next.Runs[idx].Status == StatusFailed {
				run.Status, run.Error = next.Runs[idx].Status, next.Runs[idx].Error
			}
			next.Runs[idx] = run
			break
		}
	}
	err := s.store.Save(next)
	if err == nil {
		s.state = next
	}
	return run, err
}

func (s *Service) inFlightLocked(id string) bool {
	if s == nil || s.inFlight == nil {
		return false
	}
	_, ok := s.inFlight[strings.TrimSpace(id)]
	return ok
}

func (s *Service) hasActiveRunLocked(id string) bool {
	if s == nil || s.agentTask == nil {
		return false
	}
	taskIDs := make(map[string]struct{})
	for _, run := range s.state.Runs {
		if run.ScheduledTaskID == id && strings.TrimSpace(run.TaskID) != "" {
			taskIDs[strings.TrimSpace(run.TaskID)] = struct{}{}
		}
	}
	for _, task := range s.agentTask.List() {
		if _, ok := taskIDs[task.ID]; ok && (!isTerminalTaskStatus(task.Status) || task.ScheduledTurnState == "running" || task.ScheduledTurnState == "waiting") {
			return true
		}
	}
	return false
}

func isTerminalTaskStatus(status string) bool {
	switch strings.TrimSpace(status) {
	case taskcore.StatusCompleted, taskcore.StatusFailed, taskcore.StatusCancelled:
		return true
	default:
		return false
	}
}

func (s *Service) indexLocked(id string) int {
	return indexTask(s.state.Tasks, id)
}

func indexTask(tasks []Task, id string) int {
	id = strings.TrimSpace(id)
	for i, item := range tasks {
		if item.ID == id {
			return i
		}
	}
	return -1
}

func normalizeRecurrence(value string) string {
	switch strings.TrimSpace(value) {
	case RecurrenceInterval, RecurrenceDaily, RecurrenceWeekly, RecurrenceBiweekly, RecurrenceMonthly, RecurrenceYearly:
		return strings.TrimSpace(value)
	default:
		return RecurrenceOnce
	}
}

func nextRunAt(item Task, from time.Time) (time.Time, bool) {
	if item.ScheduleDetail != nil {
		return nextStructuredRun(item, from)
	}
	switch normalizeRecurrence(item.Recurrence) {
	case RecurrenceDaily:
		return advanceUntilAfter(item.NextRunAt, from, func(t time.Time) time.Time { return t.AddDate(0, 0, 1) }), true
	case RecurrenceWeekly:
		return advanceUntilAfter(item.NextRunAt, from, func(t time.Time) time.Time { return t.AddDate(0, 0, 7) }), true
	case RecurrenceMonthly:
		return advanceUntilAfter(item.NextRunAt, from, func(t time.Time) time.Time { return t.AddDate(0, 1, 0) }), true
	default:
		return time.Time{}, false
	}
}

func advanceUntilAfter(next, from time.Time, advance func(time.Time) time.Time) time.Time {
	if next.IsZero() {
		next = from
	}
	for !next.After(from) {
		next = advance(next)
	}
	return next
}

func expired(item Task, at time.Time) bool {
	return item.ExpiresAt != nil && at.After(*item.ExpiresAt)
}

func cloneTime(value *time.Time) *time.Time {
	if value == nil {
		return nil
	}
	next := *value
	return &next
}

func cloneServiceState(input state) state {
	out := input
	out.Tasks = append([]Task(nil), input.Tasks...)
	out.Runs = append([]Run(nil), input.Runs...)
	for i := range out.Runs {
		if out.Runs[i].PendingOutcome != nil {
			pending := *out.Runs[i].PendingOutcome
			out.Runs[i].PendingOutcome = &pending
		}
	}
	return out
}

func taskIDForRunID(runID string) string {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return ""
	}
	return "task-" + runID
}

// SetAgentCheck is configured before the scheduler starts.
func (s *Service) SetAgentCheck(check func(string) error) { s.checkAgent = check }
func (s *Service) DisableAgent(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := cloneServiceState(s.state)
	for i := range next.Tasks {
		if next.Tasks[i].AgentID == id {
			next.Tasks[i].Enabled = false
			next.Tasks[i].UpdatedAt = s.now()
		}
	}
	if err := s.store.Save(next); err != nil {
		return err
	}
	s.state = next
	return nil
}

// SupportedRecurrences returns the plan types offered to scheduling clients.
func SupportedRecurrences() []string {
	return []string{
		RecurrenceInterval, RecurrenceOnce, RecurrenceDaily, RecurrenceWeekly,
		RecurrenceBiweekly, RecurrenceMonthly, RecurrenceYearly,
	}
}

func validRecurrence(value string) bool {
	value = strings.TrimSpace(value)
	return value == "" || slices.Contains(SupportedRecurrences(), value)
}
