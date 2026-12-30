package ingress

import (
	"context"
	"csgclaw/internal/agentengine"
	"csgclaw/internal/apitypes"
	"csgclaw/internal/channel"
	"csgclaw/internal/channel/csgclaw/execution"
	"csgclaw/internal/channel/csgclaw/state"
	"csgclaw/internal/diagnostics"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"
)

func testBufferedWorker() *Worker {
	return &Worker{
		adapter:       &execution.Adapter{},
		binding:       channel.Binding{ID: "b", AgentID: "a", ParticipantID: "pt-a"},
		queue:         make(chan queuedEvent, defaultQueueSize),
		snapshot:      make(chan queueSnapshotRequest),
		control:       make(chan queueControl),
		queued:        map[string]struct{}{},
		notifications: map[agentengine.ConversationKey]string{},
		latest:        map[string]string{},
		seen:          state.NewSeenWindow(defaultSeenWindow),
		processing:    map[string]struct{}{},
		generation:    map[agentengine.ConversationKey]uint64{},
	}
}

func drainQueued(t *testing.T, w *Worker, events ...channel.Event) []queuedEvent {
	t.Helper()
	for _, event := range events {
		if _, accepted, err := w.acceptAndEnqueue(event); err != nil || !accepted {
			t.Fatalf("enqueue %s: accepted=%t err=%v", event.MessageID, accepted, err)
		}
	}
	items := make([]queuedEvent, 0, len(events))
	for len(w.queue) > 0 {
		items = append(items, <-w.queue)
	}
	return items
}
func TestNotificationsCoalescePerScopeKeepingEarliestSource(t *testing.T) {
	w := testBufferedWorker()
	w.active = make(map[agentengine.ConversationKey]map[string]activeEvent)
	first, ok, err := w.acceptAndEnqueue(channel.Event{RoomID: "r", MessageID: "first", NotificationOnly: true})
	if err != nil || !ok {
		t.Fatal(err)
	}
	for i := 0; i < 100; i++ {
		_, ok, err = w.acceptAndEnqueue(channel.Event{RoomID: "r", MessageID: fmt.Sprint(i), NotificationOnly: true})
		if err != nil || ok {
			t.Fatalf("burst not merged: %v %v", ok, err)
		}
	}
	if len(w.queue) != 1 || (<-w.queue).event.MessageID != "first" || !w.IsCurrent(first.conversationKey, "first") {
		t.Fatal("lost the retained notification identity")
	}
	w.beginProcessing(first.dedupeKey)
	_, cancel := context.WithCancel(t.Context())
	defer cancel()
	updates := make(chan struct{}, 1)
	if !w.setActive(first, activeEvent{cancel: cancel, unread: updates}) {
		t.Fatal("could not register active turn")
	}
	_, ok, err = w.acceptAndEnqueue(channel.Event{RoomID: "r", MessageID: "while-working", NotificationOnly: true})
	if err != nil || !ok {
		t.Fatal("new notification during work lost")
	}
	select {
	case <-updates:
	default:
		t.Fatal("active turn was not notified")
	}
	for _, e := range []channel.Event{{RoomID: "r", ThreadRootID: "thread", MessageID: "thread-reply", NotificationOnly: true}, {RoomID: "other", MessageID: "other", NotificationOnly: true}, {RoomID: "r", MessageID: "direct-one", Text: "one"}, {RoomID: "r", MessageID: "direct-two", Text: "two"}} {
		if _, ok, err := w.acceptAndEnqueue(e); err != nil || !ok {
			t.Fatalf("independent event swallowed: %+v %v", e, err)
		}
	}
	if len(w.queue) != 5 {
		t.Fatalf("queue=%d", len(w.queue))
	}
	select {
	case <-updates:
		t.Fatal("another scope or non-notification event signaled the active turn")
	default:
	}
	for _, id := range []string{"more-one", "more-two"} {
		_, accepted, err := w.acceptAndEnqueue(channel.Event{RoomID: "r", MessageID: id, NotificationOnly: true})
		if accepted || err != nil {
			t.Fatalf("coalesced update: accepted=%v, err=%v", accepted, err)
		}
	}
	if len(updates) != 1 || len(w.queue) != 5 {
		t.Fatal("coalescing lost the active signal or changed queued fallback")
	}
}
func TestResetDoesNotMergeNewNotificationsIntoDiscardedGeneration(t *testing.T) {
	w := testBufferedWorker()
	first, _, _ := w.acceptAndEnqueue(channel.Event{RoomID: "r", MessageID: "first", NotificationOnly: true})
	_, ok, err := w.acceptAndEnqueue(channel.Event{RoomID: "r", MessageID: "reset", Text: `<slash-command name="new" arg="conversation"></slash-command>`})
	if err != nil || !ok {
		t.Fatal(err)
	}
	next, ok, err := w.acceptAndEnqueue(channel.Event{RoomID: "r", MessageID: "next", NotificationOnly: true})
	if err != nil || !ok {
		t.Fatal("next notification lost")
	}
	if w.isCurrentGeneration(first) || !w.isCurrentGeneration(next) {
		t.Fatal("wrong generation")
	}
	w.discardQueued(first.dedupeKey)
	if w.notifications[next.conversationKey] != next.dedupeKey {
		t.Fatal("old cleanup removed current notification")
	}
}

func TestTaskTopicSignalsItsRunningRequestAndKeepsQueuedFallback(t *testing.T) {
	w := testBufferedWorker()
	w.active = make(map[agentengine.ConversationKey]map[string]activeEvent)
	main, _, _ := w.acceptAndEnqueue(channel.Event{RoomID: "r", MessageID: "request", NotificationOnly: true})
	w.beginProcessing(main.dedupeKey)
	updates := make(chan struct{}, 1)
	if !w.setActive(main, activeEvent{unread: updates}) {
		t.Fatal("could not register running request")
	}
	topic, accepted, err := w.acceptAndEnqueue(channel.Event{RoomID: "r", MessageID: "claim", ThreadRootID: "request", NotificationOnly: true})
	if err != nil || !accepted || len(updates) != 1 {
		t.Fatalf("task update should signal the running request and stay queued: %v, %v", accepted, err)
	}
	other, _, _ := w.acceptAndEnqueue(channel.Event{RoomID: "r", MessageID: "other-reply", ThreadRootID: "other-request", NotificationOnly: true})
	pending := []queuedEvent{topic, other}
	active := map[agentengine.ConversationKey]queuedEvent{main.conversationKey: main}
	if got := nextDispatchable(pending, active); got != 1 {
		t.Fatalf("unrelated topic should run while the matching topic waits, got %d", got)
	}
	delete(active, main.conversationKey)
	if got := nextDispatchable(pending, active); got != 0 {
		t.Fatalf("queued task topic should run after its request, got %d", got)
	}
}

func TestSnapshotPreservesOrderAndWithdrawReturnsOriginalPayload(t *testing.T) {
	w := testBufferedWorker()
	first := channel.Event{
		RoomID:      "r",
		MessageID:   "first",
		Text:        "keep my draft exactly",
		Attachments: []channel.MessageAttachment{{ID: "att-1", Name: "a.png"}},
		Mentions:    []string{"user-1"},
		ResourceSelection: &apitypes.ResourceSelection{
			Version: 1,
			AgentID: "agent-1",
			Refs:    []apitypes.ResourceSnapshot{{ResourceReference: apitypes.ResourceReference{Source: apitypes.ResourceSourceSkill, ID: "skill-1"}, Type: apitypes.ResourceTypeSkill, Name: "Skill One"}},
		},
	}
	pending := drainQueued(t, w,
		first,
		channel.Event{RoomID: "r", MessageID: "second", Text: "second"},
		channel.Event{RoomID: "r", MessageID: "notice", NotificationOnly: true},
	)
	snapshot := w.buildQueueSnapshot(pending, "r", "")
	if len(snapshot) != 2 || snapshot[0].ID != "first" || snapshot[1].ID != "second" {
		t.Fatalf("snapshot order = %+v", snapshot)
	}
	active := map[agentengine.ConversationKey]queuedEvent{}
	reserved := w.applyQueueControl(&pending, active, queueControl{action: queueReserve, messageID: "first", roomID: "r"})
	if reserved.err != nil {
		t.Fatalf("reserve: %v", reserved.err)
	}
	item := reserved.item
	if item.Text != first.Text || len(item.Attachments) != 1 || item.Attachments[0].ID != "att-1" || len(item.Mentions) != 1 {
		t.Fatalf("withdraw payload = %+v", item)
	}
	if item.ResourceSelection == nil || item.ResourceSelection.AgentID != "agent-1" || len(item.ResourceSelection.Refs) != 1 || item.ResourceSelection.Refs[0].ID != "skill-1" {
		t.Fatalf("withdraw resource selection = %+v", item.ResourceSelection)
	}
	if snapshot := w.buildQueueSnapshot(pending, "r", ""); len(snapshot) != 2 || snapshot[0].State != channel.QueueItemStateWithdrawing {
		t.Fatalf("reserved snapshot = %+v", snapshot)
	}
	committed := w.applyQueueControl(&pending, active, queueControl{action: queueCommit, messageID: "first", outcome: "withdrawn"})
	if committed.err != nil {
		t.Fatalf("commit: %v", committed.err)
	}
	if snapshot := w.buildQueueSnapshot(pending, "r", ""); len(snapshot) != 1 || snapshot[0].ID != "second" {
		t.Fatalf("snapshot after withdraw = %+v", snapshot)
	}
	if _, accepted, err := w.acceptAndEnqueue(first); err != nil || accepted {
		t.Fatalf("withdrawn event was accepted again: accepted=%t err=%v", accepted, err)
	}
}

func TestSnapshotAndWithdrawAreScopedToRoom(t *testing.T) {
	w := testBufferedWorker()
	pending := drainQueued(t, w,
		channel.Event{RoomID: "room-a", MessageID: "a", Text: "a"},
		channel.Event{RoomID: "room-b", MessageID: "b", Text: "b"},
	)
	if snapshot := w.buildQueueSnapshot(pending, "room-a", ""); len(snapshot) != 1 || snapshot[0].ID != "a" {
		t.Fatalf("room-a snapshot = %+v", snapshot)
	}
	active := map[agentengine.ConversationKey]queuedEvent{}
	if result := w.applyQueueControl(&pending, active, queueControl{action: queueReserve, messageID: "b", roomID: "room-a"}); !errors.Is(result.err, channel.ErrQueueItemNotFound) {
		t.Fatalf("cross-room withdraw error = %v, want %v", result.err, channel.ErrQueueItemNotFound)
	}
	if snapshot := w.buildQueueSnapshot(pending, "room-b", ""); len(snapshot) != 1 || snapshot[0].ID != "b" {
		t.Fatalf("room-b snapshot after rejected withdraw = %+v", snapshot)
	}
}

func TestSnapshotAndWithdrawAreScopedToThread(t *testing.T) {
	w := testBufferedWorker()
	pending := drainQueued(t, w,
		channel.Event{RoomID: "r", MessageID: "main", Text: "main"},
		channel.Event{RoomID: "r", ThreadRootID: "root", MessageID: "reply", Text: "reply"},
	)
	if snapshot := w.buildQueueSnapshot(pending, "r", ""); len(snapshot) != 1 || snapshot[0].ID != "main" {
		t.Fatalf("main snapshot = %+v", snapshot)
	}
	if snapshot := w.buildQueueSnapshot(pending, "r", "root"); len(snapshot) != 1 || snapshot[0].ID != "reply" {
		t.Fatalf("thread snapshot = %+v", snapshot)
	}
	active := map[agentengine.ConversationKey]queuedEvent{}
	if result := w.applyQueueControl(&pending, active, queueControl{action: queueReserve, messageID: "reply", roomID: "r"}); !errors.Is(result.err, channel.ErrQueueItemNotFound) {
		t.Fatalf("cross-thread withdraw error = %v, want %v", result.err, channel.ErrQueueItemNotFound)
	}
	result := w.applyQueueControl(&pending, active, queueControl{action: queueReserve, messageID: "reply", roomID: "r", threadRootID: "root"})
	if result.err != nil || result.item.ID != "reply" {
		t.Fatalf("thread withdraw = %+v, %v", result.item, result.err)
	}
}

func TestWithdrawRejectsStartedItem(t *testing.T) {
	w := testBufferedWorker()
	items := drainQueued(t, w, channel.Event{RoomID: "r", MessageID: "active", Text: "working"})
	w.beginProcessing("active")
	active := map[agentengine.ConversationKey]queuedEvent{items[0].conversationKey: items[0]}
	pending := []queuedEvent{}
	if result := w.applyQueueControl(&pending, active, queueControl{action: queueReserve, messageID: "active", roomID: "r"}); !errors.Is(result.err, channel.ErrQueueItemActive) {
		t.Fatalf("withdraw error = %v, want %v", result.err, channel.ErrQueueItemActive)
	}
}

func TestWithdrawRejectsStartedRelatedThreadOutsideScopeSlot(t *testing.T) {
	w := testBufferedWorker()
	items := drainQueued(t, w, channel.Event{RoomID: "r", ThreadRootID: "root", MessageID: "reply", Text: "working"})
	item := items[0]
	w.active = map[agentengine.ConversationKey]map[string]activeEvent{
		item.conversationKey: {item.dedupeKey: {event: item.event}},
	}
	pending := []queuedEvent{}
	// activeScopes intentionally does not contain this conversation slot; the
	// full active map still has to block a withdraw.
	if result := w.applyQueueControl(&pending, map[agentengine.ConversationKey]queuedEvent{}, queueControl{action: queueReserve, messageID: "reply", roomID: "r", threadRootID: "root"}); !errors.Is(result.err, channel.ErrQueueItemActive) {
		t.Fatalf("withdraw error = %v, want %v", result.err, channel.ErrQueueItemActive)
	}
}

func TestReserveRejectsPromotedItem(t *testing.T) {
	w := testBufferedWorker()
	pending := drainQueued(t, w, channel.Event{RoomID: "r", MessageID: "send-now", Text: "go"})
	active := map[agentengine.ConversationKey]queuedEvent{}
	if result := w.applyQueueControl(&pending, active, queueControl{action: queuePromote, messageID: "send-now"}); result.err != nil {
		t.Fatalf("promote: %v", result.err)
	}
	if result := w.applyQueueControl(&pending, active, queueControl{action: queueReserve, messageID: "send-now", roomID: "r"}); !errors.Is(result.err, channel.ErrQueueItemPromoting) {
		t.Fatalf("reserve after promote = %v, want %v", result.err, channel.ErrQueueItemPromoting)
	}
}

func TestPromoteRejectsStaleGeneration(t *testing.T) {
	w := testBufferedWorker()
	pending := drainQueued(t, w, channel.Event{RoomID: "r", MessageID: "stale", Text: "old"})
	w.generation[pending[0].conversationKey]++
	if result := w.applyQueueControl(&pending, map[agentengine.ConversationKey]queuedEvent{}, queueControl{action: queuePromote, messageID: "stale"}); !errors.Is(result.err, channel.ErrQueueItemStale) {
		t.Fatalf("promote stale = %v, want %v", result.err, channel.ErrQueueItemStale)
	}
}

func TestHeldSendNowItemBlocksEarlierQueuedItemInSameScope(t *testing.T) {
	w := testBufferedWorker()
	pending := drainQueued(t, w,
		channel.Event{RoomID: "r", MessageID: "earlier", Text: "earlier"},
		channel.Event{RoomID: "r", MessageID: "send-now", Text: "send now"},
	)
	// Reserve the later item the way send-now does. dispatch must not start
	// "earlier" while the later item is held; otherwise send-now can stop the
	// active turn and let "earlier" win the race before promote.
	if result := w.applyQueueControl(&pending, map[agentengine.ConversationKey]queuedEvent{}, queueControl{action: queueReserve, messageID: "send-now", roomID: "r"}); result.err != nil {
		t.Fatalf("reserve: %v", result.err)
	}
	if index := nextDispatchable(pending, map[agentengine.ConversationKey]queuedEvent{}); index != -1 {
		t.Fatalf("dispatch chose index %d while a send-now item is held", index)
	}
	if result := w.applyQueueControl(&pending, map[agentengine.ConversationKey]queuedEvent{}, queueControl{action: queuePromote, messageID: "send-now"}); result.err != nil {
		t.Fatalf("promote: %v", result.err)
	}
	if index := nextDispatchable(pending, map[agentengine.ConversationKey]queuedEvent{}); index != 1 {
		t.Fatalf("dispatch chose index %d, want promoted item index 1", index)
	}
}

type blockingWorkerAdapter struct {
	started chan string
	release chan struct{}
}

func (*blockingWorkerAdapter) BeginDiagnostics(channel.Binding, channel.Event) *diagnostics.Record {
	return nil
}

func (a *blockingWorkerAdapter) WithUnreadSignal(ctx context.Context, _ channel.Binding, _ channel.Event, _ <-chan struct{}) context.Context {
	return ctx
}

func (a *blockingWorkerAdapter) WithTurnInputs(
	ctx context.Context,
	_ channel.Binding,
	_ channel.Event,
	_ <-chan struct{},
	_ func(uint64) (uint64, string),
	_ func(uint64, error),
) context.Context {
	return ctx
}

func (a *blockingWorkerAdapter) Handle(ctx context.Context, _ channel.Binding, event channel.Event) (channel.Outcome, error) {
	if event.MessageID == "A" {
		a.started <- "A"
		select {
		case <-a.release:
		case <-ctx.Done():
			return channel.Outcome{}, ctx.Err()
		}
	}
	a.started <- event.MessageID
	return channel.Outcome{}, nil
}

func TestRunLoopSendNowPromotesCBeforeEarlierB(t *testing.T) {
	adapter := &blockingWorkerAdapter{started: make(chan string, 8), release: make(chan struct{})}
	w := newWorker(adapter, channel.Binding{ID: "b", AgentID: "a", ParticipantID: "pt-a"})
	defer func() {
		select {
		case <-adapter.release:
		default:
			close(adapter.release)
		}
		_ = w.Close(context.Background())
	}()
	for _, event := range []channel.Event{
		{RoomID: "r", MessageID: "A", Text: "A"},
	} {
		if err := w.Submit(event); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case got := <-adapter.started:
		if got != "A" {
			t.Fatalf("first started = %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("A did not start")
	}
	if err := w.Submit(channel.Event{RoomID: "r", MessageID: "B", Text: "B"}); err != nil {
		t.Fatal(err)
	}
	if err := w.Submit(channel.Event{RoomID: "r", MessageID: "C", Text: "C"}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		ids := make(map[string]bool)
		for _, item := range w.Snapshot(context.Background(), "r", "") {
			ids[item.ID] = true
		}
		if ids["B"] && ids["C"] {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("B/C did not reach the queue: %+v", ids)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := w.Promote(context.Background(), "C"); err != nil {
		t.Fatal(err)
	}
	close(adapter.release)
	order := make([]string, 0, 3)
	for len(order) < 3 {
		select {
		case id := <-adapter.started:
			order = append(order, id)
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for run loop; order=%v", order)
		}
	}
	if got, want := fmt.Sprint(order), "[A C B]"; got != want {
		t.Fatalf("execution order = %s, want %s", got, want)
	}
}

func TestThreadQueueCommitFindsHeldItemWithoutThreadFilter(t *testing.T) {
	w := testBufferedWorker()
	pending := drainQueued(t, w, channel.Event{RoomID: "r", ThreadRootID: "thread-1", MessageID: "thread-msg", Text: "thread"})
	active := map[agentengine.ConversationKey]queuedEvent{}
	reserved := w.applyQueueControl(&pending, active, queueControl{
		action: queueReserve, messageID: "thread-msg", roomID: "r", threadRootID: "thread-1",
	})
	if reserved.err != nil {
		t.Fatalf("reserve: %v", reserved.err)
	}
	// The HTTP commit path only carries the message ID. It must still find a
	// held thread item instead of reporting ErrQueueItemNotFound.
	committed := w.applyQueueControl(&pending, active, queueControl{action: queueCommit, messageID: "thread-msg", outcome: "withdrawn"})
	if committed.err != nil {
		t.Fatalf("commit: %v", committed.err)
	}
	if len(pending) != 0 {
		t.Fatalf("pending after thread commit = %d, want 0", len(pending))
	}
}

func TestThreadQueuePromoteFindsItemWithoutThreadFilter(t *testing.T) {
	w := testBufferedWorker()
	pending := drainQueued(t, w, channel.Event{RoomID: "r", ThreadRootID: "thread-1", MessageID: "thread-msg", Text: "thread"})
	active := map[agentengine.ConversationKey]queuedEvent{}
	reserved := w.applyQueueControl(&pending, active, queueControl{
		action: queueReserve, messageID: "thread-msg", roomID: "r", threadRootID: "thread-1",
	})
	if reserved.err != nil {
		t.Fatalf("reserve: %v", reserved.err)
	}
	promoted := w.applyQueueControl(&pending, active, queueControl{action: queuePromote, messageID: "thread-msg"})
	if promoted.err != nil {
		t.Fatalf("promote: %v", promoted.err)
	}
	if !pending[0].priority {
		t.Fatal("thread item was not promoted")
	}
}

func TestReservedPromotedItemReportsPromoting(t *testing.T) {
	w := testBufferedWorker()
	pending := drainQueued(t, w, channel.Event{RoomID: "r", MessageID: "send-now", Text: "send now"})
	active := map[agentengine.ConversationKey]queuedEvent{}
	if result := w.applyQueueControl(&pending, active, queueControl{action: queueReserve, messageID: "send-now", roomID: "r"}); result.err != nil {
		t.Fatalf("reserve: %v", result.err)
	}
	if result := w.applyQueueControl(&pending, active, queueControl{action: queuePromote, messageID: "send-now"}); result.err != nil {
		t.Fatalf("promote: %v", result.err)
	}
	if result := w.applyQueueControl(&pending, active, queueControl{action: queueReserve, messageID: "send-now", roomID: "r"}); !errors.Is(result.err, channel.ErrQueueItemPromoting) {
		t.Fatalf("reserve promoted item error = %v, want promoting", result.err)
	}
}

func TestReservedHeldItemReportsHeld(t *testing.T) {
	w := testBufferedWorker()
	pending := drainQueued(t, w, channel.Event{RoomID: "r", MessageID: "held", Text: "held"})
	active := map[agentengine.ConversationKey]queuedEvent{}
	if result := w.applyQueueControl(&pending, active, queueControl{action: queueReserve, messageID: "held", roomID: "r"}); result.err != nil {
		t.Fatalf("reserve: %v", result.err)
	}
	if result := w.applyQueueControl(&pending, active, queueControl{action: queueReserve, messageID: "held", roomID: "r"}); !errors.Is(result.err, channel.ErrQueueItemHeld) {
		t.Fatalf("reserve held item error = %v, want held", result.err)
	}
}

func TestStaleHeldItemIsDropped(t *testing.T) {
	w := testBufferedWorker()
	dropped := 0
	pending := drainQueued(t, w, channel.Event{RoomID: "r", MessageID: "orphan", Text: "orphan", OnDropped: func() { dropped++ }})
	if result := w.applyQueueControl(&pending, map[agentengine.ConversationKey]queuedEvent{}, queueControl{action: queueReserve, messageID: "orphan", roomID: "r"}); result.err != nil {
		t.Fatalf("reserve: %v", result.err)
	}
	w.releaseStaleHeld(&pending, time.Now().Add(defaultQueueHoldTimeout+time.Second))
	if len(pending) != 0 {
		t.Fatalf("stale reservation was not dropped: %+v", pending)
	}
	if dropped != 1 {
		t.Fatalf("dropped callback count = %d, want 1", dropped)
	}
	if index := nextDispatchable(pending, map[agentengine.ConversationKey]queuedEvent{}); index != -1 {
		t.Fatalf("dropped item is dispatchable: index %d", index)
	}
}

func TestStaleHeldItemReturnsToQueueWhenMessageStillExists(t *testing.T) {
	w := testBufferedWorker()
	w.messageExists = func(_, messageID string) bool { return messageID == "alive" }
	pending := drainQueued(t, w,
		channel.Event{RoomID: "r", MessageID: "alive", Text: "alive"},
		channel.Event{RoomID: "r", MessageID: "gone", Text: "gone"},
	)
	active := map[agentengine.ConversationKey]queuedEvent{}
	for _, id := range []string{"alive", "gone"} {
		if result := w.applyQueueControl(&pending, active, queueControl{action: queueReserve, messageID: id, roomID: "r"}); result.err != nil {
			t.Fatalf("reserve %s: %v", id, result.err)
		}
	}
	w.releaseStaleHeld(&pending, time.Now().Add(defaultQueueHoldTimeout+time.Second))
	if len(pending) != 1 || pending[0].event.MessageID != "alive" || pending[0].held {
		t.Fatalf("pending after stale recovery = %+v, want released alive item", pending)
	}
	if index := nextDispatchable(pending, active); index != 0 {
		t.Fatalf("released item is not dispatchable: index %d", index)
	}
}

func TestMissingPendingMessageIsDroppedBeforeEnqueue(t *testing.T) {
	w := testBufferedWorker()
	w.messageExists = func(_, _ string) bool { return false }
	dropped := 0
	_, accepted, err := w.acceptAndEnqueue(channel.Event{
		RoomID:    "r",
		MessageID: "gone",
		Text:      "gone",
		OnStarted: func() error { return nil },
		OnDropped: func() { dropped++ },
	})
	if accepted || !errors.Is(err, channel.ErrQueueItemStale) {
		t.Fatalf("accepted=%t err=%v, want ErrQueueItemStale", accepted, err)
	}
	if dropped != 1 {
		t.Fatalf("dropped callback count = %d, want 1", dropped)
	}
	if len(w.queued) != 0 {
		t.Fatalf("stale outbox event stayed queued: %+v", w.queued)
	}
}

func TestQueueFullReturnsTypedError(t *testing.T) {
	w := testBufferedWorker()
	for index := 0; index < defaultQueueSize; index++ {
		if _, accepted, err := w.acceptAndEnqueue(channel.Event{RoomID: "r", MessageID: fmt.Sprintf("m-%d", index), Text: "queued"}); err != nil || !accepted {
			t.Fatalf("enqueue %d: accepted=%t err=%v", index, accepted, err)
		}
	}
	if _, accepted, err := w.acceptAndEnqueue(channel.Event{RoomID: "r", MessageID: "overflow", Text: "overflow"}); accepted || !errors.Is(err, channel.ErrQueueFull) {
		t.Fatalf("overflow: accepted=%t err=%v, want %v", accepted, err, channel.ErrQueueFull)
	}
}

func TestVideoContinuationOnlyRunsWhileItsSourceIsCurrent(t *testing.T) {
	w := testBufferedWorker()
	w.active = make(map[agentengine.ConversationKey]map[string]activeEvent)
	if _, accepted, err := w.acceptAndEnqueue(channel.Event{RoomID: "r", MessageID: "original", Text: "first"}); err != nil || !accepted {
		t.Fatalf("original: accepted=%t err=%v", accepted, err)
	}
	continuation, accepted, err := w.acceptAndEnqueue(channel.Event{RoomID: "r", MessageID: "feedback", Text: "failure", ContinuationOf: "original"})
	if err != nil || !accepted {
		t.Fatalf("fresh continuation: accepted=%t err=%v", accepted, err)
	}
	second, accepted, err := w.acceptAndEnqueue(channel.Event{RoomID: "r", MessageID: "feedback-2", Text: "another failure", ContinuationOf: "original"})
	if err != nil || !accepted || !w.isCurrentGeneration(second) || !w.IsCurrent(second.conversationKey, "original") {
		t.Fatalf("sibling continuation: accepted=%t err=%v", accepted, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if !w.setActive(continuation, activeEvent{cancel: cancel}) {
		t.Fatal("fresh continuation could not start")
	}
	if _, accepted, err := w.acceptAndEnqueue(channel.Event{RoomID: "r", MessageID: "newer", Text: "second"}); err != nil || !accepted {
		t.Fatalf("newer message: accepted=%t err=%v", accepted, err)
	}
	if ctx.Err() != context.Canceled {
		t.Fatal("newer request did not cancel the active continuation")
	}
	if w.setActive(second, activeEvent{}) {
		t.Fatal("queued continuation started after a newer user request")
	}
	if _, accepted, err := w.acceptAndEnqueue(channel.Event{RoomID: "r", MessageID: "late-feedback", Text: "failure", ContinuationOf: "original"}); err != nil || accepted {
		t.Fatalf("stale continuation: accepted=%t err=%v", accepted, err)
	}
	if !w.IsCurrent(continuation.conversationKey, "newer") {
		t.Fatal("stale continuation changed the latest source")
	}
}

type outboxRetryAdapter struct {
	store       *diagnostics.Store
	handled     atomic.Int32
	handleError error
}

func (a *outboxRetryAdapter) BeginDiagnostics(binding channel.Binding, event channel.Event) *diagnostics.Record {
	return a.store.Begin(event.RoomID, event.MessageID, event.ThreadRootID, binding.AgentID, "")
}

func (a *outboxRetryAdapter) WithUnreadSignal(ctx context.Context, _ channel.Binding, _ channel.Event, _ <-chan struct{}) context.Context {
	return ctx
}

func (a *outboxRetryAdapter) WithTurnInputs(
	ctx context.Context,
	_ channel.Binding,
	_ channel.Event,
	_ <-chan struct{},
	_ func(uint64) (uint64, string),
	_ func(uint64, error),
) context.Context {
	return ctx
}

func (a *outboxRetryAdapter) Handle(context.Context, channel.Binding, channel.Event) (channel.Outcome, error) {
	a.handled.Add(1)
	return channel.Outcome{}, a.handleError
}

func TestScheduledAdmissionFailureRequeuesContinuation(t *testing.T) {
	store := diagnostics.New(t.TempDir())
	adapter := &outboxRetryAdapter{store: store, handleError: execution.ErrScheduledTurnAdmissionRetry}
	w := &Worker{
		adapter: adapter, binding: channel.Binding{ID: "b", AgentID: "a", ParticipantID: "pt-a"},
		retry: make(chan queuedEvent, 1), retryDelay: time.Millisecond, done: make(chan struct{}),
		active: map[agentengine.ConversationKey]map[string]activeEvent{}, generation: map[agentengine.ConversationKey]uint64{},
		queued: map[string]struct{}{}, processing: map[string]struct{}{}, latest: map[string]string{}, notifications: map[agentengine.ConversationKey]string{},
	}
	item := queuedEvent{diagnostic: store.Begin("r", "m", "", "a", ""), event: channel.Event{RoomID: "r", MessageID: "m", Text: "answer", ScheduledSourceID: "agent-task-task-scheduled-run-1-created"}, dedupeKey: "m", conversationKey: "room:m"}
	w.handle(context.Background(), item)
	select {
	case retried := <-w.retry:
		if retried.event.ScheduledSourceID != item.event.ScheduledSourceID {
			t.Fatalf("lost scheduled source: %+v", retried.event)
		}
		adapter.handleError = nil
		w.handle(context.Background(), retried)
		if got := adapter.handled.Load(); got != 2 {
			t.Fatalf("handled = %d", got)
		}
	case <-time.After(time.Second):
		t.Fatal("failed admission was not requeued")
	}
	close(w.done)
}

func TestOutboxStartFailureKeepsTurnOutOfAgent(t *testing.T) {
	store := diagnostics.New(t.TempDir())
	adapter := &outboxRetryAdapter{store: store}
	w := &Worker{
		adapter:       adapter,
		binding:       channel.Binding{ID: "b", AgentID: "a", ParticipantID: "pt-a"},
		retry:         make(chan queuedEvent, 1),
		retryDelay:    5 * time.Millisecond,
		done:          make(chan struct{}),
		active:        map[agentengine.ConversationKey]map[string]activeEvent{},
		generation:    map[agentengine.ConversationKey]uint64{},
		queued:        map[string]struct{}{},
		processing:    map[string]struct{}{},
		latest:        map[string]string{},
		notifications: map[agentengine.ConversationKey]string{},
	}
	item := queuedEvent{
		diagnostic:      store.Begin("r", "m", "", "a", ""),
		event:           channel.Event{RoomID: "r", MessageID: "m", Text: "hello", OnStarted: func() error { return errors.New("disk full") }},
		dedupeKey:       "m",
		conversationKey: "room:m",
	}
	w.handle(context.Background(), item)
	if got := adapter.handled.Load(); got != 0 {
		t.Fatalf("agent turn ran before the outbox row became visible: %d", got)
	}
	select {
	case retried := <-w.retry:
		if retried.event.MessageID != "m" || retried.deliveryAttempt != 1 {
			t.Fatalf("unexpected retry: %+v", retried)
		}
	case <-time.After(time.Second):
		t.Fatal("failed delivery was not requeued")
	}
	close(w.done)
}

func TestSteerReachesTheRunningTurnWithoutQueueingANewOne(t *testing.T) {
	w := testBufferedWorker()
	w.active = make(map[agentengine.ConversationKey]map[string]activeEvent)
	item, accepted, err := w.acceptAndEnqueue(channel.Event{RoomID: "r", MessageID: "run", Text: "long task"})
	if err != nil || !accepted {
		t.Fatalf("queue running turn: accepted=%t err=%v", accepted, err)
	}
	_, cancel := context.WithCancel(t.Context())
	defer cancel()
	turn := activeEvent{cancel: cancel, steer: newSteerQueue()}
	if !w.setActive(item, turn) {
		t.Fatal("could not register the running turn")
	}
	queuedBefore := len(w.queue)
	receipt, err := w.Steer(channel.Event{RoomID: "r", Text: "focus on the failing test"})
	if err != nil {
		t.Fatalf("steer rejected: %v", err)
	}
	if len(w.queue) != queuedBefore {
		t.Fatalf("steer queued a new turn: depth=%d before=%d", len(w.queue), queuedBefore)
	}
	through, text := turn.steer.latest(0)
	if through == 0 || text != "focus on the failing test" {
		t.Fatalf("steer did not reach the active turn: through=%d text=%q", through, text)
	}
	turn.steer.ack(through, nil)
	select {
	case err := <-receipt:
		if err != nil {
			t.Fatalf("steer receipt failed: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("steer receipt was not acknowledged")
	}
}

// A request can reach the server after the turn the user answered ended and the
// next one started. Naming the observed turn is the only thing that keeps the
// guidance out of the turn the user never saw.
func TestSteerRefusesATurnTheCallerNoLongerSees(t *testing.T) {
	w := testBufferedWorker()
	w.active = make(map[agentengine.ConversationKey]map[string]activeEvent)
	item, accepted, err := w.acceptAndEnqueue(channel.Event{RoomID: "r", MessageID: "turn-b", Text: "second task"})
	if err != nil || !accepted {
		t.Fatalf("queue running turn: accepted=%t err=%v", accepted, err)
	}
	_, cancel := context.WithCancel(t.Context())
	defer cancel()
	turn := activeEvent{cancel: cancel, steer: newSteerQueue()}
	if !w.setActive(item, turn) {
		t.Fatal("could not register the running turn")
	}

	if _, err := w.Steer(channel.Event{RoomID: "r", MessageID: "turn-a", Text: "for the turn I saw"}); !errors.Is(err, ErrStaleTurn) {
		t.Fatalf("steer for a finished turn = %v, want ErrStaleTurn", err)
	}
	if through, text := turn.steer.latest(0); text != "" || through != 0 {
		t.Fatalf("stale guidance reached the running turn: through=%d text=%q", through, text)
	}

	receipt, err := w.Steer(channel.Event{RoomID: "r", MessageID: "turn-b", Text: "for the running turn"})
	if err != nil {
		t.Fatalf("steer for the named running turn was rejected: %v", err)
	}
	through, text := turn.steer.latest(0)
	if text != "for the running turn" {
		t.Fatalf("named guidance did not reach the turn: through=%d text=%q", through, text)
	}
	turn.steer.ack(through, nil)
	select {
	case err := <-receipt:
		if err != nil {
			t.Fatalf("steer receipt failed: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("steer receipt was not acknowledged")
	}
}

// A task turn is registered under a conversation key that contains its task.
// Guidance naming the turn but dropping the task looks in the room scope and
// finds nothing, which is why the API forwards the task from the validated lease.
func TestSteerReachesATaskTurnOnlyWithItsTaskScope(t *testing.T) {
	w := testBufferedWorker()
	w.active = make(map[agentengine.ConversationKey]map[string]activeEvent)
	item, accepted, err := w.acceptAndEnqueue(channel.Event{RoomID: "r", MessageID: "run", TaskID: "task-7", Text: "long task"})
	if err != nil || !accepted {
		t.Fatalf("queue running turn: accepted=%t err=%v", accepted, err)
	}
	_, cancel := context.WithCancel(t.Context())
	defer cancel()
	turn := activeEvent{cancel: cancel, steer: newSteerQueue()}
	if !w.setActive(item, turn) {
		t.Fatal("could not register the running turn")
	}
	if _, err := w.Steer(channel.Event{RoomID: "r", MessageID: "run", Text: "without the task scope"}); !errors.Is(err, ErrStaleTurn) {
		t.Fatalf("steer without the task scope = %v, want ErrStaleTurn", err)
	}
	receipt, err := w.Steer(channel.Event{RoomID: "r", MessageID: "run", TaskID: "task-7", Text: "focus on the failing test"})
	if err != nil {
		t.Fatalf("steer for the active task turn was rejected: %v", err)
	}
	through, text := turn.steer.latest(0)
	if text != "focus on the failing test" {
		t.Fatalf("guidance did not reach the task turn: through=%d text=%q", through, text)
	}
	turn.steer.ack(through, nil)
	select {
	case err := <-receipt:
		if err != nil {
			t.Fatalf("steer receipt failed: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("steer receipt was not acknowledged")
	}
}

func TestSteerWithoutActiveTurnDoesNotFallBackToTheQueue(t *testing.T) {
	w := testBufferedWorker()
	w.active = make(map[agentengine.ConversationKey]map[string]activeEvent)
	_, err := w.Steer(channel.Event{RoomID: "r", Text: "too late"})
	if !errors.Is(err, ErrNoActiveTurn) {
		t.Fatalf("steer should report no active turn, got %v", err)
	}
	if len(w.queue) != 0 {
		t.Fatalf("steer fell back to the queue: depth=%d", len(w.queue))
	}
}

func TestSteerReceiptFailsWhenTheTurnEndsFirst(t *testing.T) {
	queue := newSteerQueue()
	_, receipt := queue.push("focus")
	queue.close(ErrNoActiveTurn)
	select {
	case err := <-receipt:
		if !errors.Is(err, ErrNoActiveTurn) {
			t.Fatalf("receipt=%v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("closing the turn did not fail the pending steer")
	}
}

func TestSteerAckDoesNotConsumeAConcurrentPush(t *testing.T) {
	queue := newSteerQueue()
	_, first := queue.push("first")
	through, text := queue.latest(0)
	if text != "first" {
		t.Fatalf("first batch text=%q", text)
	}

	_, second := queue.push("second")
	queue.ack(through, nil)
	select {
	case err := <-first:
		if err != nil {
			t.Fatalf("first receipt=%v", err)
		}
	default:
		t.Fatal("first steer was not acknowledged")
	}
	select {
	case err := <-second:
		t.Fatalf("second steer was acknowledged before it was sent: %v", err)
	default:
	}

	next, text := queue.latest(through)
	if text != "second" || next <= through {
		t.Fatalf("second batch through=%d text=%q", next, text)
	}
	queue.ack(next, nil)
	select {
	case err := <-second:
		if err != nil {
			t.Fatalf("second receipt=%v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("second steer was never acknowledged")
	}
}

func TestSteerAckFailureDoesNotFailAConcurrentPush(t *testing.T) {
	queue := newSteerQueue()
	_, first := queue.push("first")
	through, _ := queue.latest(0)
	_, second := queue.push("second")

	rejected := errors.New("steer rejected")
	queue.ack(through, rejected)
	select {
	case err := <-first:
		if !errors.Is(err, rejected) {
			t.Fatalf("first receipt=%v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("first steer did not receive the rejection")
	}
	select {
	case err := <-second:
		t.Fatalf("a steer not included in the failed request was failed: %v", err)
	default:
	}
	next, text := queue.latest(through)
	if text != "second" {
		t.Fatalf("second batch text=%q", text)
	}
	queue.ack(next, nil)
}
