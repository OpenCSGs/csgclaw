package api

import (
	"encoding/json"
	"net/http"
	"testing"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/channel/csgclaw/ingress"
	"csgclaw/internal/im"
)

type fakeParticipantQueue struct {
	snapshot  apitypes.ParticipantQueueSnapshot
	withdrawn []string
	promoted  []string
	deleted   []string
	deletedTo im.Message
	err       error
}

func (f *fakeParticipantQueue) ParticipantQueue(string) (apitypes.ParticipantQueueSnapshot, bool) {
	return f.snapshot, true
}

func (f *fakeParticipantQueue) DeleteParticipantMessage(_ string, messageID string) (im.Message, error) {
	if f.err != nil {
		return im.Message{}, f.err
	}
	f.deleted = append(f.deleted, messageID)
	return f.deletedTo, nil
}

func (f *fakeParticipantQueue) PromoteParticipantMessage(_ string, messageID string) error {
	if f.err != nil {
		return f.err
	}
	f.promoted = append(f.promoted, messageID)
	return nil
}

func queueTestSnapshot() apitypes.ParticipantQueueSnapshot {
	return apitypes.ParticipantQueueSnapshot{
		ParticipantID: "pt-worker",
		Running:       []apitypes.ParticipantQueueItem{{MessageID: "msg-running", RoomID: "room-1", State: apitypes.ParticipantQueueStateDispatching}},
		Items: []apitypes.ParticipantQueueItem{
			{MessageID: "msg-2", RoomID: "room-1", State: apitypes.ParticipantQueueStateQueued, Position: 1},
			{MessageID: "msg-3", RoomID: "room-1", State: apitypes.ParticipantQueueStateQueued, Position: 2},
		},
	}
}

func TestParticipantQueueSnapshotListsRunningAndWaiting(t *testing.T) {
	handler, _ := newParticipantWorkTestHandler(t, true)
	queue := &fakeParticipantQueue{snapshot: queueTestSnapshot()}
	handler.SetParticipantQueue(queue)

	recorder := performParticipantWorkRequest(t, handler, http.MethodGet, "/api/v1/channels/csgclaw/participants/worker/queue", nil)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d body %s", recorder.Code, recorder.Body.String())
	}
	var snapshot apitypes.ParticipantQueueSnapshot
	if err := json.Unmarshal(recorder.Body.Bytes(), &snapshot); err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Running) != 1 || snapshot.Running[0].MessageID != "msg-running" {
		t.Fatalf("running = %+v", snapshot.Running)
	}
	if len(snapshot.Items) != 2 || snapshot.Items[0].MessageID != "msg-2" || snapshot.Items[1].Position != 2 {
		t.Fatalf("items = %+v", snapshot.Items)
	}
}

func TestParticipantQueueDeleteReturnsRemovedText(t *testing.T) {
	handler, _ := newParticipantWorkTestHandler(t, true)
	queue := &fakeParticipantQueue{
		snapshot:  queueTestSnapshot(),
		deletedTo: im.Message{ID: "msg-2", Content: "第二件事，先别发"},
	}
	handler.SetParticipantQueue(queue)

	recorder := performParticipantWorkRequest(t, handler, http.MethodDelete, "/api/v1/channels/csgclaw/participants/worker/queue/msg-2", nil)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d body %s", recorder.Code, recorder.Body.String())
	}
	var result participantQueueDeleteResult
	if err := json.Unmarshal(recorder.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.State != "deleted" || result.MessageID != "msg-2" || result.Text != "第二件事，先别发" {
		t.Fatalf("result = %+v", result)
	}
	if result.Attachments == nil {
		t.Fatal("attachments must serialize as [] so the client can iterate")
	}
	if len(queue.deleted) != 1 || queue.deleted[0] != "msg-2" {
		t.Fatalf("deleted = %v", queue.deleted)
	}
}

func TestParticipantQueueDeleteMapsErrors(t *testing.T) {
	handler, _ := newParticipantWorkTestHandler(t, true)
	queue := &fakeParticipantQueue{snapshot: queueTestSnapshot()}
	handler.SetParticipantQueue(queue)

	queue.err = ingress.ErrAlreadyDispatched
	recorder := performParticipantWorkRequest(t, handler, http.MethodDelete, "/api/v1/channels/csgclaw/participants/worker/queue/msg-2", nil)
	if recorder.Code != http.StatusConflict {
		t.Fatalf("already dispatched status = %d", recorder.Code)
	}

	queue.err = &im.MessageReferencedError{Reason: "it is a thread root with replies"}
	recorder = performParticipantWorkRequest(t, handler, http.MethodDelete, "/api/v1/channels/csgclaw/participants/worker/queue/msg-2", nil)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("referenced status = %d body %s", recorder.Code, recorder.Body.String())
	}
	var envelope struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Error.Code != "message_referenced" || envelope.Error.Message == "" {
		t.Fatalf("envelope = %+v", envelope)
	}

	queue.err = ingress.ErrNotQueued
	recorder = performParticipantWorkRequest(t, handler, http.MethodDelete, "/api/v1/channels/csgclaw/participants/worker/queue/msg-9", nil)
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("not queued status = %d", recorder.Code)
	}
}

func TestParticipantQueueDeleteWithoutQueueReports404(t *testing.T) {
	handler, _ := newParticipantWorkTestHandler(t, true)
	recorder := performParticipantWorkRequest(t, handler, http.MethodDelete, "/api/v1/channels/csgclaw/participants/worker/queue/msg-2", nil)
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("status = %d body %s", recorder.Code, recorder.Body.String())
	}
}

func TestParticipantQueueDispatchPromotesWaitingMessage(t *testing.T) {
	handler, _ := newParticipantWorkTestHandler(t, true)
	queue := &fakeParticipantQueue{snapshot: queueTestSnapshot()}
	handler.SetParticipantQueue(queue)

	recorder := performParticipantWorkRequest(t, handler, http.MethodPost, "/api/v1/channels/csgclaw/participants/worker/queue/msg-3/dispatch", nil)
	if recorder.Code != http.StatusAccepted {
		t.Fatalf("status = %d body %s", recorder.Code, recorder.Body.String())
	}
	var result participantQueueDispatchResult
	if err := json.Unmarshal(recorder.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if !result.Promoted || result.MessageID != "msg-3" || result.RoomID != "room-1" {
		t.Fatalf("result = %+v", result)
	}
	if len(queue.promoted) != 1 || queue.promoted[0] != "msg-3" {
		t.Fatalf("promoted = %v", queue.promoted)
	}
}

func TestParticipantQueueDispatchRejectsFinishedMessage(t *testing.T) {
	handler, _ := newParticipantWorkTestHandler(t, true)
	handler.SetParticipantQueue(&fakeParticipantQueue{snapshot: queueTestSnapshot()})

	recorder := performParticipantWorkRequest(t, handler, http.MethodPost, "/api/v1/channels/csgclaw/participants/worker/queue/msg-finished/dispatch", nil)
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("status = %d body %s", recorder.Code, recorder.Body.String())
	}
}
