package apitypes

import (
	"csgclaw/internal/modelcap"
	"time"
)

const (
	ParticipantWorkKindAgentTurn = "agent_turn"

	ParticipantWorkStateWorking = "working"
	ParticipantWorkStateIdle    = "idle"

	ParticipantWorkReasonStarted       = "started"
	ParticipantWorkReasonRenewed       = "renewed"
	ParticipantWorkReasonStatusUpdated = "status_updated"
	ParticipantWorkReasonStopRequested = "stop_requested"
	ParticipantWorkReasonStopFailed    = "stop_failed"
	ParticipantWorkReasonStopTimedOut  = "stop_timed_out"
	ParticipantWorkReasonReleased      = "released"
	ParticipantWorkReasonStopped       = "stopped"
	ParticipantWorkReasonExpired       = "expired"

	ParticipantWorkStopStateRequested = "stop_requested"
	ParticipantWorkStopStateFailed    = "stop_failed"
	ParticipantWorkStopStateTimedOut  = "stop_timed_out"
	ParticipantWorkStopStateStopped   = "stopped"

	ParticipantWorkOutcomeReleased     = "released"
	ParticipantWorkOutcomeStopped      = "stopped"
	ParticipantWorkOutcomeStopTimedOut = "stop_timed_out"

	ParticipantWorkCapabilityThinkingStatusV1 = "thinking_status_v1"
	ParticipantWorkCapabilityTurnStopV1       = "turn_stop_v1"
	ParticipantWorkCapabilityStageV1          = "work_stage_v1"
	// ParticipantWorkCapabilitySteerV1 marks a lease whose turn runs on a
	// runtime that reads mid-turn guidance from the turn context. Without it
	// the runtime would never see the guidance, so the API refuses it and the
	// composer does not offer the action.
	ParticipantWorkCapabilitySteerV1 = "turn_steer_v1"

	ParticipantWorkPhaseWorking  = "working"
	ParticipantWorkPhaseThinking = "thinking"

	ParticipantWorkStagePreparingReply  = "preparing_reply"
	ParticipantWorkStageThinking        = "thinking"
	ParticipantWorkStageRunningTool     = "running_tool"
	ParticipantWorkStageGeneratingReply = "generating_reply"

	ParticipantThinkingFormatPlainText = "plain_text"
)

type ParticipantWorkLeaseRequest struct {
	RoomID       string   `json:"room_id"`
	ThreadRootID string   `json:"thread_root_id,omitempty"`
	RequestID    string   `json:"request_id"`
	TaskID       string   `json:"task_id,omitempty"`
	TaskAttempt  int      `json:"task_attempt,omitempty"`
	Kind         string   `json:"kind"`
	Capabilities []string `json:"capabilities,omitempty"`
	TTLSeconds   *int     `json:"ttl_seconds,omitempty"`
	// Renew separates the two lifecycles explicitly:
	//   true  -> renewal only; a missing/expired lease returns 404/410
	//   false -> explicit creation of a fresh lease ID (idempotent retry)
	//   nil   -> legacy PUT without the field: renewal/restore only, never create
	Renew *bool `json:"renew,omitempty"`
}

type ParticipantThinkingStatus struct {
	Format    string `json:"format"`
	Text      string `json:"text"`
	Truncated bool   `json:"truncated"`
}

type ParticipantWorkStatus struct {
	OutputTokensPerSecond float64                    `json:"output_tokens_per_second,omitempty"`
	OutputRateSampledAt   int64                      `json:"output_rate_sampled_at,omitempty"`
	ContextUsageEpoch     uint64                     `json:"context_usage_epoch,omitempty"`
	ContextUsage          *modelcap.ContextUsage     `json:"context_usage,omitempty"`
	Sequence              uint64                     `json:"sequence"`
	Phase                 string                     `json:"phase"`
	Stage                 string                     `json:"stage,omitempty"`
	Thinking              *ParticipantThinkingStatus `json:"thinking,omitempty"`
}

type ParticipantWorkStatusPatchRequest struct {
	OutputTokensPerSecond float64                    `json:"output_tokens_per_second,omitempty"`
	OutputRateSampledAt   int64                      `json:"output_rate_sampled_at,omitempty"`
	ContextUsage          *modelcap.ContextUsage     `json:"context_usage,omitempty"`
	Capabilities          []string                   `json:"capabilities"`
	Sequence              uint64                     `json:"sequence"`
	Phase                 string                     `json:"phase"`
	Stage                 string                     `json:"stage,omitempty"`
	Thinking              *ParticipantThinkingStatus `json:"thinking,omitempty"`
}

type ParticipantWorkUpdate struct {
	ServerTimeMS    int64                  `json:"server_time_ms,omitempty"`
	RegistryEpoch   string                 `json:"registry_epoch"`
	LeaseID         string                 `json:"lease_id"`
	ParticipantID   string                 `json:"participant_id"`
	UserID          string                 `json:"user_id"`
	RoomID          string                 `json:"room_id"`
	ThreadRootID    string                 `json:"thread_root_id,omitempty"`
	RequestID       string                 `json:"request_id"`
	TaskID          string                 `json:"task_id,omitempty"`
	TaskAttempt     int                    `json:"task_attempt,omitempty"`
	Kind            string                 `json:"kind"`
	State           string                 `json:"state"`
	Reason          string                 `json:"reason"`
	Revision        uint64                 `json:"revision"`
	ExpiresAt       time.Time              `json:"expires_at"`
	Capabilities    []string               `json:"capabilities,omitempty"`
	Status          *ParticipantWorkStatus `json:"status,omitempty"`
	StopRequestedAt *time.Time             `json:"stop_requested_at,omitempty"`
	StopState       string                 `json:"stop_state,omitempty"`
	StopError       string                 `json:"stop_error,omitempty"`
}

type ParticipantWorkClosedResponse struct {
	Error         string `json:"error"`
	RegistryEpoch string `json:"registry_epoch"`
}

type ParticipantWorkStopRequest struct {
	RoomID    string `json:"room_id"`
	LeaseID   string `json:"lease_id"`
	RequestID string `json:"request_id"`
}

type ParticipantWorkStopResponse struct {
	Accepted      bool      `json:"accepted"`
	RegistryEpoch string    `json:"registry_epoch"`
	ParticipantID string    `json:"participant_id"`
	UserID        string    `json:"-"`
	RoomID        string    `json:"room_id"`
	ThreadRootID  string    `json:"-"`
	LeaseID       string    `json:"lease_id"`
	RequestID     string    `json:"request_id"`
	TaskID        string    `json:"task_id,omitempty"`
	TaskAttempt   int       `json:"task_attempt,omitempty"`
	State         string    `json:"state"`
	RequestedAt   time.Time `json:"requested_at"`
}

type ParticipantWorkReleaseRequest struct {
	Outcome string `json:"outcome,omitempty"`
}
