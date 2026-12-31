package execution

import (
	"context"
	"crypto/sha256"
	"csgclaw/internal/apitypes"
	"csgclaw/internal/conversationresource"
	"csgclaw/internal/diagnostics"
	"csgclaw/internal/modelcap"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"csgclaw/internal/agentengine"
	"csgclaw/internal/agentengine/contract"
	"csgclaw/internal/channel"
	"csgclaw/internal/channel/csgclaw/conv"
	"csgclaw/internal/channel/csgclaw/delivery"
	"csgclaw/internal/channel/csgclaw/files"
	"csgclaw/internal/roomtask"
	agentruntime "csgclaw/internal/runtime"
	"csgclaw/internal/slashcommand"
	"csgclaw/internal/taskcore"
	"csgclaw/internal/worklease"
)

// Engine is the narrow Agent Engine surface used by the built-in IM adapter.
type Engine interface {
	Conversations(agentID string) agentengine.ConversationInterface
}

type inboundKind string

const (
	inboundRun   inboundKind = "run"
	inboundReset inboundKind = "reset"
	inboundSkip  inboundKind = "skip"
)

type idGenerator func() (agentengine.TurnID, error)

var ErrScheduledTurnAdmissionRetry = errors.New("scheduled turn admission must be retried")

// Adapter converts built-in IM events into runtime-neutral Agent Engine turns.
type Adapter struct {
	resourceInput                 func(context.Context, string, string, *apitypes.ResourceSelection) (string, string, error)
	room                          func(string) (apitypes.Room, bool)
	diagnostics                   *diagnostics.Store
	engine                        Engine
	attachments                   files.Resolver
	renderer                      delivery.Renderer
	newTurnID                     idGenerator
	work                          workOptions
	roomContext                   roomtask.TurnContextProvider
	workerTurnEnd                 func(roomtask.WorkerTurnEnd) error
	scheduledTurnFailed           func(string, string, string, string) error
	scheduledTurnBegin            func(string, string, string) (bool, error)
	scheduledTurnEnd              func(string, string, string, string, string) error
	scheduledContinuationAdmitted func(string) error
	unreadUpdates                 unreadUpdateReader
	taskThread                    func(roomID, sourceID string) string
	projector                     *roomtask.ContextProjector
}

// builtInIMAdmissionPolicy deliberately preserves queued, in-order delivery
// for consecutive messages in one conversation. A later message does not
// cancel an earlier turn; explicit Stop and /new remain the cancellation paths.
const builtInIMAdmissionPolicy = agentengine.AdmissionWait

type Option func(*Adapter)

func WithResourceInputProvider(provider func(context.Context, string, string, *apitypes.ResourceSelection) (string, string, error)) Option {
	return func(a *Adapter) { a.resourceInput = provider }
}

func WithTaskRooms(reader func(string) (apitypes.Room, bool)) Option {
	return func(a *Adapter) { a.room = reader }
}

func WithDiagnostics(store *diagnostics.Store) Option {
	return func(a *Adapter) { a.diagnostics = store }
}
func (a *Adapter) BeginDiagnostics(binding channel.Binding, event channel.Event) *diagnostics.Record {
	if a.diagnostics == nil || classifyInbound(event) != inboundRun {
		return nil
	}
	record := a.diagnostics.Begin(event.RoomID, event.MessageID, event.ThreadRootID, binding.AgentID, string(SourceTurnID(binding, event)))
	record.Task(event.TaskID, event.TaskAttempt)
	record.Capture("channel.input", map[string]any{"binding": binding, "event": event})
	return record
}

// WithRoomContextProvider supplies fresh private collaboration facts after the
// ingress queue admits this room's next turn. It never creates an IM message.
func WithRoomContextProvider(provider roomtask.TurnContextProvider) Option {
	return func(adapter *Adapter) { adapter.roomContext = provider }
}

func WithWorkerTurnEndHandler(handler func(roomtask.WorkerTurnEnd) error) Option {
	return func(adapter *Adapter) { adapter.workerTurnEnd = handler }
}

func WithScheduledTurnFailedHandler(handler func(string, string, string, string) error) Option {
	return func(adapter *Adapter) { adapter.scheduledTurnFailed = handler }
}

func WithScheduledTurnLifecycle(begin func(string, string, string) (bool, error), end func(string, string, string, string, string) error) Option {
	return func(adapter *Adapter) { adapter.scheduledTurnBegin, adapter.scheduledTurnEnd = begin, end }
}

func WithScheduledContinuationAdmitted(handler func(string) error) Option {
	return func(adapter *Adapter) { adapter.scheduledContinuationAdmitted = handler }
}

func WithAttachmentResolver(resolver files.Resolver) Option {
	return func(adapter *Adapter) {
		adapter.attachments = resolver
	}
}

func WithTurnIDGenerator(generator func() (agentengine.TurnID, error)) Option {
	return func(adapter *Adapter) {
		if generator != nil {
			adapter.newTurnID = generator
		}
	}
}

// WithParticipantWorkReporter enables the built-in IM working/idle lease
// lifecycle for each Engine turn.
func WithParticipantWorkReporter(reporter worklease.ParticipantWorkReporter) Option {
	return func(adapter *Adapter) {
		adapter.work.reporter = reporter
	}
}

// WithTurnControllerRegistrar exposes active built-in IM turns to the
// participant work stop API. The stop capability is advertised only when a
// registrar is configured.
func WithTurnControllerRegistrar(registrar agentruntime.TurnControllerRegistrar) Option {
	return func(adapter *Adapter) {
		adapter.work.turnControls = registrar
	}
}

func New(engine Engine, renderer delivery.Renderer, opts ...Option) (*Adapter, error) {
	if engine == nil {
		return nil, fmt.Errorf("agent engine is required")
	}
	adapter := &Adapter{
		engine:    engine,
		renderer:  renderer,
		work:      defaultWorkOptions(),
		projector: roomtask.NewContextProjector(),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(adapter)
		}
	}
	return adapter, nil
}

// Classify reports whether a source event should run, reset, or be skipped.
func Classify(event channel.Event) string {
	return string(classifyInbound(event))
}

func classifyInbound(event channel.Event) inboundKind {
	if event.NotificationOnly {
		return inboundRun
	}
	text := strings.TrimSpace(event.Text)
	if cmd, ok, err := slashcommand.Parse(text); err == nil && ok && slashcommand.IsNewConversationCommand(cmd) && event.ResourceSelection == nil {
		return inboundReset
	}
	if text == "" && len(event.Attachments) == 0 && event.ResourceSelection == nil {
		return inboundSkip
	}
	return inboundRun
}

// Handle classifies an already-routed source event and either runs a turn or
// invokes the available Engine control capability.
func (a *Adapter) Handle(ctx context.Context, binding channel.Binding, event channel.Event) (channel.Outcome, error) {
	switch classifyInbound(event) {
	case inboundSkip:
		return channel.Outcome{}, nil
	case inboundReset:
		return a.reset(ctx, binding, event)
	default:
		return a.Run(ctx, binding, event)
	}
}

// ResetRoomContext refreshes server context on the next turn without resetting the native session.
func (a *Adapter) ResetRoomContext(conversationID string) {
	a.projector.Reset(conversationID)
}

// Reset delegates to the Agent Engine conversation selected by agentID.
func (a *Adapter) Reset(ctx context.Context, agentID string, key agentengine.ConversationKey) error {
	conversation, err := a.conversation(agentID)
	if err != nil {
		return err
	}
	if err := conversation.Reset(ctx, key); err != nil {
		return err
	}
	if a.projector != nil {
		a.projector.Reset(string(key))
	}
	return nil
}

// Cancel stops exactly one Engine turn for the selected Agent conversation.
func (a *Adapter) Cancel(ctx context.Context, agentID string, key agentengine.ConversationKey, turnID agentengine.TurnID) error {
	conversation, err := a.conversation(agentID)
	if err != nil {
		return err
	}
	return conversation.Cancel(ctx, key, turnID)
}

// Resolve answers one pending Engine interaction for the selected Agent.
func (a *Adapter) Resolve(ctx context.Context, agentID string, resolution agentengine.InteractionResolution) error {
	conversation, err := a.conversation(agentID)
	if err != nil {
		return err
	}
	return conversation.Resolve(ctx, resolution)
}

func (a *Adapter) conversation(agentID string) (agentengine.ConversationInterface, error) {
	if a == nil || a.engine == nil {
		return nil, &agentengine.TurnError{Code: agentengine.ErrorAgentUnavailable, Message: "agent engine is unavailable"}
	}
	agentID = strings.TrimSpace(agentID)
	if agentID == "" {
		return nil, &agentengine.TurnError{Code: agentengine.ErrorInvalidRequest, Message: "agent ID is required"}
	}
	conversation := a.engine.Conversations(agentID)
	if conversation == nil {
		return nil, &agentengine.TurnError{Code: agentengine.ErrorAgentUnavailable, Message: "agent conversation is unavailable"}
	}
	return conversation, nil
}

func (a *Adapter) reset(ctx context.Context, binding channel.Binding, event channel.Event) (outcome channel.Outcome, err error) {
	turn, err := a.turnContext(binding, event)
	if err != nil {
		return channel.Outcome{}, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	turn.Capabilities = a.turnCapabilities(ctx, turn)
	ctx, finishWork, _ := a.startWork(ctx, turn)
	defer func() { finishWork(outcome.Result) }()
	if err := a.Reset(ctx, turn.AgentID, turn.ConversationKey); err != nil {
		code := agentengine.ErrorCodeOf(err)
		if code == "" {
			code = agentengine.ErrorRuntimeFailed
		}
		result := failed(code, err.Error())
		return a.complete(ctx, turn, result)
	}
	return a.complete(ctx, turn, agentengine.TurnResult{
		Status: agentengine.TurnSucceeded,
		Output: "Cleared my internal history for this conversation. The IM room messages were not cleared.",
	})
}

// Run executes one already-routed and already-deduplicated built-in IM event.
func (a *Adapter) Run(ctx context.Context, binding channel.Binding, event channel.Event) (outcome channel.Outcome, err error) {
	requestCtx := ctx
	engineCalled := false
	scheduledSource := event.MessageID
	beginSource := scheduledSource
	if event.ScheduledSourceID != "" {
		scheduledSource = event.ScheduledSourceID
		beginSource = "continuation:" + event.MessageID + ":" + scheduledSource
	}
	if a.scheduledTurnBegin != nil {
		allowed, beginErr := a.scheduledTurnBegin(event.RoomID, beginSource, binding.AgentID)
		if beginErr != nil {
			if !errors.Is(beginErr, taskcore.ErrTaskNotFound) {
				return channel.Outcome{}, fmt.Errorf("%w: %v", ErrScheduledTurnAdmissionRetry, beginErr)
			}
			return channel.Outcome{}, beginErr
		}
		if !allowed {
			if event.ScheduledSourceID != "" && a.scheduledContinuationAdmitted != nil {
				if ackErr := a.scheduledContinuationAdmitted(event.MessageID); ackErr != nil {
					slog.Warn("failed to acknowledge scheduled continuation", "message_id", event.MessageID, "error", ackErr)
				}
			}
			return channel.Outcome{}, nil
		}
	}
	defer func() {
		if a.scheduledTurnEnd != nil {
			if (engineCalled && requestCtx != nil && requestCtx.Err() != nil) || outcome.Result.StopUnconfirmed || outcome.Result.WorkerRecoveryRequired {
				return
			}
			status, summary := "", ""
			if len(outcome.Result.Interactions) != 0 {
				status = "waiting"
			}
			if status == "" {
				switch outcome.Result.Status {
				case agentengine.TurnSucceeded:
					if engineCalled {
						status, summary = "completed", outcome.Result.Output
					} else {
						status, summary = "failed", "Scheduled task turn was skipped before execution"
					}
				case agentengine.TurnFailed, agentengine.TurnCanceled:
					status, summary = "failed", "Scheduled task execution stopped"
					if outcome.Result.Error != nil && strings.TrimSpace(outcome.Result.Error.Message) != "" {
						summary = diagnostics.Redact(outcome.Result.Error.Message)
					}
				}
			}
			if status == "" && err != nil && !engineCalled {
				status, summary = "failed", diagnostics.Redact(err.Error())
			}
			if status == "" && !engineCalled && requestCtx != nil && requestCtx.Err() != nil {
				status, summary = "failed", "Scheduled task canceled before execution started"
			}
			if status != "" {
				if reportErr := a.scheduledTurnEnd(event.RoomID, scheduledSource, binding.AgentID, status, summary); reportErr != nil {
					slog.Warn("failed to record scheduled task outcome", "error", reportErr)
				} else if event.ScheduledSourceID != "" && a.scheduledContinuationAdmitted != nil {
					if ackErr := a.scheduledContinuationAdmitted(event.MessageID); ackErr != nil {
						slog.Warn("failed to acknowledge scheduled continuation", "message_id", event.MessageID, "error", ackErr)
					}
				}
			}
			return
		}
		if a.scheduledTurnFailed == nil || (requestCtx != nil && requestCtx.Err() != nil) || outcome.Result.StopUnconfirmed || outcome.Result.WorkerRecoveryRequired || outcome.Result.Status != agentengine.TurnFailed {
			return
		}
		failure := "Scheduled task execution failed"
		if outcome.Result.Error != nil && strings.TrimSpace(outcome.Result.Error.Message) != "" {
			failure = diagnostics.Redact(outcome.Result.Error.Message)
		}
		if reportErr := a.scheduledTurnFailed(event.RoomID, event.MessageID, binding.AgentID, failure); reportErr != nil {
			slog.Warn("failed to record scheduled task failure", "error", reportErr)
		}
	}()
	record := diagnostics.From(ctx)
	if record == nil {
		record = a.BeginDiagnostics(binding, event)
		ctx = diagnostics.WithRecord(ctx, record)
	}
	record.Running()
	defer func() {
		status := string(outcome.Result.Status)
		if outcome.Result.Error != nil {
			record.Failure(string(outcome.Result.Error.Code), "execution", outcome.Result.Error.Message)
		}
		if err != nil {
			status = "failed"
			record.Failure("delivery_failed", "delivery", err.Error())
		}
		if status == "" {
			status = "failed"
		}
		record.Capture("channel.result", map[string]any{"result": outcome.Result, "failed_delivery": err != nil})
		record.Finish(status)
	}()
	turn, err := a.turnContext(binding, event)
	if err != nil {
		return channel.Outcome{}, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var current roomtask.PrivateTurnContext
	if a.roomContext != nil {
		request := roomtask.TurnContextRequest{
			Context:        ctx,
			ConversationID: string(turn.ConversationKey), RoomID: event.RoomID,
			ParticipantID: binding.ParticipantID, SourceID: event.MessageID, TaskID: event.TaskID, TaskAttempt: event.TaskAttempt,
		}
		if event.VideoRetry != nil && event.ContinuationOf != "" {
			request.SourceID = event.ContinuationOf
			request.VideoFeedback = true
		}
		current, err = a.roomContext(request)
		if err != nil {
			if a.room != nil {
				if room, ok := a.room(turn.RoomID); ok && room.UsesUnreadNotifications() {
					return channel.Outcome{Turn: turn, Result: failed(agentengine.ErrorInvalidRequest, "resolve room context: "+err.Error())}, err
				}
			}
			return a.complete(ctx, turn, failed(agentengine.ErrorInvalidRequest, "resolve room context: "+err.Error()))
		}
		if current.Skip {
			return channel.Outcome{Turn: turn, Result: agentengine.TurnResult{Status: agentengine.TurnSucceeded}}, nil
		}
		if current.Worker != nil {
			turn.TaskAttempt = current.Worker.Attempt()
		}
		turn.Autonomous = current.Role == roomtask.TurnRoleAutonomous || current.Role == roomtask.TurnRoleScion
	}
	turn.AgentTurn = true
	if turn.Autonomous {
		ctx = channel.WithTurnContext(ctx, turn)
	}
	record.Capture("channel.turn", turn)
	parentCtx := ctx
	turn.Capabilities = a.turnCapabilities(ctx, turn)
	ctx, finishWork, observeWork := a.startWork(ctx, turn)
	startedAt := time.Now()
	defer func() {
		stopped := finishWork(outcome.Result)
		// Leave shutdown cancellations for startup recovery. A canceled worker on a live channel still reports failure.
		if !stopped && outcome.Result.Status == agentengine.TurnCanceled && parentCtx.Err() != nil {
			return
		}
		if current.Role == roomtask.TurnRoleWorker && turn.TaskID != "" && turn.TaskAttempt > 0 {
			a.reportWorkerTurnEnd(turn, outcome.Result, stopped, startedAt)
		}
	}()
	if starter, ok := a.renderer.(interface {
		Start(context.Context, channel.TurnContext) error
	}); ok {
		if err := starter.Start(ctx, turn); err != nil {
			return channel.Outcome{}, err
		}
	}

	finishInput := diagnostics.Measure(ctx, "input.prepare", "csgclaw")
	input, release, inputErr := a.input(ctx, binding, event, turn, current)
	finishInput()
	if release != nil {
		defer release()
	}
	if inputErr != nil {
		code := agentengine.ErrorFileUnavailable
		var resourceErr *conversationresource.Error
		if errors.As(inputErr, &resourceErr) {
			code = contract.ErrorCode(resourceErr.Code)
		}
		record.Failure(string(code), "input.prepare", inputErr.Error())
		result := failed(code, inputErr.Error())
		return a.complete(ctx, turn, result)
	}
	if len(input) == 0 {
		result := failed(agentengine.ErrorInvalidRequest, "message text or attachments are required")
		return a.complete(ctx, turn, result)
	}

	conversation := a.engine.Conversations(turn.AgentID)
	if conversation == nil {
		result := failed(agentengine.ErrorAgentUnavailable, "agent conversation is unavailable")
		return a.complete(ctx, turn, result)
	}
	var session *contract.RoomConfiguration
	if a.room != nil {
		if room, ok := a.room(turn.RoomID); ok && room.Configuration != nil {
			session = &contract.RoomConfiguration{RoomID: room.ID, Configuration: *room.Configuration}
			// A bound workspace already has private Scion context. The older
			// per-session CLI selector is independent and can also be cleared.
			if room.IsDirect && room.ScionRepository == "" && a.projector.SessionRepositoryChanged(string(turn.ConversationKey), room.Configuration.ScionRepository) {
				repositoryContext := "No conversation-specific CSGScion repository is selected. Do not carry forward a previous conversation repository selection."
				if room.Configuration.ScionRepository != "" {
					repositoryContext = "Current CSGScion repository for this conversation: " + room.Configuration.ScionRepository +
						". For repository operations, use this explicit repository URL. The session working directory is independent of this selection."
				}
				input = append(input, agentengine.InputPart{
					Kind: agentengine.InputPartText,
					Text: repositoryContext,
				})
			}
		}
	}
	var memorySource *contract.MemorySource
	if event.ChatType == "direct" && turn.TaskID == "" {
		memorySource = &contract.MemorySource{UserID: event.MemoryUserID, RoomID: turn.RoomID,
			MessageID: turn.SourceMessageID, Text: event.MemoryText, ReplyTo: event.ThreadRootID, Locale: event.Locale}
	}
	var worker *contract.WorkerDispatch
	if g := current.Worker; g != nil {
		worker = &contract.WorkerDispatch{TaskID: turn.TaskID, Attempt: g.Attempt(), Current: g.Current, CanResume: g.CanResume, Checkpoint: g.Checkpoint}
	}
	if ctx.Err() != nil && strings.HasPrefix(event.MessageID, "agent-task-task-scheduled-run-") && strings.HasSuffix(event.MessageID, "-created") {
		return a.complete(ctx, turn, failed(agentengine.ErrorRuntimeFailed, "Scheduled task canceled before execution started"))
	}
	engineCalled = true
	result := conversation.Run(ctx, agentengine.TurnRequest{
		DirectFiles:            event.DirectFiles,
		Worker:                 worker,
		MemorySource:           memorySource,
		RoomConfiguration:      session,
		VideoRetry:             event.VideoRetry,
		Locale:                 turn.Locale,
		ID:                     turn.TurnID,
		ConversationKey:        turn.ConversationKey,
		Input:                  input,
		Admission:              builtInIMAdmissionPolicy,
		Continuation:           agentengine.ContinuationCreateOrResume,
		Interaction:            agentengine.InteractionResolve,
		StreamReasoningSummary: true,
	}, contract.MediaGenerationSink{EventSink: rendererSink{renderer: a.renderer, turn: turn, observeWork: observeWork, projector: a.projector}})
	if result.Status != agentengine.TurnSucceeded && a.projector != nil {
		// A failed/canceled Runtime call may not have retained its input. Prefer
		// one safe full fact refresh on retry.
		a.projector.Reset(string(turn.ConversationKey))
	}
	return a.complete(ctx, turn, result)
}

func (a *Adapter) reportWorkerTurnEnd(turn channel.TurnContext, result agentengine.TurnResult, stopped bool, startedAt time.Time) {
	if a.workerTurnEnd == nil || (!stopped && !result.WorkerRecoveryRequired && result.Status == agentengine.TurnCanceled && result.Error == nil) {
		return
	}
	if !stopped && !result.WorkerRecoveryRequired && result.Status == agentengine.TurnSucceeded && len(result.Interactions) != 0 {
		return
	}
	end := roomtask.WorkerTurnEnd{
		RoomID: turn.RoomID, TaskID: turn.TaskID, ParticipantID: turn.ParticipantID,
		Attempt: turn.TaskAttempt, StartedAt: startedAt, RecoveryRequired: result.WorkerRecoveryRequired,
	}
	switch {
	case stopped:
		end.Stopped = true
	case result.Status == agentengine.TurnCanceled:
		// An interrupted turn may still carry partial output. It is not a
		// completed attempt, so never submit that partial text for review.
		end.Failure = "Worker execution was canceled before reporting a result"
		if result.Error != nil {
			if detail := strings.TrimSpace(diagnostics.Redact(result.Error.Message)); detail != "" {
				end.Failure = detail
			}
			if result.Error.Code != "" {
				end.Failure = string(result.Error.Code) + ": " + end.Failure
			}
		}
	case result.Status == agentengine.TurnFailed || result.Error != nil:
		end.Failure = "Worker execution failed before reporting a result"
		if result.Error != nil {
			if detail := strings.TrimSpace(diagnostics.Redact(result.Error.Message)); detail != "" {
				end.Failure = detail
			}
			if result.Error.Code != "" {
				end.Failure = string(result.Error.Code) + ": " + end.Failure
			}
		}
		// A failed turn may still carry deliverables (a delivery failure, or a
		// Worker that reported a real failure with a defect report). Keep them
		// so the Manager can review and accept the work instead of losing it.
		end.Result = workerTurnResult(result.Output, result.Files)
	case result.Status == agentengine.TurnSucceeded && result.WorkerRecoveryRequired:
		end.Failure = "Worker finished with unconfirmed tool effects"
	case result.Status == agentengine.TurnSucceeded:
		// A worker can end its turn without calling the task report tool. The
		// final answer is still the result of that attempt, so submit it for
		// Manager review instead of leaving the task in progress forever.
		end.Succeeded = true
		end.Result = workerTurnResult(result.Output, result.Files)
	default:
		end.Failure = fmt.Sprintf("Worker execution ended with unexpected status %q", result.Status)
	}
	if err := a.workerTurnEnd(end); err != nil {
		slog.Warn("record room worker turn outcome", "room_id", turn.RoomID, "task_id", turn.TaskID,
			"attempt", turn.TaskAttempt, "error", diagnostics.Redact(err.Error()))
	}
}

// workerTurnResult turns a file-only final message into a concrete task
// result. The delivery layer supports attachments with empty text; the task
// ledger must still be able to point at what was delivered.
func workerTurnResult(output string, files []agentengine.OutputFile) string {
	output = strings.TrimSpace(output)
	refs := make([]string, 0, len(files))
	for _, file := range files {
		name, id := strings.TrimSpace(file.Name), strings.TrimSpace(file.ID)
		switch {
		case name != "" && id != "":
			refs = append(refs, fmt.Sprintf("%s (%s)", name, id))
		case name != "":
			refs = append(refs, name)
		case id != "":
			refs = append(refs, id)
		}
	}
	if len(refs) == 0 {
		return output
	}
	delivered := "Delivered files: " + strings.Join(refs, ", ")
	if output == "" {
		return delivered
	}
	return output + "\n\n" + delivered
}

func (a *Adapter) turnContext(binding channel.Binding, event channel.Event) (channel.TurnContext, error) {
	if a == nil || a.engine == nil {
		return channel.TurnContext{}, fmt.Errorf("built-in IM adapter is not configured")
	}
	agentID := strings.TrimSpace(binding.AgentID)
	participantID := strings.TrimSpace(binding.ParticipantID)
	messageID := strings.TrimSpace(event.MessageID)
	if agentID == "" || participantID == "" || messageID == "" {
		return channel.TurnContext{}, fmt.Errorf("agent id, participant id, and source message id are required")
	}
	key, err := conv.ConversationKey(binding, event)
	if err != nil {
		return channel.TurnContext{}, err
	}
	turnID := SourceTurnID(binding, event)
	if a.newTurnID != nil {
		turnID, err = a.newTurnID()
		if err != nil {
			return channel.TurnContext{}, fmt.Errorf("generate turn id: %w", err)
		}
	}
	if strings.TrimSpace(string(turnID)) == "" {
		return channel.TurnContext{}, fmt.Errorf("generated turn id is empty")
	}
	return channel.TurnContext{
		ScheduledSourceID: func() string {
			if event.ScheduledSourceID != "" {
				return event.ScheduledSourceID
			}
			if strings.HasPrefix(messageID, "agent-task-task-scheduled-run-") && strings.HasSuffix(messageID, "-created") {
				return messageID
			}
			return ""
		}(),
		TaskID:      strings.TrimSpace(event.TaskID),
		RoomManager: event.RoomManager, TaskAttempt: event.TaskAttempt,
		BindingID:       binding.StableID(),
		ParticipantID:   participantID,
		AgentID:         agentID,
		RoomID:          strings.TrimSpace(event.RoomID),
		Locale:          strings.TrimSpace(event.Locale),
		ChatType:        strings.TrimSpace(event.ChatType),
		ThreadRootID:    strings.TrimSpace(event.ThreadRootID),
		SourceMessageID: messageID,
		ConversationKey: key,
		TurnID:          turnID,
	}, nil
}

func (a *Adapter) input(ctx context.Context, binding channel.Binding, event channel.Event, turn channel.TurnContext, current roomtask.PrivateTurnContext) ([]agentengine.InputPart, func(), error) {
	if current.Notification != nil {
		event.NotificationOnly = true
		event.Text = ""
		event.Attachments = nil
		event.ResourceSelection = nil
		event.ThreadContext = nil
	}
	attachments := files.EventAttachments(event)
	if a.attachments == nil && len(attachments) > 0 {
		return nil, nil, fmt.Errorf("attachment resolver is not configured")
	}

	releases := make([]func(), 0, len(attachments))
	releaseAll := func() {
		for index := len(releases) - 1; index >= 0; index-- {
			if releases[index] != nil {
				releases[index]()
			}
		}
	}
	var resourcePrompt string
	if event.ChatType != "direct" && event.ResourceSelection != nil {
		return nil, nil, &conversationresource.Error{Code: conversationresource.InvalidRequest}
	}
	if a.resourceInput != nil && event.ChatType == "direct" {
		var err error
		event.Text, resourcePrompt, err = a.resourceInput(ctx, binding.AgentID, event.Text, event.ResourceSelection)
		if err != nil {
			return nil, nil, err
		}
	} else if event.ResourceSelection != nil {
		return nil, nil, &conversationresource.Error{Code: conversationresource.ResourceUnavailable}
	}
	input := conv.TextInput(binding, event)
	if resourcePrompt != "" {
		input = append(input, agentengine.InputPart{Kind: agentengine.InputPartText, Text: resourcePrompt})
	}
	for _, attachment := range attachments {
		file, release, err := a.attachments.Resolve(ctx, binding, event, attachment)
		if err != nil {
			releaseAll()
			return nil, nil, fmt.Errorf("resolve attachment %q: %w", strings.TrimSpace(attachment.ID), err)
		}
		releases = append(releases, release)
		input = append(input, agentengine.InputPart{Kind: agentengine.InputPartFile, File: &file})
	}
	if a.roomContext != nil {
		hidden, err := a.projector.Project(string(turn.ConversationKey), current)
		if err != nil {
			releaseAll()
			return nil, nil, fmt.Errorf("project room context: %w", err)
		}
		if hidden != "" {
			input = append([]agentengine.InputPart{{Kind: agentengine.InputPartText, Text: hidden}}, input...)
		}
	}
	if len(releases) == 0 {
		return input, nil, nil
	}
	return input, releaseAll, nil
}

func (a *Adapter) complete(ctx context.Context, turn channel.TurnContext, result agentengine.TurnResult) (channel.Outcome, error) {
	if result.Error != nil {
		diagnostics.From(ctx).Failure(string(result.Error.Code), "execution", result.Error.Message)
	}
	outcome := channel.Outcome{Turn: turn, Result: result}
	if a.renderer == nil {
		return outcome, nil
	}
	finishDelivery := diagnostics.Measure(ctx, "message.deliver", "csgclaw")
	defer finishDelivery()
	if err := a.renderer.Complete(ctx, turn, result); err != nil {
		if result.Status == agentengine.TurnSucceeded {
			// The turn did work but the final message never reached the room.
			// Reporting success would make the task look delivered when nobody
			// can see the result. Degrade to a failed turn and keep the output
			// and files so the Manager can still review and accept the work.
			degraded := failed(agentengine.ErrorRuntimeFailed, "deliver turn result: "+err.Error())
			degraded.Output, degraded.Files = result.Output, result.Files
			degraded.WorkerRecoveryRequired = result.WorkerRecoveryRequired
			outcome.Result = degraded
			if record := diagnostics.From(ctx); record != nil {
				record.Failure("delivery_failed", "delivery", err.Error())
			}
			return outcome, nil
		}
		return outcome, fmt.Errorf("render turn result: %w", err)
	}
	return outcome, nil
}

func failed(code agentengine.ErrorCode, message string) agentengine.TurnResult {
	return agentengine.TurnResult{
		Status: agentengine.TurnFailed,
		Error:  &agentengine.TurnError{Code: code, Message: message},
	}
}

// SourceTurnID identifies one routed message before admission or execution.
func SourceTurnID(binding channel.Binding, event channel.Event) agentengine.TurnID {
	identity := string(binding.StableID()) + "\x00" + strings.TrimSpace(event.MessageID)
	sum := sha256.Sum256([]byte(identity))
	return agentengine.TurnID("turn-csgclaw-" + hex.EncodeToString(sum[:16]))
}

type rendererSink struct {
	projector   *roomtask.ContextProjector
	renderer    delivery.Renderer
	turn        channel.TurnContext
	observeWork func(context.Context, agentengine.TurnEvent)
}

func (s rendererSink) Emit(ctx context.Context, event agentengine.TurnEvent) error {
	if s.projector != nil && event.Kind == agentengine.TurnEventActivityUpdate && event.Activity != nil && event.Activity.Kind == modelcap.ContextUsageKind {
		var usage modelcap.ContextUsage
		data, err := json.Marshal(event.Activity.Payload)
		if err == nil && json.Unmarshal(data, &usage) == nil && usage.Compacting {
			// The guide is room data, not native standing policy. Refresh it on
			// the next turn after compaction, without waiting for the periodic fallback.
			s.projector.Reset(string(s.turn.ConversationKey))
		}
	}
	record := diagnostics.From(ctx)
	if event.Text != "" {
		record.FirstOutput()
	}
	if event.Tool != nil {
		id := "tool:" + event.Tool.ID
		record.Start("tool."+event.Tool.Kind, "tool", id)
		record.Annotate(id, diagnostics.ToolDetails(event.Tool.Title, event.Tool.InputSummary, event.Tool.Payload))
		switch event.Tool.Status {
		case "completed", "failed", "canceled", "succeeded":
			record.End(id, event.Tool.Status)
		}
	}
	eventID := record.Start("event.deliver", "csgclaw", "")
	kind := string(event.Kind)
	if event.Activity != nil {
		kind += "/" + event.Activity.Kind
	}
	record.Annotate(eventID, diagnostics.SpanDetails{EventType: kind})
	defer record.End(eventID, "completed")
	if s.observeWork != nil {
		s.observeWork(ctx, event)
	}
	if s.renderer == nil {
		return nil
	}
	return s.renderer.Emit(ctx, s.turn, event)
}
