package agents

import (
	skill "csgclaw/internal/skill/state"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"time"

	"csgclaw/internal/config"
	"csgclaw/internal/jsonfile"
	"csgclaw/internal/localstore"
	agentruntime "csgclaw/internal/runtime"
	"csgclaw/internal/sandbox"
	"csgclaw/internal/utils"
)

type persistedState struct {
	CreationDefaults *CreationModelDefaults   `json:"creation_defaults,omitempty"`
	ProfileDefaults  AgentProfile             `json:"profile_defaults,omitempty"`
	DetectionResults []ProfileDetectionResult `json:"detection_results,omitempty"`
	Agents           []persistedAgent         `json:"agents"`
	Runtimes         []RuntimeRecord          `json:"runtimes,omitempty"`
	Workers          []legacyWorker           `json:"workers,omitempty"`
}

type rootAgentsState struct {
	CreationDefaults *CreationModelDefaults   `json:"creation_defaults,omitempty"`
	ProfileDefaults  AgentProfile             `json:"model_defaults,omitempty"`
	DetectionResults []ProfileDetectionResult `json:"detection_results,omitempty"`
	Items            []persistedAgent         `json:"items"`
}

func (s *rootAgentsState) UnmarshalJSON(data []byte) error {
	type rootAgentsStateJSON struct {
		CreationDefaults *CreationModelDefaults   `json:"creation_defaults,omitempty"`
		ModelDefaults    AgentProfile             `json:"model_defaults,omitempty"`
		ProfileDefaults  AgentProfile             `json:"profile_defaults,omitempty"`
		DetectionResults []ProfileDetectionResult `json:"detection_results,omitempty"`
		Items            []persistedAgent         `json:"items"`
	}
	var decoded rootAgentsStateJSON
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	defaults := decoded.ModelDefaults
	if profileEmpty(defaults) {
		defaults = decoded.ProfileDefaults
	}
	*s = rootAgentsState{
		CreationDefaults: cloneCreationDefaults(decoded.CreationDefaults),
		ProfileDefaults:  cloneProfile(defaults),
		DetectionResults: append([]ProfileDetectionResult(nil), decoded.DetectionResults...),
		Items:            decoded.Items,
	}
	return nil
}

func (s persistedState) isObject() bool {
	return s.CreationDefaults != nil || s.Agents != nil || s.Runtimes != nil || s.Workers != nil || s.ProfileDefaults.Provider != "" || len(s.DetectionResults) > 0
}

type legacyWorker struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Description string    `json:"description,omitempty"`
	Status      string    `json:"status"`
	CreatedAt   time.Time `json:"created_at"`
	ModelID     string    `json:"model_id,omitempty"`
}

type persistedAgent struct {
	CredentialMigration  *agentruntime.CredentialMigration `json:"credential_migration,omitempty"`
	TemplateWorkspaceDir string                            `json:"template_workspace_dir,omitempty"`

	WorkspaceSource    templateWorkspaceSource    `json:"template_workspace_source,omitempty"`
	SourceTemplateRef  string                     `json:"source_template_ref,omitempty"`
	CreatedBy          string                     `json:"created_by,omitempty"`
	NamedBy            string                     `json:"named_by,omitempty"`
	SkillStates        map[string]skill.State     `json:"skill_states,omitempty"`
	ID                 string                     `json:"id"`
	Name               string                     `json:"name"`
	DisplayName        string                     `json:"display_name,omitempty"`
	Description        string                     `json:"description,omitempty"`
	Instructions       string                     `json:"instructions,omitempty"`
	RuntimeID          string                     `json:"runtime_id,omitempty"`
	RuntimeKind        string                     `json:"runtime_kind,omitempty"`
	Image              string                     `json:"image,omitempty"`
	Avatar             string                     `json:"avatar,omitempty"`
	BoxID              string                     `json:"box_id,omitempty"`
	Runtime            *RuntimeRecord             `json:"runtime,omitempty"`
	RuntimeOptions     map[string]any             `json:"-"`
	MCPServers         map[string]any             `json:"-"`
	RuntimeCredentials map[string]string          `json:"-"`
	RuntimeInitShell   string                     `json:"-"`
	Role               string                     `json:"role"`
	Status             string                     `json:"status,omitempty"`
	DesiredState       string                     `json:"desired_state,omitempty"`
	ArchivedAt         *time.Time                 `json:"archived_at,omitempty"`
	ArchivedBy         string                     `json:"archived_by,omitempty"`
	CreatedAt          time.Time                  `json:"created_at"`
	UpdatedAt          time.Time                  `json:"updated_at,omitempty"`
	Profile            AgentProfile               `json:"model_config,omitempty"`
	ProfileSelector    string                     `json:"-"`
	Provider           string                     `json:"provider,omitempty"`
	ModelID            string                     `json:"model_id,omitempty"`
	ReasoningEffort    string                     `json:"reasoning_effort,omitempty"`
	AgentProfile       AgentProfile               `json:"agent_profile,omitempty"`
	ProfileComplete    bool                       `json:"profile_complete"`
	DetectionResults   []ProfileDetectionResult   `json:"detection_results,omitempty"`
	RuntimeExtensions  map[string]json.RawMessage `json:"-"`
}

func (a persistedAgent) MarshalJSON() ([]byte, error) {
	runtime := a.Runtime
	if runtime == nil {
		legacyRuntime := RuntimeRecord{
			ID:        normalizeRuntimeID(a.RuntimeID, a.ID),
			Kind:      strings.TrimSpace(a.RuntimeKind),
			State:     agentruntime.State(strings.TrimSpace(a.Status)),
			SandboxID: strings.TrimSpace(a.BoxID),
			Options:   utils.CloneAnyMap(a.RuntimeOptions),
			CreatedAt: a.CreatedAt,
		}
		runtime = compactPersistedRuntime(legacyRuntime, a.RuntimeOptions)
	}
	profile := a.Profile
	if profileEmpty(profile) {
		profile = compactPersistedProfile(a.AgentProfile)
	}
	out := map[string]any{
		"created_by": a.CreatedBy, "named_by": a.NamedBy,
		"id":         a.ID,
		"name":       a.Name,
		"role":       a.Role,
		"created_at": a.CreatedAt,
	}
	if a.CredentialMigration != nil {
		out["credential_migration"] = a.CredentialMigration
	}
	if a.TemplateWorkspaceDir != "" {
		out["template_workspace_dir"] = a.TemplateWorkspaceDir
	}
	if a.WorkspaceSource != "" {
		out["template_workspace_source"] = a.WorkspaceSource
	}
	if a.SourceTemplateRef != "" {
		out["source_template_ref"] = a.SourceTemplateRef
	}
	if a.DisplayName != "" {
		out["display_name"] = a.DisplayName
	}
	if strings.TrimSpace(a.Description) != "" {
		out["description"] = a.Description
	}
	if strings.TrimSpace(a.Instructions) != "" {
		out["instructions"] = a.Instructions
	}
	if strings.TrimSpace(a.Image) != "" {
		out["image"] = a.Image
	}
	if !a.UpdatedAt.IsZero() {
		out["updated_at"] = a.UpdatedAt
	}
	if runtime != nil && !runtimeRecordEmpty(*runtime) {
		out["runtime"] = runtime
	}
	if !profileEmpty(profile) {
		out["model_config"] = profile
	}
	if len(a.SkillStates) > 0 {
		out["skill_states"] = a.SkillStates
	}
	if a.MCPServers != nil {
		out["mcpServers"] = a.MCPServers
	}
	if a.RuntimeCredentials != nil {
		out["runtime_credentials"] = a.RuntimeCredentials
	}
	if a.RuntimeInitShell != "" {
		out["runtime_init_shell"] = a.RuntimeInitShell
	}
	if len(a.DetectionResults) > 0 {
		out["detection_results"] = a.DetectionResults
	}
	if a.ArchivedAt != nil {
		out["archived_at"] = a.ArchivedAt
		if a.ArchivedBy != "" {
			out["archived_by"] = a.ArchivedBy
		}
	}
	if strings.TrimSpace(a.DesiredState) != "" {
		out["desired_state"] = a.DesiredState
	}
	if len(a.RuntimeExtensions) > 0 {
		out["runtime_extensions"] = a.RuntimeExtensions
	}
	return json.Marshal(out)
}

func (a *persistedAgent) UnmarshalJSON(data []byte) error {
	type persistedAgentAlias persistedAgent
	type persistedAgentJSON struct {
		persistedAgentAlias
		ModelConfig        json.RawMessage            `json:"model_config"`
		Profile            json.RawMessage            `json:"profile"`
		RuntimeOptions     map[string]any             `json:"runtime_options"`
		MCPServers         map[string]any             `json:"mcpServers"`
		RuntimeCredentials map[string]string          `json:"runtime_credentials"`
		RuntimeInitShell   string                     `json:"runtime_init_shell"`
		RuntimeExtensions  map[string]json.RawMessage `json:"runtime_extensions"`
	}
	var decoded persistedAgentJSON
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	*a = persistedAgent(decoded.persistedAgentAlias)
	a.RuntimeOptions = utils.CloneAnyMap(decoded.RuntimeOptions)
	a.MCPServers = cloneMCPServers(decoded.MCPServers)
	a.RuntimeCredentials = cloneStringMap(decoded.RuntimeCredentials)
	a.RuntimeInitShell = decoded.RuntimeInitShell
	a.RuntimeExtensions = cloneRawMessages(decoded.RuntimeExtensions)
	profilePayload := decoded.ModelConfig
	if len(profilePayload) == 0 || string(profilePayload) == "null" {
		profilePayload = decoded.Profile
	}
	if len(profilePayload) > 0 && string(profilePayload) != "null" {
		var profile AgentProfile
		if err := json.Unmarshal(profilePayload, &profile); err == nil {
			a.Profile = profile
		} else {
			var selector string
			if err := json.Unmarshal(profilePayload, &selector); err == nil {
				a.ProfileSelector = strings.TrimSpace(selector)
			} else {
				return fmt.Errorf("decode agent profile: %w", err)
			}
		}
	}
	if a.Runtime != nil && len(a.Runtime.Options) > 0 && len(a.RuntimeOptions) == 0 {
		a.RuntimeOptions = utils.CloneAnyMap(a.Runtime.Options)
	}
	return nil
}

func runtimeRecordEmpty(rt RuntimeRecord) bool {
	return strings.TrimSpace(rt.ID) == "" &&
		strings.TrimSpace(rt.Kind) == "" &&
		strings.TrimSpace(string(rt.State)) == "" &&
		len(rt.AgentIDs) == 0 &&
		strings.TrimSpace(rt.SandboxID) == "" &&
		len(rt.Options) == 0 &&
		rt.CreatedAt.IsZero()
}

func newPersistedAgent(a Agent) persistedAgent {
	ap := cloneProfile(a.AgentProfile)
	if strings.TrimSpace(ap.Name) == strings.TrimSpace(a.Name) {
		ap.Name = ""
	}
	if strings.TrimSpace(ap.Description) == strings.TrimSpace(a.Description) {
		ap.Description = ""
	}
	pol := agentruntime.RuntimeOptionsPolicyForKind(a.RuntimeKind)
	var topRX map[string]any
	if len(a.RuntimeOptions) > 0 {
		topRX = utils.CloneAnyMap(a.RuntimeOptions)
	}
	ap.BaseURL, ap.ModelID = pol.StripProfileLLMFields(a.RuntimeKind, ap.BaseURL, ap.ModelID)
	ap = compactPersistedProfile(ap)
	updatedAt := a.UpdatedAt.UTC()
	if updatedAt.IsZero() {
		updatedAt = a.CreatedAt.UTC()
	}
	return persistedAgent{
		CreatedBy: a.CreatedBy, NamedBy: a.NamedBy, SourceTemplateRef: a.SourceTemplateRef,
		WorkspaceSource:      a.workspaceSource,
		TemplateWorkspaceDir: a.templateWorkspaceDir,
		CredentialMigration:  a.credentialMigration,

		ID:                 a.ID,
		Name:               a.Name,
		DisplayName:        a.DisplayName,
		Description:        a.Description,
		Instructions:       a.Instructions,
		Image:              a.Image,
		Runtime:            compactPersistedRuntime(runtimeRecordForAgent(a), topRX),
		RuntimeOptions:     topRX,
		SkillStates:        maps.Clone(a.SkillStates),
		MCPServers:         cloneMCPServers(a.MCPServers),
		RuntimeCredentials: cloneStringMap(map[string]string(a.runtimeCredentials)),
		RuntimeInitShell:   a.runtimeInitShell,
		Role:               a.Role,
		DesiredState:       a.DesiredState,
		ArchivedAt:         a.ArchivedAt,
		ArchivedBy:         a.ArchivedBy,
		CreatedAt:          a.CreatedAt,
		UpdatedAt:          updatedAt,
		Profile:            ap,
		DetectionResults:   append([]ProfileDetectionResult(nil), a.DetectionResults...),
		RuntimeExtensions:  cloneRawMessages(a.RuntimeExtensions),
	}
}

func (a persistedAgent) toAgent() Agent {
	ap := cloneProfile(a.Profile)
	if profileEmpty(ap) {
		ap = cloneProfile(a.AgentProfile)
	}
	rx := utils.CloneAnyMap(a.RuntimeOptions)
	mcpServers := cloneMCPServers(a.MCPServers)
	if strings.TrimSpace(ap.Name) == "" {
		ap.Name = a.Name
	}
	if strings.TrimSpace(ap.Description) == "" {
		ap.Description = a.Description
	}
	// Backward compatibility for older persisted states: prefer agent_profile,
	// and only fall back to legacy top-level LLM fields while old snapshots may
	// still exist. Remove this fallback after the migration window ends.
	if strings.TrimSpace(ap.Provider) == "" {
		ap.Provider = strings.TrimSpace(a.Provider)
	}
	if strings.TrimSpace(ap.ModelID) == "" {
		ap.ModelID = strings.TrimSpace(a.ModelID)
	}
	if strings.TrimSpace(ap.ReasoningEffort) == "" {
		ap.ReasoningEffort = strings.TrimSpace(a.ReasoningEffort)
	}
	runtimeID := a.RuntimeID
	runtimeKind := a.RuntimeKind
	boxID := a.BoxID
	status := a.Status
	if a.Runtime != nil {
		rt := normalizeRuntimeRecord(*a.Runtime)
		if rt.ID != "" {
			runtimeID = rt.ID
		}
		if runtimeID == "" {
			runtimeID = runtimeIDForAgentID(a.ID)
		}
		if rt.Kind != "" {
			runtimeKind = rt.Kind
		}
		if rt.SandboxID != "" {
			boxID = rt.SandboxID
		}
		if strings.TrimSpace(status) == "" && rt.State != "" {
			status = string(rt.State)
		}
		if len(rx) == 0 && len(rt.Options) > 0 {
			rx = utils.CloneAnyMap(rt.Options)
		}
	}
	runtimeCfg := agentruntime.RuntimeConfigForKind(runtimeKind)
	ag := Agent{
		CreatedBy: a.CreatedBy, NamedBy: a.NamedBy, SourceTemplateRef: a.SourceTemplateRef,
		workspaceSource:      a.WorkspaceSource,
		templateWorkspaceDir: a.TemplateWorkspaceDir,
		credentialMigration:  a.CredentialMigration,

		ID:                a.ID,
		Name:              a.Name,
		DisplayName:       a.DisplayName,
		Description:       a.Description,
		Instructions:      a.Instructions,
		RuntimeID:         runtimeID,
		RuntimeKind:       runtimeKind,
		RuntimeName:       runtimeCfg.Name,
		SandboxEnabled:    runtimeCfg.Sandboxed,
		Image:             a.Image,
		Avatar:            a.Avatar,
		BoxID:             boxID,
		RuntimeOptions:    rx,
		SkillStates:       maps.Clone(a.SkillStates),
		MCPServers:        cloneMCPServers(mcpServers),
		Role:              a.Role,
		Status:            status,
		DesiredState:      a.DesiredState,
		ArchivedAt:        a.ArchivedAt,
		ArchivedBy:        a.ArchivedBy,
		CreatedAt:         a.CreatedAt,
		UpdatedAt:         a.UpdatedAt,
		Profile:           a.ProfileSelector,
		AgentProfile:      ap,
		ProfileComplete:   a.ProfileComplete,
		DetectionResults:  append([]ProfileDetectionResult(nil), a.DetectionResults...),
		RuntimeExtensions: cloneRawMessages(a.RuntimeExtensions),
	}
	if ag.workspaceSource == workspaceFromTemplate && ag.templateWorkspaceDir == "" {
		ag.templateWorkspaceDir = templateWorkspaceDirectory(rx)
	}
	ag.SetRuntimeProvision(a.RuntimeCredentials, a.RuntimeInitShell)
	return ag
}

func profileEmpty(profile AgentProfile) bool {
	return strings.TrimSpace(profile.Name) == "" &&
		strings.TrimSpace(profile.Description) == "" &&
		strings.TrimSpace(profile.Provider) == "" &&
		strings.TrimSpace(profile.ModelProviderID) == "" &&
		strings.TrimSpace(profile.BaseURL) == "" &&
		strings.TrimSpace(profile.APIKey) == "" &&
		len(profile.Headers) == 0 &&
		strings.TrimSpace(profile.ModelID) == "" &&
		strings.TrimSpace(profile.ReasoningEffort) == "" &&
		!profile.EnableFastMode &&
		len(profile.RequestOptions) == 0 &&
		len(profile.Env) == 0 &&
		!profile.EnvRestartRequired &&
		!profile.ImageUpgradeRequired
}

func compactPersistedProfile(profile AgentProfile) AgentProfile {
	out := cloneProfile(profile)
	if strings.TrimSpace(out.ModelProviderID) == "" {
		switch normalizeProfileProvider(out.Provider) {
		case ProviderCSGHubLite:
			out.ModelProviderID = ModelProviderIDCSGHubLite
		case ProviderCSGHub, ProviderOpenCSG:
			out.ModelProviderID = ModelProviderIDOpenCSG
		case ProviderCodex:
			out.ModelProviderID = ModelProviderIDCodex
		case ProviderClaudeCode:
			out.ModelProviderID = ModelProviderIDClaude
		}
	}
	out.Provider = ""
	out.ProfileComplete = false
	return out
}

func compactPersistedProfileDefaults(profile AgentProfile) AgentProfile {
	out := compactPersistedProfile(profile)
	out.Name = ""
	out.Description = ""
	return out
}

func (w legacyWorker) toAgent() Agent {
	return Agent{
		ID:          w.ID,
		Name:        w.Name,
		Description: w.Description,
		RuntimeID:   runtimeIDForAgentID(w.ID),
		RuntimeKind: RuntimeKindCodex,
		Image:       "",
		Role:        RoleWorker,
		Status:      w.Status,
		CreatedAt:   w.CreatedAt,
		AgentProfile: AgentProfile{
			ModelID: w.ModelID,
		},
	}
}

// Reload replaces the snapshot only after the complete persisted state validates.
func (s *Repository) Reload() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	candidate := &Repository{
		state:                     s.state,
		creationDefaults:          cloneCreationDefaults(s.creationDefaults),
		profileDefaults:           cloneProfile(s.profileDefaults),
		normalizeProfileReference: s.normalizeProfileReference,
		provisionedWorkerID:       s.provisionedWorkerID,
	}
	agents, err := candidate.readState()
	if err != nil {
		return err
	}
	s.agents = agents
	s.runtimeRecords = candidate.runtimeRecords
	s.profileDefaults = candidate.profileDefaults
	s.creationDefaults = candidate.creationDefaults
	s.detectionResults = candidate.detectionResults
	if s.runtimeRecords == nil {
		s.runtimeRecords = make(map[string]RuntimeRecord)
	}
	return nil
}

func (s *Repository) readState() (map[string]Agent, error) {
	agents := make(map[string]Agent)
	if s.state == "" {
		return agents, nil
	}

	if root, ok, err := s.readRootAgentsState(); err != nil {
		return nil, err
	} else if ok {
		return s.agentsFromRootState(root)
	}

	data, err := os.ReadFile(s.state)
	if err != nil {
		if os.IsNotExist(err) {
			return agents, nil
		}
		return nil, fmt.Errorf("read agent state: %w", err)
	}
	data = jsonfile.TrimUTF8BOM(data)

	var state persistedState
	if err := json.Unmarshal(data, &state); err == nil && state.isObject() {
		s.creationDefaults = cloneCreationDefaults(state.CreationDefaults)
		if strings.TrimSpace(state.ProfileDefaults.Provider) != "" || strings.TrimSpace(state.ProfileDefaults.ModelID) != "" || strings.TrimSpace(state.ProfileDefaults.BaseURL) != "" {
			s.profileDefaults = profileDefaultsSnapshot(s.catalogReferenceForLoadedProfile(normalizeProfile(state.ProfileDefaults, "", "")))
		}
		s.detectionResults = append([]ProfileDetectionResult(nil), state.DetectionResults...)
		runtimes := make(map[string]RuntimeRecord, len(state.Runtimes))
		for _, rt := range state.Runtimes {
			normalized := normalizeRuntimeRecord(rt)
			if normalized.ID == "" {
				continue
			}
			if normalized.Kind == "" {
				return nil, fmt.Errorf("normalize persisted runtime %q: runtime kind is required", normalized.ID)
			}
			runtimes[normalized.ID] = normalized
		}
		for _, a := range state.Agents {
			raw := a.toAgent()
			if strings.TrimSpace(raw.RuntimeID) == "" {
				raw.RuntimeID = runtimeIDForAgentID(raw.ID)
			}
			if rt, ok := runtimes[raw.RuntimeID]; ok {
				raw = applyRuntimeRecordToAgent(raw, rt)
			}
			normalized, err := s.normalizeLoadedAgent(raw)
			if err != nil {
				return nil, fmt.Errorf("normalize persisted agent %q: %w", strings.TrimSpace(a.ID), err)
			}
			agents[normalized.ID] = normalized
			if _, ok := runtimes[normalized.RuntimeID]; !ok {
				runtimes[normalized.RuntimeID] = runtimeRecordForAgent(normalized)
			}
		}
		for _, w := range state.Workers {
			raw := w.toAgent()
			if strings.TrimSpace(raw.RuntimeID) == "" {
				raw.RuntimeID = runtimeIDForAgentID(raw.ID)
			}
			if rt, ok := runtimes[raw.RuntimeID]; ok {
				raw = applyRuntimeRecordToAgent(raw, rt)
			}
			normalized, err := s.normalizeLoadedAgent(raw)
			if err != nil {
				return nil, fmt.Errorf("normalize legacy worker %q: %w", strings.TrimSpace(w.ID), err)
			}
			agents[normalized.ID] = normalized
			if _, ok := runtimes[normalized.RuntimeID]; !ok {
				runtimes[normalized.RuntimeID] = runtimeRecordForAgent(normalized)
			}
		}
		s.runtimeRecords = runtimes
		return agents, nil
	}
	if looksLikeJSONObject(data) {
		s.runtimeRecords = map[string]RuntimeRecord{}
		return agents, nil
	}

	var decoded []Agent
	if err := json.Unmarshal(data, &decoded); err != nil {
		return nil, fmt.Errorf("decode agent state: %w", err)
	}
	for _, a := range decoded {
		normalized, err := s.normalizeLoadedAgent(a)
		if err != nil {
			return nil, fmt.Errorf("normalize state agent %q: %w", strings.TrimSpace(a.ID), err)
		}
		agents[normalized.ID] = normalized
	}
	runtimes := make(map[string]RuntimeRecord, len(agents))
	for _, a := range agents {
		runtimes[a.RuntimeID] = runtimeRecordForAgent(a)
	}
	s.runtimeRecords = runtimes
	return agents, nil
}

func looksLikeJSONObject(data []byte) bool {
	var raw map[string]json.RawMessage
	return json.Unmarshal(data, &raw) == nil && raw != nil
}

func (s *Repository) readRootAgentsState() (rootAgentsState, bool, error) {
	if !s.stateLooksLikeRootState() {
		return rootAgentsState{}, false, nil
	}
	var root rootAgentsState
	ok, err := localstore.ReadSection(s.state, "agents", &root)
	if err != nil {
		return rootAgentsState{}, false, err
	}
	return root, ok, nil
}

func (s *Repository) agentsFromRootState(root rootAgentsState) (map[string]Agent, error) {
	s.creationDefaults = cloneCreationDefaults(root.CreationDefaults)
	agents := make(map[string]Agent)
	if strings.TrimSpace(root.ProfileDefaults.Provider) != "" ||
		strings.TrimSpace(root.ProfileDefaults.ModelProviderID) != "" ||
		strings.TrimSpace(root.ProfileDefaults.ModelID) != "" ||
		strings.TrimSpace(root.ProfileDefaults.BaseURL) != "" {
		s.profileDefaults = profileDefaultsSnapshot(s.catalogReferenceForLoadedProfile(normalizeProfile(root.ProfileDefaults, "", "")))
	}
	s.detectionResults = append([]ProfileDetectionResult(nil), root.DetectionResults...)
	runtimes := make(map[string]RuntimeRecord, len(root.Items))
	for _, a := range root.Items {
		if a.Runtime != nil {
			rt := normalizeRuntimeRecord(*a.Runtime)
			if rt.ID != "" {
				runtimes[rt.ID] = rt
			}
		}
		raw := a.toAgent()
		if strings.TrimSpace(raw.RuntimeID) == "" {
			raw.RuntimeID = runtimeIDForAgentID(raw.ID)
		}
		if rt, ok := runtimes[raw.RuntimeID]; ok {
			raw = applyRuntimeRecordToAgent(raw, rt)
		}
		normalized, err := s.normalizeLoadedAgent(raw)
		if err != nil {
			return nil, fmt.Errorf("normalize persisted agent %q: %w", strings.TrimSpace(a.ID), err)
		}
		agents[normalized.ID] = normalized
		if _, ok := runtimes[normalized.RuntimeID]; !ok {
			runtimes[normalized.RuntimeID] = runtimeRecordForAgent(normalized)
		}
	}
	s.runtimeRecords = runtimes
	return agents, nil
}

func (s *Repository) saveLocked() error {
	if s.state == "" {
		return nil
	}

	if s.shouldWriteRootAgentsState() {
		return localstore.WriteSection(s.state, "agents", s.rootAgentsStateLocked())
	}

	data, err := json.MarshalIndent(persistedState{
		CreationDefaults: cloneCreationDefaults(s.creationDefaults),
		ProfileDefaults:  cloneProfile(s.profileDefaults),
		DetectionResults: append([]ProfileDetectionResult(nil), s.detectionResults...),
		Agents:           persistedAgentsFromMap(s.agents),
		Runtimes:         sortedRuntimeRecordsFromMap(s.runtimeRecords),
	}, "", "  ")
	if err != nil {
		return fmt.Errorf("encode agent state: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(s.state), 0o755); err != nil {
		return fmt.Errorf("create state dir: %w", err)
	}
	if err := os.WriteFile(s.state, append(data, '\n'), 0o600); err != nil {
		return fmt.Errorf("write agent state: %w", err)
	}
	return nil
}

func (s *Repository) rootAgentsStateLocked() rootAgentsState {
	items := persistedAgentsFromMap(s.agents)
	for i := range items {
		runtimeID := runtimeIDForAgentID(items[i].ID)
		if runtimeID == "" {
			runtimeID = strings.TrimSpace(items[i].RuntimeID)
		}
		if rt, ok := s.runtimeRecords[runtimeID]; ok {
			normalized := normalizeRuntimeRecord(rt)
			items[i].Runtime = compactPersistedRuntime(normalized, items[i].RuntimeOptions)
		} else {
			normalized := runtimeRecordForAgent(items[i].toAgent())
			items[i].Runtime = compactPersistedRuntime(normalized, items[i].RuntimeOptions)
		}
	}
	return rootAgentsState{
		CreationDefaults: cloneCreationDefaults(s.creationDefaults),
		ProfileDefaults:  compactPersistedProfileDefaults(s.catalogReferenceForLoadedProfile(s.profileDefaults)),
		DetectionResults: append([]ProfileDetectionResult(nil), s.detectionResults...),
		Items:            items,
	}
}

func compactPersistedRuntime(rt RuntimeRecord, options map[string]any) *RuntimeRecord {
	rt = normalizeRuntimeRecord(rt)
	if len(options) > 0 {
		rt.Options = utils.CloneAnyMap(options)
	}
	rt.ID = ""
	rt.AgentIDs = nil
	rt.CreatedAt = time.Time{}
	return &rt
}

func (s *Repository) shouldWriteRootAgentsState() bool {
	if strings.TrimSpace(s.state) == "" {
		return false
	}
	if s.stateIsDefaultRootStatePath() {
		return true
	}
	return rootSectionExists(s.state, "agents")
}

func (s *Repository) stateLooksLikeRootState() bool {
	if strings.TrimSpace(s.state) == "" {
		return false
	}
	return rootSectionExists(s.state, "agents")
}

func (s *Repository) stateIsDefaultRootStatePath() bool {
	path := strings.TrimSpace(s.state)
	return filepath.Base(path) == config.StateFileName && filepath.Base(filepath.Dir(path)) == config.AppDirName
}

func applyRuntimeRecordToAgent(a Agent, rt RuntimeRecord) Agent {
	rt = normalizeRuntimeRecord(rt)
	if strings.TrimSpace(rt.ID) != "" {
		a.RuntimeID = rt.ID
	}
	if strings.TrimSpace(a.RuntimeID) == "" {
		a.RuntimeID = runtimeIDForAgentID(a.ID)
	}
	if strings.TrimSpace(rt.Kind) != "" {
		a.RuntimeKind = rt.Kind
	}
	if strings.TrimSpace(rt.SandboxID) != "" {
		a.BoxID = rt.SandboxID
	}
	if strings.TrimSpace(a.Status) == "" && rt.State != "" {
		a.Status = string(rt.State)
	}
	if len(a.RuntimeOptions) == 0 && len(rt.Options) > 0 {
		a.RuntimeOptions = utils.CloneAnyMap(rt.Options)
	}
	return a
}

func rootSectionExists(path, section string) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(jsonfile.TrimUTF8BOM(data), &raw); err != nil {
		return false
	}
	value, ok := raw[section]
	if !ok || len(value) == 0 {
		return false
	}
	var probe map[string]any
	return json.Unmarshal(value, &probe) == nil
}

func (s *Repository) normalizeLoadedAgent(a Agent) (Agent, error) {
	a = *cloneAgent(&a)
	a.ID = canonicalAgentID(a.ID)
	if a.ID == "" {
		return Agent{}, fmt.Errorf("id is required")
	}
	a.Name = strings.TrimSpace(a.Name)
	if a.Name == "" {
		return Agent{}, fmt.Errorf("name is required")
	}
	a.Role = normalizeRole(a.Role)
	if isManagerAgent(a) {
		a.ID = ManagerUserID
		a.Role = RoleManager
		if strings.TrimSpace(a.DesiredState) == "" {
			a.DesiredState = DesiredStateRunning
		}
		if strings.TrimSpace(a.RuntimeID) == "" || strings.TrimSpace(a.RuntimeID) == "rt-u-manager" || strings.TrimSpace(a.RuntimeID) == "rt-manager" {
			a.RuntimeID = runtimeIDForAgentID(ManagerUserID)
		}
	}
	a.RuntimeID = normalizeRuntimeID(a.RuntimeID, a.ID)
	if strings.TrimSpace(a.RuntimeID) == "" {
		a.RuntimeID = runtimeIDForAgentID(a.ID)
	}
	if a.RuntimeKind == "" {
		return Agent{}, fmt.Errorf("runtime_kind is required")
	}
	if isManagerAgent(a) {
		switch {
		case a.ID != ManagerUserID:
			return Agent{}, fmt.Errorf("manager id must be %q", ManagerUserID)
		case a.Role != RoleManager:
			return Agent{}, fmt.Errorf("manager role must be %q", RoleManager)
		}
	}
	// A redeployed sandbox can reuse this worker's state after its Portal model selection changes.
	if model, id, ok := s.provisionedTemplateModel(a.ID, a.SourceTemplateRef); ok && a.AgentProfile.ModelProviderID == "remote" {
		a.AgentProfile.ModelID, a.AgentProfile.AutoProfile = model, id
	}
	a.AgentProfile = normalizeProfile(a.AgentProfile, a.Name, a.Description)
	a.AgentProfile = s.catalogReferenceForLoadedProfile(a.AgentProfile)
	a.AgentProfile = normalizeProfileForAgentRuntime(a.AgentProfile, a.RuntimeOptions, a.Name, a.Description, a.RuntimeKind, nil)
	// A runtime cannot need a profile restart before it has ever been updated:
	// its initial profile was applied as part of creation. Older versions could
	// inherit this flag from model defaults, so repair that persisted state.
	if a.AgentProfile.EnvRestartRequired && !a.CreatedAt.IsZero() && a.CreatedAt.Equal(a.UpdatedAt) {
		a.AgentProfile.EnvRestartRequired = false
	}
	a.ProfileComplete = a.AgentProfile.ProfileComplete
	a.Profile = profileSelector(a.AgentProfile)
	if a.UpdatedAt.IsZero() {
		a.UpdatedAt = a.CreatedAt
	}
	if strings.TrimSpace(a.Status) == "" && strings.TrimSpace(a.BoxID) != "" {
		a.Status = string(sandbox.StateRunning)
	}
	return a, nil
}

func (s *Repository) catalogReferenceForLoadedProfile(profile AgentProfile) AgentProfile {
	if s.normalizeProfileReference != nil {
		return s.normalizeProfileReference(profile)
	}
	return profile
}
