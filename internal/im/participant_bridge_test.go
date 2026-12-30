package im

import (
	"csgclaw/internal/apitypes"
	"csgclaw/internal/modelcap"
	"fmt"
	"testing"
	"time"
)

func TestScheduledTurnLifecycleMustBeConfigured(t *testing.T) {
	b := &ParticipantBridge{}
	if allowed, err := b.BeginScheduledTurn("room", "ordinary-message", "agent"); err != nil || !allowed {
		t.Fatalf("ordinary message: allowed=%t err=%v", allowed, err)
	}
	if allowed, err := b.BeginScheduledTurn("room", "agent-task-task-scheduled-run-1-created", "agent"); err == nil || allowed {
		t.Fatalf("unconfigured scheduled message: allowed=%t err=%v", allowed, err)
	}
}

func TestChatTypeForRoomRespectsIsDirect(t *testing.T) {
	tests := []struct {
		name string
		room Room
		want string
	}{
		{
			name: "direct room stays direct",
			room: Room{
				ID:       "room-direct",
				IsDirect: true,
				Members:  []string{"u-admin", "u-bot"},
			},
			want: "direct",
		},
		{
			name: "two member group stays group",
			room: Room{
				ID:       "room-group",
				IsDirect: false,
				Members:  []string{"u-admin", "u-bot"},
			},
			want: "group",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := chatTypeForRoom(tc.room); got != tc.want {
				t.Fatalf("chatTypeForRoom() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestShouldNotifyParticipantRequiresMentionWhenRoomFanoutIsDisabled(t *testing.T) {
	room := Room{
		ID:       "room-group",
		IsDirect: false,
		Members:  []string{"u-admin", "u-bot"},
	}

	message := Message{
		ID:        "msg-1",
		SenderID:  "u-admin",
		Content:   "hello",
		CreatedAt: time.Now().UTC(),
	}

	if shouldNotifyParticipant(room, User{ID: "u-admin", Role: "admin"}, message, "u-bot") {
		t.Fatal("shouldNotifyParticipant() = true, want false without mention")
	}

	message.Mentions = []Mention{{ID: "u-bot", Name: "bot"}}
	if !shouldNotifyParticipant(room, User{ID: "u-admin", Role: "admin"}, message, "u-bot") {
		t.Fatal("shouldNotifyParticipant() = false, want true for mentioned room member")
	}

	message.Mentions = nil
	room.NotifyAllAgents = true
	if !shouldNotifyParticipant(room, User{ID: "u-admin", Role: "admin"}, message, "u-bot") {
		t.Fatal("shouldNotifyParticipant() = false, want true when room fanout is enabled")
	}
}

func TestPublishMessageEventMarksRoomFanoutAsMentioned(t *testing.T) {
	bridge := NewParticipantBridge("")
	events, cancel := bridge.Subscribe("u-bot")
	defer cancel()

	room := Room{
		ID:              "room-group",
		IsDirect:        false,
		NotifyAllAgents: true,
		Members:         []string{"u-admin", "u-bot"},
	}
	sender := User{ID: "u-admin", Name: "Admin"}
	message := Message{
		ID:        "msg-1",
		SenderID:  "u-admin",
		Content:   "hello",
		CreatedAt: time.Now().UTC(),
	}

	bridge.PublishMessageEvent(room, sender, message)

	select {
	case evt := <-events:
		if evt.ChatType != "group" {
			t.Fatalf("PublishMessageEvent() chat_type = %q, want group", evt.ChatType)
		}
		if !evt.Mentioned || !evt.Context.Mentioned {
			t.Fatalf("PublishMessageEvent() mentioned = %v/%v, want true/true", evt.Mentioned, evt.Context.Mentioned)
		}
	case <-time.After(time.Second):
		t.Fatal("PublishMessageEvent() timed out waiting for event")
	}
}

func TestPublishMessageEventUsesSlashContentVerbatim(t *testing.T) {
	bridge := NewParticipantBridge("")
	events, cancel := bridge.Subscribe("u-bot")
	defer cancel()

	room := Room{
		ID:       "room-direct",
		IsDirect: true,
		Members:  []string{"u-admin", "u-bot"},
	}
	sender := User{ID: "u-admin", Name: "Admin"}
	message := Message{
		ID:        "msg-skill",
		SenderID:  "u-admin",
		Content:   "/skill-creator make a skill",
		CreatedAt: time.Now().UTC(),
	}

	bridge.PublishMessageEvent(room, sender, message)

	select {
	case evt := <-events:
		if evt.Text != "/skill-creator make a skill" {
			t.Fatalf("Text = %q, want original slash content", evt.Text)
		}
	case <-time.After(time.Second):
		t.Fatal("PublishMessageEvent() timed out waiting for event")
	}
}

func TestPublishMessageEventIncludesThreadRootAndContext(t *testing.T) {
	bridge := NewParticipantBridge("")
	events, cancel := bridge.Subscribe("u-bot")
	defer cancel()

	root := Message{
		ID:        "msg-root",
		SenderID:  "u-ux",
		Content:   "root context",
		CreatedAt: time.Now().UTC(),
	}
	reply := Message{
		ID:        "msg-reply",
		SenderID:  "u-admin",
		Content:   "thread reply",
		CreatedAt: time.Now().UTC().Add(time.Second),
		Mentions:  []Mention{{ID: "u-bot", Name: "bot"}},
		RelatesTo: &MessageRelation{
			RelType: RelationTypeThread,
			EventID: root.ID,
		},
	}
	room := Room{
		ID:       "room-group",
		IsDirect: false,
		Members:  []string{"u-admin", "u-ux", "u-bot"},
		Messages: []Message{root, reply},
		Threads: []ThreadState{{
			RootMessageID: root.ID,
			Context:       []Message{root},
			Summary: ThreadContextSummary{
				RootExcerpt:  "root context",
				MessageCount: 1,
			},
		}},
	}
	sender := User{ID: "u-admin", Name: "Admin"}

	bridge.PublishMessageEvent(room, sender, reply)

	select {
	case evt := <-events:
		if evt.ThreadRootID != root.ID {
			t.Fatalf("ThreadRootID = %q, want %q", evt.ThreadRootID, root.ID)
		}
		if len(evt.Mentions) != 1 || evt.Mentions[0] != "user-bot" {
			t.Fatalf("Mentions = %+v, want [user-bot]", evt.Mentions)
		}
		if evt.Channel != "csgclaw" || evt.ChatID != room.ID {
			t.Fatalf("Codex event address = channel %q chat_id %q, want csgclaw %q", evt.Channel, evt.ChatID, room.ID)
		}
		if evt.Context.Channel != "csgclaw" ||
			evt.Context.ChatID != room.ID ||
			evt.Context.ChatType != "group" ||
			evt.Context.TopicID != root.ID ||
			evt.Context.MessageID != reply.ID ||
			evt.Context.SenderID != sender.ID {
			t.Fatalf("Codex context = %+v, want thread topic context", evt.Context)
		}
		if evt.ThreadContext == nil || evt.ThreadContext.RootMessageID != root.ID || len(evt.ThreadContext.Context) != 1 {
			t.Fatalf("ThreadContext = %+v, want root context", evt.ThreadContext)
		}
	case <-time.After(time.Second):
		t.Fatal("PublishMessageEvent() timed out waiting for event")
	}
}

func TestPublishMessageEventIncludesAttachments(t *testing.T) {
	bridge := NewParticipantBridge("")
	events, cancel := bridge.Subscribe("u-bot")
	defer cancel()

	attachment := MessageAttachment{
		ID:            "att-1",
		Name:          "diagram.png",
		Kind:          "image",
		MediaType:     "image/png",
		SizeBytes:     42,
		SHA256:        "abc123",
		DownloadURL:   "/api/v1/attachments/att-1",
		WorkspacePath: ".csgclaw/attachments/room-group/msg-1/att-1-diagram.png",
	}
	root := Message{
		ID:          "msg-root",
		SenderID:    "u-admin",
		Content:     "root context",
		CreatedAt:   time.Now().UTC(),
		Attachments: []MessageAttachment{attachment},
	}
	reply := Message{
		ID:        "msg-1",
		SenderID:  "u-admin",
		Content:   "see attached",
		CreatedAt: time.Now().UTC().Add(time.Second),
		Attachments: []MessageAttachment{{
			ID:          "att-2",
			Name:        "notes.txt",
			Kind:        "file",
			MediaType:   "text/plain",
			SizeBytes:   12,
			SHA256:      "def456",
			DownloadURL: "/api/v1/attachments/att-2",
		}},
		RelatesTo: &MessageRelation{
			RelType: RelationTypeThread,
			EventID: root.ID,
		},
	}
	room := Room{
		ID:              "room-group",
		IsDirect:        false,
		NotifyAllAgents: true,
		Members:         []string{"u-admin", "u-bot"},
		Messages:        []Message{root, reply},
		Threads: []ThreadState{{
			RootMessageID: root.ID,
			Context:       []Message{root},
		}},
	}
	sender := User{ID: "u-admin", Name: "Admin"}

	bridge.PublishMessageEvent(room, sender, reply)

	select {
	case evt := <-events:
		if len(evt.Attachments) != 1 || evt.Attachments[0].ID != "att-2" {
			t.Fatalf("Attachments = %+v, want reply attachment", evt.Attachments)
		}
		if evt.ThreadContext == nil || len(evt.ThreadContext.Context) != 1 {
			t.Fatalf("ThreadContext = %+v, want root context", evt.ThreadContext)
		}
		if len(evt.ThreadContext.Context[0].Attachments) != 1 || evt.ThreadContext.Context[0].Attachments[0].ID != "att-1" {
			t.Fatalf("ThreadContext.Context attachments = %+v, want root attachment", evt.ThreadContext.Context[0].Attachments)
		}
	case <-time.After(time.Second):
		t.Fatal("PublishMessageEvent() timed out waiting for event")
	}
}

func TestEnqueueMessageEventWithTextKeepsGroupMentionVisible(t *testing.T) {
	bridge := NewParticipantBridge("")
	events, cancel := bridge.Subscribe("u-qa")
	defer cancel()

	room := Room{
		ID:       "room-group",
		IsDirect: false,
		Members:  []string{"u-admin", "u-qa"},
	}
	sender := User{ID: "u-admin", Name: "Admin"}
	message := Message{
		ID:        "msg-new",
		SenderID:  "u-admin",
		Content:   `<slash-command name="new" arg="conversation"></slash-command> <at user_id="user-qa">qa</at>`,
		CreatedAt: time.Now().UTC(),
		Mentions:  []Mention{{ID: "u-qa", Name: "qa"}},
	}

	if !bridge.EnqueueMessageEventWithText(room, sender, message, "u-qa", "/clear") {
		t.Fatal("EnqueueMessageEventWithText() = false, want true for subscribed participant")
	}

	select {
	case evt := <-events:
		if evt.Text != `/clear <at user_id="user-qa">qa</at>` {
			t.Fatalf("Text = %q, want action text with mention tag", evt.Text)
		}
		if len(evt.Mentions) != 1 || evt.Mentions[0] != "user-qa" || !evt.Context.Mentioned {
			t.Fatalf("Mentions = %+v context = %+v, want user-qa mentioned", evt.Mentions, evt.Context)
		}
	case <-time.After(time.Second):
		t.Fatal("EnqueueMessageEventWithText() timed out waiting for event")
	}
}

func TestPublishMessageEventQueuesUntilParticipantSubscribes(t *testing.T) {
	bridge := NewParticipantBridge("")
	room := Room{
		ID:       "room-direct",
		IsDirect: true,
		Members:  []string{"u-admin", "u-bot"},
	}
	sender := User{ID: "u-admin", Name: "Admin"}
	message := Message{
		ID:        "msg-queued",
		SenderID:  "u-admin",
		Content:   "queued hello",
		CreatedAt: time.Now().UTC(),
	}

	missed := bridge.PublishMessageEvent(room, sender, message)
	if len(missed) != 1 || missed[0] != "u-bot" {
		t.Fatalf("PublishMessageEvent() missed = %v, want [u-bot]", missed)
	}

	events, cancel := bridge.Subscribe("u-bot")
	defer cancel()

	select {
	case evt := <-events:
		if evt.MessageID != "msg-queued" || evt.Text != "queued hello" {
			t.Fatalf("queued event = %+v, want msg-queued queued hello", evt)
		}
	case <-time.After(time.Second):
		t.Fatal("Subscribe() timed out waiting for queued event")
	}
}

func TestParticipantBridgeAckPreventsDuplicateReplay(t *testing.T) {
	bridge := NewParticipantBridge("")
	events, cancel := bridge.Subscribe("u-bot")
	defer cancel()

	room := Room{
		ID:       "room-direct",
		IsDirect: true,
		Members:  []string{"u-admin", "u-bot"},
	}
	sender := User{ID: "u-admin", Name: "Admin"}
	message := Message{
		ID:        "msg-acked",
		SenderID:  "u-admin",
		Content:   "acked hello",
		CreatedAt: time.Now().UTC(),
	}

	bridge.PublishMessageEvent(room, sender, message)
	select {
	case evt := <-events:
		bridge.Ack("u-bot", evt.MessageID)
	case <-time.After(time.Second):
		t.Fatal("PublishMessageEvent() timed out waiting for event")
	}

	bridge.EnqueueMessageEvent(room, sender, message, "u-bot")
	select {
	case evt := <-events:
		t.Fatalf("duplicate event = %+v, want none after ack", evt)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestParticipantBridgeRequeueDeliversUnackedEventAgain(t *testing.T) {
	bridge := NewParticipantBridge("")
	events, cancel := bridge.Subscribe("u-bot")

	room := Room{
		ID:       "room-direct",
		IsDirect: true,
		Members:  []string{"u-admin", "u-bot"},
	}
	sender := User{ID: "u-admin", Name: "Admin"}
	message := Message{
		ID:        "msg-requeue",
		SenderID:  "u-admin",
		Content:   "retry hello",
		CreatedAt: time.Now().UTC(),
	}

	bridge.PublishMessageEvent(room, sender, message)
	var got ParticipantEvent
	select {
	case got = <-events:
	case <-time.After(time.Second):
		t.Fatal("PublishMessageEvent() timed out waiting for event")
	}
	bridge.Requeue("u-bot", got)
	cancel()

	events, cancel = bridge.Subscribe("u-bot")
	defer cancel()
	select {
	case evt := <-events:
		if evt.MessageID != "msg-requeue" || evt.Text != "retry hello" {
			t.Fatalf("requeued event = %+v, want msg-requeue retry hello", evt)
		}
	case <-time.After(time.Second):
		t.Fatal("Subscribe() timed out waiting for requeued event")
	}
}

func TestParticipantBridgeOverflowRunsDroppedCallback(t *testing.T) {
	bridge := NewParticipantBridge("")
	room := Room{
		ID:       "room-direct",
		IsDirect: true,
		Members:  []string{"u-admin", "u-bot"},
	}
	sender := User{ID: "u-admin", Name: "Admin"}
	dropped := 0
	for index := 0; index <= maxPendingParticipantEventsPerParticipant; index++ {
		message := Message{
			ID:        fmt.Sprintf("msg-%d", index),
			SenderID:  "u-admin",
			Content:   "queued",
			CreatedAt: time.Now().UTC(),
		}
		bridge.EnqueueMessageEventWithLifecycle(room, sender, message, "u-bot", nil, func() {
			dropped++
		}, nil)
	}
	if dropped != 1 {
		t.Fatalf("dropped callback count = %d, want 1", dropped)
	}
	pending := bridge.PendingEvents("u-bot")
	if len(pending) != maxPendingParticipantEventsPerParticipant {
		t.Fatalf("pending len = %d, want %d", len(pending), maxPendingParticipantEventsPerParticipant)
	}
	if pending[0].MessageID != "msg-1" {
		t.Fatalf("oldest pending = %q, want msg-1 after dropping msg-0", pending[0].MessageID)
	}
}

func TestParticipantBridgeOverflowPrefersOverflowCallback(t *testing.T) {
	bridge := NewParticipantBridge("")
	room := Room{
		ID:       "room-direct",
		IsDirect: true,
		Members:  []string{"u-admin", "u-bot"},
	}
	sender := User{ID: "u-admin", Name: "Admin"}
	dropped, overflowed := 0, 0
	for index := 0; index <= maxPendingParticipantEventsPerParticipant; index++ {
		message := Message{
			ID:        fmt.Sprintf("msg-%d", index),
			SenderID:  "u-admin",
			Content:   "queued",
			CreatedAt: time.Now().UTC(),
		}
		bridge.EnqueueMessageEventWithLifecycle(room, sender, message, "u-bot", nil, func() {
			dropped++
		}, func() {
			overflowed++
		})
	}
	if overflowed != 1 || dropped != 0 {
		t.Fatalf("overflow callbacks = %d, dropped callbacks = %d; want 1, 0", overflowed, dropped)
	}
}

func TestParticipantBridgeOverflowCallbackRunsAfterUnlock(t *testing.T) {
	bridge := NewParticipantBridge("")
	room := Room{
		ID:       "room-direct",
		IsDirect: true,
		Members:  []string{"u-admin", "u-bot"},
	}
	sender := User{ID: "u-admin", Name: "Admin"}
	sawUnlocked := false
	for index := 0; index <= maxPendingParticipantEventsPerParticipant; index++ {
		message := Message{
			ID:        fmt.Sprintf("msg-%d", index),
			SenderID:  "u-admin",
			Content:   "queued",
			CreatedAt: time.Now().UTC(),
		}
		bridge.EnqueueMessageEventWithLifecycle(room, sender, message, "u-bot", nil, nil, func() {
			if bridge.mu.TryLock() {
				bridge.mu.Unlock()
				sawUnlocked = true
			}
		})
	}
	if !sawUnlocked {
		t.Fatal("overflow callback ran while the bridge mutex was held")
	}
}

func TestParticipantBridgeDrainOverflowRunsOverflowCallback(t *testing.T) {
	bridge := NewParticipantBridge("")
	participantID := canonicalIMParticipantID("u-bot")
	blocked := make(chan ParticipantEvent, 1)
	blocked <- ParticipantEvent{MessageID: "occupied"}
	bridge.subscribers[participantID] = map[chan ParticipantEvent]struct{}{blocked: {}}
	bridge.inflight[participantID] = map[string]ParticipantEvent{"occupied": {MessageID: "occupied"}}

	overflowed := 0
	for index := 0; index <= maxPendingParticipantEventsPerParticipant; index++ {
		bridge.pending[participantID] = append(bridge.pending[participantID], ParticipantEvent{
			MessageID: fmt.Sprintf("msg-%d", index),
			OnOverflow: func() {
				overflowed++
			},
		})
	}

	bridge.Ack(participantID, "occupied")

	if overflowed != 1 {
		t.Fatalf("overflow callback count = %d, want 1", overflowed)
	}
	if got := len(bridge.PendingEvents("u-bot")); got != maxPendingParticipantEventsPerParticipant {
		t.Fatalf("pending len = %d, want %d", got, maxPendingParticipantEventsPerParticipant)
	}
}

func TestParticipantBridgeMessageDeliveryState(t *testing.T) {
	bridge := NewParticipantBridge("")
	room := Room{ID: "room", IsDirect: true, Members: []string{"user-admin", "user-a", "user-human"}}
	sender := User{ID: "user-admin"}
	message := Message{ID: "source", SenderID: sender.ID, Content: "Hello"}
	agents := []string{"pt-a"}
	bridge.EnqueueMessageEvent(room, sender, message, "pt-human")
	if got := bridge.MessageDeliveryState(room.ID, message.ID, agents); got != "no_execution" {
		t.Fatalf("human queue counted as agent: %s", got)
	}
	bridge.EnqueueMessageEvent(room, sender, message, "pt-a")
	if got := bridge.MessageDeliveryState(room.ID, message.ID, agents); got != "waiting" {
		t.Fatalf("pending=%s", got)
	}
	events, cancel := bridge.Subscribe("pt-a")
	defer cancel()
	<-events
	if got := bridge.MessageDeliveryState(room.ID, message.ID, agents); got != "waiting" {
		t.Fatalf("inflight=%s", got)
	}
	bridge.Ack("pt-a", message.ID)
	if got := bridge.MessageDeliveryState(room.ID, message.ID, agents); got != "unavailable" {
		t.Fatalf("consumed without timing=%s", got)
	}
	if got := bridge.MessageDeliveryState("other", "different", agents); got != "no_execution" {
		t.Fatalf("cross-room state=%s", got)
	}
}

func TestCompactionSystemCardsNeverDispatchAgentWork(t *testing.T) {
	for _, room := range []Room{{ID: "direct", IsDirect: true, Members: []string{"user-admin", "user-bot"}}, {ID: "fanout", NotifyAllAgents: true, Members: []string{"user-admin", "user-bot"}}, {ID: "mentioned", Members: []string{"user-admin", "user-bot"}}} {
		t.Run(room.ID, func(t *testing.T) {
			bridge := NewParticipantBridge("")
			events, cancel := bridge.Subscribe("user-bot")
			defer cancel()
			message := Message{ID: "compact", Kind: MessageKindEvent, SenderID: "user-admin", Content: "Context compaction", Mentions: []Mention{{ID: "user-bot"}}, Metadata: compactionMetadata(modelcap.CompactionOperation{ID: "control", Running: true})}
			bridge.PublishMessageEvent(room, User{ID: "user-admin", Role: "admin"}, message)
			select {
			case event := <-events:
				t.Fatalf("system card dispatched work: %s", event.MessageID)
			default:
			}
		})
	}
}

func TestGroupDesktopFilesKeepPathMode(t *testing.T) {
	msg := Message{ID: "message", Content: "read D:/data/probe.docx", Metadata: map[string]any{"local_file_paths": true}}
	for _, kind := range []apitypes.RoomType{apitypes.RoomTypeFree, apitypes.RoomTypeOnDemand, apitypes.RoomTypeAutonomous, apitypes.RoomTypeScion} {
		event := messageEventForParticipant(Room{ID: "group", Type: kind}, User{ID: "user-admin"}, msg, "worker")
		if !event.DirectFiles || len(event.Attachments) != 0 {
			t.Fatalf("%s: unexpected file handling %+v", kind, event)
		}
	}
}
