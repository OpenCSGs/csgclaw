package apitypes

import "time"

const (
	ParticipantQueueItemStateQueued      = "queued"
	ParticipantQueueItemStateWithdrawing = "withdrawing"
	ParticipantQueueItemStatePromoting   = "promoting"
)

// ParticipantQueueItem is one message waiting behind the participant's active
// turn. Text, attachments, mentions, and resources are the original source
// payload so the composer can restore an exact draft after withdrawal.
type ParticipantQueueItem struct {
	ID           string `json:"id"`
	RoomID       string `json:"room_id"`
	ThreadRootID string `json:"thread_root_id,omitempty"`
	SenderID     string `json:"sender_id,omitempty"`
	Locale       string `json:"locale,omitempty"`
	Text         string `json:"text"`
	State        string `json:"state"`
	// ReadOnly marks a row buffered in the participant bridge. The worker has
	// not admitted it yet, so withdraw, delete and send-now all return
	// queue_item_not_found; the UI must not offer those actions.
	ReadOnly          bool                `json:"read_only,omitempty"`
	Attachments       []MessageAttachment `json:"attachments,omitempty"`
	Mentions          []string            `json:"mentions,omitempty"`
	ResourceSelection *ResourceSelection  `json:"resource_selection,omitempty"`
	CreatedAt         time.Time           `json:"created_at"`
	StartedAt         time.Time           `json:"started_at,omitempty"`
}

type ParticipantQueueSnapshot struct {
	ParticipantID string                 `json:"participant_id"`
	Items         []ParticipantQueueItem `json:"items"`
}

type ParticipantQueueWithdrawResponse struct {
	Item ParticipantQueueItem `json:"item"`
}
