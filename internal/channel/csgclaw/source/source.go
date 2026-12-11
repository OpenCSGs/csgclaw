// Package source connects built-in IM participant events to Binding-scoped
// ingress workers without using the legacy HTTP/SSE Codex bridge.
package source

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"csgclaw/internal/agentengine"
	"csgclaw/internal/apitypes"
	"csgclaw/internal/channel"
	"csgclaw/internal/channel/csgclaw/binding"
	"csgclaw/internal/channel/csgclaw/execution"
	"csgclaw/internal/channel/csgclaw/ingress"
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
	SubmitTracked(channel.Binding, channel.Event, func(error)) error
	Snapshot(channel.BindingID) (apitypes.ParticipantQueueSnapshot, bool)
	Withdraw(channel.BindingID, string) error
	Promote(channel.BindingID, string) error
	Close()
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
	poster         func(roomID, senderID, content string) error
	messages       messageDeleter
	journal        *deliveryJournal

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

// SetFailurePoster installs the room writer used to report turns that ended
// without a reply. Without it failures are only logged.
func (s *Source) SetFailurePoster(poster func(roomID, senderID, content string) error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.poster = poster
}

// SetDeliveryJournal points the source at a journal file. Entries left by a
// previous process are reported on the next Start instead of vanishing.
func (s *Source) SetDeliveryJournal(path string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.journal = newDeliveryJournal(path)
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
	s.recoverInterrupted()
	s.wg.Add(1)
	go s.followDesiredState(runCtx, lifecycleEvents)
	return nil
}

// recoverInterrupted reports messages that were mid-turn when the previous
// process stopped. They are not re-executed: the user may already have paid for
// that turn, so the honest move is to say it did not finish.
func (s *Source) recoverInterrupted() {
	s.mu.Lock()
	journal := s.journal
	s.mu.Unlock()
	if journal == nil {
		return
	}
	entries := journal.load()
	if len(entries) == 0 {
		return
	}
	slog.Warn("delivery journal found interrupted messages", "count", len(entries))
	for _, entry := range entries {
		// The participant table may not be hydrated yet when Start runs, so
		// prefer the recipient captured at hand-over time.
		userID := strings.TrimSpace(entry.RecipientUserID)
		if userID == "" {
			userID = s.participantUserID(entry.ParticipantID)
		}
		if userID == "" {
			slog.Warn("failure notice skipped: no recipient for interrupted event",
				"participant_id", entry.ParticipantID, "message_id", entry.Event.MessageID)
			continue
		}
		s.postFailure(userID, entry.Event.RoomID, entry.ParticipantID, "上次运行到一半时进程重启了，这条消息没有执行完，也没有产生回复。请重发一次。")
	}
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

// ParticipantQueue reports the messages a participant still has to run. A
// participant without a live subscription has no worker, which reads as an empty
// queue instead of an error: nothing can be waiting for it.
func (s *Source) ParticipantQueue(participantID string) (apitypes.ParticipantQueueSnapshot, bool) {
	bindingID, ok := s.bindingForParticipant(participantID)
	if !ok {
		return apitypes.ParticipantQueueSnapshot{
			ParticipantID: strings.TrimSpace(participantID),
			Running:       []apitypes.ParticipantQueueItem{},
			Items:         []apitypes.ParticipantQueueItem{},
		}, false
	}
	return s.workers.Snapshot(bindingID)
}

// WithdrawParticipantMessage removes a message that has not started yet.
func (s *Source) WithdrawParticipantMessage(participantID, messageID string) error {
	bindingID, ok := s.bindingForParticipant(participantID)
	if !ok {
		return ingress.ErrNotQueued
	}
	return s.workers.Withdraw(bindingID, messageID)
}

// messageDeleter is the transcript half of removing a waiting message. It lives
// behind a setter so the source keeps working when no IM service is wired.
type messageDeleter interface {
	CheckMessageDeletable(roomID, messageID, actorID string) error
	DeleteMessage(roomID, messageID, actorID string) (im.Room, im.Message, error)
}

// SetMessageDeleter wires the transcript store used by DeleteParticipantMessage.
func (s *Source) SetMessageDeleter(deleter messageDeleter) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.messages = deleter
}

func (s *Source) messageDeleter() messageDeleter {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.messages
}

// DeleteParticipantMessage takes a waiting message out of the queue and out of
// the transcript. Order matters: references are checked first so a message other
// things point at never leaves the queue, Withdraw is the only trustworthy
// "it has not started" gate, and the transcript delete runs last. If that last
// step fails the message is already out of the queue and stays in the room,
// which is the old withdraw behaviour, so the failure is reported, not undone.
func (s *Source) DeleteParticipantMessage(participantID, messageID string) (im.Message, error) {
	bindingID, ok := s.bindingForParticipant(participantID)
	if !ok {
		return im.Message{}, ingress.ErrNotQueued
	}
	deleter := s.messageDeleter()
	if deleter == nil {
		return im.Message{}, errors.New("message deletion is not configured")
	}
	snapshot, ok := s.workers.Snapshot(bindingID)
	if !ok {
		return im.Message{}, ingress.ErrNotQueued
	}
	roomID := ""
	for _, item := range snapshot.Items {
		if strings.TrimSpace(item.MessageID) == strings.TrimSpace(messageID) {
			roomID = strings.TrimSpace(item.RoomID)
			break
		}
	}
	if roomID == "" {
		return im.Message{}, ingress.ErrNotQueued
	}
	if err := deleter.CheckMessageDeletable(roomID, messageID, participantID); err != nil {
		return im.Message{}, err
	}
	if err := s.workers.Withdraw(bindingID, messageID); err != nil {
		return im.Message{}, err
	}
	_, message, err := deleter.DeleteMessage(roomID, messageID, participantID)
	if err != nil {
		return im.Message{}, err
	}
	return message, nil
}

// PromoteParticipantMessage moves a waiting message to the front of its queue.
func (s *Source) PromoteParticipantMessage(participantID, messageID string) error {
	bindingID, ok := s.bindingForParticipant(participantID)
	if !ok {
		return ingress.ErrNotQueued
	}
	return s.workers.Promote(bindingID, messageID)
}

func (s *Source) bindingForParticipant(participantID string) (channel.BindingID, bool) {
	participantID = strings.TrimSpace(participantID)
	if s == nil || participantID == "" {
		return "", false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for bindingID, subscription := range s.subscriptions {
		if subscription != nil && strings.TrimSpace(subscription.binding.ParticipantID) == participantID {
			return bindingID, true
		}
	}
	return "", false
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
			s.mu.Lock()
			journal := s.journal
			s.mu.Unlock()
			if journal != nil {
				journal.track(participantID, s.participantUserID(participantID), event)
			}
			if s.submitWithRetry(ctx, bindingID, event, func(err error) {
				s.completeDelivery(bindingID, participantID, event, err)
			}) {
				if event.TaskID != "" {
					slog.Info("room task notification accepted by binding", "turn_id", execution.SourceTurnID(channel.Binding{ID: string(bindingID)}, channel.Event{MessageID: event.MessageID}), "phase", "binding_ingress", "binding_id", bindingID, "participant_id", participantID, "room_id", event.RoomID, "task_id", event.TaskID, "attempt", event.TaskAttempt, "message_id", event.MessageID)
				}
				continue
			}
			// The source or this subscription stopped while the event was still
			// inflight. Preserve it for the next subscription instead of losing it.
			s.bridge.Requeue(participantID, event)
			return
		}
	}
}

// completeDelivery releases the upstream message only when its turn reached a
// terminal state. Acknowledging on submit (the previous behaviour) dropped
// messages whose turn never ran: the event was gone before the runtime could
// reject or retry it.
func (s *Source) completeDelivery(bindingID channel.BindingID, participantID string, event im.ParticipantEvent, err error) {
	s.mu.Lock()
	journal := s.journal
	s.mu.Unlock()
	settle := func() {
		if journal != nil {
			journal.clear(event.MessageID)
		}
	}
	switch {
	case err == nil:
		s.bridge.Ack(participantID, event.MessageID)
		settle()
	case errors.Is(err, context.Canceled):
		// The worker stopped while the event was inflight. Keep it for the next
		// subscription instead of counting it as handled.
		s.bridge.Requeue(participantID, event)
		slog.Info("built-in IM turn interrupted; event requeued",
			"binding_id", bindingID, "participant_id", participantID,
			"message_id", event.MessageID, "room_id", event.RoomID, "task_id", event.TaskID)
	default:
		// The turn ran (or was rejected for a final reason). Retrying here would
		// re-run model work, so acknowledge and tell the room what happened.
		s.bridge.Ack(participantID, event.MessageID)
		settle()
		s.reportFailure(participantID, event.RoomID, "这条消息没有跑完："+shortFailureReason(err)+"。可以重发一次，或让我重试。")
		slog.Warn("built-in IM turn failed; message acknowledged without retry",
			"binding_id", bindingID, "participant_id", participantID,
			"message_id", event.MessageID, "room_id", event.RoomID, "task_id", event.TaskID,
			"error", diagnostics.Redact(err.Error()))
	}
}

// reportFailure writes a visible notice into the room so a failed turn is not
// silent. Notices are marked as agent activity, which keeps them from waking
// other participants.
func (s *Source) reportFailure(participantID, roomID, detail string) {
	userID := s.participantUserID(participantID)
	if userID == "" {
		slog.Warn("failure notice skipped: participant has no user id", "participant_id", participantID)
		return
	}
	s.postFailure(userID, roomID, participantID, detail)
}

func (s *Source) postFailure(userID, roomID, participantID, detail string) {
	s.mu.Lock()
	poster := s.poster
	s.mu.Unlock()
	if poster == nil || roomID == "" || userID == "" {
		return
	}
	if err := poster(roomID, userID, "⚠️ "+detail); err != nil {
		slog.Warn("failure notice failed", "room_id", roomID, "participant_id", participantID, "error", err)
	}
}

func (s *Source) participantUserID(participantID string) string {
	if s.participants == nil {
		return ""
	}
	participantID = strings.TrimSpace(participantID)
	for _, item := range s.participants.List(participant.ListOptions{}) {
		if strings.TrimSpace(item.ID) == participantID {
			if userID := strings.TrimSpace(item.UserID); userID != "" {
				return userID
			}
			// Newer records leave UserID empty and only keep the channel
			// user ref; locally that ref is the id the IM service expects.
			if kind := strings.TrimSpace(item.ChannelUserKind); kind == "" || kind == "local_user_id" {
				return strings.TrimSpace(item.ChannelUserRef)
			}
			return ""
		}
	}
	return ""
}

// shortFailureReason keeps the notice readable without leaking a full upstream
// error payload into the room.
func shortFailureReason(err error) string {
	message := strings.TrimSpace(diagnostics.Redact(err.Error()))
	if message == "" {
		return "回合执行失败"
	}
	if runes := []rune(message); len(runes) > 160 {
		message = string(runes[:160]) + "…"
	}
	return message
}

func (s *Source) submitWithRetry(ctx context.Context, bindingID channel.BindingID, event im.ParticipantEvent, done func(error)) bool {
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
			if err := s.workers.SubmitTracked(value, botEvent(value, event), done); err == nil {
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
