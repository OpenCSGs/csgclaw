package execution

import (
	"context"
	"csgclaw/internal/modelcap"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"csgclaw/internal/activity"
	"csgclaw/internal/agentengine"
	"csgclaw/internal/apitypes"
	"csgclaw/internal/channel"
	"csgclaw/internal/modelusage"
	agentruntime "csgclaw/internal/runtime"
	"csgclaw/internal/worklease"
)

const (
	defaultWorkLeaseTTL        = worklease.DefaultTTLSeconds
	defaultWorkRenewEvery      = 5 * time.Second
	defaultWorkFinishTimeout   = 2 * time.Second
	defaultThinkingUpdateEvery = 400 * time.Millisecond
)

type workOptions struct {
	reporter      worklease.ParticipantWorkReporter
	turnControls  agentruntime.TurnControllerRegistrar
	ttlSeconds    int
	renewEvery    time.Duration
	finishTimeout time.Duration
}

func defaultWorkOptions() workOptions {
	return workOptions{
		ttlSeconds:    defaultWorkLeaseTTL,
		renewEvery:    defaultWorkRenewEvery,
		finishTimeout: defaultWorkFinishTimeout,
	}
}

type activeWorkTurn struct {
	lease          worklease.ParticipantWorkLease
	cancel         context.CancelFunc
	stop           func(context.Context) error
	statusReporter worklease.ParticipantWorkStatusReporter
	capabilities   []string
	statusSequence uint64
	statusStage    string
	outputRate     outputRateMeter
	lastUsageTotal int64
	thinking       string
	truncated      bool
	lastThinking   time.Time
	finished       bool
	stopping       bool

	mu sync.Mutex
}

// steerCapable reports whether the agent's runtime consumes the turn input
// updates that WithTurnInputs attaches to the turn context. Only the Codex
// app-server reads them today; a lease on any other runtime must not advertise
// guidance, because nothing would drain it and the caller would wait out the
// receipt timeout. The check is by runtime kind, so a runtime that starts
// reading turn inputs has to be added here. It fails closed: an engine that
// cannot answer, or an agent lookup that errors, leaves the turn without
// guidance instead of advertising a capability nothing may drain.
func (a *Adapter) steerCapable(ctx context.Context, agentID string) bool {
	if a == nil || a.engine == nil {
		return false
	}
	agents, ok := a.engine.(interface {
		Agents() agentengine.AgentInterface
	})
	if !ok {
		return false
	}
	reader := agents.Agents()
	if reader == nil {
		return false
	}
	agent, err := reader.Get(ctx, agentID, agentengine.AgentGetOptions{})
	return err == nil && agent.Status.RuntimeKind == agentruntime.KindCodex
}

func (a *Adapter) turnCapabilities(ctx context.Context, turn channel.TurnContext) []string {
	if a == nil || a.work.reporter == nil {
		return nil
	}
	if _, ok := a.work.reporter.(worklease.ParticipantWorkStatusReporter); !ok {
		return nil
	}
	capabilities := []string{
		apitypes.ParticipantWorkCapabilityThinkingStatusV1,
		apitypes.ParticipantWorkCapabilityStageV1,
	}
	if a.work.turnControls != nil {
		capabilities = append(capabilities, apitypes.ParticipantWorkCapabilityTurnStopV1)
	}
	if a.steerCapable(ctx, turn.AgentID) {
		capabilities = append(capabilities, apitypes.ParticipantWorkCapabilitySteerV1)
	}
	return capabilities
}

func (a *Adapter) startWork(ctx context.Context, turn channel.TurnContext) (
	context.Context,
	func(agentengine.TurnResult) bool,
	func(context.Context, agentengine.TurnEvent),
) {
	if a == nil || a.work.reporter == nil {
		return ctx, func(agentengine.TurnResult) bool { return false }, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	turnCtx, cancelTurn := context.WithCancel(ctx)
	statusReporter, reportsStatus := a.work.reporter.(worklease.ParticipantWorkStatusReporter)
	var capabilities []string
	if reportsStatus {
		// Callers compute turn.Capabilities before startWork so the progress
		// snapshot and this lease advertise the same capability set even if
		// runtime steerability changes between the two calls. Fall back only
		// when startWork is invoked directly without a precomputed snapshot.
		capabilities = append([]string(nil), turn.Capabilities...)
		if len(capabilities) == 0 {
			capabilities = a.turnCapabilities(ctx, turn)
		}
	}
	lease := worklease.ParticipantWorkLease{
		ParticipantID: strings.TrimSpace(turn.ParticipantID),
		LeaseID:       worklease.NewID(),
		RoomID:        strings.TrimSpace(turn.RoomID),
		ThreadRootID:  strings.TrimSpace(turn.ThreadRootID),
		RequestID:     strings.TrimSpace(turn.SourceMessageID),
		TaskID:        strings.TrimSpace(turn.TaskID),
		TaskAttempt:   turn.TaskAttempt,
		Kind:          apitypes.ParticipantWorkKindAgentTurn,
		Capabilities:  append([]string(nil), capabilities...),
		TTLSeconds:    a.work.ttlSeconds,
		TTLExplicit:   true,
	}
	active := &activeWorkTurn{
		lease:  lease,
		cancel: cancelTurn,
		stop: func(stopCtx context.Context) error {
			return a.Cancel(stopCtx, turn.AgentID, turn.ConversationKey, turn.TurnID)
		},
	}
	if reportsStatus {
		active.statusReporter = statusReporter
		active.capabilities = append([]string(nil), capabilities...)
		active.statusSequence = 1
		active.statusStage = apitypes.ParticipantWorkStagePreparingReply
	}
	unregister := func() {}
	advertiseStop := a.work.turnControls != nil
	if advertiseStop {
		unregister = a.work.turnControls.RegisterTurnController(lease.ParticipantID, active)
		if unregister == nil {
			unregister = func() {}
		}
	}

	closed := false
	if _, err := a.work.reporter.StartOrRenew(turnCtx, lease); err != nil {
		closed = errors.Is(err, worklease.ErrClosed)
		logWorkFailure("start", lease, err)
	}
	if !closed && reportsStatus {
		if _, _, err := statusReporter.UpdateStatus(turnCtx, lease.ParticipantID, lease.LeaseID, apitypes.ParticipantWorkStatusPatchRequest{
			Capabilities: append([]string(nil), active.capabilities...),
			Sequence:     active.statusSequence,
			Phase:        apitypes.ParticipantWorkPhaseThinking,
			Stage:        active.statusStage,
		}); err != nil {
			logWorkFailure("publish initial status", lease, err)
		}
	}

	renewCtx, cancelRenew := context.WithCancel(turnCtx)
	renewDone := make(chan struct{})
	if closed {
		close(renewDone)
	} else {
		go renewWorkLease(renewCtx, renewDone, a.work.reporter, active, a.work.renewEvery)
	}

	var once sync.Once
	var stopped bool
	return turnCtx, func(result agentengine.TurnResult) bool {
		once.Do(func() {
			stopping, currentLease := active.finish()
			unregister()
			cancelRenew()
			cancelTurn()
			<-renewDone

			outcome := apitypes.ParticipantWorkOutcomeReleased
			if stopping {
				stopped = result.Status == agentengine.TurnCanceled && !result.StopUnconfirmed
				if stopped {
					outcome = apitypes.ParticipantWorkOutcomeStopped
				} else {
					outcome = apitypes.ParticipantWorkOutcomeStopTimedOut
				}
			}
			if outcome != apitypes.ParticipantWorkOutcomeReleased {
				// A stop can reach the registered controller without first
				// recording stop_requested on the current lease, for example when it
				// lands during a lease rotation. Make sure the finishing lease owns a
				// stop request before Finish(stopped) validates it. RequestStop records
				// the intent before contacting the controller, so a controller error
				// here still leaves the durable marker in place.
				if controller, ok := a.work.reporter.(worklease.ParticipantWorkController); ok {
					stopCtx, cancelStop := context.WithTimeout(context.WithoutCancel(ctx), a.work.finishTimeout)
					if _, stopErr := controller.RequestStop(stopCtx, currentLease.ParticipantID, apitypes.ParticipantWorkStopRequest{
						LeaseID: currentLease.LeaseID, RoomID: currentLease.RoomID, RequestID: currentLease.RequestID,
					}); stopErr != nil {
						logWorkFailure("mark stop before finish", currentLease, stopErr)
					}
					cancelStop()
				}
			}
			finishCtx, cancelFinish := context.WithTimeout(context.WithoutCancel(ctx), a.work.finishTimeout)
			defer cancelFinish()
			var err error
			if finisher, ok := a.work.reporter.(worklease.ParticipantWorkFinisher); ok {
				err = finisher.Finish(finishCtx, currentLease.ParticipantID, currentLease.LeaseID, outcome)
			} else {
				err = a.work.reporter.Stop(finishCtx, currentLease.ParticipantID, currentLease.LeaseID)
			}
			if err != nil {
				logWorkFailure("finish", currentLease, err)
			}
		})
		return stopped
	}, active.observeEvent
}

func (t *activeWorkTurn) observeEvent(ctx context.Context, event agentengine.TurnEvent) {
	if t == nil {
		return
	}
	t.mu.Lock()
	if t.finished || t.statusReporter == nil {
		t.mu.Unlock()
		return
	}

	if event.Kind == agentengine.TurnEventActivityUpdate && event.Activity != nil &&
		event.Activity.Kind == string(activity.RuntimeEventReasoningSummary) {
		event.Kind = agentengine.TurnEventThoughtDelta
		event.Thought, _ = event.Activity.Payload.(string)
	}

	now := time.Now()
	request := apitypes.ParticipantWorkStatusPatchRequest{}
	switch event.Kind {
	case agentengine.TurnEventActivityUpdate:
		if event.Activity == nil {
			t.mu.Unlock()
			return
		}
		if event.Activity.Kind != modelcap.ContextUsageKind {
			reset := event.Activity.Kind == string(activity.RuntimeEventReasoningStarted) &&
				t.statusStage == apitypes.ParticipantWorkStageGeneratingReply
			if event.Activity.Kind == modelusage.Kind {
				if usage := modelusage.Decode(event.Activity.Payload); usage != nil && usage.Known && usage.Total > t.lastUsageTotal {
					t.lastUsageTotal = usage.Total
					reset = true
				}
			}
			if !reset || t.outputRate.last.IsZero() {
				t.mu.Unlock()
				return
			}
			t.outputRate.reset()
			break
		}
		raw, err := json.Marshal(event.Activity.Payload)
		var usage modelcap.ContextUsage
		if err != nil || json.Unmarshal(raw, &usage) != nil || !usage.Valid() {
			t.mu.Unlock()
			return
		}
		t.outputRate.setModel(usage.ModelID)
		if usage.Compacting {
			t.outputRate.reset()
		}
		request.ContextUsage = &usage
	case agentengine.TurnEventThoughtDelta:
		if event.Thought == "" || event.TextSnapshot || event.Recovered {
			t.mu.Unlock()
			return
		}
		changed := t.statusStage != apitypes.ParticipantWorkStageThinking
		if changed {
			t.outputRate.reset()
			t.thinking, t.truncated = "", false
		}
		t.thinking, t.truncated = appendThinkingTail(t.thinking, event.Thought, t.truncated)
		sampled := t.outputRate.observe(now, event.Thought)
		if strings.TrimSpace(t.thinking) == "" || (!changed && !sampled && now.Sub(t.lastThinking) < defaultThinkingUpdateEvery) {
			t.mu.Unlock()
			return
		}
		t.statusStage = apitypes.ParticipantWorkStageThinking
		t.lastThinking = now
	case agentengine.TurnEventToolCallStart:
		if t.statusStage == apitypes.ParticipantWorkStageRunningTool {
			t.mu.Unlock()
			return
		}
		t.outputRate.reset()
		t.statusStage = apitypes.ParticipantWorkStageRunningTool
	case agentengine.TurnEventTextDelta:
		if event.Text == "" || event.Recovered {
			t.mu.Unlock()
			return
		}
		changed := t.statusStage != apitypes.ParticipantWorkStageGeneratingReply
		if changed {
			t.outputRate.reset()
		}
		sampled := !event.TextSnapshot && t.outputRate.observe(now, event.Text)
		if !changed && !sampled {
			t.mu.Unlock()
			return
		}
		t.statusStage = apitypes.ParticipantWorkStageGeneratingReply
	case agentengine.TurnEventInteractionRequest:
		if t.outputRate.last.IsZero() || event.Interaction == nil || event.Interaction.Detached {
			t.mu.Unlock()
			return
		}
		t.outputRate.reset()
	default:
		t.mu.Unlock()
		return
	}

	request.Stage = t.statusStage
	request.Phase = apitypes.ParticipantWorkPhaseWorking
	switch request.Stage {
	case apitypes.ParticipantWorkStagePreparingReply:
		request.Phase = apitypes.ParticipantWorkPhaseThinking
	case apitypes.ParticipantWorkStageThinking:
		request.Phase = apitypes.ParticipantWorkPhaseThinking
		request.Thinking = &apitypes.ParticipantThinkingStatus{
			Format: apitypes.ParticipantThinkingFormatPlainText, Text: t.thinking, Truncated: t.truncated,
		}
	}
	if request.Stage == apitypes.ParticipantWorkStageGeneratingReply || request.Stage == apitypes.ParticipantWorkStageThinking {
		request.OutputTokensPerSecond = t.outputRate.rate
		request.OutputRateSampledAt = t.outputRate.at
	}
	t.statusSequence++
	request.Sequence = t.statusSequence
	request.Capabilities = append([]string(nil), t.capabilities...)
	reporter := t.statusReporter
	lease := t.lease
	t.mu.Unlock()

	if _, _, err := reporter.UpdateStatus(ctx, lease.ParticipantID, lease.LeaseID, request); err != nil {
		logWorkFailure("publish runtime status", lease, err)
	}
}

func appendThinkingTail(current, delta string, alreadyTruncated bool) (string, bool) {
	value := current + delta
	limit := worklease.MaxThinkingBytes
	if len(value) <= limit {
		return value, alreadyTruncated
	}
	start := len(value) - limit
	for start < len(value) && !utf8.RuneStart(value[start]) {
		start++
	}
	return value[start:], true
}

func renewWorkLease(
	ctx context.Context,
	done chan<- struct{},
	reporter worklease.ParticipantWorkReporter,
	active *activeWorkTurn,
	every time.Duration,
) {
	defer close(done)
	if every <= 0 || active == nil || reporter == nil {
		return
	}
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			lease := active.currentLease()
			if lease.LeaseID == "" {
				return
			}
			if _, err := worklease.RenewLease(ctx, reporter, lease); err != nil {
				logWorkFailure("renew", lease, err)
				if errors.Is(err, worklease.ErrClosed) {
					return
				}
				if errors.Is(err, worklease.ErrLeaseNotFound) {
					if !active.rotateLease(ctx, reporter, lease) {
						return
					}
				}
			}
		}
	}
}

// rotateLease replaces an expired/cleaned lease ID with a fresh one. The old
// ID is never revived at revision 1; clients see a new lease record and the
// controller remains registered against the same live turn throughout.
func (t *activeWorkTurn) rotateLease(
	ctx context.Context,
	reporter worklease.ParticipantWorkReporter,
	previous worklease.ParticipantWorkLease,
) bool {
	if t == nil || reporter == nil {
		return false
	}
	t.mu.Lock()
	if t.finished {
		t.mu.Unlock()
		return false
	}
	if t.lease.LeaseID != previous.LeaseID {
		t.mu.Unlock()
		return true
	}
	next := t.lease
	next.LeaseID = worklease.NewID()
	next.Capabilities = append([]string(nil), t.capabilities...)
	t.lease = next
	statusReporter := t.statusReporter
	t.mu.Unlock()

	if _, err := reporter.StartOrRenew(ctx, next); err != nil {
		logWorkFailure("start replacement", next, err)
		return !errors.Is(err, worklease.ErrClosed)
	}
	if statusReporter != nil {
		t.publishCurrentStatus(ctx, statusReporter, next)
	}
	t.mu.Lock()
	stopping := t.stopping
	t.mu.Unlock()
	if stopping {
		// A rotation replaces the lease ID that carried stop_requested. Mark
		// the replacement as stop-requested before the runtime finishes, so
		// Finish(stopped) still has an owning stop record. Read stopping again
		// after StartOrRenew: a stop may arrive while the replacement lease is
		// being created and must not be lost.
		if controller, ok := reporter.(worklease.ParticipantWorkController); ok {
			stopCtx, cancelStop := context.WithTimeout(context.WithoutCancel(ctx), defaultWorkFinishTimeout)
			defer cancelStop()
			if _, err := controller.RequestStop(stopCtx, next.ParticipantID, apitypes.ParticipantWorkStopRequest{
				LeaseID: next.LeaseID, RoomID: next.RoomID, RequestID: next.RequestID,
			}); err != nil {
				logWorkFailure("mark replacement stop", next, err)
			}
		}
	}
	return true
}

func (t *activeWorkTurn) currentLease() worklease.ParticipantWorkLease {
	if t == nil {
		return worklease.ParticipantWorkLease{}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.lease
}

func (t *activeWorkTurn) publishCurrentStatus(
	ctx context.Context,
	reporter worklease.ParticipantWorkStatusReporter,
	lease worklease.ParticipantWorkLease,
) {
	if t == nil || reporter == nil {
		return
	}
	t.mu.Lock()
	if t.finished || t.statusReporter == nil {
		t.mu.Unlock()
		return
	}
	request := apitypes.ParticipantWorkStatusPatchRequest{
		Phase: apitypes.ParticipantWorkPhaseWorking,
		Stage: t.statusStage,
	}
	if request.Stage == apitypes.ParticipantWorkStagePreparingReply {
		request.Phase = apitypes.ParticipantWorkPhaseThinking
	}
	if request.Stage == apitypes.ParticipantWorkStageThinking {
		request.Phase = apitypes.ParticipantWorkPhaseThinking
		request.Thinking = &apitypes.ParticipantThinkingStatus{
			Format:    apitypes.ParticipantThinkingFormatPlainText,
			Text:      t.thinking,
			Truncated: t.truncated,
		}
	}
	if request.Stage == apitypes.ParticipantWorkStageGeneratingReply || request.Stage == apitypes.ParticipantWorkStageThinking {
		request.OutputTokensPerSecond = t.outputRate.rate
		request.OutputRateSampledAt = t.outputRate.at
	}
	t.statusSequence++
	request.Sequence = t.statusSequence
	request.Capabilities = append([]string(nil), t.capabilities...)
	t.mu.Unlock()

	if _, _, err := reporter.UpdateStatus(ctx, lease.ParticipantID, lease.LeaseID, request); err != nil {
		logWorkFailure("republish runtime status", lease, err)
	}
}

func (t *activeWorkTurn) StopTurn(ctx context.Context, ref agentruntime.TurnRef) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if t == nil {
		return agentruntime.ErrTurnNotFound
	}
	t.mu.Lock()
	if t.finished || !sameWorkTurn(t.lease, ref) {
		t.mu.Unlock()
		return agentruntime.ErrTurnNotFound
	}
	t.stopping = true
	cancel := t.cancel
	stop := t.stop
	t.mu.Unlock()
	// Cancel the caller context first so a stop that races Engine admission
	// prevents dispatch. The exact Engine Cancel then waits for an admitted
	// Runtime turn to finish cleanup.
	if cancel != nil {
		cancel()
	}
	if stop != nil {
		return stop(ctx)
	}
	return nil
}

func (t *activeWorkTurn) TurnRefForRequest(roomID, requestID, threadRootID string) (agentruntime.TurnRef, bool) {
	if t == nil {
		return agentruntime.TurnRef{}, false
	}
	t.mu.Lock()
	finished := t.finished
	lease := t.lease
	t.mu.Unlock()
	if finished ||
		strings.TrimSpace(lease.RoomID) != strings.TrimSpace(roomID) ||
		strings.TrimSpace(lease.RequestID) != strings.TrimSpace(requestID) ||
		strings.TrimSpace(lease.ThreadRootID) != strings.TrimSpace(threadRootID) {
		return agentruntime.TurnRef{}, false
	}
	return agentruntime.TurnRef{
		ParticipantID: strings.TrimSpace(lease.ParticipantID),
		LeaseID:       strings.TrimSpace(lease.LeaseID),
		RoomID:        strings.TrimSpace(lease.RoomID),
		ThreadRootID:  strings.TrimSpace(lease.ThreadRootID),
		RequestID:     strings.TrimSpace(lease.RequestID),
	}, true
}

func (t *activeWorkTurn) finish() (bool, worklease.ParticipantWorkLease) {
	if t == nil {
		return false, worklease.ParticipantWorkLease{}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.finished = true
	return t.stopping, t.lease
}

func sameWorkTurn(lease worklease.ParticipantWorkLease, ref agentruntime.TurnRef) bool {
	return strings.TrimSpace(lease.ParticipantID) == strings.TrimSpace(ref.ParticipantID) &&
		strings.TrimSpace(lease.RoomID) == strings.TrimSpace(ref.RoomID) &&
		strings.TrimSpace(lease.ThreadRootID) == strings.TrimSpace(ref.ThreadRootID) &&
		strings.TrimSpace(lease.LeaseID) == strings.TrimSpace(ref.LeaseID) &&
		strings.TrimSpace(lease.RequestID) == strings.TrimSpace(ref.RequestID)
}

func logWorkFailure(action string, lease worklease.ParticipantWorkLease, err error) {
	if err == nil {
		return
	}
	slog.Warn("built-in IM participant work lease "+action+" failed",
		"participant_id", lease.ParticipantID,
		"room_id", lease.RoomID,
		"message_id", lease.RequestID,
		"lease_id", lease.LeaseID,
		"error", err,
	)
}
