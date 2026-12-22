package worklease

import (
	"sync"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/liveevent"
)

const EventTypeParticipantWorkUpdated = "participant.work.updated"

type Event struct {
	Type   string                         `json:"type"`
	RoomID string                         `json:"room_id"`
	Work   apitypes.ParticipantWorkUpdate `json:"work"`
}

type Bus struct {
	streams     liveevent.Topic[Event]
	mu          sync.Mutex
	nextID      int
	subscribers map[int]chan Event
}

func NewBus() *Bus {
	return &Bus{subscribers: make(map[int]chan Event)}
}

func (b *Bus) Subscribe() (<-chan Event, func()) {
	ch := make(chan Event, 32)
	if b == nil {
		close(ch)
		return ch, func() {}
	}

	b.mu.Lock()
	id := b.nextID
	b.nextID++
	b.subscribers[id] = ch
	b.mu.Unlock()

	return ch, func() {
		b.mu.Lock()
		delete(b.subscribers, id)
		b.mu.Unlock()
	}
}

func (b *Bus) SubscribeStream() *liveevent.Subscription[Event] {
	return b.streams.Subscribe()
}

func (b *Bus) Publish(event Event) {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.streams.Publish(event, func(next, previous Event) bool {
		return next.Type == EventTypeParticipantWorkUpdated && previous.Type == next.Type &&
			next.RoomID == previous.RoomID && next.Work.LeaseID != "" && next.Work.LeaseID == previous.Work.LeaseID &&
			next.Work.ParticipantID == previous.Work.ParticipantID && next.Work.RegistryEpoch == previous.Work.RegistryEpoch && next.Work.Revision >= previous.Work.Revision
	})
	targets := make([]chan Event, 0, len(b.subscribers))
	for _, subscriber := range b.subscribers {
		targets = append(targets, subscriber)
	}
	b.mu.Unlock()

	for _, subscriber := range targets {
		select {
		case subscriber <- event:
		default:
		}
	}
}
