package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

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
	clearErr    error
	committed   string
	cancelled   bool
	promoted    bool
	reserved    bool
	clearedRoom string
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

func (f *fakeChannelQueue) ClearRoomQueue(_ context.Context, roomID string) error {
	f.clearedRoom = roomID
	return f.clearErr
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
	queue := &fakeChannelQueue{snapshot: []channel.QueueItem{
		{ID: "m1", RoomID: "room-1", ThreadRootID: "", SenderID: "user-admin", Text: "mine"},
		{ID: "m2", RoomID: "room-1", ThreadRootID: "", SenderID: "user-alice", Text: "other"},
		{ID: "m3", RoomID: "room-1", ThreadRootID: "root", SenderID: "user-admin", Text: "thread"},
		{ID: "m4", RoomID: "room-2", ThreadRootID: "", SenderID: "user-admin", Text: "other room"},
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
	if len(got.Items) != 1 || got.Items[0].ID != "m1" {
		t.Fatalf("unexpected queue: %+v", got.Items)
	}
	if queue.lastFilters != [3]string{"pt-a", "room-1", ""} {
		t.Fatalf("unexpected filters: %+v", queue.lastFilters)
	}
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
	queue := &fakeChannelQueue{item: channel.QueueItem{ID: "m1", RoomID: "room-1", SenderID: "user-admin", Text: "queued", Attachments: []channel.MessageAttachment{{ID: "att-1", Name: "a.txt"}}}}
	h := newQueueAPIHandler(t, queue, nil)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/channels/csgclaw/participants/pt-a/queue/m1/withdraw?room_id=room-1", nil)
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
	if queue.committed != "withdrawn" || queue.cancelled {
		t.Fatalf("committed=%q cancelled=%t", queue.committed, queue.cancelled)
	}
	if messages, _ := h.im.ListMessages("room-1"); len(messages) != 1 {
		t.Fatalf("message not deleted, remaining=%d", len(messages))
	}
}

func TestDeleteParticipantQueueItemReturnsNoContent(t *testing.T) {
	queue := &fakeChannelQueue{item: channel.QueueItem{ID: "m1", RoomID: "room-1", SenderID: "user-admin"}}
	h := newQueueAPIHandler(t, queue, nil)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodDelete, "/api/v1/channels/csgclaw/participants/pt-a/queue/m1?room_id=room-1", nil)
	h.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if queue.committed != "deleted" {
		t.Fatalf("commit outcome = %q", queue.committed)
	}
}

func TestWithdrawThreadRootWithRepliesReleasesReservation(t *testing.T) {
	queue := &fakeChannelQueue{item: channel.QueueItem{ID: "root", RoomID: "room-1", SenderID: "user-admin"}}
	h := newQueueAPIHandler(t, queue, nil)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/channels/csgclaw/participants/pt-a/queue/root/withdraw?room_id=room-1", nil)
	h.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("want 409, got %d body=%s", rec.Code, rec.Body.String())
	}
	if !queue.cancelled || queue.committed != "" {
		t.Fatalf("cancelled=%t committed=%q", queue.cancelled, queue.committed)
	}
	if messages, _ := h.im.ListMessages("room-1"); len(messages) != 2 {
		t.Fatalf("thread root was deleted: %d messages", len(messages))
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

func TestClearRoomMessagesDropsQueuedBacklog(t *testing.T) {
	queue := &fakeChannelQueue{}
	h := newQueueAPIHandler(t, queue, nil)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/rooms/room-1:clearMessages", nil)
	h.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if queue.clearedRoom != "room-1" {
		t.Fatalf("cleared room = %q", queue.clearedRoom)
	}
}

func TestClearRoomMessagesRejectsInFlightQueueControl(t *testing.T) {
	queue := &fakeChannelQueue{clearErr: channel.ErrQueueBusy}
	h := newQueueAPIHandler(t, queue, nil)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/rooms/room-1:clearMessages", nil)
	h.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "queue_busy") {
		t.Fatalf("status=%d body=%q", rec.Code, rec.Body.String())
	}
	if messages, _ := h.im.ListMessages("room-1"); len(messages) != 2 {
		t.Fatalf("clear ran while queue was busy, remaining top-level messages=%d", len(messages))
	}
}

func TestSendNowPromotesWhenNoActiveTurn(t *testing.T) {
	controller := &fakeQueueWorkController{bus: worklease.NewBus()}
	queue := &fakeChannelQueue{item: channel.QueueItem{ID: "m1", RoomID: "room-1", SenderID: "user-admin"}}
	h := newQueueAPIHandler(t, queue, controller)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/channels/csgclaw/participants/pt-a/queue/m1/send?room_id=room-1", nil)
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
	queue := &fakeChannelQueue{item: channel.QueueItem{ID: "m1", RoomID: "room-1", ThreadRootID: "root", SenderID: "user-admin"}}
	h := newQueueAPIHandler(t, queue, controller)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/channels/csgclaw/participants/pt-a/queue/m1/send?room_id=room-1&thread_root_id=root", nil)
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
	queue := &fakeChannelQueue{item: channel.QueueItem{ID: "m1", RoomID: "room-1", ThreadRootID: "root-2", SenderID: "user-admin"}}
	h := newQueueAPIHandler(t, queue, controller)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/channels/csgclaw/participants/pt-a/queue/m1/send?room_id=room-1&thread_root_id=root-2", nil)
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
	queue := &fakeChannelQueue{item: channel.QueueItem{ID: "m1", RoomID: "room-1", SenderID: "user-admin"}}
	h := newQueueAPIHandler(t, queue, controller)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/channels/csgclaw/participants/pt-a/queue/m1/send?room_id=room-1", nil)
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
	queue := &fakeChannelQueue{item: channel.QueueItem{ID: "m1", RoomID: "room-1", SenderID: "user-admin"}}
	h := newQueueAPIHandler(t, queue, controller)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/channels/csgclaw/participants/pt-a/queue/m1/send?room_id=room-1", nil)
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
	queue := &fakeChannelQueue{item: channel.QueueItem{ID: "m1", RoomID: "room-1", SenderID: "user-admin"}}
	h := newQueueAPIHandler(t, queue, controller)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/channels/csgclaw/participants/pt-a/queue/m1/send?room_id=room-1", nil)
	h.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("want 409, got %d body=%s", rec.Code, rec.Body.String())
	}
	if !queue.cancelled || queue.promoted || len(controller.requests) != 0 {
		t.Fatalf("cancelled=%t promoted=%t requests=%d", queue.cancelled, queue.promoted, len(controller.requests))
	}
}

func TestClearRoomMessagesKeepsTranscriptWhenQueueClearFails(t *testing.T) {
	queue := &fakeChannelQueue{clearErr: errors.New("worker is closed")}
	h := newQueueAPIHandler(t, queue, nil)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/rooms/room-1:clearMessages", nil)
	h.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "queue_clear_failed") {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if messages, err := h.im.ListMessages("room-1"); err != nil || len(messages) == 0 {
		t.Fatalf("transcript was cleared despite an unconfirmed queue clear: messages=%d err=%v", len(messages), err)
	}
}
