package scheduledtask

import (
	"time"

	"csgclaw/internal/apitypes"
)

type ScheduleDetail = apitypes.ScheduledTaskScheduleDetail

const (
	RecurrenceInterval = "interval"
	RecurrenceBiweekly = "biweekly"
	RecurrenceYearly   = "yearly"
	RecurrenceOnce     = "once"
	RecurrenceDaily    = "daily"
	RecurrenceWeekly   = "weekly"
	RecurrenceMonthly  = "monthly"

	StatusTriggered = "triggered"
	StatusFailed    = "failed"
)

type Task struct {
	ID             string          `json:"id"`
	Title          string          `json:"title"`
	AgentID        string          `json:"agent_id"`
	Prompt         string          `json:"prompt"`
	Recurrence     string          `json:"recurrence"`
	ScheduleDetail *ScheduleDetail `json:"schedule_detail,omitempty"`
	StartsAt       *time.Time      `json:"starts_at,omitempty"`
	Enabled        bool            `json:"enabled"`
	NextRunAt      time.Time       `json:"next_run_at"`
	LastRunAt      *time.Time      `json:"last_run_at,omitempty"`
	ExpiresAt      *time.Time      `json:"expires_at,omitempty"`
	CreatedAt      time.Time       `json:"created_at"`
	UpdatedAt      time.Time       `json:"updated_at"`
}

type Run struct {
	PendingOutcome  *PendingOutcome `json:"pending_outcome,omitempty"`
	ID              string          `json:"id"`
	ScheduledTaskID string          `json:"scheduled_task_id"`
	TriggeredAt     time.Time       `json:"triggered_at"`
	Status          string          `json:"status"`
	TaskID          string          `json:"task_id,omitempty"`
	Error           string          `json:"error,omitempty"`
}

type PendingOutcome struct {
	RoomID  string `json:"room_id"`
	AgentID string `json:"agent_id"`
	Outcome string `json:"outcome"`
	Summary string `json:"summary,omitempty"`
}

type CreateInput struct {
	Title          string
	AgentID        string
	Prompt         string
	Recurrence     string
	ScheduleDetail *ScheduleDetail
	StartsAt       *time.Time
	FirstRunAt     time.Time
	ExpiresAt      *time.Time
	Enabled        bool
}

type UpdateInput struct {
	ID             string
	Title          *string
	AgentID        *string
	Prompt         *string
	Recurrence     *string
	ScheduleDetail *ScheduleDetail
	StartsAt       **time.Time
	NextRunAt      *time.Time
	ExpiresAt      **time.Time
	Enabled        *bool
}

type state struct {
	NextTaskID int    `json:"next_task_id"`
	NextRunID  int    `json:"next_run_id"`
	Tasks      []Task `json:"tasks"`
	Runs       []Run  `json:"runs"`
}
