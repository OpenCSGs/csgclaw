package api

import (
	"fmt"
	"testing"
	"time"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/im"
	"csgclaw/internal/participant"
)

func TestPendingParticipantMessageStaysOutOfHistoryUntilTurnStarts(t *testing.T) {
	imSvc := im.NewServiceFromBootstrap(im.Bootstrap{
		CurrentUserID: "user-admin",
		Users: []im.User{
			{ID: "user-admin", Name: "admin", Role: "admin"},
			{ID: "user-manager", Name: "Manager", Role: "manager"},
		},
		Rooms: []im.Room{{
			ID:       "room-outbox",
			IsDirect: true,
			Members:  []string{"user-admin", "user-manager"},
		}},
	})
	store := participant.NewMemoryStore([]apitypes.Participant{{
		ID:             "pt-manager",
		Channel:        participant.ChannelCSGClaw,
		ChannelUserRef: "user-manager",
		AgentID:        "agent-manager",
	}})
	participantSvc := participant.NewService(store, participant.WithIMService(imSvc))
	bridge := im.NewParticipantBridge("")
	bus := im.NewBus()
	handler := &Handler{im: imSvc, participant: participantSvc, participantBridge: bridge, imBus: bus}

	events, cancelEvents := bridge.Subscribe("pt-manager")
	defer cancelEvents()
	busEvents, cancelBus := bus.Subscribe()
	defer cancelBus()

	message, err := imSvc.CreateMessage(im.CreateMessageRequest{
		RoomID:        "room-outbox",
		SenderID:      "user-admin",
		Content:       "queued until the current turn ends",
		DeferDelivery: true,
	})
	if err != nil {
		t.Fatalf("CreateMessage() error = %v", err)
	}
	if !message.Pending {
		t.Fatal("message.pending = false, want true")
	}
	if messages, err := imSvc.ListMessages("room-outbox"); err != nil || len(messages) != 0 {
		t.Fatalf("ListMessages() = %+v, %v; want empty history before dispatch", messages, err)
	}
	if page, err := imSvc.ListMessagePage("room-outbox", im.MessagePageOptions{Limit: 20}); err != nil || len(page.Messages) != 0 {
		t.Fatalf("ListMessagePage() = %+v, %v; want empty history before dispatch", page, err)
	}
	if outline, err := imSvc.MessageOutline("room-outbox"); err != nil || len(outline) != 0 {
		t.Fatalf("MessageOutline() = %+v, %v; want empty outline before dispatch", outline, err)
	}
	select {
	case event := <-busEvents:
		t.Fatalf("unexpected message.created before dispatch: %+v", event)
	default:
	}

	room, ok := imSvc.Room("room-outbox")
	if !ok {
		t.Fatal("room missing")
	}
	sender, ok := imSvc.User("user-admin")
	if !ok {
		t.Fatal("sender missing")
	}
	if addressed, enqueued := handler.enqueuePendingParticipantMessage(room, sender, message); !addressed || !enqueued {
		t.Fatalf("enqueuePendingParticipantMessage() = addressed %v, enqueued %v; want both true", addressed, enqueued)
	}

	var queued im.ParticipantEvent
	select {
	case queued = <-events:
	case <-time.After(time.Second):
		t.Fatal("participant event was not queued")
	}
	if queued.MessageID != message.ID || queued.OnStarted == nil {
		t.Fatalf("queued event = %+v, want message id and OnStarted", queued)
	}
	if messages, err := imSvc.ListMessages("room-outbox"); err != nil || len(messages) != 0 {
		t.Fatalf("history changed while waiting: %+v, %v", messages, err)
	}

	queued.OnStarted()

	messages, err := imSvc.ListMessages("room-outbox")
	if err != nil || len(messages) != 1 || messages[0].ID != message.ID || messages[0].Pending {
		t.Fatalf("history after dispatch = %+v, %v; want one visible message", messages, err)
	}
	var created im.Event
	select {
	case created = <-busEvents:
	case <-time.After(time.Second):
		t.Fatal("message.created was not published on dispatch")
	}
	if created.Type != im.EventTypeMessageCreated || created.Message == nil || created.Message.ID != message.ID || !created.SkipParticipantRouting {
		t.Fatalf("published event = %+v, want skip-participant-routing message.created", created)
	}

	// The delivery event must not enqueue the same turn a second time.
	handler.PublishParticipantEvent(created)
	select {
	case duplicate := <-events:
		t.Fatalf("delivery re-enqueued participant turn: %+v", duplicate)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestPendingBridgeOverflowKeepsSharedOutboxVisible(t *testing.T) {
	imSvc := im.NewServiceFromBootstrap(im.Bootstrap{
		CurrentUserID: "user-admin",
		Users: []im.User{
			{ID: "user-admin", Name: "admin", Role: "admin"},
			{ID: "user-manager", Name: "Manager", Role: "manager"},
		},
		Rooms: []im.Room{{
			ID:       "room-overflow",
			IsDirect: true,
			Members:  []string{"user-admin", "user-manager"},
		}},
	})
	store := participant.NewMemoryStore([]apitypes.Participant{{
		ID:             "pt-manager",
		Channel:        participant.ChannelCSGClaw,
		ChannelUserRef: "user-manager",
		AgentID:        "agent-manager",
	}})
	participantSvc := participant.NewService(store, participant.WithIMService(imSvc))
	bridge := im.NewParticipantBridge("")
	handler := &Handler{im: imSvc, participant: participantSvc, participantBridge: bridge}

	room, ok := imSvc.Room("room-overflow")
	if !ok {
		t.Fatal("room missing")
	}
	sender, ok := imSvc.User("user-admin")
	if !ok {
		t.Fatal("sender missing")
	}

	var first im.Message
	for index := 0; index < 70; index++ {
		message, err := imSvc.CreateMessage(im.CreateMessageRequest{
			RoomID:        "room-overflow",
			SenderID:      "user-admin",
			Content:       fmt.Sprintf("queued-%d", index),
			DeferDelivery: true,
		})
		if err != nil {
			t.Fatalf("CreateMessage(%d) error = %v", index, err)
		}
		if index == 0 {
			first = message
		}
		if addressed, _ := handler.enqueuePendingParticipantMessage(room, sender, message); !addressed {
			t.Fatalf("enqueue %d was not addressed to an agent", index)
		}
	}

	messages, err := imSvc.ListMessages("room-overflow")
	if err != nil {
		t.Fatalf("ListMessages() error = %v", err)
	}
	var visible bool
	for _, message := range messages {
		if message.ID == first.ID && !message.Pending {
			visible = true
			break
		}
	}
	if !visible {
		t.Fatal("overflowed outbox row was not kept as visible history")
	}
	if pending := imSvc.PendingOutboxMessages(); len(pending) != 64 {
		t.Fatalf("pending rows = %d, want 64 after overflow", len(pending))
	}
}

func TestDiscardUnqueuedPendingMessageLeavesNoGhostRow(t *testing.T) {
	imSvc := im.NewServiceFromBootstrap(im.Bootstrap{
		CurrentUserID: "user-admin",
		Users:         []im.User{{ID: "user-admin", Name: "admin", Role: "admin"}},
		Rooms:         []im.Room{{ID: "room-full", IsDirect: true, Members: []string{"user-admin"}}},
	})
	handler := &Handler{im: imSvc}
	message, err := imSvc.CreateMessage(im.CreateMessageRequest{
		RoomID: "room-full", SenderID: "user-admin", Content: "queue rejected", DeferDelivery: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	handler.discardUnqueuedPendingMessage("room-full", message.ID)
	if imSvc.MessageExists("room-full", message.ID) {
		t.Fatal("rejected pending row still exists")
	}
	if pending := imSvc.PendingOutboxMessages(); len(pending) != 0 {
		t.Fatalf("pending rows = %+v, want none", pending)
	}
}

func TestRestorePendingParticipantMessagesRebuildsQueueInOrder(t *testing.T) {
	imSvc := im.NewServiceFromBootstrap(im.Bootstrap{
		CurrentUserID: "user-admin",
		Users: []im.User{
			{ID: "user-admin", Name: "admin", Role: "admin"},
			{ID: "user-manager", Name: "Manager", Role: "manager"},
		},
		Rooms: []im.Room{{
			ID:       "room-restore",
			IsDirect: true,
			Members:  []string{"user-admin", "user-manager"},
		}},
	})
	store := participant.NewMemoryStore([]apitypes.Participant{{
		ID:             "pt-manager",
		Channel:        participant.ChannelCSGClaw,
		ChannelUserRef: "user-manager",
		AgentID:        "agent-manager",
	}})
	participantSvc := participant.NewService(store, participant.WithIMService(imSvc))
	bridge := im.NewParticipantBridge("")
	handler := &Handler{
		im: imSvc, participant: participantSvc, participantBridge: bridge,
		channelQueue: &fakeChannelQueue{},
	}
	events, cancelEvents := bridge.Subscribe("pt-manager")
	defer cancelEvents()

	first, err := imSvc.CreateMessage(im.CreateMessageRequest{
		RoomID: "room-restore", SenderID: "user-admin", Content: "first pending", DeferDelivery: true,
	})
	if err != nil {
		t.Fatalf("CreateMessage(first) error = %v", err)
	}
	second, err := imSvc.CreateMessage(im.CreateMessageRequest{
		RoomID: "room-restore", SenderID: "user-admin", Content: "second pending", DeferDelivery: true,
	})
	if err != nil {
		t.Fatalf("CreateMessage(second) error = %v", err)
	}

	handler.RestorePendingParticipantMessages()

	var restored []im.ParticipantEvent
	for len(restored) < 2 {
		select {
		case event := <-events:
			restored = append(restored, event)
		case <-time.After(time.Second):
			t.Fatalf("restored events = %+v, want two events", restored)
		}
	}
	if restored[0].MessageID != first.ID || restored[1].MessageID != second.ID {
		t.Fatalf("restore order = [%s %s], want [%s %s]", restored[0].MessageID, restored[1].MessageID, first.ID, second.ID)
	}
	for _, event := range restored {
		if event.OnStarted == nil {
			t.Fatalf("restored event missing OnStarted: %+v", event)
		}
	}
	if messages, err := imSvc.ListMessages("room-restore"); err != nil || len(messages) != 0 {
		t.Fatalf("history before restored turns = %+v, %v; want empty", messages, err)
	}
	restored[0].OnStarted()
	if messages, err := imSvc.ListMessages("room-restore"); err != nil || len(messages) != 1 || messages[0].ID != first.ID {
		t.Fatalf("history after first restored turn = %+v, %v", messages, err)
	}
	restored[1].OnStarted()
	if messages, err := imSvc.ListMessages("room-restore"); err != nil || len(messages) != 2 || messages[1].ID != second.ID {
		t.Fatalf("history after second restored turn = %+v, %v", messages, err)
	}

	// Startup restore is idempotent: a second call must not enqueue duplicates.
	handler.RestorePendingParticipantMessages()
	select {
	case duplicate := <-events:
		t.Fatalf("second restore enqueued duplicate: %+v", duplicate)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestRestorePendingParticipantMessagesWaitsForQueue(t *testing.T) {
	imSvc := im.NewServiceFromBootstrap(im.Bootstrap{
		CurrentUserID: "user-admin",
		Users: []im.User{
			{ID: "user-admin", Name: "admin", Role: "admin"},
			{ID: "user-manager", Name: "Manager", Role: "manager"},
		},
		Rooms: []im.Room{{
			ID:       "room-restore-late",
			IsDirect: true,
			Members:  []string{"user-admin", "user-manager"},
		}},
	})
	store := participant.NewMemoryStore([]apitypes.Participant{{
		ID:             "pt-manager",
		Channel:        participant.ChannelCSGClaw,
		ChannelUserRef: "user-manager",
		AgentID:        "agent-manager",
	}})
	participantSvc := participant.NewService(store, participant.WithIMService(imSvc))
	bridge := im.NewParticipantBridge("")
	handler := &Handler{im: imSvc, participant: participantSvc, participantBridge: bridge}
	events, cancelEvents := bridge.Subscribe("pt-manager")
	defer cancelEvents()

	message, err := imSvc.CreateMessage(im.CreateMessageRequest{
		RoomID: "room-restore-late", SenderID: "user-admin", Content: "late queue", DeferDelivery: true,
	})
	if err != nil {
		t.Fatalf("CreateMessage() error = %v", err)
	}

	// A restore attempted before queue wiring must not consume the once guard.
	handler.RestorePendingParticipantMessages()
	select {
	case event := <-events:
		t.Fatalf("restore without queue dispatched event: %+v", event)
	case <-time.After(100 * time.Millisecond):
	}
	if pending := imSvc.PendingOutboxMessages(); len(pending) != 1 || pending[0].Message.ID != message.ID {
		t.Fatalf("pending rows after early restore = %+v", pending)
	}

	handler.channelQueue = &fakeChannelQueue{}
	handler.RestorePendingParticipantMessages()
	select {
	case event := <-events:
		if event.MessageID != message.ID {
			t.Fatalf("restored event message = %s, want %s", event.MessageID, message.ID)
		}
	case <-time.After(time.Second):
		t.Fatal("restore did not enqueue after queue wiring")
	}
}

func TestDiscardUnqueuedPendingMessageKeepsDeliveredMessage(t *testing.T) {
	imSvc := im.NewServiceFromBootstrap(im.Bootstrap{
		CurrentUserID: "user-admin",
		Users: []im.User{
			{ID: "user-admin", Name: "admin", Role: "admin"},
			{ID: "user-manager", Name: "Manager", Role: "manager"},
		},
		Rooms: []im.Room{{ID: "room-delivered", IsDirect: true, Members: []string{"user-admin", "user-manager"}}},
	})
	handler := &Handler{im: imSvc}
	message, err := imSvc.CreateMessage(im.CreateMessageRequest{
		RoomID:        "room-delivered",
		SenderID:      "user-admin",
		Content:       "already visible",
		DeferDelivery: true,
	})
	if err != nil {
		t.Fatalf("CreateMessage() error = %v", err)
	}
	if _, changed, err := imSvc.MarkMessageDelivered("room-delivered", message.ID); err != nil || !changed {
		t.Fatalf("MarkMessageDelivered() changed=%v err=%v", changed, err)
	}
	// Cleanup must never delete a message that is already visible history.
	handler.discardUnqueuedPendingMessage("room-delivered", message.ID)
	messages, err := imSvc.ListMessages("room-delivered")
	if err != nil {
		t.Fatalf("ListMessages() error = %v", err)
	}
	if len(messages) != 1 || messages[0].ID != message.ID {
		t.Fatalf("delivered message was removed by stale pending cleanup: %+v", messages)
	}
}

func TestBridgeBacklogCountsAsQueuedWork(t *testing.T) {
	bridge := im.NewParticipantBridge("")
	room := im.Room{ID: "room-backlog", IsDirect: true, Members: []string{"user-admin", "user-manager"}}
	sender := im.User{ID: "user-admin", Name: "admin"}
	message := im.Message{ID: "msg-backlog", SenderID: "user-admin", Content: "buffered", Kind: im.MessageKindMessage}
	if bridge.EnqueueMessageEventWithStart(room, sender, message, "pt-manager", func() error { return nil }) {
		t.Fatal("event was accepted by a subscriber instead of entering bridge backlog")
	}
	if !bridge.HasBacklogFor("pt-manager", room.ID, "") {
		t.Fatal("bridge backlog not reported")
	}
	handler := &Handler{participantBridge: bridge}
	if !handler.participantTargetHasQueuedWork(participantBridgeTarget{bridgeID: "pt-manager"}, room.ID, "") {
		t.Fatal("bridge backlog did not make the participant busy")
	}
}
