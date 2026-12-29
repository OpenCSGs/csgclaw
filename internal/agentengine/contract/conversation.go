package contract

import (
	"context"
	"csgclaw/internal/diagnostics"
	"csgclaw/internal/modelcap"
	"csgclaw/internal/taskconfig"
)

// ConversationInterface executes conversations for the Agent selected by
// Conversations.
type ConversationInterface interface {
	Files() FileInterface
	Run(ctx context.Context, request TurnRequest, sink EventSink) TurnResult
	Cancel(ctx context.Context, key ConversationKey, turnID TurnID) error
	Reset(ctx context.Context, key ConversationKey) error
	PendingInteractions(ctx context.Context, key ConversationKey) ([]InteractionRequest, error)
	GetInteraction(ctx context.Context, key ConversationKey, id string) (InteractionRequest, error)
	Resolve(ctx context.Context, resolution InteractionResolution) error
}

// EventSink receives ordered progress for one turn.
type EventSink interface {
	Emit(ctx context.Context, event TurnEvent) error
}

// EventSinkFunc adapts a function to EventSink.
type EventSinkFunc func(context.Context, TurnEvent) error

func (f EventSinkFunc) Emit(ctx context.Context, event TurnEvent) error {
	return f(ctx, event)
}

// ConversationKey is an opaque, caller-owned conversation identity.
type ConversationKey string

// TurnID is an opaque, caller-generated identity for one Run request.
type TurnID string

// AdmissionPolicy controls how Run behaves when the Conversation already has
// an active Turn or atomic control operation.
type AdmissionPolicy string

const (
	AdmissionRejectIfBusy AdmissionPolicy = "reject_if_busy"
	AdmissionWait         AdmissionPolicy = "wait"
	AdmissionSupersede    AdmissionPolicy = "supersede"
)

// ContinuationPolicy controls whether a missing Runtime-native conversation may
// be created.
type ContinuationPolicy string

const (
	ContinuationCreateOrResume  ContinuationPolicy = "create_or_resume"
	ContinuationRequireExisting ContinuationPolicy = "require_existing"
)

// InteractionPolicy controls how blocking Runtime interactions are handled.
type InteractionPolicy string

const (
	InteractionResolve       InteractionPolicy = "resolve"
	InteractionUserInputOnly InteractionPolicy = "user_input_only"
	InteractionTextOnly      InteractionPolicy = "text_only"
	InteractionReject        InteractionPolicy = "reject"
	InteractionSkipUserInput InteractionPolicy = "skip_user_input"
)

func (p InteractionPolicy) Valid() bool {
	switch p {
	case InteractionResolve, InteractionUserInputOnly, InteractionTextOnly, InteractionReject, InteractionSkipUserInput:
		return true
	default:
		return false
	}
}

// For returns the policy to apply to this kind of interaction.
func (p InteractionPolicy) For(kind InteractionKind) InteractionPolicy {
	if p != InteractionUserInputOnly && p != InteractionTextOnly {
		return p
	}
	if kind != InteractionUserInput {
		return InteractionReject
	}
	if p == InteractionTextOnly {
		return InteractionSkipUserInput
	}
	return InteractionResolve
}

// InputPartKind identifies one normalized turn input.
type InputPartKind string

const (
	InputPartText          InputPartKind = "text"
	InputPartFile          InputPartKind = "file"
	InputPartWorkspaceFile InputPartKind = "workspace_file"
)

// InputPart is text or a caller-authorized file.
type InputPart struct {
	Kind          InputPartKind  `json:"kind"`
	Text          string         `json:"text,omitempty"`
	File          *InputFile     `json:"file,omitempty"`
	WorkspaceFile *WorkspaceFile `json:"-"`
}

// InputFile references one immutable Agent-scoped Conversation file resource.
// Runtime Adapters receive the resolved snapshot only after Engine admission.
type InputFile struct {
	ID string `json:"id"`

	// AttachmentID identifies the durable chat attachment behind a staged file.
	AttachmentID string `json:"-"`

	// Resolved is available only to the selected Runtime Adapter, never JSON clients.
	Resolved *OutputFile `json:"-"`
}

// RoomConfiguration supplies execution settings without adding a conversation identity.
type RoomConfiguration struct {
	ScionWorkspace bool
	RoomID         string
	Configuration  taskconfig.Config
}

// TurnModel is a resolved selection for one turn; credentials remain with the provider.
type TurnModel struct {
	ModelID         string
	ReasoningEffort string
	AutoProfile     string
	Metadata        modelcap.Resolved
}

// WorkerDispatch identifies a single assignment across all native continuations.
// The callbacks are local capabilities and never part of a serialized turn.
type WorkerDispatch struct {
	TaskID     string
	Attempt    int
	Current    func() bool
	CanResume  func() bool
	Checkpoint func(WorkerCheckpoint, bool) *TurnError
}

// WorkerCheckpoint is cumulative for one admitted turn. Never include
// chain of thought, tool payloads, environment or raw command arguments.
type WorkerCheckpoint struct {
	TurnID             TurnID
	Tools, Tokens      int64
	Completed, Pending int64
	Note, Step         string
}

// TurnRequest contains conversation identity and caller-normalized input.
type TurnRequest struct {
	DirectFiles bool            `json:"-"`
	Worker      *WorkerDispatch `json:"-"`
	// BeforePrompt verifies the native binding after runtime preparation.
	BeforePrompt      func(sessionID string) *TurnError `json:"-"`
	ImageToolGuidance string                            `json:"-"`
	VideoToolGuidance string                            `json:"-"`
	VideoRetry        *VideoGenerationRetry             `json:"-"`
	Model             *TurnModel                        `json:"-"`
	MemorySource      *MemorySource                     `json:"-"`
	RuntimeMemory     *RuntimeMemory                    `json:"-"`
	Locale            string                            `json:"-"`
	// RespondingTo identifies the detached answer reserved for this turn.
	RespondingTo string `json:"-"`
	// PreservePendingInteractions prevents this turn from superseding a pending form.
	PreservePendingInteractions bool `json:"-"`
	StreamReasoningSummary      bool `json:"-"`

	RoomConfiguration *RoomConfiguration   `json:"-"`
	ImageGeneration   *ImageGenerationTask `json:"image_generation,omitempty"`
	VideoGeneration   *VideoGenerationTask `json:"video_generation,omitempty"`
	ID                TurnID               `json:"id"`
	ConversationKey   ConversationKey      `json:"conversation_key"`
	Input             []InputPart          `json:"input"`
	Admission         AdmissionPolicy      `json:"admission,omitempty"`
	Continuation      ContinuationPolicy   `json:"continuation,omitempty"`
	Interaction       InteractionPolicy    `json:"interaction,omitempty"`
}

// TurnEventKind identifies progress emitted during a turn.
type TurnEventKind string

const (
	TurnEventWorkerResume       TurnEventKind = "worker_resume"
	TurnEventTextDelta          TurnEventKind = "text_delta"
	TurnEventThoughtDelta       TurnEventKind = "thought_delta"
	TurnEventToolCallStart      TurnEventKind = "tool_call_start"
	TurnEventToolCallUpdate     TurnEventKind = "tool_call_update"
	TurnEventActivityUpdate     TurnEventKind = "activity_update"
	TurnEventInteractionRequest TurnEventKind = "interaction_request"
	TurnEventOutputItem         TurnEventKind = "output_item"
)

// RecoveredTextPart is either a tool result boundary or an answer fragment in native history order.
type RecoveredTextPart struct {
	ToolID string
	Text   string
}

// TurnEvent is the replay-safe envelope for one normalized Runtime event.
// Sequence starts at one and increases monotonically for each TurnID.
type TurnEvent struct {
	TurnID       TurnID              `json:"turn_id"`
	Sequence     uint64              `json:"sequence"`
	Kind         TurnEventKind       `json:"kind"`
	Text         string              `json:"text,omitempty"`
	TextSnapshot bool                `json:"text_snapshot,omitempty"`
	ItemID       string              `json:"item_id,omitempty"`
	Phase        string              `json:"phase,omitempty"`
	Thought      string              `json:"thought,omitempty"`
	Tool         *ToolActivity       `json:"tool,omitempty"`
	Activity     *ActivityUpdate     `json:"activity,omitempty"`
	Interaction  *InteractionRequest `json:"interaction,omitempty"`
	Output       *OutputItem         `json:"output,omitempty"`

	// Recovered identifies events reconstructed from Runtime history.
	Recovered bool `json:"-"`

	// A terminal history update may reconcile text still buffered by an in-process consumer.
	RecoveredText []RecoveredTextPart `json:"-"`
}

// ToolActivity contains normalized tool progress. Payload must be JSON-compatible.
type ToolActivity struct {
	ID            string `json:"id"`
	Kind          string `json:"kind"`
	Title         string `json:"title,omitempty"`
	Status        string `json:"status,omitempty"`
	InputSummary  string `json:"input_summary,omitempty"`
	OutputSummary string `json:"output_summary,omitempty"`
	Payload       any    `json:"payload,omitempty"`
}

// ActivityUpdate carries Runtime-neutral progress not represented by a tool.
// Payload must be JSON-compatible.
type ActivityUpdate struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"`
	Title   string `json:"title,omitempty"`
	Status  string `json:"status,omitempty"`
	Payload any    `json:"payload,omitempty"`
}

// InteractionKind identifies a blocking Runtime request.
type InteractionKind string

const (
	InteractionPermission InteractionKind = "permission"
	InteractionUserInput  InteractionKind = "user_input"
)

// InteractionRequest is one pending interaction addressable through Resolve.
// Payload must be JSON-compatible.
type InteractionRequest struct {
	ID       string          `json:"id"`
	Kind     InteractionKind `json:"kind"`
	Detached bool            `json:"detached,omitempty"`
	Title    string          `json:"title,omitempty"`
	Payload  any             `json:"payload,omitempty"`
}

// InteractionResolution resolves exactly one pending interaction.
type InteractionResolution struct {
	ConversationKey ConversationKey              `json:"conversation_key"`
	InteractionID   string                       `json:"interaction_id"`
	OptionID        string                       `json:"option_id,omitempty"`
	Answers         map[string]InteractionAnswer `json:"answers,omitempty"`
	ResponderID     string                       `json:"responder_id,omitempty"`
	// BeforeResolve persists caller-owned effects after validation and reservation,
	// but before releasing the Runtime request. Failure leaves it retryable.
	BeforeResolve func(context.Context, InteractionRequest) error `json:"-"`
	// ContinueDetached delivers a validated, public answer in a new turn. Return
	// true once the runtime has accepted it, even if the turn subsequently fails.
	ContinueDetached func(context.Context, InteractionRequest) bool `json:"-"`
}

// InteractionAnswer is a normalized answer for one Runtime question.
type InteractionAnswer struct {
	Values  []string `json:"values,omitempty"`
	Skipped bool     `json:"skipped,omitempty"`
}

// OutputItemKind identifies a detached, non-blocking output record.
type OutputItemKind string

const (
	OutputItemRequestUserInput OutputItemKind = "request_user_input"
	OutputItemResourceLink     OutputItemKind = "resource_link"
)

// OutputItem contains an already validated Runtime output record. Payload must
// be JSON-compatible and is decoded according to Kind by an HTTP client.
type OutputItem struct {
	Kind    OutputItemKind `json:"kind"`
	Payload any            `json:"payload"`
}

// TurnStatus is the terminal state of one turn.
type TurnStatus string

const (
	TurnSucceeded TurnStatus = "succeeded"
	TurnFailed    TurnStatus = "failed"
	TurnCanceled  TurnStatus = "canceled"
)

// ErrorCode is a stable failure category used by callers for transport mapping.
type ErrorCode string

const (
	ErrorInvalidRequest              ErrorCode = "invalid_request"
	ErrorAgentNotFound               ErrorCode = "agent_not_found"
	ErrorAgentUnavailable            ErrorCode = "agent_unavailable"
	ErrorRuntimeAdapterUnavailable   ErrorCode = "runtime_adapter_unavailable"
	ErrorConversationBusy            ErrorCode = "conversation_busy"
	ErrorConversationNotResumable    ErrorCode = "conversation_not_resumable"
	ErrorFileUnavailable             ErrorCode = "file_unavailable"
	ErrorFileNotFound                ErrorCode = "file_not_found"
	ErrorInteractionNotFound         ErrorCode = "interaction_not_found"
	ErrorInteractionPending          ErrorCode = "interaction_pending"
	ErrorInteractionUnsupported      ErrorCode = "interaction_unsupported"
	ErrorInteractionAlreadyResolved  ErrorCode = "interaction_already_resolved"
	ErrorInteractionGone             ErrorCode = "interaction_gone"
	ErrorCanceled                    ErrorCode = "canceled"
	ErrorRuntimeFailed               ErrorCode = "runtime_failed"
	ErrorRuntimeExited               ErrorCode = "runtime_exited"
	ErrorRuntimeInterrupted          ErrorCode = "runtime_interrupted"
	ErrorToolLimit                   ErrorCode = "tool_limit_exceeded"
	ErrorTurnTimeout                 ErrorCode = "turn_timeout"
	ErrorTaskBudget                  ErrorCode = "task_budget_exceeded"
	ErrorTurnUsageLimit              ErrorCode = "turn_usage_limit"
	ErrorUnsupportedRuntimeProvision ErrorCode = "unsupported_runtime_provisioning"
	ErrorRuntimeExtensionNotFound    ErrorCode = "runtime_extension_not_found"
	ErrorRuntimeExtensionConflict    ErrorCode = "runtime_extension_conflict"
)

// TurnError is a normalized failure returned by Engine operations.
type TurnError struct {
	// Interrupted by the runtime without an explicit stop or cancellation.
	UnexpectedInterrupt bool                     `json:"-"`
	Code                ErrorCode                `json:"code"`
	Message             string                   `json:"message"`
	ExitCode            *int                     `json:"exit_code,omitempty"`
	RuntimeExit         *diagnostics.ProcessExit `json:"runtime_exit,omitempty"`
	// Limit is measured in calls, tokens or seconds according to Code.
	Limit int64 `json:"limit,omitempty"`
}

func (e *TurnError) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

// ErrorCodeOf returns the stable Engine code carried by err.
func ErrorCodeOf(err error) ErrorCode {
	for err != nil {
		if turnErr, ok := err.(*TurnError); ok {
			if turnErr == nil {
				return ""
			}
			return turnErr.Code
		}
		type unwrapper interface{ Unwrap() error }
		next, ok := err.(unwrapper)
		if !ok {
			break
		}
		err = next.Unwrap()
	}
	return ""
}

// TurnResult is the JSON-safe terminal outcome of one turn. Files contains
// metadata only; callers retrieve metadata and content through
// Conversations(agentID).Files().Get(fileID).
type TurnResult struct {
	Status       TurnStatus           `json:"status"`
	Output       string               `json:"output,omitempty"`
	Files        []OutputFile         `json:"files,omitempty"`
	Dispatched   bool                 `json:"dispatched"`
	Error        *TurnError           `json:"error,omitempty"`
	Interactions []InteractionRequest `json:"interactions,omitempty"`

	// WorkerRecoveryRequired travels with the terminal outcome even when the
	// progress store could not persist the last outstanding operation.
	WorkerRecoveryRequired bool `json:"-"`

	// Cancellation reached the adapter, but the native turn may still be running.
	StopUnconfirmed bool `json:"-"`

	// RuntimeFiles transfers immutable snapshots from the Adapter to Engine.
	RuntimeFiles []*OutputFile `json:"-"`

	// WorkspacePaths are live, workspace-relative outputs for the local desktop.
	WorkspacePaths []string `json:"-"`

	// RuntimeText preserves authoritative native message identities for
	// in-process delivery, including text recovered from native history.
	// Recovered tool boundaries retain the original commentary positions.
	RuntimeText []TurnEvent `json:"-"`
}
