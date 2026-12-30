package apitypes

import (
	"csgclaw/internal/modelcap"
	"csgclaw/internal/taskconfig"
	"encoding/json"
	"io"
	"time"
)

type LegacyBot struct {
	ID                   string         `json:"id"`
	Name                 string         `json:"name"`
	Description          string         `json:"description,omitempty"`
	Type                 string         `json:"type,omitempty"`
	Role                 string         `json:"role"`
	Channel              string         `json:"channel"`
	AgentID              string         `json:"agent_id"`
	UserID               string         `json:"user_id"`
	Available            bool           `json:"available"`
	RuntimeOptions       map[string]any `json:"runtime_options,omitempty"`
	RuntimeKind          string         `json:"runtime_kind,omitempty"`
	Image                string         `json:"image,omitempty"`
	Avatar               string         `json:"avatar,omitempty"`
	Status               string         `json:"status,omitempty"`
	Provider             string         `json:"provider,omitempty"`
	ModelID              string         `json:"model_id,omitempty"`
	ProfileComplete      bool           `json:"profile_complete,omitempty"`
	EnvRestartRequired   bool           `json:"env_restart_required,omitempty"`
	ImageUpgradeRequired bool           `json:"image_upgrade_required,omitempty"`
	CreatedAt            time.Time      `json:"created_at"`
}

type User struct {
	LegacyNotifier bool          `json:"legacy_notifier,omitempty"`
	AgentState     string        `json:"agent_state,omitempty"`
	AgentID        string        `json:"agent_id,omitempty"`
	DeletedAt      *time.Time    `json:"deleted_at,omitempty"`
	ID             string        `json:"id"`
	Name           string        `json:"name"`
	Description    string        `json:"description,omitempty"`
	Locale         string        `json:"locale,omitempty"`
	Role           string        `json:"role"`
	Avatar         string        `json:"avatar"`
	IsOnline       bool          `json:"is_online"`
	LastSeen       string        `json:"last_seen,omitempty"`
	AccentHex      string        `json:"accent_hex"`
	Participants   []Participant `json:"participants,omitempty"`
	CreatedAt      time.Time     `json:"created_at,omitempty"`
}

type CreateUserRequest struct {
	ID          string `json:"id,omitempty"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Role        string `json:"role,omitempty"`
}

type UpdateUserRequest struct {
	Name        *string `json:"name,omitempty"`
	Description *string `json:"description,omitempty"`
	Role        *string `json:"role,omitempty"`
	Avatar      *string `json:"avatar,omitempty"`
	Locale      *string `json:"locale,omitempty"`
}

type Mention struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

type Message struct {
	// Nil identifies records written before the server tracked Relay provenance.
	RelayTranscript *bool `json:"-"`
	// Set by trusted ingress; prevents ineligible messages entering history learning.
	MemoryExcluded   bool   `json:"-"`
	ScionRecipientID string `json:"-"` // Implicit recipient captured when a Scion room message was sent.
	// Pending messages are outbox entries: persisted so attachments and
	// idempotency survive, but not visible in room history until a binding
	// worker starts the turn that consumes them.
	Pending         bool                `json:"pending,omitempty"`
	RoomSequence    uint64              `json:"room_sequence,omitempty"`
	MemoryUserID    string              `json:"-"`
	ID              string              `json:"id"`
	ClientMessageID string              `json:"client_message_id,omitempty"`
	SenderID        string              `json:"sender_id"`
	Kind            string              `json:"kind,omitempty"`
	Content         string              `json:"content"`
	Event           *EventPayload       `json:"event,omitempty"`
	Metadata        map[string]any      `json:"metadata,omitempty"`
	CreatedAt       time.Time           `json:"created_at"`
	Mentions        []Mention           `json:"mentions"`
	RelatesTo       *MessageRelation    `json:"relates_to,omitempty"`
	Thread          *ThreadSummary      `json:"thread,omitempty"`
	Attachments     []MessageAttachment `json:"attachments,omitempty"`
}

const MaxAttachmentFileBytes = 1 << 30

type MessageAttachment struct {
	ID            string    `json:"id"`
	Name          string    `json:"name"`
	Kind          string    `json:"kind"`
	MediaType     string    `json:"media_type"`
	SizeBytes     int64     `json:"size_bytes"`
	SHA256        string    `json:"sha256"`
	CreatedAt     time.Time `json:"created_at"`
	DownloadURL   string    `json:"download_url"`
	PreviewURL    string    `json:"preview_url,omitempty"`
	Width         int       `json:"width,omitempty"`
	Height        int       `json:"height,omitempty"`
	WorkspacePath string    `json:"workspace_path,omitempty"`
	SourcePath    string    `json:"source_path,omitempty"`
}

type MessageAttachmentUpload struct {
	Name      string `json:"name,omitempty"`
	MediaType string `json:"media_type,omitempty"`
	Data      []byte `json:"-"`

	// Open supplies a request-scoped upload without buffering it in Data.
	// The consumer closes the returned reader; the caller owns the source lifetime.
	Open      func() (io.ReadCloser, error) `json:"-"`
	SizeBytes int64                         `json:"-"`
}

type CreateMessageRequest struct {
	RelayTranscript   bool               `json:"-"`
	MemoryUserID      string             `json:"-"`
	ResourceSelection *ResourceSelection `json:"-"`
	// ResolveAttachments lazily opens referenced files after completed-send deduplication.
	ResolveAttachments func() ([]MessageAttachmentUpload, error) `json:"-"`
	DiagnosticStart    time.Time                                 `json:"-"`
	// DeferDelivery keeps this message out of room history and message.created
	// fanout until the binding worker starts consuming it. The API uses this
	// for user input that must wait behind a running agent turn.
	DeferDelivery   bool                      `json:"-"`
	RoomID          string                    `json:"room_id"`
	ClientMessageID string                    `json:"client_message_id,omitempty"`
	SenderID        string                    `json:"sender_id"`
	Content         string                    `json:"content"`
	Locale          string                    `json:"locale,omitempty"`
	MentionID       string                    `json:"mention_id,omitempty"`
	Metadata        map[string]any            `json:"metadata,omitempty"`
	RelatesTo       *MessageRelation          `json:"relates_to,omitempty"`
	Attachments     []MessageAttachmentUpload `json:"attachments,omitempty"`
}

type MessageRelation struct {
	RelType string `json:"rel_type"`
	EventID string `json:"event_id"`
}

type ThreadSummary struct {
	RootID                  string               `json:"root_id"`
	ReplyCount              int                  `json:"reply_count"`
	LatestReply             *Message             `json:"latest_reply,omitempty"`
	Participants            []Mention            `json:"participants,omitempty"`
	CurrentUserParticipated bool                 `json:"current_user_participated"`
	Context                 ThreadContextSummary `json:"context_summary"`
}

type ThreadContextSummary struct {
	RootExcerpt  string `json:"root_excerpt"`
	MessageCount int    `json:"message_count"`
	BeforeCount  int    `json:"before_count"`
	AfterCount   int    `json:"after_count"`
}

type ThreadState struct {
	RootMessageID string               `json:"root_message_id"`
	CreatedAt     time.Time            `json:"created_at"`
	Context       []Message            `json:"context"`
	Summary       ThreadContextSummary `json:"summary"`
}

type StartThreadRequest struct {
	RoomID        string `json:"room_id,omitempty"`
	RootMessageID string `json:"root_message_id"`
}

type ThreadView struct {
	RoomID  string        `json:"room_id"`
	Root    Message       `json:"root"`
	Context []Message     `json:"context,omitempty"`
	Replies []Message     `json:"replies,omitempty"`
	Summary ThreadSummary `json:"summary"`
}

type ThreadListResponse struct {
	Threads  []ThreadView `json:"threads"`
	NextFrom string       `json:"next_from,omitempty"`
}

type ThreadRelationsResponse struct {
	Chunk []Message `json:"chunk"`
}

type EventPayload struct {
	Key       string   `json:"key"`
	ActorID   string   `json:"actor_id,omitempty"`
	Title     string   `json:"title,omitempty"`
	TargetIDs []string `json:"target_ids,omitempty"`
}

// RoomType controls how messages are routed inside a group room. An empty type
// is read as RoomTypeFree so rooms created before this field existed keep their
// mention-driven behavior.
// IsDirect distinguishes private chats from group collaboration spaces,
// independently of member count. Direct chats use free delivery as well;
// they are separate from legacy free group rooms.
type RoomType string

const (
	RoomTypeFree       RoomType = "free"
	RoomTypeOnDemand   RoomType = "on_demand"
	RoomTypeAutonomous RoomType = "autonomous"
	RoomTypeScion      RoomType = "scion"
)

func NormalizeRoomType(value RoomType) RoomType {
	if value == "" {
		return RoomTypeFree
	}
	return value
}

func (room Room) IsOnDemand() bool {
	return NormalizeRoomType(room.Type) == RoomTypeOnDemand
}

func (room Room) IsAutonomous() bool {
	return !room.IsDirect && room.Type == RoomTypeAutonomous
}

func (room Room) IsScion() bool {
	return !room.IsDirect && room.Type == RoomTypeScion
}

func (room Room) UsesUnreadNotifications() bool {
	return room.IsAutonomous() || room.IsScion()
}

// AutonomousState is server-owned admission state, persisted with the room.
// Read and notification watermarks are independent and isolated by member/thread.
type AutonomousState struct {
	SourceID string                      `json:"source_id"`
	Receipts []string                    `json:"receipts,omitempty"`
	Paused   bool                        `json:"paused,omitempty"`
	Sequence uint64                      `json:"sequence,omitempty"`
	Cursors  map[string]AutonomousCursor `json:"cursors,omitempty"`
}

type AutonomousCursor struct {
	ReadThrough     uint64             `json:"read_through"`
	NotifiedThrough uint64             `json:"notified_through"`
	Page            *UnreadPageReceipt `json:"page,omitempty"`
	LastAck         string             `json:"last_ack,omitempty"`
}

type UnreadPageReceipt struct {
	Token     string    `json:"token"`
	Through   uint64    `json:"through"`
	ExpiresAt time.Time `json:"expires_at"`
}

type UnreadNotification struct {
	ScionMentions []Message `json:"-"`
	RoomID        string    `json:"room_id"`
	ParticipantID string    `json:"participant_id"`
	ThreadRootID  string    `json:"thread_root_id,omitempty"`
	Count         int       `json:"unread_count"`
	Through       uint64    `json:"through"`
}

type UnreadMessage struct {
	Message
	Sender UnreadSender `json:"sender"`
}

func (m *UnreadMessage) UnmarshalJSON(data []byte) error {
	// Decode both fields explicitly. The embedded Message decoder otherwise
	// handles the entire object and drops the unread sender details.
	var message Message
	if err := json.Unmarshal(data, &message); err != nil {
		return err
	}
	var details struct {
		Sender UnreadSender `json:"sender"`
	}
	if err := json.Unmarshal(data, &details); err != nil {
		return err
	}
	*m = UnreadMessage{Message: message, Sender: details.Sender}
	return nil
}

type UnreadSender struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Role string `json:"role"`
}
type UnreadPage struct {
	UnreadNotification
	Messages []UnreadMessage `json:"messages"`
	Root     *UnreadMessage  `json:"thread_root,omitempty"`
	HasMore  bool            `json:"has_more"`
	Token    string          `json:"ack_token,omitempty"`
}
type UnreadAck struct {
	RoomID        string `json:"room_id"`
	ParticipantID string `json:"participant_id,omitempty"`
	ThreadRootID  string `json:"thread_root_id,omitempty"`
	Token         string `json:"ack_token"`
}

// CloudAgentReference binds a direct conversation to a server-validated target.
type CloudAgentReference struct {
	Provider     string `json:"provider,omitempty"`
	Repository   string `json:"repository,omitempty"`
	Owner        string `json:"owner,omitempty"`
	AgentID      string `json:"agent_id"`
	ConnectionID string `json:"connection_id"`
	UserID       string `json:"user_id,omitempty"`
}

// ScionPendingReview identifies an unconfirmed create or guarded push.
// The original caller and time bound retries to Scion's idempotency window.
type ScionPendingReview struct {
	Branch        string `json:"branch"`
	Head          string `json:"head"`
	ExpectedHead  string `json:"expected_head,omitempty"`
	WorkspaceBase string `json:"workspace_base,omitempty"`
	Owner         string `json:"owner,omitempty"`
	CreatedAt     int64  `json:"created_at_ms,omitempty"`
	// Preserve both outcomes of an uncertain checkpoint write.
	PreviousCheckpoint   string `json:"previous_checkpoint,omitempty"`
	PreviousCheckpointAt int64  `json:"previous_checkpoint_at_ms,omitempty"`
	CheckpointCandidate  string `json:"checkpoint_candidate,omitempty"`
	CheckpointAgent      string `json:"checkpoint_agent,omitempty"`
	CheckpointStage      string `json:"checkpoint_stage,omitempty"`
}

// ScionIssueLink retains references only. Never persist private claim handles.
type ScionIssueLink struct {
	ThreadRootID string `json:"thread_root_id,omitempty"`
	// Restart and cancellation retire the old worker's messages up to this room sequence.
	// Only public message references are stored here, never the Scion lease.
	RestartSourceID string             `json:"restart_source_id,omitempty"`
	StopSourceID    string             `json:"stop_source_id,omitempty"`
	RetiredOwner    string             `json:"retired_owner,omitempty"`
	RetiredThrough  uint64             `json:"retired_through,omitempty"`
	Review          int                `json:"review,omitempty"`
	TargetBranch    string             `json:"target_branch,omitempty"`
	TargetRevision  string             `json:"target_revision,omitempty"`
	TargetSource    string             `json:"target_source,omitempty"`
	PendingReview   ScionPendingReview `json:"pending_review,omitzero"`
	// Receipt identifies the exact checkpoint acknowledged by Scion. A released
	// claim and a completed claim can both return to the ready queue.
	Receipt string `json:"receipt,omitempty"`
	// The verified head of the same review after a follow-up commit landed.
	LandedHead       string `json:"landed_head,omitempty"`
	VerifiedHead     string `json:"verified_head,omitempty"`
	VerifiedRevision int    `json:"verified_revision,omitempty"`
}

// ScionWork records which remote issues this room created. Credentials and leases never persist here.
type ScionWorkItem struct {
	Kind    string `json:"kind,omitempty"`
	OwnerID string `json:"owner_id,omitempty"`
	// PendingClose keeps an automatic stage active until Scion confirms closure.
	PendingClose bool   `json:"pending_close,omitempty"`
	ThreadRootID string `json:"thread_root_id,omitempty"`
	Review       int    `json:"review,omitempty"`
	ReviewTarget string `json:"review_target,omitempty"`
	Number       int    `json:"number"`
	Path         string `json:"path"`
	Base         string `json:"base"`
	Branch       string `json:"branch"`
	Commit       string `json:"commit,omitempty"`
	// DeliveryRound changes when a human reopens a delivered stage.
	DeliveryRound int `json:"delivery_round,omitempty"`
	// PublicationDigest identifies the submitted text until its publication is verified.
	PublicationDigest string `json:"publication_digest,omitempty"`
	// Stage links work to a collaboration flow stage. It is empty in free rooms.
	Stage string `json:"stage,omitempty"`
}
type ScionRemoteMember struct {
	ID      string `json:"id"`
	AgentID string `json:"agent_id"`
	Name    string `json:"name"`
	Creator string `json:"created_by"`
}

type ScionRemoteTask struct {
	StartedAt time.Time `json:"started_at"`
	Target    string    `json:"target"`

	ID       string   `json:"task_id,omitempty"`
	MemberID string   `json:"member_id"`
	Owner    string   `json:"owner"`
	Path     string   `json:"path,omitempty"`
	Paths    []string `json:"paths,omitempty"`
	Revision string   `json:"revision"`
	State    string   `json:"state"`
	Attempt  int      `json:"attempt"`
	Review   int      `json:"review,omitempty"`
	Commit   string   `json:"commit,omitempty"`
}

func (t ScionRemoteTask) Active() bool {
	return t.State == "dispatching" || t.State == "working" || t.State == "delivering"
}

type Room struct {
	ScionRemoteMembers []ScionRemoteMember     `json:"scion_remote_members,omitempty"`
	ScionRemoteTasks   map[int]ScionRemoteTask `json:"scion_remote_tasks,omitempty"`

	Flow              *CollaborationFlow               `json:"flow,omitempty"`
	ScionWork         []ScionWorkItem                  `json:"-"`
	ScionIssueLinks   map[int]ScionIssueLink           `json:"-"`
	ContextUsageEpoch uint64                           `json:"context_usage_epoch,omitempty"`
	ContextUsage      map[string]modelcap.ContextUsage `json:"context_usage,omitempty"`
	CloudAgent        *CloudAgentReference             `json:"cloud_agent,omitempty"`
	AutonomousState   *AutonomousState                 `json:"autonomous_state,omitempty"`

	// CoordinatorDefaultInstructions is supplied when presenting a Scion room.
	CoordinatorDefaultInstructions string `json:"coordinator_default_instructions,omitempty"`
	CoordinatorInstructions        string `json:"coordinator_instructions,omitempty"`

	// CreationWorkspaceDir retains the requested path (empty means automatic).
	// It is private persistence metadata used to validate creation retries.
	CreationWorkspaceDir *string `json:"-"`
	TitleSource          string  `json:"-"`

	ScionRepository    string             `json:"scion_repository,omitempty"`
	ScionBranch        string             `json:"scion_branch,omitempty"`
	SourceTeamID       string             `json:"source_team_id,omitempty"`
	CollaborationGuide string             `json:"collaboration_guide,omitempty"`
	CoordinatorID      string             `json:"coordinator_id,omitempty"`
	Configuration      *taskconfig.Config `json:"configuration,omitempty"`
	Archived           bool               `json:"archived,omitempty"`
	Pinned             bool               `json:"pinned,omitempty"`
	CustomTitle        bool               `json:"custom_title,omitempty"`
	TaskSession        bool               `json:"task_session,omitempty"`
	CreatedBy          string             `json:"created_by,omitempty"`
	ClientRequestID    string             `json:"client_request_id,omitempty"`
	CreatedAt          time.Time          `json:"created_at,omitzero"`
	Type               RoomType           `json:"type,omitempty"`
	ManagerID          string             `json:"manager_id,omitempty"`
	ID                 string             `json:"id"`
	Title              string             `json:"title"`
	Subtitle           string             `json:"subtitle"`
	Description        string             `json:"description,omitempty"`
	Locale             string             `json:"locale,omitempty"`
	SessionID          string             `json:"session_id,omitempty"`
	SessionAgentID     string             `json:"session_agent_id,omitempty"`
	IsDirect           bool               `json:"is_direct,omitempty"`
	NotifyAllAgents    bool               `json:"notify_all_agents"`
	Members            []string           `json:"members"`
	MemberNames        []string           `json:"member_names,omitempty"`
	// SidebarMessages holds older thread roots and open questions in workspace summaries only.
	SidebarMessages []Message     `json:"sidebar_messages,omitempty"`
	Messages        []Message     `json:"messages"`
	Threads         []ThreadState `json:"threads,omitempty"`
}

type CreateRoomTaskRequest struct {
	Title           string `json:"title"`
	Body            string `json:"body"`
	SourceMessageID string `json:"source_message_id"`
}

type CreateRoomRequest struct {
	ScionRemoteMembers []ScionRemoteMember  `json:"scion_remote_members,omitempty"`
	CoordinatorID      string               `json:"-"`
	Flow               *CollaborationFlow   `json:"flow,omitempty"`
	AutoTitle          bool                 `json:"auto_title,omitempty"`
	CloudAgent         *CloudAgentReference `json:"cloud_agent,omitempty"`
	ScionRepository    string               `json:"scion_repository,omitempty"`
	ScionBranch        string               `json:"scion_branch,omitempty"`
	SourceTeamID       string               `json:"source_team_id,omitempty"`
	CollaborationGuide string               `json:"collaboration_guide,omitempty"`
	Configuration      *taskconfig.Config   `json:"configuration,omitempty"`
	IsDirect           bool                 `json:"is_direct,omitempty"`
	TaskSession        bool                 `json:"task_session,omitempty"`
	ClientRequestID    string               `json:"client_request_id,omitempty"`
	Type               RoomType             `json:"type"`
	ManagerID          string               `json:"manager_id,omitempty"`
	Title              string               `json:"title"`
	Description        string               `json:"description"`
	CreatorID          string               `json:"creator_id"`
	MemberIDs          []string             `json:"member_ids"`
	Locale             string               `json:"locale"`
}

type UpdateRoomRequest struct {
	CoordinatorInstructions *string `json:"coordinator_instructions,omitempty"`

	CollaborationGuide *string            `json:"collaboration_guide,omitempty"`
	CoordinatorID      *string            `json:"coordinator_id,omitempty"`
	Configuration      *taskconfig.Config `json:"configuration,omitempty"`
	Title              *string            `json:"title,omitempty"`
	Archived           *bool              `json:"archived,omitempty"`
	Pinned             *bool              `json:"pinned,omitempty"`
	NotifyAllAgents    *bool              `json:"notify_all_agents,omitempty"`
}

type AddRoomMembersRequest struct {
	ScionRemoteMembers []ScionRemoteMember `json:"scion_remote_members,omitempty"`
	RoomID             string              `json:"room_id,omitempty"`
	InviterID          string              `json:"inviter_id"`
	UserIDs            []string            `json:"user_ids"`
	Locale             string              `json:"locale"`
}

type VersionResponse struct {
	Version string `json:"version"`
}

// UpgradeStatus reports the installed channel derived from CurrentVersion. A
// pending one-shot switch target is intentionally not part of the public status.
type UpgradeStatus struct {
	CurrentVersion               string     `json:"current_version"`
	Channel                      string     `json:"channel"`
	LatestVersion                string     `json:"latest_version,omitempty"`
	UpdateAvailable              bool       `json:"update_available"`
	Checking                     bool       `json:"checking"`
	Upgrading                    bool       `json:"upgrading"`
	ManualRestartRequired        bool       `json:"manual_restart_required,omitempty"`
	AutoUpgradeSupported         bool       `json:"auto_upgrade_supported"`
	AutoUpgradeUnsupportedReason string     `json:"auto_upgrade_unsupported_reason,omitempty"`
	LastCheckedAt                *time.Time `json:"last_checked_at,omitempty"`
	LastError                    string     `json:"last_error,omitempty"`
	LastErrorKind                string     `json:"last_error_kind,omitempty"`
	LastErrorLogPath             string     `json:"last_error_log_path,omitempty"`
}

// UpdateUpgradeChannelRequest identifies the target of a one-shot switch.
type UpdateUpgradeChannelRequest struct {
	Channel string `json:"channel"`
}

type UpgradeActionResponse struct {
	Status  string `json:"status"`
	Message string `json:"message,omitempty"`
}

type ServerRestartResponse struct {
	Status  string `json:"status"`
	Message string `json:"message,omitempty"`
}

type ServerRestartStatusResponse struct {
	ManualRestartRequired bool   `json:"manual_restart_required,omitempty"`
	Message               string `json:"message,omitempty"`
	LastError             string `json:"last_error,omitempty"`
}

type ConfigSettingsResponse struct {
	Path                      string   `json:"path"`
	ListenAddr                string   `json:"listen_addr"`
	AdvertiseBaseURL          string   `json:"advertise_base_url,omitempty"`
	AdvertiseBaseURLEffective string   `json:"advertise_base_url_effective,omitempty"`
	AccessToken               string   `json:"access_token,omitempty"`
	AccessTokenSet            bool     `json:"access_token_set,omitempty"`
	AccessTokenPreview        string   `json:"access_token_preview,omitempty"`
	ShowUpgrade               bool     `json:"show_upgrade"`
	SandboxProvider           string   `json:"sandbox_provider,omitempty"`
	SupportedSandboxProviders []string `json:"supported_sandbox_providers,omitempty"`
	HubLocalPath              string   `json:"hub_local_path"`
	HubOfficialURLEffective   string   `json:"hub_official_url_effective,omitempty"`
	DefaultManagerTemplate    string   `json:"default_manager_template"`
	DefaultWorkerTemplate     string   `json:"default_worker_template"`
}

type UpdateConfigSettingsRequest struct {
	ListenAddr             string `json:"listen_addr"`
	AdvertiseBaseURL       string `json:"advertise_base_url,omitempty"`
	AccessToken            string `json:"access_token,omitempty"`
	ShowUpgrade            bool   `json:"show_upgrade"`
	SandboxProvider        string `json:"sandbox_provider,omitempty"`
	HubLocalPath           string `json:"hub_local_path,omitempty"`
	DefaultManagerTemplate string `json:"default_manager_template"`
	DefaultWorkerTemplate  string `json:"default_worker_template"`
}

// UnmarshalJSON keeps room payload decoding backward-compatible with legacy participants fields.
func (r *Room) UnmarshalJSON(data []byte) error {
	type roomAlias Room
	type roomJSON struct {
		roomAlias
		Participants []string `json:"participants"`
	}

	var decoded roomJSON
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	*r = Room(decoded.roomAlias)
	if len(r.Members) == 0 && len(decoded.Participants) > 0 {
		r.Members = append([]string(nil), decoded.Participants...)
	}
	return nil
}

// UnmarshalJSON keeps create-room request decoding backward-compatible with legacy participant_ids.
func (r *CreateRoomRequest) UnmarshalJSON(data []byte) error {
	type createRoomAlias CreateRoomRequest
	type createRoomJSON struct {
		createRoomAlias
		ParticipantIDs []string `json:"participant_ids"`
	}

	var decoded createRoomJSON
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	*r = CreateRoomRequest(decoded.createRoomAlias)
	if len(r.MemberIDs) == 0 && len(decoded.ParticipantIDs) > 0 {
		r.MemberIDs = append([]string(nil), decoded.ParticipantIDs...)
	}
	return nil
}

// UnmarshalJSON keeps message payload decoding backward-compatible with legacy string mentions.
func (m *Message) UnmarshalJSON(data []byte) error {
	type messageAlias Message
	type messageJSON struct {
		messageAlias
		Mentions json.RawMessage `json:"mentions"`
	}

	var decoded messageJSON
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	*m = Message(decoded.messageAlias)
	if len(decoded.Mentions) == 0 || string(decoded.Mentions) == "null" {
		return nil
	}

	var mentions []Mention
	if err := json.Unmarshal(decoded.Mentions, &mentions); err == nil {
		m.Mentions = mentions
		return nil
	}

	var legacy []string
	if err := json.Unmarshal(decoded.Mentions, &legacy); err != nil {
		return err
	}
	m.Mentions = make([]Mention, 0, len(legacy))
	for _, id := range legacy {
		m.Mentions = append(m.Mentions, Mention{ID: id})
	}
	return nil
}
