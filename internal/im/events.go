package im

import (
	"sync"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/liveevent"
)

const (
	EventTypeDesktopChanged           = "desktop.changed"
	EventTypeMessageCreated           = "message.created"
	EventTypeMessageDeleted           = "message.deleted"
	EventTypeThreadCreated            = "thread.created"
	EventTypeThreadUpdated            = "thread.updated"
	EventTypeRoomCreated              = "room.created"
	EventTypeRoomUpdated              = "room.updated"
	EventTypeRoomAttachmentDeleted    = "room.attachment_deleted"
	EventTypeRoomDeleted              = "room.deleted"
	EventTypeRoomMembersAdded         = "room.members_added"
	EventTypeRoomMembersRemoved       = "room.members_removed"
	EventTypeRoomMessagesCleared      = "room.messages_cleared"
	EventTypeConversationCreated      = "conversation.created"
	EventTypeConversationMembersAdded = "conversation.members_added"
	EventTypeParticipantCreated       = "participant.created"
	EventTypeParticipantUpdated       = "participant.updated"
	EventTypeParticipantDeleted       = "participant.deleted"
	EventTypeUserCreated              = "user.created"
	EventTypeUserUpdated              = "user.updated"
	EventTypeUserDeleted              = "user.deleted"
	EventTypeTeamCreated              = "team.created"
	EventTypeTeamUpdated              = "team.updated"
	EventTypeTeamDeleted              = "team.deleted"
	EventTypeScheduledTaskChanged     = "scheduled_task.changed"
	EventTypeUpgradeStatusChanged     = "upgrade.status_changed"
)

// MessageOperation describes the server position of a message.created delivery.
type MessageOperation string

const (
	MessageAppend MessageOperation = "append"
	MessageUpdate MessageOperation = "update"
	MessageMove   MessageOperation = "move"
)

type Event struct {
	MessageOperation MessageOperation        `json:"message_operation,omitempty"`
	Type             string                  `json:"type"`
	AttachmentID     string                  `json:"attachment_id,omitempty"`
	RoomID           string                  `json:"room_id,omitempty"`
	TeamID           string                  `json:"team_id,omitempty"`
	Room             *Room                   `json:"room,omitempty"`
	User             *User                   `json:"user,omitempty"`
	Message          *Message                `json:"message,omitempty"`
	Participant      *apitypes.Participant   `json:"participant,omitempty"`
	Team             *apitypes.Team          `json:"team,omitempty"`
	Thread           *ThreadView             `json:"thread,omitempty"`
	Sender           *User                   `json:"sender,omitempty"`
	Upgrade          *apitypes.UpgradeStatus `json:"upgrade,omitempty"`
	// SkipParticipantRouting is set when an outbox message becomes visible at
	// turn start. The worker already consumed the source event, so publishing
	// must reach transcript subscribers without enqueueing the turn twice.
	SkipParticipantRouting bool `json:"-"`
}

type Bus struct {
	streams     liveevent.Topic[Event]
	mu          sync.Mutex
	nextID      int
	subscribers map[int]chan Event
}

func NewBus() *Bus {
	return &Bus{
		subscribers: make(map[int]chan Event),
	}
}

func (b *Bus) Subscribe() (<-chan Event, func()) {
	ch := make(chan Event, 16)

	b.mu.Lock()
	id := b.nextID
	b.nextID++
	b.subscribers[id] = ch
	b.mu.Unlock()

	cancel := func() {
		b.mu.Lock()
		if existing, ok := b.subscribers[id]; ok {
			delete(b.subscribers, id)
			close(existing)
		}
		b.mu.Unlock()
	}

	return ch, cancel
}

func (b *Bus) SubscribeStream() *liveevent.Subscription[Event] {
	return b.streams.Subscribe()
}

func (b *Bus) Publish(evt Event) {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.streams.Publish(evt, func(next, previous Event) bool {
		return next.Type == EventTypeMessageCreated && previous.Type == next.Type &&
			next.MessageOperation == MessageUpdate && previous.MessageOperation == MessageUpdate &&
			next.RoomID == previous.RoomID && next.Message != nil && previous.Message != nil &&
			next.Message.ID != "" && next.Message.ID == previous.Message.ID
	})
	defer b.mu.Unlock()

	// Cancellation closes channels under the same lock. Sends never block.
	for _, ch := range b.subscribers {
		select {
		case ch <- evt:
		default:
		}
	}
}
