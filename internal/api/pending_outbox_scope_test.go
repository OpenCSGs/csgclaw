package api

import (
	"strings"
	"testing"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/im"
	"csgclaw/internal/participant"
	"csgclaw/internal/worklease"
)

// scopeTestWork publishes leases per participant so the deferral decision can be
// checked against where the running turn actually is.
type scopeTestWork struct {
	worklease.ParticipantWorkReporter
	work map[string][]apitypes.ParticipantWorkUpdate
}

func (w *scopeTestWork) ActiveWorkForParticipant(id string) []apitypes.ParticipantWorkUpdate {
	return w.work[id]
}

// newScopeTestHandler wires a room whose agent members map to bridge targets
// through the pt-<name> / user-<name> pairing production uses.
func newScopeTestHandler(t *testing.T, room im.Room, agents ...string) *Handler {
	t.Helper()
	users := []im.User{{ID: "user-admin", Name: "admin", Role: "admin"}}
	members := []string{"user-admin"}
	store := participant.NewMemoryStore(nil)
	for _, id := range agents {
		userID := "user-" + strings.TrimPrefix(id, "pt-")
		users = append(users, im.User{ID: userID, Name: id, Role: "worker"})
		members = append(members, userID)
		if err := store.Save(apitypes.Participant{ID: id, Channel: participant.ChannelCSGClaw, Type: participant.TypeAgent, Name: id, ChannelUserRef: userID}); err != nil {
			t.Fatal(err)
		}
	}
	room.Members = members
	imSvc := im.NewServiceFromBootstrap(im.Bootstrap{CurrentUserID: "user-admin", Users: users, Rooms: []im.Room{room}})
	return &Handler{
		im:                imSvc,
		participant:       participant.NewService(store, participant.WithIMService(imSvc)),
		participantBridge: im.NewParticipantBridge(""),
	}
}

// The outbox row is one shared object. It is only safe where exactly one agent
// receives the message and where the room routes by one turn per message, so
// the deferral decision is scoped to that shape. A lease elsewhere must not
// park a message the worker here is free to start.
func TestShouldDeferParticipantMessageIsScopedToOneAgentInThisConversation(t *testing.T) {
	req := im.CreateMessageRequest{RoomID: "room-1", SenderID: "user-admin", Content: "hello"}
	here := apitypes.ParticipantWorkUpdate{ParticipantID: "pt-a", RoomID: "room-1", LeaseID: "lease-1", RequestID: "msg-1"}
	elsewhere := apitypes.ParticipantWorkUpdate{ParticipantID: "pt-a", RoomID: "room-2", LeaseID: "lease-2", RequestID: "msg-2"}

	cases := []struct {
		name   string
		room   im.Room
		agents []string
		work   []apitypes.ParticipantWorkUpdate
		want   bool
	}{
		{name: "single agent busy in this room", room: im.Room{ID: "room-1", IsDirect: true}, agents: []string{"pt-a"}, work: []apitypes.ParticipantWorkUpdate{here}, want: true},
		{name: "single agent busy in another room", room: im.Room{ID: "room-1", IsDirect: true}, agents: []string{"pt-a"}, work: []apitypes.ParticipantWorkUpdate{elsewhere}, want: false},
		{name: "single agent idle", room: im.Room{ID: "room-1", IsDirect: true}, agents: []string{"pt-a"}, want: false},
		{name: "two agents share one row", room: im.Room{ID: "room-1", IsDirect: true}, agents: []string{"pt-a", "pt-b"}, work: []apitypes.ParticipantWorkUpdate{here, {ParticipantID: "pt-b", RoomID: "room-1", LeaseID: "lease-3", RequestID: "msg-3"}}, want: false},
		{name: "scion room routes by unread inbox", room: im.Room{ID: "room-1", Type: apitypes.RoomTypeScion}, agents: []string{"pt-a"}, work: []apitypes.ParticipantWorkUpdate{here}, want: false},
		{name: "archived room has no live turn to wait for", room: im.Room{ID: "room-1", IsDirect: true, Archived: true}, agents: []string{"pt-a"}, work: []apitypes.ParticipantWorkUpdate{here}, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newScopeTestHandler(t, tc.room, tc.agents...)
			work := map[string][]apitypes.ParticipantWorkUpdate{}
			for _, update := range tc.work {
				work[update.ParticipantID] = append(work[update.ParticipantID], update)
			}
			h.participantWork = &scopeTestWork{work: work}
			if got := h.shouldDeferParticipantMessage(req); got != tc.want {
				t.Fatalf("shouldDeferParticipantMessage() = %v, want %v", got, tc.want)
			}
		})
	}
}

// enqueue reports false when the bridge buffered the event for a worker that
// has not subscribed yet. That state is deliverable, not rejected: the row must
// survive and reach the worker once it subscribes.
func TestBufferedBridgeEventKeepsTheOutboxRowDeliverable(t *testing.T) {
	h := newScopeTestHandler(t, im.Room{ID: "room-1", IsDirect: true}, "pt-a")
	h.participantWork = &scopeTestWork{work: map[string][]apitypes.ParticipantWorkUpdate{
		"pt-a": {{ParticipantID: "pt-a", RoomID: "room-1", LeaseID: "lease-1", RequestID: "msg-1"}},
	}}
	message, err := h.im.CreateMessage(im.CreateMessageRequest{RoomID: "room-1", SenderID: "user-admin", Content: "buffered until a worker subscribes", DeferDelivery: true})
	if err != nil {
		t.Fatal(err)
	}
	room, ok := h.im.Room("room-1")
	if !ok {
		t.Fatal("room missing")
	}
	sender, ok := h.im.User("user-admin")
	if !ok {
		t.Fatal("sender missing")
	}

	addressed, enqueued := h.enqueuePendingParticipantMessage(room, sender, message)
	if !addressed {
		t.Fatal("the agent is addressed by this message")
	}
	if enqueued {
		t.Fatal("fixture: the bridge should buffer the event because no worker subscribed")
	}
	if !h.participantBridge.HasBacklogFor("pt-a", "room-1", "") {
		t.Fatal("buffered event is not held as backlog")
	}
	if pending := h.im.PendingOutboxMessages(); len(pending) != 1 || pending[0].Message.ID != message.ID {
		t.Fatalf("buffered row left the outbox: %+v", pending)
	}

	// Subscribing drains the buffer into the worker's channel; starting the
	// turn is what makes the row visible.
	events, cancel := h.participantBridge.Subscribe("pt-a")
	defer cancel()
	var queued im.ParticipantEvent
	select {
	case queued = <-events:
	default:
		t.Fatal("subscribing did not drain the buffered event")
	}
	if queued.MessageID != message.ID || queued.OnStarted == nil {
		t.Fatalf("buffered event = %+v, want the outbox row with OnStarted", queued)
	}
	if err := queued.OnStarted(); err != nil {
		t.Fatalf("OnStarted() error = %v", err)
	}
	if messages, err := h.im.ListMessages("room-1"); err != nil || len(messages) != 1 || messages[0].ID != message.ID || messages[0].Pending {
		t.Fatalf("buffered row did not become visible when the turn started: %+v, %v", messages, err)
	}
}

// A buffered event belongs to one conversation. Counting it as busy for the
// whole participant parked a thread reply behind a main-room backlog: the reply
// came back 202 and never reached history. The backlog check has to filter by
// room and thread, exactly like the lease check beside it.
func TestBufferedBridgeEventIsScopedToItsConversation(t *testing.T) {
	h := newScopeTestHandler(t, im.Room{ID: "room-1", IsDirect: true}, "pt-a")
	message, err := h.im.CreateMessage(im.CreateMessageRequest{RoomID: "room-1", SenderID: "user-admin", Content: "main room", DeferDelivery: true})
	if err != nil {
		t.Fatal(err)
	}
	room, ok := h.im.Room("room-1")
	if !ok {
		t.Fatal("room missing")
	}
	sender, ok := h.im.User("user-admin")
	if !ok {
		t.Fatal("sender missing")
	}
	if addressed, enqueued := h.enqueuePendingParticipantMessage(room, sender, message); !addressed || enqueued {
		t.Fatalf("fixture: addressed=%v enqueued=%v, want a buffered event", addressed, enqueued)
	}

	target := participantBridgeTarget{bridgeID: "pt-a"}
	if !h.participantTargetHasQueuedWork(target, "room-1", "") {
		t.Fatal("backlog in this room must keep the next message in the outbox")
	}
	if h.participantTargetHasQueuedWork(target, "room-2", "") {
		t.Fatal("a backlog in another room must not park this message")
	}
	if h.participantTargetHasQueuedWork(target, "room-1", "root") {
		t.Fatal("a main-room backlog must not park a thread reply")
	}
}
