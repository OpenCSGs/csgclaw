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
)

type fakeChannelSteerer struct {
	event    channel.Event
	steerErr error
	receipt  chan error
}

func (f *fakeChannelSteerer) SteerParticipant(participantID string, event channel.Event) (<-chan error, error) {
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
	rec := postSteer(t, h, `{"room_id":"room-1","participant_id":"pt-agent","content":"fix the failing test first"}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if steerer.event.RoomID != "room-1" || steerer.event.ParticipantID != "pt-agent" || steerer.event.Text != "fix the failing test first" {
		t.Fatalf("wrong steer event: %+v", steerer.event)
	}
	if rec.Body.String() == "" || strings.Contains(rec.Body.String(), "message") {
		t.Fatalf("steer response should not look like a created message: %s", rec.Body.String())
	}
}

func TestSteerMessageReportsNoActiveTurn(t *testing.T) {
	h := newSteerTestHandler(t, &fakeChannelSteerer{steerErr: ingress.ErrNoActiveTurn})
	rec := postSteer(t, h, `{"room_id":"room-1","participant_id":"pt-agent","content":"too late"}`)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "no_active_turn") {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestSteerMessageRejectsMissingFieldsAndIdleDeployments(t *testing.T) {
	h := newSteerTestHandler(t, &fakeChannelSteerer{})
	if rec := postSteer(t, h, `{"room_id":"room-1"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("missing fields status=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec := postSteer(t, h, `{"room_id":"missing","participant_id":"pt-agent","content":"x"}`); rec.Code != http.StatusNotFound {
		t.Fatalf("missing room status=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec := postSteer(t, h, `{"room_id":"room-1","participant_id":"pt-outsider","content":"x"}`); rec.Code != http.StatusNotFound {
		t.Fatalf("non-member status=%d body=%s", rec.Code, rec.Body.String())
	}
	idle := newSteerTestHandler(t, nil)
	if rec := postSteer(t, idle, `{"room_id":"room-1","participant_id":"pt-agent","content":"x"}`); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("no steerer status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestSteerMessageReportsRuntimeRejection(t *testing.T) {
	steerer := &fakeChannelSteerer{receipt: make(chan error, 1)}
	steerer.receipt <- errors.New("turn/steer failed")
	h := newSteerTestHandler(t, steerer)
	rec := postSteer(t, h, `{"room_id":"room-1","participant_id":"pt-agent","content":"change direction"}`)
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "steer_rejected") {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestSteerMessageReportsTurnNotSteerable(t *testing.T) {
	steerer := &fakeChannelSteerer{receipt: make(chan error, 1)}
	steerer.receipt <- ingress.ErrTurnNotSteerable
	h := newSteerTestHandler(t, steerer)
	rec := postSteer(t, h, `{"room_id":"room-1","participant_id":"pt-agent","content":"change direction"}`)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "turn_not_steerable") {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestSteerMessageReportsRuntimeWithoutSteerSupport(t *testing.T) {
	steerer := &fakeChannelSteerer{receipt: make(chan error, 1)}
	steerer.receipt <- ingress.ErrSteerUnsupported
	h := newSteerTestHandler(t, steerer)
	rec := postSteer(t, h, `{"room_id":"room-1","participant_id":"pt-agent","content":"change direction"}`)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "steer_unsupported") {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestSteerMessageDoesNotCallAnUnconfirmedTimeoutARejection(t *testing.T) {
	steerer := &fakeChannelSteerer{receipt: make(chan error, 1)}
	steerer.receipt <- ingress.ErrSteerUncertain
	h := newSteerTestHandler(t, steerer)
	rec := postSteer(t, h, `{"room_id":"room-1","participant_id":"pt-agent","content":"change direction"}`)
	if rec.Code != http.StatusGatewayTimeout || !strings.Contains(rec.Body.String(), "steer_timeout") {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
}
