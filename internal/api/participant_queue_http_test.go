package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"csgclaw/internal/agentengine"
	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/apitypes"
	"csgclaw/internal/channel"
	"csgclaw/internal/im"
	"csgclaw/internal/participant"
	"csgclaw/internal/worklease"
)

type fakeChannelQueue struct {
	snapshot    []channel.QueueItem
	item        channel.QueueItem
	reserveErr  error
	commitErr   error
	cancelErr   error
	promoteErr  error
	committed   string
	cancelled   bool
	promoted    bool
	reserved    bool
	lastFilters [3]string // participant, room, thread
}

func (f *fakeChannelQueue) SnapshotQueue(_ context.Context, participantID, roomID, threadRootID string) ([]channel.QueueItem, error) {
	f.lastFilters = [3]string{participantID, roomID, threadRootID}
	return f.snapshot, nil
}

func (f *fakeChannelQueue) ReserveQueueItem(_ context.Context, participantID, roomID, threadRootID, messageID string) (channel.QueueItem, error) {
	f.lastFilters = [3]string{participantID, roomID, threadRootID}
	if f.reserveErr != nil {
		return channel.QueueItem{}, f.reserveErr
	}
	f.reserved = true
	item := f.item
	if item.ID == "" {
		item.ID = messageID
	}
	if item.RoomID == "" {
		item.RoomID = roomID
	}
	if item.ThreadRootID == "" {
		item.ThreadRootID = threadRootID
	}
	if item.SenderID == "" {
		item.SenderID = "user-admin"
	}
	f.item = item
	return item, nil
}

func (f *fakeChannelQueue) CommitQueueWithdraw(_ context.Context, _, _, outcome string) error {
	if f.commitErr != nil {
		return f.commitErr
	}
	f.committed = outcome
	return nil
}

func (f *fakeChannelQueue) CancelQueueWithdraw(_ context.Context, _, _ string) error {
	f.cancelled = true
	return f.cancelErr
}

func (f *fakeChannelQueue) PromoteQueueItem(_ context.Context, _, _ string) error {
	if f.promoteErr != nil {
		return f.promoteErr
	}
	f.promoted = true
	return nil
}

type fakeQueueWorkController struct {
	active   []apitypes.ParticipantWorkUpdate
	requests []apitypes.ParticipantWorkStopRequest
	bus      *worklease.Bus
	stopFn   func()
	stopErr  error
}

func (f *fakeQueueWorkController) ActiveWorkForParticipant(string) []apitypes.ParticipantWorkUpdate {
	return f.active
}

func (f *fakeQueueWorkController) RequestStop(_ context.Context, _ string, request apitypes.ParticipantWorkStopRequest) (apitypes.ParticipantWorkStopResponse, error) {
	f.requests = append(f.requests, request)
	if f.stopErr != nil {
		return apitypes.ParticipantWorkStopResponse{}, f.stopErr
	}
	if f.stopFn != nil {
		f.stopFn()
	}
	return apitypes.ParticipantWorkStopResponse{Accepted: true, LeaseID: request.LeaseID, RoomID: request.RoomID, RequestID: request.RequestID}, nil
}

func (*fakeQueueWorkController) StartOrRenew(context.Context, worklease.ParticipantWorkLease) (apitypes.ParticipantWorkUpdate, error) {
	return apitypes.ParticipantWorkUpdate{}, nil
}

func (*fakeQueueWorkController) Stop(context.Context, string, string) error { return nil }

func (*fakeQueueWorkController) UpdateStatus(context.Context, string, string, apitypes.ParticipantWorkStatusPatchRequest) (apitypes.ParticipantWorkUpdate, bool, error) {
	return apitypes.ParticipantWorkUpdate{}, false, nil
}

func newQueueAPIHandler(t *testing.T, queue *fakeChannelQueue, controller *fakeQueueWorkController) *Handler {
	t.Helper()
	imSvc := im.NewServiceFromBootstrap(im.Bootstrap{
		CurrentUserID: "u-admin",
		Users: []im.User{
			{ID: "u-admin", Name: "Admin", Role: "admin"},
			{ID: "u-alice", Name: "Alice", Role: "worker"},
		},
		Rooms: []im.Room{{
			ID: "room-1", Title: "Ops", Members: []string{"user-admin", "user-alice"},
			Messages: []im.Message{
				{ID: "m1", SenderID: "user-admin", Content: "queued"},
				{ID: "m-pending", SenderID: "user-admin", Content: "still in the outbox", Pending: true},
				{ID: "root", SenderID: "user-admin", Content: "thread root"},
				{ID: "reply", SenderID: "user-admin", Content: "reply", RelatesTo: &im.MessageRelation{RelType: im.RelationTypeThread, EventID: "root"}},
			},
		}},
	})
	store := participant.NewMemoryStore([]apitypes.Participant{{
		ID: "pt-a", Channel: participant.ChannelCSGClaw, ChannelUserRef: "user-admin", AgentID: "agent-a",
	}})
	ps := participant.NewService(store, participant.WithIMService(imSvc))
	h := &Handler{serverNoAuth: true, im: imSvc, participant: ps, channelQueue: queue}
	if controller != nil {
		h.participantWork = controller
		h.workBus = controller.bus
	}
	return h
}

func TestGetParticipantQueueScopesRoomThreadAndSender(t *testing.T) {
	// Undelivered ids only: a published message is dropped before the room,
	// thread and sender filters run, so reusing fixture ids would test nothing.
	queue := &fakeChannelQueue{snapshot: []channel.QueueItem{
		{ID: "m-mine", RoomID: "room-1", ThreadRootID: "", SenderID: "user-admin", Text: "mine"},
		{ID: "m-other-sender", RoomID: "room-1", ThreadRootID: "", SenderID: "user-alice", Text: "other"},
		{ID: "m-thread", RoomID: "room-1", ThreadRootID: "root", SenderID: "user-admin", Text: "thread"},
		{ID: "m-other-room", RoomID: "room-2", ThreadRootID: "", SenderID: "user-admin", Text: "other room"},
	}}
	h := newQueueAPIHandler(t, queue, nil)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/channels/csgclaw/participants/pt-a/queue?room_id=room-1", nil)
	h.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var got apitypes.ParticipantQueueSnapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Items) != 1 || got.Items[0].ID != "m-mine" {
		t.Fatalf("unexpected queue: %+v", got.Items)
	}
	if queue.lastFilters != [3]string{"pt-a", "room-1", ""} {
		t.Fatalf("unexpected filters: %+v", queue.lastFilters)
	}
}

// The panel lists only work the agent has not received: a buffered row has no
// message yet, an outbox row is still pending, and a published row is history.
func TestGetParticipantQueueListsOnlyUndeliveredItems(t *testing.T) {
	queue := &fakeChannelQueue{snapshot: []channel.QueueItem{
		{ID: "m-buffered", RoomID: "room-1", SenderID: "user-admin", Text: "buffered", ReadOnly: true},
		{ID: "m-pending", RoomID: "room-1", SenderID: "user-admin", Text: "admitted"},
		{ID: "m1", RoomID: "room-1", SenderID: "user-admin", Text: "published"},
	}}
	h := newQueueAPIHandler(t, queue, nil)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/channels/csgclaw/participants/pt-a/queue?room_id=room-1", nil)
	h.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var got apitypes.ParticipantQueueSnapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Items) != 2 {
		t.Fatalf("published row leaked into the queue: %+v", got.Items)
	}
	if got.Items[0].ID != "m-buffered" || !got.Items[0].ReadOnly {
		t.Fatalf("buffered item lost read_only: %+v", got.Items[0])
	}
	if got.Items[1].ID != "m-pending" || got.Items[1].ReadOnly {
		t.Fatalf("undelivered outbox row marked read_only: %+v", got.Items[1])
	}
	// Assert the wire name too: decoding through the same struct would still pass
	// if the json tag drifted away from the key the UI reads.
	body := rec.Body.String()
	if !strings.Contains(body, `"read_only":true`) {
		t.Fatalf("wire payload lacks read_only=true: %s", body)
	}
	if strings.Count(body, `"read_only"`) != 1 {
		t.Fatalf("wire payload should carry read_only once: %s", body)
	}
}

// A fake queue item cannot observe this regression: the queue is rebuilt from
// persisted outbox rows, so clearing them leaves the fake queue intact while the
// user's message is gone. Build a real deferred message and assert on the row.
func TestClearRoomMessagesKeepsDeferredOutboxRow(t *testing.T) {
	imSvc := newClearMessagesIMService()
	answered, err := imSvc.CreateMessage(im.CreateMessageRequest{
		RoomID: "room-1", SenderID: "user-admin", Content: "already answered",
	})
	if err != nil {
		t.Fatal(err)
	}
	queued, err := imSvc.CreateMessage(im.CreateMessageRequest{
		RoomID: "room-1", SenderID: "user-admin", Content: "still queued", DeferDelivery: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	h := &Handler{serverNoAuth: true, im: imSvc}

	rec := httptest.NewRecorder()
	h.Routes().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/rooms/room-1:clearMessages", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}

	// The transcript the user asked to clear is empty...
	if messages, err := imSvc.ListMessages("room-1"); err != nil || len(messages) != 0 {
		t.Fatalf("clearMessages left the transcript behind: messages=%d err=%v", len(messages), err)
	}
	if imSvc.MessageExists("room-1", answered.ID) {
		t.Fatal("clearMessages kept a delivered message")
	}

	// ...but the deferred row must still be an outbox row that can start a turn.
	pending := imSvc.PendingOutboxMessages()
	if len(pending) != 1 || pending[0].Message.ID != queued.ID {
		t.Fatalf("pending outbox after clear = %+v, want %s", pending, queued.ID)
	}
	delivered, changed, err := imSvc.MarkMessageDelivered("room-1", queued.ID)
	if err != nil || !changed {
		t.Fatalf("deferred row is no longer deliverable: changed=%v err=%v", changed, err)
	}
	if delivered.Pending {
		t.Fatal("delivered row is still marked pending")
	}
}

// A deferred thread reply keeps pointing at a root the clear would otherwise
// remove, which would strand the reply outside any thread scope.
func TestClearRoomMessagesKeepsThreadRootForDeferredReply(t *testing.T) {
	imSvc := newClearMessagesIMService()
	root, err := imSvc.CreateMessage(im.CreateMessageRequest{
		RoomID: "room-1", SenderID: "user-admin", Content: "thread root",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := imSvc.StartThread(im.StartThreadRequest{RoomID: "room-1", RootMessageID: root.ID}); err != nil {
		t.Fatal(err)
	}
	reply, err := imSvc.CreateMessage(im.CreateMessageRequest{
		RoomID: "room-1", SenderID: "user-admin", Content: "deferred reply", DeferDelivery: true,
		RelatesTo: &im.MessageRelation{RelType: im.RelationTypeThread, EventID: root.ID},
	})
	if err != nil {
		t.Fatal(err)
	}
	h := &Handler{serverNoAuth: true, im: imSvc}

	rec := httptest.NewRecorder()
	h.Routes().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/rooms/room-1:clearMessages", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}

	if !imSvc.MessageExists("room-1", root.ID) {
		t.Fatal("clearMessages removed the root a deferred reply still needs")
	}
	if _, err := imSvc.GetThread("room-1", root.ID); err != nil {
		t.Fatalf("thread became unreachable after clear: %v", err)
	}
	pending := imSvc.PendingOutboxMessages()
	if len(pending) != 1 || pending[0].Message.ID != reply.ID {
		t.Fatalf("pending outbox after clear = %+v, want %s", pending, reply.ID)
	}
}

// Keeping pending rows alive also keeps them inside the thread snapshot, which
// the runtime reads back before a turn starts. A clear must not turn unsent
// input into agent-visible context.
func TestClearRoomMessagesKeepsPendingOutOfThreadContext(t *testing.T) {
	imSvc := newClearMessagesIMService()
	root, err := imSvc.CreateMessage(im.CreateMessageRequest{
		RoomID: "room-1", SenderID: "user-admin", Content: "thread root",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := imSvc.StartThread(im.StartThreadRequest{RoomID: "room-1", RootMessageID: root.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := imSvc.CreateMessage(im.CreateMessageRequest{
		RoomID: "room-1", SenderID: "user-admin", Content: "deferred reply", DeferDelivery: true,
		RelatesTo: &im.MessageRelation{RelType: im.RelationTypeThread, EventID: root.ID},
	}); err != nil {
		t.Fatal(err)
	}
	queuedTopLevel, err := imSvc.CreateMessage(im.CreateMessageRequest{
		RoomID: "room-1", SenderID: "user-admin", Content: "not sent yet", DeferDelivery: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	h := &Handler{serverNoAuth: true, im: imSvc}

	rec := httptest.NewRecorder()
	h.Routes().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/rooms/room-1:clearMessages", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}

	thread, err := imSvc.GetThread("room-1", root.ID)
	if err != nil {
		t.Fatalf("thread became unreachable after clear: %v", err)
	}
	// The root still anchors the scope the deferred reply will be delivered into.
	if len(thread.Context) != 1 || thread.Context[0].ID != root.ID {
		t.Fatalf("thread context after clear = %+v, want only the root %s", thread.Context, root.ID)
	}
	for _, message := range thread.Context {
		if message.ID == queuedTopLevel.ID || message.Pending {
			t.Fatalf("thread context exposes an unsent message: %+v", message)
		}
	}
	if len(thread.Replies) != 0 {
		t.Fatalf("thread replies expose the deferred reply: %+v", thread.Replies)
	}
}

func newClearMessagesIMService() *im.Service {
	return im.NewServiceFromBootstrap(im.Bootstrap{
		CurrentUserID: "user-admin",
		Users:         []im.User{{ID: "user-admin", Name: "admin", Role: "admin"}},
		Rooms:         []im.Room{{ID: "room-1", Title: "Ops", Members: []string{"user-admin"}}},
	})
}

func TestGetParticipantQueueRejectsNonMember(t *testing.T) {
	queue := &fakeChannelQueue{}
	imSvc := im.NewServiceFromBootstrap(im.Bootstrap{
		CurrentUserID: "u-admin",
		Users:         []im.User{{ID: "u-admin", Name: "Admin", Role: "admin"}},
		Rooms:         []im.Room{{ID: "room-1", Title: "Ops", Members: []string{"u-admin"}}},
	})
	store := participant.NewMemoryStore([]apitypes.Participant{{ID: "pt-a", Channel: participant.ChannelCSGClaw, ChannelUserRef: "u-alice"}})
	h := &Handler{serverNoAuth: true, im: imSvc, participant: participant.NewService(store), channelQueue: queue}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/channels/csgclaw/participants/pt-a/queue?room_id=room-1", nil)
	h.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("want 403, got %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestWithdrawParticipantQueueItemReturnsPayloadAndDeletesMessage(t *testing.T) {
	queue := &fakeChannelQueue{item: channel.QueueItem{ID: "m-pending", RoomID: "room-1", SenderID: "user-admin", Text: "queued", Attachments: []channel.MessageAttachment{{ID: "att-1", Name: "a.txt"}}}}
	h := newQueueAPIHandler(t, queue, nil)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/channels/csgclaw/participants/pt-a/queue/m-pending/withdraw?room_id=room-1", nil)
	h.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var got apitypes.ParticipantQueueWithdrawResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Item.Text != "queued" || len(got.Item.Attachments) != 1 {
		t.Fatalf("unexpected withdraw payload: %+v", got.Item)
	}
	// read_only marks the bridge backlog, and this row came out of the worker
	// queue, so the payload handed back to the composer must not claim it.
	if got.Item.ReadOnly {
		t.Fatal("a withdraw payload from the worker queue was marked read_only")
	}
	if queue.committed != "withdrawn" || queue.cancelled {
		t.Fatalf("committed=%q cancelled=%t", queue.committed, queue.cancelled)
	}
	// The transcript does not show undelivered rows, so assert on the stored row
	// instead of the visible list.
	if h.im.MessageExists("room-1", "m-pending") {
		t.Fatal("pending outbox row was not deleted")
	}
}

// A worker keeps exposing its delivery while it owns the turn, but once the
// message is published the row is room history shared with every addressee.
// Withdrawing it from one worker's queue must not delete it for the others.
func TestWithdrawRejectsAnAlreadyPublishedQueueItem(t *testing.T) {
	queue := &fakeChannelQueue{item: channel.QueueItem{ID: "m1", RoomID: "room-1", SenderID: "user-admin", Text: "already sent"}}
	h := newQueueAPIHandler(t, queue, nil)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/channels/csgclaw/participants/pt-a/queue/m1/withdraw?room_id=room-1", nil)
	h.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "message_not_pending") {
		t.Fatalf("want message_not_pending, got %s", rec.Body.String())
	}
	if !queue.cancelled || queue.committed != "" {
		t.Fatalf("reservation not released: cancelled=%t committed=%q", queue.cancelled, queue.committed)
	}
	if !h.im.MessageExists("room-1", "m1") {
		t.Fatal("published message was deleted")
	}
}

func TestDeleteParticipantQueueItemReturnsNoContent(t *testing.T) {
	queue := &fakeChannelQueue{item: channel.QueueItem{ID: "m-pending", RoomID: "room-1", SenderID: "user-admin"}}
	h := newQueueAPIHandler(t, queue, nil)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodDelete, "/api/v1/channels/csgclaw/participants/pt-a/queue/m-pending?room_id=room-1", nil)
	h.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if queue.committed != "deleted" {
		t.Fatalf("commit outcome = %q", queue.committed)
	}
}

// A published thread root is room history, and its replies point at it, so
// withdraw must leave it alone. The old name claimed this exercised the
// thread-reply guard; that branch is unreachable from here now — a pending row
// is not rendered, so nothing can reply to it — and the 409 comes from the
// pending check. The reply-specific guard keeps its own service-level test.
func TestWithdrawKeepsAPublishedThreadRoot(t *testing.T) {
	queue := &fakeChannelQueue{item: channel.QueueItem{ID: "root", RoomID: "room-1", SenderID: "user-admin"}}
	h := newQueueAPIHandler(t, queue, nil)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/channels/csgclaw/participants/pt-a/queue/root/withdraw?room_id=room-1", nil)
	h.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("want 409, got %d body=%s", rec.Code, rec.Body.String())
	}
	if got := strings.TrimSpace(rec.Body.String()); got != "message_not_pending" {
		t.Fatalf("body=%q, want message_not_pending", got)
	}
	if !queue.cancelled || queue.committed != "" {
		t.Fatalf("cancelled=%t committed=%q", queue.cancelled, queue.committed)
	}
	if !h.im.MessageExists("room-1", "root") {
		t.Fatal("thread root was deleted")
	}
}

func TestWithdrawMapsStaleQueueItem(t *testing.T) {
	queue := &fakeChannelQueue{reserveErr: channel.ErrQueueItemStale}
	h := newQueueAPIHandler(t, queue, nil)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/channels/csgclaw/participants/pt-a/queue/m1/withdraw?room_id=room-1", nil)
	h.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict || strings.TrimSpace(rec.Body.String()) != "queue_item_stale" {
		t.Fatalf("status=%d body=%q", rec.Code, rec.Body.String())
	}
}

func TestSendNowPromotesWhenNoActiveTurn(t *testing.T) {
	controller := &fakeQueueWorkController{bus: worklease.NewBus()}
	queue := &fakeChannelQueue{item: channel.QueueItem{ID: "m-pending", RoomID: "room-1", SenderID: "user-admin"}}
	h := newQueueAPIHandler(t, queue, controller)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/channels/csgclaw/participants/pt-a/queue/m-pending/send?room_id=room-1", nil)
	h.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if !queue.promoted || len(controller.requests) != 0 {
		t.Fatalf("promoted=%t requests=%d", queue.promoted, len(controller.requests))
	}
}

func TestSendNowStopsExactTurnThenPromotes(t *testing.T) {
	bus := worklease.NewBus()
	controller := &fakeQueueWorkController{
		bus: bus,
		active: []apitypes.ParticipantWorkUpdate{{
			LeaseID: "lease-1", RoomID: "room-1", ThreadRootID: "root", RequestID: "m0",
			Capabilities: []string{apitypes.ParticipantWorkCapabilityTurnStopV1},
		}},
	}
	controller.stopFn = func() {
		bus.Publish(worklease.Event{Work: apitypes.ParticipantWorkUpdate{
			LeaseID: "lease-1", State: apitypes.ParticipantWorkStateIdle, StopState: apitypes.ParticipantWorkStopStateStopped,
		}})
	}
	queue := &fakeChannelQueue{item: channel.QueueItem{ID: "m-pending", RoomID: "room-1", ThreadRootID: "root", SenderID: "user-admin"}}
	h := newQueueAPIHandler(t, queue, controller)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/channels/csgclaw/participants/pt-a/queue/m-pending/send?room_id=room-1&thread_root_id=root", nil)
	h.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if len(controller.requests) != 1 || controller.requests[0].LeaseID != "lease-1" || controller.requests[0].RoomID != "room-1" || controller.requests[0].RequestID != "m0" {
		t.Fatalf("unexpected stop request: %+v", controller.requests)
	}
	if !queue.promoted || queue.cancelled {
		t.Fatalf("promoted=%t cancelled=%t", queue.promoted, queue.cancelled)
	}
}

func TestSendNowDoesNotStopAnotherThread(t *testing.T) {
	controller := &fakeQueueWorkController{
		bus: worklease.NewBus(),
		active: []apitypes.ParticipantWorkUpdate{{
			LeaseID: "lease-1", RoomID: "room-1", ThreadRootID: "root-1", RequestID: "m0",
			Capabilities: []string{apitypes.ParticipantWorkCapabilityTurnStopV1},
		}},
	}
	queue := &fakeChannelQueue{item: channel.QueueItem{ID: "m-pending", RoomID: "room-1", ThreadRootID: "root-2", SenderID: "user-admin"}}
	h := newQueueAPIHandler(t, queue, controller)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/channels/csgclaw/participants/pt-a/queue/m-pending/send?room_id=room-1&thread_root_id=root-2", nil)
	h.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status=%d", rec.Code)
	}
	if len(controller.requests) != 0 || !queue.promoted {
		t.Fatalf("stopped unrelated thread: requests=%d promoted=%t", len(controller.requests), queue.promoted)
	}
}

func TestSendNowKeepsQueuedWhenStopIsNotConfirmed(t *testing.T) {
	bus := worklease.NewBus()
	controller := &fakeQueueWorkController{
		bus: bus,
		active: []apitypes.ParticipantWorkUpdate{{
			LeaseID: "lease-1", RoomID: "room-1", RequestID: "m0",
			Capabilities: []string{apitypes.ParticipantWorkCapabilityTurnStopV1},
		}},
	}
	controller.stopFn = func() {
		bus.Publish(worklease.Event{Work: apitypes.ParticipantWorkUpdate{
			LeaseID: "lease-1", State: apitypes.ParticipantWorkStateIdle, StopState: apitypes.ParticipantWorkStopStateTimedOut,
		}})
	}
	queue := &fakeChannelQueue{item: channel.QueueItem{ID: "m-pending", RoomID: "room-1", SenderID: "user-admin"}}
	h := newQueueAPIHandler(t, queue, controller)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/channels/csgclaw/participants/pt-a/queue/m-pending/send?room_id=room-1", nil)
	h.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusGatewayTimeout {
		t.Fatalf("want 504, got %d body=%s", rec.Code, rec.Body.String())
	}
	if !queue.cancelled || queue.promoted {
		t.Fatalf("cancelled=%t promoted=%t", queue.cancelled, queue.promoted)
	}
}

func TestSendNowPromotesWhenLeaseDisappearsDuringStopWait(t *testing.T) {
	bus := worklease.NewBus()
	controller := &fakeQueueWorkController{
		bus: bus,
		active: []apitypes.ParticipantWorkUpdate{{
			LeaseID: "lease-1", RoomID: "room-1", RequestID: "m0",
			Capabilities: []string{apitypes.ParticipantWorkCapabilityTurnStopV1},
		}},
	}
	controller.stopFn = func() {
		controller.active = nil
		bus.Publish(worklease.Event{Work: apitypes.ParticipantWorkUpdate{
			LeaseID: "lease-1", State: apitypes.ParticipantWorkStateIdle, StopState: apitypes.ParticipantWorkStopStateTimedOut,
		}})
	}
	queue := &fakeChannelQueue{item: channel.QueueItem{ID: "m-pending", RoomID: "room-1", SenderID: "user-admin"}}
	h := newQueueAPIHandler(t, queue, controller)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/channels/csgclaw/participants/pt-a/queue/m-pending/send?room_id=room-1", nil)
	h.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("want 202 after lease disappeared, got %d body=%s", rec.Code, rec.Body.String())
	}
	if !queue.promoted || queue.cancelled {
		t.Fatalf("promoted=%t cancelled=%t", queue.promoted, queue.cancelled)
	}
}

func TestSendNowRejectsRuntimeWithoutTurnStop(t *testing.T) {
	controller := &fakeQueueWorkController{
		bus: worklease.NewBus(),
		active: []apitypes.ParticipantWorkUpdate{{
			LeaseID: "lease-1", RoomID: "room-1", RequestID: "m0",
		}},
	}
	queue := &fakeChannelQueue{item: channel.QueueItem{ID: "m-pending", RoomID: "room-1", SenderID: "user-admin"}}
	h := newQueueAPIHandler(t, queue, controller)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/channels/csgclaw/participants/pt-a/queue/m-pending/send?room_id=room-1", nil)
	h.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("want 409, got %d body=%s", rec.Code, rec.Body.String())
	}
	if !queue.cancelled || queue.promoted || len(controller.requests) != 0 {
		t.Fatalf("cancelled=%t promoted=%t requests=%d", queue.cancelled, queue.promoted, len(controller.requests))
	}
}

func TestSendNowRejectsAnAlreadyPublishedQueueItem(t *testing.T) {
	controller := &fakeQueueWorkController{bus: worklease.NewBus()}
	queue := &fakeChannelQueue{item: channel.QueueItem{ID: "m1", RoomID: "room-1", SenderID: "user-admin"}}
	h := newQueueAPIHandler(t, queue, controller)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/channels/csgclaw/participants/pt-a/queue/m1/send?room_id=room-1", nil)
	h.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if queue.promoted || !queue.cancelled {
		t.Fatalf("promoted=%t cancelled=%t", queue.promoted, queue.cancelled)
	}
	// Promoted again it would be delivered twice, so the room message stays put.
	if !h.im.MessageExists("room-1", "m1") {
		t.Fatal("published message was removed")
	}
}

// The whole point of the outbox is the wire answer: while the agent is busy in
// this conversation, POST /api/v1/messages has to come back 202 with the row
// marked pending, and the transcript must not show it yet. The handler-level
// tests call enqueuePendingParticipantMessage directly, so they would keep
// passing if the route stopped deferring, or deferred for the wrong reason.
func TestPostMessageQueuesWhileTheTurnRuns(t *testing.T) {
	item := completeWorkerAgent("agent-queue-wire", "Queued")
	item.Status, item.DesiredState = "stopped", "stopped"
	controller := mustNewSeededServiceWithOptions(t, []agent.Agent{item})
	state := im.Bootstrap{
		CurrentUserID: "user-admin",
		Users: []im.User{
			{ID: "user-admin", Name: "Admin", Role: "admin"},
			{ID: item.ID, Name: item.Name, Role: "worker"},
		},
		Rooms: []im.Room{{ID: "dm", IsDirect: true, Members: []string{"user-admin", item.ID}}},
	}
	statePath := filepath.Join(t.TempDir(), "im.json")
	if err := im.SaveBootstrap(statePath, state); err != nil {
		t.Fatal(err)
	}
	messages, err := im.NewServiceFromPath(statePath)
	if err != nil {
		t.Fatal(err)
	}
	engine := agentengine.New(controller)
	bridge := im.NewParticipantBridge("")
	h := NewHandler(AgentServices{Records: controller, Workspace: controller.Workspace(), Models: controller.Models(), Runtime: controller}, engine, messages, nil, bridge, nil, nil)
	h.SetParticipantService(participant.NewService(participant.NewMemoryStore([]apitypes.Participant{{
		ID: "pt-agent-queue-wire", AgentID: item.ID, Channel: participant.ChannelCSGClaw, Type: participant.TypeAgent,
		ChannelUserRef: item.ID, ChannelUserKind: participant.ChannelUserKindLocalUserID,
	}}), participant.WithIMService(messages), participant.WithAgentEngine(engine)))
	h.participantWork = &fakeQueueWorkController{active: []apitypes.ParticipantWorkUpdate{{
		ParticipantID: "pt-agent-queue-wire", RoomID: "dm", LeaseID: "lease-wire", RequestID: "turn-wire",
	}}}
	routes := h.Routes()

	rec := httptest.NewRecorder()
	routes.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/messages",
		strings.NewReader(`{"room_id":"dm","sender_id":"user-admin","content":"while the turn runs"}`)))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status=%d body=%s, want 202 for a message that has to wait", rec.Code, rec.Body.String())
	}
	var queued apitypes.Message
	if err := json.Unmarshal(rec.Body.Bytes(), &queued); err != nil {
		t.Fatal(err)
	}
	if !queued.Pending {
		t.Fatalf("202 row is not marked pending: %+v", queued)
	}

	listed := httptest.NewRecorder()
	routes.ServeHTTP(listed, httptest.NewRequest(http.MethodGet, "/api/v1/messages?room_id=dm", nil))
	if listed.Code != http.StatusOK {
		t.Fatalf("list status=%d body=%s", listed.Code, listed.Body.String())
	}
	if strings.Contains(listed.Body.String(), queued.ID) {
		t.Fatalf("queued row leaked into the transcript: %s", listed.Body.String())
	}
	pending := messages.PendingOutboxMessages()
	if len(pending) != 1 || pending[0].Message.ID != queued.ID {
		t.Fatalf("outbox rows = %+v, want the queued message", pending)
	}
}
