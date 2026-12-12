package ingress

import (
	"context"
	"csgclaw/internal/agentengine"
	"csgclaw/internal/channel"
	"csgclaw/internal/channel/csgclaw/execution"
	"csgclaw/internal/channel/csgclaw/state"
	"errors"
	"fmt"
	"testing"
	"time"
)

func testBufferedWorker() *Worker {
	return &Worker{adapter: &execution.Adapter{}, binding: channel.Binding{ID: "b", AgentID: "a", ParticipantID: "pt-a"}, queue: make(chan queuedEvent, defaultQueueSize), queued: map[string]struct{}{}, notifications: map[agentengine.ConversationKey]string{}, latest: map[string]string{}, seen: state.NewSeenWindow(defaultSeenWindow), processing: map[string]struct{}{}, generation: map[agentengine.ConversationKey]uint64{}}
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


