package api

import (
	"context"
	"csgclaw/internal/agentengine"
	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/agentmemory"
	"csgclaw/internal/agentsession"
	"csgclaw/internal/agenttask"
	"csgclaw/internal/apitypes"
	"csgclaw/internal/apps"
	"csgclaw/internal/auth"
	"csgclaw/internal/browser"
	"csgclaw/internal/channel"
	csgclawchannel "csgclaw/internal/channel/csgclaw"
	"csgclaw/internal/channel/csgclaw/notification"
	"csgclaw/internal/channel/feishu"
	feishularkcli "csgclaw/internal/channel/feishu/larkcli"
	"csgclaw/internal/codexcli"
	"csgclaw/internal/computeruse"
	"csgclaw/internal/config"
	"csgclaw/internal/connectors"
	"csgclaw/internal/conversationresource"
	"csgclaw/internal/driveworkspace"
	"csgclaw/internal/dshcli"
	"csgclaw/internal/identity"
	"csgclaw/internal/im"
	"csgclaw/internal/liveevent"
	"csgclaw/internal/llm"
	"csgclaw/internal/localstore"
	"csgclaw/internal/mcp"
	"csgclaw/internal/modelprovider"
	"csgclaw/internal/participant"
	"csgclaw/internal/relay"
	"csgclaw/internal/roomtask"
	agentruntime "csgclaw/internal/runtime"
	"csgclaw/internal/runtimecatalog"
	"csgclaw/internal/sandbox"
	"csgclaw/internal/scheduledtask"
	"csgclaw/internal/taskconfig"
	"csgclaw/internal/taskcore"
	"csgclaw/internal/team"
	hub "csgclaw/internal/template"
	"csgclaw/internal/upgrade"
	"csgclaw/internal/utils"
	"csgclaw/internal/version"
	"csgclaw/internal/winfsp"
	"csgclaw/internal/worklease"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Handler struct {
	driveUsage                   driveworkspace.UsageCache
	modelProviderUsage           modelprovider.AccountUsageCache
	desktopOpenCSGCatalogOnce    sync.Once
	compactionMu                 sync.Mutex
	computerUseOnce              sync.Once
	computerUseSession           *computeruse.Session
	computerUseApprovals         computerUseApprovalStore
	browserMu                    sync.Mutex
	browser                      *browser.Service
	agentArchiveMu               sync.Mutex
	cloudTaskWG                  sync.WaitGroup
	relayCancel                  context.CancelFunc
	cloudTaskMu                  sync.Mutex
	cloudTasks                   map[string]bool
	relayContext                 context.Context
	relayManager                 *relay.Manager
	resourcesOnce                sync.Once
	resources                    *conversationresource.Service
	svc                          AgentRecords
	participant                  *participant.Service
	im                           *im.Service
	csgclaw                      *csgclawchannel.Service
	imBus                        *im.Bus
	eventStreamShutdown          <-chan struct{}
	workBus                      *worklease.Bus
	workControlBus               *worklease.ControlBus
	participantWork              worklease.ParticipantWorkReporter
	autonomousStopsMu            sync.Mutex
	autonomousStops              map[string]*pendingAutonomousStop
	imProvisioner                *im.Provisioner
	participantBridge            *im.ParticipantBridge
	feishu                       *feishu.Service
	llm                          *llm.Service
	hub                          *hub.Service
	mcp                          *mcp.Service
	roomTaskSvc                  *roomtask.Service
	roomTaskRecoveryMu           sync.Mutex
	pendingRoomTaskRecoveryRooms []string
	autonomousTasks              *roomtask.AutonomousService
	teamSvc                      *team.Service
	agentTaskSvc                 *agenttask.Service
	scheduledTaskSvc             *scheduledtask.Service
	connectors                   *connectors.Service
	apps                         *apps.Service
	appPlatformMu                sync.Mutex
	platformDiscovery            bool
	platformBatch                []apps.PlatformRegistration // built under appPlatformMu
	scionLoginMu                 sync.Mutex
	scionLogins                  map[string]scionLoginAttempt
	scionCredentialMu            sync.Mutex
	scionRegistry                scionRegistry
	scionRooms                   scionRooms
	gitLabConnectorMu            sync.Mutex
	appPlatformAgents            map[string]string
	agentRuntimes                *runtimecatalog.Service
	teamAdapters                 *team.AdapterRegistry
	teamTemplateCreateMu         sync.Mutex
	teamPlanJobsMu               sync.Mutex
	teamPlanJobs                 map[string]struct{}
	skillUpdatesMu               sync.Mutex
	skillUpdatesInflight         map[string]*skillUpdatesCall
	skillUpdatesCacheKey         string
	skillUpdatesCacheAt          time.Time
	skillUpdatesCachePayload     []byte
	configMu                     sync.Mutex
	configPath                   string
	advertiseBaseURL             string
	internalBaseURL              string
	runtimeDistribution          string
	workerGateway                string
	serverAccessToken            string
	desktopSessionToken          string
	serverNoAuth                 bool
	agentMemory                  *agentmemory.Store
	memoryMode                   string
	upgradeManager               *upgrade.Manager
	upgradeConfigPath            string
	upgradeApply                 func(upgrade.ApplyHelperOptions) error
	serverRestartApply           func(upgrade.RestartHelperOptions) error
	localRuntimeImages           func(context.Context, config.Config) ([]string, error)
	environmentRuntimeReset      func() error
	notificationDeliver          notification.Fanouter
	activityDecider              ActivityDecider
	userInputResponder           UserInputResponder
	agentEngine                  agentengine.Interface
	channelBindings              ChannelBindingReconciler
	channelQueue                 ChannelQueue
	pendingRestoreOnce           sync.Once
	channelSteers                ChannelSteerer
	sessionBindings              *agentsession.Store
	localDirectoryPicker         func(context.Context) (string, error)
	workspaceOpener              func(context.Context, string, string, bool) error
	feishuRegistrationStateDir   string
	runtimeExtensionSourcesSet   bool
	larkCLISigningOnce           sync.Once
	larkCLISigningSecret         string
	larkCLISigningErr            error

	participantActivityTurnsMu sync.Mutex
	participantActivityTurns   map[string]participantActivityTurn
	sessionTurnsMu             sync.Mutex
	sessionTurns               map[string]map[agentengine.TurnID]agentSessionTurn
	workspace                  AgentWorkspace

	// ChannelBindingReconciler keeps Channel Worker lifecycle with the Channel
	// layer instead of routing it backward through Agent Runtime lifecycle.
	agentModels  AgentModels
	agentRuntime AgentRuntimeSupport
}

type ChannelBindingReconciler interface {
	RefreshAgentChannel(context.Context, agent.Agent, string) error
}

// ChannelQueue is the channel-owned backlog for one participant. It is kept
// separate from Agent Runtime because the worker waits before a turn exists.
type ChannelQueue interface {
	SnapshotQueue(ctx context.Context, participantID, roomID, threadRootID string) ([]channel.QueueItem, error)
	ReserveQueueItem(ctx context.Context, participantID, roomID, threadRootID, messageID string) (channel.QueueItem, error)
	CommitQueueWithdraw(ctx context.Context, participantID, messageID, outcome string) error
	CancelQueueWithdraw(ctx context.Context, participantID, messageID string) error
	PromoteQueueItem(ctx context.Context, participantID, messageID string) error
}

// ChannelSteerer routes mid-turn guidance to the channel worker that owns the
// participant. The returned channel carries the runtime's acceptance result.
type ChannelSteerer interface {
	SteerParticipant(participantID string, event channel.Event) (<-chan error, error)
}

// participantWorkReader is the read side of the work registry a Handler is
// given: it publishes the turns a participant currently owns. Only the lease
// registry implements it, so callers assert it rather than widen
// worklease.ParticipantWorkReporter.
type participantWorkReader interface {
	ActiveWorkForParticipant(participantID string) []apitypes.ParticipantWorkUpdate
}

const (
	createOperationTimeout    = 10 * time.Minute
	agentRuntimeStatusTimeout = 2 * time.Second
)

var sseHeartbeatInterval = 15 * time.Second
var locateCodexCLI = func() (string, error) {
	return codexcli.BundledPath()
}

type imBootstrapResponse struct {
	CurrentUserID      string    `json:"current_user_id"`
	Users              []im.User `json:"users"`
	Rooms              []im.Room `json:"rooms"`
	InviteDraftUserIDs []string  `json:"invite_draft_user_ids,omitempty"`
}

type imEventResponse struct {
	TextSequence     uint64                          `json:"text_sequence,omitempty"`
	TextBase         uint64                          `json:"text_base,omitempty"`
	MessageOperation im.MessageOperation             `json:"message_operation,omitempty"`
	AttachmentID     string                          `json:"attachment_id,omitempty"`
	Type             string                          `json:"type"`
	RoomID           string                          `json:"room_id,omitempty"`
	TeamID           string                          `json:"team_id,omitempty"`
	Room             *im.Room                        `json:"room,omitempty"`
	User             *im.User                        `json:"user,omitempty"`
	Message          *im.Message                     `json:"message,omitempty"`
	Participant      *apitypes.Participant           `json:"participant,omitempty"`
	Team             *apitypes.Team                  `json:"team,omitempty"`
	Thread           *im.ThreadView                  `json:"thread,omitempty"`
	Sender           *im.User                        `json:"sender,omitempty"`
	Upgrade          *apitypes.UpgradeStatus         `json:"upgrade,omitempty"`
	Work             *apitypes.ParticipantWorkUpdate `json:"work,omitempty"`
}

type bootstrapConfigResponse struct {
	DefaultManagerTemplate   string                                        `json:"default_manager_template"`
	DefaultWorkerTemplate    string                                        `json:"default_worker_template"`
	SandboxProvider          string                                        `json:"sandbox_provider,omitempty"`
	RuntimeKind              string                                        `json:"runtime_kind"`
	ManagerRuntime           managerRuntimeResponse                        `json:"manager_runtime"`
	ShowUpgrade              bool                                          `json:"show_upgrade"`
	DirectoryPickerAvailable bool                                          `json:"directory_picker_available"`
	EffectiveManagerImage    string                                        `json:"effective_manager_image"`
	AdvertiseBaseURL         string                                        `json:"advertise_base_url,omitempty"`
	SupportedRuntimeKinds    []string                                      `json:"supported_runtime_kinds"`
	WorkerRuntimeChoices     []workerRuntimeChoiceResponse                 `json:"worker_runtime_choices,omitempty"`
	RuntimeDefaultImages     map[string]string                             `json:"runtime_default_images,omitempty"`
	RuntimeOptionSchemas     map[string][]agentruntime.RuntimeOptionSchema `json:"runtime_option_schemas,omitempty"`
	OutdatedDataNotice       *localstore.OutdatedDataNotice                `json:"outdated_data_notice,omitempty"`
}

type workerRuntimeChoiceResponse struct {
	Name           string `json:"name"`
	Label          string `json:"label"`
	SandboxEnabled bool   `json:"sandbox_enabled"`
	Installed      bool   `json:"installed"`
	Installable    bool   `json:"installable,omitempty"`
	Message        string `json:"message,omitempty"`
	MessageCode    string `json:"message_code,omitempty"`
	Version        string `json:"version,omitempty"`
	Generation     string `json:"generation,omitempty"`
	Compatible     *bool  `json:"compatible,omitempty"`
}

type managerRuntimeResponse struct {
	Name            string `json:"name"`
	Label           string `json:"label"`
	SandboxEnabled  bool   `json:"sandbox_enabled"`
	Installed       bool   `json:"installed"`
	Path            string `json:"path,omitempty"`
	OS              string `json:"os"`
	DocsURL         string `json:"docs_url"`
	InstallGuidance string `json:"install_guidance,omitempty"`
	Message         string `json:"message,omitempty"`
	MessageCode     string `json:"message_code,omitempty"`
}

type updateBootstrapConfigRequest struct {
	DefaultManagerTemplate *string `json:"default_manager_template,omitempty"`
	DefaultWorkerTemplate  *string `json:"default_worker_template,omitempty"`
}

type agentResponse struct {
	CreatedBy            string                             `json:"created_by,omitempty"`
	NamedBy              string                             `json:"named_by,omitempty"`
	ArchivedAt           *time.Time                         `json:"archived_at,omitempty"`
	ArchivedBy           string                             `json:"archived_by,omitempty"`
	ID                   string                             `json:"id"`
	Name                 string                             `json:"name"`
	DisplayName          string                             `json:"display_name,omitempty"`
	Description          string                             `json:"description,omitempty"`
	Instructions         string                             `json:"instructions,omitempty"`
	Runtime              apitypes.AgentRuntime              `json:"runtime,omitempty"`
	RuntimeID            string                             `json:"-"`
	RuntimeKind          string                             `json:"-"`
	RuntimeName          string                             `json:"runtime_name,omitempty"`
	SandboxEnabled       bool                               `json:"sandbox_enabled,omitempty"`
	Image                string                             `json:"image,omitempty"`
	Avatar               string                             `json:"-"`
	BoxID                string                             `json:"-"`
	Role                 string                             `json:"role"`
	Status               string                             `json:"-"`
	CreatedAt            time.Time                          `json:"created_at"`
	UpdatedAt            time.Time                          `json:"updated_at,omitempty"`
	Profile              string                             `json:"-"`
	ProfileConfig        apitypes.AgentProfile              `json:"model_config,omitempty"`
	RuntimeOptions       map[string]any                     `json:"-"`
	MCPServers           map[string]any                     `json:"mcpServers,omitempty"`
	RuntimeOptionSchemas []agentruntime.RuntimeOptionSchema `json:"-"`
	MemorySupported      bool                               `json:"memory_supported,omitempty"`
	AgentProfile         agent.AgentProfileView             `json:"-"`
	ProfileComplete      bool                               `json:"-"`
	DetectionResults     []agent.ProfileDetectionResult     `json:"-"`
	UserID               string                             `json:"user_id,omitempty"`
	UserName             string                             `json:"user_name,omitempty"`
	ParticipantIDs       []string                           `json:"participant_ids,omitempty"`
	ParticipantNames     []string                           `json:"participant_names,omitempty"`
	Participants         []apitypes.Participant             `json:"participants,omitempty"`
	SkippedResources     []mcp.SkippedTemplateResource      `json:"skipped_resources,omitempty"`
}

func (r *agentResponse) UnmarshalJSON(data []byte) error {
	var apiAgent apitypes.Agent
	if err := json.Unmarshal(data, &apiAgent); err != nil {
		return err
	}
	*r = agentResponse{
		CreatedBy: apiAgent.CreatedBy, NamedBy: apiAgent.NamedBy,
		ArchivedAt:       apiAgent.ArchivedAt,
		ArchivedBy:       apiAgent.ArchivedBy,
		ID:               apiAgent.ID,
		Name:             apiAgent.Name,
		DisplayName:      apiAgent.DisplayName,
		Description:      apiAgent.Description,
		Instructions:     apiAgent.Instructions,
		MemorySupported:  apiAgent.MemorySupported,
		Runtime:          apiAgent.Runtime,
		RuntimeKind:      apiAgent.RuntimeKind,
		RuntimeName:      apiAgent.RuntimeName,
		SandboxEnabled:   apiAgent.SandboxEnabled,
		Image:            apiAgent.Image,
		BoxID:            apiAgent.BoxID,
		Role:             apiAgent.Role,
		Status:           apiAgent.Status,
		CreatedAt:        apiAgent.CreatedAt,
		UpdatedAt:        apiAgent.UpdatedAt,
		Profile:          apiAgent.Profile,
		ProfileConfig:    apiAgent.ProfileConfig,
		RuntimeOptions:   apiAgent.Runtime.Options,
		MCPServers:       sanitizeMCPServersResponse(apiAgent.MCPServers),
		AgentProfile:     agentProfileViewFromAPI(apiAgent.ProfileConfig),
		UserID:           apiAgent.UserID,
		UserName:         apiAgent.UserName,
		ParticipantIDs:   apiAgent.ParticipantIDs,
		ParticipantNames: apiAgent.ParticipantNames,
		Participants:     apiAgent.Participants,
	}
	if len(apiAgent.Runtime.OptionSchemas) > 0 {
		data, err := json.Marshal(apiAgent.Runtime.OptionSchemas)
		if err != nil {
			return err
		}
		if err := json.Unmarshal(data, &r.RuntimeOptionSchemas); err != nil {
			return err
		}
	}
	var legacy struct {
		RuntimeID            string                             `json:"runtime_id"`
		RuntimeKind          string                             `json:"runtime_kind"`
		RuntimeName          string                             `json:"runtime_name"`
		SandboxEnabled       *bool                              `json:"sandbox_enabled"`
		Avatar               string                             `json:"avatar"`
		BoxID                string                             `json:"box_id"`
		Status               string                             `json:"status"`
		RuntimeOptions       map[string]any                     `json:"runtime_options"`
		RuntimeOptionSchemas []agentruntime.RuntimeOptionSchema `json:"runtime_option_schemas"`
		AgentProfile         agent.AgentProfileView             `json:"agent_profile"`
		ProfileComplete      bool                               `json:"profile_complete"`
		DetectionResults     []agent.ProfileDetectionResult     `json:"detection_results"`
	}
	if err := json.Unmarshal(data, &legacy); err != nil {
		return err
	}
	if strings.TrimSpace(legacy.RuntimeID) != "" {
		r.RuntimeID = legacy.RuntimeID
	}
	if strings.TrimSpace(legacy.RuntimeKind) != "" {
		r.RuntimeKind = legacy.RuntimeKind
	}
	if strings.TrimSpace(legacy.RuntimeName) != "" {
		r.RuntimeName = legacy.RuntimeName
	}
	if legacy.SandboxEnabled != nil {
		r.SandboxEnabled = *legacy.SandboxEnabled
	}
	if strings.TrimSpace(legacy.Avatar) != "" {
		r.Avatar = legacy.Avatar
	}
	if strings.TrimSpace(legacy.BoxID) != "" {
		r.BoxID = legacy.BoxID
	}
	if strings.TrimSpace(legacy.Status) != "" {
		r.Status = legacy.Status
	}
	if len(legacy.RuntimeOptions) > 0 {
		r.RuntimeOptions = legacy.RuntimeOptions
	}
	if len(legacy.RuntimeOptionSchemas) > 0 {
		r.RuntimeOptionSchemas = legacy.RuntimeOptionSchemas
	}
	if !agentProfileViewEmpty(legacy.AgentProfile) {
		r.AgentProfile = legacy.AgentProfile
	}
	r.ProfileComplete = legacy.ProfileComplete
	if len(legacy.DetectionResults) > 0 {
		r.DetectionResults = legacy.DetectionResults
	}
	return nil
}

func agentProfileViewFromAPI(profile apitypes.AgentProfile) agent.AgentProfileView {
	return agent.AgentProfileView{
		SpeechRecognition:    modelprovider.CloneSpeechRecognition(profile.SpeechRecognition),
		ModelProviderID:      profile.ModelProviderID,
		BaseURL:              profile.BaseURL,
		APIKeySet:            profile.APIKeySet,
		APIKeyPreview:        profile.APIKeyPreview,
		Headers:              profile.Headers,
		ModelID:              profile.ModelID,
		AutoProfile:          profile.AutoProfile,
		ReasoningEffort:      profile.ReasoningEffort,
		EnableFastMode:       profile.EnableFastMode,
		RequestOptions:       profile.RequestOptions,
		Env:                  profile.Env,
		EnvRestartRequired:   profile.EnvRestartRequired,
		ImageUpgradeRequired: profile.ImageUpgradeRequired,
		DetectionResults:     agentDetectionResultsFromAPI(profile.DetectionResults),
	}
}

func agentProfileViewEmpty(profile agent.AgentProfileView) bool {
	return profile.SpeechRecognition == nil &&
		strings.TrimSpace(profile.ModelProviderID) == "" &&
		strings.TrimSpace(profile.BaseURL) == "" &&
		!profile.APIKeySet &&
		strings.TrimSpace(profile.APIKeyPreview) == "" &&
		len(profile.Headers) == 0 &&
		strings.TrimSpace(profile.ModelID) == "" &&
		profile.AutoProfile == "" && strings.TrimSpace(profile.ReasoningEffort) == "" &&
		!profile.EnableFastMode &&
		len(profile.RequestOptions) == 0 &&
		len(profile.Env) == 0 &&
		!profile.EnvRestartRequired &&
		!profile.ImageUpgradeRequired &&
		len(profile.DetectionResults) == 0
}

func agentDetectionResultsFromAPI(items []apitypes.ProfileDetectionResult) []agent.ProfileDetectionResult {
	if len(items) == 0 {
		return nil
	}
	out := make([]agent.ProfileDetectionResult, 0, len(items))
	for _, item := range items {
		out = append(out, agent.ProfileDetectionResult{
			Provider: item.Provider,
			Status:   item.Status,
			ModelID:  item.ModelID,
			Error:    item.Error,
		})
	}
	return out
}

type directoryPickerResponse struct {
	Path string `json:"path"`
}

func (h *Handler) handleBootstrapConfig(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		cfg, path, err := h.loadBootstrapConfig()
		_ = path
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, h.bootstrapConfigView(r.Context(), cfg))
	case http.MethodPut:
		var req updateBootstrapConfigRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, fmt.Sprintf("decode request: %v", err), http.StatusBadRequest)
			return
		}
		h.configMu.Lock()
		defer h.configMu.Unlock()
		cfg, path, err := h.loadBootstrapConfig()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if req.DefaultManagerTemplate != nil {
			cfg.Bootstrap.DefaultManagerTemplate = *req.DefaultManagerTemplate
		}
		if req.DefaultWorkerTemplate != nil {
			cfg.Bootstrap.DefaultWorkerTemplate = *req.DefaultWorkerTemplate
		}
		if err := cfg.Bootstrap.Validate(); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err := cfg.Save(path); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if h.svc != nil {
			if req.DefaultManagerTemplate != nil || req.DefaultWorkerTemplate != nil {
				_, err := hub.ResolveBootstrapDefaults(r.Context(), cfg.Bootstrap, h.hub)
				if err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
			}
		}
		writeJSON(w, http.StatusOK, h.bootstrapConfigView(r.Context(), cfg))
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (h *Handler) listAgentImageCandidates(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	cfg, _, err := h.loadBootstrapConfig()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	lister := h.localRuntimeImages
	if lister == nil {
		lister = listLocalRuntimeImages
	}
	images, err := lister(r.Context(), cfg)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if images == nil {
		images = []string{}
	}
	writeJSON(w, http.StatusOK, images)
}

func (h *Handler) handleLocalDirectoryPicker(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if r.URL.Query().Get("local_client") == "1" && !localWorkspaceClient(r) {
		w.WriteHeader(http.StatusNotImplemented)
		return
	}
	picker := h.localDirectoryPicker
	if picker == nil {
		picker = selectLocalDirectory
	}
	path, err := picker(r.Context())
	if err != nil {
		switch {
		case errors.Is(err, errDirectorySelectionCanceled):
			w.WriteHeader(http.StatusNoContent)
		case errors.Is(err, errDirectoryPickerUnsupported):
			http.Error(w, err.Error(), http.StatusNotImplemented)
		default:
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
		return
	}
	writeJSON(w, http.StatusOK, directoryPickerResponse{Path: path})
}

// Host runtimes have no container images. Keep the old read endpoint harmless
// for clients that still request it during upgrade.
func listLocalRuntimeImages(context.Context, config.Config) ([]string, error) { return []string{}, nil }

func listLocalRuntimeImagesWithProvider(ctx context.Context, provider sandbox.Provider) ([]string, error) {
	if provider == nil {
		return []string{}, nil
	}
	homeDir, err := agent.SandboxRuntimeHome(agent.ManagerName)
	if err != nil {
		return nil, err
	}
	return provider.ListImages(ctx, homeDir)
}

func (h *Handler) loadBootstrapConfig() (config.Config, string, error) {
	path := strings.TrimSpace(h.configPath)
	if path == "" {
		defaultPath, err := config.DefaultPath()
		if err != nil {
			return config.Config{}, "", err
		}
		path = defaultPath
	}
	if _, err := os.Stat(path); err != nil {
		if !os.IsNotExist(err) {
			return config.Config{}, "", err
		}
		cfg := config.Config{
			Server: config.ServerConfig{
				ListenAddr:  config.DefaultListenAddr(),
				AccessToken: config.DefaultAccessToken,
				NoAuth:      false,
				ShowUpgrade: true,
			},
			Bootstrap: config.BootstrapConfig{},
			Sandbox: config.SandboxConfig{
				Provider: config.DefaultSandboxProvider,
			},
		}
		return cfg, path, nil
	}
	cfg, err := config.Load(path)
	if err != nil {
		return config.Config{}, "", err
	}
	return cfg, path, nil
}

func bootstrapConfigView(ctx context.Context, cfg config.Config, hubSvc *hub.Service, runtimeOptionSchemas map[string][]agentruntime.RuntimeOptionSchema) bootstrapConfigResponse {
	resp := bootstrapConfigResponse{
		DefaultManagerTemplate:   cfg.Bootstrap.ResolvedDefaultManagerTemplate(),
		DefaultWorkerTemplate:    cfg.Bootstrap.ResolvedDefaultWorkerTemplate(),
		ShowUpgrade:              cfg.Server.ShowUpgrade,
		DirectoryPickerAvailable: localDirectoryPickerAvailable(),
		AdvertiseBaseURL:         config.ResolveAdvertiseBaseURL(cfg.Server),
		ManagerRuntime:           managerRuntimeReadiness(),
		SupportedRuntimeKinds: []string{
			agentruntime.RuntimeConfigForKind(agent.RuntimeKindCodex).Kind(),
			agentruntime.RuntimeConfigForKind(agent.RuntimeKindDSH).Kind(),
		},
		RuntimeDefaultImages: map[string]string{},
		RuntimeOptionSchemas: runtimeOptionSchemas,
		WorkerRuntimeChoices: workerRuntimeChoices(ctx),
	}
	defaults, err := hub.ResolveBootstrapDefaults(ctx, cfg.Bootstrap, hubSvc)
	if err != nil {
		resp.RuntimeKind = bootstrapRuntimeKind("")
		return resp
	}
	resp.RuntimeKind = bootstrapRuntimeKind(defaults.ManagerRuntimeKind)
	resp.EffectiveManagerImage = defaults.ManagerImage
	if defaults.ManagerRuntimeKind != "" && defaults.ManagerImage != "" {
		resp.RuntimeDefaultImages[bootstrapRuntimeKind(defaults.ManagerRuntimeKind)] = defaults.ManagerImage
	}
	if defaults.WorkerRuntimeKind != "" && defaults.WorkerImage != "" {
		resp.RuntimeDefaultImages[bootstrapRuntimeKind(defaults.WorkerRuntimeKind)] = defaults.WorkerImage
	}
	return resp
}

func managerRuntimeReadiness() managerRuntimeResponse {
	resp := managerRuntimeResponse{
		Name:            agent.RuntimeNameCodex,
		Label:           "Codex CLI",
		SandboxEnabled:  false,
		Installed:       true,
		OS:              goruntime.GOOS,
		DocsURL:         "https://developers.openai.com/codex",
		InstallGuidance: codexInstallGuidance(goruntime.GOOS),
	}
	if path, err := locateCodexCLI(); err == nil {
		resp.Path = path
		return resp
	}
	resp.Installed = false
	resp.Message = "Bundled Codex CLI is unavailable"
	resp.MessageCode = "bundled_codex_unavailable"
	return resp
}

func codexInstallGuidance(_ string) string {
	return "Codex CLI is bundled with CSGClaw. Reinstall CSGClaw if the bundled executable is missing."
}

func workerRuntimeChoices(ctx context.Context) []workerRuntimeChoiceResponse {
	choices := []workerRuntimeChoiceResponse{
		{
			Name:           agent.RuntimeNameCodex,
			Label:          "Codex CLI",
			SandboxEnabled: false,
			Installed:      true,
		},
		{
			Name:           agent.RuntimeNameDSH,
			Label:          "DeepSeek Harness",
			SandboxEnabled: false,
			Installable:    true,
		},
	}
	if _, err := locateCodexCLI(); err != nil {
		choices[0].Installed = false
		choices[0].Message = "Bundled Codex CLI is unavailable"
		choices[0].MessageCode = "bundled_codex_unavailable"
	}
	if info, err := (dshcli.Provider{}).Resolve(ctx); err != nil {
		choices[1].Installed = false
		choices[1].Message = "DeepSeek Harness is not installed"
		choices[1].MessageCode = "dsh_not_installed"
	} else {
		choices[1].Installed = true
		choices[1].Version = info.Version
		choices[1].Generation = dshcli.Generation(info.Version)
		compatible := dshcli.IsSupported(info.Version)
		choices[1].Compatible = &compatible
	}

	return choices
}

func (h *Handler) defaultWorkerCreateSpec(agentID, name string) agent.CreateAgentSpec {
	return agent.CreateAgentSpec{
		ID: agentID, Name: name, Role: agent.RoleWorker,
		RuntimeName: agent.RuntimeNameCodex, RuntimeKind: agent.RuntimeKindCodex,
	}
}

func (h *Handler) storeRootDir() string {
	if h != nil && strings.TrimSpace(h.configPath) != "" {
		return filepath.Dir(strings.TrimSpace(h.configPath))
	}
	root, err := config.DefaultDir()
	if err != nil {
		return ""
	}
	return root
}

func (h *Handler) handleDismissOutdatedDataNotice(w http.ResponseWriter, r *http.Request) {
	root := h.storeRootDir()
	if root != "" {
		if err := localstore.DismissOutdatedDataNotice(root); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) bootstrapConfigView(ctx context.Context, cfg config.Config) bootstrapConfigResponse {
	var schemas map[string][]agentruntime.RuntimeOptionSchema
	if h != nil {
		schemas = h.runtimeOptionSchemasByKind([]string{
			agent.RuntimeKindCodex,
			agent.RuntimeKindDSH,
		})
	}
	resp := bootstrapConfigView(ctx, cfg, h.hub, schemas)
	if root := h.storeRootDir(); root != "" {
		if notice, err := localstore.ReadOutdatedDataNotice(root); err == nil && notice != nil {
			resp.OutdatedDataNotice = notice
		}
	}
	return resp
}

func bootstrapRuntimeKind(runtime string) string {
	if kind := agentruntime.RuntimeConfigForKind(runtime).Kind(); kind != "" {
		return kind
	}
	return agent.RuntimeKindCodex
}

type createMessageRequest struct {
	ResourceRefs    []apitypes.ResourceReference `json:"resource_refs,omitempty"`
	FileReferences  []FileReference              `json:"file_references,omitempty"`
	RoomID          string                       `json:"room_id"`
	ClientMessageID string                       `json:"client_message_id,omitempty"`
	SenderID        string                       `json:"sender_id"`
	Content         string                       `json:"content"`
	Locale          string                       `json:"locale,omitempty"`
	MentionID       string                       `json:"mention_id,omitempty"`
	Metadata        map[string]any               `json:"metadata,omitempty"`
	RelatesTo       *im.MessageRelation          `json:"relates_to,omitempty"`
	Attachments     []im.MessageAttachmentUpload `json:"attachments,omitempty"`
}

type addRoomMembersRequest struct {
	ScionRemoteMembers []apitypes.ScionRemoteMember `json:"scion_remote_members,omitempty"`
	RoomID             string                       `json:"room_id"`
	InviterID          string                       `json:"inviter_id"`
	UserIDs            []string                     `json:"user_ids"`
	Locale             string                       `json:"locale"`
}

type removeRoomMemberRequest struct {
	InviterID string `json:"inviter_id"`
	Locale    string `json:"locale"`
}

func NewHandler(svc AgentServices, engine agentengine.Interface, imSvc *im.Service, imBus *im.Bus, participantBridge *im.ParticipantBridge, feishu *feishu.Service, llmSvc *llm.Service) *Handler {
	return NewHandlerWithAccessToken(svc, engine, imSvc, imBus, participantBridge, feishu, llmSvc, "")
}

func NewHandlerWithAccessToken(svc AgentServices, engine agentengine.Interface, imSvc *im.Service, imBus *im.Bus, participantBridge *im.ParticipantBridge, feishu *feishu.Service, llmSvc *llm.Service, serverAccessToken string) *Handler {
	return NewHandlerWithAuth(svc, engine, imSvc, imBus, participantBridge, feishu, llmSvc, serverAccessToken, false)
}

func NewHandlerWithAuth(svc AgentServices, engine agentengine.Interface, imSvc *im.Service, imBus *im.Bus, participantBridge *im.ParticipantBridge, feishu *feishu.Service, llmSvc *llm.Service, serverAccessToken string, serverNoAuth bool) *Handler {
	h := &Handler{
		svc:               svc.Records,
		agentEngine:       engine,
		im:                imSvc,
		csgclaw:           csgclawchannel.NewService(imSvc),
		imBus:             imBus,
		imProvisioner:     im.NewProvisioner(imSvc, imBus),
		participantBridge: participantBridge,
		feishu:            feishu,
		llm:               llmSvc,
		serverAccessToken: serverAccessToken,
		serverNoAuth:      serverNoAuth,
		upgradeApply:      upgrade.StartApplyHelper, workspace: svc.Workspace, agentModels: svc.Models, agentRuntime: svc.Runtime,
	}
	if imSvc != nil {
		imSvc.SetScionIssueReplyWriter(h.postScionFinal)
		imSvc.SetScionReviewReplyWriter(h.postScionReviewFinal)
	}
	h.configureAgentLifecycle()
	return h
}

// SetEventStreamShutdown supplies the shutdown notification for passive event
// subscriptions. Configure it before serving requests.
func (h *Handler) SetEventStreamShutdown(done <-chan struct{}) {
	if h != nil {
		h.eventStreamShutdown = done
	}
}

func (h *Handler) SetNotificationDeliver(d notification.Fanouter) {
	if h != nil {
		h.notificationDeliver = d
	}
}

func (h *Handler) SetParticipantService(svc *participant.Service) {
	if h != nil {
		h.participant = svc
		h.configureRuntimeExtensionSources()
	}
}

func (h *Handler) SetParticipantWorkService(
	reporter worklease.ParticipantWorkReporter,
	bus *worklease.Bus,
	controlBus ...*worklease.ControlBus,
) {
	if h != nil {
		h.participantWork = reporter
		h.workBus = bus
		if len(controlBus) > 0 {
			h.workControlBus = controlBus[0]
		}
	}
}

func (h *Handler) SetActivityDecider(decider ActivityDecider) {
	if h != nil {
		h.activityDecider = decider
	}
}

func (h *Handler) SetUserInputResponder(responder UserInputResponder) {
	if h != nil {
		h.userInputResponder = responder
	}
}

func (h *Handler) SetAgentEngine(engine agentengine.Interface, bindings *agentsession.Store) {
	if h != nil {
		h.agentEngine = engine
		h.configureAgentLifecycle()
		h.sessionBindings = bindings
		h.runtimeExtensionSourcesSet = false
		h.configureRuntimeExtensionSources()
	}
}

func (h *Handler) SetChannelBindingReconciler(reconciler ChannelBindingReconciler) {
	if h != nil {
		h.channelBindings = reconciler
		if queue, ok := reconciler.(ChannelQueue); ok {
			h.channelQueue = queue
		} else {
			slog.Warn("channel binding reconciler does not expose queue controls", "type", fmt.Sprintf("%T", reconciler))
			h.channelQueue = nil
		}
	}
}

func (h *Handler) SetChannelSteerer(steerer ChannelSteerer) {
	if h != nil {
		h.channelSteers = steerer
	}
}

func (h *Handler) configureRuntimeExtensionSources() {
	if h == nil || h.runtimeExtensionSourcesSet || h.participant == nil || h.agentEngine == nil {
		return
	}
	registrar, ok := h.agentEngine.(interface {
		RegisterRuntimeExtensionSource(string, agentengine.RuntimeExtensionSource) error
	})
	if !ok {
		return
	}
	source, err := feishularkcli.NewSource(feishularkcli.Options{
		Participants: h.participant,
		BaseURL:      h.internalSourceBaseURL,
		AccessToken:  h.larkCLIRevisionAccessToken,
		HelperPath:   larkCLISourceHelperPath,
	})
	if err != nil {
		return
	}
	if err := registrar.RegisterRuntimeExtensionSource("feishu-participant", legacyConnectorSource{h: h, source: source}); err != nil {
		if !strings.Contains(err.Error(), "already registered") {
			return
		}
	}
	h.runtimeExtensionSourcesSet = true
}

func (h *Handler) localChannel() *csgclawchannel.Service {
	if h == nil {
		return nil
	}
	if h.csgclaw != nil {
		return h.csgclaw
	}
	return csgclawchannel.NewService(h.im)
}

func (h *Handler) requireLocalChannel(w http.ResponseWriter) (*csgclawchannel.Service, bool) {
	channel := h.localChannel()
	if channel == nil {
		http.Error(w, "im service is not configured", http.StatusServiceUnavailable)
		return nil, false
	}
	return channel, true
}

func (h *Handler) SetUpgradeManager(manager *upgrade.Manager) {
	h.upgradeManager = manager
}

func (h *Handler) SetHubService(svc *hub.Service) {
	h.hub = svc
}

func (h *Handler) SetMCPService(svc *mcp.Service) {
	if h != nil {
		h.mcp = svc
	}
}

func (h *Handler) SetTeamService(svc *team.Service) {
	if h != nil {
		h.teamSvc = svc
	}
}

func (h *Handler) SetAgentTaskService(svc *agenttask.Service) {
	if h != nil {
		h.agentTaskSvc = svc
	}
}

func (h *Handler) SetScheduledTaskService(svc *scheduledtask.Service) {
	if h != nil {
		h.scheduledTaskSvc = svc
		if svc != nil {
			svc.SetAgentCheck(h.availableScheduledAgent)
			h.reconcileArchivedSchedules(svc)
		}
	}
}

func (h *Handler) SetConnectorService(svc *connectors.Service) {
	if h != nil {
		h.connectors = svc
	}
}

func (h *Handler) SetAgentRuntimeService(svc *runtimecatalog.Service) {
	if h != nil {
		h.agentRuntimes = svc
	}
}

func (h *Handler) SetTeamAdapterRegistry(registry *team.AdapterRegistry) {
	if h != nil {
		h.teamAdapters = registry
	}
}

func (h *Handler) SetUpgradeConfigPath(configPath string) {
	h.upgradeConfigPath = strings.TrimSpace(configPath)
}

func (h *Handler) SetServerRestartApplyFunc(apply func(upgrade.RestartHelperOptions) error) {
	if apply == nil {
		h.serverRestartApply = upgrade.StartRestartHelper
		return
	}
	h.serverRestartApply = apply
}

func (h *Handler) SetUpgradeApplyFunc(apply func(upgrade.ApplyHelperOptions) error) {
	if apply == nil {
		h.upgradeApply = upgrade.StartApplyHelper
		return
	}
	h.upgradeApply = apply
}

func (h *Handler) SetConfigPath(path string) {
	if h != nil {
		h.configPath = strings.TrimSpace(path)
	}
}

func (h *Handler) SetAdvertiseBaseURL(baseURL string) {
	if h != nil {
		h.advertiseBaseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	}
}

func (h *Handler) SetInternalBaseURL(baseURL string) {
	if h != nil {
		h.internalBaseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	}
}

func (h *Handler) SetRuntimeDistribution(distribution string) {
	if h != nil {
		h.runtimeDistribution = strings.TrimSpace(distribution)
	}
}

func (h *Handler) SetDesktopSessionToken(token string) {
	if h != nil {
		h.desktopSessionToken = strings.TrimSpace(token)
	}
}

func (h *Handler) validateServerAccessToken(authHeader string) bool {
	if h.apps != nil && strings.HasPrefix(authHeader, "Bearer agent.") {
		return false
	}
	if h.serverNoAuth {
		return true
	}
	return h.validServerCredential(authHeader)
}

// validServerCredential verifies an explicit management credential even in NoAuth mode.
func (h *Handler) validServerCredential(authHeader string) bool {
	for _, configured := range []string{h.serverAccessToken, h.desktopSessionToken} {
		if token := strings.TrimSpace(configured); token != "" && authHeader == "Bearer "+token {
			return true
		}
	}
	return false
}

func (h *Handler) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("X-CSGClaw-Server-Time-Ms", strconv.FormatInt(time.Now().UnixMilli(), 10))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ok"))
}

func (h *Handler) handleVersion(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, http.StatusOK, apitypes.VersionResponse{
		Version: version.Current(),
	})
}

func (h *Handler) handleUpgradeStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if h.upgradeManager == nil {
		http.Error(w, "upgrade manager is not configured", http.StatusServiceUnavailable)
		return
	}
	if h.runtimeDistribution != "electron" {
		if outcome, err := upgrade.ConsumeApplyStatus(h.upgradeConfigPath); err != nil {
			http.Error(w, fmt.Sprintf("read upgrade helper status: %v", err), http.StatusInternalServerError)
			return
		} else {
			switch outcome.Status {
			case upgrade.ApplyStatusFailed:
				if outcome.Message != "" {
					h.upgradeManager.MarkUpgradeFailedWithDetails(errors.New(outcome.Message), outcome.ErrorKind, outcome.LogPath)
				}
			case upgrade.ApplyStatusManualRestartRequired:
				h.upgradeManager.MarkManualRestartRequired()
			}
		}
	}
	writeJSON(w, http.StatusOK, h.upgradeManager.Status())
}

func (h *Handler) handleUpgradeChannel(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if h.upgradeManager == nil {
		http.Error(w, "upgrade manager is not configured", http.StatusServiceUnavailable)
		return
	}
	var req apitypes.UpdateUpgradeChannelRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, fmt.Sprintf("decode request: %v", err), http.StatusBadRequest)
		return
	}
	channel, err := upgrade.NormalizeChannel(req.Channel)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	currentStatus := h.upgradeManager.Status()
	installedChannel := upgrade.InferChannelFromVersion(currentStatus.CurrentVersion)
	if channel != installedChannel && !currentStatus.AutoUpgradeSupported {
		if currentStatus.AutoUpgradeUnsupportedReason == "desktop_managed" {
			http.Error(w, "desktop updates are managed by Electron", http.StatusConflict)
			return
		}
		http.Error(w, "current installation is not an official csgclaw bundle; please upgrade manually", http.StatusConflict)
		return
	}
	status, err := h.upgradeManager.SetChannel(r.Context(), string(channel))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	if channel == installedChannel {
		writeJSON(w, http.StatusOK, status)
		return
	}
	if !status.UpdateAvailable {
		http.Error(w, "target channel does not provide a different installable version", http.StatusConflict)
		return
	}

	apply := h.upgradeApply
	if apply == nil {
		apply = upgrade.StartApplyHelper
	}
	status = h.upgradeManager.MarkUpgrading()
	if err := apply(upgrade.ApplyHelperOptions{
		ConfigPath:    h.upgradeConfigPath,
		Channel:       string(channel),
		SwitchChannel: true,
	}); err != nil {
		h.upgradeManager.MarkUpgradeFailed(err)
		http.Error(w, fmt.Sprintf("start channel switch helper: %v", err), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusAccepted, status)
}

func (h *Handler) handleUpgradeApply(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if h.upgradeManager == nil {
		http.Error(w, "upgrade manager is not configured", http.StatusServiceUnavailable)
		return
	}
	status := h.upgradeManager.Status()
	if !status.AutoUpgradeSupported {
		if status.AutoUpgradeUnsupportedReason == "desktop_managed" {
			http.Error(w, "desktop updates are managed by Electron", http.StatusConflict)
			return
		}
		http.Error(w, "current installation is not an official csgclaw bundle; please upgrade manually", http.StatusConflict)
		return
	}

	apply := h.upgradeApply
	if apply == nil {
		apply = upgrade.StartApplyHelper
	}
	h.upgradeManager.MarkUpgrading()
	if err := apply(upgrade.ApplyHelperOptions{ConfigPath: h.upgradeConfigPath, Channel: status.Channel}); err != nil {
		h.upgradeManager.MarkUpgradeFailed(err)
		http.Error(w, fmt.Sprintf("start upgrade helper: %v", err), http.StatusInternalServerError)
		return
	}

	writeJSON(w, http.StatusAccepted, apitypes.UpgradeActionResponse{
		Status:  "accepted",
		Message: "upgrade helper started",
	})
}

func (h *Handler) handleAgents(w http.ResponseWriter, r *http.Request) {
	if h.agentEngine == nil {
		http.Error(w, "agent service is not configured", http.StatusServiceUnavailable)
		return
	}
	agents := h.agentEngine.Agents()
	switch r.Method {
	case http.MethodGet:
		ctx, cancel := context.WithTimeout(r.Context(), agentRuntimeStatusTimeout)
		defer cancel()
		archived := r.URL.Query().Get("archived") == "true"
		items, err := agents.List(ctx, agentengine.AgentListOptions{Reload: true, ProbeRuntime: !archived, IncludeArchived: archived})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if archived {
			items = slices.DeleteFunc(items, func(item agentengine.Agent) bool { return item.ArchivedAt == nil })
		}
		if caller := appRequestAgentID(r); caller != "" {
			public := []map[string]any{}
			for _, item := range items {
				if h.platformVisibleAgent(caller, item.ID) {
					public = append(public, platformAgentSummary(serviceAgentFromEngine(item)))
				}
			}
			writeJSON(w, http.StatusOK, public)
			return
		}
		writeJSON(w, http.StatusOK, h.presentEngineAgentsForRequest(r, items))
	case http.MethodPost:
		h.handleCreateAgentWorker(w, r)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (h *Handler) handleAgentByID(w http.ResponseWriter, r *http.Request) {
	if h.agentEngine == nil {
		http.Error(w, "agent service is not configured", http.StatusServiceUnavailable)
		return
	}
	agents := h.agentEngine.Agents()

	id := pathValue(r, "id")
	if id == "" {
		http.NotFound(w, r)
		return
	}

	switch r.Method {
	case http.MethodGet:
		// A detail request is an explicit inspection point. Unlike the roster
		// path, it may make the bounded optional readiness probe needed to tell
		// whether a running gateway can accept work.
		ctx, cancel := context.WithTimeout(r.Context(), agentRuntimeStatusTimeout)
		defer cancel()
		item, err := agents.Get(ctx, id, agentengine.AgentGetOptions{Reload: true, ProbeRuntime: true})
		if err != nil {
			writeAgentGetError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, h.presentEngineAgentForRequest(r, item))
	case http.MethodPatch:
		var req agent.UpdateRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, fmt.Sprintf("decode request: %v", err), http.StatusBadRequest)
			return
		}
		current, err := agents.Get(r.Context(), id, agentengine.AgentGetOptions{})
		if err != nil {
			http.Error(w, "agent not found", http.StatusNotFound)
			return
		}
		if req.RuntimeSelectionRequested {
			name := req.RuntimeName
			if name == "" && req.RuntimeKind == "" {
				name = current.Spec.Runtime.Adapter
			}
			sandboxed := current.Spec.Runtime.Sandboxed
			if req.SandboxEnabled != nil {
				sandboxed = *req.SandboxEnabled
			}
			cfg, err := agentruntime.RuntimeConfigFromSelection(req.RuntimeKind, name, sandboxed)
			if err != nil {
				writeAPIError(w, err, http.StatusBadRequest)
				return
			}
			req.RuntimeName, req.SandboxEnabled = cfg.Name, &cfg.Sandboxed
		}
		update := engineUpdateRequest(req, current.ResourceVersion)
		if patch := req.ModelConfigPatch; patch != nil {
			if agentUpdateIncludes(update, "model") || req.Profile != nil {
				writeCodedAPIError(w, http.StatusBadRequest, "agent_model_patch_conflict", "model_config_patch cannot be combined with a full model configuration")
				return
			}
			model := current.Spec.Model
			if patch.ProviderID != nil {
				model.ProviderID = *patch.ProviderID
			}
			if patch.ModelID != nil {
				model.ModelID = *patch.ModelID
			}
			if patch.AutoProfile != nil {
				model.AutoProfile = *patch.AutoProfile
			} else if strings.TrimSpace(model.ModelID) != "auto" || agent.NormalizeModelProviderID(model.ProviderID) != agent.NormalizeModelProviderID(current.Spec.Model.ProviderID) {
				model.AutoProfile = ""
			}
			if len(patch.Env) > 0 {
				model.Env = maps.Clone(model.Env)
				if model.Env == nil {
					model.Env = make(map[string]string)
				}
				for key, value := range patch.Env {
					if value == nil {
						delete(model.Env, key)
					} else {
						model.Env[key] = *value
					}
				}
			}
			update.Spec.Model = model
			update.FieldMask = append(update.FieldMask, "model")
		}
		update.ActorID = h.agentMutationActor(r)
		billingModel := current.Spec.Model
		if agentUpdateIncludes(update, "model") {
			billingModel = update.Spec.Model
		}
		billingProfile := serviceProfileFromEngine(agentengine.ModelView{ModelSpec: billingModel})
		var updated agentengine.Agent
		if h.participant != nil && agentUpdateIncludes(update, "name") {
			updated, err = h.participant.UpdateNamedAgent(r.Context(), agents, current, update)
		} else {
			updated, err = agents.Update(r.Context(), id, update)
		}
		if errors.Is(err, identity.ErrNameExists) {
			writeCodedAPIError(w, http.StatusConflict, "agent_name_conflict", err.Error())
			return
		}
		if err != nil {
			status := http.StatusBadRequest
			var pathErr *os.PathError
			if agentUpdateIncludes(update, "name") && errors.As(err, &pathErr) {
				status = http.StatusInternalServerError
			}
			writeAgentOperationErrorWithBillingURL(
				w,
				err,
				status,
				llm.OpenCSGBillingURL(billingProfile),
			)
			return
		}
		h.publishUpdatedAgentUser(serviceAgentFromEngine(updated))
		writeJSON(w, http.StatusOK, h.presentEngineAgentForRequest(r, updated))
	case http.MethodDelete:
		h.agentArchiveMu.Lock()
		defer h.agentArchiveMu.Unlock()
		item, err := agents.Get(r.Context(), id, agentengine.AgentGetOptions{})
		if err != nil {
			writeAgentGetError(w, err)
			return
		}
		if err := validateAgentDelete(r, item); err != nil {
			writeAgentOperationError(w, err, http.StatusBadRequest)
			return
		}
		id = item.ID
		if err := h.guardScionAgentDeletion(r.Context(), id); err != nil {
			writeCodedAPIError(w, 409, "scion_unpublish_required", err.Error())
			return
		}
		if h.relayManager != nil {
			release, err := h.relayManager.GuardAgentDeletion(id)
			if err != nil {
				writeAgentSessionError(w, http.StatusConflict, "relay_unpublish_required", err.Error(), nil)
				return
			}
			defer release()
		}
		// Use the archive execution gate to stop active work before purging.
		// Direct deletion emits only the deletion notice.
		if item.ArchivedAt == nil {
			_, err = agents.SetArchived(r.Context(), id, true)
			if err != nil && h.agentLifecycleState(id) != "archived" {
				writeAgentOperationError(w, err, http.StatusBadRequest)
				return
			}
		}
		if pauseErr := h.pauseAgentWork(id, h.agentChatUserIDs(id)); err != nil || pauseErr != nil {
			writeAgentOperationError(w, errors.Join(err, pauseErr), http.StatusInternalServerError)
			return
		}
		// Resolve a verified legacy identity before deletion removes the agent
		// record. Participant-backed identities are retired by DeleteAgent.
		legacyUserID := h.legacyAgentChatUserID(id)
		if h.participant != nil {
			_, err = h.participant.DeleteAgent(r.Context(), id)
		} else {
			err = agents.Delete(r.Context(), id)
		}
		if err != nil {
			writeAgentOperationError(w, err, http.StatusBadRequest)
			return
		}
		if h.relayManager != nil {
			if err := h.relayManager.CompleteAgentDeletion(id); err != nil {
				writeAgentOperationError(w, err, http.StatusInternalServerError)
				return
			}
		}
		if legacyUserID != "" {
			if err := h.im.RetireAgentUser(legacyUserID, id); err != nil {
				writeAgentOperationError(w, err, http.StatusInternalServerError)
				return
			}
		}
		if h.teamSvc != nil {
			if err := h.teamSvc.RemoveAgent(id); err != nil {
				writeAgentOperationError(w, err, http.StatusInternalServerError)
				return
			}
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (h *Handler) publishUpdatedAgentUser(updated agent.Agent) {
	if h == nil || h.im == nil {
		return
	}
	profile := im.UpdateAgentUserRequest{Description: updated.Description, Role: updated.Role}
	ids, bound := h.boundAgentChatUserIDs(updated.ID)
	if !bound {
		ids = []string{updated.ID}
		profile.Name = updated.Name
	}
	// Explicit bindings own their IM names, including aliases.
	for _, id := range ids {
		profile.ID = id
		if user, ok, err := h.im.UpdateAgentUser(profile); err == nil && ok {
			h.publishUserEvent(im.EventTypeUserUpdated, user)
		}
	}
}

func (h *Handler) handleAgentProfileByID(w http.ResponseWriter, r *http.Request) {
	selector := strings.TrimSpace(pathValue(r, "id"))
	if selector == "" {
		http.NotFound(w, r)
		return
	}
	if h.agentEngine == nil {
		http.Error(w, "agent service is not configured", http.StatusServiceUnavailable)
		return
	}
	selected, err := h.agentEngine.Agents().Get(r.Context(), selector, agentengine.AgentGetOptions{Reload: r.Method == http.MethodGet})
	if err != nil {
		http.Error(w, "agent not found", http.StatusNotFound)
		return
	}
	h.handleAgentProfile(w, r, selected.ID)
}

func (h *Handler) handleAgentRecreateByID(w http.ResponseWriter, r *http.Request) {
	id := pathValue(r, "id")
	if id == "" {
		http.NotFound(w, r)
		return
	}
	h.handleAgentRecreate(w, r, id)
}

func (h *Handler) handleAgentUpgradeByID(w http.ResponseWriter, r *http.Request) {
	id := pathValue(r, "id")
	if id == "" {
		http.NotFound(w, r)
		return
	}
	h.handleAgentUpgrade(w, r, id)
}

func (h *Handler) handleAgentProfile(w http.ResponseWriter, r *http.Request, id string) {
	if h.agentEngine == nil {
		http.Error(w, "agent service is not configured", http.StatusServiceUnavailable)
		return
	}
	agents := h.agentEngine.Agents()
	switch r.Method {
	case http.MethodGet:
		selected, err := agents.Get(r.Context(), id, agentengine.AgentGetOptions{Reload: true})
		if err != nil {
			http.Error(w, "agent not found", http.StatusNotFound)
			return
		}
		writeJSON(w, http.StatusOK, profileResponseFromAgentView(serviceProfileViewFromEngine(selected.Status.Model)))
	case http.MethodPut:
		var req agent.AgentProfile
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, fmt.Sprintf("decode request: %v", err), http.StatusBadRequest)
			return
		}
		selected, err := agents.Get(r.Context(), id, agentengine.AgentGetOptions{})
		if err != nil {
			http.Error(w, "agent not found", http.StatusNotFound)
			return
		}
		model := engineModelFromProfile(req)
		billingProfile := serviceProfileFromEngine(agentengine.ModelView{ModelSpec: model})
		selected.Spec.Model = model
		updated, err := agents.Update(r.Context(), id, agentengine.AgentUpdateRequest{Spec: selected.Spec, FieldMask: []string{"model"}, ResourceVersion: selected.ResourceVersion})
		if err != nil {
			writeAgentOperationErrorWithBillingURL(
				w,
				err,
				http.StatusBadRequest,
				llm.OpenCSGBillingURL(billingProfile),
			)
			return
		}
		writeJSON(w, http.StatusOK, profileResponseFromAgentView(serviceProfileViewFromEngine(updated.Status.Model)))
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (h *Handler) handleAgentRecreate(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if h.agentEngine == nil {
		http.Error(w, "agent service is not configured", http.StatusServiceUnavailable)
		return
	}
	recreated, err := h.agentEngine.Agents().Recreate(r.Context(), id, agentengine.AgentRecreateOptions{})
	if err != nil {
		writeAgentOperationError(w, err, http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, h.presentEngineAgentForRequest(r, recreated))
}

func (h *Handler) handleAgentUpgrade(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if h.agentEngine == nil {
		http.Error(w, "agent service is not configured", http.StatusServiceUnavailable)
		return
	}
	recreated, err := h.agentEngine.Agents().Recreate(r.Context(), id, agentengine.AgentRecreateOptions{UpgradeImage: true})
	if err != nil {
		writeAgentOperationError(w, err, http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, h.presentEngineAgentForRequest(r, recreated))
}

func (h *Handler) handleAgentProfileModels(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if h.svc == nil {
		http.Error(w, "agent service is not configured", http.StatusServiceUnavailable)
		return
	}
	var req agent.ProfileModelRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, fmt.Sprintf("decode request: %v", err), http.StatusBadRequest)
		return
	}
	models, err := h.agentModels.ListModelsForRequest(r.Context(), req)
	if err != nil {
		writeAgentOperationError(w, err, http.StatusBadGateway)
		return
	}
	writeJSON(w, http.StatusOK, agent.ProfileModelsResponse{
		Provider: req.Provider,
		Models:   models,
	})
}

func (h *Handler) handleAgentProfileDefaults(w http.ResponseWriter, r *http.Request) {
	if h.svc == nil {
		http.Error(w, "agent service is not configured", http.StatusServiceUnavailable)
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, profileResponseFromAgentView(h.agentModels.CreationDefaultsView()))
	case http.MethodPatch:
		var request agent.CreationModelDefaultRequest
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&request); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]string{"code": "invalid_request_error", "message": err.Error()}})
			return
		}
		view, err := h.agentModels.SetCreationDefault(request)
		if err != nil {
			status, code := http.StatusInternalServerError, "internal_error"
			var validation *config.ModelValidationError
			if errors.As(err, &validation) {
				status, code = http.StatusBadRequest, "model_default_unavailable"
			}
			writeJSON(w, status, map[string]any{"error": map[string]string{"code": code, "message": err.Error()}})
			return
		}
		writeJSON(w, http.StatusOK, profileResponseFromAgentView(view))
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (h *Handler) handleAgentStart(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if h.agentEngine == nil {
		http.Error(w, "agent service is not configured", http.StatusServiceUnavailable)
		return
	}
	agents := h.agentEngine.Agents()
	current, err := agents.Get(r.Context(), id, agentengine.AgentGetOptions{Reload: true})
	if err != nil {
		writeAgentOperationError(w, err, http.StatusBadRequest)
		return
	}
	current.Spec.DesiredState = agentengine.AgentDesiredStateRunning
	started, err := agents.Update(r.Context(), id, agentengine.AgentUpdateRequest{Spec: current.Spec, FieldMask: []string{"desired_state"}, ResourceVersion: current.ResourceVersion})
	if err != nil {
		writeAgentOperationError(w, err, http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, h.presentEngineAgentForRequest(r, started))
}

func (h *Handler) handleAgentStartByID(w http.ResponseWriter, r *http.Request) {
	id := pathValue(r, "id")
	if id == "" {
		http.NotFound(w, r)
		return
	}
	h.handleAgentStart(w, r, id)
}

func (h *Handler) handleAgentStop(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if h.agentEngine == nil {
		http.Error(w, "agent service is not configured", http.StatusServiceUnavailable)
		return
	}
	agents := h.agentEngine.Agents()
	current, err := agents.Get(r.Context(), id, agentengine.AgentGetOptions{Reload: true})
	if err != nil {
		writeAgentOperationError(w, err, http.StatusBadRequest)
		return
	}
	current.Spec.DesiredState = agentengine.AgentDesiredStateStopped
	stopped, err := agents.Update(r.Context(), id, agentengine.AgentUpdateRequest{Spec: current.Spec, FieldMask: []string{"desired_state"}, ResourceVersion: current.ResourceVersion})
	if err != nil {
		writeAgentOperationError(w, err, http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, h.presentEngineAgentForRequest(r, stopped))
}

func (h *Handler) handleAgentStopByID(w http.ResponseWriter, r *http.Request) {
	id := pathValue(r, "id")
	if id == "" {
		http.NotFound(w, r)
		return
	}
	h.handleAgentStop(w, r, id)
}

func (h *Handler) handleAgentApplyBindings(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if h.svc == nil {
		http.Error(w, "agent service is not configured", http.StatusServiceUnavailable)
		return
	}
	channel, err := applyBindingsChannel(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := h.svc.Reload(); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	target, ok := h.svc.Agent(id)
	if !ok {
		http.Error(w, fmt.Sprintf("agent %q not found", id), http.StatusNotFound)
		return
	}
	refreshed, _, err := h.refreshAgentChannel(r.Context(), target, channel)
	if err != nil {
		status := http.StatusBadRequest
		if strings.Contains(err.Error(), "not found") {
			status = http.StatusNotFound
		}
		http.Error(w, err.Error(), status)
		return
	}
	writeJSON(w, http.StatusOK, h.presentAgentResponse(refreshed))
}

type applyAgentBindingsRequest struct {
	Channel string `json:"channel"`
}

func applyBindingsChannel(r *http.Request) (string, error) {
	if r == nil {
		return "", nil
	}
	channel := strings.TrimSpace(r.URL.Query().Get("channel"))
	if channel != "" {
		return channel, nil
	}
	if r.Body == nil {
		return feishu.ChannelID, nil
	}
	var req applyAgentBindingsRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		if errors.Is(err, io.EOF) {
			return feishu.ChannelID, nil
		}
		return "", fmt.Errorf("decode apply bindings request: %w", err)
	}
	channel = strings.TrimSpace(req.Channel)
	if channel == "" {
		// Legacy Feishu skills called this endpoint before channel was explicit.
		return feishu.ChannelID, nil
	}
	return channel, nil
}

func (h *Handler) handleAgentApplyBindingsByID(w http.ResponseWriter, r *http.Request) {
	id := pathValue(r, "id")
	if id == "" {
		http.NotFound(w, r)
		return
	}
	h.handleAgentApplyBindings(w, r, id)
}

func (h *Handler) handleAgentLogs(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err := h.svc.Reload(); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	lines := 20
	if raw := strings.TrimSpace(r.URL.Query().Get("lines")); raw != "" {
		if _, err := fmt.Sscanf(raw, "%d", &lines); err != nil || lines <= 0 {
			http.Error(w, "invalid lines value", http.StatusBadRequest)
			return
		}
	}
	follow := parseBoolQuery(r.URL.Query().Get("follow"))

	logWriter := io.Writer(w)
	if follow {
		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "streaming is not supported", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		logWriter = flushWriter{ResponseWriter: w, flusher: flusher}
	}

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	if err := h.workspace.StreamLogs(r.Context(), id, follow, lines, logWriter); err != nil {
		if !parseBoolQuery(r.URL.Query().Get("follow")) {
			status := http.StatusBadRequest
			if strings.Contains(err.Error(), "not found") {
				status = http.StatusNotFound
			}
			http.Error(w, err.Error(), status)
			return
		}
		if _, writeErr := io.WriteString(w, err.Error()+"\n"); writeErr != nil {
			return
		}
	}
}

func (h *Handler) handleAgentLogsByID(w http.ResponseWriter, r *http.Request) {
	id := pathValue(r, "id")
	if id == "" {
		http.NotFound(w, r)
		return
	}
	h.handleAgentLogs(w, r, id)
}

type flushWriter struct {
	http.ResponseWriter
	flusher http.Flusher
}

func (w flushWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	if n > 0 {
		w.flusher.Flush()
	}
	return n, err
}

func parseBoolQuery(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func (h *Handler) handleCreateAgentWorker(w http.ResponseWriter, r *http.Request) {
	var req apitypes.CreateAgentRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, fmt.Sprintf("decode request: %v", err), http.StatusBadRequest)
		return
	}
	hubSvc, err := h.hubServiceForRequest(r)
	if err != nil {
		http.Error(w, fmt.Sprintf("resolve hub service: %v", err), http.StatusInternalServerError)
		return
	}
	createReq := agentCreateRequestFromAPI(req)
	if h.im != nil && !createReq.Replace {
		if err := h.im.ValidateAgentUser(im.EnsureAgentUserRequest{ID: createReq.Spec.ID, Name: createReq.Spec.Name}); err != nil {
			writeAgentOperationError(w, err, http.StatusBadRequest)
			return
		}
	}
	if h.agentEngine == nil {
		http.Error(w, "agent service is not configured", http.StatusServiceUnavailable)
		return
	}
	skippedResources := []mcp.SkippedTemplateResource{}
	ctx := agentengine.WithLocalTemplateService(r.Context(), hubSvc)
	ctx = agentengine.WithTemplateMCPAvailability(ctx, h.mcp, &skippedResources)
	agents := h.agentEngine.Agents()
	var created agentengine.Agent
	if createReq.Replace {
		current, getErr := agents.Get(ctx, createReq.Spec.ID, agentengine.AgentGetOptions{})
		if getErr != nil {
			writeAgentOperationErrorWithBillingURL(w, getErr, http.StatusBadRequest, llm.OpenCSGBillingURL(createReq.Spec.AgentProfile))
			return
		}
		update := engineReplaceRequest(createReq, current)
		update.ActorID = h.agentMutationActor(r)
		if h.im != nil {
			name := current.Spec.Name
			if len(update.FieldMask) == 0 || agentUpdateIncludes(update, "name") {
				name = update.Spec.Name
			}
			if err := h.im.ValidateAgentReplacement(current.ID, h.agentChatUserIDs(current.ID), name); err != nil {
				writeAgentOperationError(w, err, http.StatusBadRequest)
				return
			}
		}
		created, err = agents.Recreate(ctx, current.ID, agentengine.AgentRecreateOptions{Update: &update})
	} else {
		request := engineCreateRequest(createReq)
		request.ActorID = h.agentMutationActor(r)
		created, err = agents.Create(ctx, request)
	}
	if err != nil {
		writeAgentOperationErrorWithBillingURL(w, err, http.StatusBadRequest, llm.OpenCSGBillingURL(createReq.Spec.AgentProfile))
		return
	}
	response := h.presentEngineAgentForRequest(r, created)
	response.SkippedResources = skippedResources
	writeJSON(w, http.StatusCreated, response)
}

func writeAgentOperationError(w http.ResponseWriter, err error, defaultStatus int) {
	writeAgentOperationErrorWithBillingURL(w, err, defaultStatus, "")
}

func writeAgentGetError(w http.ResponseWriter, err error) {
	if agentengine.ErrorCodeOf(err) == agentengine.ErrorAgentNotFound {
		http.Error(w, "agent not found", http.StatusNotFound)
		return
	}
	http.Error(w, err.Error(), http.StatusInternalServerError)
}

func writeAgentOperationErrorWithBillingURL(w http.ResponseWriter, err error, defaultStatus int, billingURL string) {
	if errors.Is(err, agent.ErrSkillsRecovery) {
		writeCodedAPIError(w, http.StatusConflict, "skills_recovery_required", agent.ErrSkillsRecovery.Error())
		return
	}
	for _, rule := range []struct {
		err    error
		status int
	}{
		{winfsp.ErrCanceled, http.StatusConflict},
		{winfsp.ErrRestart, http.StatusConflict},
		{winfsp.ErrUnavailable, http.StatusServiceUnavailable},
		{driveworkspace.ErrUnmount, http.StatusConflict},
		{driveworkspace.ErrLoginRequired, http.StatusUnauthorized},
		{driveworkspace.ErrServiceUnavailable, http.StatusForbidden},
		{driveworkspace.ErrEndpointUnavailable, http.StatusBadGateway},
		{driveworkspace.ErrAccountChanged, http.StatusForbidden},
		{driveworkspace.ErrDriveDenied, http.StatusForbidden},
	} {
		if errors.Is(err, rule.err) {
			writeCodedAPIError(w, rule.status, rule.err.Error(), rule.err.Error())
			return
		}
	}
	if errors.Is(err, driveworkspace.ErrMountParent) {
		writeCodedAPIError(w, http.StatusBadRequest, "drive_mount_parent_unavailable", err.Error())
		return
	}
	if errors.Is(err, driveworkspace.ErrMountUnavailable) {
		writeCodedAPIError(w, http.StatusServiceUnavailable, driveworkspace.ErrMountUnavailable.Error(), err.Error())
		return
	}
	if errors.Is(err, im.ErrAgentIdentityDeleted) {
		writeCodedAPIError(w, http.StatusConflict, "agent_identity_deleted", err.Error())
		return
	}
	if errors.Is(err, agent.ErrHomeCleanup) {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error": map[string]any{
				"code":    "agent_home_cleanup_failed",
				"message": "agent local files are still in use",
			},
		})
		return
	}
	if sandbox.IsUnavailable(err) {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"error": map[string]any{
				"code":    "docker_unavailable",
				"message": "Docker is not running or cannot be reached",
			},
		})
		return
	}
	if status, code, message, ok := modelprovider.UserFacingUpstreamError(err); ok {
		errorPayload := map[string]any{
			"code":    code,
			"message": message,
		}
		normalizedCode := strings.ToLower(strings.TrimSpace(code))
		if (normalizedCode == "insufficient_balance" || normalizedCode == "act-err-0") && strings.TrimSpace(billingURL) != "" {
			errorPayload["billing_url"] = strings.TrimSpace(billingURL)
		}
		writeJSON(w, status, map[string]any{
			"error": errorPayload,
		})
		return
	}
	status := defaultStatus
	if isAgentAPIResourceNotFoundError(err) {
		status = http.StatusNotFound
	}
	http.Error(w, err.Error(), status)
}

func isAgentAPIResourceNotFoundError(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(strings.TrimSpace(err.Error()))
	return (strings.HasPrefix(message, "agent \"") || strings.HasPrefix(message, "mcp server \"")) &&
		strings.HasSuffix(message, " not found")
}

func agentCreateRequestFromAPI(req apitypes.CreateAgentRequest) agent.CreateRequest {
	profileReq := req.ProfileConfig
	if profileReq == nil {
		profileReq = req.AgentProfile
	}
	prof := agentProfileFromAPI(profileReq)
	runtimeName := strings.TrimSpace(req.Runtime.Name)
	runtimeKind := strings.TrimSpace(req.Runtime.Kind)
	sandboxEnabled := req.Runtime.SandboxEnabled
	if runtimeKind == "" {
		runtimeKind = strings.TrimSpace(req.RuntimeKind)
	}
	if runtimeName == "" {
		runtimeName = req.RuntimeName
		sandboxEnabled = req.SandboxEnabled
	}
	runtimeOptions := utils.CloneAnyMapShallowNestedStringMaps(req.Runtime.Options)
	if len(runtimeOptions) == 0 {
		runtimeOptions = utils.CloneAnyMapShallowNestedStringMaps(req.RuntimeOptions)
	}
	mcpServers := utils.CloneAnyMapShallowNestedStringMaps(req.MCPServers)
	if req.MCPServers != nil && mcpServers == nil {
		mcpServers = map[string]any{}
	}
	return agent.CreateRequest{
		Spec: agent.CreateAgentSpec{
			ID:             req.ID,
			Name:           req.Name,
			Description:    req.Description,
			Instructions:   req.Instructions,
			Image:          req.Image,
			RuntimeKind:    runtimeKind,
			RuntimeName:    runtimeName,
			SandboxEnabled: sandboxEnabled,
			FromTemplate:   req.FromTemplate,
			Role:           req.Role,
			Status:         req.Status,
			CreatedAt:      req.CreatedAt,
			UpdatedAt:      req.CreatedAt,
			Profile:        req.Profile,
			RuntimeOptions: runtimeOptions,
			MCPServers:     mcpServers,
			MCPServersSet:  req.MCPServersSet,
			AgentProfile:   prof,
		},
		Replace:   req.Replace,
		FieldMask: req.FieldMask,
	}
}

func (h *Handler) handleHubTemplates(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		hubSvc, err := h.hubServiceForRequest(r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if hubSvc == nil {
			http.Error(w, "hub service is not configured", http.StatusServiceUnavailable)
			return
		}
		var items []hub.Template
		if r.URL.Query().Get("scope") == "local" {
			items, err = hubSvc.ListLocal(r.Context())
		} else if r.URL.Query().Get("scope") == "remote" {
			if r.URL.Query().Get("group") == "official-and-owned" {
				items, err = hubSvc.ListRemoteOfficialAndOwned(r.Context())
			} else {
				items, err = hubSvc.ListRemote(r.Context())
			}
		} else {
			items, err = hubSvc.List(r.Context())
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		items, err = h.filterHubTemplatesForConfiguredProvider(items)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, presentHubTemplates(items))
	case http.MethodPost:
		hubSvc, err := h.hubServiceForRequest(r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if hubSvc == nil || h.svc == nil {
			http.Error(w, "hub service is not configured", http.StatusServiceUnavailable)
			return
		}
		var req apitypes.CreateHubTemplateRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, fmt.Sprintf("decode request: %v", err), http.StatusBadRequest)
			return
		}
		if appRequestAgentID(r) != "" {
			isTeamTemplate := strings.TrimSpace(req.TeamID) != ""
			if id := strings.TrimSpace(req.TemplateID); id != "" {
				item, lookupErr := hubSvc.Get(r.Context(), id)
				isTeamTemplate = isTeamTemplate || (lookupErr == nil && item.TemplateType == hub.TemplateTypeTeam)
			}
			if isTeamTemplate {
				writeCodedAPIError(w, http.StatusForbidden, "agent_access_denied", "Team templates require a user request")
				return
			}
		}
		var authStatus auth.Status
		if strings.TrimSpace(req.Registry) == config.DefaultOfficialHubRegistryName {
			authStatus, err = appAuthStatus(r)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			if !authStatus.Authenticated {
				http.Error(w, "OpenCSG sign-in is required to publish templates", http.StatusUnauthorized)
				return
			}
		}
		var item hub.Template
		savedTemplateID := ""
		publishingTemplate := strings.TrimSpace(req.TemplateID) != ""
		if publishingTemplate {
			if req.ExpectedRevision != nil {
				item, err = hubSvc.PublishTemplate(r.Context(), req.TemplateID, req.Registry, req.IncludeMemory, *req.ExpectedRevision)
			} else {
				item, err = hubSvc.PublishTemplate(r.Context(), req.TemplateID, req.Registry, req.IncludeMemory)
			}
		} else if strings.TrimSpace(req.TeamID) != "" {
			var spec hub.PublishSpec
			var cleanup func()
			spec, cleanup, err = h.teamTemplatePublishSpec(req.TeamID, req.Name, req.DisplayName, req.Description)
			if cleanup != nil {
				defer cleanup()
			}
			if err == nil {
				spec.Registry = req.Registry
				spec.RequireExactName = req.RequireExactName
				spec.CommitMessage = req.CommitMessage
				spec.Author, err = templateVersionAuthor(r)
			}
			if err == nil {
				err = hub.ValidatePublishTemplateName(spec.Name)
			}
			if err == nil {
				if req.Registry == "local" || req.Registry == "" {
					item, err = hubSvc.SaveAgentTemplate(r.Context(), spec)
				} else if req.Registry == config.DefaultOfficialHubRegistryName {
					spec.Registry = config.DefaultHubPublishRegistry
					item, err = hubSvc.SaveAgentTemplate(r.Context(), spec)
					if err == nil {
						savedTemplateID = item.ID
						item, err = hubSvc.PublishTemplate(r.Context(), item.ID, req.Registry, false)
					}
				} else {
					item, err = hubSvc.Publish(r.Context(), spec)
				}
			}
		} else {
			var spec hub.PublishSpec
			spec, err = h.workspace.HubPublishSpec(req.AgentID, req.IncludeMemory)
			if err == nil {
				spec.Registry = req.Registry
				spec.SourceAgentID = req.AgentID
				spec.RequireExactName = req.RequireExactName
				spec.CommitMessage = req.CommitMessage
				spec.Author, err = templateVersionAuthor(r)
				if err != nil {
					http.Error(w, err.Error(), http.StatusInternalServerError)
					return
				}
				if req.Avatar != nil {
					spec.Avatar = strings.TrimSpace(*req.Avatar)
				}
				if strings.TrimSpace(req.Name) != "" {
					spec.ID = strings.TrimSpace(req.Name)
					spec.Name = strings.TrimSpace(req.Name)
				}
				if req.DisplayName != nil {
					spec.DisplayName = strings.TrimSpace(*req.DisplayName)
				}
				if req.Description != nil {
					spec.Description = strings.TrimSpace(*req.Description)
				}
				err = hub.ValidatePublishTemplateName(spec.Name)
				if err == nil {
					err = validateAgentTemplatePublishTarget(spec, req.Registry)
				}
			}
			if err == nil {
				if req.Registry == "local" || req.Registry == "" {
					item, err = hubSvc.SaveAgentTemplate(r.Context(), spec)
				} else if req.Registry == config.DefaultOfficialHubRegistryName {
					spec.Registry = config.DefaultHubPublishRegistry
					item, err = hubSvc.SaveAgentTemplate(r.Context(), spec)
					if err == nil {
						savedTemplateID = item.ID
						item, err = hubSvc.PublishTemplate(r.Context(), item.ID, req.Registry, req.IncludeMemory)
					}
				} else if req.ReplaceTemplateID != "" {
					item, err = hubSvc.ReplaceLocal(r.Context(), req.ReplaceTemplateID, spec)
				} else {
					item, err = hubSvc.Publish(r.Context(), spec)
				}
			}
		}
		if err != nil {
			var totalTooLarge *hub.PublishTotalTooLargeError
			if errors.As(err, &totalTooLarge) {
				writeHubTemplateErrorPayload(w, http.StatusRequestEntityTooLarge, map[string]any{
					"code":            "template_publish_total_too_large",
					"message":         totalTooLarge.Error(),
					"max_total_bytes": totalTooLarge.MaxBytes,
				}, savedTemplateID)
				return
			}
			var tooLarge *hub.PublishFileTooLargeError
			if errors.As(err, &tooLarge) {
				writeHubTemplateErrorPayload(w, http.StatusRequestEntityTooLarge, map[string]any{
					"code":           "template_publish_file_too_large",
					"message":        tooLarge.Error(),
					"file_path":      tooLarge.Path,
					"max_file_bytes": tooLarge.MaxBytes,
				}, savedTemplateID)
				return
			}
			status := http.StatusBadGateway
			code := hub.RemoteAPIErrorCode(err)
			if !publishingTemplate {
				status = http.StatusBadRequest
			}
			if errors.Is(err, hub.ErrTemplateVersionChanged) {
				status = http.StatusConflict
				code = "template_version_changed"
			}
			if code == "template_cloud_cleanup_pending" || code == "template_cloud_publish_timeout" {
				status = http.StatusGatewayTimeout
			}
			if code == "SYS-ERR-4" {
				status = http.StatusBadRequest
			}
			if errors.Is(err, hub.ErrTemplateAlreadyExists) {
				status = http.StatusConflict
				if code == "" {
					code = "template_already_exists"
				}
			}
			if errors.Is(err, hub.ErrTemplateSensitiveInfo) {
				status = http.StatusBadRequest
				if code == "" {
					code = "SENSITIVE-ERR-0"
				}
			}
			if strings.Contains(strings.ToLower(err.Error()), "not found") {
				status = http.StatusNotFound
				if code == "" {
					code = "template_not_found"
				}
			}
			if code == "" {
				code = "template_publish_failed"
			}
			writeHubTemplateError(w, status, code, err.Error(), savedTemplateID)
			return
		}
		writeJSON(w, http.StatusCreated, presentHubTemplate(item))
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func writeHubTemplateError(w http.ResponseWriter, status int, code, message, publishedTemplateID string) {
	writeHubTemplateErrorPayload(w, status, map[string]any{
		"code":    strings.TrimSpace(code),
		"message": strings.TrimSpace(message),
	}, publishedTemplateID)
}

func writeHubTemplateErrorPayload(w http.ResponseWriter, status int, payload map[string]any, publishedTemplateID string) {
	if publishedTemplateID = strings.TrimSpace(publishedTemplateID); publishedTemplateID != "" {
		payload["published_template_id"] = publishedTemplateID
	}
	writeJSON(w, status, map[string]any{"error": payload})
}

func validateAgentTemplatePublishTarget(spec hub.PublishSpec, registry string) error {
	runtimeName := agentruntime.NormalizeRuntimeName(spec.RuntimeKind)
	if strings.TrimSpace(registry) == config.DefaultOfficialHubRegistryName &&
		!hub.CanPublishCommunityTemplateRuntime(runtimeName) {
		return fmt.Errorf("only Codex and DSH agents can be published to the community")
	}
	return nil
}

func (h *Handler) teamTemplatePublishSpec(teamID string, name string, displayName *string, description *string) (hub.PublishSpec, func(), error) {
	if h.teamSvc == nil || h.workspace == nil {
		return hub.PublishSpec{}, nil, fmt.Errorf("team template service is not configured")
	}
	meta, ok := h.teamSvc.GetTeam(strings.TrimSpace(teamID))
	if !ok {
		return hub.PublishSpec{}, nil, fmt.Errorf("team %q not found", strings.TrimSpace(teamID))
	}
	if err := hub.ValidatePublishTemplateName(name); err != nil {
		return hub.PublishSpec{}, nil, err
	}
	root, err := os.MkdirTemp("", "csgclaw-team-template-*")
	if err != nil {
		return hub.PublishSpec{}, nil, err
	}
	cleanup := func() { _ = os.RemoveAll(root) }
	ids := make([]string, 0, len(meta.MemberAgentIDs)+1)
	ids = append(ids, meta.LeadAgentID)
	ids = append(ids, meta.MemberAgentIDs...)
	seen := make(map[string]struct{}, len(ids))
	teamTemplate := &hub.TeamTemplate{
		Title:              firstNonEmptyString(meta.Title, strings.TrimSpace(name)),
		Description:        meta.Description,
		CollaborationGuide: meta.CollaborationGuide,
		Members:            make([]hub.TeamTemplateMember, 0, len(ids)),
	}
	for index, agentID := range ids {
		agentID = agent.CanonicalID(strings.TrimSpace(agentID))
		if agentID == "" {
			continue
		}
		if _, exists := seen[agentID]; exists {
			continue
		}
		seen[agentID] = struct{}{}
		spec, err := h.workspace.HubPublishSpec(agentID, false)
		if err != nil {
			cleanup()
			return hub.PublishSpec{}, nil, err
		}
		memberID := fmt.Sprintf("member-%02d", index+1)
		memberPath := "agents/" + memberID
		spec.ID, spec.Name = memberID, memberID
		if err := hub.WriteAgentTemplateSnapshot(filepath.Join(root, filepath.FromSlash(memberPath)), spec); err != nil {
			cleanup()
			return hub.PublishSpec{}, nil, err
		}
		memberRole := "member"
		if index == 0 {
			memberRole = "lead"
			teamTemplate.LeadMemberID = memberID
		}
		teamTemplate.Members = append(teamTemplate.Members, hub.TeamTemplateMember{
			ID: memberID, Name: firstNonEmptyString(spec.DisplayName, memberID), Role: memberRole, Path: memberPath,
		})
	}
	if description != nil {
		teamTemplate.Description = strings.TrimSpace(*description)
	}
	templateDisplayName := strings.TrimSpace(meta.Title)
	if displayName != nil {
		templateDisplayName = strings.TrimSpace(*displayName)
	}
	return hub.PublishSpec{
		TemplateType:  hub.TemplateTypeTeam,
		Team:          teamTemplate,
		ID:            strings.TrimSpace(name),
		Name:          strings.TrimSpace(name),
		DisplayName:   firstNonEmptyString(templateDisplayName, strings.TrimSpace(name)),
		Description:   teamTemplate.Description,
		SourceAgentID: strings.TrimSpace(teamID),
		WorkspaceRef:  hub.WorkspaceRef{Kind: hub.WorkspaceKindDir, Path: root},
	}, cleanup, nil
}

func (h *Handler) filterHubTemplatesForConfiguredProvider(items []hub.Template) ([]hub.Template, error) {
	if strings.TrimSpace(h.configPath) == "" {
		return items, nil
	}
	cfg, _, err := h.loadBootstrapConfig()
	if err != nil {
		return nil, err
	}
	if !cfg.IsCSGHubDeployment() {
		return items, nil
	}

	filtered := make([]hub.Template, 0, len(items))
	for _, item := range items {
		if item.TemplateType == hub.TemplateTypeTeam {
			filtered = append(filtered, item)
			continue
		}
		runtimeName := agentruntime.NormalizeRuntimeName(item.RuntimeKind)
		if strings.EqualFold(strings.TrimSpace(item.Role), hub.TemplateRoleWorker) &&
			(runtimeName == agentruntime.NameCodex || runtimeName == agentruntime.NameDSH) {
			filtered = append(filtered, item)
		}
	}
	return filtered, nil
}

func (h *Handler) handleHubTemplateByID(w http.ResponseWriter, r *http.Request) {
	h.handleHubTemplateByResolvedID(w, r, hubTemplateIDPathValue(r))
}

func (h *Handler) handleHubTemplateByResolvedID(w http.ResponseWriter, r *http.Request, id string) {
	hubSvc, err := h.hubServiceForRequest(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if hubSvc == nil {
		http.Error(w, "hub service is not configured", http.StatusServiceUnavailable)
		return
	}
	if id == "" {
		http.NotFound(w, r)
		return
	}
	switch r.Method {
	case http.MethodGet:
		item, err := hubSvc.Get(r.Context(), id)
		if err != nil {
			status := http.StatusBadGateway
			var remoteErr *hub.RemoteAPIError
			switch {
			case errors.As(err, &remoteErr) && remoteErr.StatusCode == http.StatusForbidden:
				status = http.StatusForbidden
			case errors.Is(err, hub.ErrTemplateNotFound), strings.Contains(strings.ToLower(err.Error()), "not found"):
				status = http.StatusNotFound
			}
			http.Error(w, err.Error(), status)
			return
		}
		presented, err := h.presentHubTemplateDetail(r.Context(), hubSvc, item)
		if err != nil {
			if errors.Is(err, hub.ErrTemplateVersionChanged) {
				writeTeamError(w, err)
				return
			}
			if item.TemplateType == hub.TemplateTypeTeam {
				writeCodedAPIError(w, http.StatusBadGateway, "team_template_detail_failed", "Could not load team member profiles. Please retry.")
				return
			}
			status := http.StatusInternalServerError
			if errors.Is(err, os.ErrNotExist) {
				status = http.StatusNotFound
			}
			http.Error(w, err.Error(), status)
			return
		}
		writeJSON(w, http.StatusOK, presented)
	case http.MethodDelete:
		if err := hubSvc.Delete(r.Context(), id); err != nil {
			status := http.StatusBadRequest
			switch {
			case errors.Is(err, hub.ErrTemplateNotFound), strings.Contains(strings.ToLower(err.Error()), "not found"):
				status = http.StatusNotFound
			case errors.Is(err, hub.ErrRegistryNotDeletable), errors.Is(err, hub.ErrRegistryNotWritable):
				status = http.StatusForbidden
			}
			http.Error(w, err.Error(), status)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (h *Handler) handleHubTemplateWorkspaceFileByID(w http.ResponseWriter, r *http.Request) {
	h.handleHubTemplateWorkspaceFile(w, r, hubTemplateIDPathValue(r))
}

func presentHubTemplates(items []hub.Template) []apitypes.HubTemplate {
	out := make([]apitypes.HubTemplate, 0, len(items))
	for _, item := range items {
		out = append(out, presentHubTemplate(item))
	}
	return out
}

func presentHubTemplate(item hub.Template) apitypes.HubTemplate {
	templateType := strings.TrimSpace(item.TemplateType)
	if templateType == "" {
		templateType = hub.TemplateTypeAgent
	}
	presented := apitypes.HubTemplate{
		Recommended:    item.Recommended,
		LatestRevision: item.LatestRevision,
		VersionCount:   item.VersionCount,
		Publications:   item.Publications,
		ID:             item.ID,
		UID:            item.UID,
		SourceAgentID:  item.SourceAgentID,
		Revision:       item.Revision,
		Namespace:      item.Namespace,
		Name:           item.Name,
		DisplayName:    item.DisplayName,
		Avatar:         item.Avatar,
		Description:    item.Description,
		Role:           item.Role,
		RuntimeKind:    bootstrapRuntimeKind(item.RuntimeKind),
		TemplateType:   templateType,
		Team:           presentHubTeamTemplate(item.Team),
		Version:        item.Version,
		Image:          item.Image,
		ImageEnv:       append([]apitypes.ImageEnvContract(nil), item.ImageEnv...),
		RuntimeOptions: utils.CloneAnyMap(item.RuntimeOptions),
		UpdatedAt:      item.UpdatedAt,
		Source: apitypes.HubTemplateSource{
			Name: item.Source.Name,
			Kind: item.Source.Kind,
		},
		Workspace: apitypes.HubTemplateWorkspace{
			Kind: item.WorkspaceRef.Kind,
		},
	}
	if item.ModelConfig != nil {
		modelConfig := *item.ModelConfig
		presented.ModelConfig = &modelConfig
	}
	if item.Metadata != nil && item.Metadata.SensitiveCheck != nil {
		check := item.Metadata.SensitiveCheck
		failures := make([]apitypes.HubTemplateSensitiveCheckFailureDetail, 0, len(check.FailureDetails))
		for _, detail := range check.FailureDetails {
			failures = append(failures, apitypes.HubTemplateSensitiveCheckFailureDetail{
				Path: detail.Path, Status: detail.Status, Message: detail.Message,
			})
		}
		presented.Metadata = &apitypes.HubTemplateMetadata{SensitiveCheck: &apitypes.HubTemplateSensitiveCheck{
			Status: check.Status, FailureDetails: failures,
		}}
	}
	return presented
}

func presentHubTeamTemplate(item *hub.TeamTemplate) *apitypes.HubTeamTemplate {
	if item == nil {
		return nil
	}
	presented := &apitypes.HubTeamTemplate{
		Title:              item.Title,
		Description:        item.Description,
		CollaborationGuide: item.CollaborationGuide,
		LeadMemberID:       item.LeadMemberID,
		Members:            make([]apitypes.HubTeamTemplateMember, 0, len(item.Members)),
	}
	for _, member := range item.Members {
		presented.Members = append(presented.Members, apitypes.HubTeamTemplateMember{
			ID: member.ID, Name: member.Name, Role: member.Role, Path: member.Path,
		})
	}
	return presented
}

func agentProfileFromAPI(req *apitypes.CreateAgentProfile) agent.AgentProfile {
	if req == nil {
		return agent.AgentProfile{}
	}
	return agent.AgentProfile{
		ImageGeneration:   modelprovider.CloneImageGeneration(req.ImageGeneration),
		VideoGeneration:   modelprovider.CloneVideoGeneration(req.VideoGeneration),
		SpeechRecognition: modelprovider.CloneSpeechRecognition(req.SpeechRecognition),
		ModelProviderID:   req.ModelProviderID,
		BaseURL:           req.BaseURL,
		APIKey:            req.APIKey,
		Headers:           req.Headers,
		ModelID:           req.ModelID,
		AutoProfile:       req.AutoProfile,
		ReasoningEffort:   req.ReasoningEffort,
		EnableFastMode:    req.EnableFastMode,
		RequestOptions:    req.RequestOptions,
		Env:               req.Env,
	}
}

func (h *Handler) workerIMProvisioner() *im.Provisioner {
	if h == nil || h.im == nil {
		return nil
	}
	if h.imProvisioner == nil {
		h.imProvisioner = im.NewProvisioner(h.im, h.imBus)
	}
	return h.imProvisioner
}

func (h *Handler) handleIMBootstrap(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err := h.reloadIM(); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if r.URL.Query().Get("view") == "summary" {
		writeJSON(w, http.StatusOK, h.presentBootstrap(r, h.im.WorkspaceBootstrap()))
		return
	}
	writeJSON(w, http.StatusOK, h.presentBootstrap(r, h.im.Bootstrap()))
}

func (h *Handler) handleRooms(w http.ResponseWriter, r *http.Request) {
	channel, ok := h.requireLocalChannel(w)
	if !ok {
		return
	}
	switch r.Method {
	case http.MethodGet:
		if err := h.reloadIM(); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, relayViewerFor(r).rooms(channel.ListRooms()))
	case http.MethodPost:
		h.handleCreateRoom(w, r)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (h *Handler) handleUsers(w http.ResponseWriter, r *http.Request) {
	if h.im == nil {
		http.Error(w, "im service is not configured", http.StatusServiceUnavailable)
		return
	}
	switch r.Method {
	case http.MethodGet:
		if err := h.reloadIM(); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, h.presentUsers(h.im.ListUsers()))
	case http.MethodPost:
		h.handleCreateUser(w, r)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (h *Handler) handleMessages(w http.ResponseWriter, r *http.Request) {
	channel, ok := h.requireLocalChannel(w)
	if !ok {
		return
	}
	switch r.Method {
	case http.MethodGet:
		// Transcript polling reads the live room projection. Reloading here would
		// read every session and hold the global IM write lock on every poll.
		roomID, err := roomIDFromQuery(r)
		if err != nil {
			writeAPIError(w, err, http.StatusBadRequest)
			return
		}

		if r.URL.Query().Get("view") == "outline" {
			limit := 0
			if raw := r.URL.Query().Get("outline_limit"); raw != "" {
				n, parseErr := strconv.Atoi(raw)
				if parseErr != nil || n < 1 || n > 1000 {
					writeCodedAPIError(w, http.StatusBadRequest, "invalid_pagination", "Invalid outline limit.")
					return
				}
				limit = n
			}
			outline, err := channel.MessageOutlineBefore(roomID, r.URL.Query().Get("before"), limit)
			if err != nil {
				writeIMError(w, err)
				return
			}
			writeJSON(w, http.StatusOK, outline)
			return
		}
		if r.URL.Query().Has("limit") {
			h.writeMessagePage(w, r, channel, roomID)
			return
		}

		messages, err := channel.ListMessagesWithOptions(roomID, im.ListMessagesOptions{
			IncludeThreadReplies: parseBoolQuery(r.URL.Query().Get("include_thread_replies")) || r.URL.Query().Get("thread_root_id") != "",
		})
		if err != nil {
			if strings.Contains(err.Error(), "not found") {
				writeAPIError(w, err, http.StatusNotFound)
				return
			}
			writeAPIError(w, err, http.StatusBadRequest)
			return
		}
		if appRequestAgentID(r) != "" && h.im != nil {
			if room, ok := h.im.RoomHeader(roomID); ok && room.UsesUnreadNotifications() {
				public := messages[:0]
				for _, message := range messages {
					if !im.IsAgentActivityMessage(message) {
						public = append(public, im.PublicMessageView(message))
					}
				}
				messages = public
			}
		}
		if root := r.URL.Query().Get("thread_root_id"); root != "" {
			filtered := messages[:0]
			for _, message := range messages {
				if message.ID == root || (message.RelatesTo != nil && message.RelatesTo.RelType == im.RelationTypeThread && message.RelatesTo.EventID == root) {
					filtered = append(filtered, message)
				}
			}
			messages = filtered
		}

		writeJSON(w, http.StatusOK, relayViewerFor(r).messages(messages))
	case http.MethodPost:
		h.handleCreateMessage(w, r)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (h *Handler) handleThreadsByRoomID(w http.ResponseWriter, r *http.Request) {
	roomID := pathValue(r, "id")
	if roomID == "" {
		http.NotFound(w, r)
		return
	}
	if h.im == nil {
		http.Error(w, "im service is not configured", http.StatusServiceUnavailable)
		return
	}

	switch r.Method {
	case http.MethodGet:
		if err := h.reloadIM(); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		opts, err := threadListOptionsFromQuery(r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		threads, err := h.im.ListThreads(roomID, opts)
		if err != nil {
			writeIMError(w, err)
			return
		}
		viewer := relayViewerFor(r)
		for i := range threads.Threads {
			threads.Threads[i] = viewer.thread(threads.Threads[i])
		}
		writeJSON(w, http.StatusOK, threads)
	case http.MethodPost:
		var req im.StartThreadRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, fmt.Sprintf("decode request: %v", err), http.StatusBadRequest)
			return
		}
		req.RoomID = roomID
		thread, created, err := h.im.StartThread(req)
		if err != nil {
			writeIMError(w, err)
			return
		}
		if created {
			h.publishThreadEvent(im.EventTypeThreadCreated, thread)
			writeJSON(w, http.StatusCreated, relayViewerFor(r).thread(thread))
			return
		}
		writeJSON(w, http.StatusOK, relayViewerFor(r).thread(thread))
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (h *Handler) handleThreadByID(w http.ResponseWriter, r *http.Request) {
	roomID := pathValue(r, "id")
	rootID := pathValue(r, "thread_id")
	if roomID == "" || rootID == "" {
		http.NotFound(w, r)
		return
	}
	if h.im == nil {
		http.Error(w, "im service is not configured", http.StatusServiceUnavailable)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err := h.reloadIM(); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	thread, err := h.im.GetThread(roomID, rootID)
	if err != nil {
		writeIMError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, relayViewerFor(r).thread(thread))
}

func (h *Handler) handleThreadRelationsByID(w http.ResponseWriter, r *http.Request) {
	roomID := pathValue(r, "id")
	rootID := pathValue(r, "event_id")
	if roomID == "" || rootID == "" {
		http.NotFound(w, r)
		return
	}
	if h.im == nil {
		http.Error(w, "im service is not configured", http.StatusServiceUnavailable)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err := h.reloadIM(); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	relations, err := h.im.ListThreadRelations(roomID, rootID)
	if err != nil {
		writeIMError(w, err)
		return
	}
	relations.Chunk = relayViewerFor(r).messages(relations.Chunk)
	writeJSON(w, http.StatusOK, relations)
}

func threadListOptionsFromQuery(r *http.Request) (im.ThreadListOptions, error) {
	opts := im.ThreadListOptions{
		Include: strings.TrimSpace(r.URL.Query().Get("include")),
	}
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 0 {
			return im.ThreadListOptions{}, fmt.Errorf("invalid limit")
		}
		opts.Limit = value
	}
	if raw := strings.TrimSpace(r.URL.Query().Get("from")); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 0 {
			return im.ThreadListOptions{}, fmt.Errorf("invalid from")
		}
		opts.From = value
	}
	return opts, nil
}

func writeIMError(w http.ResponseWriter, err error) {
	if code, status := knownAPIError(err, http.StatusBadRequest); code != "" {
		writeCodedAPIError(w, status, code, err.Error())
		return
	}
	if strings.Contains(err.Error(), "not found") {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	http.Error(w, err.Error(), http.StatusBadRequest)
}

func writeAPIError(w http.ResponseWriter, err error, fallbackStatus int) {
	if code, status := knownAPIError(err, fallbackStatus); code != "" {
		writeCodedAPIError(w, status, code, err.Error())
		return
	}
	http.Error(w, err.Error(), fallbackStatus)
}

func knownAPIError(err error, fallbackStatus int) (string, int) {
	switch {
	case errors.Is(err, taskconfig.ErrWorkingDirectoryUnavailable):
		return "working_directory_unavailable", fallbackStatus
	case errors.Is(err, agent.ErrDriveSelectionDenied):
		return "forbidden", http.StatusForbidden
	case errors.Is(err, errFileReference):
		return "file_reference_unavailable", fallbackStatus
	case errors.Is(err, im.ErrTitleRequired):
		return "title_required", fallbackStatus
	case errors.Is(err, im.ErrCreatorIDRequired):
		return "creator_id_required", fallbackStatus
	case errors.Is(err, im.ErrCreatorNotFound):
		return "creator_not_found", fallbackStatus
	case errors.Is(err, im.ErrUserNotFound):
		return "user_not_found", fallbackStatus
	case errors.Is(err, im.ErrRoomIDRequired):
		return "room_id_required", fallbackStatus
	case errors.Is(err, im.ErrRoomNotFound):
		return "room_not_found", http.StatusNotFound
	case errors.Is(err, roomtask.ErrRoomHasActiveTasks):
		return "room_has_active_tasks", http.StatusConflict
	case errors.Is(err, roomtask.ErrAutonomousMemberHasWork):
		return "autonomous_member_has_work", http.StatusConflict
	case errors.Is(err, im.ErrInviterIDRequired):
		return "inviter_id_required", fallbackStatus
	case errors.Is(err, im.ErrInviterNotFound):
		return "inviter_not_found", fallbackStatus
	case errors.Is(err, im.ErrInviterNotRoomMember):
		return "inviter_not_room_member", fallbackStatus
	case errors.Is(err, im.ErrUserIDsRequired):
		return "user_ids_required", fallbackStatus
	case errors.Is(err, im.ErrNoNewUsersToInvite):
		return "no_new_users_to_invite", fallbackStatus
	default:
		return "", fallbackStatus
	}
}

func (h *Handler) handleRoomByID(w http.ResponseWriter, r *http.Request) {
	id := pathValue(r, "id")
	if id == "" {
		http.NotFound(w, r)
		return
	}
	h.handleLocalRoomByID(w, r, id)
}

func (h *Handler) handleLocalRoomByID(w http.ResponseWriter, r *http.Request, id string) {
	channel, ok := h.requireLocalChannel(w)
	if !ok {
		return
	}

	if room, found := h.im.RoomHeader(id); found && room.CloudAgent != nil {
		h.cloudTaskMu.Lock()
		defer h.cloudTaskMu.Unlock()
	}

	switch r.Method {
	case http.MethodPatch:
		var req apitypes.UpdateRoomRequest
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&req); err != nil {
			http.Error(w, fmt.Sprintf("decode request: %v", err), http.StatusBadRequest)
			return
		}
		if req.CollaborationGuide != nil || req.CoordinatorID != nil || req.CoordinatorInstructions != nil {
			room, found := h.im.Room(id)
			if !found {
				writeCodedAPIError(w, http.StatusNotFound, "room_not_found", im.ErrRoomNotFound.Error())
				return
			}
			if appRequestAgentID(r) != "" || r.Header.Get("X-CSGClaw-Caller-Agent") != "" || room.Archived || !slices.Contains(room.Members, h.im.CurrentUserID()) {
				http.Error(w, "active room membership required", http.StatusForbidden)
				return
			}
			if req.CoordinatorID != nil {
				resolved := h.resolveCSGClawParticipantUserID(*req.CoordinatorID)
				req.CoordinatorID = &resolved
			}
		}
		if req.Archived != nil && *req.Archived && !h.allowRoomManagement(w, id) {
			return
		}
		if req.Configuration != nil {
			if !h.allowRoomManagement(w, id) {
				return
			}
			room, found := h.im.Room(id)
			if !found {
				http.NotFound(w, r)
				return
			}
			if room.CloudAgent != nil {
				writeAgentSessionError(w, 400, "relay_task_text_only", "cloud task configuration is managed by its publisher", nil)
				return
			}
			cfg, err := h.validateTaskConfiguration(r, room, req.Configuration)
			if err != nil {
				writeAPIError(w, err, http.StatusBadRequest)
				return
			}
			req.Configuration = cfg
		}
		room, err := channel.UpdateRoom(id, req)
		if err != nil {
			if strings.Contains(err.Error(), "not found") {
				writeCodedAPIError(w, http.StatusNotFound, "room_not_found", im.ErrRoomNotFound.Error())
				return
			}
			writeAPIError(w, err, http.StatusBadRequest)
			return
		}
		writeJSON(w, http.StatusOK, relayViewerFor(r).room(room))
	case http.MethodDelete:
		if !h.allowRoomManagement(w, id) {
			return
		}
		var deletedRoom im.Room
		hasDeletedRoom := false
		if h.im != nil {
			deletedRoom, hasDeletedRoom = h.im.Room(id)
		}
		releaseRoomDeletion := func() {}
		if hasDeletedRoom && h.roomTaskSvc != nil {
			var err error
			releaseRoomDeletion, err = h.roomTaskSvc.BeginRoomDeletion(id)
			if err != nil {
				writeAPIError(w, err, http.StatusConflict)
				return
			}
		}
		defer releaseRoomDeletion()
		if err := h.withAutonomousRoomMutation(id, func() error {
			return h.deleteComputerUseRoom(id, func() error { return channel.DeleteRoom(id) })
		}); err != nil {
			if errors.Is(err, im.ErrRoomNotFound) {
				writeCodedAPIError(w, http.StatusNotFound, "room_not_found", im.ErrRoomNotFound.Error())
				return
			}
			writeAPIError(w, err, http.StatusBadRequest)
			return
		}
		h.browserMu.Lock()
		browsers := h.browser
		h.browserMu.Unlock()
		if browsers != nil {
			browsers.CloseRoom(r.Context(), id)
		}
		h.clearStickyAutonomousStopForRoom(id)
		if hasDeletedRoom {
			h.publishRoomEvent(im.EventTypeRoomDeleted, deletedRoom)
		} else {
			h.publishRoomDeleted(id)
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (h *Handler) handleClearRoomMessages(w http.ResponseWriter, r *http.Request) {
	roomID := strings.TrimSpace(pathValue(r, "id"))
	if roomID == "" {
		writeAPIError(w, im.ErrRoomIDRequired, http.StatusBadRequest)
		return
	}
	if h == nil || h.im == nil {
		http.Error(w, "im service is not configured", http.StatusServiceUnavailable)
		return
	}

	if room, found := h.im.RoomHeader(roomID); found && room.CloudAgent != nil {
		h.cloudTaskMu.Lock()
		defer h.cloudTaskMu.Unlock()
		if !h.allowRoomManagement(w, roomID) {
			return
		}
	}

	var room im.Room
	err := h.withAutonomousRoomMutation(roomID, func() error {
		var err error
		room, err = h.im.ClearRoomMessages(roomID)
		return err
	})
	if err != nil {
		if strings.Contains(err.Error(), "not found") {
			writeCodedAPIError(w, http.StatusNotFound, "room_not_found", im.ErrRoomNotFound.Error())
			return
		}
		writeAPIError(w, err, http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, relayViewerFor(r).room(room))
}

func (h *Handler) handleRoomMembersByIDPath(w http.ResponseWriter, r *http.Request) {
	id := pathValue(r, "id")
	if id == "" {
		http.NotFound(w, r)
		return
	}
	h.handleRoomMembersByID(w, r, id)
}

func (h *Handler) handleRoomMembersByID(w http.ResponseWriter, r *http.Request, roomID string) {
	channel, ok := h.requireLocalChannel(w)
	if !ok {
		return
	}
	switch r.Method {
	case http.MethodGet:
		if err := h.reloadIM(); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	case http.MethodPost:
		h.handleAddRoomMembers(w, r, roomID)
		return
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	members, err := channel.ListRoomMembers(roomID)
	if err != nil {
		if strings.Contains(err.Error(), "not found") {
			writeCodedAPIError(w, http.StatusNotFound, "room_not_found", im.ErrRoomNotFound.Error())
			return
		}
		writeAPIError(w, err, http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, members)
}

func (h *Handler) handleRoomMemberDeletePath(w http.ResponseWriter, r *http.Request) {
	roomID := strings.TrimSpace(pathValue(r, "id"))
	memberID := strings.TrimSpace(pathValue(r, "member_id"))
	if roomID == "" || memberID == "" {
		http.NotFound(w, r)
		return
	}

	channel, ok := h.requireLocalChannel(w)
	if !ok {
		return
	}
	var req removeRoomMemberRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, fmt.Sprintf("decode request: %v", err), http.StatusBadRequest)
		return
	}
	serviceReq := im.AddRoomMembersRequest{
		RoomID:    roomID,
		InviterID: h.resolveCSGClawParticipantUserID(req.InviterID),
		UserIDs:   h.resolveCSGClawParticipantUserIDs([]string{memberID}),
		Locale:    req.Locale,
	}

	if room, found := h.im.RoomHeader(roomID); found && room.CloudAgent != nil {
		writeAgentSessionError(w, 409, "relay_task_text_only", "cloud task members cannot be changed", nil)
		return
	}
	if room, found := h.im.Room(roomID); found && room.Flow != nil {
		defer h.scionRooms.lock(roomID)()
	}

	if h.im != nil && h.roomTaskSvc != nil {
		if current, found := h.im.RoomHeader(roomID); found && current.IsOnDemand() {
			for _, member := range serviceReq.UserIDs {
				if h.participantBridgeTargetForRoomMember(member).matches(current.ManagerID) {
					http.Error(w, "cannot remove the collaboration manager", http.StatusConflict)
					return
				}
				for _, task := range h.roomTaskSvc.List(roomID) {
					if h.participantBridgeTargetForRoomMember(task.AssignedTo).matches(member) && (task.Status == taskcore.StatusInProgress || task.Status == taskcore.StatusAssigned && task.DispatchedAt != nil || task.RecoveryRequired) {
						http.Error(w, "stop the running worker before removing it", http.StatusConflict)
						return
					}
				}
			}
		}
	}
	var room im.Room
	autonomous := false
	if h.autonomousTasks != nil && h.im != nil {
		current, ok := h.im.RoomHeader(roomID)
		autonomous = ok && current.UsesUnreadNotifications()
	}
	removeMembers := func() error {
		if autonomous {
			for _, member := range serviceReq.UserIDs {
				target := h.participantBridgeTargetForRoomMember(member)
				if err := h.autonomousTasks.CheckMemberRemoval(roomID, target.matches); err != nil {
					return err
				}
			}
		}
		var err error
		room, err = channel.RemoveRoomMembers(serviceReq)
		return err
	}
	err := h.withAutonomousRoomMutation(roomID, removeMembers)
	if errors.Is(err, im.ErrUnfinishedFlowStageOwner) {
		writeCodedAPIError(w, http.StatusConflict, "scion_flow_stage_owner_required", err.Error())
		return
	}
	if err != nil {
		writeAPIError(w, err, http.StatusBadRequest)
		return
	}
	if room.IsOnDemand() && h.roomTaskSvc != nil {
		if err := h.roomTaskSvc.MembersChanged(room.ID); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}
	writeJSON(w, http.StatusOK, relayViewerFor(r).room(room))
}

func (h *Handler) handleLocalUserByID(w http.ResponseWriter, r *http.Request, id string) {
	if h.im == nil {
		http.Error(w, "im service is not configured", http.StatusServiceUnavailable)
		return
	}

	switch r.Method {
	case http.MethodDelete:
		if err := h.im.DeleteUser(id); err != nil {
			if strings.Contains(err.Error(), "not found") {
				writeAPIError(w, err, http.StatusNotFound)
				return
			}
			if strings.Contains(err.Error(), "cannot delete current user") {
				http.Error(w, err.Error(), http.StatusConflict)
				return
			}
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (h *Handler) handleCreateUser(w http.ResponseWriter, r *http.Request) {
	provisioner := h.workerIMProvisioner()
	if provisioner == nil {
		http.Error(w, "im provisioner is not configured", http.StatusServiceUnavailable)
		return
	}

	var req apitypes.CreateUserRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, fmt.Sprintf("decode request: %v", err), http.StatusBadRequest)
		return
	}

	id := strings.TrimSpace(req.ID)
	name := strings.TrimSpace(req.Name)
	description := strings.TrimSpace(req.Description)
	role := strings.TrimSpace(req.Role)
	id = h.resolveCSGClawLocalUserID(id)
	if err := h.im.ValidateAgentUser(im.EnsureAgentUserRequest{ID: id, Name: name}); err != nil {
		writeAgentOperationError(w, err, http.StatusBadRequest)
		return
	}

	if id == "" {
		http.Error(w, "id is required", http.StatusBadRequest)
		return
	}
	if name == "" {
		http.Error(w, "name is required", http.StatusBadRequest)
		return
	}
	if id == im.ManagerUserID {
		if user, ok := h.im.User(id); ok {
			writeJSON(w, http.StatusCreated, h.presentUser(user))
			return
		}
	}

	if h.participant != nil && h.svc != nil && shouldCreateWorkerForUser(id, role) {
		hubSvc, err := h.hubServiceForRequest(r)
		if err != nil {
			http.Error(w, fmt.Sprintf("resolve hub service: %v", err), http.StatusInternalServerError)
			return
		}
		participantID := workerParticipantIDFromUserID(id)
		workerAgentID := workerAgentIDFromUserID(id)
		if existing, ok := h.participant.Get(participant.ChannelCSGClaw, participantID); ok && strings.TrimSpace(existing.Type) == participant.TypeAgent {
			userID := firstNonEmptyString(existing.ChannelUserRef, id)
			_, userExisted := h.im.User(userID)
			_, roomExisted := h.directRoomWithMembers(workerParticipantIDFromUserID(im.AdminUserID), existing.ID)
			user, room, err := h.ensureUserForExistingCSGClawAgentParticipant(existing, im.EnsureAgentUserRequest{
				ID:          userID,
				Name:        firstNonEmptyString(existing.Name, name),
				Description: description,
				Role:        firstNonEmptyString(role, agent.RoleWorker),
			})
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			presented := h.presentUser(user)
			if !userExisted {
				h.publishUserEvent(im.EventTypeUserCreated, presented)
			}
			if !roomExisted && room != nil {
				h.publishRoomEvent(im.EventTypeRoomCreated, *room)
			}
			writeJSON(w, http.StatusCreated, presented)
			return
		}
		created, err := h.participant.Create(r.Context(), participant.CreateRequest{
			ID:              participantID,
			Channel:         participant.ChannelCSGClaw,
			Type:            participant.TypeAgent,
			Name:            name,
			AgentHubService: hubSvc,
			ChannelUser: participant.ChannelUserSpec{
				Ref:  id,
				Kind: participant.ChannelUserKindLocalUserID,
			},
			AgentBinding: participant.AgentBindingSpec{
				Mode:    participant.BindingModeCreate,
				AgentID: workerAgentID,
				Agent: func() *agent.CreateAgentSpec {
					spec := h.defaultWorkerCreateSpec(workerAgentID, name)
					return &spec
				}(),
			},
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if user, ok := h.im.User(created.ChannelUserRef); ok {
			h.publishUserEvent(im.EventTypeUserCreated, user)
			if room, ok := h.directRoomWithMembers(workerParticipantIDFromUserID(im.AdminUserID), workerParticipantIDFromUserID(user.ID)); ok {
				h.publishRoomEvent(im.EventTypeRoomCreated, room)
			}
			writeJSON(w, http.StatusCreated, h.presentUser(user))
			return
		}
		http.Error(w, "created worker user not found", http.StatusInternalServerError)
		return
	}

	result, err := provisioner.EnsureAgentUser(r.Context(), im.AgentIdentity{
		ID:          id,
		Name:        name,
		Description: description,
		Role:        role,
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	writeJSON(w, http.StatusCreated, h.presentUser(result.User))
}

func (h *Handler) ensureUserForExistingCSGClawAgentParticipant(item apitypes.Participant, req im.EnsureAgentUserRequest) (im.User, *im.Room, error) {
	if h == nil || h.im == nil {
		return im.User{}, nil, fmt.Errorf("im service is not configured")
	}
	if strings.TrimSpace(req.ID) == "" {
		req.ID = firstNonEmptyString(item.ChannelUserRef, item.ID)
	}
	if strings.TrimSpace(req.Name) == "" {
		req.Name = firstNonEmptyString(item.Name, item.ID)
	}
	if strings.TrimSpace(req.Role) == "" {
		req.Role = agent.RoleWorker
	}
	return h.im.EnsureAgentUser(req)
}

func (h *Handler) updateCsgclawUser(w http.ResponseWriter, r *http.Request) {
	if h.im == nil {
		http.Error(w, "im service is not configured", http.StatusServiceUnavailable)
		return
	}
	id := pathValueOrLastSegment(r, "id")
	if strings.TrimSpace(id) == "" {
		http.NotFound(w, r)
		return
	}
	var req apitypes.UpdateUserRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, fmt.Sprintf("decode request: %v", err), http.StatusBadRequest)
		return
	}
	updated, ok, err := h.im.UpdateUser(im.UpdateUserRequest{
		ID:          id,
		Name:        req.Name,
		Description: req.Description,
		Role:        req.Role,
		Avatar:      req.Avatar,
		Locale:      req.Locale,
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if !ok {
		http.Error(w, "user not found", http.StatusNotFound)
		return
	}
	presented := h.presentUser(updated)
	h.publishUserEvent(im.EventTypeUserUpdated, presented)
	writeJSON(w, http.StatusOK, presented)
}

func pathValueOrLastSegment(r *http.Request, key string) string {
	if value := pathValue(r, key); value != "" {
		return value
	}
	if r == nil || r.URL == nil {
		return ""
	}
	path := strings.Trim(strings.TrimSpace(r.URL.Path), "/")
	if path == "" {
		return ""
	}
	parts := strings.Split(path, "/")
	return strings.TrimSpace(parts[len(parts)-1])
}

func shouldCreateWorkerForUser(id, role string) bool {
	id = strings.TrimSpace(id)
	switch strings.ToLower(id) {
	case "", im.AdminUserID, "u-admin", "admin", "pt-admin", im.ManagerUserID, "u-manager", "manager", agent.ManagerParticipantID, agent.ManagerUserID:
		return false
	}

	switch strings.ToLower(strings.TrimSpace(role)) {
	case "", agent.RoleWorker, agent.RoleAgent:
		return true
	case agent.RoleManager, "admin":
		return false
	default:
		return true
	}
}

func workerParticipantIDFromUserID(id string) string {
	id = strings.TrimSpace(id)
	switch id {
	case "", im.AdminUserID, "u-admin", "admin", "pt-admin":
		if id == "" {
			return ""
		}
		return "pt-admin"
	case im.ManagerUserID, "u-manager", "manager", "pt-manager", agent.ManagerUserID:
		return agent.ManagerParticipantID
	}
	suffix := localIdentitySuffix(id)
	if suffix == "" {
		return ""
	}
	return "pt-" + suffix
}

func workerAgentIDFromUserID(id string) string {
	id = strings.TrimSpace(id)
	switch id {
	case "", im.AdminUserID, "u-admin", "admin", "pt-admin":
		return ""
	case im.ManagerUserID, "u-manager", "manager", "pt-manager", agent.ManagerUserID:
		return agent.ManagerUserID
	}
	suffix := localIdentitySuffix(id)
	if suffix == "" {
		return ""
	}
	return agent.AgentIDPrefix + suffix
}

func localIdentitySuffix(id string) string {
	id = strings.TrimSpace(id)
	for {
		trimmed := id
		for _, prefix := range []string{"user-", "agent-", "pt-", "u-"} {
			if strings.HasPrefix(trimmed, prefix) {
				trimmed = strings.TrimPrefix(trimmed, prefix)
				break
			}
		}
		if trimmed == id {
			break
		}
		id = trimmed
	}
	return strings.TrimSpace(id)
}

func firstNonEmptyString(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func (h *Handler) directRoomWithMembers(left, right string) (im.Room, bool) {
	if h == nil || h.im == nil {
		return im.Room{}, false
	}
	left = strings.TrimSpace(left)
	right = strings.TrimSpace(right)
	leftUserID := h.im.ResolveUserID(left)
	rightUserID := h.im.ResolveUserID(right)
	for _, room := range h.im.ListRooms() {
		if !room.IsDirect {
			continue
		}
		if roomHasMemberAlias(h.im, room.Members, leftUserID) && roomHasMemberAlias(h.im, room.Members, rightUserID) {
			return room, true
		}
	}
	return im.Room{}, false
}

func roomHasMemberAlias(svc *im.Service, members []string, id string) bool {
	id = strings.TrimSpace(id)
	if svc != nil {
		id = svc.ResolveUserID(id)
	}
	for _, member := range members {
		member = strings.TrimSpace(member)
		if svc != nil {
			member = svc.ResolveUserID(member)
		}
		if member == id {
			return true
		}
	}
	return false
}

// discardUnqueuedPendingMessage removes an outbox row that can no longer be
// delivered. Callers use it only when they have already established that the
// message is not visible history, not when one participant merely drops a
// shared delivery event.
func (h *Handler) discardUnqueuedPendingMessage(roomID, messageID string) {
	if h == nil || h.im == nil {
		return
	}
	if _, err := h.im.DeletePendingMessage(roomID, messageID); err != nil && !errors.Is(err, im.ErrMessageNotFound) && !errors.Is(err, im.ErrMessageNotPending) {
		slog.Warn("discard unqueued pending message failed", "room_id", roomID, "message_id", messageID, "error", err)
	}
}

func (h *Handler) handleCreateMessage(w http.ResponseWriter, r *http.Request) {
	receivedAt := time.Now()
	channel, ok := h.requireLocalChannel(w)
	if !ok {
		return
	}
	defer cleanupMessagePayload(r)
	req, err := parseCreateMessageHTTP(w, r)
	if err != nil {
		writeMessagePayloadError(w, err)
		return
	}

	for i := range req.FileReferences {
		ref := &req.FileReferences[i]
		if ref.Source == "workspace" {
			dir, err := h.workspaceDirectory(r, ref.AgentID, strings.TrimSpace(req.RoomID), "")
			if err != nil {
				writeAgentWorkspaceError(w, err)
				return
			}
			ref.workspace = &dir
		}
	}
	serviceReq, err := req.toServiceRequest()
	if err != nil {
		writeAPIError(w, err, http.StatusBadRequest)
		return
	}
	serviceReq.DiagnosticStart = receivedAt
	serviceReq = h.resolveCSGClawParticipantMessageRequest(serviceReq)
	delete(serviceReq.Metadata, im.ScionIssueNoticeKey)
	delete(serviceReq.Metadata, im.ScionStopNoticeKey)
	delete(serviceReq.Metadata, im.ScionReviewNoticeKey)
	delete(serviceReq.Metadata, im.ScionCommentIDKey)
	if managementSlash(serviceReq.Content) {
		if h.im == nil {
			writeCodedAPIError(w, http.StatusServiceUnavailable, "manager_direct_required", "This command is available only in a direct chat with Manager")
			return
		}
		room, found := h.im.Room(serviceReq.RoomID)
		sender := h.im.ResolveUserID(serviceReq.SenderID)
		if !found || serviceReq.RelatesTo != nil || serviceReq.MentionID != "" || !h.managerDirectRoom(room, sender) {
			writeCodedAPIError(w, http.StatusForbidden, "manager_direct_required", "This command is available only in a direct chat with Manager")
			return
		}
	}

	if userID := h.memoryUser(r); userID != "" && h.im != nil &&
		h.im.MemoryPrivateRoom(serviceReq.RoomID, userID, "") {
		sender := h.im.ResolveUserID(serviceReq.SenderID)
		if sender == "" {
			sender = h.im.CurrentUserID()
		}
		if sender == userID {
			serviceReq.MemoryUserID = userID
		}
	}
	if caller := strings.TrimSpace(r.Header.Get("X-CSGClaw-Caller-Agent")); caller != "" && r.Context().Value(managerInitialMessageKey{}) != true {
		if !h.participantBridgeTargetForRoomMember(serviceReq.SenderID).matches(caller) {
			http.Error(w, "message sender must match runtime caller", http.StatusForbidden)
			return
		}
	}

	if h.im != nil {
		delete(serviceReq.Metadata, scionChatTargetKey)
		delete(serviceReq.Metadata, scionChatOwnerKey)
		delete(serviceReq.Metadata, scionChatTaskKey)
		if room, found := h.im.RoomHeader(serviceReq.RoomID); found && room.IsScion() && h.handleScionMention(w, r, room, serviceReq, len(req.ResourceRefs) > 0 || len(req.FileReferences) > 0) {
			return
		}
		if room, found := h.im.RoomHeader(serviceReq.RoomID); found && room.CloudAgent != nil {
			serviceReq.SenderID = h.im.ResolveUserID(serviceReq.SenderID)
			if len(req.FileReferences) > 0 || serviceReq.RelatesTo != nil || serviceReq.SenderID != room.CreatedBy {
				writeAgentSessionError(w, 400, "relay_task_text_only", "only the task creator can send messages, and file references and threads are unsupported", nil)
				return
			}
			if existing, found := h.im.MessageByClientID(room.ID, serviceReq.SenderID, serviceReq.ClientMessageID); found {
				writeJSON(w, http.StatusCreated, existing)
				return
			}
			if room.CloudAgent.Provider == "scion" && !scionRegistryUser(w, r) {
				return
			}
			if room.CloudAgent.Provider == "scion" && (len(serviceReq.Attachments) > 0 || len(req.ResourceRefs) > 0 || serviceReq.ResolveAttachments != nil || strings.TrimSpace(serviceReq.Content) == "") {
				writeAgentSessionError(w, 400, "relay_task_text_only", "Scion chat accepts text only", nil)
				return
			}
			if len(serviceReq.Attachments) > 0 {
				checkCtx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
				err := h.relayManager.CheckAttachmentSupport(checkCtx, room.CloudAgent.AgentID, room.CloudAgent.ConnectionID)
				cancel()
				if err != nil {
					code := "relay_chat_reference_unavailable"
					if errors.Is(err, relay.ErrExecutorFilesUnsupported) {
						code = "executor_files_unsupported"
					}
					writeAgentSessionError(w, http.StatusConflict, code, err.Error(), nil)
					return
				}
			}
			var resourceSelection *apitypes.ResourceSelection
			if len(req.ResourceRefs) > 0 {
				if h.relayManager == nil {
					h.writeCloudReadError(w, relay.ErrChatReference)
					return
				}
				checkCtx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
				content, selection, err := h.relayManager.ResolveCloudResources(checkCtx, room.CloudAgent.AgentID, room.CloudAgent.ConnectionID, serviceReq.Content, req.ResourceRefs)
				cancel()
				if err != nil {
					h.writeCloudReadError(w, err)
					return
				}
				serviceReq.Content, resourceSelection = content, selection
				serviceReq.ResourceSelection = selection
			}
			h.cloudTaskMu.Lock()
			defer h.cloudTaskMu.Unlock()
			current, found := h.im.RoomHeader(serviceReq.RoomID)
			if !found || current.CloudAgent == nil || current.CreatedBy != room.CreatedBy ||
				*current.CloudAgent != *room.CloudAgent {
				writeAgentSessionError(w, http.StatusConflict, "relay_chat_reference_unavailable", "cloud task changed during attachment preflight", nil)
				return
			}
			if existing, found := h.im.MessageByClientID(current.ID, serviceReq.SenderID, serviceReq.ClientMessageID); found {
				writeJSON(w, http.StatusCreated, existing)
				return
			}
			serviceReq.Metadata = apitypes.WithResourceSelection(map[string]any{cloudTaskUnsubmittedKey: true}, resourceSelection)
			message, created, err := channel.SendMessageOnce(serviceReq)
			if err != nil {
				writeAPIError(w, err, 400)
				return
			}
			if created {
				h.publishMessageCreated(room.ID, message.SenderID, message)
			}
			h.startCloudTaskLocked(room.ID)
			writeJSON(w, http.StatusCreated, relayViewerFor(r).message(message))
			return
		}
	}

	if h.im != nil {
		if existing, found := h.im.MessageByClientID(serviceReq.RoomID, serviceReq.SenderID, serviceReq.ClientMessageID); found {
			if existing.Pending {
				room, roomFound := h.im.Room(serviceReq.RoomID)
				sender, senderFound := h.im.User(existing.SenderID)
				if roomFound && senderFound {
					addressed, enqueued := h.enqueuePendingParticipantMessage(room, sender, existing)
					if addressed || enqueued {
						// enqueue reports false when the bridge buffered the event for a
						// worker that has not subscribed yet. That is accepted backpressure,
						// not a rejection: the row must stay for the worker to pick up.
						writeJSON(w, http.StatusAccepted, existing)
						return
					}
				}
				delivered, changed, deliverErr := h.im.MarkMessageDelivered(serviceReq.RoomID, existing.ID)
				if deliverErr != nil {
					writeAPIError(w, deliverErr, http.StatusInternalServerError)
					return
				}
				if changed {
					h.publishMessageCreatedEvent(serviceReq.RoomID, delivered.SenderID, delivered, true)
					h.publishThreadUpdated(serviceReq.RoomID, delivered)
				}
				writeJSON(w, http.StatusCreated, delivered)
				return
			}
			writeJSON(w, http.StatusCreated, existing)
			return
		}
	}
	var releaseReferences = func() {}
	defer func() { releaseReferences() }()
	if len(req.FileReferences) > 0 {
		serviceReq.ResolveAttachments = func() ([]im.MessageAttachmentUpload, error) {
			uploads, release, err := h.resolveFileReferences(serviceReq.RoomID, appRequestAgentID(r), req.FileReferences)
			releaseReferences = release
			return uploads, err
		}
	}
	if err := h.prepareMessageResources(r.Context(), &serviceReq, req.ResourceRefs); err != nil {
		if !writeConversationResourceError(w, err) {
			writeAPIError(w, err, http.StatusBadRequest)
		}
		return
	}
	serviceReq.DeferDelivery = h.shouldDeferParticipantMessage(serviceReq)
	message, created, err := channel.SendMessageOnce(serviceReq)
	if err != nil {
		writeAPIError(w, err, http.StatusBadRequest)
		return
	}
	if message.Pending {
		room, roomFound := h.im.Room(serviceReq.RoomID)
		sender, senderFound := h.im.User(message.SenderID)
		if roomFound && senderFound {
			addressed, enqueued := h.enqueuePendingParticipantMessage(room, sender, message)
			if addressed || enqueued {
				// False from enqueue means the bridge buffered the event until a
				// worker subscribes; the message is accepted and will be delivered.
				writeJSON(w, http.StatusAccepted, relayViewerFor(r).message(message))
				return
			}
		}
		// No agent is addressed: this was a human-only send. Remove the
		// outbox state immediately instead of leaving a hidden message.
		delivered, changed, deliverErr := h.im.MarkMessageDelivered(serviceReq.RoomID, message.ID)
		if deliverErr != nil {
			writeAPIError(w, deliverErr, http.StatusInternalServerError)
			return
		}
		message = delivered
		if changed {
			h.publishMessageCreatedEvent(serviceReq.RoomID, message.SenderID, message, true)
			h.publishThreadUpdated(serviceReq.RoomID, message)
		}
		writeJSON(w, http.StatusCreated, relayViewerFor(r).message(message))
		return
	}
	if created {
		h.publishMessageCreated(serviceReq.RoomID, message.SenderID, message)
		h.publishThreadUpdated(serviceReq.RoomID, message)
		h.handleTeamRoomCommand(r.Context(), serviceReq.RoomID, message.SenderID, message.Content)
	}
	writeJSON(w, http.StatusCreated, relayViewerFor(r).message(message))
}

func (h *Handler) handleCreateRoom(w http.ResponseWriter, r *http.Request) {
	channel, ok := h.requireLocalChannel(w)
	if !ok {
		return
	}
	var req apitypes.CreateRoomRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, fmt.Sprintf("decode request: %v", err), http.StatusBadRequest)
		return
	}
	if (req.ScionRepository != "" || req.ScionBranch != "") && appRequestAgentID(r) != "" {
		http.Error(w, "only a user may bind a repository", 403)
		return
	}
	if len(req.ScionRemoteMembers) > 0 && (req.Type != apitypes.RoomTypeScion || req.IsDirect || req.Flow != nil) {
		http.Error(w, "remote members require a Scion collaboration room", 400)
		return
	}
	if err := validateScionRoom(&req); err != nil {
		writeCodedAPIError(w, http.StatusBadRequest, "scion_room_invalid", err.Error())
		return
	}
	if req.CloudAgent != nil {
		if req.CloudAgent.Provider == "scion" {
			if !scionRegistryUser(w, r) {
				return
			}
			if h.im == nil || req.CreatorID != "" && h.im.ResolveUserID(req.CreatorID) != h.im.CurrentUserID() {
				http.Error(w, "user access required", 403)
				return
			}
		}
		if req.Configuration != nil {
			if _, err := agent.ResolveTaskDrive(*req.Configuration, false); err != nil {
				writeAPIError(w, err, http.StatusBadRequest)
				return
			}
		}
		if err := h.prepareCloudTask(r.Context(), &req); err != nil {
			writeAgentSessionError(w, 409, "relay_chat_reference_unavailable", err.Error(), nil)
			return
		}
	}

	if req.CreatorID == "" && h.im != nil {
		req.CreatorID = h.im.CurrentUserID()
	}
	req.CreatorID = h.resolveCSGClawParticipantUserID(req.CreatorID)
	req.MemberIDs = h.resolveCSGClawParticipantUserIDs(req.MemberIDs)
	if req.Flow != nil {
		flow := apitypes.CloneFlow(req.Flow)
		for i := range flow.Stages {
			flow.Stages[i].Owner = h.resolveCSGClawParticipantUserID(flow.Stages[i].Owner)
		}
		req.Flow = flow
	}
	if apitypes.NormalizeRoomType(req.Type) == apitypes.RoomTypeOnDemand {
		if req.ManagerID == "" {
			req.ManagerID = agent.ManagerParticipantID
		}
		req.ManagerID = h.resolveCSGClawParticipantUserID(req.ManagerID)
		if h.im == nil {
			http.Error(w, "manager unavailable", http.StatusServiceUnavailable)
			return
		}
		manager, found := h.im.User(req.ManagerID)
		if !found || !strings.EqualFold(manager.Role, "manager") {
			http.Error(w, "valid manager required", http.StatusBadRequest)
			return
		}
	}

	if err := h.applyRoomTeamGuide(&req); err != nil {
		writeAPIError(w, err, http.StatusBadRequest)
		return
	}
	if req.CloudAgent == nil {
		cfg, err := h.validateTaskConfiguration(r, apitypes.Room{IsDirect: req.IsDirect, Type: req.Type, Members: req.MemberIDs, ScionRepository: req.ScionRepository}, req.Configuration)
		if err != nil {
			writeAPIError(w, err, http.StatusBadRequest)
			return
		}
		req.Configuration = cfg
	}
	bindRepository := usesScionAgentIdentity(apitypes.Room{Type: req.Type, IsDirect: req.IsDirect, ScionRepository: req.ScionRepository})
	if bindRepository || req.Type == apitypes.RoomTypeScion {
		if !scionRegistryUser(w, r) {
			return
		}
		if h.im == nil || h.im.ResolveUserID(req.CreatorID) != h.im.ResolveUserID(h.im.CurrentUserID()) {
			http.Error(w, "a user must authorize Scion room membership", http.StatusForbidden)
			return
		}
	}
	if len(req.ScionRemoteMembers) > 0 {
		remote, err := h.resolveScionRemoteMembers(r.Context(), req.ScionRemoteMembers)
		if err != nil {
			scionRegistryError(w, err)
			return
		}
		req.ScionRemoteMembers = remote
	}
	if bindRepository {
		members := req.MemberIDs
		if req.IsDirect {
			recipient, err := h.im.ScionDirectAgent(req.CreatorID, members)
			if err != nil {
				writeAPIError(w, err, http.StatusBadRequest)
				return
			}
			members = []string{recipient}
		} else {
			members = append(slices.Clone(members), req.ManagerID)
		}
		h.scionCredentialMu.Lock()
		defer h.scionCredentialMu.Unlock()
		if err := h.prepareScionRoomMembers(r.Context(), req.ScionRepository, members); err != nil {
			scionRoomIdentityError(w, err)
			return
		}
	}
	room, err := channel.CreateRoom(req)
	if err != nil {
		writeAPIError(w, err, http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusCreated, relayViewerFor(r).room(room))
}

func (h *Handler) handleIMRoomMembers(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	h.handleAddRoomMembers(w, r, "")
}

func (h *Handler) handleAddRoomMembers(w http.ResponseWriter, r *http.Request, pathRoomID string) {
	channel, ok := h.requireLocalChannel(w)
	if !ok {
		return
	}
	var req addRoomMembersRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, fmt.Sprintf("decode request: %v", err), http.StatusBadRequest)
		return
	}
	pathRoomID = strings.TrimSpace(pathRoomID)
	if pathRoomID != "" {
		bodyRoomID := strings.TrimSpace(req.RoomID)
		if bodyRoomID != "" && bodyRoomID != pathRoomID {
			http.Error(w, "room_id does not match path room id", http.StatusBadRequest)
			return
		}
		req.RoomID = pathRoomID
	}

	serviceReq, err := req.toServiceRequest()
	if err != nil {
		writeAPIError(w, err, http.StatusBadRequest)
		return
	}
	serviceReq.InviterID = h.resolveCSGClawParticipantUserID(serviceReq.InviterID)
	serviceReq.UserIDs = h.resolveCSGClawParticipantUserIDs(serviceReq.UserIDs)

	if room, found := h.im.RoomHeader(serviceReq.RoomID); found && room.CloudAgent != nil {
		writeAgentSessionError(w, 409, "relay_task_text_only", "cloud task members cannot be changed", nil)
		return
	}
	room, found := h.im.Room(serviceReq.RoomID)
	if len(req.ScionRemoteMembers) > 0 {
		if !found || !h.acceptsScionRemoteMembers(room) {
			http.Error(w, "active collaboration required", http.StatusBadRequest)
			return
		}
		defer h.scionRooms.lock(room.ID)()
	}
	bindRepository := found && !room.IsDirect && usesScionAgentIdentity(room)
	if bindRepository || found && room.IsScion() {
		inviter := h.im.ResolveUserID(serviceReq.InviterID)
		if appRequestAgentID(r) != "" || r.Header.Get("X-CSGClaw-Caller-Agent") != "" ||
			inviter != h.im.ResolveUserID(h.im.CurrentUserID()) || !slices.Contains(room.Members, inviter) || room.Archived {
			http.Error(w, "a room user must authorize Scion room membership", http.StatusForbidden)
			return
		}
		if len(req.ScionRemoteMembers) > 0 {
			remote, err := h.resolveScionRemoteMembers(r.Context(), req.ScionRemoteMembers)
			if err != nil {
				scionRegistryError(w, err)
				return
			}
			serviceReq.ScionRemoteMembers = remote
		}
	}
	if bindRepository {
		h.scionCredentialMu.Lock()
		defer h.scionCredentialMu.Unlock()
		if err := h.prepareScionRoomMembers(r.Context(), room.ScionRepository, serviceReq.UserIDs); err != nil {
			scionRoomIdentityError(w, err)
			return
		}
	}
	room, err = channel.AddRoomMembers(serviceReq)
	if err != nil {
		writeAPIError(w, err, http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, relayViewerFor(r).room(room))
}

func (h *Handler) handleIMEvents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if h.imBus == nil && h.workBus == nil {
		http.Error(w, "events are not configured", http.StatusServiceUnavailable)
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming is not supported", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	var messages *liveevent.Subscription[im.Event]
	var work *liveevent.Subscription[worklease.Event]
	if h.imBus != nil {
		messages = h.imBus.SubscribeStream()
		defer messages.Close()
	}
	if h.workBus != nil {
		work = h.workBus.SubscribeStream()
		defer work.Close()
	}
	var encoder *streamEncoder
	if r.URL.Query().Get("text_delta") == "1" {
		encoder = &streamEncoder{}
	}
	workReader, _ := h.participantWork.(interface {
		ActiveWorkSnapshot() []apitypes.ParticipantWorkUpdate
	})
	sendWorkSnapshot := func() bool {
		return writeSSEEvent(w, flusher, struct {
			Type   string                           `json:"type"`
			Active []apitypes.ParticipantWorkUpdate `json:"active_work"`
		}{"participant.work.snapshot", workReader.ActiveWorkSnapshot()})
	}
	var batch []im.Event
	var updates []worklease.Event
	reconcile := func() bool {
		if encoder != nil {
			clear(encoder.frames)
		}
		return writeSSEEvent(w, flusher, imEventResponse{Type: "connection.open"})
	}
	// A stalled client must not pin snapshots or prevent a graceful shutdown.
	control := http.NewResponseController(w)
	_ = control.SetWriteDeadline(time.Now().Add(30 * time.Second))
	defer control.SetWriteDeadline(time.Time{})
	_, _ = io.WriteString(w, ": connected\n\n")
	flusher.Flush()
	if work != nil && workReader != nil && !sendWorkSnapshot() {
		return
	}

	ticker := time.NewTicker(sseHeartbeatInterval)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-h.eventStreamShutdown:
			return
		case <-ticker.C:
			_ = control.SetWriteDeadline(time.Now().Add(30 * time.Second))
			if _, err := io.WriteString(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case <-messages.Ready():
			var gap bool
			batch, gap = messages.Drain(batch)
			if gap && !reconcile() {
				return
			}
			for _, evt := range batch {
				if !writeSSEEvent(w, flusher, relayViewerFor(r).event(encoder.encode(evt))) {
					return
				}
			}
			clear(batch)
		case <-work.Ready():
			var gap bool
			updates, gap = work.Drain(updates)
			if gap && workReader != nil {
				clear(updates)
				if !sendWorkSnapshot() {
					return
				}
				continue
			}
			if gap && !reconcile() {
				return
			}
			for i := range updates {
				evt := &updates[i]
				if !writeSSEEvent(w, flusher, imEventResponse{Type: evt.Type, RoomID: evt.RoomID, Work: &evt.Work}) {
					return
				}
			}
			clear(updates)
		}
	}
}

func writeSSEEvent(w http.ResponseWriter, flusher http.Flusher, event any) bool {
	data, err := json.Marshal(event)
	if err != nil {
		return false
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(30 * time.Second))
	if _, err := io.WriteString(w, "data: "); err != nil {
		return false
	}
	if _, err := w.Write(data); err != nil {
		return false
	}
	if _, err := io.WriteString(w, "\n\n"); err != nil {
		return false
	}
	flusher.Flush()
	return true
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func roomIDFromQuery(r *http.Request) (string, error) {
	roomID := strings.TrimSpace(r.URL.Query().Get("room_id"))
	if roomID == "" {
		return "", im.ErrRoomIDRequired
	}
	return roomID, nil
}

func (h *Handler) presentBootstrap(r *http.Request, state im.Bootstrap) imBootstrapResponse {
	return imBootstrapResponse{
		CurrentUserID:      state.CurrentUserID,
		Users:              h.presentUsers(state.Users),
		Rooms:              relayViewerFor(r).rooms(state.Rooms),
		InviteDraftUserIDs: state.InviteDraftUserIDs,
	}
}

func (h *Handler) presentUsers(users []im.User) []im.User {
	out := make([]im.User, 0, len(users))
	for _, user := range users {
		out = append(out, h.presentUser(user))
	}
	return out
}

func (h *Handler) presentUser(user im.User) im.User {
	if user.ID == im.AdminUserID && strings.TrimSpace(user.Description) == "" {
		user.Description = im.DefaultAdminDescription
	}
	user.Participants = h.humanParticipantsForUser(user)
	return user
}

func (h *Handler) humanParticipantsForUser(user im.User) []apitypes.Participant {
	if h == nil || h.participant == nil || strings.TrimSpace(user.ID) == "" {
		return nil
	}
	items := h.participant.List(participant.ListOptions{Type: participant.TypeHuman})
	matches := make([]apitypes.Participant, 0, len(items))
	for _, item := range items {
		if !humanParticipantMatchesUser(item, user) {
			continue
		}
		matches = append(matches, item)
	}
	if len(matches) == 0 {
		return nil
	}
	return presentParticipants(matches)
}

func humanParticipantMatchesUser(item apitypes.Participant, user im.User) bool {
	if !strings.EqualFold(strings.TrimSpace(item.Type), participant.TypeHuman) {
		return false
	}
	userID := strings.TrimSpace(user.ID)
	if userID == "" {
		return false
	}
	return localUserIDFromAny(item.ID) == userID ||
		localUserIDFromAny(item.ChannelUserRef) == userID ||
		strings.TrimSpace(item.ID) == userID ||
		strings.TrimSpace(item.ChannelUserRef) == userID
}

func localUserIDFromAny(id string) string {
	id = strings.TrimSpace(id)
	switch id {
	case "":
		return ""
	case "admin", "u-admin", "pt-admin":
		return im.AdminUserID
	case "manager", "u-manager", "pt-manager", agent.ManagerUserID:
		return im.ManagerUserID
	}
	if strings.HasPrefix(id, "user-") {
		return id
	}
	suffix := localIdentitySuffix(id)
	if suffix == "" {
		return ""
	}
	return "user-" + suffix
}

func (h *Handler) presentAgentsForRequest(r *http.Request, items []agent.Agent) []agentResponse {
	out := make([]agentResponse, 0, len(items))
	for _, item := range items {
		out = append(out, h.presentAgentResponse(item))
	}
	var byAgent map[string][]apitypes.Participant
	if h != nil && h.participant != nil {
		byAgent = participantsByAgentID(h.presentParticipants(h.participant.List(participant.ListOptions{})))
	}
	for i := range out {
		participantItems := byAgent[out[i].ID]
		out[i].ParticipantIDs, out[i].ParticipantNames = participantSummaries(participantItems)
		out[i].UserID, out[i].UserName = agentLocalUserSummary(participantItems)
		if includeParticipants(r) {
			out[i].Participants = participantItems
		}
		h.backfillAgentLocalUser(&out[i])
	}
	return out
}

func (h *Handler) presentEngineAgentsForRequest(r *http.Request, items []agentengine.Agent) []agentResponse {
	presented := make([]agent.Agent, 0, len(items))
	for _, item := range items {
		presented = append(presented, serviceAgentFromEngine(item))
	}
	responses := h.presentAgentsForRequest(r, presented)
	for index := range responses {
		responses[index].MemorySupported = items[index].Status.Capabilities.Memory
	}
	return responses
}

func (h *Handler) presentEngineAgentForRequest(r *http.Request, item agentengine.Agent) agentResponse {
	response := h.presentAgentForRequest(r, serviceAgentFromEngine(item))
	response.MemorySupported = item.Status.Capabilities.Memory
	return response
}

func (h *Handler) presentAgentForRequest(r *http.Request, item agent.Agent) agentResponse {
	resp := h.presentAgentResponse(item)
	if h != nil && h.participant != nil {
		items := h.presentParticipants(h.participant.List(participant.ListOptions{AgentID: item.ID}))
		resp.ParticipantIDs, resp.ParticipantNames = participantSummaries(items)
		resp.UserID, resp.UserName = agentLocalUserSummary(items)
		if includeParticipants(r) {
			resp.Participants = items
		}
	}
	h.backfillAgentLocalUser(&resp)
	return resp
}

func (h *Handler) backfillAgentLocalUser(resp *agentResponse) {
	if h == nil || h.im == nil || resp == nil || strings.TrimSpace(resp.UserID) != "" {
		return
	}
	expectedUserID := localUserIDFromAny(resp.ID)
	if expectedUserID == "" {
		return
	}
	user, ok := h.im.User(expectedUserID)
	if !ok || localUserIDFromAny(user.ID) != expectedUserID {
		return
	}
	resp.UserID = strings.TrimSpace(user.ID)
	resp.UserName = strings.TrimSpace(user.Name)
}

func (h *Handler) presentAgentResponse(item agent.Agent) agentResponse {
	resp := presentAgent(item)
	if resp.Runtime.SandboxEnabled && h != nil && h.svc != nil {
		resp.Runtime.SandboxProvider = h.agentRuntime.SandboxProviderName()
	}
	if item.ID != agent.ManagerUserID && item.Role != agent.RoleManager {
		resp.RuntimeOptionSchemas = h.runtimeOptionSchemasForKind(item.RuntimeKind)
	}
	if h != nil && h.svc != nil {
		resp.MemorySupported = h.svc.SupportsMemory(item.RuntimeKind)
	}
	resp.Runtime.OptionSchemas = runtimeOptionSchemasForAPI(resp.RuntimeOptionSchemas)
	return resp
}

func runtimeOptionSchemasForAPI(items []agentruntime.RuntimeOptionSchema) []map[string]any {
	if len(items) == 0 {
		return nil
	}
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		record := map[string]any{}
		data, err := json.Marshal(item)
		if err == nil {
			_ = json.Unmarshal(data, &record)
		}
		if len(record) > 0 {
			out = append(out, record)
		}
	}
	return out
}

func (h *Handler) runtimeOptionSchemasByKind(kinds []string) map[string][]agentruntime.RuntimeOptionSchema {
	if h == nil {
		return nil
	}
	out := map[string][]agentruntime.RuntimeOptionSchema{}
	for _, kind := range kinds {
		schemas := h.runtimeOptionSchemasForKind(kind)
		if len(schemas) == 0 {
			continue
		}
		out[bootstrapRuntimeKind(kind)] = schemas
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (h *Handler) runtimeOptionSchemasForKind(kind string) []agentruntime.RuntimeOptionSchema {
	if h == nil || h.agentRuntime == nil {
		return nil
	}
	return h.agentRuntime.RuntimeOptionsSchema(strings.TrimSpace(kind))
}

func includeParticipants(r *http.Request) bool {
	if r == nil {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("include_participants")), "true")
}

func participantsByAgentID(items []apitypes.Participant) map[string][]apitypes.Participant {
	out := make(map[string][]apitypes.Participant)
	for _, item := range items {
		if strings.TrimSpace(item.AgentID) == "" {
			continue
		}
		for _, id := range participantAgentIndexKeys(item.AgentID) {
			out[id] = append(out[id], item)
		}
	}
	return out
}

func participantAgentIndexKeys(id string) []string {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil
	}
	typed := agent.CanonicalID(id)
	keys := []string{typed}
	for _, alias := range []string{id, strings.TrimPrefix(typed, agent.AgentIDPrefix), "u-" + strings.TrimPrefix(typed, agent.AgentIDPrefix)} {
		alias = strings.TrimSpace(alias)
		if alias == "" {
			continue
		}
		seen := false
		for _, key := range keys {
			if key == alias {
				seen = true
				break
			}
		}
		if !seen {
			keys = append(keys, alias)
		}
	}
	return keys
}

func participantSummaries(items []apitypes.Participant) ([]string, []string) {
	ids := make([]string, 0, len(items))
	names := make([]string, 0, len(items))
	for _, item := range items {
		if id := strings.TrimSpace(item.ID); id != "" {
			ids = append(ids, id)
		}
		name := strings.TrimSpace(item.Name)
		if name == "" {
			name = strings.TrimSpace(item.ID)
		}
		if name != "" {
			names = append(names, name)
		}
	}
	if len(ids) == 0 {
		ids = nil
	}
	if len(names) == 0 {
		names = nil
	}
	return ids, names
}

func agentLocalUserSummary(items []apitypes.Participant) (string, string) {
	for _, item := range items {
		if !strings.EqualFold(strings.TrimSpace(item.Channel), participant.ChannelCSGClaw) {
			continue
		}
		if !strings.EqualFold(strings.TrimSpace(item.Type), participant.TypeAgent) {
			continue
		}
		userID := strings.TrimSpace(item.UserID)
		if userID == "" {
			userID = strings.TrimSpace(item.ChannelUserRef)
		}
		userID = localUserIDFromAny(userID)
		if userID == "" {
			continue
		}
		userName := strings.TrimSpace(item.UserName)
		if userName == "" {
			userName = strings.TrimSpace(item.Name)
		}
		return userID, userName
	}
	return "", ""
}

func (h *Handler) resolveCSGClawParticipantMessageRequest(req im.CreateMessageRequest) im.CreateMessageRequest {
	req.SenderID = h.resolveCSGClawParticipantUserID(req.SenderID)
	// Remote Scion members have no local participant bridge. The room
	// handler resolves these IDs against its current remote membership.
	if !strings.HasPrefix(req.MentionID, scionChatUserPrefix) && !strings.HasPrefix(req.MentionID, "scion_remote:") {
		req.MentionID = h.resolveCSGClawParticipantUserID(req.MentionID)
	}
	return req
}

func (h *Handler) resolveCSGClawParticipantUserIDs(ids []string) []string {
	if len(ids) == 0 {
		return nil
	}
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if resolved := h.resolveCSGClawParticipantUserID(id); resolved != "" {
			out = append(out, resolved)
		}
	}
	return out
}

func (h *Handler) resolveCSGClawParticipantUserID(id string) string {
	id = strings.TrimSpace(id)
	if id == "" || h == nil || h.participant == nil {
		return csgclawParticipantIDFromAny(id)
	}
	item, ok := h.participant.Get(participant.ChannelCSGClaw, id)
	if ok {
		if participantID := strings.TrimSpace(item.ID); participantID != "" {
			return participantID
		}
		return csgclawParticipantIDFromAny(id)
	}
	for _, candidate := range h.participant.List(participant.ListOptions{Channel: participant.ChannelCSGClaw}) {
		if !participantMatchesIdentity(candidate, id) {
			continue
		}
		if participantID := strings.TrimSpace(candidate.ID); participantID != "" {
			return participantID
		}
	}
	return csgclawParticipantIDFromAny(id)
}

func (h *Handler) resolveCSGClawLocalUserID(id string) string {
	id = strings.TrimSpace(id)
	if id == "" {
		return ""
	}
	if h != nil && h.im != nil {
		if user, ok := h.im.User(id); ok {
			return strings.TrimSpace(user.ID)
		}
	}
	switch id {
	case "admin", "u-admin", "pt-admin":
		return im.AdminUserID
	case "manager", "u-manager", "pt-manager", agent.ManagerUserID:
		return im.ManagerUserID
	}
	if strings.HasPrefix(id, "user-") {
		return id
	}
	suffix := localIdentitySuffix(id)
	if suffix == "" {
		return ""
	}
	return "user-" + suffix
}

func csgclawParticipantIDFromAny(id string) string {
	id = strings.TrimSpace(id)
	switch id {
	case "":
		return ""
	case "admin", "u-admin", "user-admin", "pt-admin":
		return "pt-admin"
	case "manager", "u-manager", "user-manager", "pt-manager", agent.ManagerUserID:
		return agent.ManagerParticipantID
	}
	if strings.HasPrefix(id, "pt-") {
		return id
	}
	suffix := localIdentitySuffix(id)
	if suffix == "" {
		return ""
	}
	return "pt-" + suffix
}

func presentAgent(item agent.Agent) agentResponse {
	av := agent.RedactedProfileViewForAgent(item)
	if strings.TrimSpace(av.Name) == strings.TrimSpace(item.Name) {
		av.Name = ""
	}
	if strings.TrimSpace(av.Description) == strings.TrimSpace(item.Description) {
		av.Description = ""
	}
	runtimeOptions := item.RuntimeOptions
	if runtimeOptions == nil {
		runtimeOptions = map[string]any{}
	}
	profile := profileResponseFromAgentView(av)
	runtimeCfg := item.RuntimeConfig()
	return agentResponse{
		CreatedBy: item.CreatedBy, NamedBy: item.NamedBy,
		ArchivedAt:   item.ArchivedAt,
		ArchivedBy:   item.ArchivedBy,
		ID:           item.ID,
		Name:         item.Name,
		DisplayName:  item.DisplayName,
		Description:  item.Description,
		Instructions: item.Instructions,
		Runtime: apitypes.AgentRuntime{
			Name:           runtimeCfg.Name,
			SandboxEnabled: runtimeCfg.Sandboxed,
			State:          item.Status,
			Availability:   runtimeAvailabilityResponse(item.Availability),
			StartupPending: item.StartupPending,
			SandboxID:      item.BoxID,
			Options:        runtimeOptions,
		},
		RuntimeID:        item.RuntimeID,
		RuntimeKind:      runtimeCfg.Kind(),
		RuntimeName:      runtimeCfg.Name,
		SandboxEnabled:   runtimeCfg.Sandboxed,
		Image:            item.Image,
		Avatar:           item.Avatar,
		BoxID:            item.BoxID,
		Role:             item.Role,
		Status:           item.Status,
		CreatedAt:        item.CreatedAt,
		UpdatedAt:        item.UpdatedAt,
		Profile:          item.Profile,
		RuntimeOptions:   runtimeOptions,
		MCPServers:       sanitizeMCPServersResponse(item.MCPServers),
		ProfileConfig:    profile,
		AgentProfile:     av,
		ProfileComplete:  item.ProfileComplete,
		DetectionResults: append([]agent.ProfileDetectionResult(nil), item.DetectionResults...),
	}
}

func runtimeAvailabilityResponse(value *agent.RuntimeAvailability) *apitypes.RuntimeAvailability {
	if value == nil {
		return nil
	}
	out := &apitypes.RuntimeAvailability{
		State:  string(value.State),
		Reason: value.Reason,
	}
	if !value.CheckedAt.IsZero() {
		checkedAt := value.CheckedAt.UTC()
		out.CheckedAt = &checkedAt
	}
	if !value.ExpiresAt.IsZero() {
		expiresAt := value.ExpiresAt.UTC()
		out.ExpiresAt = &expiresAt
	}
	return out
}

func sanitizeMCPServersResponse(servers map[string]any) map[string]any {
	servers = utils.CloneAnyMap(servers)
	if len(servers) == 0 {
		return nil
	}
	sanitizedServers := make(map[string]any, len(servers))
	for name, rawServer := range servers {
		server, ok := rawServer.(map[string]any)
		if !ok {
			sanitizedServers[name] = rawServer
			continue
		}
		server = utils.CloneAnyMap(server)
		if env, ok := sanitizeMCPSecretValues(server["env"]); ok {
			server = utils.OverlayAnyMap(server, map[string]any{
				"env": env,
			})
		}
		if headers, ok := sanitizeMCPSecretValues(server["headers"]); ok {
			server = utils.OverlayAnyMap(server, map[string]any{
				"headers": headers,
			})
		}
		sanitizedServers[name] = server
	}
	return sanitizedServers
}

func sanitizeMCPSecretValues(raw any) (map[string]any, bool) {
	var keys []string
	switch values := raw.(type) {
	case map[string]any:
		keys = make([]string, 0, len(values))
		for key := range values {
			keys = append(keys, key)
		}
	case map[string]string:
		keys = make([]string, 0, len(values))
		for key := range values {
			keys = append(keys, key)
		}
	default:
		return nil, false
	}
	if len(keys) == 0 {
		return nil, true
	}
	out := make(map[string]any, len(keys))
	for _, key := range keys {
		out[key] = participant.RedactedSecretValue
	}
	return out, true
}

func profileResponseFromAgentView(view agent.AgentProfileView) apitypes.AgentProfile {
	return apitypes.AgentProfile{
		ImageGeneration:      modelprovider.CloneImageGeneration(view.ImageGeneration),
		VideoGeneration:      modelprovider.CloneVideoGeneration(view.VideoGeneration),
		SpeechRecognition:    modelprovider.CloneSpeechRecognition(view.SpeechRecognition),
		ModelProviderID:      view.ModelProviderID,
		APIProtocol:          view.APIProtocol,
		BaseURL:              view.BaseURL,
		APIKeySet:            view.APIKeySet,
		APIKeyPreview:        view.APIKeyPreview,
		Headers:              view.Headers,
		ModelID:              view.ModelID,
		AutoProfile:          view.AutoProfile,
		ReasoningEffort:      view.ReasoningEffort,
		EnableFastMode:       view.EnableFastMode,
		RequestOptions:       view.RequestOptions,
		Env:                  view.Env,
		EnvRestartRequired:   view.EnvRestartRequired,
		ImageUpgradeRequired: view.ImageUpgradeRequired,
		DetectionResults:     profileDetectionResultsFromAgent(view.DetectionResults),
	}
}

func profileDetectionResultsFromAgent(items []agent.ProfileDetectionResult) []apitypes.ProfileDetectionResult {
	if len(items) == 0 {
		return nil
	}
	out := make([]apitypes.ProfileDetectionResult, 0, len(items))
	for _, item := range items {
		out = append(out, apitypes.ProfileDetectionResult{
			Provider: item.Provider,
			Status:   item.Status,
			ModelID:  item.ModelID,
			Error:    item.Error,
		})
	}
	return out
}

func presentEvent(evt im.Event) imEventResponse {
	return imEventResponse{
		AttachmentID:     evt.AttachmentID,
		MessageOperation: evt.MessageOperation,
		Type:             evt.Type,
		RoomID:           evt.RoomID,
		TeamID:           evt.TeamID,
		Room:             evt.Room,
		User:             evt.User,
		Message:          evt.Message,
		Participant:      evt.Participant,
		Team:             evt.Team,
		Thread:           evt.Thread,
		Sender:           evt.Sender,
		Upgrade:          evt.Upgrade,
	}
}

func (r createMessageRequest) toServiceRequest() (im.CreateMessageRequest, error) {
	roomID := strings.TrimSpace(r.RoomID)
	if roomID == "" {
		return im.CreateMessageRequest{}, im.ErrRoomIDRequired
	}

	return im.CreateMessageRequest{
		RoomID:          roomID,
		ClientMessageID: strings.TrimSpace(r.ClientMessageID),
		SenderID:        r.SenderID,
		Content:         r.Content,
		Locale:          r.Locale,
		MentionID:       r.MentionID,
		Metadata:        r.Metadata,
		RelatesTo:       r.RelatesTo,
		Attachments:     r.Attachments,
	}, nil
}

func (r addRoomMembersRequest) toServiceRequest() (im.AddRoomMembersRequest, error) {
	roomID := strings.TrimSpace(r.RoomID)
	if roomID == "" {
		return im.AddRoomMembersRequest{}, im.ErrRoomIDRequired
	}

	return im.AddRoomMembersRequest{
		RoomID:    roomID,
		InviterID: r.InviterID,
		UserIDs:   r.UserIDs,
		Locale:    r.Locale,
	}, nil
}

func (h *Handler) reloadIM() error {
	if h == nil || h.im == nil {
		return nil
	}
	return h.im.Reload()
}

func (h *Handler) publishMessageCreated(conversationID, senderID string, message im.Message) {
	h.publishMessageCreatedEvent(conversationID, senderID, message, false)
}

func (h *Handler) publishMessageCreatedEvent(conversationID, senderID string, message im.Message, skipParticipantRouting bool) {
	if h.imBus == nil {
		return
	}
	sender, ok := h.im.User(senderID)
	if !ok {
		return
	}
	messageCopy := message
	senderCopy := sender
	h.imBus.Publish(im.Event{
		Type:                   im.EventTypeMessageCreated,
		RoomID:                 conversationID,
		Message:                &messageCopy,
		Sender:                 &senderCopy,
		SkipParticipantRouting: skipParticipantRouting,
	})
}

func (h *Handler) handleTeamRoomCommand(ctx context.Context, roomID string, senderID string, content string) {
	if h == nil || h.teamSvc == nil {
		return
	}
	if h.im != nil {
		if room, ok := h.im.RoomHeader(roomID); ok && room.IsOnDemand() {
			return
		}
	}
	adapter, ok := h.teamAdapterForChannel(team.DefaultExecutionChannel)
	if !ok {
		return
	}
	parser := team.NewCommandParser(h.teamSvc, adapter, func(id string) bool {
		id = strings.TrimSpace(id)
		if id == "" {
			return false
		}
		if strings.HasPrefix(strings.ToLower(id), "bot-") {
			return false
		}
		return !h.isAgentSender(id)
	})
	parser.HandleMessage(ctx, team.DefaultExecutionChannel, roomID, senderID, content)
}

func (h *Handler) publishThreadUpdated(roomID string, message im.Message) {
	if h.imBus == nil || h.im == nil || message.RelatesTo == nil || strings.TrimSpace(message.RelatesTo.RelType) != im.RelationTypeThread {
		return
	}
	thread, err := h.im.GetThread(roomID, message.RelatesTo.EventID)
	if err != nil {
		return
	}
	h.publishThreadEvent(im.EventTypeThreadUpdated, thread)
}

func (h *Handler) publishThreadEvent(eventType string, thread im.ThreadView) {
	if h.imBus == nil {
		return
	}
	threadCopy := thread
	h.imBus.Publish(im.Event{
		Type:   eventType,
		RoomID: thread.RoomID,
		Thread: &threadCopy,
	})
}

func (h *Handler) publishRoomEvent(eventType string, room im.Room) {
	if h.imBus == nil {
		return
	}
	roomCopy := room
	h.imBus.Publish(im.Event{
		Type:   eventType,
		RoomID: room.ID,
		Room:   &roomCopy,
	})
}

func (h *Handler) publishRoomDeleted(roomID string) {
	if h.imBus == nil {
		return
	}
	h.imBus.Publish(im.Event{
		Type:   im.EventTypeRoomDeleted,
		RoomID: strings.TrimSpace(roomID),
	})
}

func (h *Handler) publishUserEvent(eventType string, user im.User) {
	if h.imBus == nil {
		return
	}
	userCopy := user
	h.imBus.Publish(im.Event{
		Type: eventType,
		User: &userCopy,
	})
}

func (h *Handler) publishParticipantEvent(eventType string, item apitypes.Participant) {
	if h.imBus == nil {
		return
	}
	participantCopy := item
	h.imBus.Publish(im.Event{
		Type:        eventType,
		Participant: &participantCopy,
	})
}

func (h *Handler) publishTeamEvent(eventType string, item apitypes.Team) {
	if h.imBus == nil {
		return
	}
	teamCopy := item
	h.imBus.Publish(im.Event{
		Type:   eventType,
		TeamID: item.ID,
		Team:   &teamCopy,
	})
}
