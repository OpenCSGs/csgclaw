package activity

import (
	"csgclaw/internal/diagnostics"
	"csgclaw/internal/modelusage"
)

// TurnProgress is the Web presentation snapshot of one Engine turn.
// It contains display data only; it never controls execution or permissions.
type TurnProgress struct {
	// Private execution output belongs in the activity inspector.
	PrivateOutput bool                            `json:"private_output,omitempty"`
	Usage         *modelusage.Usage               `json:"usage,omitempty"`
	ID            string                          `json:"id"`
	Revision      uint64                          `json:"revision"`
	Status        string                          `json:"status"`
	StartedAt     string                          `json:"started_at"`
	UpdatedAt     string                          `json:"updated_at"`
	EndedAt       string                          `json:"ended_at,omitempty"`
	Items         []ProgressItem                  `json:"items"`
	Error         string                          `json:"error,omitempty"`
	RuntimeExit   *diagnostics.ProcessExit        `json:"runtime_exit,omitempty"`
	ModelRequest  *diagnostics.ModelRequestStatus `json:"model_request,omitempty"`
	ModelRetries  []ModelRetry                    `json:"model_retries,omitempty"`
	// Capabilities lets the browser gate persisted-progress controls (such as
	// stop) without probing the server and getting a late 409.
	Capabilities []string `json:"capabilities,omitempty"`
	// ErrorCode is passed to the presentation store; its public form lives in message metadata.
	ErrorCode string `json:"-"`
	ExitCode  *int   `json:"-"`
	Limit     int64  `json:"-"`
}

// ModelRetry records a scheduled retry and its eventual outcome for the turn disclosure.
type ModelRetry struct {
	RequestID   string `json:"request_id,omitempty"`
	Category    string `json:"category"`
	Source      string `json:"source"`
	Code        string `json:"code,omitempty"`
	HTTPStatus  int    `json:"http_status,omitempty"`
	Attempt     int    `json:"attempt"`
	MaxAttempts int    `json:"max_attempts"`
	WaitMS      int64  `json:"wait_ms"`
	Outcome     string `json:"outcome,omitempty"`
	// Failure is the cause of a failed retry, which can differ from the cause that scheduled it.
	Failure *ModelRetryFailure `json:"failure,omitempty"`
}

type ModelRetryFailure struct {
	Category   string `json:"category"`
	Source     string `json:"source"`
	Code       string `json:"code,omitempty"`
	HTTPStatus int    `json:"http_status,omitempty"`
}

type ProgressItem struct {
	ID   string        `json:"id"`
	Kind string        `json:"kind"`
	Text string        `json:"text,omitempty"`
	Tool *ProgressTool `json:"tool,omitempty"`
}

type ProgressTool struct {
	DetailsVersion int      `json:"details_version,omitempty"`
	Name           string   `json:"name"`
	Summary        string   `json:"summary,omitempty"`
	TargetPath     string   `json:"target_path,omitempty"`
	Actions        []string `json:"actions"`
	Status         string   `json:"status"`
	Input          string   `json:"input,omitempty"`
	Output         string   `json:"output,omitempty"`
	Command        string   `json:"command,omitempty"`
	Cwd            string   `json:"cwd,omitempty"`
	ExitCode       *int     `json:"exit_code,omitempty"`
	DurationMS     *int64   `json:"duration_ms,omitempty"`
	Truncated      bool     `json:"truncated,omitempty"`
}
