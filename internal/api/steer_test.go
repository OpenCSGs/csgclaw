package api

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/channel"
	"csgclaw/internal/channel/csgclaw/ingress"
	"csgclaw/internal/im"
	"csgclaw/internal/participant"
	"csgclaw/internal/worklease"
)

type fakeChannelSteerer struct {
	event    channel.Event
	steerErr error
	receipt  chan error
	calls    int
}

func (f *fakeChannelSteerer) SteerParticipant(participantID string, event channel.Event) (<-chan error, error) {
	f.calls++
	f.event = event
	if f.steerErr != nil {
		return nil, f.steerErr
	}
	if f.receipt == nil {
		f.receipt = make(chan error, 1)
		f.receipt <- nil
	}
	return f.receipt, nil
}

// steerTestWork publishes the lease the browser would have rendered.
type steerTestWork struct {
	worklease.ParticipantWorkReporter
	active []apitypes.ParticipantWorkUpdate
}

func (w *steerTestWork) ActiveWorkForParticipant(string) []apitypes.ParticipantWorkUpdate {
	return w.active
}

const steerTestLease = "lease-1"

func newSteerTestHandler(t *testing.T, steerer ChannelSteerer) *Handler {
	t.Helper()
	store, err := participant.NewStore(filepath.Join(t.TempDir(), "participants.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Save(apitypes.Participant{ID: "pt-agent", Channel: participant.ChannelCSGClaw, Type: participant.TypeAgent, Name: "Agent", ChannelUserRef: "u-agent"}); err != nil {
		t.Fatal(err)
	}
	if err := store.Save(apitypes.Participant{ID: "pt-outsider", Channel: participant.ChannelCSGClaw, Type: participant.TypeAgent, Name: "Outsider", ChannelUserRef: "u-outsider"}); err != nil {
		t.Fatal(err)
	}
	messages := im.NewServiceFromBootstrap(im.Bootstrap{
		CurrentUserID: "user-admin",
		Users: []im.User{
			{ID: "user-admin", Name: "admin", Role: "admin"},
			{ID: "u-agent", Name: "Agent", Role: "worker"},
		},
		Rooms: []im.Room{{ID: "room-1", Title: "Room", Members: []string{"user-admin", "u-agent"}}},
	})
	h := NewHandlerWithAuth(AgentServices{}, nil, messages, nil, nil, nil, nil, "", true)
	h.SetParticipantService(participant.NewService(store))
	h.participantWork = &steerTestWork{active: []apitypes.ParticipantWorkUpdate{{
		ParticipantID: "pt-agent", RoomID: "room-1", LeaseID: steerTestLease, RequestID: "msg-1",
		Capabilities: []string{apitypes.ParticipantWorkCapabilitySteerV1},
	}}}
	if steerer != nil {
		h.SetChannelSteerer(steerer)
	}
	return h
}

func postSteer(t *testing.T, h *Handler, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/messages/steer", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.Routes().ServeHTTP(rec, req)
	return rec
}

func TestSteerMessageAcceptsIntoTheRunningTurnWithoutCreatingAMessage(t *testing.T) {
	steerer := &fakeChannelSteerer{}
	h := newSteerTestHandler(t, steerer)
	rec := postSteer(t, h, `{"room_id":"room-1","participant_id":"pt-agent","content":"fix the failing test first","lease_id":"lease-1"}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if steerer.event.RoomID != "room-1" || steerer.event.ParticipantID != "pt-agent" || steerer.event.Text != "fix the failing test first" {
		t.Fatalf("wrong steer event: %+v", steerer.event)
	}
	// The bound turn has to travel with the event: it is what stops the worker
	// from steering a turn that started after the user pressed send.
	if steerer.event.MessageID != "msg-1" {
		t.Fatalf("steer event does not name the observed turn: %+v", steerer.event)
	}
	if rec.Body.String() == "" || strings.Contains(rec.Body.String(), "message") {
		t.Fatalf("steer response should not look like a created message: %s", rec.Body.String())
	}
}

// A worker running a room task is registered under a conversation key that
// contains its task. The lease is the only place that scope is published, so the
// event must carry it; otherwise ingress looks in the room scope and reports a
// live turn as stale.
func TestSteerMessageCarriesTheTaskScopeOfTheObservedTurn(t *testing.T) {
	steerer := &fakeChannelSteerer{}
	h := newSteerTestHandler(t, steerer)
	h.participantWork = &steerTestWork{active: []apitypes.ParticipantWorkUpdate{{
		ParticipantID: "pt-agent", RoomID: "room-1", LeaseID: steerTestLease, RequestID: "msg-1", TaskID: "task-7",
		Capabilities: []string{apitypes.ParticipantWorkCapabilitySteerV1},
	}}}
	rec := postSteer(t, h, `{"room_id":"room-1","participant_id":"pt-agent","content":"skip the flaky case","lease_id":"lease-1"}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if steerer.event.TaskID != "task-7" {
		t.Fatalf("steer event lost the task scope of the observed turn: %+v", steerer.event)
	}
}

func TestSteerMessageRejectsATurnTheCallerNoLongerSees(t *testing.T) {
	steerer := &fakeChannelSteerer{}
	h := newSteerTestHandler(t, steerer)
	// The UI still shows the lease of turn A, but turn B already owns the scope.
	rec := postSteer(t, h, `{"room_id":"room-1","participant_id":"pt-agent","content":"for the turn I saw","lease_id":"lease-finished"}`)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "steer_stale_turn") {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if steerer.calls != 0 {
		t.Fatal("guidance for a finished turn was handed to the worker")
	}
}

func TestSteerMessageRequiresTheObservedLease(t *testing.T) {
	steerer := &fakeChannelSteerer{}
	h := newSteerTestHandler(t, steerer)
	rec := postSteer(t, h, `{"room_id":"room-1","participant_id":"pt-agent","content":"no lease"}`)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "lease_id is required") {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if steerer.calls != 0 {
		t.Fatal("a request without a lease reached the worker")
	}
}

func TestSteerMessageReportsADeploymentWithoutWorkLeases(t *testing.T) {
	steerer := &fakeChannelSteerer{}
	h := newSteerTestHandler(t, steerer)
	h.participantWork = nil
	rec := postSteer(t, h, `{"room_id":"room-1","participant_id":"pt-agent","content":"change direction","lease_id":"lease-1"}`)
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "steer_unavailable") {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if steerer.calls != 0 {
		t.Fatal("a deployment without work leases still handed guidance to the worker")
	}
}

func TestSteerMessageReportsNoActiveTurn(t *testing.T) {
	h := newSteerTestHandler(t, &fakeChannelSteerer{steerErr: ingress.ErrNoActiveTurn})
	rec := postSteer(t, h, `{"room_id":"room-1","participant_id":"pt-agent","content":"too late","lease_id":"lease-1"}`)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "no_active_turn") {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestSteerMessageRejectsMissingFieldsAndIdleDeployments(t *testing.T) {
	h := newSteerTestHandler(t, &fakeChannelSteerer{})
	if rec := postSteer(t, h, `{"room_id":"room-1"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("missing fields status=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec := postSteer(t, h, `{"room_id":"missing","participant_id":"pt-agent","content":"x","lease_id":"lease-1"}`); rec.Code != http.StatusNotFound {
		t.Fatalf("missing room status=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec := postSteer(t, h, `{"room_id":"room-1","participant_id":"pt-outsider","content":"x","lease_id":"lease-1"}`); rec.Code != http.StatusNotFound {
		t.Fatalf("non-member status=%d body=%s", rec.Code, rec.Body.String())
	}
	idle := newSteerTestHandler(t, nil)
	if rec := postSteer(t, idle, `{"room_id":"room-1","participant_id":"pt-agent","content":"x","lease_id":"lease-1"}`); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("no steerer status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestSteerMessageReportsRuntimeRejection(t *testing.T) {
	steerer := &fakeChannelSteerer{receipt: make(chan error, 1)}
	steerer.receipt <- errors.New("turn/steer failed")
	h := newSteerTestHandler(t, steerer)
	rec := postSteer(t, h, `{"room_id":"room-1","participant_id":"pt-agent","content":"change direction","lease_id":"lease-1"}`)
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "steer_rejected") {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestSteerMessageReportsTurnNotSteerable(t *testing.T) {
	steerer := &fakeChannelSteerer{receipt: make(chan error, 1)}
	steerer.receipt <- ingress.ErrTurnNotSteerable
	h := newSteerTestHandler(t, steerer)
	rec := postSteer(t, h, `{"room_id":"room-1","participant_id":"pt-agent","content":"change direction","lease_id":"lease-1"}`)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "turn_not_steerable") {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestSteerMessageReportsRuntimeWithoutSteerSupport(t *testing.T) {
	steerer := &fakeChannelSteerer{receipt: make(chan error, 1)}
	steerer.receipt <- ingress.ErrSteerUnsupported
	h := newSteerTestHandler(t, steerer)
	rec := postSteer(t, h, `{"room_id":"room-1","participant_id":"pt-agent","content":"change direction","lease_id":"lease-1"}`)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "steer_unsupported") {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestSteerMessageDoesNotCallAnUnconfirmedTimeoutARejection(t *testing.T) {
	steerer := &fakeChannelSteerer{receipt: make(chan error, 1)}
	steerer.receipt <- ingress.ErrSteerUncertain
	h := newSteerTestHandler(t, steerer)
	rec := postSteer(t, h, `{"room_id":"room-1","participant_id":"pt-agent","content":"change direction","lease_id":"lease-1"}`)
	if rec.Code != http.StatusGatewayTimeout || !strings.Contains(rec.Body.String(), "steer_timeout") {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
}

// A lease on a runtime that never reads mid-turn guidance must be refused
// before anything is enqueued; the caller would otherwise wait out the
// receipt timeout for an answer the runtime cannot give.
func TestSteerMessageRefusesALeaseOnARuntimeWithoutSteerSupport(t *testing.T) {
	steerer := &fakeChannelSteerer{}
	h := newSteerTestHandler(t, steerer)
	h.participantWork = &steerTestWork{active: []apitypes.ParticipantWorkUpdate{{
		ParticipantID: "pt-agent", RoomID: "room-1", LeaseID: steerTestLease, RequestID: "msg-1",
	}}}
	rec := postSteer(t, h, `{"room_id":"room-1","participant_id":"pt-agent","content":"for a runtime without steer","lease_id":"lease-1"}`)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "steer_unsupported") {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if steerer.calls != 0 {
		t.Fatal("guidance was enqueued for a runtime that cannot read it")
	}
}
