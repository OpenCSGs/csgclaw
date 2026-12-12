package channel

import (
	"csgclaw/internal/apitypes"
	"errors"
	"time"
)

// Queue errors are transport-neutral so API and channel layers can distinguish
// a full backlog from an item that already left the queue.
var (
	ErrQueueFull          = errors.New("binding worker queue is full")
	ErrQueueItemNotFound  = errors.New("queue item not found")
	ErrQueueItemActive    = errors.New("queue item already started")
	ErrQueueItemHeld      = errors.New("queue item is being withdrawn")
	ErrQueueItemPromoting = errors.New("queue item is already being sent")
	ErrQueueUnavailable   = errors.New("participant queue is not available")
	ErrQueueItemStale     = errors.New("queue item belongs to a superseded conversation generation")
	ErrQueueBusy          = errors.New("participant queue has an in-flight control action")
)

const (
	QueueItemStateQueued      = "queued"
	QueueItemStateWithdrawing = "withdrawing"
	QueueItemStatePromoting   = "promoting"
)

// QueueItem is a message the Binding worker has accepted but not completed.
// The composer can restore every user-visible part from this payload without
// reading the IM transcript: the source event is acknowledged before its turn
// starts.
type QueueItem struct {
	ID                string                      `json:"id"`
	RoomID            string                      `json:"room_id"`
	ThreadRootID      string                      `json:"thread_root_id,omitempty"`
	SenderID          string                      `json:"sender_id,omitempty"`
	Locale            string                      `json:"locale,omitempty"`
	State             string                      `json:"state"`
	Text              string                      `json:"text"`
	Attachments       []MessageAttachment         `json:"attachments,omitempty"`
	Mentions          []string                    `json:"mentions,omitempty"`
	ResourceSelection *apitypes.ResourceSelection `json:"resource_selection,omitempty"`
	CreatedAt         time.Time                   `json:"created_at"`
	StartedAt         time.Time                   `json:"started_at,omitempty"`
	// ReadOnly marks an event that is buffered in the participant bridge but
	// has not reached the binding worker. It is visible for capacity/ordering,
	// but queue actions cannot address it yet.
	ReadOnly bool `json:"read_only,omitempty"`
}
