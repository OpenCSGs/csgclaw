// Package source connects built-in IM participant events to Binding-scoped
// ingress workers without using the legacy HTTP/SSE Codex bridge.
package source

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"csgclaw/internal/agentengine"
	"csgclaw/internal/apitypes"
	"csgclaw/internal/channel"
	"csgclaw/internal/channel/csgclaw/binding"
	"csgclaw/internal/channel/csgclaw/execution"
	"csgclaw/internal/diagnostics"
	"csgclaw/internal/im"
	"csgclaw/internal/participant"
	agentruntime "csgclaw/internal/runtime"
)

const (
	defaultReconcileInterval = 30 * time.Second
	defaultRetryInitial      = 50 * time.Millisecond
	defaultRetryMax          = time.Second
)

type participantProvider interface {
	List(participant.ListOptions) []apitypes.Participant
}

type agentProvider interface {
	Get(context.Context, string, agentengine.AgentGetOptions) (agentengine.Agent, error)
}

type workerManager interface {
	Ensure(channel.Binding) error
	Stop(channel.BindingID)
	Submit(channel.Binding, channel.Event) error
	Steer(channel.Binding, channel.Event) (<-chan error, error)
	Close()
}

// workerQueue is optional so existing test doubles only need the lifecycle
// methods they exercise. The production binding manager implements it.
type workerQueue interface {
	Snapshot(context.Context, channel.BindingID, string, string) ([]channel.QueueItem, error)
	Reserve(context.Context, channel.BindingID, string, string, string) (channel.QueueItem, error)
	CommitWithdraw(context.Context, channel.BindingID, string, string) error
	CancelWithdraw(context.Context, channel.BindingID, string) error
	Promote(context.Context, channel.BindingID, string) error
}

// Source owns the in-process event subscriptions for built-in IM bindings.
// The subscription lifetime follows the Binding, not the Agent runtime.
type Source struct {
	bridge         *im.ParticipantBridge
	bus            *im.Bus
	participants   participantProvider
	agents         agentProvider
	workers        workerManager
	reconcileEvery time.Duration
	retryInitial   time.Duration
	retryMax       time.Duration

	reconcileMu   sync.Mutex
	mu            sync.Mutex
	cancel        context.CancelFunc
	cancelBus     func()
	subscriptions map[channel.BindingID]*subscription
	wg            sync.WaitGroup
}

type subscription struct {
	binding channel.Binding
	cancel  func()
}

func New(
	bridge *im.ParticipantBridge,
	bus *im.Bus,
	participants participantProvider,
	agents agentProvider,
	workers *binding.Manager,
) (*Source, error) {
	return newSource(bridge, bus, participants, agents, workers)
}

func newSource(
	bridge *im.ParticipantBridge,
	bus *im.Bus,
	participants participantProvider,
	agents agentProvider,
	workers workerManager,
) (*Source, error) {
	if bridge == nil {
		return nil, fmt.Errorf("participant event bridge is required")
	}
	if participants == nil {
		return nil, fmt.Errorf("participant provider is required")
	}
	if agents == nil {
		return nil, fmt.Errorf("agent provider is required")
	}
	if workers == nil {
		return nil, fmt.Errorf("binding worker manager is required")
	}
	return &Source{
		bridge:         bridge,
		bus:            bus,
		participants:   participants,
		agents:         agents,
		workers:        workers,
		reconcileEvery: defaultReconcileInterval,
		retryInitial:   defaultRetryInitial,
		retryMax:       defaultRetryMax,
		subscriptions:  make(map[channel.BindingID]*subscription),
	}, nil
}

// SteerParticipant routes mid-turn guidance to the binding worker that owns the
// participant. It returns ErrNoActiveTurn when the agent is not actually
// executing, so the HTTP layer can tell the user to queue instead.
func (s *Source) SteerParticipant(participantID string, event channel.Event) (<-chan error, error) {
	if s == nil {
		return nil, fmt.Errorf("built-in IM source is not configured")
	}
	participantID = strings.TrimSpace(participantID)
	if participantID == "" {
		return nil, fmt.Errorf("participant id is required")
	}
	s.mu.Lock()
	var binding channel.Binding
	found := false
	for _, sub := range s.subscriptions {
		if sub != nil && sub.binding.ParticipantID == participantID {
			binding = sub.binding
			found = true
			break
		}
	}
	s.mu.Unlock()
	if !found {
		return nil, fmt.Errorf("participant %q is not bound", participantID)
	}
	return s.workers.Steer(binding, event)
}

// Start ensures workers and event subscriptions for persisted host-runtime bindings,
// then follows Participant events and periodically reconciles Agent eligibility.
func (s *Source) Start(ctx context.Context) error {
	if s == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	s.mu.Lock()
	if s.cancel != nil {
		s.mu.Unlock()
		return nil
	}
	runCtx, cancel := context.WithCancel(ctx)
	var lifecycleEvents <-chan im.Event
	if s.bus != nil {
		lifecycleEvents, s.cancelBus = s.bus.Subscribe()
	}
	s.cancel = cancel
	s.mu.Unlock()

	if err := s.Reconcile(runCtx); err != nil {
		s.Close()
		return err
	}
	s.wg.Add(1)
	go s.followDesiredState(runCtx, lifecycleEvents)
	return nil
}

func (s *Source) Close() {
	if s == nil {
		return
	}
	s.mu.Lock()
	cancel := s.cancel
	s.cancel = nil
	cancelBus := s.cancelBus
	s.cancelBus = nil
	subscriptions := make([]*subscription, 0, len(s.subscriptions))
	for id, sub := range s.subscriptions {
		subscriptions = append(subscriptions, sub)
		delete(s.subscriptions, id)
	}
	s.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if cancelBus != nil {
		cancelBus()
	}
	for _, sub := range subscriptions {
		if sub != nil && sub.cancel != nil {
			sub.cancel()
		}
	}
	s.wg.Wait()
	if s.workers != nil {
		s.workers.Close()
	}
}

func (s *Source) followDesiredState(ctx context.Context, events <-chan im.Event) {
	defer s.wg.Done()
	interval := s.reconcileEvery
	if interval <= 0 {
		interval = defaultReconcileInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := s.Reconcile(ctx); err != nil && ctx.Err() == nil {
				slog.Warn("reconcile built-in IM bindings failed", "error", err)
			}
		case event, ok := <-events:
			if !ok {
				events = nil
				continue
			}
			if event.Participant == nil || !strings.EqualFold(strings.TrimSpace(event.Participant.Channel), participant.ChannelCSGClaw) {
				continue
			}
			switch event.Type {
			case im.EventTypeParticipantCreated, im.EventTypeParticipantUpdated, im.EventTypeParticipantDeleted:
				if err := s.Reconcile(ctx); err != nil && ctx.Err() == nil {
					slog.Warn("refresh built-in IM bindings failed", "participant_id", event.Participant.ID, "error", err)
				}
			}
		}
	}
}

// Reconcile makes subscriptions and Binding workers match the authoritative
// Participant + Agent snapshot. This repairs missed bus events and Agent
// runtime/profile changes that do not emit Participant events.
func (s *Source) Reconcile(ctx context.Context) error {
	if s == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	s.reconcileMu.Lock()
	defer s.reconcileMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}

	desired := make(map[channel.BindingID]channel.Binding)
	for _, item := range s.participants.List(participant.ListOptions{
		Channel: participant.ChannelCSGClaw,
		Type:    participant.TypeAgent,
	}) {
		value, ok := s.binding(ctx, item)
		if !ok {
			continue
		}
		desired[value.StableID()] = value
	}

	var outErr error
	for _, value := range desired {
		if err := s.ensureBinding(ctx, value); err != nil {
			outErr = errors.Join(outErr, err)
		}
	}

	s.mu.Lock()
	stale := make([]channel.BindingID, 0)
	for id := range s.subscriptions {
		if _, ok := desired[id]; !ok {
			stale = append(stale, id)
		}
	}
	s.mu.Unlock()
	for _, id := range stale {
		s.stop(id)
	}
	return outErr
}

func (s *Source) ensureBinding(ctx context.Context, value channel.Binding) error {
	if err := s.workers.Ensure(value); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		s.workers.Stop(value.StableID())
		return err
	}

	bindingID := value.StableID()
	s.mu.Lock()
	if s.cancel == nil {
		s.mu.Unlock()
		s.workers.Stop(bindingID)
		return context.Canceled
	}
	if existing := s.subscriptions[bindingID]; existing != nil {
		existing.binding = value
		s.mu.Unlock()
		return nil
	}
	events, cancel := s.bridge.Subscribe(value.ParticipantID)
	s.subscriptions[bindingID] = &subscription{binding: value, cancel: cancel}
	s.wg.Add(1)
	s.mu.Unlock()
	go s.forward(ctx, bindingID, value.ParticipantID, events)
	return nil
}

func (s *Source) stop(bindingID channel.BindingID) {
	bindingID = channel.BindingID(strings.TrimSpace(string(bindingID)))
	if bindingID == "" {
		return
	}
	s.mu.Lock()
	sub := s.subscriptions[bindingID]
	delete(s.subscriptions, bindingID)
	s.mu.Unlock()
	if sub != nil && sub.cancel != nil {
		sub.cancel()
	}
	s.workers.Stop(bindingID)
}

// SnapshotQueue returns the participant's binding backlog. The participant ID
// is the stable binding ID for built-in IM workers.
func (s *Source) SnapshotQueue(ctx context.Context, participantID, roomID, threadRootID string) ([]channel.QueueItem, error) {
	if s == nil {
		return nil, fmt.Errorf("%w: built-in IM source is not configured", channel.ErrQueueUnavailable)
	}
	queue, ok := s.workers.(workerQueue)
	if !ok {
		return nil, fmt.Errorf("%w: built-in IM queue controls are not configured", channel.ErrQueueUnavailable)
	}
	participantID = strings.TrimSpace(participantID)
	roomID = strings.TrimSpace(roomID)
	threadRootID = strings.TrimSpace(threadRootID)
	if participantID == "" {
		return nil, fmt.Errorf("participant id is required")
	}
	items, err := queue.Snapshot(ctx, channel.BindingID(participantID), roomID, threadRootID)
	if err != nil {
		return nil, err
	}
	// The binding worker only knows events it admitted. The bridge can still
	// hold a short, ordered backlog while its subscriber channel is full; show
	// those entries as read-only so capacity and order match what the user can
	// actually send next. Deduplicate by message id in case an event moved into
	// the worker between the two reads.
	seen := make(map[string]struct{}, len(items))
	for _, item := range items {
		seen[item.ID] = struct{}{}
	}
	for _, event := range s.bridge.PendingEvents(participantID) {
		if event.RoomID != roomID || event.ThreadRootID != threadRootID {
			continue
		}
		if _, ok := seen[event.MessageID]; ok {
			continue
		}
		seen[event.MessageID] = struct{}{}
		items = append(items, queueItemFromBridgeEvent(event))
	}
	return items, nil
}

func queueItemFromBridgeEvent(event im.ParticipantEvent) channel.QueueItem {
	createdAt := time.Time{}
	if millis, err := strconv.ParseInt(strings.TrimSpace(event.Timestamp), 10, 64); err == nil {
		createdAt = time.UnixMilli(millis).UTC()
	}
	return channel.QueueItem{
		ID:                event.MessageID,
		RoomID:            event.RoomID,
		ThreadRootID:      event.ThreadRootID,
		SenderID:          event.SenderID,
		Locale:            event.Locale,
		State:             "queued",
		Text:              event.Text,
		Attachments:       event.Attachments,
		Mentions:          event.Mentions,
		ResourceSelection: event.ResourceSelection,
		CreatedAt:         createdAt,
		ReadOnly:          true,
	}
}

// ReserveQueueItem holds one waiting event while its room message is deleted.
func (s *Source) ReserveQueueItem(ctx context.Context, participantID, roomID, threadRootID, messageID string) (channel.QueueItem, error) {
	if s == nil {
		return channel.QueueItem{}, fmt.Errorf("%w: built-in IM source is not configured", channel.ErrQueueUnavailable)
	}
	queue, ok := s.workers.(workerQueue)
	if !ok {
		return channel.QueueItem{}, fmt.Errorf("%w: built-in IM queue controls are not configured", channel.ErrQueueUnavailable)
	}
	participantID = strings.TrimSpace(participantID)
	roomID = strings.TrimSpace(roomID)
	threadRootID = strings.TrimSpace(threadRootID)
	messageID = strings.TrimSpace(messageID)
	if participantID == "" || messageID == "" {
		return channel.QueueItem{}, fmt.Errorf("participant id and message id are required")
	}
	return queue.Reserve(ctx, channel.BindingID(participantID), roomID, threadRootID, messageID)
}

func (s *Source) CommitQueueWithdraw(ctx context.Context, participantID, messageID, outcome string) error {
	queue, ok := s.workers.(workerQueue)
	if !ok {
		return fmt.Errorf("%w: built-in IM queue controls are not configured", channel.ErrQueueUnavailable)
	}
	return queue.CommitWithdraw(ctx, channel.BindingID(strings.TrimSpace(participantID)), strings.TrimSpace(messageID), outcome)
}

func (s *Source) CancelQueueWithdraw(ctx context.Context, participantID, messageID string) error {
	queue, ok := s.workers.(workerQueue)
	if !ok {
		return fmt.Errorf("%w: built-in IM queue controls are not configured", channel.ErrQueueUnavailable)
	}
	return queue.CancelWithdraw(ctx, channel.BindingID(strings.TrimSpace(participantID)), strings.TrimSpace(messageID))
}

func (s *Source) PromoteQueueItem(ctx context.Context, participantID, messageID string) error {
	queue, ok := s.workers.(workerQueue)
	if !ok {
		return fmt.Errorf("%w: built-in IM queue controls are not configured", channel.ErrQueueUnavailable)
	}
	return queue.Promote(ctx, channel.BindingID(strings.TrimSpace(participantID)), strings.TrimSpace(messageID))
}

func (s *Source) forward(ctx context.Context, bindingID channel.BindingID, participantID string, events <-chan im.ParticipantEvent) {
	defer s.wg.Done()
	for {
		select {
		case <-ctx.Done():
			return
		case event, ok := <-events:
			if !ok {
				return
			}
			if s.submitWithRetry(ctx, bindingID, event) {
				if event.TaskID != "" {
					slog.Info("room task notification accepted by binding", "turn_id", execution.SourceTurnID(channel.Binding{ID: string(bindingID)}, channel.Event{MessageID: event.MessageID}), "phase", "binding_ingress", "binding_id", bindingID, "participant_id", participantID, "room_id", event.RoomID, "task_id", event.TaskID, "attempt", event.TaskAttempt, "message_id", event.MessageID)
				}
				s.bridge.Ack(participantID, event.MessageID)
				continue
			}
			// The source or this subscription stopped while the event was still
			// inflight. Preserve it for the next subscription instead of losing it.
			s.bridge.Requeue(participantID, event)
			return
		}
	}
}

func (s *Source) submitWithRetry(ctx context.Context, bindingID channel.BindingID, event im.ParticipantEvent) bool {
	delay := s.retryInitial
	if delay <= 0 {
		delay = defaultRetryInitial
	}
	maxDelay := s.retryMax
	if maxDelay < delay {
		maxDelay = defaultRetryMax
	}
	for {
		if !s.hasSubscription(bindingID) {
			return false
		}
		value, ok := s.currentBinding(ctx, bindingID)
		if ok {
			if err := s.workers.Submit(value, botEvent(value, event)); err == nil {
				return true
			} else if errors.Is(err, channel.ErrQueueItemStale) {
				// The pending row was deleted while this event was buffered.
				// Retrying can only replay a ghost turn, so let the caller Ack it.
				slog.Info("dropped stale built-in IM event",
					"binding_id", bindingID,
					"message_id", event.MessageID,
					"phase", "binding_ingress",
					"participant_id", value.ParticipantID,
					"room_id", event.RoomID,
				)
				return true
			} else {
				slog.Warn("submit built-in IM event failed; retrying",
					"turn_id", execution.SourceTurnID(value, botEvent(value, event)),
					"binding_id", bindingID,
					"message_id", event.MessageID,
					"phase", "binding_ingress", "participant_id", value.ParticipantID, "agent_id", value.AgentID, "room_id", event.RoomID, "task_id", event.TaskID, "attempt", event.TaskAttempt,
					"retry_in", delay,
					"error", diagnostics.Redact(err.Error()),
				)
			}
		} else {
			slog.Warn("built-in IM binding temporarily unavailable; retrying",
				"turn_id", execution.SourceTurnID(channel.Binding{ID: string(bindingID)}, channel.Event{MessageID: event.MessageID}),
				"binding_id", bindingID,
				"message_id", event.MessageID,
				"phase", "binding_resolution", "room_id", event.RoomID, "task_id", event.TaskID, "attempt", event.TaskAttempt,
				"retry_in", delay,
			)
		}

		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return false
		case <-timer.C:
		}
		if delay < maxDelay {
			delay *= 2
			if delay > maxDelay {
				delay = maxDelay
			}
		}
	}
}

func (s *Source) hasSubscription(bindingID channel.BindingID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.subscriptions[bindingID] != nil
}

func (s *Source) currentBinding(ctx context.Context, bindingID channel.BindingID) (channel.Binding, bool) {
	s.mu.Lock()
	sub := s.subscriptions[bindingID]
	var value channel.Binding
	if sub != nil {
		value = sub.binding
	}
	s.mu.Unlock()
	if sub == nil {
		return channel.Binding{}, false
	}
	selected, err := s.agents.Get(ctx, value.AgentID, agentengine.AgentGetOptions{})
	if err != nil || !usesHostRuntime(selected) {
		return channel.Binding{}, false
	}
	return value, true
}

func (s *Source) binding(ctx context.Context, item apitypes.Participant) (channel.Binding, bool) {
	if !strings.EqualFold(strings.TrimSpace(item.Channel), participant.ChannelCSGClaw) ||
		!strings.EqualFold(strings.TrimSpace(item.Type), participant.TypeAgent) {
		return channel.Binding{}, false
	}
	participantID := strings.TrimSpace(item.ID)
	agentID := strings.TrimSpace(item.AgentID)
	if participantID == "" || agentID == "" {
		return channel.Binding{}, false
	}
	selected, err := s.agents.Get(ctx, agentID, agentengine.AgentGetOptions{})
	if err != nil || !usesHostRuntime(selected) {
		return channel.Binding{}, false
	}
	return channel.Binding{
		ID:            participantID,
		Channel:       channel.ChannelCSGClaw,
		ParticipantID: participantID,
		AgentID:       agentID,
		Enabled:       true,
	}, true
}

func usesHostRuntime(selected agentengine.Agent) bool {
	return (agentruntime.RuntimeConfig{
		Name:      selected.Spec.Runtime.Adapter,
		Sandboxed: selected.Spec.Runtime.Sandboxed,
	}).IsHostRuntime()
}

func botEvent(value channel.Binding, event im.ParticipantEvent) channel.Event {
	return channel.Event{
		DirectFiles:       event.DirectFiles,
		OnStarted:         event.OnStarted,
		OnDropped:         event.OnDropped,
		NotificationOnly:  event.NotificationOnly,
		Sender:            &channel.ActorRef{ID: event.Sender.ID, DisplayName: event.Sender.DisplayName, Role: event.Sender.Role, IsBot: event.Sender.Role == "worker" || event.Sender.Role == "manager" || event.Sender.Role == "agent"},
		ResourceSelection: event.ResourceSelection.Clone(),
		RoomManager:       event.RoomManager,
		MemoryUserID:      event.MemoryUserID,
		MemoryText:        event.MemoryText,
		TaskAttempt:       event.TaskAttempt,
		TaskID:            strings.TrimSpace(event.TaskID),
		Channel:           string(channel.ChannelCSGClaw),
		ParticipantID:     value.ParticipantID,
		MessageID:         strings.TrimSpace(event.MessageID),
		RoomID:            strings.TrimSpace(event.RoomID),
		Locale:            strings.TrimSpace(event.Locale),
		ChatType:          strings.TrimSpace(event.ChatType),
		Text:              event.Text,
		Attachments:       append([]channel.MessageAttachment(nil), event.Attachments...),
		Mentions:          append([]string(nil), event.Mentions...),
		Mentioned:         event.Mentioned,
		ThreadRootID:      strings.TrimSpace(event.ThreadRootID),
		ThreadContext:     botThreadContext(event.ThreadContext),
	}
}

func botThreadContext(value *im.ParticipantThreadContext) *channel.ThreadContext {
	if value == nil {
		return nil
	}
	out := &channel.ThreadContext{
		RootMessageID: strings.TrimSpace(value.RootMessageID),
		Summary: channel.ThreadContextSummary{
			RootExcerpt:  value.Summary.RootExcerpt,
			MessageCount: value.Summary.MessageCount,
			BeforeCount:  value.Summary.BeforeCount,
			AfterCount:   value.Summary.AfterCount,
		},
	}
	for _, message := range value.Context {
		createdAt := ""
		if !message.CreatedAt.IsZero() {
			createdAt = message.CreatedAt.UTC().Format("2006-01-02T15:04:05.000Z07:00")
		}
		out.Context = append(out.Context, channel.ThreadContextMessage{
			ResourceSelection: apitypes.ResourceSelectionFromMetadata(message.Metadata),
			ID:                message.ID,
			SenderID:          message.SenderID,
			Content:           message.Content,
			CreatedAt:         createdAt,
			Attachments:       append([]channel.MessageAttachment(nil), message.Attachments...),
		})
	}
	return out
}
