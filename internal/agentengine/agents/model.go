package agents

import (
	"csgclaw/internal/apitypes"
	skill "csgclaw/internal/skill/state"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	agentruntime "csgclaw/internal/runtime"
	hub "csgclaw/internal/template"
	"csgclaw/internal/utils"
)

const (
	RoleAgent   = "agent"
	RoleWorker  = "worker"
	RoleManager = "manager"
)

const StatusRuntimeUnavailable = "runtime_unavailable"

type Agent struct {
	CreatedBy        string                   `json:"created_by,omitempty"`
	NamedBy          string                   `json:"named_by,omitempty"`
	ID               string                   `json:"id"`
	Name             string                   `json:"name"`
	DisplayName      string                   `json:"display_name,omitempty"`
	Description      string                   `json:"description,omitempty"`
	Instructions     string                   `json:"instructions,omitempty"`
	RuntimeID        string                   `json:"runtime_id,omitempty"`
	RuntimeKind      string                   `json:"runtime_kind,omitempty"`
	RuntimeName      string                   `json:"runtime_name,omitempty"`
	SandboxEnabled   bool                     `json:"sandbox_enabled,omitempty"`
	Image            string                   `json:"image,omitempty"`
	Avatar           string                   `json:"avatar,omitempty"`
	BoxID            string                   `json:"box_id,omitempty"`
	RuntimeOptions   map[string]any           `json:"runtime_options,omitempty"`
	SkillStates      map[string]skill.State   `json:"skill_states,omitempty"`
	MCPServers       map[string]any           `json:"mcpServers,omitempty"`
	Role             string                   `json:"role"`
	Status           string                   `json:"status"`
	DesiredState     string                   `json:"-"`
	ArchivedAt       *time.Time               `json:"archived_at,omitempty"`
	ArchivedBy       string                   `json:"archived_by,omitempty"`
	CreatedAt        time.Time                `json:"created_at"`
	UpdatedAt        time.Time                `json:"updated_at,omitempty"`
	Profile          string                   `json:"profile,omitempty"`
	AgentProfile     AgentProfile             `json:"agent_profile,omitempty"`
	ProfileComplete  bool                     `json:"profile_complete"`
	DetectionResults []ProfileDetectionResult `json:"detection_results,omitempty"`
	// Availability is a transient observation of whether a running runtime can
	// accept work. It is deliberately excluded from the persisted agent record:
	// lifecycle state is durable, while readiness may change between probes.
	Availability   *RuntimeAvailability `json:"-"`
	StartupPending bool                 `json:"-"`
	// RuntimeExtensions are opaque Agent Engine resources. The Agent package
	// persists their JSON bytes but never interprets source payloads or Runtime
	// extension semantics.
	RuntimeExtensions map[string]json.RawMessage `json:"-"`

	// SourceTemplateRef records the full template reference used to create the worker.
	SourceTemplateRef    string `json:"-"`
	workspaceSource      templateWorkspaceSource
	templateWorkspaceDir string

	credentialMigration *agentruntime.CredentialMigration
	runtimeCredentials  runtimeCredentials
	runtimeInitShell    string
}

type runtimeCredentials map[string]string

func (runtimeCredentials) String() string { return "[redacted]" }

// String deliberately renders only non-secret identity and lifecycle fields.
func (a Agent) String() string {
	return fmt.Sprintf("Agent{ID:%q Name:%q RuntimeKind:%q RuntimeID:%q Status:%q}", a.ID, a.Name, a.RuntimeKind, a.RuntimeID, a.Status)
}

// RuntimeProvision returns a defensive copy of Runtime-owned provisioning
// state that is intentionally excluded from Agent JSON responses.
func (a Agent) RuntimeProvision() (map[string]string, string) {
	return cloneStringMap(map[string]string(a.runtimeCredentials)), a.runtimeInitShell
}

// SetRuntimeProvision replaces Runtime-owned provisioning state without
// exposing credential values through the Agent JSON representation.
func (a *Agent) SetRuntimeProvision(credentials map[string]string, initShell string) {
	if a == nil {
		return
	}
	a.runtimeCredentials = runtimeCredentials(cloneStringMap(credentials))
	a.runtimeInitShell = initShell
}

// AgentMetadata is the persisted identity and capability metadata for an agent.
// It intentionally excludes live runtime state and credentials.
type AgentMetadata struct {
	ID          string
	Name        string
	Description string
	Role        string
}

func (a Agent) RuntimeConfig() agentruntime.RuntimeConfig {
	if cfg, err := agentruntime.RuntimeConfigFromSelection(a.RuntimeKind, a.RuntimeName, a.SandboxEnabled); err == nil {
		return cfg
	}
	return agentruntime.RuntimeConfig{Name: a.RuntimeName, Sandboxed: a.SandboxEnabled}.Normalized()
}

func (a *Agent) SetRuntimeConfig(cfg agentruntime.RuntimeConfig) {
	if a == nil {
		return
	}
	cfg = cfg.Normalized()
	a.RuntimeName = cfg.Name
	a.SandboxEnabled = cfg.Sandboxed
	a.RuntimeKind = cfg.LegacyKind()
}

type runtimeJSON struct {
	ID             string             `json:"id,omitempty"`
	Kind           string             `json:"kind,omitempty"`
	Name           string             `json:"name,omitempty"`
	SandboxEnabled *bool              `json:"sandbox_enabled,omitempty"`
	State          agentruntime.State `json:"state,omitempty"`
	SandboxID      string             `json:"sandbox_id,omitempty"`
	Options        map[string]any     `json:"options,omitempty"`
}

func (a *Agent) UnmarshalJSON(data []byte) error {
	type agentJSON struct {
		CreatedBy        string                   `json:"created_by,omitempty"`
		NamedBy          string                   `json:"named_by,omitempty"`
		ID               string                   `json:"id"`
		Name             string                   `json:"name"`
		DisplayName      string                   `json:"display_name,omitempty"`
		Description      string                   `json:"description,omitempty"`
		Instructions     string                   `json:"instructions,omitempty"`
		RuntimeID        string                   `json:"runtime_id,omitempty"`
		RuntimeKind      string                   `json:"runtime_kind,omitempty"`
		RuntimeName      string                   `json:"runtime_name,omitempty"`
		SandboxEnabled   *bool                    `json:"sandbox_enabled,omitempty"`
		Runtime          *runtimeJSON             `json:"runtime,omitempty"`
		Image            string                   `json:"image,omitempty"`
		Avatar           string                   `json:"avatar,omitempty"`
		BoxID            string                   `json:"box_id,omitempty"`
		RuntimeOptions   map[string]any           `json:"runtime_options,omitempty"`
		SkillStates      map[string]skill.State   `json:"skill_states,omitempty"`
		MCPServers       map[string]any           `json:"mcpServers,omitempty"`
		Role             string                   `json:"role"`
		Status           string                   `json:"status"`
		DesiredState     string                   `json:"desired_state,omitempty"`
		ArchivedAt       *time.Time               `json:"archived_at,omitempty"`
		ArchivedBy       string                   `json:"archived_by,omitempty"`
		CreatedAt        time.Time                `json:"created_at"`
		UpdatedAt        time.Time                `json:"updated_at,omitempty"`
		ModelConfig      json.RawMessage          `json:"model_config"`
		Profile          json.RawMessage          `json:"profile"`
		AgentProfile     AgentProfile             `json:"agent_profile,omitempty"`
		ProfileComplete  bool                     `json:"profile_complete"`
		DetectionResults []ProfileDetectionResult `json:"detection_results,omitempty"`
	}
	var decoded agentJSON
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	out := Agent{
		CreatedBy: decoded.CreatedBy, NamedBy: decoded.NamedBy,
		ID:               decoded.ID,
		Name:             decoded.Name,
		DisplayName:      decoded.DisplayName,
		Description:      decoded.Description,
		Instructions:     decoded.Instructions,
		RuntimeID:        decoded.RuntimeID,
		RuntimeKind:      decoded.RuntimeKind,
		RuntimeName:      decoded.RuntimeName,
		Image:            decoded.Image,
		Avatar:           decoded.Avatar,
		BoxID:            decoded.BoxID,
		RuntimeOptions:   utils.CloneAnyMap(decoded.RuntimeOptions),
		SkillStates:      maps.Clone(decoded.SkillStates),
		MCPServers:       cloneMCPServers(decoded.MCPServers),
		Role:             decoded.Role,
		Status:           decoded.Status,
		DesiredState:     decoded.DesiredState,
		ArchivedAt:       decoded.ArchivedAt,
		ArchivedBy:       decoded.ArchivedBy,
		CreatedAt:        decoded.CreatedAt,
		UpdatedAt:        decoded.UpdatedAt,
		AgentProfile:     cloneProfile(decoded.AgentProfile),
		ProfileComplete:  decoded.ProfileComplete,
		DetectionResults: append([]ProfileDetectionResult(nil), decoded.DetectionResults...),
	}
	if decoded.SandboxEnabled != nil {
		out.SandboxEnabled = *decoded.SandboxEnabled
	}
	if decoded.Runtime != nil {
		rt := normalizeRuntimeRecord(RuntimeRecord{
			ID:        decoded.Runtime.ID,
			Kind:      decoded.Runtime.Kind,
			State:     decoded.Runtime.State,
			SandboxID: decoded.Runtime.SandboxID,
			Options:   decoded.Runtime.Options,
		})
		if strings.TrimSpace(out.RuntimeID) == "" && strings.TrimSpace(rt.ID) != "" {
			out.RuntimeID = rt.ID
		}
		if strings.TrimSpace(out.RuntimeKind) == "" {
			out.RuntimeKind = rt.Kind
		}
		if strings.TrimSpace(out.BoxID) == "" {
			out.BoxID = rt.SandboxID
		}
		if strings.TrimSpace(out.Status) == "" && rt.State != "" {
			out.Status = string(rt.State)
		}
		if len(out.RuntimeOptions) == 0 && len(rt.Options) > 0 {
			out.RuntimeOptions = utils.CloneAnyMap(rt.Options)
		}
		if strings.TrimSpace(out.RuntimeName) == "" {
			out.RuntimeName = strings.TrimSpace(decoded.Runtime.Name)
		}
		if decoded.Runtime.SandboxEnabled != nil {
			out.SandboxEnabled = *decoded.Runtime.SandboxEnabled
		}
	}
	out.SetRuntimeConfig(out.RuntimeConfig())
	profilePayload := decoded.ModelConfig
	if len(profilePayload) == 0 || string(profilePayload) == "null" {
		profilePayload = decoded.Profile
	}
	if len(profilePayload) > 0 && string(profilePayload) != "null" {
		var profile AgentProfile
		if err := json.Unmarshal(profilePayload, &profile); err == nil {
			out.AgentProfile = profile
			out.Profile = profileSelector(profile)
		} else {
			var selector string
			if err := json.Unmarshal(profilePayload, &selector); err != nil {
				return err
			}
			out.Profile = strings.TrimSpace(selector)
		}
	}
	*a = out
	return nil
}

type CreateAgentSpec struct {
	ID                   string                        `json:"id,omitempty"`
	Name                 string                        `json:"name"`
	Description          string                        `json:"description,omitempty"`
	Instructions         string                        `json:"instructions,omitempty"`
	Skills               []string                      `json:"skills,omitempty"`
	Image                string                        `json:"image,omitempty"`
	Avatar               string                        `json:"-"`
	RuntimeKind          string                        `json:"-"`
	RuntimeName          string                        `json:"runtime_name,omitempty"`
	SandboxEnabled       bool                          `json:"sandbox_enabled,omitempty"`
	FromTemplate         string                        `json:"from_template,omitempty"`
	TemplateInstructions string                        `json:"-"`
	TemplateModelConfig  *apitypes.TemplateModelConfig `json:"-"`
	TemplateMemory       string                        `json:"-"`
	TemplateMemorySet    bool                          `json:"-"`
	Role                 string                        `json:"role,omitempty"`
	Status               string                        `json:"status,omitempty"`
	CreatedAt            time.Time                     `json:"created_at,omitempty"`
	UpdatedAt            time.Time                     `json:"updated_at,omitempty"`
	Profile              string                        `json:"profile,omitempty"`
	RuntimeOptions       map[string]any                `json:"runtime_options,omitempty"`
	MCPServers           map[string]any                `json:"mcpServers,omitempty"`
	MCPServersSet        bool                          `json:"-"`
	RuntimeCredentials   map[string]string             `json:"-"`
	RuntimeInitShell     string                        `json:"-"`
	AgentProfile         AgentProfile                  `json:"agent_profile,omitempty"`

	sourceTemplateRef    string
	workspaceSource      templateWorkspaceSource
	templateWorkspaceDir string
}

func (s CreateAgentSpec) RuntimeConfig() agentruntime.RuntimeConfig {
	if cfg, err := agentruntime.RuntimeConfigFromSelection(s.RuntimeKind, s.RuntimeName, s.SandboxEnabled); err == nil {
		return cfg
	}
	return agentruntime.RuntimeConfig{Name: s.RuntimeName, Sandboxed: s.SandboxEnabled}.Normalized()
}

func (s *CreateAgentSpec) SetRuntimeConfig(cfg agentruntime.RuntimeConfig) {
	if s == nil {
		return
	}
	cfg = cfg.Normalized()
	s.RuntimeName = cfg.Name
	s.SandboxEnabled = cfg.Sandboxed
	s.RuntimeKind = cfg.LegacyKind()
}

func (s CreateAgentSpec) MarshalJSON() ([]byte, error) {
	type createAgentSpecJSON struct {
		ID             string    `json:"id,omitempty"`
		Name           string    `json:"name"`
		Description    string    `json:"description,omitempty"`
		Instructions   string    `json:"instructions,omitempty"`
		Skills         *[]string `json:"skills,omitempty"`
		Image          string    `json:"image,omitempty"`
		RuntimeName    string    `json:"runtime_name,omitempty"`
		SandboxEnabled bool      `json:"sandbox_enabled,omitempty"`
		Runtime        *struct {
			Name           string         `json:"name,omitempty"`
			SandboxEnabled bool           `json:"sandbox_enabled,omitempty"`
			Options        map[string]any `json:"options,omitempty"`
		} `json:"runtime,omitempty"`
		FromTemplate   string          `json:"from_template,omitempty"`
		Role           string          `json:"role,omitempty"`
		Status         string          `json:"status,omitempty"`
		CreatedAt      time.Time       `json:"created_at,omitempty"`
		UpdatedAt      time.Time       `json:"updated_at,omitempty"`
		Profile        string          `json:"profile,omitempty"`
		RuntimeOptions map[string]any  `json:"runtime_options,omitempty"`
		MCPServers     json.RawMessage `json:"mcpServers,omitempty"`
		AgentProfile   AgentProfile    `json:"agent_profile,omitempty"`
	}
	var mcpServers json.RawMessage
	if s.MCPServersSet || s.MCPServers != nil {
		encoded, err := json.Marshal(cloneMCPServers(s.MCPServers))
		if err != nil {
			return nil, err
		}
		mcpServers = encoded
	}
	var skills *[]string
	if s.Skills != nil {
		skills = &s.Skills
	}
	runtimeName := strings.TrimSpace(s.RuntimeName)
	sandboxEnabled := s.SandboxEnabled
	if runtimeName == "" {
		runtimeName = agentruntime.RuntimeConfigForKind(s.RuntimeKind).Name
	}
	if !sandboxEnabled {
		sandboxEnabled = agentruntime.SandboxEnabledForKind(s.RuntimeKind)
	}
	var runtime *struct {
		Name           string         `json:"name,omitempty"`
		SandboxEnabled bool           `json:"sandbox_enabled,omitempty"`
		Options        map[string]any `json:"options,omitempty"`
	}
	if runtimeName != "" || sandboxEnabled || len(s.RuntimeOptions) > 0 {
		runtime = &struct {
			Name           string         `json:"name,omitempty"`
			SandboxEnabled bool           `json:"sandbox_enabled,omitempty"`
			Options        map[string]any `json:"options,omitempty"`
		}{
			Name:           runtimeName,
			SandboxEnabled: sandboxEnabled,
			Options:        utils.CloneAnyMap(s.RuntimeOptions),
		}
	}
	return json.Marshal(createAgentSpecJSON{
		ID:             s.ID,
		Name:           s.Name,
		Description:    s.Description,
		Instructions:   s.Instructions,
		Skills:         skills,
		Image:          s.Image,
		RuntimeName:    runtimeName,
		SandboxEnabled: sandboxEnabled,
		Runtime:        runtime,
		FromTemplate:   s.FromTemplate,
		Role:           s.Role,
		Status:         s.Status,
		CreatedAt:      s.CreatedAt,
		UpdatedAt:      s.UpdatedAt,
		Profile:        s.Profile,
		RuntimeOptions: utils.CloneAnyMap(s.RuntimeOptions),
		MCPServers:     mcpServers,
		AgentProfile:   cloneProfile(s.AgentProfile),
	})
}

func (s *CreateAgentSpec) UnmarshalJSON(data []byte) error {
	type createAgentSpecJSON struct {
		ID             string          `json:"id,omitempty"`
		Name           string          `json:"name"`
		Description    string          `json:"description,omitempty"`
		Instructions   string          `json:"instructions,omitempty"`
		Skills         []string        `json:"skills,omitempty"`
		Image          string          `json:"image,omitempty"`
		Avatar         string          `json:"-"`
		RuntimeName    string          `json:"runtime_name,omitempty"`
		SandboxEnabled *bool           `json:"sandbox_enabled,omitempty"`
		Runtime        *runtimeJSON    `json:"runtime,omitempty"`
		FromTemplate   string          `json:"from_template,omitempty"`
		Role           string          `json:"role,omitempty"`
		Status         string          `json:"status,omitempty"`
		CreatedAt      time.Time       `json:"created_at,omitempty"`
		UpdatedAt      time.Time       `json:"updated_at,omitempty"`
		ModelConfig    json.RawMessage `json:"model_config,omitempty"`
		Profile        json.RawMessage `json:"profile,omitempty"`
		RuntimeOptions map[string]any  `json:"runtime_options,omitempty"`
		MCPServers     map[string]any  `json:"mcpServers,omitempty"`
		AgentProfile   AgentProfile    `json:"agent_profile,omitempty"`
	}
	var decoded createAgentSpecJSON
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	out := CreateAgentSpec{
		ID:             decoded.ID,
		Name:           decoded.Name,
		Description:    decoded.Description,
		Instructions:   decoded.Instructions,
		Skills:         slices.Clone(decoded.Skills),
		Image:          decoded.Image,
		RuntimeName:    decoded.RuntimeName,
		FromTemplate:   decoded.FromTemplate,
		Role:           decoded.Role,
		Status:         decoded.Status,
		CreatedAt:      decoded.CreatedAt,
		UpdatedAt:      decoded.UpdatedAt,
		RuntimeOptions: utils.CloneAnyMap(decoded.RuntimeOptions),
		MCPServers:     cloneMCPServers(decoded.MCPServers),
		AgentProfile:   cloneProfile(decoded.AgentProfile),
	}
	var rawFields map[string]json.RawMessage
	if err := json.Unmarshal(data, &rawFields); err == nil {
		if _, ok := rawFields["mcpServers"]; ok {
			out.MCPServersSet = true
		}
	}
	if decoded.SandboxEnabled != nil {
		out.SandboxEnabled = *decoded.SandboxEnabled
	}
	if decoded.Runtime != nil {
		rt := normalizeRuntimeRecord(RuntimeRecord{
			Kind:      decoded.Runtime.Kind,
			State:     decoded.Runtime.State,
			SandboxID: decoded.Runtime.SandboxID,
			Options:   decoded.Runtime.Options,
		})
		if strings.TrimSpace(out.RuntimeKind) == "" {
			out.RuntimeKind = rt.Kind
		}
		if strings.TrimSpace(out.Status) == "" && rt.State != "" {
			out.Status = string(rt.State)
		}
		if len(out.RuntimeOptions) == 0 && len(rt.Options) > 0 {
			out.RuntimeOptions = utils.CloneAnyMap(rt.Options)
		}
		if strings.TrimSpace(out.RuntimeName) == "" {
			out.RuntimeName = strings.TrimSpace(decoded.Runtime.Name)
		}
		if decoded.Runtime.SandboxEnabled != nil {
			out.SandboxEnabled = *decoded.Runtime.SandboxEnabled
		}
	}
	out.SetRuntimeConfig(out.RuntimeConfig())
	profilePayload := decoded.ModelConfig
	if len(profilePayload) == 0 || string(profilePayload) == "null" {
		profilePayload = decoded.Profile
	}
	if len(profilePayload) > 0 && string(profilePayload) != "null" {
		var profile AgentProfile
		if err := json.Unmarshal(profilePayload, &profile); err == nil {
			out.AgentProfile = profile
			out.Profile = profileSelector(profile)
		} else {
			var selector string
			if err := json.Unmarshal(profilePayload, &selector); err != nil {
				return err
			}
			out.Profile = strings.TrimSpace(selector)
		}
	}
	*s = out
	return nil
}

// ModelConfigPatch updates selected model fields without replacing secrets or other settings.
type ModelConfigPatch struct {
	AutoProfile *string            `json:"auto_profile,omitempty"`
	ModelID     *string            `json:"model_id,omitempty"`
	ProviderID  *string            `json:"provider_id,omitempty"`
	Env         map[string]*string `json:"env,omitempty"`
}

type UpdateRequest struct {
	workspaceSource           templateWorkspaceSource
	templateWorkspaceDir      string
	updateToolStates          bool
	ModelConfigPatch          *ModelConfigPatch       `json:"model_config_patch,omitempty"`
	SkillStates               *map[string]skill.State `json:"-"`
	Name                      *string                 `json:"name,omitempty"`
	DisplayName               *string                 `json:"display_name,omitempty"`
	Description               *string                 `json:"description,omitempty"`
	Instructions              *string                 `json:"instructions,omitempty"`
	Image                     *string                 `json:"image,omitempty"`
	Avatar                    *string                 `json:"-"`
	Profile                   *string                 `json:"profile,omitempty"`
	RuntimeKind               string                  `json:"-"`
	RuntimeName               string                  `json:"-"`
	SandboxEnabled            *bool                   `json:"-"`
	RuntimeSelectionRequested bool                    `json:"-"`
	RuntimeOptions            *map[string]any         `json:"runtime_options,omitempty"`
	MCPServers                *map[string]any         `json:"mcpServers,omitempty"`
	MCPServersSet             bool                    `json:"-"`
	RuntimeCredentials        *map[string]string      `json:"-"`
	RuntimeInitShell          *string                 `json:"-"`
	AgentProfile              *AgentProfile           `json:"agent_profile,omitempty"`
	FieldMask                 []string                `json:"field_mask,omitempty"`
}

func (r *UpdateRequest) UnmarshalJSON(data []byte) error {
	type runtimeUpdateJSON struct {
		Kind           string         `json:"kind,omitempty"`
		Name           string         `json:"name,omitempty"`
		SandboxEnabled *bool          `json:"sandbox_enabled,omitempty"`
		Options        map[string]any `json:"options,omitempty"`
	}
	type updateRequestJSON struct {
		ModelConfigPatch *ModelConfigPatch  `json:"model_config_patch,omitempty"`
		Name             *string            `json:"name,omitempty"`
		DisplayName      *string            `json:"display_name,omitempty"`
		Description      *string            `json:"description,omitempty"`
		Instructions     *string            `json:"instructions,omitempty"`
		Image            *string            `json:"image,omitempty"`
		Avatar           *string            `json:"-"`
		RuntimeKind      string             `json:"runtime_kind,omitempty"`
		RuntimeName      string             `json:"runtime_name,omitempty"`
		SandboxEnabled   *bool              `json:"sandbox_enabled,omitempty"`
		ModelConfig      json.RawMessage    `json:"model_config,omitempty"`
		Profile          json.RawMessage    `json:"profile,omitempty"`
		Runtime          *runtimeUpdateJSON `json:"runtime,omitempty"`
		RuntimeOptions   *map[string]any    `json:"runtime_options,omitempty"`
		MCPServers       *map[string]any    `json:"mcpServers,omitempty"`
		AgentProfile     *AgentProfile      `json:"agent_profile,omitempty"`
		FieldMask        []string           `json:"field_mask,omitempty"`
	}
	var decoded updateRequestJSON
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	out := UpdateRequest{
		ModelConfigPatch: decoded.ModelConfigPatch,
		Name:             decoded.Name,
		DisplayName:      decoded.DisplayName,
		Description:      decoded.Description,
		Instructions:     decoded.Instructions,
		Image:            decoded.Image,
		RuntimeKind:      strings.TrimSpace(decoded.RuntimeKind),
		RuntimeName:      strings.TrimSpace(decoded.RuntimeName),
		SandboxEnabled:   decoded.SandboxEnabled,
		RuntimeOptions:   decoded.RuntimeOptions,
		MCPServers:       decoded.MCPServers,
		AgentProfile:     decoded.AgentProfile,
		FieldMask:        append([]string(nil), decoded.FieldMask...),
	}
	var rawFields map[string]json.RawMessage
	if err := json.Unmarshal(data, &rawFields); err == nil {
		if raw, ok := rawFields["mcpServers"]; ok {
			out.MCPServersSet = true
			if string(raw) != "null" {
				var cfg map[string]any
				if err := json.Unmarshal(raw, &cfg); err != nil {
					return err
				}
				out.MCPServers = &cfg
			}
		}
	}
	profileField := ""
	profilePayload := decoded.ModelConfig
	if len(profilePayload) == 0 || string(profilePayload) == "null" {
		profilePayload = decoded.Profile
	}
	if len(profilePayload) > 0 && string(profilePayload) != "null" {
		var profile AgentProfile
		if err := json.Unmarshal(profilePayload, &profile); err == nil {
			out.AgentProfile = &profile
			profileField = "agent_profile"
		} else {
			var selector string
			if err := json.Unmarshal(profilePayload, &selector); err != nil {
				return err
			}
			selector = strings.TrimSpace(selector)
			out.Profile = &selector
			profileField = "profile"
		}
	}
	if decoded.Runtime != nil {
		if strings.TrimSpace(out.RuntimeKind) == "" {
			out.RuntimeKind = strings.TrimSpace(decoded.Runtime.Kind)
		}
		if strings.TrimSpace(out.RuntimeName) == "" {
			out.RuntimeName = strings.TrimSpace(decoded.Runtime.Name)
		}
		if out.SandboxEnabled == nil {
			out.SandboxEnabled = decoded.Runtime.SandboxEnabled
		}
		if len(decoded.Runtime.Options) > 0 {
			options := utils.CloneAnyMap(decoded.Runtime.Options)
			out.RuntimeOptions = &options
		}
	}
	rawRuntimeSelectionRequested := strings.TrimSpace(out.RuntimeKind) != "" ||
		strings.TrimSpace(out.RuntimeName) != "" ||
		out.SandboxEnabled != nil
	out.RuntimeSelectionRequested = rawRuntimeSelectionRequested && updateFieldMaskRequestsRuntimeSelection(out.FieldMask)
	if len(out.FieldMask) > 0 {
		out.FieldMask = normalizeCompactUpdateFieldMask(out.FieldMask, profileField, decoded.Runtime != nil)
	}
	*r = out
	return nil
}

func updateFieldMaskRequestsRuntimeSelection(fieldMask []string) bool {
	if len(fieldMask) == 0 {
		return true
	}
	for _, field := range fieldMask {
		switch strings.ToLower(strings.TrimSpace(field)) {
		case "runtime", "runtime_kind", "runtime_name", "sandbox_enabled":
			return true
		}
	}
	return false
}

func normalizeCompactUpdateFieldMask(fieldMask []string, profileField string, hasRuntime bool) []string {
	if len(fieldMask) == 0 {
		return nil
	}
	out := make([]string, 0, len(fieldMask))
	seen := map[string]struct{}{}
	add := func(field string) {
		field = strings.ToLower(strings.TrimSpace(field))
		if field == "" {
			return
		}
		if _, ok := seen[field]; ok {
			return
		}
		seen[field] = struct{}{}
		out = append(out, field)
	}
	for _, field := range fieldMask {
		normalized := strings.ToLower(strings.TrimSpace(field))
		switch normalized {
		case "profile", "model_config":
			if profileField != "" {
				add(profileField)
			} else {
				add(normalized)
			}
		case "runtime":
			if hasRuntime {
				add("runtime_options")
			} else {
				add(normalized)
			}
		default:
			add(normalized)
		}
	}
	return out
}

type CreateRequest struct {
	Spec       CreateAgentSpec
	Replace    bool
	FieldMask  []string
	HubService *hub.Service
}

func normalizeRole(role string) string {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case "", RoleAgent:
		return RoleAgent
	case RoleWorker:
		return RoleWorker
	case RoleManager:
		return RoleManager
	default:
		return strings.ToLower(strings.TrimSpace(role))
	}
}

func isManagerAgent(a Agent) bool {
	return strings.EqualFold(strings.TrimSpace(a.Role), RoleManager) ||
		strings.EqualFold(strings.TrimSpace(a.Name), ManagerName) ||
		strings.EqualFold(strings.TrimSpace(a.ID), ManagerUserID)
}

func sortedAgentsFromMap(items map[string]Agent) []Agent {
	agents := make([]Agent, 0, len(items))
	for _, a := range items {
		agents = append(agents, *cloneAgent(&a))
	}
	slices.SortFunc(agents, func(a, b Agent) int {
		if a.CreatedAt.Equal(b.CreatedAt) {
			switch {
			case a.ID < b.ID:
				return -1
			case a.ID > b.ID:
				return 1
			default:
				return 0
			}
		}
		if a.CreatedAt.Before(b.CreatedAt) {
			return -1
		}
		return 1
	})
	return agents
}

func persistedAgentsFromMap(items map[string]Agent) []persistedAgent {
	agents := sortedAgentsFromMap(items)
	persisted := make([]persistedAgent, 0, len(agents))
	for _, a := range agents {
		persisted = append(persisted, newPersistedAgent(a))
	}
	return persisted
}

func cloneAgent(src *Agent) *Agent {
	if src == nil {
		return nil
	}
	dst := *src
	dst.AgentProfile = cloneProfile(src.AgentProfile)
	dst.DetectionResults = append([]ProfileDetectionResult(nil), src.DetectionResults...)
	dst.RuntimeOptions = utils.CloneAnyMap(src.RuntimeOptions)
	dst.MCPServers = cloneMCPServers(src.MCPServers)
	dst.SkillStates = maps.Clone(src.SkillStates)
	dst.RuntimeExtensions = cloneRawMessages(src.RuntimeExtensions)
	dst.runtimeCredentials = runtimeCredentials(cloneStringMap(map[string]string(src.runtimeCredentials)))
	dst.Availability = cloneRuntimeAvailability(src.Availability)
	return &dst
}

func cloneRawMessages(input map[string]json.RawMessage) map[string]json.RawMessage {
	if input == nil {
		return nil
	}
	out := make(map[string]json.RawMessage, len(input))
	for key, value := range input {
		out[key] = append(json.RawMessage(nil), value...)
	}
	return out
}
