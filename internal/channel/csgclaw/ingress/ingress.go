package ingress

import (
	"context"
	"csgclaw/internal/diagnostics"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"csgclaw/internal/agentengine"
	"csgclaw/internal/agentengine/contract"
	"csgclaw/internal/channel"
	"csgclaw/internal/channel/csgclaw/conv"
	"csgclaw/internal/channel/csgclaw/execution"
	"csgclaw/internal/channel/csgclaw/state"
)

const (
	defaultQueueSize        = 32
	defaultSeenWindow       = 256
	defaultConcurrentScopes = 8
	// A handler can die after Reserve but before Commit/Cancel (panic, process
	// shutdown edge). Release the hold eventually instead of blocking every
	// later message in that conversation forever.
	defaultQueueHoldTimeout = 2 * time.Minute
)

// workerAdapter is the narrow Agent Engine surface the ingress loop needs.
// Keeping it behind an interface lets the run loop be tested with a blocking
// adapter without changing production wiring.
type workerAdapter interface {
	BeginDiagnostics(channel.Binding, channel.Event) *diagnostics.Record
	WithUnreadSignal(context.Context, channel.Binding, channel.Event, <-chan struct{}) context.Context
	// WithTurnInputs carries the unread signal and steer guidance into one turn.
	// The queue half narrowed this interface to what a Worker uses; the steer
	// half needs the wider entry point, so it grows here instead of the Worker
	// reaching for the concrete adapter.
	WithTurnInputs(
		context.Context,
		channel.Binding,
		channel.Event,
		<-chan struct{},
		func(uint64) (uint64, string),
		func(uint64, error),
	) context.Context
	Handle(context.Context, channel.Binding, channel.Event) (channel.Outcome, error)
}

// Worker is a Binding-scoped source buffer. It dedupes source events, preserves
// source order within one Conversation, and lets independent Conversations run
// concurrently. Agent Engine remains the final owner of Turn admission.
type Worker struct {
	adapter workerAdapter
	binding channel.Binding
	queue   chan queuedEvent
	// messageExists distinguishes an interrupted delete from an interrupted
	// dispatch when a stale reservation expires.
	messageExists func(roomID, messageID string) bool
	// snapshot and control are served by the run goroutine, which is the only
	// owner of pending. API readers never mutate the queue directly.
	snapshot chan queueSnapshotRequest
	control  chan queueControl
	retry    chan queuedEvent
	// retryDelay is the first backoff for an outbox row that could not be made
	// visible. Tests shorten it; production uses the two-second default.
	retryDelay time.Duration
	cancel     context.CancelFunc
	done       chan struct{}

	mu            sync.Mutex
	stopped       bool
	queued        map[string]struct{}
	notifications map[agentengine.ConversationKey]string
	latest        map[string]string
	seen          *state.SeenWindow
	processing    map[string]struct{}
	active        map[agentengine.ConversationKey]map[string]activeEvent
	generation    map[agentengine.ConversationKey]uint64
}

type activeEvent struct {
	cancel context.CancelFunc
	unread chan struct{}
	steer  *steerQueue
	event  channel.Event
}

// ErrNoActiveTurn means the participant is not executing a turn that can
// accept mid-turn guidance. Callers must fall back to the normal queue.
var ErrNoActiveTurn = contract.ErrNoActiveTurn

// ErrTurnNotSteerable means the running turn itself cannot accept guidance
// (for example a Codex compaction turn). It is not a retryable transport error.
var ErrTurnNotSteerable = contract.ErrTurnNotSteerable

// ErrSteerUncertain means the runtime did not confirm whether it accepted the
// guidance. Callers must report an unknown outcome instead of retrying blindly.
var ErrSteerUncertain = contract.ErrSteerUncertain

// ErrSteerUnsupported means the runtime has no turn/steer RPC. The guidance was
// not delivered; callers must fall back to the normal send/queue path.
var ErrSteerUnsupported = contract.ErrSteerUnsupported

// ErrStaleTurn means the caller named a turn that no longer owns this
// conversation scope. Nothing was sent; callers must fall back to the normal
// send path so the guidance is queued for the turn that is running now.
var ErrStaleTurn = contract.ErrStaleTurn

type steerEntry struct {
	seq  uint64
	text string
	done chan error
}

type steerQueue struct {
	mu      sync.Mutex
	seq     uint64
	entries []steerEntry
	closed  error
	once    sync.Once
}

func newSteerQueue() *steerQueue {
	return &steerQueue{}
}

func (q *steerQueue) push(text string) (uint64, <-chan error) {
	done := make(chan error, 1)
	if q == nil {
		done <- ErrNoActiveTurn
		return 0, done
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed != nil {
		done <- q.closed
		return q.seq, done
	}
	q.seq++
	q.entries = append(q.entries, steerEntry{seq: q.seq, text: text, done: done})
	return q.seq, done
}

func (q *steerQueue) latest(after uint64) (uint64, string) {
	if q == nil {
		return 0, ""
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.entries) == 0 {
		return q.seq, ""
	}
	texts := make([]string, 0, len(q.entries))
	through := after
	for _, entry := range q.entries {
		if entry.seq <= after || entry.text == "" {
			continue
		}
		texts = append(texts, entry.text)
		through = entry.seq
	}
	if len(texts) == 0 {
		return through, ""
	}
	return through, strings.Join(texts, "\n\n")
}

func (q *steerQueue) ack(through uint64, err error) {
	if q == nil {
		return
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	kept := q.entries[:0]
	for _, entry := range q.entries {
		// Only entries included in the request that just completed may be
		// acknowledged. A steer pushed while the request was in flight has a
		// higher sequence and must stay pending for the next flush.
		if entry.seq <= through {
			ackErr := err
			if ackErr == nil && through == 0 {
				kept = append(kept, entry)
				continue
			}
			entry.done <- ackErr
			close(entry.done)
			continue
		}
		kept = append(kept, entry)
	}
	q.entries = kept
}

func (q *steerQueue) close(err error) {
	if q == nil {
		return
	}
	q.once.Do(func() {
		q.mu.Lock()
		defer q.mu.Unlock()
		q.closed = err
		for _, entry := range q.entries {
			entry.done <- err
			close(entry.done)
		}
		q.entries = nil
	})
}

type queuedEvent struct {
	diagnostic      *diagnostics.Record
	event           channel.Event
	dedupeKey       string
	conversationKey agentengine.ConversationKey
	generation      uint64
	createdAt       time.Time
	startedAt       time.Time
	heldAt          time.Time
	held            bool
	priority        bool
	deliveryAttempt int
}

type queueControlAction int

const (
	queueReserve queueControlAction = iota
	queueCommit
	queueCancel
	queuePromote
)

type queueControl struct {
	action       queueControlAction
	messageID    string
	roomID       string
	threadRootID string
	outcome      string
	reply        chan queueControlResult
}

type queueControlResult struct {
	item channel.QueueItem
	err  error
}

type queueSnapshotRequest struct {
	roomID       string
	threadRootID string
	reply        chan []channel.QueueItem
}

func NewWorker(adapter *execution.Adapter, binding channel.Binding, opts ...WorkerOption) (*Worker, error) {
	if adapter == nil {
		return nil, fmt.Errorf("built-in IM adapter is required")
	}
	if binding.StableID() == "" || strings.TrimSpace(binding.AgentID) == "" {
		return nil, fmt.Errorf("binding id and agent id are required")
	}
	return newWorker(adapter, binding, opts...), nil
}

type WorkerOption func(*Worker)

// WithMessageExists lets stale-reservation recovery tell an already-deleted
// room message from one whose dispatch never started.
func WithMessageExists(check func(roomID, messageID string) bool) WorkerOption {
	return func(w *Worker) {
		if w != nil {
			w.messageExists = check
		}
	}
}

func newWorker(adapter workerAdapter, binding channel.Binding, opts ...WorkerOption) *Worker {
	ctx, cancel := context.WithCancel(context.Background())
	w := &Worker{
		adapter:       adapter,
		binding:       binding,
		queue:         make(chan queuedEvent, defaultQueueSize),
		snapshot:      make(chan queueSnapshotRequest),
		control:       make(chan queueControl),
		retry:         make(chan queuedEvent, defaultQueueSize),
		queued:        make(map[string]struct{}),
		notifications: make(map[agentengine.ConversationKey]string),
		latest:        make(map[string]string),
		seen:          state.NewSeenWindow(defaultSeenWindow),
		processing:    make(map[string]struct{}),
		active:        make(map[agentengine.ConversationKey]map[string]activeEvent),
		generation:    make(map[agentengine.ConversationKey]uint64),
		cancel:        cancel,
		done:          make(chan struct{}),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(w)
		}
	}
	go w.run(ctx)
	return w
}

func (w *Worker) SameBinding(binding channel.Binding) bool {
	if w == nil {
		return false
	}
	return w.binding.AgentID == strings.TrimSpace(binding.AgentID) &&
		w.binding.ParticipantID == strings.TrimSpace(binding.ParticipantID)
}

func (w *Worker) Submit(event channel.Event) error {
	if w == nil {
		return fmt.Errorf("binding worker is not running")
	}
	item, accepted, err := w.acceptAndEnqueue(event)
	if err != nil {
		return err
	}
	if !accepted {
		return nil
	}
	// A reset must interrupt the current context before it can reach the
	// conversation-aware ingress scheduler. Waiting for handle to return would
	// otherwise leave /new stuck behind the turn that it is supposed to stop.
	if execution.Classify(event) == "reset" {
		w.cancelConversation(item.conversationKey)
	}
	return nil
}

// Steer inserts user guidance into the turn that is already running for the
// event's conversation scope. It never creates a second turn and never falls
// back to the queue: callers must use the normal send path when no turn is
// active. The returned channel receives the runtime's acceptance result.
//
// event.MessageID names the turn the caller observed — the message that started
// it. The worker compares it against the event it recorded for the active turn
// under the same lock that picks the target, so guidance cannot land in a turn
// the caller never saw. An empty id keeps the older scope-only behaviour.
func (w *Worker) Steer(event channel.Event) (<-chan error, error) {
	if w == nil {
		return nil, fmt.Errorf("binding worker is not running")
	}
	text := strings.TrimSpace(event.Text)
	if text == "" {
		return nil, fmt.Errorf("steer text is required")
	}
	expected := strings.TrimSpace(event.MessageID)
	key, err := conv.ConversationKey(w.binding, event)
	if err != nil {
		return nil, err
	}
	w.mu.Lock()
	var active activeEvent
	candidates := 0
	for _, turn := range w.active[key] {
		if turn.steer == nil {
			continue
		}
		if expected != "" && strings.TrimSpace(turn.event.MessageID) != expected {
			continue
		}
		candidates++
		if candidates == 1 {
			active = turn
		}
	}
	if candidates == 0 || active.steer == nil {
		w.mu.Unlock()
		// With an expected source the caller is asking for one specific turn.
		// Not finding it means that turn ended or was replaced, which the caller
		// must distinguish from "this scope has no turn at all".
		if expected != "" {
			return nil, ErrStaleTurn
		}
		return nil, ErrNoActiveTurn
	}
	if candidates > 1 {
		w.mu.Unlock()
		// More than one turn owns this conversation scope, so the guidance has
		// no single target. Reject instead of steering an arbitrary turn.
		return nil, ErrTurnNotSteerable
	}
	_, done := active.steer.push(text)
	w.mu.Unlock()
	signalUnread(active)
	return done, nil
}

func (w *Worker) Close(ctx context.Context) error {
	if w == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	w.mu.Lock()
	if !w.stopped {
		w.stopped = true
		w.cancel()
		for _, turns := range w.active {
			for _, turn := range turns {
				turn.cancel()
			}
		}
		w.active = make(map[agentengine.ConversationKey]map[string]activeEvent)
	}
	w.mu.Unlock()
	select {
	case <-w.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// IsCurrent reports whether sourceMessageID is still the newest accepted
// source for one Conversation. Detached interactions use this to avoid
// resuming an older workflow after a newer message has already been queued.
func (w *Worker) IsCurrent(key agentengine.ConversationKey, sourceMessageID string) bool {
	if w == nil {
		return false
	}
	scope := strings.TrimSpace(string(key))
	sourceMessageID = strings.TrimSpace(sourceMessageID)
	if scope == "" || sourceMessageID == "" {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return strings.TrimSpace(w.latest[scope]) == sourceMessageID
}

// ContinuationStatus distinguishes an unknown source after restart from a
// source superseded by a newer event in this process.
func (w *Worker) ContinuationStatus(key agentengine.ConversationKey, sourceMessageID string) (bool, bool) {
	if w == nil {
		return false, false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	latest := strings.TrimSpace(w.latest[strings.TrimSpace(string(key))])
	return latest != "" && latest == strings.TrimSpace(sourceMessageID), latest != ""
}

// Snapshot returns the waiting source events in acceptance order. The run
// goroutine owns pending, so this request cannot race dispatch or withdrawal.
// roomID and threadRootID scope the result to one conversation view; an empty
// threadRootID means the room's main timeline.
func (w *Worker) Snapshot(ctx context.Context, roomID, threadRootID string) []channel.QueueItem {
	if w == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	request := queueSnapshotRequest{
		roomID:       strings.TrimSpace(roomID),
		threadRootID: strings.TrimSpace(threadRootID),
		reply:        make(chan []channel.QueueItem, 1),
	}
	select {
	case w.snapshot <- request:
	case <-w.done:
		return nil
	case <-ctx.Done():
		return nil
	}
	select {
	case items := <-request.reply:
		return items
	case <-w.done:
		return nil
	case <-ctx.Done():
		return nil
	}
}

// Reserve marks a waiting item as held and returns its original payload. The
// item stays in place so dispatch cannot start it while the caller deletes the
// room message. A caller must follow with CommitWithdraw or CancelWithdraw.
func (w *Worker) Reserve(ctx context.Context, messageID, roomID, threadRootID string) (channel.QueueItem, error) {
	result, err := w.queueControl(ctx, queueControl{
		action:       queueReserve,
		messageID:    messageID,
		roomID:       roomID,
		threadRootID: threadRootID,
	})
	return result.item, err
}

// CommitWithdraw removes a reserved item after its room message is gone.
func (w *Worker) CommitWithdraw(ctx context.Context, messageID, outcome string) error {
	_, err := w.queueControl(ctx, queueControl{action: queueCommit, messageID: messageID, outcome: outcome})
	return err
}

// CancelWithdraw releases a reservation when the room message could not be
// deleted. The message stays queued and dispatchable.
func (w *Worker) CancelWithdraw(ctx context.Context, messageID string) error {
	_, err := w.queueControl(ctx, queueControl{action: queueCancel, messageID: messageID})
	return err
}

// Promote marks a reserved item as the next dispatch for its conversation.
// Callers promote only after the running turn stopped, or when no turn ran.
func (w *Worker) Promote(ctx context.Context, messageID string) error {
	_, err := w.queueControl(ctx, queueControl{action: queuePromote, messageID: messageID})
	return err
}

func (w *Worker) queueControl(ctx context.Context, request queueControl) (queueControlResult, error) {
	if w == nil {
		return queueControlResult{}, channel.ErrQueueItemNotFound
	}
	if ctx == nil {
		ctx = context.Background()
	}
	request.messageID = strings.TrimSpace(request.messageID)
	request.roomID = strings.TrimSpace(request.roomID)
	request.threadRootID = strings.TrimSpace(request.threadRootID)
	request.reply = make(chan queueControlResult, 1)
	select {
	case w.control <- request:
	case <-w.done:
		return queueControlResult{}, channel.ErrQueueUnavailable
	case <-ctx.Done():
		return queueControlResult{}, ctx.Err()
	}
	// Once the control request is in the run loop, dropping the reply because
	// the browser disconnected would leave a reservation held forever. The run
	// loop always answers, so wait for that answer (or worker shutdown).
	select {
	case result := <-request.reply:
		return result, result.err
	case <-w.done:
		return queueControlResult{}, channel.ErrQueueUnavailable
	}
}

func (w *Worker) applyQueueControl(pending *[]queuedEvent, activeScopes map[agentengine.ConversationKey]queuedEvent, request queueControl) queueControlResult {
	items := *pending
	index := -1
	// Reserve is scoped to the exact conversation: a main-room withdrawal must
	// not match a thread item. Commit/Cancel/Promote only carry the message ID,
	// and IDs are global, so they match without a thread filter.
	strictThreadScope := request.action == queueReserve
	for i := range items {
		if items[i].dedupeKey != request.messageID {
			continue
		}
		if request.roomID != "" && items[i].event.RoomID != request.roomID {
			continue
		}
		if strictThreadScope {
			if items[i].event.ThreadRootID != request.threadRootID {
				continue
			}
		} else if request.threadRootID != "" && items[i].event.ThreadRootID != request.threadRootID {
			continue
		}
		index = i
		break
	}
	if index < 0 {
		for _, item := range activeScopes {
			if item.dedupeKey != request.messageID {
				continue
			}
			if request.roomID != "" && item.event.RoomID != request.roomID {
				continue
			}
			if strictThreadScope {
				if item.event.ThreadRootID != request.threadRootID {
					continue
				}
			} else if request.threadRootID != "" && item.event.ThreadRootID != request.threadRootID {
				continue
			}
			return queueControlResult{err: channel.ErrQueueItemActive}
		}
		// activeScopes keeps one item per conversation; a related thread can
		// still be running while another turn owns the scope entry. Check the
		// full active/processing sets so a late withdraw cannot report 404 for a
		// message that has already started.
		if w.messageIsActive(request.messageID, request.roomID, request.threadRootID) {
			return queueControlResult{err: channel.ErrQueueItemActive}
		}
		return queueControlResult{err: channel.ErrQueueItemNotFound}
	}
	item := items[index]
	state := channel.QueueItemStateQueued
	if item.held {
		state = channel.QueueItemStateWithdrawing
	} else if item.priority {
		state = channel.QueueItemStatePromoting
	}
	switch request.action {
	case queueReserve:
		if item.priority {
			return queueControlResult{err: channel.ErrQueueItemPromoting}
		}
		if item.held {
			return queueControlResult{err: channel.ErrQueueItemHeld}
		}
		item.held = true
		item.heldAt = time.Now()
		items[index] = item
		return queueControlResult{item: queueItem(item, channel.QueueItemStateWithdrawing)}
	case queueCancel:
		if !item.held {
			return queueControlResult{item: queueItem(item, state)}
		}
		item.held = false
		item.heldAt = time.Time{}
		items[index] = item
		return queueControlResult{item: queueItem(item, state)}
	case queuePromote:
		// A /new reset invalidates older queued work. Promoting it would return
		// 202 and then be dropped by dispatch before it ever runs.
		if !w.isCurrentGeneration(item) {
			return queueControlResult{err: channel.ErrQueueItemStale}
		}
		item.held = false
		item.heldAt = time.Time{}
		item.priority = true
		items[index] = item
		return queueControlResult{item: queueItem(item, channel.QueueItemStatePromoting)}
	case queueCommit:
		*pending = append(items[:index], items[index+1:]...)
		outcome := strings.TrimSpace(request.outcome)
		if outcome == "" {
			outcome = "withdrawn"
		}
		item.diagnostic.Finish(outcome)
		w.discardQueued(item.dedupeKey)
		return queueControlResult{item: queueItem(item, state)}
	default:
		return queueControlResult{err: channel.ErrQueueItemNotFound}
	}
}

func (w *Worker) buildQueueSnapshot(pending []queuedEvent, roomID, threadRootID string) []channel.QueueItem {
	items := make([]channel.QueueItem, 0, len(pending))
	for _, item := range pending {
		if item.event.NotificationOnly {
			continue
		}
		if roomID != "" && item.event.RoomID != roomID {
			continue
		}
		if item.event.ThreadRootID != threadRootID {
			continue
		}
		state := channel.QueueItemStateQueued
		if item.held {
			state = channel.QueueItemStateWithdrawing
		} else if item.priority {
			state = channel.QueueItemStatePromoting
		}
		items = append(items, queueItem(item, state))
	}
	return items
}

func queueItem(item queuedEvent, state string) channel.QueueItem {
	entity := channel.QueueItem{
		ID:                strings.TrimSpace(item.event.MessageID),
		RoomID:            strings.TrimSpace(item.event.RoomID),
		ThreadRootID:      strings.TrimSpace(item.event.ThreadRootID),
		Locale:            item.event.Locale,
		State:             state,
		Text:              item.event.Text,
		Attachments:       append([]channel.MessageAttachment(nil), item.event.Attachments...),
		Mentions:          append([]string(nil), item.event.Mentions...),
		ResourceSelection: item.event.ResourceSelection.Clone(),
		CreatedAt:         item.createdAt,
		StartedAt:         item.startedAt,
	}
	if item.event.Sender != nil {
		entity.SenderID = strings.TrimSpace(item.event.Sender.ID)
	}
	return entity
}

func (w *Worker) run(ctx context.Context) {
	defer close(w.done)
	pending := make([]queuedEvent, 0, defaultQueueSize)
	activeScopes := make(map[agentengine.ConversationKey]queuedEvent)
	completed := make(chan agentengine.ConversationKey, defaultConcurrentScopes)
	var handlers sync.WaitGroup
	defer handlers.Wait()
	// A reservation is normally released by the handler that made it. If that
	// handler panics or exits before releasing, dispatch() is the only recovery
	// path; without a timer an idle scope would stay blocked forever because no
	// new event arrives to wake the loop. Tick at half the hold window so a
	// stale reservation is recovered within roughly one window plus a dispatch.
	maintenance := time.NewTicker(defaultQueueHoldTimeout / 2)
	defer maintenance.Stop()

	dispatch := func() {
		w.releaseStaleHeld(&pending, time.Now())
		for index := 0; index < len(pending); {
			item := pending[index]
			if item.held {
				index++
				continue
			}
			if w.isCurrentGeneration(item) {
				index++
				continue
			}
			pending = append(pending[:index], pending[index+1:]...)
			item.diagnostic.Finish("canceled")
			if item.event.OnDropped != nil {
				item.event.OnDropped()
			}
			w.discardQueued(item.dedupeKey)
		}
		for len(activeScopes) < defaultConcurrentScopes {
			index := nextDispatchable(pending, activeScopes)
			if index < 0 {
				return
			}
			item := pending[index]
			pending = append(pending[:index], pending[index+1:]...)
			item.startedAt = time.Now().UTC()
			activeScopes[item.conversationKey] = item
			w.beginProcessing(item.dedupeKey)
			handlers.Add(1)
			go func() {
				defer handlers.Done()
				w.handle(ctx, item)
				w.finishProcessing(item.dedupeKey)
				completed <- item.conversationKey
			}()
		}
	}

	for {
		dispatch()
		select {
		case <-ctx.Done():
			for _, item := range pending {
				item.diagnostic.Finish("interrupted")
			}
			for {
				select {
				case item := <-w.queue:
					item.diagnostic.Finish("interrupted")
				default:
					return
				}
			}
		case item := <-w.queue:
			item.diagnostic.Capture("performance.queue", map[string]any{"pending_scopes": len(pending), "active_scopes": len(activeScopes), "binding_queue_depth": len(w.queue)})
			pending = append(pending, item)
		case item := <-w.retry:
			// A pending outbox row could not be made visible yet. Keep the
			// event in the waiting list so the panel still shows the message
			// and the turn is retried after the storage error clears.
			item.diagnostic.Capture("performance.queue", map[string]any{"pending_scopes": len(pending), "active_scopes": len(activeScopes), "binding_queue_depth": len(w.queue), "delivery_attempt": item.deliveryAttempt})
			pending = append(pending, item)
		case request := <-w.snapshot:
			request.reply <- w.buildQueueSnapshot(pending, request.roomID, request.threadRootID)
		case request := <-w.control:
			request.reply <- w.applyQueueControl(&pending, activeScopes, request)
		case scope := <-completed:
			delete(activeScopes, scope)
		case <-maintenance.C:
			// Wake the loop so dispatch() can release a reservation whose
			// handler never came back. No state is changed here.
		}
	}
}

func (w *Worker) handle(ctx context.Context, item queuedEvent) {
	if ctx.Err() != nil {
		item.diagnostic.Finish("interrupted")
		return
	}
	// The checkout can happen after room clear deleted the pending row. Treat a
	// missing outbox message as a canceled turn instead of publishing a ghost.
	if item.event.OnStarted != nil && w.messageExists != nil && !w.messageExists(item.event.RoomID, item.event.MessageID) {
		if item.event.OnDropped != nil {
			item.event.OnDropped()
		}
		item.diagnostic.Finish("canceled")
		return
	}
	turnCtx, cancel := context.WithCancel(diagnostics.WithRecord(ctx, item.diagnostic))
	turn := activeEvent{cancel: cancel, unread: make(chan struct{}, 1), steer: newSteerQueue()}
	if !w.setActive(item, turn) {
		turn.steer.close(ErrNoActiveTurn)
		item.diagnostic.Finish("canceled")
		cancel()
		return
	}
	defer func() {
		cancel()
		turn.steer.close(ErrNoActiveTurn)
		w.clearActive(item.conversationKey, item.dedupeKey)
	}()
	start := time.Now()
	if item.event.OnStarted != nil {
		// The message becomes room-visible only here, after the run loop has
		// actually admitted this turn. Queueing and withdrawal never publish it.
		// If the outbox row cannot be flipped first, do not run a turn whose
		// source would stay invisible; keep the item queued and retry.
		if err := item.event.OnStarted(); err != nil {
			item.diagnostic.Capture("delivery.retry", map[string]any{"error": diagnostics.Redact(err.Error())})
			slog.ErrorContext(turnCtx, "outbox message delivery failed; delaying turn",
				"binding_id", w.binding.StableID(),
				"participant_id", w.binding.ParticipantID,
				"room_id", item.event.RoomID,
				"message_id", item.event.MessageID,
				"delivery_attempt", item.deliveryAttempt+1,
				"error", diagnostics.Redact(err.Error()),
			)
			w.retryPending(item)
			return
		}
	}
	attrs := []any{"phase", "agent_turn", "binding_id", w.binding.StableID(), "participant_id", w.binding.ParticipantID, "agent_id", w.binding.AgentID, "room_id", item.event.RoomID, "task_id", item.event.TaskID, "attempt", item.event.TaskAttempt, "message_id", item.event.MessageID, "conversation_key", item.conversationKey}
	if item.event.RoomManager {
		attrs = append(attrs, "room_role", "manager")
	} else {
		attrs = append(attrs, "room_role", "worker")
	}
	if item.event.TaskID != "" {
		slog.InfoContext(turnCtx, "room task Agent turn starting", attrs...)
	}
	turnCtx = w.adapter.WithTurnInputs(turnCtx, w.binding, item.event, turn.unread, turn.steer.latest, turn.steer.ack)
	outcome, err := w.adapter.Handle(turnCtx, w.binding, item.event)
	if errors.Is(err, execution.ErrScheduledTurnAdmissionRetry) && ctx.Err() == nil {
		slog.WarnContext(turnCtx, "scheduled turn admission failed; retrying", "message_id", item.event.MessageID, "error", diagnostics.Redact(err.Error()))
		w.retryPending(item)
		return
	}
	attrs = append(attrs, "turn_id", outcome.Turn.TurnID, "duration", time.Since(start), "turn_status", outcome.Result.Status)
	if item.event.TaskID != "" {
		if err != nil {
			slog.ErrorContext(turnCtx, "room task Agent turn failed", append(attrs, "error", diagnostics.Redact(err.Error()))...)
		} else if outcome.Result.Error != nil {
			slog.ErrorContext(turnCtx, "room task Agent runtime failed", append(attrs, "error_code", outcome.Result.Error.Code, "error", diagnostics.Redact(outcome.Result.Error.Message))...)
		} else {
			slog.InfoContext(turnCtx, "room task Agent turn finished", attrs...)
		}
	}
	if err != nil && item.event.TaskID == "" {
		slog.ErrorContext(turnCtx, "handle built-in IM event failed",
			"binding_id", w.binding.StableID(),
			"participant_id", w.binding.ParticipantID,
			"message_id", item.event.MessageID,
			"conversation_key", item.conversationKey,
			"turn_id", outcome.Turn.TurnID,
			"error", diagnostics.Redact(err.Error()),
		)
	}
}

func (w *Worker) acceptAndEnqueue(event channel.Event) (queuedEvent, bool, error) {
	key := eventDedupKey(event)
	if key == "" {
		return queuedEvent{}, false, nil
	}
	conversationKey, err := conv.ConversationKey(w.binding, event)
	if err != nil {
		return queuedEvent{}, false, err
	}
	// A pending row can disappear while its bridge event is still buffered:
	// room clear, withdraw, or a live delete. Starting that turn would publish
	// a ghost message and leave the queue holding an item nobody can see.
	if event.OnStarted != nil && w.messageExists != nil && !w.messageExists(event.RoomID, event.MessageID) {
		if event.OnDropped != nil {
			event.OnDropped()
		}
		return queuedEvent{}, false, channel.ErrQueueItemStale
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.stopped {
		return queuedEvent{}, false, fmt.Errorf("binding worker is stopped")
	}
	if event.ContinuationOf != "" && w.latest[string(conversationKey)] != event.ContinuationOf {
		return queuedEvent{}, false, nil
	}
	if w.seen.Has(key) {
		return queuedEvent{}, false, nil
	}
	if _, ok := w.queued[key]; ok {
		return queuedEvent{}, false, nil
	}
	if _, ok := w.processing[key]; ok {
		return queuedEvent{}, false, nil
	}
	if event.NotificationOnly && w.notifications[conversationKey] != "" {
		w.seen.Add(key)
		w.setLatestSourceLocked(conversationKey, w.notifications[conversationKey])
		w.signalUnreadLocked(conversationKey)
		w.signalRelatedUnreadLocked(event)
		return queuedEvent{}, false, nil
	}
	if len(w.queued) >= defaultQueueSize {
		return queuedEvent{}, false, channel.ErrQueueFull
	}
	generation := w.generation[conversationKey]
	if execution.Classify(event) == "reset" {
		generation++
	}
	item := queuedEvent{
		diagnostic:      w.adapter.BeginDiagnostics(w.binding, event),
		event:           event,
		dedupeKey:       key,
		conversationKey: conversationKey,
		generation:      generation,
		createdAt:       time.Now(),
	}
	select {
	case w.queue <- item:
		w.generation[conversationKey] = generation
		if execution.Classify(event) == "reset" {
			delete(w.notifications, conversationKey)
		}
		w.queued[key] = struct{}{}
		if event.NotificationOnly {
			w.notifications[conversationKey] = key
			w.signalUnreadLocked(conversationKey)
			w.signalRelatedUnreadLocked(event)
		}
		if event.ContinuationOf == "" {
			w.setLatestSourceLocked(conversationKey, key)
		}
		return item, true, nil
	default:
		item.diagnostic.Failure("queue_full", "queue", "The channel queue is full")
		item.diagnostic.Finish("failed")
		return queuedEvent{}, false, channel.ErrQueueFull
	}
}

func (w *Worker) setLatestSourceLocked(key agentengine.ConversationKey, source string) {
	w.latest[string(key)] = source
	for _, turn := range w.active[key] {
		if turn.event.ContinuationOf != "" && turn.event.ContinuationOf != source {
			turn.cancel()
		}
	}
}

func (w *Worker) isCurrentGeneration(item queuedEvent) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.isCurrentLocked(item)
}

func (w *Worker) isCurrentLocked(item queuedEvent) bool {
	return w.generation[item.conversationKey] == item.generation &&
		(item.event.ContinuationOf == "" || w.latest[string(item.conversationKey)] == item.event.ContinuationOf)
}

// retryPending puts an event back into the run loop after a delivery failure.
// The run loop owns the waiting list, so this must not append to it directly.
// A capped backoff avoids a hot loop when the data directory stays unwritable.
func (w *Worker) retryPending(item queuedEvent) {
	if w.retry == nil {
		return
	}
	item.deliveryAttempt++
	delay := w.retryDelay
	if delay <= 0 {
		delay = 2 * time.Second
	}
	for attempt := 1; attempt < item.deliveryAttempt && delay < 30*time.Second; attempt++ {
		delay *= 2
	}
	if delay > 30*time.Second {
		delay = 30 * time.Second
	}
	go func() {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-w.done:
			return
		}
		if w.adapter != nil {
			item.diagnostic = w.adapter.BeginDiagnostics(w.binding, item.event)
		}
		select {
		case w.retry <- item:
		case <-w.done:
		}
	}()
}

func (w *Worker) discardQueued(key string) {
	w.mu.Lock()
	delete(w.queued, key)
	for scope, source := range w.notifications {
		if source == key {
			delete(w.notifications, scope)
		}
	}
	w.seen.Add(key)
	w.mu.Unlock()
}

func (w *Worker) beginProcessing(key string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.queued, key)
	for scope, source := range w.notifications {
		if source == key {
			delete(w.notifications, scope)
		}
	}
	w.processing[key] = struct{}{}
}

func (w *Worker) finishProcessing(key string) {
	w.mu.Lock()
	delete(w.processing, key)
	w.seen.Add(key)
	w.mu.Unlock()
}

func (w *Worker) setActive(item queuedEvent, turn activeEvent) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.isCurrentLocked(item) {
		return false
	}
	if w.active[item.conversationKey] == nil {
		w.active[item.conversationKey] = make(map[string]activeEvent)
	}
	turn.event = item.event
	w.active[item.conversationKey][item.dedupeKey] = turn
	if w.notifications[item.conversationKey] != "" {
		w.signalUnreadLocked(item.conversationKey)
	}
	if item.event.NotificationOnly && item.event.ThreadRootID == "" {
		topic := item.event
		topic.ThreadRootID = item.event.MessageID
		if key, err := conv.ConversationKey(w.binding, topic); err == nil && w.notifications[key] != "" {
			signalUnread(turn)
		}
	}
	return true
}

func (w *Worker) signalUnreadLocked(key agentengine.ConversationKey) {
	for _, turn := range w.active[key] {
		signalUnread(turn)
	}
}

func (w *Worker) signalRelatedUnreadLocked(topic channel.Event) {
	if topic.ThreadRootID == "" {
		return
	}
	main := topic
	main.ThreadRootID = ""
	key, err := conv.ConversationKey(w.binding, main)
	if err != nil {
		return
	}
	for _, turn := range w.active[key] {
		if relatedUnreadTopic(turn.event, topic) {
			signalUnread(turn)
		}
	}
}

func signalUnread(turn activeEvent) {
	select {
	case turn.unread <- struct{}{}:
	default:
	}
}

func (w *Worker) messageIsActive(messageID, roomID, threadRootID string) bool {
	messageID = strings.TrimSpace(messageID)
	if messageID == "" {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if _, ok := w.processing[messageID]; ok {
		return true
	}
	for _, turns := range w.active {
		for _, turn := range turns {
			if turn.event.MessageID != messageID {
				continue
			}
			if roomID != "" && turn.event.RoomID != roomID {
				continue
			}
			if threadRootID != "" && turn.event.ThreadRootID != threadRootID {
				continue
			}
			return true
		}
	}
	return false
}

func (w *Worker) clearActive(key agentengine.ConversationKey, sourceMessageID string) {
	w.mu.Lock()
	if turns := w.active[key]; turns != nil {
		delete(turns, sourceMessageID)
		if len(turns) == 0 {
			delete(w.active, key)
		}
	}
	w.mu.Unlock()
}

func (w *Worker) cancelConversation(key agentengine.ConversationKey) {
	if key == "" {
		return
	}
	w.mu.Lock()
	turns := w.active[key]
	delete(w.active, key)
	w.mu.Unlock()
	for _, turn := range turns {
		turn.steer.close(ErrNoActiveTurn)
		turn.cancel()
	}
}

func nextDispatchable(pending []queuedEvent, active map[agentengine.ConversationKey]queuedEvent) int {
	if index := nextDispatchablePass(pending, active, true); index >= 0 {
		return index
	}
	return nextDispatchablePass(pending, active, false)
}

func nextDispatchablePass(pending []queuedEvent, active map[agentengine.ConversationKey]queuedEvent, priorityOnly bool) int {
next:
	for index, item := range pending {
		if item.held || (priorityOnly && !item.priority) {
			continue
		}
		// A held item means a withdraw/delete or send-now is in flight for this
		// conversation. Starting a later item now would let send-now stop turn A
		// and accidentally run B before the promoted C.
		if heldItemInScope(pending, item.conversationKey) {
			continue
		}
		if _, busy := active[item.conversationKey]; busy {
			continue
		}
		for _, running := range active {
			if relatedUnreadTopic(running.event, item.event) || relatedUnreadTopic(item.event, running.event) {
				continue next
			}
		}
		return index
	}
	return -1
}

func heldItemInScope(pending []queuedEvent, key agentengine.ConversationKey) bool {
	for _, item := range pending {
		if item.held && item.conversationKey == key {
			return true
		}
	}
	return false
}

// releaseStaleHeld recovers reservations whose handler never came back. If the
// room still owns the message, the interruption happened before the delete, so
// return the item to the queue instead of losing a message the user can see. If
// the message is gone, the delete already succeeded and dropping the
// reservation is the only safe outcome: dispatching it would start an invisible
// turn.
func (w *Worker) releaseStaleHeld(pending *[]queuedEvent, now time.Time) {
	for index := 0; index < len(*pending); {
		item := (*pending)[index]
		if !item.held || item.heldAt.IsZero() || now.Sub(item.heldAt) <= defaultQueueHoldTimeout {
			index++
			continue
		}
		heldFor := now.Sub(item.heldAt)
		if w.messageExists != nil && w.messageExists(item.event.RoomID, item.event.MessageID) {
			item.held = false
			item.heldAt = time.Time{}
			(*pending)[index] = item
			slog.Warn("released stale queue reservation back to the queue",
				"room_id", item.event.RoomID, "message_id", item.event.MessageID,
				"held_for", heldFor)
			index++
			continue
		}
		*pending = append((*pending)[:index], (*pending)[index+1:]...)
		if item.diagnostic != nil {
			item.diagnostic.Finish("expired")
		}
		if item.event.OnDropped != nil {
			item.event.OnDropped()
		}
		w.discardQueued(item.dedupeKey)
		slog.Warn("dropped stale queue reservation",
			"room_id", item.event.RoomID, "message_id", item.event.MessageID,
			"held_for", heldFor)
	}
}

func relatedUnreadTopic(main, topic channel.Event) bool {
	return main.NotificationOnly && topic.NotificationOnly && main.RoomID == topic.RoomID &&
		main.ThreadRootID == "" && topic.ThreadRootID != "" && topic.ThreadRootID == main.MessageID
}

func eventDedupKey(event channel.Event) string {
	return strings.TrimSpace(event.MessageID)
}
