package taskcore

import "time"

const (
	AssignmentTypeRoom  = "room"
	AssignmentTypeTeam  = "team"
	AssignmentTypeAgent = "agent"
	RoomModeAutonomous  = "autonomous"

	StatusPending    = "pending"
	StatusAssigned   = "assigned"
	StatusInProgress = "in_progress"
	StatusBlocked    = "blocked"
	StatusCompleted  = "completed"
	StatusFailed     = "failed"
	StatusCancelled  = "cancelled"
	StatusQueued     = "queued"
	StatusReview     = "pending_review"
	StatusStopping   = "stopping"

	ApprovalStatusPending   = "pending"
	ApprovalStatusApproved  = "approved"
	ApprovalStatusRejected  = "rejected"
	ApprovalStatusCancelled = "cancelled"

	EventTaskCreated       = "task.created"
	EventTaskExecutionRoom = "task.execution_room"
	EventTaskAssigned      = "task.assigned"
	EventTaskClaimed       = "task.claimed"
	EventTaskBlocked       = "task.blocked"
	EventTaskCompleted     = "task.completed"
	EventTaskFailed        = "task.failed"
	EventTaskCancelled     = "task.cancelled"
	EventApprovalRequested = "approval.requested"
	EventApprovalResolved  = "approval.resolved"
	EventPresenceUpdated   = "presence.updated"
)

type Task struct {
	// ScheduledTurnState records scheduler assignment admission across restarts.
	ScheduledTurnState       string   `json:"scheduled_turn_state,omitempty"`
	ScheduledContinuationIDs []string `json:"scheduled_continuation_ids,omitempty"`
	ScionBranch              string   `json:"scion_branch,omitempty"`
	ScionBase                string   `json:"scion_base,omitempty"`
	ScionReview              int      `json:"scion_review,omitempty"`
	ScionReviewTarget        string   `json:"scion_review_target,omitempty"`
	ScionIssue               int      `json:"scion_issue,omitempty"`
	ScionPath                string   `json:"scion_path,omitempty"`
	ScionCommit              string   `json:"scion_commit,omitempty"`
	ScionClosed              bool     `json:"scion_closed,omitempty"`
	ScionApproved            bool     `json:"scion_approved,omitempty"`
	// Cumulative Worker usage survives redispatch. Checkpoints are unverified
	// work, separate from a submitted Result or an accepted deliverable.
	WorkerTools         int64  `json:"worker_tools,omitempty"`
	WorkerTokens        int64  `json:"worker_tokens,omitempty"`
	CheckpointCompleted int64  `json:"checkpoint_completed,omitempty"`
	CheckpointPending   int64  `json:"checkpoint_pending,omitempty"`
	CheckpointTurn      string `json:"checkpoint_turn,omitempty"`
	CheckpointAttempt   int    `json:"checkpoint_attempt,omitempty"`
	CheckpointNote      string `json:"checkpoint_note,omitempty"`
	CheckpointStep      string `json:"checkpoint_step,omitempty"`
	// ParentID is a recursive relation, not a task type. Room orchestration
	// currently exposes only one level of worker tasks below a manager task.
	WaitingOnTaskID string `json:"waiting_on_task_id,omitempty"`
	// WaitingOnManager keeps a claimed worker attempt alive when the worker
	// ends its turn after asking the Manager a task-scoped question. The
	// Manager's reply must route back to the same attempt, not a closed task.
	WaitingOnManager bool `json:"waiting_on_manager,omitempty"`
	// WaitingOnMessageIDs records which questions are still unanswered.
	// Delivery is per message, so a failed second question must not clear the
	// wait for a first question that already reached the room.
	WaitingOnMessageIDs []string   `json:"waiting_on_message_ids,omitempty"`
	RecoveryRequired    bool       `json:"recovery_required,omitempty"`
	UserPaused          bool       `json:"user_paused,omitempty"`
	LastUserPauseAt     time.Time  `json:"last_user_pause_at,omitzero"`
	Attempt             int        `json:"attempt,omitempty"`
	Review              string     `json:"review,omitempty"`
	ReviewedBy          string     `json:"reviewed_by,omitempty"`
	GoalOutcome         string     `json:"goal_outcome,omitempty"`
	Report              string     `json:"report,omitempty"`
	ReportStatus        string     `json:"report_status,omitempty"`
	SourceMessageID     string     `json:"source_message_id,omitempty"`
	ID                  string     `json:"id"`
	ParentID            string     `json:"parent_id,omitempty"`
	AssignmentType      string     `json:"assignment_type"`
	AssignmentID        string     `json:"assignment_id"`
	Title               string     `json:"title"`
	Body                string     `json:"body,omitempty"`
	Status              string     `json:"status"`
	CreatedBy           string     `json:"created_by"`
	AssignedTo          string     `json:"assigned_to,omitempty"`
	ClaimedBy           string     `json:"claimed_by,omitempty"`
	ExecutionChannel    string     `json:"execution_channel,omitempty"`
	RoomID              string     `json:"room_id,omitempty"`
	RoomMode            string     `json:"room_mode,omitempty"`
	ThreadRootID        string     `json:"thread_root_id,omitempty"`
	DependsOn           []string   `json:"depends_on,omitempty"`
	Priority            int        `json:"priority,omitempty"`
	PlanSummary         string     `json:"plan_summary,omitempty"`
	DispatchedAt        *time.Time `json:"dispatched_at,omitempty"`
	DeadlineAt          *time.Time `json:"deadline_at,omitempty"`
	TimeoutAt           *time.Time `json:"timeout_at,omitempty"`
	Result              string     `json:"result,omitempty"`
	Error               string     `json:"error,omitempty"`
	CreatedAt           time.Time  `json:"created_at"`
	UpdatedAt           time.Time  `json:"updated_at"`
	CompletedAt         *time.Time `json:"completed_at,omitempty"`
}

type TaskEvent struct {
	RequestID      string    `json:"request_id,omitempty"`
	RequestHash    string    `json:"request_hash,omitempty"`
	Attempt        int       `json:"attempt,omitempty"`
	Seq            int64     `json:"seq,omitempty"`
	AssignmentType string    `json:"assignment_type"`
	AssignmentID   string    `json:"assignment_id"`
	Channel        string    `json:"channel,omitempty"`
	RoomID         string    `json:"room_id,omitempty"`
	ThreadRootID   string    `json:"thread_root_id,omitempty"`
	Type           string    `json:"type"`
	ActorID        string    `json:"actor_id,omitempty"`
	TaskID         string    `json:"task_id,omitempty"`
	TargetID       string    `json:"target_id,omitempty"`
	Summary        string    `json:"summary,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
}

type TaskApproval struct {
	ID             string     `json:"id"`
	AssignmentType string     `json:"assignment_type"`
	AssignmentID   string     `json:"assignment_id"`
	RoomID         string     `json:"room_id,omitempty"`
	TaskID         string     `json:"task_id,omitempty"`
	RequestedBy    string     `json:"requested_by"`
	ApproverID     string     `json:"approver_id,omitempty"`
	Kind           string     `json:"kind"`
	Summary        string     `json:"summary"`
	Payload        string     `json:"payload,omitempty"`
	Status         string     `json:"status"`
	Resolution     string     `json:"resolution,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
	ResolvedAt     *time.Time `json:"resolved_at,omitempty"`
}

type TaskPresence struct {
	AssignmentType  string    `json:"assignment_type"`
	AssignmentID    string    `json:"assignment_id"`
	ParticipantID   string    `json:"participant_id"`
	UserID          string    `json:"user_id,omitempty"`
	AgentID         string    `json:"agent_id,omitempty"`
	Role            string    `json:"role,omitempty"`
	State           string    `json:"state"`
	CurrentTaskID   string    `json:"current_task_id,omitempty"`
	Summary         string    `json:"summary,omitempty"`
	LastHeartbeatAt time.Time `json:"last_heartbeat_at,omitempty"`
	UpdatedAt       time.Time `json:"updated_at"`
}

type Snapshot struct {
	Root      Task
	Children  []Task
	Approvals []TaskApproval
	Presence  []TaskPresence
	Events    []TaskEvent
}

type GlobalTaskView struct {
	Task Task `json:"task"`
}
