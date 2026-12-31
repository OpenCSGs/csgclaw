package im

import (
	"context"
	"csgclaw/internal/diagnostics"
	"csgclaw/internal/migrations/retiredclaws"
	"csgclaw/internal/modelcap"
	"csgclaw/internal/taskconfig"
	"csgclaw/internal/taskmeta"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/assets"
	"csgclaw/internal/identity"
	"csgclaw/internal/slashcommand"
	"csgclaw/internal/utils"
)

type User = apitypes.User

type Message = apitypes.Message

type MessageAttachment = apitypes.MessageAttachment

type MessageAttachmentUpload = apitypes.MessageAttachmentUpload

type Mention = apitypes.Mention

type EventPayload = apitypes.EventPayload

type MessageRelation = apitypes.MessageRelation

type ThreadSummary = apitypes.ThreadSummary

type ThreadContextSummary = apitypes.ThreadContextSummary

type ThreadState = apitypes.ThreadState

type ThreadView = apitypes.ThreadView

type ThreadListResponse = apitypes.ThreadListResponse

type ThreadRelationsResponse = apitypes.ThreadRelationsResponse

type Room = apitypes.Room

type Conversation = Room

type Bootstrap struct {
	CurrentUserID      string   `json:"current_user_id"`
	Users              []User   `json:"users"`
	Rooms              []Room   `json:"rooms,omitempty"`
	InviteDraftUserIDs []string `json:"invite_draft_user_ids,omitempty"`
}

type CreateMessageRequest = apitypes.CreateMessageRequest

type StartThreadRequest = apitypes.StartThreadRequest

const (
	RelationTypeThread = "m.thread"
)

const maxThreadContextSnapshotBytes = 32 * 1024

const (
	ThreadListIncludeAll          = "all"
	ThreadListIncludeParticipated = "participated"
)

type ListMessagesOptions struct {
	IncludeThreadReplies bool
	Locale               string
}

type ThreadListOptions struct {
	Include string
	Limit   int
	From    int
}

type DeliverMessageRequest struct {
	Transient bool `json:"-"`
	// ReplySourceID is supplied by the local transcript renderer for a public reply.
	ReplySourceID string `json:"-"`
	report        *scionReport
	// RefreshCreatedAt moves a replacement message to the current point in the
	// transcript. It is used when a transient progress message becomes the
	// turn's final response after user interaction.
	RefreshCreatedAt  bool                      `json:"-"`
	RoomID            string                    `json:"room_id"`
	SenderID          string                    `json:"sender_id,omitempty"`
	MentionID         string                    `json:"mention_id,omitempty"`
	MentionOnOwnLine  bool                      `json:"mention_on_own_line,omitempty"`
	Content           string                    `json:"text"`
	MessageID         string                    `json:"message_id,omitempty"`
	ThreadRootID      string                    `json:"thread_root_id,omitempty"`
	Metadata          map[string]any            `json:"metadata,omitempty"`
	Attachments       []MessageAttachmentUpload `json:"attachments,omitempty"`
	AttachmentSources []AttachmentSource        `json:"-"`
}

type DeliverEventRequest struct {
	RoomID    string         `json:"room_id"`
	SenderID  string         `json:"sender_id,omitempty"`
	MentionID string         `json:"mention_id,omitempty"`
	Content   string         `json:"text"`
	MessageID string         `json:"message_id,omitempty"`
	Event     *EventPayload  `json:"event,omitempty"`
	Metadata  map[string]any `json:"metadata,omitempty"`
}

type CreateRoomRequest = apitypes.CreateRoomRequest

type CreateConversationRequest = CreateRoomRequest

type UpdateRoomRequest = apitypes.UpdateRoomRequest

type AddRoomMembersRequest = apitypes.AddRoomMembersRequest

type AddConversationMembersRequest = AddRoomMembersRequest

type EnsureAgentUserRequest struct {
	SkipDirectRoom bool   `json:"-"`
	ID             string `json:"id"`
	Name           string `json:"name"`
	Description    string `json:"description,omitempty"`
	Role           string `json:"role"`
	Avatar         string `json:"avatar,omitempty"`
}

type EnsureWorkerUserRequest = EnsureAgentUserRequest

type UpdateAgentUserRequest struct {
	ID          string `json:"id"`
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
	Role        string `json:"role,omitempty"`
	Avatar      string `json:"avatar,omitempty"`
}

type UpdateUserRequest struct {
	ID          string
	Name        *string
	Description *string
	Role        *string
	Avatar      *string
	Locale      *string
}

type AddAgentToConversationRequest struct {
	AgentID   string `json:"agent_id"`
	RoomID    string `json:"room_id,omitempty"`
	InviterID string `json:"inviter_id"`
	Locale    string `json:"locale"`
}

type EnsureAgentSessionRoomRequest struct {
	SessionID   string
	AgentID     string
	AgentName   string
	AgentUserID string
}

var (
	ErrTitleRequired              = errors.New("title is required")
	ErrCreatorIDRequired          = errors.New("creator_id is required")
	ErrCreatorNotFound            = errors.New("creator not found")
	ErrUserNotFound               = errors.New("user not found")
	ErrRoomIDRequired             = errors.New("room_id is required")
	ErrRoomNotFound               = errors.New("room not found")
	ErrInviterIDRequired          = errors.New("inviter_id is required")
	ErrInviterNotFound            = errors.New("inviter not found")
	ErrInviterNotRoomMember       = errors.New("inviter is not a room member")
	ErrUserIDsRequired            = errors.New("user_ids is required")
	ErrNoNewUsersToInvite         = errors.New("no new users to invite")
	ErrSessionRoomConflict        = errors.New("session room mapping is ambiguous")
	ErrSessionAgentConflict       = errors.New("session is already bound to another agent")
	ErrSessionRoomMembersConflict = errors.New("session room members do not match admin and agent")
	ErrMessageNotFound            = errors.New("message not found")
	ErrMessageNotPending          = errors.New("message is not pending")
	ErrMessageNotSender           = errors.New("message belongs to another sender")
	ErrMessageHasThreadReplies    = errors.New("message has thread replies")
)

type Service struct {
	scionIssueReply      ScionIssueReplyWriter
	scionReviewReply     ScionReviewReplyWriter
	autonomousTaskThread func(roomID, sourceID string) string
	agentState           func(User) string
	legacyNotifier       func(User) bool
	diagnosticsOnce      sync.Once
	diagnostics          *diagnostics.Store
	mu                   serviceMutex
	cursors              map[string]sessionCursor
	bus                  *Bus
	statePath            string
	diskStamp            imDiskStamp
	currentUserID        string
	users                map[string]User
	byName               map[string]string
	heldNames            map[string]string
	rooms                map[string]*Room
	taskTitleClaims      map[string]string // Room ID to source message ID. Survives Reload.
	sessionRooms         map[string]string
	sessionConflicts     map[string]struct{}
}

var mentionTagPattern = regexp.MustCompile(`<at\s+user_id="([^"]+)">[^<]*</at>`)

func MentionTagUserIDs(content string) []string {
	if content == "" {
		return nil
	}
	ids := make([]string, 0, 1)
	for _, match := range mentionTagPattern.FindAllStringSubmatch(content, -1) {
		if len(match) <= 1 {
			continue
		}
		id := strings.TrimSpace(match[1])
		if id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

func HasMentionTagForUser(content, userID string) bool {
	userID = canonicalIMUserID(userID)
	if userID == "" {
		return false
	}
	for _, id := range MentionTagUserIDs(content) {
		if canonicalIMUserID(id) == userID {
			return true
		}
	}
	return false
}

const (
	sessionsDirName                 = "sessions"
	threadsDirName                  = "threads"
	adminParticipantID              = "pt-admin"
	managerParticipantID            = "pt-manager"
	AdminUserID                     = "user-admin"
	ManagerUserID                   = "user-manager"
	DefaultAdminDescription         = "Human operator. Agents can @admin to ask clarifying questions, request confirmation, and double-check important decisions before continuing."
	adminUserID                     = AdminUserID
	legacyBareAdminUserID           = "admin"
	legacyAdminUserID               = "u-admin"
	managerParticipantUserID        = ManagerUserID
	legacyManagerParticipantID      = "manager"
	legacyTypedManagerParticipantID = "pt-manager"
	legacyManagerUserID             = "u-manager"
)

type persistedBootstrap struct {
	CurrentUserID      string          `json:"current_user_id"`
	Users              []User          `json:"users"`
	Rooms              []persistedRoom `json:"rooms,omitempty"`
	InviteDraftUserIDs []string        `json:"invite_draft_user_ids,omitempty"`
}

type persistedRoom struct {
	ScionRemoteMembers      []apitypes.ScionRemoteMember     `json:"scion_remote_members,omitempty"`
	ScionRemoteTasks        map[int]apitypes.ScionRemoteTask `json:"scion_remote_tasks,omitempty"`
	CoordinatorInstructions string                           `json:"coordinator_instructions,omitempty"`

	Flow                 *apitypes.CollaborationFlow      `json:"flow,omitempty"`
	ScionWork            []apitypes.ScionWorkItem         `json:"scion_work,omitempty"`
	ScionIssueLinks      map[int]apitypes.ScionIssueLink  `json:"scion_issue_links,omitempty"`
	ContextUsageEpoch    uint64                           `json:"context_usage_epoch,omitempty"`
	ContextUsage         map[string]modelcap.ContextUsage `json:"context_usage,omitempty"`
	TitleSource          string                           `json:"title_source,omitempty"`
	CloudAgent           *apitypes.CloudAgentReference    `json:"cloud_agent,omitempty"`
	AutonomousState      *apitypes.AutonomousState        `json:"autonomous_state,omitempty"`
	CreationWorkspaceDir *string                          `json:"creation_workspace_dir,omitempty"`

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
	Type               apitypes.RoomType  `json:"type,omitempty"`
	ManagerID          string             `json:"manager_id,omitempty"`
	ID                 string             `json:"id"`
	Title              string             `json:"title"`
	Subtitle           string             `json:"subtitle"`
	Description        string             `json:"description,omitempty"`
	Locale             string             `json:"locale,omitempty"`
	SessionID          string             `json:"session_id,omitempty"`
	SessionAgentID     string             `json:"session_agent_id,omitempty"`
	IsDirect           bool               `json:"is_direct,omitempty"`
	NotifyAllAgents    bool               `json:"notify_all_agents,omitempty"`
	Members            []string           `json:"members"`
	Messages           string             `json:"messages"`
	Threads            []persistedThread  `json:"threads,omitempty"`
}

type persistedThread struct {
	RootMessageID string               `json:"root_message_id"`
	CreatedAt     time.Time            `json:"created_at"`
	Summary       ThreadContextSummary `json:"summary"`
	Context       []Message            `json:"context,omitempty"`
}

type persistedThreadContext struct {
	RootMessageID string               `json:"root_message_id"`
	CreatedAt     time.Time            `json:"created_at"`
	Context       []Message            `json:"context"`
	Summary       ThreadContextSummary `json:"summary"`
}

func (r *persistedRoom) UnmarshalJSON(data []byte) error {
	type persistedRoomAlias persistedRoom
	type persistedRoomJSON struct {
		persistedRoomAlias
		Participants []string `json:"participants"`
	}

	var decoded persistedRoomJSON
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	*r = persistedRoom(decoded.persistedRoomAlias)
	if len(r.Members) == 0 && len(decoded.Participants) > 0 {
		r.Members = append([]string(nil), decoded.Participants...)
	}
	return nil
}

func (s *Service) Diagnostics() *diagnostics.Store {
	s.diagnosticsOnce.Do(func() {
		dir := ""
		if s.statePath != "" {
			dir = filepath.Join(filepath.Dir(s.statePath), "diagnostics")
		}
		s.diagnostics = diagnostics.New(dir)
	})
	return s.diagnostics
}

func NewService() *Service {
	return NewServiceFromBootstrap(DefaultBootstrap())
}

func NewServiceWithBus(bus *Bus) *Service {
	return NewServiceFromBootstrapWithBus(DefaultBootstrap(), bus)
}

func NewServiceFromPath(path string) (*Service, error) {
	return NewServiceFromPathWithBus(path, nil)
}

func NewServiceFromPathWithBus(path string, bus *Bus) (*Service, error) {
	state, err := LoadBootstrap(path)
	if err != nil {
		return nil, err
	}
	if err := migrateLegacySessionAttachments(path); err != nil {
		return nil, err
	}
	if err := sessionAttachmentStore(path).recoverPendingBatches(); err != nil {
		return nil, fmt.Errorf("recover session attachments: %w", err)
	}
	updated := false
	for i := range state.Rooms {
		if interruptSavedTurnProgress(state.Rooms[i].Messages) {
			updated = true
		}
		if interruptSavedCompactions(state.Rooms[i].Messages) {
			updated = true
		}
	}
	svc := newServiceFromNormalized(state, bus)
	svc.statePath = path
	for _, room := range svc.rooms {
		if (room.ScionRepository != "" || isScionCloudChat(*room)) && requestedWorkspaceDir(room.Configuration) == "" {
			if err := svc.ensureRoomWorkspace(room); err != nil {
				return nil, err
			}
			updated = true
		}
	}
	if updated {
		if err := svc.saveLocked(); err != nil {
			return nil, err
		}
	} else {
		svc.diskStamp = svc.snapshotDiskStampLocked()
	}
	return svc, nil
}

func NewServiceFromBootstrap(state Bootstrap) *Service {
	return NewServiceFromBootstrapWithBus(state, nil)
}

func NewServiceFromBootstrapWithBus(state Bootstrap, bus *Bus) *Service {
	return newServiceFromNormalized(normalizeBootstrap(state), bus)
}

func newServiceFromNormalized(state Bootstrap, bus *Bus) *Service {
	svc := &Service{
		bus:             bus,
		taskTitleClaims: make(map[string]string),
	}
	svc.installNormalizedLocked(state)
	return svc
}

func DefaultBootstrap() Bootstrap {
	return Bootstrap{
		CurrentUserID: adminUserID,
		Users:         nil,
		Rooms:         nil,
	}
}

func LoadBootstrap(path string) (Bootstrap, error) {
	persisted, err := readBootstrapIndex(path)
	if err != nil {
		return Bootstrap{}, err
	}
	state, err := loadPersistedBootstrap(path, persisted)
	if err != nil {
		return Bootstrap{}, err
	}
	return normalizeBootstrap(state), nil
}

// LoadBootstrapRoster reads only data needed to decide whether onboarding is
// complete. Opening the IM service still validates every referenced session.
func LoadBootstrapRoster(path string) (Bootstrap, error) {
	index, err := readBootstrapIndex(path)
	if err != nil {
		return Bootstrap{}, err
	}
	state := Bootstrap{CurrentUserID: index.CurrentUserID, Users: index.Users, InviteDraftUserIDs: index.InviteDraftUserIDs}
	for _, room := range index.Rooms {
		state.Rooms = append(state.Rooms, Room{ID: room.ID, IsDirect: room.IsDirect, Members: room.Members})
	}
	return state, nil
}

func readBootstrapIndex(path string) (persistedBootstrap, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if err := checkMissingBootstrap(path); err != nil {
				return persistedBootstrap{}, err
			}
			return persistedBootstrap{CurrentUserID: adminUserID}, nil
		}
		return persistedBootstrap{}, fmt.Errorf("read im bootstrap: %w", err)
	}

	var persisted persistedBootstrap
	if err := json.Unmarshal(data, &persisted); err != nil {
		return persistedBootstrap{}, fmt.Errorf("decode im bootstrap %q: %w; %s", path, err, bootstrapRecoveryGuidance)
	}
	return persisted, nil
}

func (s *Service) Reload() error {
	if s == nil || strings.TrimSpace(s.statePath) == "" {
		return nil
	}

	s.mu.RLock()
	if s.diskStamp.initialized && s.diskStampMatchesLocked() {
		s.mu.RUnlock()
		return nil
	}
	s.mu.RUnlock()

	// Serialize disk reads with delivery so a reload cannot replace a newer
	// in-memory projection with a snapshot read before that delivery.
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.diskStamp.initialized && s.diskStampMatchesLocked() {
		return nil
	}
	state, err := LoadBootstrap(s.statePath)
	if err != nil {
		return err
	}
	s.preserveTurnProgressLocked(&state)
	s.installNormalizedLocked(state)
	s.diskStamp = s.snapshotDiskStampLocked()
	return nil
}

type fileStamp struct {
	exists          bool
	size            int64
	modTimeUnixNano int64
}

type imDiskStamp struct {
	initialized bool
	stateFile   fileStamp
	sessionsDir fileStamp
	threadsDir  fileStamp
	roomFiles   map[string]fileStamp
}

func statFileStamp(path string) fileStamp {
	info, err := os.Stat(path)
	if err != nil {
		return fileStamp{}
	}
	return stampFromInfo(info)
}

func stampFromInfo(info os.FileInfo) fileStamp {
	return fileStamp{
		exists:          true,
		size:            info.Size(),
		modTimeUnixNano: info.ModTime().UnixNano(),
	}
}

func (s *Service) snapshotDiskStampLocked() imDiskStamp {
	if strings.TrimSpace(s.statePath) == "" {
		return imDiskStamp{}
	}
	baseDir := filepath.Dir(s.statePath)
	sessionsDir := filepath.Join(baseDir, sessionsDirName)
	roomFiles := make(map[string]fileStamp, len(s.rooms))
	for roomID := range s.rooms {
		roomFiles[roomID] = statFileStamp(filepath.Join(sessionsDir, roomID+".jsonl"))
	}
	return imDiskStamp{
		initialized: true,
		stateFile:   statFileStamp(s.statePath),
		sessionsDir: statFileStamp(sessionsDir),
		threadsDir:  statFileStamp(filepath.Join(baseDir, threadsDirName)),
		roomFiles:   roomFiles,
	}
}

func (s *Service) diskStampMatchesLocked() bool {
	if !s.diskStamp.initialized || strings.TrimSpace(s.statePath) == "" {
		return false
	}
	baseDir := filepath.Dir(s.statePath)
	sessionsDir := filepath.Join(baseDir, sessionsDirName)
	if statFileStamp(s.statePath) != s.diskStamp.stateFile {
		return false
	}
	if statFileStamp(sessionsDir) != s.diskStamp.sessionsDir {
		return false
	}
	if statFileStamp(filepath.Join(baseDir, threadsDirName)) != s.diskStamp.threadsDir {
		return false
	}
	if len(s.rooms) != len(s.diskStamp.roomFiles) {
		return false
	}
	for roomID, recorded := range s.diskStamp.roomFiles {
		if _, ok := s.rooms[roomID]; !ok {
			return false
		}
		if statFileStamp(filepath.Join(sessionsDir, roomID+".jsonl")) != recorded {
			return false
		}
	}
	return true
}

func SaveBootstrap(path string, state Bootstrap, operations ...*diagnostics.Operation) error {
	operation := diagnostics.OperationArg(operations)
	defer operation.Measure("im.persist")()
	normalize := operation.Measure("im.normalize")
	state = normalizeBootstrap(state)
	normalize()
	operation.Observe("im.rooms_saved", 0, 0, int64(len(state.Rooms)))

	if err := ensureBootstrapDirs(path); err != nil {
		return err
	}

	if err := migrateLegacySessionAttachments(path); err != nil {
		return err
	}
	rooms, err := savePersistedRooms(path, state.Rooms, operations...)
	if err != nil {
		return err
	}
	persisted := persistedBootstrap{CurrentUserID: state.CurrentUserID, Users: state.Users, InviteDraftUserIDs: state.InviteDraftUserIDs, Rooms: rooms}
	if err := writePersistedBootstrap(path, persisted, operations...); err != nil {
		return err
	}

	// Once the index is committed, a cleanup failure cannot roll back the
	// state change. Subsequent full saves retry cleaning unreferenced files.
	defer operation.Measure("im.cleanup")()
	if err := errors.Join(
		cleanupSessionFiles(path, rooms),
		cleanupThreadFiles(path, rooms),
		collectUnreferencedAssets(path, state.Rooms),
	); err != nil {
		slog.Warn("IM state committed with incomplete file cleanup", "error", err)
	}
	return nil
}

func ensureBootstrapDirs(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create im state dir: %w", err)
	}

	sessionsDir := filepath.Join(filepath.Dir(path), sessionsDirName)
	if err := os.MkdirAll(sessionsDir, 0o755); err != nil {
		return fmt.Errorf("create im sessions dir: %w", err)
	}
	threadsDir := filepath.Join(filepath.Dir(path), threadsDirName)
	if err := os.MkdirAll(threadsDir, 0o755); err != nil {
		return fmt.Errorf("create im threads dir: %w", err)
	}
	assetsDir := filepath.Join(filepath.Dir(path), assetsDirName)
	objectsDir := filepath.Join(assetsDir, assetObjectsDirName)
	if err := os.MkdirAll(objectsDir, 0o700); err != nil {
		return fmt.Errorf("create im attachment objects dir: %w", err)
	}
	blobsDir := filepath.Join(assetsDir, assetBlobsDirName, "sha256")
	if err := os.MkdirAll(blobsDir, 0o700); err != nil {
		return fmt.Errorf("create im attachment blobs dir: %w", err)
	}
	for _, privateDir := range []string{assetsDir, objectsDir, filepath.Join(assetsDir, assetBlobsDirName), blobsDir} {
		if err := os.Chmod(privateDir, 0o700); err != nil {
			return fmt.Errorf("set private im attachment directory permissions: %w", err)
		}
	}
	return nil
}

func writePersistedBootstrap(path string, persisted persistedBootstrap, operations ...*diagnostics.Operation) error {
	operation := diagnostics.OperationArg(operations)
	// Activity order is derived from session messages on read. Keep the index
	// stable so unchanged metadata does not need another disk commit.
	persisted.Rooms = slices.Clone(persisted.Rooms)
	slices.SortFunc(persisted.Rooms, func(a, b persistedRoom) int { return strings.Compare(a.ID, b.ID) })
	persisted.Users = slices.Clone(persisted.Users)
	slices.SortFunc(persisted.Users, func(a, b User) int { return strings.Compare(a.ID, b.ID) })
	serialize := operation.Measure("im.serialize")
	data, err := json.MarshalIndent(persisted, "", "  ")
	serialize()
	if err != nil {
		return fmt.Errorf("encode im bootstrap: %w", err)
	}
	data = append(data, '\n')

	if err := writeFileIfChanged(path, data, 0o600, operations...); err != nil {
		return fmt.Errorf("write im bootstrap: %w", err)
	}
	return nil
}

func loadPersistedBootstrap(path string, persisted persistedBootstrap) (Bootstrap, error) {
	state := Bootstrap{
		CurrentUserID:      persisted.CurrentUserID,
		Users:              append([]User(nil), persisted.Users...),
		InviteDraftUserIDs: append([]string(nil), persisted.InviteDraftUserIDs...),
	}

	rooms, err := loadPersistedRooms(path, persisted.Rooms)
	if err != nil {
		return Bootstrap{}, err
	}
	state.Rooms = rooms
	return state, nil
}

func loadPersistedRooms(statePath string, rooms []persistedRoom) ([]Room, error) {
	if len(rooms) == 0 {
		return nil, nil
	}

	loadOne := func(room persistedRoom) (Room, error) {
		messages, err := loadRoomMessages(statePath, room.ID, room.Messages)
		if err != nil {
			return Room{}, err
		}
		threads, err := loadRoomThreads(statePath, room.ID, room.Threads)
		if err != nil {
			return Room{}, err
		}
		return Room{
			CoordinatorInstructions: room.CoordinatorInstructions,

			ContextUsage:         cloneContextUsage(room.ContextUsage),
			ContextUsageEpoch:    room.ContextUsageEpoch,
			CreationWorkspaceDir: room.CreationWorkspaceDir,
			TitleSource:          room.TitleSource,
			Archived:             room.Archived,
			Pinned:               room.Pinned,
			CustomTitle:          room.CustomTitle,
			TaskSession:          room.TaskSession,
			CloudAgent:           cloneCloudAgent(room.CloudAgent),
			Configuration:        taskconfig.Clone(room.Configuration),
			ScionRepository:      room.ScionRepository,
			ScionBranch:          room.ScionBranch,
			ScionWork:            slices.Clone(room.ScionWork),
			ScionIssueLinks:      maps.Clone(room.ScionIssueLinks),
			ScionRemoteMembers:   slices.Clone(room.ScionRemoteMembers),
			ScionRemoteTasks:     maps.Clone(room.ScionRemoteTasks),
			Flow:                 apitypes.CloneFlow(room.Flow),
			SourceTeamID:         room.SourceTeamID,
			CollaborationGuide:   room.CollaborationGuide,
			CoordinatorID:        room.CoordinatorID,
			CreatedBy:            room.CreatedBy,
			ClientRequestID:      room.ClientRequestID,
			CreatedAt:            room.CreatedAt,

			Type:            apitypes.NormalizeRoomType(room.Type),
			AutonomousState: cloneAutonomousState(room.AutonomousState),
			ManagerID:       room.ManagerID,
			ID:              room.ID,
			Title:           room.Title,
			Subtitle:        room.Subtitle,
			Description:     room.Description,
			Locale:          room.Locale,
			SessionID:       room.SessionID,
			SessionAgentID:  room.SessionAgentID,
			IsDirect:        room.IsDirect,
			NotifyAllAgents: room.NotifyAllAgents,
			Members:         append([]string(nil), room.Members...),
			Messages:        messages,
			Threads:         threads,
		}, nil
	}

	loaded := make([]Room, len(rooms))
	if len(rooms) <= 2 {
		for i, room := range rooms {
			item, err := loadOne(room)
			if err != nil {
				return nil, err
			}
			loaded[i] = item
		}
		return loaded, nil
	}

	workers := min(len(rooms), max(4, runtime.NumCPU()))
	var nextIdx atomic.Int64
	var errMu sync.Mutex
	var firstErr error
	var failed atomic.Bool
	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			for !failed.Load() {
				i := int(nextIdx.Add(1) - 1)
				if i >= len(rooms) {
					return
				}
				item, err := loadOne(rooms[i])
				if err != nil {
					errMu.Lock()
					if firstErr == nil {
						firstErr = err
					}
					errMu.Unlock()
					failed.Store(true)
					return
				}
				loaded[i] = item
			}
		}()
	}
	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}
	return loaded, nil
}

func loadRoomMessages(statePath, roomID, relativePath string) ([]Message, error) {
	relativePath = strings.TrimSpace(relativePath)
	if relativePath == "" {
		return nil, nil
	}
	if filepath.Ext(relativePath) != ".jsonl" {
		return nil, fmt.Errorf("decode room %s messages: expected jsonl session path", roomID)
	}
	sessionPath := filepath.Join(filepath.Dir(statePath), filepath.FromSlash(relativePath))
	return loadMessagesJSONL(sessionPath, roomID)
}

func loadRoomThreads(statePath, roomID string, refs []persistedThread) ([]ThreadState, error) {
	if len(refs) == 0 {
		return nil, nil
	}
	threads := make([]ThreadState, 0, len(refs))
	for _, ref := range refs {
		rootID := strings.TrimSpace(ref.RootMessageID)
		if rootID == "" {
			continue
		}
		state := ThreadState{
			RootMessageID: rootID,
			CreatedAt:     ref.CreatedAt,
			Context:       cloneMessages(ref.Context),
			Summary:       ref.Summary,
		}
		if stored, ok, err := loadThreadContextFile(statePath, roomID, rootID); err != nil {
			return nil, err
		} else if ok {
			if !stored.CreatedAt.IsZero() {
				state.CreatedAt = stored.CreatedAt
			}
			if len(stored.Context) > 0 {
				state.Context = cloneMessages(stored.Context)
			}
			if !threadContextSummaryEmpty(stored.Summary) {
				state.Summary = stored.Summary
			}
		}
		threads = append(threads, state)
	}
	return threads, nil
}

func loadThreadContextFile(statePath, roomID, rootMessageID string) (persistedThreadContext, bool, error) {
	path := threadContextPath(statePath, roomID, rootMessageID)
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return persistedThreadContext{}, false, nil
		}
		return persistedThreadContext{}, false, fmt.Errorf("read im thread context: %w", err)
	}
	var stored persistedThreadContext
	if err := json.Unmarshal(data, &stored); err != nil {
		return persistedThreadContext{}, false, fmt.Errorf("decode im thread context: %w", err)
	}
	if strings.TrimSpace(stored.RootMessageID) == "" {
		stored.RootMessageID = rootMessageID
	}
	// The writer leaves pending outbox rows out of the window, but a snapshot
	// written by an older build (or edited by hand) can still carry one. Thread
	// context must never hand an undelivered message to a turn, so drop them on
	// the way in as well. The rows themselves live in the room message log.
	delivered := make([]Message, 0, len(stored.Context))
	for _, message := range stored.Context {
		if message.Pending {
			continue
		}
		delivered = append(delivered, message)
	}
	stored.Context = delivered
	return stored, true, nil
}

func savePersistedRooms(statePath string, rooms []Room, operations ...*diagnostics.Operation) ([]persistedRoom, error) {
	if len(rooms) == 0 {
		return nil, nil
	}

	persisted := make([]persistedRoom, 0, len(rooms))
	for _, room := range rooms {
		if err := saveRoomMessagesForState(statePath, room, operations...); err != nil {
			return nil, err
		}
		if err := saveRoomThreadsForState(statePath, room, operations...); err != nil {
			return nil, err
		}
		persisted = append(persisted, persistedRoomFromRoom(room))
	}
	return persisted, nil
}

func saveRoomMessagesForState(statePath string, room Room, operations ...*diagnostics.Operation) error {
	relativePath := sessionRelativePath(room.ID)
	return saveMessagesJSONL(filepath.Join(filepath.Dir(statePath), filepath.FromSlash(relativePath)), room.ID, room.Messages, operations...)
}

func saveRoomThreadsForState(statePath string, room Room, operations ...*diagnostics.Operation) error {
	operation := diagnostics.OperationArg(operations)
	for _, thread := range room.Threads {
		rootID := strings.TrimSpace(thread.RootMessageID)
		if rootID == "" {
			continue
		}
		stored := persistedThreadContext{
			RootMessageID: rootID,
			CreatedAt:     thread.CreatedAt,
			Context:       cloneMessages(thread.Context),
			Summary:       thread.Summary,
		}
		serialize := operation.Measure("im.serialize")
		data, err := json.MarshalIndent(stored, "", "  ")
		serialize()
		if err != nil {
			return fmt.Errorf("encode im thread context: %w", err)
		}
		data = append(data, '\n')
		path := threadContextPath(statePath, room.ID, rootID)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return fmt.Errorf("create im thread context dir: %w", err)
		}
		if err := writeFileIfChanged(path, data, 0o600, operations...); err != nil {
			return fmt.Errorf("write im thread context: %w", err)
		}
	}
	return nil
}

func persistedRoomFromRoom(room Room) persistedRoom {
	return persistedRoom{
		CoordinatorInstructions: room.CoordinatorInstructions,

		ContextUsage:         cloneContextUsage(room.ContextUsage),
		ContextUsageEpoch:    room.ContextUsageEpoch,
		CreationWorkspaceDir: room.CreationWorkspaceDir,
		TitleSource:          room.TitleSource,
		Archived:             room.Archived,
		Pinned:               room.Pinned,
		CustomTitle:          room.CustomTitle,
		TaskSession:          room.TaskSession,
		CloudAgent:           cloneCloudAgent(room.CloudAgent),
		Configuration:        taskconfig.Clone(room.Configuration),
		ScionRepository:      room.ScionRepository,
		ScionBranch:          room.ScionBranch,
		ScionWork:            slices.Clone(room.ScionWork),
		ScionIssueLinks:      maps.Clone(room.ScionIssueLinks),
		ScionRemoteMembers:   slices.Clone(room.ScionRemoteMembers),
		ScionRemoteTasks:     maps.Clone(room.ScionRemoteTasks),
		Flow:                 apitypes.CloneFlow(room.Flow),
		SourceTeamID:         room.SourceTeamID,
		CollaborationGuide:   room.CollaborationGuide,
		CoordinatorID:        room.CoordinatorID,
		CreatedBy:            room.CreatedBy,
		ClientRequestID:      room.ClientRequestID,
		CreatedAt:            room.CreatedAt,

		Type:            apitypes.NormalizeRoomType(room.Type),
		AutonomousState: cloneAutonomousState(room.AutonomousState),
		ManagerID:       room.ManagerID,
		ID:              room.ID,
		Title:           room.Title,
		Subtitle:        room.Subtitle,
		Description:     room.Description,
		Locale:          room.Locale,
		SessionID:       room.SessionID,
		SessionAgentID:  room.SessionAgentID,
		IsDirect:        room.IsDirect,
		NotifyAllAgents: room.NotifyAllAgents,
		Members:         append([]string(nil), room.Members...),
		Messages:        sessionRelativePath(room.ID),
		Threads:         persistedThreadsFromStates(room.Threads),
	}
}

func persistedThreadsFromStates(states []ThreadState) []persistedThread {
	if len(states) == 0 {
		return nil
	}
	refs := make([]persistedThread, 0, len(states))
	for _, state := range states {
		rootID := strings.TrimSpace(state.RootMessageID)
		if rootID == "" {
			continue
		}
		refs = append(refs, persistedThread{
			RootMessageID: rootID,
			CreatedAt:     state.CreatedAt,
			Summary:       state.Summary,
		})
	}
	return refs
}

func cleanupSessionFiles(statePath string, rooms []persistedRoom) error {
	sessionsDir := filepath.Join(filepath.Dir(statePath), sessionsDirName)
	entries, err := os.ReadDir(sessionsDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("read im sessions dir: %w", err)
	}

	keep := make(map[string]struct{}, len(rooms))
	for _, room := range rooms {
		keep[filepath.Base(sessionRelativePath(room.ID))] = struct{}{}
	}

	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		if _, ok := keep[entry.Name()]; ok {
			continue
		}
		roomID := strings.TrimSuffix(entry.Name(), ".jsonl")
		if err := os.Remove(filepath.Join(sessionsDir, entry.Name())); err != nil {
			return fmt.Errorf("remove stale im session: %w", err)
		}
		if err := removeRoomSessionBlobs(sessionsDir, roomID); err != nil {
			return err
		}
	}
	return cleanupStaleSessionBlobRooms(sessionsDir, rooms)
}

func cleanupStaleSessionBlobRooms(sessionsDir string, rooms []persistedRoom) error {
	blobsRoot := filepath.Join(sessionsDir, sessionBlobsDirName)
	entries, err := os.ReadDir(blobsRoot)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("read im session blobs dir: %w", err)
	}

	keepRooms := make(map[string]struct{}, len(rooms))
	for _, room := range rooms {
		keepRooms[room.ID] = struct{}{}
	}

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		if _, ok := keepRooms[entry.Name()]; ok {
			continue
		}
		if err := os.RemoveAll(filepath.Join(blobsRoot, entry.Name())); err != nil {
			return fmt.Errorf("remove stale im session blobs dir: %w", err)
		}
	}
	return nil
}

func cleanupThreadFiles(statePath string, rooms []persistedRoom) error {
	threadsRoot := filepath.Join(filepath.Dir(statePath), threadsDirName)
	entries, err := os.ReadDir(threadsRoot)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("read im threads dir: %w", err)
	}

	keepRooms := make(map[string]map[string]struct{}, len(rooms))
	for _, room := range rooms {
		roomID := strings.TrimSpace(room.ID)
		if roomID == "" {
			continue
		}
		roots := make(map[string]struct{}, len(room.Threads))
		for _, thread := range room.Threads {
			rootID := strings.TrimSpace(thread.RootMessageID)
			if rootID != "" {
				roots[rootID+".json"] = struct{}{}
			}
		}
		keepRooms[roomID] = roots
	}

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		roomID := entry.Name()
		roomDir := filepath.Join(threadsRoot, roomID)
		keepThreads, ok := keepRooms[roomID]
		if !ok {
			if err := os.RemoveAll(roomDir); err != nil {
				return fmt.Errorf("remove stale im thread room dir: %w", err)
			}
			continue
		}
		threadEntries, err := os.ReadDir(roomDir)
		if err != nil {
			return fmt.Errorf("read im thread room dir: %w", err)
		}
		for _, threadEntry := range threadEntries {
			if threadEntry.IsDir() {
				continue
			}
			if _, ok := keepThreads[threadEntry.Name()]; ok {
				continue
			}
			if err := os.Remove(filepath.Join(roomDir, threadEntry.Name())); err != nil {
				return fmt.Errorf("remove stale im thread context: %w", err)
			}
		}
	}
	return nil
}

func sessionRelativePath(roomID string) string {
	return filepath.ToSlash(filepath.Join(sessionsDirName, roomID+".jsonl"))
}

func threadContextPath(statePath, roomID, rootMessageID string) string {
	return filepath.Join(filepath.Dir(statePath), threadsDirName, roomID, rootMessageID+".json")
}

// cleanupRoomThreadFiles removes the snapshot files of roots the room no longer
// has. saveRoomThreadsForState only writes roots that still exist, so a root
// dropped by a clear would otherwise keep its last context on disk and bring
// the cleared messages back after a restart.
func cleanupRoomThreadFiles(statePath string, room Room) error {
	roomID := strings.TrimSpace(room.ID)
	if roomID == "" {
		return nil
	}
	roomDir := filepath.Join(filepath.Dir(statePath), threadsDirName, roomID)
	entries, err := os.ReadDir(roomDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("read im thread room dir: %w", err)
	}
	keep := make(map[string]struct{}, len(room.Threads))
	for _, thread := range room.Threads {
		if rootID := strings.TrimSpace(thread.RootMessageID); rootID != "" {
			keep[rootID+".json"] = struct{}{}
		}
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		if _, ok := keep[entry.Name()]; ok {
			continue
		}
		if err := os.Remove(filepath.Join(roomDir, entry.Name())); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove stale im thread context: %w", err)
		}
	}
	return nil
}

func threadContextSummaryEmpty(summary ThreadContextSummary) bool {
	return summary.RootExcerpt == "" && summary.MessageCount == 0 && summary.BeforeCount == 0 && summary.AfterCount == 0
}

func EnsureBootstrapState(path string) error {
	state, err := LoadBootstrap(path)
	if err != nil {
		return err
	}
	state = normalizeBootstrap(state)
	state.Rooms = ensureAdminManagerRoom(state.Rooms)
	state.InviteDraftUserIDs = nil
	return SaveBootstrap(path, state)
}

func normalizeBootstrap(state Bootstrap) Bootstrap {
	if state.CurrentUserID == "" {
		state.CurrentUserID = DefaultBootstrap().CurrentUserID
	}
	adminAliases := adminUserAliases(state.Users)
	managerAliases := managerUserAliases(state.Users)
	state.Users = ensureUsers(state.Users)
	state.Rooms = migrateLegacyAdminRoomRefs(cloneRooms(state.Rooms), adminAliases)
	state.Rooms = migrateLegacyManagerRoomRefs(state.Rooms, managerAliases)
	state.Rooms = migrateRoomRefsToUserIDs(state.Rooms)
	for i := range state.Rooms {
		state.Rooms[i].Type = apitypes.NormalizeRoomType(state.Rooms[i].Type)
		if !state.Rooms[i].IsDirect && strings.TrimSpace(state.Rooms[i].SessionID) == "" {
			state.Rooms[i].NotifyAllAgents = false
		}
	}
	if !containsUserID(state.Users, state.CurrentUserID) {
		state.CurrentUserID = migrateLegacyAdminID(state.CurrentUserID, adminAliases)
		state.CurrentUserID = migrateLegacyManagerID(state.CurrentUserID, managerAliases)
		state.CurrentUserID = canonicalIMUserID(state.CurrentUserID)
		if !containsUserID(state.Users, state.CurrentUserID) {
			state.CurrentUserID = defaultCurrentUserID(state.Users)
		}
	}
	return state
}

func ensureUsers(users []User) []User {
	result := append([]User(nil), users...)
	for i := range result {
		result[i] = normalizeUser(result[i])
	}
	if !hasUserName(result, "admin") {
		result = append(result, User{
			ID:          adminUserID,
			Name:        "admin",
			Description: DefaultAdminDescription,
			Role:        "admin",
			Avatar:      "AD",
			IsOnline:    true,
			AccentHex:   "#dc2626",
		})
	} else {
		for i := range result {
			if strings.EqualFold(strings.TrimSpace(result[i].Name), "admin") {
				result[i].ID = adminUserID
				result[i].Name = "admin"
				result[i].Role = "admin"
				if strings.TrimSpace(result[i].Description) == "" {
					result[i].Description = DefaultAdminDescription
				}
			}
		}
	}
	if !hasUserName(result, "manager") {
		result = append(result, User{
			ID:        managerParticipantUserID,
			Name:      "manager",
			Role:      "manager",
			Avatar:    assets.DefaultManagerAvatar,
			IsOnline:  true,
			AccentHex: "#0f766e",
		})
	} else {
		for i := range result {
			if strings.EqualFold(strings.TrimSpace(result[i].Name), "manager") {
				result[i].ID = managerParticipantUserID
				result[i].Name = "manager"
				result[i].Role = "manager"
				result[i].Avatar = assets.NormalizeManagerAvatar(strings.TrimSpace(result[i].Avatar))
			}
		}
	}
	result = dropLegacyAdminUserDuplicates(result)
	result = dropLegacyManagerUserDuplicates(result)
	return result
}

func dropLegacyAdminUserDuplicates(users []User) []User {
	out := make([]User, 0, len(users))
	seen := make(map[string]struct{}, len(users))
	for _, user := range users {
		id := strings.TrimSpace(user.ID)
		if id == "" || id == legacyAdminUserID {
			if strings.EqualFold(strings.TrimSpace(user.Name), "admin") ||
				strings.EqualFold(strings.TrimSpace(user.Role), "admin") {
				id = adminUserID
				user.ID = adminUserID
			}
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, user)
	}
	return out
}

func dropLegacyManagerUserDuplicates(users []User) []User {
	out := make([]User, 0, len(users))
	seen := make(map[string]struct{}, len(users))
	for _, user := range users {
		id := strings.TrimSpace(user.ID)
		if id == "" || id == legacyManagerUserID {
			if strings.EqualFold(strings.TrimSpace(user.Name), "manager") ||
				strings.EqualFold(strings.TrimSpace(user.Role), "manager") {
				id = managerParticipantUserID
				user.ID = managerParticipantUserID
			}
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, user)
	}
	return out
}

func normalizeUser(user User) User {
	user.ID = canonicalIMUserID(user.ID)
	user.Name = strings.TrimSpace(user.Name)
	user.Description = strings.TrimSpace(user.Description)
	user.Role = strings.ToLower(strings.TrimSpace(user.Role))
	user.Participants = nil
	return user
}

func hasUserName(users []User, name string) bool {
	for _, user := range users {
		if strings.EqualFold(strings.TrimSpace(user.Name), name) {
			return true
		}
	}
	return false
}

func containsUserID(users []User, userID string) bool {
	for _, user := range users {
		if user.ID == userID {
			return true
		}
	}
	return false
}

func defaultCurrentUserID(users []User) string {
	for _, preferred := range []string{adminUserID, managerParticipantUserID} {
		if containsUserID(users, preferred) {
			return preferred
		}
	}
	if len(users) > 0 {
		return users[0].ID
	}
	return ""
}

func adminUserAliases(users []User) map[string]struct{} {
	aliases := map[string]struct{}{
		legacyBareAdminUserID: {},
		legacyAdminUserID:     {},
		adminUserID:           {},
	}
	for _, user := range users {
		id := strings.TrimSpace(user.ID)
		if id == "" {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(user.Name), "admin") ||
			strings.EqualFold(strings.TrimSpace(user.Role), "admin") {
			aliases[id] = struct{}{}
		}
	}
	return aliases
}

func managerUserAliases(users []User) map[string]struct{} {
	aliases := map[string]struct{}{
		legacyManagerUserID:             {},
		legacyManagerParticipantID:      {},
		legacyTypedManagerParticipantID: {},
		managerParticipantUserID:        {},
	}
	for _, user := range users {
		id := strings.TrimSpace(user.ID)
		if id == "" {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(user.Name), "manager") ||
			strings.EqualFold(strings.TrimSpace(user.Role), "manager") {
			aliases[id] = struct{}{}
		}
	}
	return aliases
}

func cloneRooms(rooms []Room) []Room {
	cloned := make([]Room, 0, len(rooms))
	for _, room := range rooms {
		cloned = append(cloned, cloneRoom(room))
	}
	return cloned
}

func migrateLegacyAdminRoomRefs(rooms []Room, adminAliases map[string]struct{}) []Room {
	for i := range rooms {
		rooms[i].Members = migrateLegacyAdminIDs(rooms[i].Members, adminAliases)
		for j := range rooms[i].Messages {
			rooms[i].Messages[j].SenderID = migrateLegacyAdminID(rooms[i].Messages[j].SenderID, adminAliases)
			rooms[i].Messages[j].Content = migrateLegacyAdminMentionTags(rooms[i].Messages[j].Content, adminAliases)
			if rooms[i].Messages[j].Event != nil {
				rooms[i].Messages[j].Event.ActorID = migrateLegacyAdminID(rooms[i].Messages[j].Event.ActorID, adminAliases)
				rooms[i].Messages[j].Event.TargetIDs = migrateLegacyAdminIDs(rooms[i].Messages[j].Event.TargetIDs, adminAliases)
			}
			for k := range rooms[i].Messages[j].Mentions {
				rooms[i].Messages[j].Mentions[k].ID = migrateLegacyAdminID(rooms[i].Messages[j].Mentions[k].ID, adminAliases)
			}
		}
	}
	return rooms
}

func migrateLegacyManagerRoomRefs(rooms []Room, managerAliases map[string]struct{}) []Room {
	for i := range rooms {
		rooms[i].Members = migrateLegacyManagerIDs(rooms[i].Members, managerAliases)
		for j := range rooms[i].Messages {
			rooms[i].Messages[j].SenderID = migrateLegacyManagerID(rooms[i].Messages[j].SenderID, managerAliases)
			rooms[i].Messages[j].Content = migrateLegacyManagerMentionTags(rooms[i].Messages[j].Content, managerAliases)
			if rooms[i].Messages[j].Event != nil {
				rooms[i].Messages[j].Event.ActorID = migrateLegacyManagerID(rooms[i].Messages[j].Event.ActorID, managerAliases)
				rooms[i].Messages[j].Event.TargetIDs = migrateLegacyManagerIDs(rooms[i].Messages[j].Event.TargetIDs, managerAliases)
			}
			for k := range rooms[i].Messages[j].Mentions {
				rooms[i].Messages[j].Mentions[k].ID = migrateLegacyManagerID(rooms[i].Messages[j].Mentions[k].ID, managerAliases)
			}
		}
	}
	return rooms
}

func migrateRoomRefsToUserIDs(rooms []Room) []Room {
	for i := range rooms {
		rooms[i].Members = canonicalUserIDs(rooms[i].Members)
		if rooms[i].CloudAgent != nil {
			rooms[i].CloudAgent.UserID = canonicalIMUserID(rooms[i].CloudAgent.UserID)
			rooms[i].CreatedBy = canonicalIMUserID(rooms[i].CreatedBy)
		}
		for j := range rooms[i].Messages {
			rooms[i].Messages[j].SenderID = canonicalIMUserID(rooms[i].Messages[j].SenderID)
			rooms[i].Messages[j].Content = migrateMentionTagsToUserIDs(rooms[i].Messages[j].Content)
			if rooms[i].Messages[j].Event != nil {
				rooms[i].Messages[j].Event.ActorID = canonicalIMUserID(rooms[i].Messages[j].Event.ActorID)
				rooms[i].Messages[j].Event.TargetIDs = canonicalUserIDs(rooms[i].Messages[j].Event.TargetIDs)
			}
			for k := range rooms[i].Messages[j].Mentions {
				rooms[i].Messages[j].Mentions[k].ID = canonicalIMUserID(rooms[i].Messages[j].Mentions[k].ID)
			}
		}
	}
	return rooms
}

func canonicalUserIDs(ids []string) []string {
	if len(ids) == 0 {
		return nil
	}
	out := make([]string, 0, len(ids))
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		id = canonicalIMUserID(id)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

func migrateMentionTagsToUserIDs(content string) string {
	return mentionTagPattern.ReplaceAllStringFunc(content, func(tag string) string {
		matches := mentionTagPattern.FindStringSubmatch(tag)
		if len(matches) <= 1 {
			return tag
		}
		oldID := strings.TrimSpace(matches[1])
		newID := canonicalIMUserID(oldID)
		if newID == "" || newID == oldID {
			return tag
		}
		return strings.Replace(tag, `user_id="`+oldID+`"`, `user_id="`+newID+`"`, 1)
	})
}

func migrateLegacyAdminIDs(ids []string, adminAliases map[string]struct{}) []string {
	if len(ids) == 0 {
		return nil
	}
	out := make([]string, 0, len(ids))
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		id = migrateLegacyAdminID(id, adminAliases)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

func migrateLegacyManagerIDs(ids []string, managerAliases map[string]struct{}) []string {
	if len(ids) == 0 {
		return nil
	}
	out := make([]string, 0, len(ids))
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		id = migrateLegacyManagerID(id, managerAliases)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

func migrateLegacyAdminID(id string, adminAliases map[string]struct{}) string {
	id = strings.TrimSpace(id)
	if _, ok := adminAliases[id]; ok {
		return adminUserID
	}
	return id
}

func migrateLegacyManagerID(id string, managerAliases map[string]struct{}) string {
	id = strings.TrimSpace(id)
	if _, ok := managerAliases[id]; ok {
		return managerParticipantUserID
	}
	return id
}

func migrateLegacyAdminMentionTags(content string, adminAliases map[string]struct{}) string {
	for id := range adminAliases {
		if id == adminUserID {
			continue
		}
		content = strings.ReplaceAll(content, `user_id="`+id+`"`, `user_id="`+adminUserID+`"`)
	}
	return content
}

func migrateLegacyManagerMentionTags(content string, managerAliases map[string]struct{}) string {
	for id := range managerAliases {
		if id == managerParticipantUserID {
			continue
		}
		content = strings.ReplaceAll(content, `user_id="`+id+`"`, `user_id="`+managerParticipantUserID+`"`)
	}
	return content
}

func ensureAdminManagerRoom(rooms []Room) []Room {
	for _, room := range rooms {
		if !room.TaskSession && room.IsDirect && len(room.Members) == 2 && containsUserIDInRoom(room, adminUserID) && containsUserIDInRoom(room, managerParticipantUserID) {
			normalized := room
			if normalized.Title == "Admin & Manager" {
				normalized.Title = "admin & manager"
			}
			if normalized.Description == "Bootstrap room for Admin and Manager." {
				normalized.Description = "Bootstrap room for admin and manager."
			}
			if len(normalized.Messages) > 0 && normalized.Messages[0].Content == "Bootstrap room created for Admin and Manager." {
				normalized.Messages[0].Content = "Bootstrap room created for admin and manager."
			}
			normalized.IsDirect = true
			updated := append([]Room(nil), rooms...)
			for i := range updated {
				if updated[i].ID == normalized.ID {
					updated[i] = normalized
					return updated
				}
			}
			return rooms
		}
	}

	now := time.Now().UTC()
	room := Room{
		ID:          identity.NewID("room-"),
		Title:       "admin & manager",
		Subtitle:    formatConversationSubtitle(2),
		Description: "Bootstrap room for admin and manager.",
		IsDirect:    true,
		Members:     []string{adminUserID, managerParticipantUserID},
		Messages: []Message{
			{
				ID:        identity.NewID("msg-"),
				SenderID:  managerParticipantUserID,
				Content:   "Bootstrap room created for admin and manager.",
				CreatedAt: now,
			},
		},
	}
	return append(cloneRooms(rooms), room)
}

func containsUserIDInRoom(room Room, userID string) bool {
	want := canonicalIMUserID(userID)
	for _, memberID := range room.Members {
		if canonicalIMUserID(memberID) == want {
			return true
		}
	}
	return false
}

func (s *Service) CurrentUserID() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.currentUserID
}

func (s *Service) Bootstrap() Bootstrap {
	return s.bootstrap(false)
}

// WorkspaceBootstrap returns room navigation data. The active transcript is paged separately.
func (s *Service) WorkspaceBootstrap() Bootstrap {
	return s.bootstrap(true)
}

func (s *Service) bootstrap(summary bool) Bootstrap {
	s.mu.RLock()
	defer s.mu.RUnlock()

	users := make([]User, 0, len(s.users))
	for _, user := range s.users {
		users = append(users, s.presentUserLocked(user))
	}
	sortUsersByDisplayName(users)

	rooms := make([]Room, 0, len(s.rooms))
	for _, room := range s.rooms {
		if s.hiddenAgentRoomLocked(*room) {
			continue
		}
		if summary {
			rooms = append(rooms, s.workspaceRoomLocked(*room))
		} else {
			rooms = append(rooms, s.presentRoomLocked(*room, ""))
		}
	}
	slices.SortFunc(rooms, func(a, b Room) int {
		return latestRoomMessageAt(b).Compare(latestRoomMessageAt(a))
	})

	return Bootstrap{
		CurrentUserID: s.currentUserID,
		Users:         users,
		Rooms:         rooms,
	}
}

func (s *Service) ListRooms() []Room {
	return s.ListRoomsWithOptions(ListMessagesOptions{})
}

func (s *Service) ListRoomsWithOptions(opts ListMessagesOptions) []Room {
	rooms := s.ListUnsortedRooms(opts)
	slices.SortFunc(rooms, func(a, b Room) int {
		return latestRoomMessageAt(b).Compare(latestRoomMessageAt(a))
	})
	return rooms
}

// ListUnsortedRooms lets callers filter room snapshots before applying their own ordering.
func (s *Service) ListUnsortedRooms(opts ListMessagesOptions) []Room {
	s.mu.RLock()
	defer s.mu.RUnlock()

	rooms := make([]Room, 0, len(s.rooms))
	locale := messagePresentationLocale(opts.Locale)
	for _, room := range s.rooms {
		if s.hiddenAgentRoomLocked(*room) {
			continue
		}
		presented := s.presentRoomWithOptionsLocked(*room, locale, opts.IncludeThreadReplies)
		rooms = append(rooms, presented)
	}
	return rooms
}

func (s *Service) ListUsers() []User {
	s.mu.RLock()
	defer s.mu.RUnlock()

	users := make([]User, 0, len(s.users))
	for _, user := range s.users {
		users = append(users, s.presentUserLocked(user))
	}
	sortUsersByDisplayName(users)
	return users
}

func (s *Service) ListMembers(roomID string) ([]User, error) {
	roomID = strings.TrimSpace(roomID)
	if roomID == "" {
		return nil, ErrRoomIDRequired
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	room, ok := s.rooms[roomID]
	if !ok {
		return nil, ErrRoomNotFound
	}

	users := make([]User, 0, len(room.Members))
	for _, memberID := range room.Members {
		if s.agentStateLocked(memberID) != "" {
			continue
		}
		user, ok := s.userForLocalIDLocked(memberID)
		if !ok {
			return nil, fmt.Errorf("member user not found: %s", memberID)
		}
		users = append(users, s.presentUserLocked(user))
	}
	return users, nil
}

// RoomIDsForMember returns sorted room IDs where the given user is a member (including direct rooms).
func (s *Service) RoomIDsForMember(userID string) []string {
	userID = canonicalIMUserID(userID)
	if userID == "" {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	var ids []string
	for id, room := range s.rooms {
		if slices.Contains(room.Members, userID) {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids
}

func (s *Service) HasTaskQuestion(roomID, senderID, taskID string, attempt int, since time.Time) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	room := s.rooms[roomID]
	if room == nil {
		return false
	}
	senderID = s.resolveUserIDLocked(senderID)
	for i := len(room.Messages) - 1; i >= 0; i-- {
		m := &room.Messages[i]
		if m.SenderID != senderID || m.CreatedAt.Before(since) || taskmeta.ID(m.Metadata) != taskID || taskmeta.Attempt(m.Metadata) != attempt {
			continue
		}
		meta, _ := m.Metadata["csgclaw"].(map[string]any)
		if meta["delivery_kind"] == "task_question" {
			return true
		}
	}
	return false
}

func (s *Service) ListMessages(roomID string) ([]Message, error) {
	return s.ListMessagesWithOptions(roomID, ListMessagesOptions{})
}

func (s *Service) ListMessagesWithOptions(roomID string, opts ListMessagesOptions) ([]Message, error) {
	roomID = strings.TrimSpace(roomID)
	if roomID == "" {
		return nil, ErrRoomIDRequired
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	room, ok := s.rooms[roomID]
	if !ok {
		return nil, ErrRoomNotFound
	}
	return s.presentMessagesLocked(*room, opts.IncludeThreadReplies, opts.Locale), nil
}

func (s *Service) StartThread(req StartThreadRequest) (ThreadView, bool, error) {
	roomID := strings.TrimSpace(req.RoomID)
	rootID := strings.TrimSpace(req.RootMessageID)
	if roomID == "" {
		return ThreadView{}, false, ErrRoomIDRequired
	}
	if rootID == "" {
		return ThreadView{}, false, fmt.Errorf("root_message_id is required")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	room, ok := s.rooms[roomID]
	if !ok {
		return ThreadView{}, false, ErrRoomNotFound
	}
	rootIndex := messageIndexByID(room.Messages, rootID)
	if rootIndex < 0 {
		return ThreadView{}, false, fmt.Errorf("root message not found")
	}
	if isThreadReply(room.Messages[rootIndex]) {
		return ThreadView{}, false, fmt.Errorf("cannot start a thread from a thread reply")
	}

	created := false
	if threadIndexByRoot(room.Threads, rootID) < 0 {
		room.Threads = append(room.Threads, s.newThreadStateLocked(*room, rootIndex))
		created = true
		if err := s.saveLocked(); err != nil {
			return ThreadView{}, false, err
		}
	}

	view, err := s.threadViewLocked(*room, rootID, true)
	if err != nil {
		return ThreadView{}, false, err
	}
	return view, created, nil
}

func (s *Service) ListThreads(roomID string, opts ThreadListOptions) (ThreadListResponse, error) {
	roomID = strings.TrimSpace(roomID)
	if roomID == "" {
		return ThreadListResponse{}, ErrRoomIDRequired
	}
	include := strings.TrimSpace(strings.ToLower(opts.Include))
	if include == "" {
		include = ThreadListIncludeAll
	}
	if include != ThreadListIncludeAll && include != ThreadListIncludeParticipated {
		return ThreadListResponse{}, fmt.Errorf("invalid include")
	}
	if opts.From < 0 {
		return ThreadListResponse{}, fmt.Errorf("invalid from")
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	room, ok := s.rooms[roomID]
	if !ok {
		return ThreadListResponse{}, ErrRoomNotFound
	}

	views := s.threadCandidatesLocked(*room, include == ThreadListIncludeParticipated)
	start := opts.From
	if start > len(views) {
		start = len(views)
	}
	end := len(views)
	if opts.Limit > 0 && opts.Limit < end-start {
		end = start + opts.Limit
	}
	var resp ThreadListResponse
	for _, v := range views[start:end] {
		resp.Threads = append(resp.Threads, v.thread.view(s, *room, false))
	}
	if end < len(views) {
		resp.NextFrom = fmt.Sprintf("%d", end)
	}
	return resp, nil
}

func (s *Service) GetThread(roomID, rootMessageID string) (ThreadView, error) {
	roomID = strings.TrimSpace(roomID)
	rootMessageID = strings.TrimSpace(rootMessageID)
	if roomID == "" {
		return ThreadView{}, ErrRoomIDRequired
	}
	if rootMessageID == "" {
		return ThreadView{}, fmt.Errorf("root_message_id is required")
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	room, ok := s.rooms[roomID]
	if !ok {
		return ThreadView{}, ErrRoomNotFound
	}
	return s.threadViewLocked(*room, rootMessageID, true)
}

func (s *Service) ListThreadRelations(roomID, rootMessageID string) (ThreadRelationsResponse, error) {
	view, err := s.GetThread(roomID, rootMessageID)
	if err != nil {
		return ThreadRelationsResponse{}, err
	}
	return ThreadRelationsResponse{Chunk: view.Replies}, nil
}

func (s *Service) DeleteRoom(roomID string) error {
	roomID = strings.TrimSpace(roomID)
	if roomID == "" {
		return ErrRoomIDRequired
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	previous, ok := s.rooms[roomID]
	if !ok {
		return ErrRoomNotFound
	}
	delete(s.rooms, roomID)
	s.rebuildSessionRoomIndexLocked()
	if err := s.saveLocked(); err != nil {
		s.rooms[roomID] = previous
		s.rebuildSessionRoomIndexLocked()
		return err
	}
	s.Diagnostics().DeleteRoom(roomID)
	return nil
}

// EnsureAgentSessionRoom atomically resolves or creates the persisted room for
// an anonymous API session. Anonymous callers are represented by user-admin.
func (s *Service) EnsureAgentSessionRoom(req EnsureAgentSessionRoomRequest) (Room, error) {
	sessionID := strings.TrimSpace(req.SessionID)
	agentID := strings.TrimSpace(req.AgentID)
	agentName := strings.TrimSpace(req.AgentName)
	agentUserID := strings.TrimSpace(req.AgentUserID)
	if sessionID == "" {
		return Room{}, fmt.Errorf("session_id is required")
	}
	if agentID == "" {
		return Room{}, fmt.Errorf("agent_id is required")
	}
	if agentName == "" {
		agentName = agentID
	}
	if agentUserID == "" {
		return Room{}, fmt.Errorf("agent_user_id is required")
	}

	s.mu.Lock()
	agentUserID = s.resolveRoomUserIDLocked(agentUserID)
	if _, ok := s.users[adminUserID]; !ok {
		s.mu.Unlock()
		return Room{}, fmt.Errorf("admin user not found")
	}
	if _, ok := s.users[agentUserID]; !ok {
		s.mu.Unlock()
		return Room{}, fmt.Errorf("agent user not found")
	}
	if _, conflicted := s.sessionConflicts[sessionID]; conflicted {
		s.mu.Unlock()
		return Room{}, ErrSessionRoomConflict
	}
	if roomID, ok := s.sessionRooms[sessionID]; ok {
		room, exists := s.rooms[roomID]
		if !exists {
			s.rebuildSessionRoomIndexLocked()
			s.mu.Unlock()
			return Room{}, ErrSessionRoomConflict
		}
		if strings.TrimSpace(room.SessionAgentID) != agentID {
			s.mu.Unlock()
			return Room{}, ErrSessionAgentConflict
		}
		if room.IsDirect || !sessionRoomMembersMatch(*room, adminUserID, agentUserID) {
			s.mu.Unlock()
			return Room{}, ErrSessionRoomMembersConflict
		}
		updated := false
		if !room.NotifyAllAgents {
			room.NotifyAllAgents = true
			if err := s.saveRoomLocked(*room); err != nil {
				room.NotifyAllAgents = false
				s.mu.Unlock()
				return Room{}, err
			}
			updated = true
		}
		presented := s.presentRoomLocked(*room, "")
		bus := s.bus
		s.mu.Unlock()
		if updated {
			publishRoomEvent(bus, EventTypeRoomUpdated, presented)
		}
		return presented, nil
	}

	now := time.Now().UTC()
	title := fmt.Sprintf("Anonymous Session: %s | Agent: %s (%s)", sessionID, agentName, agentID)
	room := Room{
		ID:              s.newRoomIDLocked(),
		Title:           title,
		Subtitle:        formatRoomSubtitle(2),
		Description:     "Created by the anonymous agent session API. Anonymous messages are represented as admin.",
		SessionID:       sessionID,
		SessionAgentID:  agentID,
		NotifyAllAgents: true,
		Members:         []string{adminUserID, agentUserID},
		Messages: []Message{{
			ID:       identity.NewID("msg-"),
			SenderID: adminUserID,
			Kind:     MessageKindEvent,
			Event: &EventPayload{
				Key:     "room_created",
				ActorID: adminUserID,
				Title:   title,
			},
			CreatedAt: now,
		}},
	}
	s.rooms[room.ID] = &room
	s.sessionRooms[sessionID] = room.ID
	if err := s.saveLocked(); err != nil {
		delete(s.rooms, room.ID)
		delete(s.sessionRooms, sessionID)
		s.mu.Unlock()
		return Room{}, err
	}
	presented := s.presentRoomLocked(room, "")
	bus := s.bus
	s.mu.Unlock()
	publishRoomEvent(bus, EventTypeRoomCreated, presented)
	return presented, nil
}

func sessionRoomMembersMatch(room Room, adminID, agentUserID string) bool {
	if len(room.Members) != 2 {
		return false
	}
	return containsUserIDInRoom(room, adminID) && containsUserIDInRoom(room, agentUserID)
}

func (s *Service) UpdateRoom(roomID string, req UpdateRoomRequest) (Room, error) {
	roomID = strings.TrimSpace(roomID)
	if roomID == "" {
		return Room{}, ErrRoomIDRequired
	}
	if req.NotifyAllAgents == nil && req.Title == nil && req.Archived == nil && req.Pinned == nil && req.Configuration == nil &&
		req.CollaborationGuide == nil && req.CoordinatorID == nil && req.CoordinatorInstructions == nil {
		return Room{}, fmt.Errorf("room update is empty")
	}
	if req.Title != nil && strings.TrimSpace(*req.Title) == "" {
		return Room{}, ErrTitleRequired
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	room, ok := s.rooms[roomID]
	if !ok {
		return Room{}, ErrRoomNotFound
	}
	if req.NotifyAllAgents != nil {
		if room.IsDirect {
			return Room{}, fmt.Errorf("direct rooms always notify their agent")
		}
		if strings.TrimSpace(room.SessionID) == "" {
			return Room{}, fmt.Errorf("group room delivery is controlled by its type and @mentions")
		}
	}
	if req.Configuration != nil {
		if !room.IsDirect && !room.IsOnDemand() && !room.UsesUnreadNotifications() {
			return Room{}, fmt.Errorf("workspace configuration requires a task or collaboration room")
		}
		if !room.IsDirect && (req.Configuration.ModelID != "" || req.Configuration.ModelProviderID != "" || req.Configuration.ReasoningEffort != "" || req.Configuration.ExecutionMode != "" || req.Configuration.ScionRepository != "") {
			return Room{}, fmt.Errorf("collaboration rooms only share their working directory")
		}
		if (room.ScionRepository != "" && (req.Configuration.DriveID != "" || requestedWorkspaceDir(room.Configuration) != requestedWorkspaceDir(req.Configuration))) ||
			(room.Configuration != nil && (room.Configuration.WorkspaceDir != req.Configuration.WorkspaceDir || room.Configuration.DriveID != req.Configuration.DriveID)) {
			return Room{}, fmt.Errorf("the session working directory is locked; start a new task")
		}
	}
	next := *room
	if req.CollaborationGuide != nil {
		if room.IsDirect || (!room.IsOnDemand() && !room.UsesUnreadNotifications()) {
			return Room{}, fmt.Errorf("a collaboration guide requires a group collaboration")
		}
		next.CollaborationGuide = strings.TrimSpace(*req.CollaborationGuide)
	}
	if req.CoordinatorInstructions != nil {
		if !room.IsScion() {
			return Room{}, fmt.Errorf("coordinator instructions require a Scion collaboration room")
		}
		next.CoordinatorInstructions = strings.TrimSpace(*req.CoordinatorInstructions)
	}
	if req.CoordinatorID != nil {
		if !room.IsScion() {
			return Room{}, fmt.Errorf("this room uses a fixed collaboration policy")
		}
		id := s.resolveRoomUserIDLocked(strings.TrimSpace(*req.CoordinatorID))
		if !s.isScionAgentMemberLocked(room.Members, id) {
			return Room{}, fmt.Errorf("select an active agent in this room as coordinator")
		}
		next.CoordinatorID = id
	}
	previous := *room
	*room = next
	if req.Configuration != nil {
		room.Configuration = taskconfig.Clone(req.Configuration)
	}
	if req.Title != nil {
		room.Title = strings.TrimSpace(*req.Title)
		room.CustomTitle = true
		if room.TitleSource != "" || (room.TaskSession && room.IsDirect && room.CloudAgent == nil) {
			room.TitleSource = titleSourceManual
		}
	}
	if req.Archived != nil {
		room.Archived = *req.Archived
	}
	if req.Pinned != nil {
		room.Pinned = *req.Pinned
	}
	if req.NotifyAllAgents != nil {
		room.NotifyAllAgents = *req.NotifyAllAgents
	}
	if req.Configuration == nil && room.Title == previous.Title && room.CustomTitle == previous.CustomTitle && room.TitleSource == previous.TitleSource && room.Archived == previous.Archived && room.Pinned == previous.Pinned && room.NotifyAllAgents == previous.NotifyAllAgents &&
		room.CollaborationGuide == previous.CollaborationGuide && room.CoordinatorID == previous.CoordinatorID && room.CoordinatorInstructions == previous.CoordinatorInstructions {
		return s.presentRoomLocked(*room, ""), nil
	}
	if err := s.saveRoomLocked(*room); err != nil {
		*room = previous
		return Room{}, err
	}
	presented := s.presentRoomLocked(*room, "")
	s.publishRoomEventLocked(EventTypeRoomUpdated, presented)
	return presented, nil
}

func (s *Service) DeleteConversation(conversationID string) error {
	return s.DeleteRoom(conversationID)
}

func (s *Service) ClearRoomMessages(roomID string) (Room, error) {
	roomID = strings.TrimSpace(roomID)
	if roomID == "" {
		return Room{}, ErrRoomIDRequired
	}

	s.mu.Lock()
	room, ok := s.rooms[roomID]
	if !ok {
		s.mu.Unlock()
		return Room{}, ErrRoomNotFound
	}
	retained := clearRetainedMessages(room.Messages)
	room.Messages = retained
	room.AutonomousState = nil
	// Thread scopes follow the rows that survived: a state whose root was cleared
	// is dropped, and a deferred reply keeps a usable thread scope.
	s.rebuildThreadStatesLocked(room)
	for _, message := range retained {
		if message.RelatesTo != nil && message.RelatesTo.RelType == RelationTypeThread {
			s.ensureThreadStateLocked(room, message.RelatesTo.EventID)
		}
	}
	room.ContextUsage = nil
	room.ContextUsageEpoch++
	if err := s.saveRoomLocked(*room); err != nil {
		s.mu.Unlock()
		return Room{}, err
	}
	presented := s.presentRoomLocked(*room, "")
	bus := s.bus
	s.mu.Unlock()

	s.Diagnostics().DeleteRoom(roomID)
	publishRoomEvent(bus, EventTypeRoomMessagesCleared, presented)
	return presented, nil
}

// clearRetainedMessages returns the rows a transcript clear must keep: pending
// outbox rows plus the thread roots their replies point at. A pending row is
// user input that has not started a turn yet, so clearing it would silently
// drop the message the user already sent. Its thread root has to survive for
// the same reason: a reply without its root cannot be delivered into the thread
// scope, and the runtime reads the root back when the turn starts.
func clearRetainedMessages(messages []Message) []Message {
	retainedRoots := make(map[string]struct{})
	keep := false
	for _, message := range messages {
		if !message.Pending {
			continue
		}
		keep = true
		if message.RelatesTo != nil && message.RelatesTo.RelType == RelationTypeThread {
			retainedRoots[message.RelatesTo.EventID] = struct{}{}
		}
	}
	if !keep {
		return nil
	}
	var retained []Message
	for _, message := range messages {
		if message.Pending {
			retained = append(retained, message)
			continue
		}
		if _, ok := retainedRoots[message.ID]; ok {
			retained = append(retained, message)
		}
	}
	return retained
}

// DeleteMessage removes one message the sender still owns. A thread root with
// replies is refused: replies carry only the root id, so removing the root would
// leave them unreachable and would drop the whole thread state.
func (s *Service) DeleteMessage(roomID, messageID, senderID string) (Message, error) {
	return s.DeleteMessageContext(context.Background(), roomID, messageID, senderID)
}

// DeletePendingMessage removes only an undelivered outbox row. A delivered
// message must never be removed by a stale participant queue cleanup.
func (s *Service) DeletePendingMessage(roomID, messageID string) (Message, error) {
	return s.deleteMessageContext(context.Background(), roomID, messageID, "", true)
}

func (s *Service) DeleteMessageContext(ctx context.Context, roomID, messageID, senderID string) (Message, error) {
	return s.deleteMessageContext(ctx, roomID, messageID, senderID, false)
}

func (s *Service) deleteMessageContext(ctx context.Context, roomID, messageID, senderID string, pendingOnly bool) (Message, error) {
	operation := diagnostics.BeginOperation(ctx, "im.message_delete")
	defer operation.Finish()

	roomID = strings.TrimSpace(roomID)
	messageID = strings.TrimSpace(messageID)
	senderID = strings.TrimSpace(senderID)
	if roomID == "" {
		return Message{}, ErrRoomIDRequired
	}
	if messageID == "" {
		return Message{}, ErrMessageNotFound
	}

	wait := operation.Measure("im.lock_wait")
	s.mu.Lock()
	wait()
	hold := operation.Measure("im.lock_hold")
	defer func() { hold(); s.mu.Unlock() }()

	room, ok := s.rooms[roomID]
	if !ok {
		return Message{}, ErrRoomNotFound
	}
	if senderID == "" {
		senderID = s.currentUserID
	}
	senderID = s.resolveUserIDLocked(senderID)
	index := messageIndexByID(room.Messages, messageID)
	if index < 0 {
		return Message{}, ErrMessageNotFound
	}
	message := room.Messages[index]
	if pendingOnly {
		if !message.Pending {
			return Message{}, ErrMessageNotPending
		}
	} else if message.SenderID != senderID {
		return Message{}, ErrMessageNotSender
	}
	for _, other := range room.Messages {
		if other.RelatesTo != nil && other.RelatesTo.RelType == RelationTypeThread && other.RelatesTo.EventID == messageID {
			return Message{}, ErrMessageHasThreadReplies
		}
	}

	previousMessages := room.Messages
	previousThreads := room.Threads
	room.Messages = append(append([]Message{}, room.Messages[:index]...), room.Messages[index+1:]...)
	s.rebuildThreadStatesLocked(room)
	if err := s.saveMessageProjectionLocked(*room, false, operation); err != nil {
		room.Messages = previousMessages
		room.Threads = previousThreads
		return Message{}, err
	}
	if s.bus != nil {
		deleted := Message{ID: message.ID, RoomSequence: message.RoomSequence}
		s.bus.Publish(Event{Type: EventTypeMessageDeleted, RoomID: roomID, Message: &deleted})
	}
	return message, nil
}

func (s *Service) DeleteUser(userID string) error {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return fmt.Errorf("user_id is required")
	}

	s.mu.Lock()
	userID = s.resolveUserIDLocked(userID)
	user, ok := s.users[userID]
	if !ok {
		s.mu.Unlock()
		return ErrUserNotFound
	}
	if userID == s.currentUserID {
		s.mu.Unlock()
		return fmt.Errorf("cannot delete current user")
	}
	if user.AgentState == "deleted" {
		s.mu.Unlock()
		return ErrAgentIdentityDeleted
	}

	delete(s.users, userID)
	delete(s.byName, strings.ToLower(user.Name))

	for id, room := range s.rooms {
		delete(room.ContextUsage, userID)
		members := make([]string, 0, len(room.Members))
		for _, memberID := range room.Members {
			if canonicalIMUserID(memberID) != userID {
				members = append(members, memberID)
			}
		}

		messages := make([]Message, 0, len(room.Messages))
		for _, message := range room.Messages {
			if canonicalIMUserID(message.SenderID) != userID {
				messages = append(messages, message)
			}
		}

		if len(members) < 2 {
			delete(s.rooms, id)
			continue
		}

		room.Members = members
		room.Messages = messages
		s.rebuildThreadStatesLocked(room)
		room.Subtitle = formatRoomSubtitle(len(members))
	}
	s.rebuildSessionRoomIndexLocked()

	if err := s.saveLocked(); err != nil {
		s.mu.Unlock()
		return err
	}
	bus := s.bus
	s.mu.Unlock()

	if bus != nil {
		userCopy := user
		bus.Publish(Event{
			Type: EventTypeUserDeleted,
			User: &userCopy,
		})
	}
	return nil
}

func validateAgentUserName(name, role string) error {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case "admin", "member":
		return identity.ValidateMentionName(name)
	default:
		return identity.ValidateAgentName(name)
	}
}

func (s *Service) EnsureAgentUser(req EnsureAgentUserRequest) (User, *Room, error) {
	id := canonicalIMUserID(req.ID)
	name := strings.TrimSpace(req.Name)
	description := strings.TrimSpace(req.Description)
	role := strings.ToLower(strings.TrimSpace(req.Role))
	avatar := strings.TrimSpace(req.Avatar)
	if id == "" {
		return User{}, nil, fmt.Errorf("id is required")
	}
	if err := validateAgentUserName(name, role); err != nil {
		return User{}, nil, err
	}
	if role == "" {
		role = "worker"
	}
	if avatar == "" {
		avatar = initials(name)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if err := s.validateAgentUserLocked(id, name); err != nil {
		return User{}, nil, err
	}
	if existing, ok := s.users[id]; ok {
		var room *Room
		if !req.SkipDirectRoom {
			room, _ = s.ensureAdminAgentRoomLocked(id, existing.Name)
		}
		if err := s.saveLocked(); err != nil {
			return User{}, nil, err
		}
		return existing, room, nil
	}

	user := User{
		ID:          id,
		Name:        name,
		Description: description,
		Role:        role,
		Avatar:      avatar,
		IsOnline:    true,
		AccentHex:   accentHexForID(id),
		CreatedAt:   time.Now().UTC(),
	}
	s.users[id] = user
	s.byName[strings.ToLower(name)] = id
	var room *Room
	var roomCreated bool
	if !req.SkipDirectRoom {
		room, roomCreated = s.ensureAdminAgentRoomLocked(id, name)
	}
	if err := s.saveLocked(); err != nil {
		delete(s.users, id)
		delete(s.byName, strings.ToLower(name))
		if roomCreated && room != nil {
			delete(s.rooms, room.ID)
		}
		return User{}, nil, err
	}
	return user, room, nil
}

func (s *Service) EnsureWorkerUser(req EnsureWorkerUserRequest) (User, *Room, error) {
	return s.EnsureAgentUser(req)
}

func (s *Service) UpdateAgentUser(req UpdateAgentUserRequest) (User, bool, error) {
	id := strings.TrimSpace(req.ID)
	if id == "" {
		return User{}, false, fmt.Errorf("id is required")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	id = canonicalIMUserID(id)
	previous, existed := s.users[id]
	user := previous
	if existed && user.AgentState == "deleted" {
		return User{}, false, ErrAgentIdentityDeleted
	}
	if !existed {
		name := strings.TrimSpace(req.Name)
		if name == "" {
			name = strings.TrimSpace(strings.TrimPrefix(id, "user-"))
			if name == "" {
				name = id
			}
		}
		if err := validateAgentUserName(name, req.Role); err != nil {
			return User{}, false, err
		}
		role := strings.ToLower(strings.TrimSpace(req.Role))
		if role == "" {
			role = "worker"
		}
		user = User{
			ID:          id,
			Name:        name,
			Description: strings.TrimSpace(req.Description),
			Role:        role,
			Avatar:      strings.TrimSpace(req.Avatar),
			IsOnline:    true,
			AccentHex:   accentHexForID(id),
			CreatedAt:   time.Now().UTC(),
		}
	}
	name := strings.TrimSpace(req.Name)
	if name != "" {
		role := strings.TrimSpace(req.Role)
		if role == "" {
			role = user.Role
		}
		if err := validateAgentUserName(name, role); err != nil {
			return User{}, false, err
		}
		if existingID, ok := s.nameOwnerLocked(name); ok && s.resolveUserIDLocked(existingID) != id {
			return User{}, false, fmt.Errorf("name %q %w", name, identity.ErrNameExists)
		}
		user.Name = name
	}
	if description := strings.TrimSpace(req.Description); description != "" {
		user.Description = description
	}
	if role := strings.TrimSpace(req.Role); role != "" {
		user.Role = role
	}
	if avatar := strings.TrimSpace(req.Avatar); avatar != "" {
		user.Avatar = avatar
	}
	user = normalizeUser(user)
	if strings.TrimSpace(user.Avatar) == "" {
		user.Avatar = initials(user.Name)
	}
	s.users[id] = user
	if err := s.saveLocked(); err != nil {
		if existed {
			s.users[id] = previous
		} else {
			delete(s.users, id)
		}
		return User{}, false, err
	}
	if name != "" {
		delete(s.byName, strings.ToLower(strings.TrimSpace(previous.Name)))
		s.byName[strings.ToLower(name)] = id
	}
	return user, true, nil
}

func (s *Service) UpdateUser(req UpdateUserRequest) (User, bool, error) {
	id := strings.TrimSpace(req.ID)
	if id == "" {
		return User{}, false, fmt.Errorf("id is required")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	id = s.resolveUserIDLocked(id)
	user, ok := s.users[id]
	if !ok {
		return User{}, false, nil
	}
	if user.AgentState == "deleted" {
		return User{}, false, ErrAgentIdentityDeleted
	}
	if req.Role != nil {
		role := strings.ToLower(strings.TrimSpace(*req.Role))
		if role != "" {
			user.Role = role
		}
	}
	if req.Name != nil {
		name := strings.TrimSpace(*req.Name)
		if err := validateAgentUserName(name, user.Role); err != nil {
			return User{}, false, err
		}
		if existingID, ok := s.nameOwnerLocked(name); ok && s.resolveUserIDLocked(existingID) != id {
			return User{}, false, fmt.Errorf("name %q already exists", name)
		}
		delete(s.byName, strings.ToLower(strings.TrimSpace(user.Name)))
		user.Name = name
		s.byName[strings.ToLower(name)] = id
	}
	if req.Description != nil {
		user.Description = strings.TrimSpace(*req.Description)
		if user.ID == adminUserID && user.Description == "" {
			user.Description = DefaultAdminDescription
		}
	}
	if req.Avatar != nil {
		user.Avatar = strings.TrimSpace(*req.Avatar)
	}
	if req.Locale != nil {
		user.Locale = messagePresentationLocale(*req.Locale)
	}
	user = normalizeUser(user)
	if user.ID == adminUserID && strings.TrimSpace(user.Description) == "" {
		user.Description = DefaultAdminDescription
	}
	if strings.TrimSpace(user.Avatar) == "" {
		user.Avatar = initials(user.Name)
	}
	s.users[id] = user
	if err := s.saveLocked(); err != nil {
		return User{}, false, err
	}
	return user, true, nil
}

func (s *Service) MessageByClientID(roomID, senderID, clientMessageID string) (Message, bool) {
	if strings.TrimSpace(clientMessageID) == "" {
		return Message{}, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	senderID = s.resolveUserIDLocked(strings.TrimSpace(senderID))
	if _, ok := s.users[senderID]; !ok {
		return Message{}, false
	}
	if room := s.rooms[strings.TrimSpace(roomID)]; room != nil {
		return s.messageByClientIDLocked(room, senderID, strings.TrimSpace(clientMessageID))
	}
	return Message{}, false
}

// PendingOutboxMessage is a persisted outbox row that has not started a turn.
// RoomID is returned alongside the message because the queue is room-scoped and
// Message itself intentionally does not carry its room.
type PendingOutboxMessage struct {
	RoomID  string
	Message Message
}

// PendingOutboxMessages returns every undelivered outbox row in stable room and
// creation order. Startup uses it to rebuild the process-local queue after a
// restart instead of dropping messages the user already sent.
func (s *Service) PendingOutboxMessages() []PendingOutboxMessage {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	roomIDs := make([]string, 0, len(s.rooms))
	for roomID := range s.rooms {
		roomIDs = append(roomIDs, roomID)
	}
	slices.Sort(roomIDs)
	out := make([]PendingOutboxMessage, 0)
	for _, roomID := range roomIDs {
		room := s.rooms[roomID]
		if room == nil {
			continue
		}
		for _, message := range room.Messages {
			if message.Pending {
				out = append(out, PendingOutboxMessage{RoomID: roomID, Message: message})
			}
		}
	}
	return out
}

// MessageExists reports whether a room still owns the message id. Queue
// reservations use it to distinguish an interrupted delete (drop the
// reservation) from an interrupted dispatch (return the item to the queue).
func (s *Service) MessageExists(roomID, messageID string) bool {
	roomID = strings.TrimSpace(roomID)
	messageID = strings.TrimSpace(messageID)
	if roomID == "" || messageID == "" {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	room, ok := s.rooms[roomID]
	return ok && messageIndexByID(room.Messages, messageID) >= 0
}

// MessageIsPending reports whether the room still holds the message as an
// undelivered outbox row. Queue mutations use it as a guard: only a pending row
// may be withdrawn or sent now, because a published message is ordinary room
// history that every addressee already shares.
func (s *Service) MessageIsPending(roomID, messageID string) bool {
	roomID = strings.TrimSpace(roomID)
	messageID = strings.TrimSpace(messageID)
	if roomID == "" || messageID == "" {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	room, ok := s.rooms[roomID]
	if !ok {
		return false
	}
	index := messageIndexByID(room.Messages, messageID)
	return index >= 0 && room.Messages[index].Pending
}

// MessageIsPublished reports whether the room already holds the message as
// ordinary history. The participant queue lists only work the agent has not
// received, so a published message must not appear there at all.
func (s *Service) MessageIsPublished(roomID, messageID string) bool {
	roomID = strings.TrimSpace(roomID)
	messageID = strings.TrimSpace(messageID)
	if roomID == "" || messageID == "" {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	room, ok := s.rooms[roomID]
	if !ok {
		return false
	}
	index := messageIndexByID(room.Messages, messageID)
	return index >= 0 && !room.Messages[index].Pending
}

// MarkMessageDelivered moves a pending outbox message into room history. It is
// idempotent: only the first caller observes changed=true, so exactly one
// worker publishes the message.created event when the turn starts.
func (s *Service) MarkMessageDelivered(roomID, messageID string) (Message, bool, error) {
	roomID = strings.TrimSpace(roomID)
	messageID = strings.TrimSpace(messageID)
	if roomID == "" || messageID == "" {
		return Message{}, false, ErrRoomIDRequired
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	room, ok := s.rooms[roomID]
	if !ok {
		return Message{}, false, ErrRoomNotFound
	}
	index := messageIndexByID(room.Messages, messageID)
	if index < 0 {
		return Message{}, false, ErrMessageNotFound
	}
	if !room.Messages[index].Pending {
		return s.presentMessageLocked(*room, room.Messages[index], ""), false, nil
	}
	original := room.Messages[index]
	delivered := original
	delivered.Pending = false
	// The row becomes visible when the turn starts, not where the user typed
	// it. Readers order by slice position or by CreatedAt, so both have to move
	// together or a reload would sort the message back above the reply it
	// waited for.
	delivered.CreatedAt = time.Now().UTC()
	room.Messages = slices.Delete(room.Messages, index, index+1)
	room.Messages = append(room.Messages, delivered)
	if err := s.saveLocked(); err != nil {
		room.Messages = slices.Delete(room.Messages, len(room.Messages)-1, len(room.Messages))
		room.Messages = slices.Insert(room.Messages, index, original)
		return Message{}, false, err
	}
	return s.presentMessageLocked(*room, delivered, ""), true, nil
}

func (s *Service) CreateMessage(req CreateMessageRequest) (Message, error) {
	message, _, err := s.CreateMessageOnce(req)
	return message, err
}

// CreateMessageOnce creates a message or returns the message previously created
// for the same sender and client-generated idempotency key.
func (s *Service) CreateMessageOnce(req CreateMessageRequest) (Message, bool, error) {
	content := strings.TrimSpace(req.Content)
	roomID := strings.TrimSpace(req.RoomID)
	senderID := strings.TrimSpace(req.SenderID)
	clientMessageID := strings.TrimSpace(req.ClientMessageID)
	if roomID == "" {
		return Message{}, false, ErrRoomIDRequired
	}
	if senderID == "" {
		return Message{}, false, fmt.Errorf("sender_id is required")
	}
	if content == "" && len(req.Attachments) == 0 && req.ResolveAttachments == nil && !req.ResourceSelection.SingleSkill() {
		return Message{}, false, fmt.Errorf("content is required")
	}

	// A completed retry does not need to reopen or copy its attachment sources.
	// The locked check below still resolves retries racing with an initial send.
	if message, found := s.MessageByClientID(roomID, senderID, clientMessageID); found {
		return message, false, nil
	}

	if req.ResolveAttachments != nil {
		referenced, err := req.ResolveAttachments()
		if err != nil {
			return Message{}, false, err
		}
		req.Attachments = append(req.Attachments, referenced...)
	}
	prepared, err := s.prepareMessageAttachments(req.Attachments)
	if err != nil {
		return Message{}, false, err
	}
	defer discardPreparedAttachments(prepared)

	write := s.lockMessage(roomID, req.Locale, len(prepared) > 0 || req.RelatesTo != nil, false)
	defer write.unlock()

	senderUserID := s.resolveUserIDLocked(senderID)
	if _, ok := s.users[senderUserID]; !ok {
		return Message{}, false, fmt.Errorf("sender not found")
	}
	senderID = senderUserID
	content, err = s.contentWithMentionPrefixLocked(content, req.MentionID, false)
	if err != nil {
		return Message{}, false, err
	}

	room, ok := s.rooms[roomID]
	if !ok {
		return Message{}, false, ErrRoomNotFound
	}
	if err := s.validateRoomMessageDispatchLocked(*room, senderID, content, req.Metadata); err != nil {
		return Message{}, false, err
	}
	if clientMessageID != "" {
		if prior, ok := s.messageByClientIDLocked(room, senderID, clientMessageID); ok {
			return prior, false, nil
		}
	}
	previousLocale := room.Locale
	messageCount := len(room.Messages)
	threadCount := len(room.Threads)
	rollbackRoom := func() {
		room.Locale = previousLocale
		room.Messages = room.Messages[:messageCount]
		room.Threads = room.Threads[:threadCount]
	}
	if locale := messagePresentationLocale(req.Locale); strings.TrimSpace(req.Locale) != "" {
		room.Locale = locale
	}
	relation, err := s.scionPostedRelationLocked(room, senderID, req.MentionID, content, req.RelatesTo)
	if err != nil {
		rollbackRoom()
		return Message{}, false, err
	}
	relatesTo, err := s.normalizeMessageRelationLocked(*room, relation)
	if err != nil {
		rollbackRoom()
		return Message{}, false, err
	}
	if relatesTo != nil && relatesTo.RelType == RelationTypeThread {
		s.ensureThreadStateLocked(room, relatesTo.EventID)
	}

	message := s.newMessage("", senderID, MessageKindMessage, content)
	message.ClientMessageID = clientMessageID
	message.Pending = req.DeferDelivery
	if room.IsScion() && room.Flow == nil && !humanRole(s.users[senderID].Role) {
		message.ScionRecipientID = s.scionAddresseeLocked(room, req.MentionID, content)
	}
	message.RelayTranscript = new(req.RelayTranscript)
	message.MemoryUserID = req.MemoryUserID
	message.MemoryExcluded = req.MemoryUserID == ""
	message.Metadata = utils.CloneAnyMap(apitypes.WithResourceSelection(req.Metadata, req.ResourceSelection))
	if !req.DiagnosticStart.IsZero() {
		if message.Metadata == nil {
			message.Metadata = map[string]any{}
		}
		receipt := map[string]any{"source_id": message.ID, "room_id": roomID}
		if targets := s.deliveryTargetsLocked(room, message); len(targets) > 0 {
			receipt["delivery_targets"] = targets
		}
		message.Metadata["diagnostics"] = receipt
	}
	message.RelatesTo = relatesTo
	attachments, err := s.storeMessageAttachmentsLocked(roomID, message.ID, senderID, prepared)
	if err != nil {
		rollbackRoom()
		return Message{}, false, err
	}
	message.Attachments = attachments
	if write.id != "" {
		if err := write.commit(room, sessionEdit{at: -1, message: message}, false); err != nil {
			return Message{}, false, err
		}
	} else {
		s.assignAutonomousSequence(room, &message)
		room.Messages = append(room.Messages, message)
		// Appending a user message changes only this room and the index. Do not
		// checkpoint another room's transient work or collect its assets here.
		if err := s.saveMessageProjectionLocked(*room, false); err != nil {
			rollbackRoom()
			if rollbackErr := s.saveLocked(); rollbackErr != nil {
				return Message{}, false, errors.Join(err, fmt.Errorf("restore IM state after failed message save: %w", rollbackErr))
			}
			return Message{}, false, err
		}
	}
	if !req.DiagnosticStart.IsZero() {
		s.Diagnostics().Source(roomID, message.ID, req.DiagnosticStart)
	}
	return s.presentMessageLocked(*room, message, ""), true, nil
}

func (s *Service) DeliverMessage(req DeliverMessageRequest) (Message, error) {
	return s.DeliverMessageContext(context.Background(), req)
}
func (s *Service) DeliverMessageContext(ctx context.Context, req DeliverMessageRequest) (result Message, resultErr error) {
	operation := diagnostics.BeginOperation(ctx, "im.deliver")
	defer func() {
		if resultErr != nil {
			diagnostics.ReportFailure(ctx, "im.deliver", resultErr, map[string]any{"room_id": req.RoomID, "message_id": req.MessageID})
		}
		operation.Attribute("failed", resultErr != nil)
		operation.Finish()
	}()

	roomID := strings.TrimSpace(req.RoomID)
	senderID := strings.TrimSpace(req.SenderID)
	if roomID == "" {
		return Message{}, ErrRoomIDRequired
	}
	if strings.TrimSpace(req.Content) == "" && len(req.Attachments) == 0 && len(req.AttachmentSources) == 0 {
		return Message{}, fmt.Errorf("text is required")
	}
	finishAttachments := operation.Measure("im.attachment_prepare")
	prepared, err := s.prepareMessageAttachments(req.Attachments, req.AttachmentSources...)
	finishAttachments()
	if err != nil {
		return Message{}, err
	}
	defer discardPreparedAttachments(prepared)

	if err := s.routeScionFinal(ctx, &req); err != nil {
		return Message{}, err
	}
	mentionID, content := strings.TrimSpace(req.MentionID), strings.TrimSpace(req.Content)

	finishWait := operation.Measure("im.lock_wait")
	write := s.lockMessage(roomID, "", len(prepared) > 0 || strings.TrimSpace(req.ThreadRootID) != "", strings.TrimSpace(req.MessageID) != "")
	finishWait()
	write.hold = operation.Measure("im.lock_hold")
	defer write.unlock()
	if senderID == "" {
		senderID = s.currentUserID
	}

	senderUserID := s.resolveUserIDLocked(senderID)
	if _, ok := s.users[senderUserID]; !ok {
		return Message{}, fmt.Errorf("sender not found")
	}
	senderID = senderUserID
	room, ok := s.rooms[roomID]
	if !ok {
		return Message{}, ErrRoomNotFound
	}
	if mentionID == "" && !room.IsScion() {
		mentionID = s.scionReplyMentionLocked(*room, senderID, req.ReplySourceID)
	}
	content, err = s.contentWithMentionPrefixLocked(content, mentionID, req.MentionOnOwnLine)
	if err != nil {
		return Message{}, err
	}
	if s.agentStateLocked(senderID) != "" || s.hiddenAgentRoomLocked(*room) {
		return Message{}, fmt.Errorf("agent is archived or deleted")
	}
	for _, mention := range s.extractMentions(content) {
		if s.agentStateLocked(mention.ID) != "" {
			return Message{}, fmt.Errorf("mentioned agent is archived or deleted")
		}
	}
	var relation *MessageRelation
	if rootID := strings.TrimSpace(req.ThreadRootID); rootID != "" {
		relation = &MessageRelation{RelType: RelationTypeThread, EventID: rootID}
	}
	relatesTo, err := s.normalizeMessageRelationLocked(*room, relation)
	if err != nil {
		return Message{}, err
	}
	if relatesTo != nil && relatesTo.RelType == RelationTypeThread {
		s.ensureThreadStateLocked(room, relatesTo.EventID)
	}

	message := s.newMessage(req.MessageID, senderID, MessageKindMessage, content)
	if room.IsScion() && room.Flow == nil && !humanRole(s.users[senderID].Role) {
		message.ScionRecipientID = s.scionAddresseeLocked(room, mentionID, content)
	}
	message.Metadata = utils.CloneAnyMap(req.Metadata)
	if req.report != nil {
		if !containsUserIDInRoom(*room, mentionID) || !humanRole(s.users[mentionID].Role) || room.Archived ||
			s.defaultScionCoordinatorLocked(*room, ScionRoomCoordinator(*room)) != senderID {
			return Message{}, fmt.Errorf("Scion report recipient or coordinator changed")
		}
		if prev, exists := s.recordScionReportLocked(room, &message, req.report); exists {
			if req.report.explicit || message.ID == prev.ID {
				return s.presentMessageLocked(*room, prev, ""), nil
			}
			// Finish the turn's progress row without a second public answer.
			privateScionActivity(&req, "")
			message = s.newMessage(req.MessageID, senderID, MessageKindMessage, req.Content)
			message.Metadata = req.Metadata
		}
	}
	if req.Transient && (!IsAgentActivityMessage(message) || len(req.Attachments) > 0 || len(req.AttachmentSources) > 0) {
		return Message{}, fmt.Errorf("transient delivery requires activity without attachments")
	}
	message.RelatesTo = relatesTo
	replaceIndex := -1
	if strings.TrimSpace(req.MessageID) != "" {
		for idx := range room.Messages {
			if room.Messages[idx].ID != message.ID {
				continue
			}
			if room.Messages[idx].SenderID != senderID {
				return Message{}, fmt.Errorf("message id %q already exists for another sender", message.ID)
			}
			replaceIndex = idx
			break
		}
	}
	if replaceIndex >= 0 {
		previous := room.Messages[replaceIndex]
		// A terminal snapshot is authoritative for this turn id. A delayed
		// streaming snapshot must not resurrect it as active after a stop was
		// reconciled or recovery marked the turn interrupted.
		if preserveTerminalTurnProgress(previous, message) {
			return s.presentMessageLocked(*room, previous, ""), nil
		}
	}
	attachments, err := s.storeMessageAttachmentsLocked(roomID, message.ID, senderID, prepared)
	if err != nil {
		return Message{}, err
	}
	message.Attachments = attachments
	operationKind := MessageAppend
	if replaceIndex >= 0 {
		previous := room.Messages[replaceIndex]
		message.RoomSequence = previous.RoomSequence
		// A progress placeholder has no public addressee. Keep the recipient
		// resolved from the final reply when it replaces that placeholder.
		if !IsAgentActivityMessage(previous) || IsAgentActivityMessage(message) {
			message.ScionRecipientID = previous.ScionRecipientID
		}
		operationKind = MessageUpdate
		if req.RefreshCreatedAt {
			operationKind = MessageMove
		} else {
			message.CreatedAt = previous.CreatedAt
		}
	}
	edit := sessionEdit{at: replaceIndex, message: message, move: operationKind == MessageMove}
	if write.id != "" {
		if err := write.commit(room, edit, req.Transient, operation); err != nil {
			return Message{}, err
		}
	} else {
		s.assignAutonomousSequence(room, &message)
		edit.message = message
		room.Messages = edit.apply(room.Messages)
		if replaceIndex >= 0 {
			s.rebuildThreadStatesLocked(room)
		}
		if err := s.saveMessageProjectionLocked(*room, req.Transient, operation); err != nil {
			return Message{}, err
		}
	}
	presented := s.presentMessageLocked(*room, message, "")
	finishPublish := operation.Measure("im.publish")
	s.publishMessageCreatedLocked(roomID, senderID, presented, operationKind)
	finishPublish()
	return presented, nil
}

// UpdateDeliveredMessageMetadata records post-delivery results without copying
// attachment bytes again or replacing the delivered content.
func (s *Service) UpdateDeliveredMessageMetadata(roomID, messageID, senderID string, metadata map[string]any) (Message, error) {
	return s.UpdateDeliveredMessageMetadataContext(context.Background(), roomID, messageID, senderID, metadata)
}
func (s *Service) UpdateDeliveredMessageMetadataContext(ctx context.Context, roomID, messageID, senderID string, metadata map[string]any) (Message, error) {
	operation := diagnostics.BeginOperation(ctx, "im.metadata_update")
	defer operation.Finish()

	wait := operation.Measure("im.lock_wait")
	write := s.lockMessage(roomID, "", false, true)
	wait()
	write.hold = operation.Measure("im.lock_hold")
	defer write.unlock()
	room, ok := s.rooms[roomID]
	if !ok {
		return Message{}, ErrRoomNotFound
	}
	senderID = s.resolveUserIDLocked(senderID)
	for i := range room.Messages {
		if room.Messages[i].ID != messageID {
			continue
		}
		if room.Messages[i].SenderID != senderID {
			return Message{}, fmt.Errorf("message belongs to another sender")
		}
		if write.id != "" {
			updated := room.Messages[i]
			updated.Metadata = utils.CloneAnyMap(metadata)
			if err := write.commit(room, sessionEdit{at: i, message: updated}, false, operation); err != nil {
				return Message{}, err
			}
		} else {
			delete(s.cursors, room.ID)
			previousMetadata := room.Messages[i].Metadata
			previousThreads := room.Threads
			room.Messages[i].Metadata = utils.CloneAnyMap(metadata)
			s.rebuildThreadStatesLocked(room)
			var saveErr error
			if room.CloudAgent != nil && s.statePath != "" && len(room.Threads) == len(previousThreads) {
				// Cloud dispatch checkpoints leave the room index intact.
				saveErr = saveRoomThreadsForState(s.statePath, *room, operation)
				if saveErr == nil {
					saveErr = saveRoomMessagesForState(s.statePath, *room, operation)
				}
				if saveErr == nil {
					s.recordSessionStampLocked(room.ID)
				}
			} else {
				saveErr = s.saveMessageProjectionLocked(*room, false, operation)
			}
			if saveErr != nil {
				if room.CloudAgent != nil {
					room.Messages[i].Metadata = previousMetadata
					room.Threads = previousThreads
				}
				return Message{}, saveErr
			}
		}
		presented := s.presentMessageLocked(*room, room.Messages[i], "")
		s.publishMessageCreatedLocked(roomID, senderID, presented, MessageUpdate)
		return presented, nil
	}
	return Message{}, fmt.Errorf("message not found")
}

func (s *Service) DeliverEvent(req DeliverEventRequest) (Message, error) {
	return s.deliverEvent(req, nil)
}

// DeliverEventOnce distinguishes a new append from a replay under the same lock.
func (s *Service) DeliverEventOnce(req DeliverEventRequest) (Message, bool, error) {
	created := false
	m, err := s.deliverEvent(req, &created)
	return m, created, err
}

func (s *Service) deliverEvent(req DeliverEventRequest, created *bool) (Message, error) {
	roomID := strings.TrimSpace(req.RoomID)
	senderID := strings.TrimSpace(req.SenderID)
	mentionID := strings.TrimSpace(req.MentionID)
	content := strings.TrimSpace(req.Content)
	if roomID == "" {
		return Message{}, ErrRoomIDRequired
	}
	if content == "" && req.Event == nil {
		return Message{}, fmt.Errorf("event content is required")
	}
	write := s.lockMessage(roomID, "", false, strings.TrimSpace(req.MessageID) != "")
	defer write.unlock()
	if senderID == "" {
		senderID = s.currentUserID
	}

	senderUserID := s.resolveUserIDLocked(senderID)
	if _, ok := s.users[senderUserID]; !ok {
		return Message{}, fmt.Errorf("sender not found")
	}
	senderID = senderUserID
	content, err := s.contentWithMentionPrefixLocked(content, mentionID, false)
	if err != nil {
		return Message{}, err
	}
	room, ok := s.rooms[roomID]
	if !ok {
		return Message{}, ErrRoomNotFound
	}
	mentions := s.extractMentions(content)
	if IsScionCommentEvent(Message{Event: req.Event}) {
		if room.ScionRepository == "" || room.Archived || !containsUserIDInRoom(*room, senderID) {
			return Message{}, fmt.Errorf("invalid Scion comment event")
		}
		mentions = nil
	}
	notice := Message{Event: req.Event, Metadata: req.Metadata}
	handoff := IsScionHandoff(notice)
	if isScionMentionEvent(req.Event) || handoff {
		valid := req.Event.Key == ScionIssueMentionEventKey && ScionIssueNoticeNumber(notice) > 0
		if handoff {
			valid = room.IsScion() && req.MessageID != "" && content != "" && len(req.Event.TargetIDs) == 1
		}
		if req.Event.Key == ScionReviewMentionEventKey {
			valid = ScionReviewNoticeNumber(notice) > 0 && (room.IsDirect || room.IsScion())
		}
		if room.ScionRepository == "" || room.Archived || !containsUserIDInRoom(*room, senderID) ||
			len(req.Event.TargetIDs) == 0 || !valid {
			return Message{}, fmt.Errorf("invalid Scion mention event")
		}
		for _, id := range req.Event.TargetIDs {
			if (id == senderID && !IsScionSuccessor(notice)) || !s.isScionAgentMemberLocked(room.Members, id) {
				return Message{}, fmt.Errorf("mention an active Agent in this room")
			}
		}
		// A delivery stays a single state event. Its target receives unread work
		// without adding a chat mention or a second copy to the topic.
		if req.Event.Key == "scion_issue_changed" {
			mentions = nil
		} else {
			mentions = s.mentionsForUserIDs(req.Event.TargetIDs)
		}
	} else if mentionID != "" {
		mentionUserID := s.resolveUserIDLocked(mentionID)
		if _, ok := s.users[mentionUserID]; !ok {
			return Message{}, fmt.Errorf("mentioned user not found")
		}
		mentions = appendMissingMentions(mentions, s.mentionsForUserIDs([]string{mentionUserID}))
	}

	message := s.newMessage(req.MessageID, senderID, MessageKindEvent, content)
	if room.IsScion() && req.Event != nil && req.Event.Key == ScionIssueMentionEventKey {
		number := ScionIssueNoticeNumber(Message{Metadata: req.Metadata})
		if topic := scionLinkedTopic(room, number); topic != "" {
			message.RelatesTo = &MessageRelation{RelType: RelationTypeThread, EventID: topic}
		}
		for _, work := range room.ScionWork {
			if work.Number == number && work.ThreadRootID != "" && messageIndexByID(room.Messages, work.ThreadRootID) >= 0 {
				message.RelatesTo = &MessageRelation{RelType: RelationTypeThread, EventID: work.ThreadRootID}
				break
			}
		}
	}
	message.Event = cloneEventPayload(req.Event)
	message.Metadata = utils.CloneAnyMap(req.Metadata)
	markScionInboxNotice(room, &message)
	message.Mentions = mentions
	if strings.TrimSpace(req.MessageID) != "" {
		for idx := range room.Messages {
			if room.Messages[idx].ID != message.ID {
				continue
			}
			if room.Messages[idx].SenderID != senderID {
				return Message{}, fmt.Errorf("message id %q already exists for another sender", message.ID)
			}
			existing := room.Messages[idx]
			if handoff || isScionMentionEvent(message.Event) {
				if !equalDeliveredEventMessage(existing, message) {
					return Message{}, fmt.Errorf("Scion mention event already exists with different content or targets")
				}
				return s.presentMessageLocked(*room, existing, ""), nil
			}
			message.CreatedAt = existing.CreatedAt
			message.RoomSequence = existing.RoomSequence
			if equalDeliveredEventMessage(existing, message) {
				return s.presentMessageLocked(*room, existing, ""), nil
			}
			if write.id != "" {
				if err := write.commit(room, sessionEdit{at: idx, message: message}, false); err != nil {
					return Message{}, err
				}
			} else {
				room.Messages[idx] = message
				if err := s.saveMessageProjectionLocked(*room, false); err != nil {
					room.Messages[idx] = existing
					return Message{}, err
				}
			}
			presented := s.presentMessageLocked(*room, message, "")
			s.publishMessageCreatedLocked(roomID, senderID, presented, MessageUpdate)
			return presented, nil
		}
	}
	if write.id != "" {
		if err := write.commit(room, sessionEdit{at: -1, message: message}, false); err != nil {
			return Message{}, err
		}
	} else {
		previousThreads := room.Threads
		if message.RelatesTo != nil {
			s.ensureThreadStateLocked(room, message.RelatesTo.EventID)
		}
		previousMessages := room.Messages
		previousAutonomousState := cloneAutonomousState(room.AutonomousState)
		s.assignAutonomousSequence(room, &message)
		room.Messages = append(room.Messages, message)
		if err := s.saveMessageProjectionLocked(*room, false); err != nil {
			room.Messages = previousMessages
			room.Threads = previousThreads
			room.AutonomousState = previousAutonomousState
			return Message{}, err
		}
	}
	presented := s.presentMessageLocked(*room, message, "")
	if created != nil {
		*created = true
	}
	s.publishMessageCreatedLocked(roomID, senderID, presented, MessageAppend)
	return presented, nil
}

func equalDeliveredEventMessage(a, b Message) bool {
	if a.Kind != b.Kind || a.Content != b.Content || a.SenderID != b.SenderID {
		return false
	}
	if !equalEventPayload(a.Event, b.Event) {
		return false
	}
	if len(a.Mentions) != len(b.Mentions) {
		return false
	}
	for i := range a.Mentions {
		if a.Mentions[i] != b.Mentions[i] {
			return false
		}
	}
	if len(a.Metadata) == 0 && len(b.Metadata) == 0 {
		return true
	}
	left, errL := json.Marshal(a.Metadata)
	right, errR := json.Marshal(b.Metadata)
	return errL == nil && errR == nil && string(left) == string(right)
}

func equalEventPayload(a, b *EventPayload) bool {
	if a == nil || b == nil {
		return a == b
	}
	if a.Key != b.Key || a.ActorID != b.ActorID || a.Title != b.Title || len(a.TargetIDs) != len(b.TargetIDs) {
		return false
	}
	for i := range a.TargetIDs {
		if a.TargetIDs[i] != b.TargetIDs[i] {
			return false
		}
	}
	return true
}

func (s *Service) publishMessageCreatedLocked(roomID, senderID string, message Message, operation MessageOperation) {
	if s.bus == nil {
		return
	}
	sender, ok := s.userForLocalIDLocked(senderID)
	if !ok {
		return
	}
	messageCopy := message
	senderCopy := sender
	s.bus.Publish(Event{
		Type:             EventTypeMessageCreated,
		MessageOperation: operation,
		RoomID:           roomID,
		Message:          &messageCopy,
		Sender:           &senderCopy,
	})
}

func (s *Service) publishRoomEventLocked(eventType string, room Room) {
	publishRoomEvent(s.bus, eventType, room)
}

func publishRoomEvent(bus *Bus, eventType string, room Room) {
	if bus == nil {
		return
	}
	roomCopy := room
	bus.Publish(Event{
		Type:   eventType,
		RoomID: room.ID,
		Room:   &roomCopy,
	})
}

func (s *Service) newRoomIDLocked() string {
	for {
		id := identity.NewID("room-")
		if _, exists := s.rooms[id]; !exists {
			return id
		}
	}
}

func (s *Service) CreateRoom(req CreateRoomRequest) (Room, error) {
	req.SourceTeamID = strings.TrimSpace(req.SourceTeamID)
	req.Type = apitypes.NormalizeRoomType(req.Type)
	if req.Type != apitypes.RoomTypeFree && req.Type != apitypes.RoomTypeOnDemand && req.Type != apitypes.RoomTypeAutonomous && req.Type != apitypes.RoomTypeScion {
		return Room{}, fmt.Errorf("unsupported room type")
	}
	if req.Type == apitypes.RoomTypeScion && (req.ScionBranch != "" || strings.TrimSpace(req.ScionRepository) == "") {
		return Room{}, fmt.Errorf("Scion collaboration requires a repository and cannot pin a branch")
	}
	if req.Type == apitypes.RoomTypeOnDemand {
		if strings.TrimSpace(req.ManagerID) == "" {
			req.ManagerID = ManagerUserID
		}
		req.MemberIDs = append(append([]string(nil), req.MemberIDs...), req.ManagerID)
	}
	if req.IsDirect && req.Type != apitypes.RoomTypeFree {
		return Room{}, fmt.Errorf("direct conversations must use free delivery")
	}
	if len(req.ClientRequestID) > 128 {
		return Room{}, fmt.Errorf("client_request_id is too long")
	}
	title := strings.TrimSpace(req.Title)
	description := strings.TrimSpace(req.Description)
	creatorID := strings.TrimSpace(req.CreatorID)
	if title == "" {
		return Room{}, ErrTitleRequired
	}
	if creatorID == "" {
		return Room{}, ErrCreatorIDRequired
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	creatorUserID := s.resolveRoomUserIDLocked(creatorID)
	if _, ok := s.users[creatorUserID]; !ok {
		return Room{}, ErrCreatorNotFound
	}
	creatorID = creatorUserID

	members, err := s.normalizeMembers(creatorUserID, req.MemberIDs)
	if err != nil {
		return Room{}, err
	}

	if req.IsDirect && len(members) != 2 {
		return Room{}, fmt.Errorf("direct conversations require exactly two members")
	}
	if req.Flow != nil {
		if req.Type != apitypes.RoomTypeScion {
			return Room{}, fmt.Errorf("a collaboration flow needs a Scion repository in a group conversation")
		}
		// Owners are named like members; resolve both the same way.
		requested := apitypes.CloneFlow(req.Flow)
		for i := range requested.Stages {
			requested.Stages[i].Owner = s.resolveRoomUserIDLocked(requested.Stages[i].Owner)
		}
		flow, err := apitypes.NormalizeFlow(requested, members, creatorID)
		if err != nil {
			return Room{}, err
		}
		req.Flow = flow
	}
	if req.ClientRequestID != "" {
		for _, existing := range s.rooms {
			if existing.CreatedBy == creatorID && existing.ClientRequestID == req.ClientRequestID {
				if existing.TaskSession != req.TaskSession || existing.IsDirect != req.IsDirect || existing.Type != req.Type || !sameRoomMembers(existing.Members, members) || !sameCollaborationCreation(*existing, req) {
					return Room{}, fmt.Errorf("client_request_id already belongs to another conversation")
				}
				return s.presentRoomLocked(*existing, req.Locale), nil
			}
		}
	}
	// Check after request deduplication so retries of saved hosted plans still work.
	if req.ScionRepository != "" && !req.IsDirect && req.Type != apitypes.RoomTypeScion {
		return Room{}, fmt.Errorf("new Scion collaboration rooms require Scion mode")
	}
	managerID := ""
	if req.Type == apitypes.RoomTypeOnDemand {
		managerID = s.resolveRoomUserIDLocked(req.ManagerID)
		if _, ok := s.users[managerID]; !ok {
			return Room{}, fmt.Errorf("room manager is unavailable")
		}
	}
	room := Room{
		Type:               req.Type,
		ManagerID:          managerID,
		ID:                 s.newRoomIDLocked(),
		Title:              title,
		Subtitle:           formatRoomSubtitle(len(members) + len(req.ScionRemoteMembers)),
		Description:        description,
		Locale:             messagePresentationLocale(req.Locale),
		IsDirect:           req.IsDirect,
		TaskSession:        req.TaskSession,
		CloudAgent:         cloneCloudAgent(req.CloudAgent),
		Configuration:      taskconfig.Clone(req.Configuration),
		ScionRepository:    req.ScionRepository,
		ScionRemoteMembers: slices.Clone(req.ScionRemoteMembers),
		ScionBranch:        req.ScionBranch,
		Flow:               apitypes.CloneFlow(req.Flow),
		SourceTeamID:       req.SourceTeamID,
		CollaborationGuide: req.CollaborationGuide,
		CustomTitle:        req.TaskSession,
		TitleSource:        initialTitleSource(req),
		CreatedBy:          creatorID,
		ClientRequestID:    req.ClientRequestID,
		CreatedAt:          time.Now().UTC(),
		Members:            members,
		Messages: []Message{
			{
				ID:       identity.NewID("msg-"),
				SenderID: creatorID,
				Kind:     MessageKindEvent,
				Event: &EventPayload{
					Key:     "room_created",
					ActorID: creatorID,
					Title:   title,
				},
				CreatedAt: time.Now().UTC(),
			},
		},
	}

	if room.IsScion() && room.Flow == nil {
		room.CoordinatorID = s.defaultScionCoordinatorLocked(room, req.CoordinatorID)
	}
	if len(room.ScionRemoteMembers) > 0 && (!room.IsScion() || room.Flow != nil || room.CoordinatorID == "") {
		return Room{}, fmt.Errorf("remote members require a local Scion coordinator")
	}
	if room.IsScion() {
		room.CollaborationGuide = newScionCollaborationGuide(room)
	} else if (room.IsOnDemand() || room.UsesUnreadNotifications()) && strings.TrimSpace(room.CollaborationGuide) == "" {
		room.CollaborationGuide = defaultCollaborationGuide(room)
	}
	if room.ScionRepository != "" || isScionCloudChat(room) || room.IsOnDemand() || room.UsesUnreadNotifications() {
		requested := requestedWorkspaceDir(req.Configuration)
		room.CreationWorkspaceDir = &requested
	}
	if err := s.ensureRoomWorkspace(&room); err != nil {
		return Room{}, err
	}
	s.rooms[room.ID] = &room
	if err := s.saveLocked(); err != nil {
		delete(s.rooms, room.ID)
		return Room{}, err
	}
	presented := s.presentRoomLocked(room, messagePresentationLocale(req.Locale))
	s.publishRoomEventLocked(EventTypeRoomCreated, presented)
	return presented, nil
}

func (s *Service) CreateConversation(req CreateConversationRequest) (Conversation, error) {
	return s.CreateRoom(req)
}

func (s *Service) AddRoomMembers(req AddRoomMembersRequest) (Room, error) {
	roomID := strings.TrimSpace(req.RoomID)
	inviterID := strings.TrimSpace(req.InviterID)
	if roomID == "" {
		return Room{}, ErrRoomIDRequired
	}
	if inviterID == "" {
		return Room{}, ErrInviterIDRequired
	}
	if len(req.UserIDs) == 0 && len(req.ScionRemoteMembers) == 0 {
		return Room{}, ErrUserIDsRequired
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	room, ok := s.rooms[roomID]
	if !ok {
		return Room{}, ErrRoomNotFound
	}
	inviterUserID := s.resolveRoomUserIDLocked(inviterID)
	if _, ok := s.users[inviterUserID]; !ok {
		return Room{}, ErrInviterNotFound
	}
	inviterID = inviterUserID
	if !slices.Contains(room.Members, inviterID) {
		return Room{}, ErrInviterNotRoomMember
	}
	if room.IsDirect {
		return Room{}, fmt.Errorf("cannot add members to direct room")
	}
	if strings.TrimSpace(room.SessionID) != "" {
		return Room{}, fmt.Errorf("cannot add members to agent session room")
	}

	if s.agentStateLocked(inviterID) != "" {
		return Room{}, fmt.Errorf("agent is archived or deleted")
	}
	for _, id := range req.UserIDs {
		if s.agentStateLocked(id) != "" {
			return Room{}, fmt.Errorf("agent is archived or deleted")
		}
	}
	existing := make(map[string]struct{}, len(room.Members))
	for _, id := range room.Members {
		existing[id] = struct{}{}
	}

	addedIDs := make([]string, 0, len(req.UserIDs))
	for _, userID := range req.UserIDs {
		userID = s.resolveRoomUserIDLocked(userID)
		if userID == "" {
			continue
		}
		user, ok := s.users[userID]
		if !ok {
			return Room{}, fmt.Errorf("%w: %s", ErrUserNotFound, userID)
		}
		if _, ok := existing[userID]; ok {
			continue
		}
		if user.Role == "cloud" {
			return Room{}, fmt.Errorf("cannot invite a cloud agent to this room")
		}
		if s.isLegacyNotifierLocked(user) {
			return Room{}, fmt.Errorf("cannot invite a legacy notifier to this room")
		}
		existing[userID] = struct{}{}
		addedIDs = append(addedIDs, userID)
	}
	var remote []apitypes.ScionRemoteMember
	if len(req.ScionRemoteMembers) > 0 {
		if room.Archived || !room.IsScion() || room.Flow != nil || !s.isScionAgentMemberLocked(room.Members, room.CoordinatorID) {
			return Room{}, errors.New("active Scion room and local coordinator required")
		}
		for _, member := range req.ScionRemoteMembers {
			if !slices.ContainsFunc(room.ScionRemoteMembers, func(m apitypes.ScionRemoteMember) bool { return m.AgentID == member.AgentID }) {
				remote = append(remote, member)
			}
		}
	}
	if len(addedIDs) == 0 && len(remote) == 0 {
		return Room{}, ErrNoNewUsersToInvite
	}

	previous := *room
	room.ScionRemoteMembers = append(room.ScionRemoteMembers, remote...)
	room.Members = append(room.Members, addedIDs...)
	room.Subtitle = formatRoomSubtitle(len(room.Members) + len(room.ScionRemoteMembers))
	if len(addedIDs) > 0 {
		room.Messages = append(room.Messages, Message{
			ID:       identity.NewID("msg-"),
			SenderID: inviterID,
			Kind:     MessageKindEvent,
			Event: &EventPayload{
				Key:       "room_members_added",
				ActorID:   inviterID,
				TargetIDs: append([]string(nil), addedIDs...),
			},
			CreatedAt: time.Now().UTC(),
			Mentions:  s.mentionsForUserIDs(addedIDs),
		})
	}
	if err := s.saveLocked(); err != nil {
		*room = previous
		return Room{}, err
	}

	presented := s.presentRoomLocked(*room, messagePresentationLocale(req.Locale))
	if len(addedIDs) == 0 {
		s.publishRoomEventLocked(EventTypeRoomUpdated, presented)
	} else {
		s.publishRoomEventLocked(EventTypeRoomMembersAdded, presented)
	}
	return presented, nil
}

func (s *Service) RemoveRoomMembers(req AddRoomMembersRequest) (Room, error) {
	roomID := strings.TrimSpace(req.RoomID)
	inviterID := strings.TrimSpace(req.InviterID)
	if roomID == "" {
		return Room{}, ErrRoomIDRequired
	}
	if inviterID == "" {
		return Room{}, ErrInviterIDRequired
	}
	if len(req.UserIDs) == 0 {
		return Room{}, ErrUserIDsRequired
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	room, ok := s.rooms[roomID]
	if !ok {
		return Room{}, ErrRoomNotFound
	}
	inviterUserID := s.resolveRoomUserIDLocked(inviterID)
	if _, ok := s.users[inviterUserID]; !ok {
		return Room{}, ErrInviterNotFound
	}
	inviterID = inviterUserID
	if !slices.Contains(room.Members, inviterID) {
		return Room{}, ErrInviterNotRoomMember
	}
	if room.IsDirect {
		return Room{}, fmt.Errorf("cannot remove members from direct room")
	}
	if strings.TrimSpace(room.SessionID) != "" {
		return Room{}, fmt.Errorf("cannot remove members from agent session room")
	}

	if apitypes.NormalizeRoomType(room.Type) == apitypes.RoomTypeOnDemand {
		for _, id := range req.UserIDs {
			if s.resolveRoomUserIDLocked(id) == room.ManagerID {
				return Room{}, fmt.Errorf("cannot remove the collaboration manager")
			}
		}
	}
	removing := make(map[string]struct{}, len(req.UserIDs))
	for _, userID := range req.UserIDs {
		userID = s.resolveRoomUserIDLocked(userID)
		if userID == "" {
			continue
		}
		if _, ok := s.users[userID]; !ok {
			return Room{}, fmt.Errorf("%w: %s", ErrUserNotFound, userID)
		}
		if userID == inviterID {
			continue
		}
		if userID == room.CoordinatorID {
			return Room{}, fmt.Errorf("assign another room coordinator before removing this member")
		}
		removing[userID] = struct{}{}
	}
	if len(removing) == 0 {
		return Room{}, fmt.Errorf("no removable users")
	}
	if flow := apitypes.FlowView(*room); flow != nil {
		for _, stage := range flow.Stages {
			if _, remove := removing[s.resolveRoomUserIDLocked(stage.Owner)]; remove && stage.Status != apitypes.FlowStatusDone {
				return Room{}, fmt.Errorf("%w: %s", ErrUnfinishedFlowStageOwner, stage.Title)
			}
		}
	}

	remaining := make([]string, 0, len(room.Members))
	removedIDs := make([]string, 0, len(removing))
	for _, memberID := range room.Members {
		if _, ok := removing[memberID]; ok {
			removedIDs = append(removedIDs, memberID)
			continue
		}
		remaining = append(remaining, memberID)
	}
	if len(removedIDs) == 0 {
		return Room{}, fmt.Errorf("no matching users to remove")
	}

	room.Members = remaining
	for _, id := range removedIDs {
		delete(room.ContextUsage, id)
	}
	room.Subtitle = formatRoomSubtitle(len(room.Members) + len(room.ScionRemoteMembers))
	room.Messages = append(room.Messages, Message{
		ID:       identity.NewID("msg-"),
		SenderID: inviterID,
		Kind:     MessageKindEvent,
		Event: &EventPayload{
			Key:       "room_members_removed",
			ActorID:   inviterID,
			TargetIDs: append([]string(nil), removedIDs...),
		},
		CreatedAt: time.Now().UTC(),
		Mentions:  s.mentionsForUserIDs(removedIDs),
	})
	if err := s.saveLocked(); err != nil {
		return Room{}, err
	}

	presented := s.presentRoomLocked(*room, messagePresentationLocale(req.Locale))
	s.publishRoomEventLocked(EventTypeRoomMembersRemoved, presented)
	return presented, nil
}

func (s *Service) AddConversationMembers(req AddConversationMembersRequest) (Conversation, error) {
	return s.AddRoomMembers(req)
}

func (s *Service) AddAgentToRoom(req AddAgentToConversationRequest) (Room, error) {
	roomID := strings.TrimSpace(req.RoomID)
	if roomID == "" {
		return Room{}, ErrRoomIDRequired
	}

	return s.AddRoomMembers(AddRoomMembersRequest{
		RoomID:    roomID,
		InviterID: strings.TrimSpace(req.InviterID),
		UserIDs:   []string{strings.TrimSpace(req.AgentID)},
		Locale:    req.Locale,
	})
}

func (s *Service) AddAgentToConversation(req AddAgentToConversationRequest) (Conversation, error) {
	return s.AddAgentToRoom(req)
}

func (s *Service) Room(roomID string) (Room, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	room, ok := s.rooms[roomID]
	if !ok {
		return Room{}, false
	}
	return s.presentRoomLocked(*room, ""), true
}

// RoomHeader presents the same membership and configuration as Room, without
// loading the transcript or thread contexts into the result.
func (s *Service) RoomHeader(roomID string) (Room, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	room, ok := s.rooms[roomID]
	if !ok {
		return Room{}, false
	}
	return s.roomHeaderLocked(*room), true
}

func (s *Service) Conversation(conversationID string) (Conversation, bool) {
	return s.Room(conversationID)
}

func (s *Service) User(userID string) (User, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	userID = s.resolveUserIDLocked(userID)
	user, ok := s.users[userID]
	return s.presentUserLocked(user), ok
}

func (s *Service) extractMentions(content string) []Mention {
	// Quoted file references can contain literal @handles or mention tags.
	tagContent := fileReferenceLiteralPattern.ReplaceAllString(content, " ")
	tagMatches := mentionTagPattern.FindAllStringSubmatch(tagContent, -1)
	seen := make(map[string]struct{}, len(tagMatches))
	var mentions []Mention
	for _, match := range tagMatches {
		userID := s.resolveUserIDLocked(match[1])
		user, ok := s.users[userID]
		if !ok {
			continue
		}
		if _, exists := seen[userID]; exists {
			continue
		}
		seen[userID] = struct{}{}
		mentions = append(mentions, Mention{
			ID:   userID,
			Name: s.userMentionName(user),
		})
	}
	visitMentionHandles(content, func(name string) string { return s.byName[name] }, func(_, _ int, userID string) {
		if _, exists := seen[userID]; exists {
			return
		}
		seen[userID] = struct{}{}
		mentions = append(mentions, Mention{ID: userID, Name: s.userMentionName(s.users[userID])})
	})
	return mentions
}

func (s *Service) normalizeMembers(creatorID string, memberIDs []string) ([]string, error) {
	creatorID = s.resolveRoomUserIDLocked(creatorID)
	if s.agentStateLocked(creatorID) != "" {
		return nil, fmt.Errorf("agent is archived or deleted")
	}
	seen := map[string]struct{}{creatorID: {}}
	members := []string{creatorID}
	for _, userID := range memberIDs {
		userID = s.resolveRoomUserIDLocked(userID)
		if userID == "" {
			continue
		}
		if _, ok := s.users[userID]; !ok {
			return nil, fmt.Errorf("%w: %s", ErrUserNotFound, userID)
		}
		if s.agentStateLocked(userID) != "" {
			return nil, fmt.Errorf("agent is archived or deleted")
		}
		if _, ok := seen[userID]; ok {
			continue
		}
		seen[userID] = struct{}{}
		members = append(members, userID)
	}
	return members, nil
}

const (
	MessageKindMessage = "message"
	MessageKindEvent   = "event"
)

func messagePresentationLocale(locale string) string {
	if strings.TrimSpace(locale) == "" {
		return "en"
	}
	switch normalizeLocale(locale) {
	case "zh":
		return "zh"
	default:
		return "en"
	}
}

func (s *Service) localizeEventMessageLocked(locale string, message Message) string {
	if message.Event == nil {
		return strings.TrimSpace(message.Content)
	}
	key := strings.TrimSpace(message.Event.Key)
	if key == "" {
		return strings.TrimSpace(message.Content)
	}
	if localized := strings.TrimSpace(s.localizeSystemText(messagePresentationLocale(locale), key, message.Event.ActorID, message.Event.Title, message.Event.TargetIDs)); localized != "" {
		return localized
	}
	return strings.TrimSpace(message.Content)
}

func (s *Service) localizeSystemText(locale, key, actorID, title string, userIDs []string) string {
	actor := s.userDisplayName(actorID)
	targets := s.userDisplayNames(userIDs)
	switch normalizeLocale(locale) {
	case "en":
		switch key {
		case "room_created":
			return fmt.Sprintf("%s created the room", actor)
		case "room_members_added":
			return fmt.Sprintf("%s invited %s to join the room", actor, strings.Join(targets, ", "))
		case "room_members_removed":
			return fmt.Sprintf("%s removed %s from the room", actor, strings.Join(targets, ", "))
		case AgentArchivedEventKey:
			return fmt.Sprintf("%s was removed from the collaboration space because the agent was archived", strings.Join(targets, ", "))
		case AgentRestoredEventKey:
			return fmt.Sprintf("%s was restored and rejoined the collaboration space", strings.Join(targets, ", "))
		case AgentDeletedEventKey:
			return fmt.Sprintf("%s was removed from the collaboration space because the agent was deleted", strings.Join(targets, ", "))
		}
	default:
		switch key {
		case "room_created":
			return fmt.Sprintf("%s 创建了房间", actor)
		case "room_members_added":
			return fmt.Sprintf("%s 邀请 %s 加入了房间", actor, strings.Join(targets, "、"))
		case "room_members_removed":
			return fmt.Sprintf("%s 将 %s 移出了房间", actor, strings.Join(targets, "、"))
		case AgentArchivedEventKey:
			return fmt.Sprintf("%s 因智能体归档已被移出协作空间", strings.Join(targets, "、"))
		case AgentRestoredEventKey:
			return fmt.Sprintf("%s 已恢复并加入协作空间", strings.Join(targets, "、"))
		case AgentDeletedEventKey:
			return fmt.Sprintf("%s 因智能体删除已被移出协作空间", strings.Join(targets, "、"))
		}
	}
	return ""
}

func (s *Service) userDisplayName(userID string) string {
	if user, ok := s.userForLocalIDLocked(userID); ok {
		if strings.TrimSpace(user.Name) != "" {
			return user.Name
		}
	}
	return userID
}

func (s *Service) userMentionName(user User) string {
	if strings.TrimSpace(user.Name) != "" {
		return user.Name
	}
	return user.ID
}

func (s *Service) userDisplayNames(userIDs []string) []string {
	names := make([]string, 0, len(userIDs))
	for _, userID := range userIDs {
		names = append(names, s.userDisplayName(userID))
	}
	return names
}

func normalizeLocale(locale string) string {
	locale = strings.ToLower(strings.TrimSpace(locale))
	if strings.HasPrefix(locale, "en") {
		return "en"
	}
	return "zh"
}

func formatRoomSubtitle(count int) string {
	return ""
}

func formatConversationSubtitle(count int) string {
	return formatRoomSubtitle(count)
}

func sortUsersByDisplayName(users []User) {
	slices.SortFunc(users, func(a, b User) int {
		an := strings.ToLower(strings.TrimSpace(a.Name))
		bn := strings.ToLower(strings.TrimSpace(b.Name))
		if cmp := strings.Compare(an, bn); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.ID, b.ID)
	})
}

func (s *Service) presentRoomLocked(room Room, locale string) Room {
	return s.presentRoomWithOptionsLocked(room, locale, false)
}

func (s *Service) presentRoomWithOptionsLocked(room Room, locale string, includeReplies bool) Room {
	cloned := s.roomHeaderLocked(room)
	cloned.Messages = s.presentMessagesLocked(room, includeReplies, locale)
	cloned.Threads = cloneThreadStates(room.Threads)
	return cloned
}

func (s *Service) roomHeaderLocked(room Room) Room {
	room.Messages, room.Threads = nil, nil
	cloned := cloneRoom(room)
	if room.IsScion() {
		cloned.CoordinatorID = s.defaultScionCoordinatorLocked(room, ScionRoomCoordinator(room))
		cloned.CoordinatorDefaultInstructions = defaultScionCoordinatorInstructions(room.Locale)
		cloned.CollaborationGuide = scionCollaborationGuide(room)
	}
	cloned.Flow = apitypes.FlowView(room)
	if cloned.Flow != nil {
		for i := range cloned.Flow.Stages {
			if user, ok := s.userForLocalIDLocked(cloned.Flow.Stages[i].Owner); ok {
				cloned.Flow.Stages[i].OwnerName = strings.TrimSpace(user.Name)
			}
		}
	}
	if !room.IsDirect {
		cloned.Members = slices.DeleteFunc(cloned.Members, func(id string) bool { return s.agentStateLocked(id) != "" })
	}
	cloned.MemberNames = s.roomMemberNamesLocked(cloned.Members)
	if cloned.CustomTitle || !cloned.IsDirect || len(cloned.Members) != 2 {
		return cloned
	}

	currentUserID := s.resolveRoomUserIDLocked(s.currentUserID)
	if cloned.Members[0] != currentUserID && cloned.Members[1] != currentUserID {
		return cloned
	}
	otherID := cloned.Members[0]
	if otherID == currentUserID {
		otherID = cloned.Members[1]
	}
	if user, ok := s.userForLocalIDLocked(otherID); ok && strings.TrimSpace(user.Name) != "" {
		cloned.Title = user.Name
	}
	return cloned
}

func (s *Service) roomMemberNamesLocked(memberIDs []string) []string {
	if len(memberIDs) == 0 {
		return nil
	}
	names := make([]string, 0, len(memberIDs))
	for _, id := range memberIDs {
		name := ""
		if user, ok := s.userForLocalIDLocked(id); ok {
			name = strings.TrimSpace(user.Name)
		}
		if name == "" {
			name = strings.TrimSpace(id)
		}
		if name != "" {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return nil
	}
	return names
}

func cloneCloudAgent(ref *apitypes.CloudAgentReference) *apitypes.CloudAgentReference {
	if ref == nil {
		return nil
	}
	result := *ref
	return &result
}

func cloneRoom(room Room) Room {
	room.ScionWork = slices.Clone(room.ScionWork)
	room.ScionIssueLinks = maps.Clone(room.ScionIssueLinks)
	room.ScionRemoteMembers = slices.Clone(room.ScionRemoteMembers)
	room.ScionRemoteTasks = maps.Clone(room.ScionRemoteTasks)
	room.Flow = apitypes.CloneFlow(room.Flow)
	room.CloudAgent = cloneCloudAgent(room.CloudAgent)
	room.AutonomousState = cloneAutonomousState(room.AutonomousState)
	if room.CreationWorkspaceDir != nil {
		dir := *room.CreationWorkspaceDir
		room.CreationWorkspaceDir = &dir
	}
	room.Configuration = taskconfig.Clone(room.Configuration)
	cloned := room
	cloned.ContextUsage = cloneContextUsage(room.ContextUsage)
	cloned.Members = append([]string(nil), room.Members...)
	cloned.MemberNames = append([]string(nil), room.MemberNames...)
	cloned.Messages = cloneMessages(room.Messages)
	cloned.Threads = cloneThreadStates(room.Threads)
	return cloned
}

func cloneMessages(messages []Message) []Message {
	if len(messages) == 0 {
		return nil
	}
	cloned := make([]Message, 0, len(messages))
	for _, message := range messages {
		cloned = append(cloned, cloneMessage(message))
	}
	return cloned
}

func cloneMessage(message Message) Message {
	if message.RelayTranscript != nil {
		message.RelayTranscript = new(*message.RelayTranscript)
	}
	cloned := message
	cloned.Metadata = retiredclaws.MessageMetadata(message.Metadata)
	if selection := apitypes.ResourceSelectionFromMetadata(cloned.Metadata); selection != nil {
		cloned.Metadata = apitypes.WithResourceSelection(cloned.Metadata, selection)
	}
	cloned.Mentions = append([]Mention(nil), message.Mentions...)
	cloned.Attachments = cloneMessageAttachments(message.Attachments)
	cloned.Event = cloneEventPayload(message.Event)
	if message.RelatesTo != nil {
		rel := *message.RelatesTo
		cloned.RelatesTo = &rel
	}
	if message.Thread != nil {
		summary := cloneThreadSummary(*message.Thread)
		cloned.Thread = &summary
	}
	return cloned
}

func cloneMessageAttachments(attachments []MessageAttachment) []MessageAttachment {
	if len(attachments) == 0 {
		return nil
	}
	return append([]MessageAttachment(nil), attachments...)
}

func cloneEventPayload(event *EventPayload) *EventPayload {
	if event == nil {
		return nil
	}
	cloned := *event
	cloned.TargetIDs = append([]string(nil), event.TargetIDs...)
	return &cloned
}

func cloneThreadStates(states []ThreadState) []ThreadState {
	if len(states) == 0 {
		return nil
	}
	cloned := make([]ThreadState, 0, len(states))
	for _, state := range states {
		cloned = append(cloned, ThreadState{
			RootMessageID: strings.TrimSpace(state.RootMessageID),
			CreatedAt:     state.CreatedAt,
			Context:       cloneMessages(state.Context),
			Summary:       state.Summary,
		})
	}
	return cloned
}

func cloneThreadSummary(summary ThreadSummary) ThreadSummary {
	cloned := summary
	cloned.Participants = append([]Mention(nil), summary.Participants...)
	if summary.LatestReply != nil {
		latest := cloneMessage(*summary.LatestReply)
		latest.Thread = nil
		cloned.LatestReply = &latest
	}
	return cloned
}

func (s *Service) presentMessagesLocked(room Room, includeThreadReplies bool, locale string) []Message {
	threads := indexThreads(room, false)
	messages := make([]Message, 0, len(room.Messages))
	for i := range room.Messages {
		m := &room.Messages[i]
		if m.Pending {
			continue
		}
		if !includeThreadReplies && isThreadReply(*m) {
			continue
		}
		messages = append(messages, s.presentIndexedMessageLocked(room, *m, locale, threads))
	}
	return messages
}

func (s *Service) presentMessageBodyLocked(message Message, locale string) Message {
	cloned := cloneMessage(message)
	if cloned.Kind == MessageKindEvent && cloned.Event != nil {
		if isScionMentionEvent(cloned.Event) {
			cloned.Content = s.scionHandoffText(cloned)
		} else if localized := s.localizeEventMessageLocked(locale, cloned); localized != "" {
			cloned.Content = localized
		}
	}
	if isThreadReply(cloned) {
		cloned.Thread = nil
	}
	return cloned
}

func (s *Service) presentIndexedMessageLocked(room Room, message Message, locale string, index roomThreads) Message {
	cloned := s.presentMessageBodyLocked(message, locale)
	if t := index[message.ID]; t != nil && t.root != nil && !isThreadReply(message) {
		summary := t.summary(s, t.visibleReplies(room.UsesUnreadNotifications()), false)
		cloned.Thread = &summary
	}
	return cloned
}

func (s *Service) presentMessageLocked(room Room, message Message, locale string) Message {
	if !isThreadReply(message) {
		if i := threadIndexByRoot(room.Threads, message.ID); i >= 0 {
			index := roomThreads{message.ID: {root: &message, state: &room.Threads[i]}}
			index.collect(room.Messages, false)
			return s.presentIndexedMessageLocked(room, message, locale, index)
		}
	}
	return s.presentMessageBodyLocked(message, locale)
}

func (s *Service) normalizeMessageRelationLocked(room Room, relation *MessageRelation) (*MessageRelation, error) {
	if relation == nil {
		return nil, nil
	}
	relType := strings.TrimSpace(relation.RelType)
	eventID := strings.TrimSpace(relation.EventID)
	if relType == "" && eventID == "" {
		return nil, nil
	}
	if relType != RelationTypeThread {
		return nil, fmt.Errorf("unsupported relation type")
	}
	if eventID == "" {
		return nil, fmt.Errorf("relation event_id is required")
	}
	rootIndex := messageIndexByID(room.Messages, eventID)
	if rootIndex < 0 {
		return nil, fmt.Errorf("thread root message not found")
	}
	if isThreadReply(room.Messages[rootIndex]) {
		return nil, fmt.Errorf("cannot reply to a thread reply")
	}
	return &MessageRelation{RelType: RelationTypeThread, EventID: eventID}, nil
}

func (s *Service) ensureThreadStateLocked(room *Room, rootMessageID string) {
	if room == nil {
		return
	}
	rootIndex := messageIndexByID(room.Messages, rootMessageID)
	if rootIndex < 0 || isThreadReply(room.Messages[rootIndex]) {
		return
	}
	if threadIndexByRoot(room.Threads, rootMessageID) >= 0 {
		return
	}
	room.Threads = append(room.Threads, s.newThreadStateLocked(*room, rootIndex))
}

func (s *Service) rebuildThreadStatesLocked(room *Room) {
	if room == nil || len(room.Threads) == 0 {
		return
	}
	// Progress updates can replace or move a message. Locate all roots once
	// and rebuild each bounded context window without copying the transcript.
	roots := make(map[string]int, len(room.Threads))
	for _, state := range room.Threads {
		roots[strings.TrimSpace(state.RootMessageID)] = -1
	}
	for i := range room.Messages {
		id := room.Messages[i].ID
		if id != "" && roots[id] == -1 {
			roots[id] = i
		}
	}
	rebuilt := make([]ThreadState, 0, len(room.Threads))
	for _, state := range room.Threads {
		rootIndex := roots[strings.TrimSpace(state.RootMessageID)]
		if rootIndex < 0 || isThreadReply(room.Messages[rootIndex]) {
			continue
		}
		next := s.newThreadStateLocked(*room, rootIndex)
		if !state.CreatedAt.IsZero() {
			next.CreatedAt = state.CreatedAt
		}
		rebuilt = append(rebuilt, next)
	}
	room.Threads = rebuilt
}

func (s *Service) newThreadStateLocked(room Room, rootIndex int) ThreadState {
	context, before, after := threadContextWindow(room.Messages, rootIndex)
	root := room.Messages[rootIndex]
	return ThreadState{
		RootMessageID: root.ID,
		CreatedAt:     time.Now().UTC(),
		Context:       context,
		Summary: ThreadContextSummary{
			RootExcerpt:  excerpt(root.Content, 160),
			MessageCount: len(context),
			BeforeCount:  before,
			AfterCount:   after,
		},
	}
}

func messageIndexByID(messages []Message, id string) int {
	id = strings.TrimSpace(id)
	if id == "" {
		return -1
	}
	for idx, message := range messages {
		if message.ID == id {
			return idx
		}
	}
	return -1
}

func threadIndexByRoot(states []ThreadState, rootMessageID string) int {
	rootMessageID = strings.TrimSpace(rootMessageID)
	for idx, state := range states {
		if strings.TrimSpace(state.RootMessageID) == rootMessageID {
			return idx
		}
	}
	return -1
}

func threadStateByRoot(states []ThreadState, rootMessageID string) (ThreadState, bool) {
	if idx := threadIndexByRoot(states, rootMessageID); idx >= 0 {
		return states[idx], true
	}
	return ThreadState{}, false
}

func isThreadReply(message Message) bool {
	return threadRootID(message) != ""
}

func threadRootID(message Message) string {
	if message.RelatesTo == nil || strings.TrimSpace(message.RelatesTo.RelType) != RelationTypeThread {
		return ""
	}
	return strings.TrimSpace(message.RelatesTo.EventID)
}

func threadContextWindow(messages []Message, rootIndex int) ([]Message, int, int) {
	if rootIndex < 0 || rootIndex >= len(messages) {
		return nil, 0, 0
	}
	if messages[rootIndex].Pending || isThreadReply(messages[rootIndex]) {
		return nil, 0, 0
	}
	const beforeLimit, afterLimit = 5, 2
	window := make([]Message, 0, beforeLimit+1+afterLimit)
	for i := rootIndex - 1; i >= 0 && len(window) < beforeLimit; i-- {
		if !messages[i].Pending && !isThreadReply(messages[i]) {
			window = append(window, cloneMessage(messages[i]))
		}
	}
	slices.Reverse(window)
	before := len(window)
	window = append(window, cloneMessage(messages[rootIndex]))
	for i := rootIndex + 1; i < len(messages) && len(window) < before+1+afterLimit; i++ {
		if !messages[i].Pending && !isThreadReply(messages[i]) {
			window = append(window, cloneMessage(messages[i]))
		}
	}
	return trimThreadContextToPayloadCap(window, before, len(window)-before-1)
}

func trimThreadContextToPayloadCap(context []Message, before, after int) ([]Message, int, int) {
	for len(context) > 1 && threadContextPayloadSize(context) > maxThreadContextSnapshotBytes {
		switch {
		case before > after && before > 0:
			context = context[1:]
			before--
		case after > 0:
			context = context[:len(context)-1]
			after--
		case before > 0:
			context = context[1:]
			before--
		default:
			return context, before, after
		}
	}
	return context, before, after
}

func threadContextPayloadSize(context []Message) int {
	data, err := json.Marshal(context)
	if err != nil {
		return 0
	}
	return len(data)
}

func excerpt(content string, maxRunes int) string {
	content = previewText(content)
	if maxRunes <= 0 || len([]rune(content)) <= maxRunes {
		return content
	}
	runes := []rune(content)
	return string(runes[:maxRunes])
}

func previewText(content string) string {
	return strings.Join(strings.Fields(stripPreviewCodeFence(content)), " ")
}

func stripPreviewCodeFence(content string) string {
	text := strings.TrimSpace(content)
	if !strings.HasPrefix(text, "```") {
		return text
	}
	text = strings.TrimLeft(strings.TrimPrefix(text, "```"), " \t")
	if idx := strings.IndexAny(text, "\r\n"); idx >= 0 {
		next := idx + 1
		if text[idx] == '\r' && len(text) > next && text[next] == '\n' {
			next++
		}
		text = text[next:]
	} else {
		fields := strings.Fields(text)
		if len(fields) > 1 && isPreviewFenceLanguage(fields[0]) {
			text = strings.Join(fields[1:], " ")
		}
	}
	text = strings.TrimSpace(text)
	if strings.HasSuffix(text, "```") {
		text = strings.TrimSpace(strings.TrimSuffix(text, "```"))
	}
	return text
}

func isPreviewFenceLanguage(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "text", "txt", "plain",
		"json", "jsonc", "yaml", "yml", "toml",
		"go", "ts", "tsx", "js", "jsx",
		"bash", "sh", "zsh", "fish",
		"python", "py", "html", "css", "sql",
		"md", "markdown", "diff", "xml",
		"dockerfile", "makefile", "ini", "env", "csv":
		return true
	default:
		return false
	}
}

func (s *Service) newMessage(messageID, senderID, kind, content string) Message {
	if strings.TrimSpace(messageID) == "" {
		messageID = identity.NewID("msg-")
	}
	if strings.TrimSpace(kind) == "" {
		kind = MessageKindMessage
	}
	return Message{
		MemoryExcluded: true,
		ID:             messageID,
		SenderID:       senderID,
		Kind:           kind,
		Content:        content,
		CreatedAt:      time.Now().UTC(),
		Mentions:       s.extractMentions(content),
	}
}

func (s *Service) contentWithMentionPrefixLocked(content, mentionID string, ownLine bool) (string, error) {
	mentionID = s.resolveUserIDLocked(mentionID)
	if mentionID == "" {
		return content, nil
	}

	user, ok := s.users[mentionID]
	if !ok {
		return "", fmt.Errorf("mentioned user not found")
	}
	displayName := strings.TrimSpace(user.Name)
	if displayName == "" {
		displayName = mentionID
	}

	prefix := fmt.Sprintf("<at user_id=\"%s\">%s</at>", mentionID, displayName)
	// Tool callers may put a participant ID in the body and also supply
	// mention_id. Compare resolved identities before adding another prefix.
	for _, taggedID := range MentionTagUserIDs(content) {
		if s.resolveUserIDLocked(taggedID) == mentionID {
			return content, nil
		}
	}
	if tagged := replaceMentionNameWithTag(content, Mention{ID: mentionID, Name: displayName}, s.byName); tagged != content {
		return tagged, nil
	}
	if content == prefix || strings.HasPrefix(content, prefix+" ") || strings.HasPrefix(content, prefix+"\n") {
		return content, nil
	}
	separator := " "
	if ownLine {
		separator = "\n\n"
	}
	cmd, isSlash, err := slashcommand.Parse(content)
	if err != nil {
		return "", err
	}
	if isSlash {
		if cmd.Body == prefix || strings.HasPrefix(cmd.Body, prefix+" ") || strings.HasPrefix(cmd.Body, prefix+"\n") {
			return slashcommand.Render(cmd)
		}
		cmd.Body = strings.TrimSpace(prefix + separator + cmd.Body)
		return slashcommand.Render(cmd)
	}
	return prefix + separator + strings.TrimSpace(content), nil
}

func (s *Service) mentionsForUserIDs(userIDs []string) []Mention {
	if len(userIDs) == 0 {
		return nil
	}
	mentions := make([]Mention, 0, len(userIDs))
	for _, userID := range userIDs {
		userID = s.resolveUserIDLocked(userID)
		user, ok := s.users[userID]
		if !ok {
			continue
		}
		mentions = append(mentions, Mention{
			ID:   userID,
			Name: s.userMentionName(user),
		})
	}
	if len(mentions) == 0 {
		return nil
	}
	return mentions
}

func appendMissingMentions(base, extra []Mention) []Mention {
	if len(extra) == 0 {
		return base
	}
	seen := make(map[string]struct{}, len(base)+len(extra))
	for _, mention := range base {
		if id := strings.TrimSpace(mention.ID); id != "" {
			seen[id] = struct{}{}
		}
	}
	out := append([]Mention(nil), base...)
	for _, mention := range extra {
		id := strings.TrimSpace(mention.ID)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, mention)
	}
	return out
}

func (s *Service) saveLocked(operations ...*diagnostics.Operation) error {
	clear(s.cursors)
	operation := diagnostics.OperationArg(operations)
	if s.statePath == "" {
		operation.Attribute("persistence", "memory_only")
		return nil
	}
	operation.Attribute("persistence", "disk")
	snapshot := operation.Measure("im.snapshot")
	state := s.bootstrapLocked()
	snapshot()
	if err := SaveBootstrap(s.statePath, state, operations...); err != nil {
		return err
	}
	s.diskStamp = s.snapshotDiskStampLocked()
	return nil
}

func (s *Service) saveRoomLocked(room Room) error {
	delete(s.cursors, room.ID)
	if s.statePath == "" {
		return nil
	}
	if err := ensureBootstrapDirs(s.statePath); err != nil {
		return err
	}
	if err := saveRoomMessagesForState(s.statePath, room); err != nil {
		return err
	}
	// Thread snapshots live beside the transcript. A clear rebuilds them in
	// memory; without this write the stale file would restore the cleared
	// context after a restart, and a dropped root would keep its last file.
	if err := saveRoomThreadsForState(s.statePath, room); err != nil {
		return err
	}
	if err := cleanupRoomThreadFiles(s.statePath, room); err != nil {
		return err
	}
	state := s.bootstrapLocked()
	if err := cleanupAssetFilesForState(s.statePath, state.Rooms); err != nil {
		return err
	}
	return s.commitRoomIndexLocked(room.ID)
}

// installNormalizedLocked takes ownership of a fresh, normalized bootstrap.
// LoadBootstrap already normalizes disk state, including legacy identities.
func (s *Service) installNormalizedLocked(state Bootstrap) {
	clear(s.cursors)
	users := state.Users
	rooms := state.Rooms

	s.currentUserID = state.CurrentUserID
	s.users = make(map[string]User, len(users))
	s.byName = make(map[string]string, len(users))
	s.rooms = make(map[string]*Room, len(rooms))

	for _, user := range users {
		s.users[user.ID] = user
		if name := strings.TrimSpace(user.Name); name != "" && user.AgentState != "deleted" {
			s.byName[strings.ToLower(name)] = user.ID
		}
	}
	for i := range rooms {
		room := rooms[i]

		s.rooms[room.ID] = &room
	}
	s.rebuildSessionRoomIndexLocked()
}

func (s *Service) rebuildSessionRoomIndexLocked() {
	s.sessionRooms = make(map[string]string)
	s.sessionConflicts = make(map[string]struct{})
	for roomID, room := range s.rooms {
		sessionID := strings.TrimSpace(room.SessionID)
		if sessionID == "" {
			continue
		}
		if existingRoomID, ok := s.sessionRooms[sessionID]; ok && existingRoomID != roomID {
			delete(s.sessionRooms, sessionID)
			s.sessionConflicts[sessionID] = struct{}{}
			continue
		}
		if _, conflicted := s.sessionConflicts[sessionID]; !conflicted {
			s.sessionRooms[sessionID] = roomID
		}
	}
}

// bootstrapLocked is a borrowed view for synchronous persistence and asset
// reference checks under the IM lock. SaveBootstrap normalizes its own copy.
func (s *Service) bootstrapLocked() Bootstrap {
	users := make([]User, 0, len(s.users))
	for _, user := range s.users {
		users = append(users, user)
	}
	sortUsersByDisplayName(users)

	rooms := make([]Room, 0, len(s.rooms))
	for _, room := range s.rooms {
		rooms = append(rooms, *room)
	}
	slices.SortFunc(rooms, func(a, b Room) int {
		return latestRoomMessageAt(b).Compare(latestRoomMessageAt(a))
	})

	return Bootstrap{
		CurrentUserID: s.currentUserID,
		Users:         users,
		Rooms:         rooms,
	}
}

func (s *Service) ensureAdminAgentRoomLocked(agentID, agentName string) (*Room, bool) {
	agentUserID := s.resolveRoomUserIDLocked(agentID)
	for _, room := range s.rooms {
		if !room.IsDirect || room.TaskSession || len(room.Members) != 2 {
			continue
		}
		if containsUserIDInRoom(*room, adminUserID) && containsUserIDInRoom(*room, agentUserID) {
			presented := s.presentRoomLocked(*room, "")
			return &presented, false
		}
	}

	now := time.Now().UTC()
	room := Room{
		ID:          s.newRoomIDLocked(),
		Title:       agentName,
		Subtitle:    formatRoomSubtitle(2),
		Description: fmt.Sprintf("Bootstrap room for admin and %s.", agentName),
		IsDirect:    true,
		Members:     []string{adminUserID, agentUserID},
		Messages: []Message{
			{
				ID:        identity.NewID("msg-"),
				SenderID:  agentUserID,
				Content:   fmt.Sprintf("Bootstrap room created for admin and %s.", agentName),
				CreatedAt: now,
			},
		},
	}
	s.rooms[room.ID] = &room
	presented := s.presentRoomLocked(room, "")
	return &presented, true
}

func initials(name string) string {
	fields := strings.Fields(strings.TrimSpace(name))
	if len(fields) == 0 {
		return "WK"
	}
	var b strings.Builder
	for _, field := range fields {
		for _, r := range field {
			if r == '-' || r == '_' {
				continue
			}
			b.WriteRune(r)
			if b.Len() >= 2 {
				return strings.ToUpper(b.String())
			}
			break
		}
	}
	if b.Len() == 0 {
		return "WK"
	}
	return strings.ToUpper(b.String())
}

func accentHexForID(id string) string {
	palette := []string{
		"#2563eb",
		"#7c3aed",
		"#0891b2",
		"#059669",
		"#ea580c",
		"#db2777",
	}
	sum := 0
	for _, r := range id {
		sum += int(r)
	}
	return palette[sum%len(palette)]
}

func latestRoomMessageAt(room Room) time.Time {
	for i := len(room.Messages) - 1; i >= 0; i-- {
		if !room.Messages[i].Pending {
			return room.Messages[i].CreatedAt
		}
	}
	return time.Time{}
}

func (s *Service) saveMessageProjectionLocked(room Room, transient bool, operations ...*diagnostics.Operation) error {
	delete(s.cursors, room.ID)
	operation := diagnostics.OperationArg(operations)
	if transient {
		operation.Attribute("persistence", "transient")
		return nil
	}
	if s.statePath == "" {
		operation.Attribute("persistence", "memory_only")
		return nil
	}
	if !s.diskStamp.initialized || !s.diskStamp.stateFile.exists {
		return s.saveLocked(operations...)
	}
	operation.Attribute("persistence", "disk")
	defer operation.Measure("im.persist")()
	operation.Observe("im.rooms_saved", 0, 0, 1)
	// Progress in one room must not serialize and read every other room's history.
	// Leave global attachment collection to full saves: another room's transient
	// projection can omit attachments that its committed history still references.
	if err := saveRoomMessagesForState(s.statePath, room, operations...); err != nil {
		return err
	}
	if err := saveRoomThreadsForState(s.statePath, room, operations...); err != nil {
		return err
	}
	return s.commitRoomIndexLocked(room.ID, operations...)
}

// Persist only metadata and thread references. Recording stamps solely for
// files we wrote keeps unrelated external changes visible to Reload.
func (s *Service) commitRoomIndexLocked(changedSession string, operations ...*diagnostics.Operation) error {
	if s.statePath == "" {
		return nil
	}
	snapshot := diagnostics.OperationArg(operations).Measure("im.snapshot")
	state := persistedBootstrap{CurrentUserID: s.currentUserID, Users: make([]User, 0, len(s.users)), Rooms: make([]persistedRoom, 0, len(s.rooms))}
	for _, user := range s.users {
		state.Users = append(state.Users, user)
	}
	for _, room := range s.rooms {
		state.Rooms = append(state.Rooms, persistedRoomFromRoom(*room))
	}
	snapshot()
	if err := writePersistedBootstrap(s.statePath, state, operations...); err != nil {
		return err
	}
	if !s.diskStamp.initialized {
		return nil
	}
	s.diskStamp.stateFile = statFileStamp(s.statePath)
	if changedSession != "" {
		s.recordSessionStampLocked(changedSession)
	}
	return nil
}

func (s *Service) recordSessionStampLocked(id string) {
	if !s.diskStamp.initialized {
		return
	}
	delete(s.cursors, id)
	base := filepath.Dir(s.statePath)
	s.diskStamp.roomFiles[id] = statFileStamp(filepath.Join(base, sessionRelativePath(id)))
	s.diskStamp.sessionsDir = statFileStamp(filepath.Join(base, sessionsDirName))
	s.diskStamp.threadsDir = statFileStamp(filepath.Join(base, threadsDirName))
}

func sameRoomMembers(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	set := make(map[string]bool, len(a))
	for _, member := range a {
		set[member] = true
	}
	for _, member := range b {
		if !set[member] {
			return false
		}
	}
	return true
}
