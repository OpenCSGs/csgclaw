package apitypes

import "time"

// Participant queue states. The queue lives in the built-in IM ingress worker;
// these strings are the only vocabulary the web client needs to render the
// pending panel, so they are defined once here instead of per call site.
const (
	ParticipantQueueStateQueued      = "queued"
	ParticipantQueueStateDispatching = "dispatching"
	ParticipantQueueStateHeld        = "held"
	ParticipantQueueStateDrained     = "drained"
	ParticipantQueueStateFailed      = "failed"
)

// ParticipantQueueItem is one message that is still owned by the ingress queue
// for a participant. Draining removes it from the snapshot; the message itself
// stays in the room history.
type ParticipantQueueItem struct {
	MessageID    string    `json:"message_id"`
	RoomID       string    `json:"room_id"`
	ThreadRootID string    `json:"thread_root_id,omitempty"`
	Text         string    `json:"text,omitempty"`
	State        string    `json:"state"`
	Position     int       `json:"position"`
	QueuedAt     time.Time `json:"queued_at"`
}

// ParticipantQueueSnapshot is what a participant is running and what is still
// waiting behind it. Running holds the turn in progress; Items are ordered by
// dispatch order, so position 1 is the next message to run.
type ParticipantQueueSnapshot struct {
	BindingID     string                 `json:"binding_id,omitempty"`
	ParticipantID string                 `json:"participant_id"`
	AgentID       string                 `json:"agent_id,omitempty"`
	Running       []ParticipantQueueItem `json:"running"`
	Items         []ParticipantQueueItem `json:"items"`
}
