package apitypes

import "time"

type CreateHubTemplateRequest struct {
	RequireExactName  bool    `json:"require_exact_name,omitempty"`
	ExpectedRevision  *int    `json:"expected_revision,omitempty"`
	CommitMessage     string  `json:"commit_message,omitempty"`
	ReplaceTemplateID string  `json:"replace_template_id,omitempty"`
	Avatar            *string `json:"avatar,omitempty"`
	AgentID           string  `json:"agent_id,omitempty"`
	TemplateID        string  `json:"template_id,omitempty"`
	TeamID            string  `json:"team_id,omitempty"`
	Registry          string  `json:"registry,omitempty"`
	Name              string  `json:"name,omitempty"`
	DisplayName       *string `json:"display_name,omitempty"`
	Description       *string `json:"description,omitempty"`
	IncludeMemory     bool    `json:"include_memory,omitempty"`
}

type ImageEnvContract struct {
	Name     string `json:"name"`
	Required bool   `json:"required,omitempty"`
	Secret   bool   `json:"secret,omitempty"`
	Default  string `json:"default,omitempty"`
}

type TemplateModelConfig struct {
	AutoProfile     string `json:"auto_profile,omitempty" toml:"auto_profile,omitempty"`
	ModelID         string `json:"model_id,omitempty" toml:"model_id,omitempty"`
	ReasoningEffort string `json:"reasoning_effort,omitempty" toml:"reasoning_effort,omitempty"`
}

type TemplatePublication struct {
	Site        string    `json:"site"`
	Namespace   string    `json:"namespace"`
	TemplateID  string    `json:"template_id"`
	Revision    int       `json:"revision"`
	PublishedAt time.Time `json:"published_at"`
}

type HubTemplate struct {
	Recommended    bool                  `json:"recommended"`
	VersionCount   int                   `json:"version_count,omitempty"`
	LatestRevision int                   `json:"latest_revision,omitempty"`
	SourceAgentID  string                `json:"source_agent_id,omitempty"`
	Publications   []TemplatePublication `json:"publications,omitempty"`
	UID            string                `json:"uid,omitempty"`
	Revision       int                   `json:"revision,omitempty"`
	ID             string                `json:"id"`
	Namespace      string                `json:"namespace,omitempty"`
	Name           string                `json:"name"`
	Avatar         string                `json:"avatar,omitempty"`
	DisplayName    string                `json:"display_name,omitempty"`
	Description    string                `json:"description,omitempty"`
	Role           string                `json:"role,omitempty"`
	RuntimeKind    string                `json:"runtime_kind,omitempty"`
	TemplateType   string                `json:"template_type,omitempty"`
	Team           *HubTeamTemplate      `json:"team,omitempty"`
	Version        string                `json:"version,omitempty"`
	Image          string                `json:"image,omitempty"`
	ImageEnv       []ImageEnvContract    `json:"image_env,omitempty"`
	RuntimeOptions map[string]any        `json:"runtime_options,omitempty"`
	ModelConfig    *TemplateModelConfig  `json:"model_config,omitempty"`
	Metadata       *HubTemplateMetadata  `json:"metadata,omitempty"`
	Source         HubTemplateSource     `json:"source"`
	UpdatedAt      time.Time             `json:"updated_at,omitempty"`
	Workspace      HubTemplateWorkspace  `json:"workspace,omitempty"`
}

type HubTeamTemplate struct {
	Title              string                  `json:"title"`
	Description        string                  `json:"description,omitempty"`
	CollaborationGuide string                  `json:"collaboration_guide,omitempty"`
	LeadMemberID       string                  `json:"lead_member_id"`
	Members            []HubTeamTemplateMember `json:"members"`
}

type HubTeamTemplateMember struct {
	ID    string                     `json:"id"`
	Name  string                     `json:"name"`
	Role  string                     `json:"role,omitempty"`
	Path  string                     `json:"path"`
	Agent *HubTeamMemberAgentProfile `json:"agent,omitempty"`
}

type HubTeamMemberAgentProfile struct {
	Avatar         string               `json:"avatar,omitempty"`
	Description    string               `json:"description,omitempty"`
	RuntimeKind    string               `json:"runtime_kind,omitempty"`
	Image          string               `json:"image,omitempty"`
	ImageEnv       []ImageEnvContract   `json:"image_env,omitempty"`
	RuntimeOptions map[string]any       `json:"runtime_options,omitempty"`
	ModelConfig    *TemplateModelConfig `json:"model_config,omitempty"`
}

type HubTemplateMetadata struct {
	SensitiveCheck *HubTemplateSensitiveCheck `json:"sensitive_check,omitempty"`
}

type HubTemplateSensitiveCheck struct {
	Status         string                                   `json:"status"`
	FailureDetails []HubTemplateSensitiveCheckFailureDetail `json:"failure_details,omitempty"`
}

type HubTemplateSensitiveCheckFailureDetail struct {
	Path    string `json:"path,omitempty"`
	Status  string `json:"status,omitempty"`
	Message string `json:"message,omitempty"`
}

type HubTemplateSource struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
}

type HubTemplateWorkspace struct {
	Kind    string                      `json:"kind"`
	Entries []HubTemplateWorkspaceEntry `json:"entries,omitempty"`
}

type HubTemplateWorkspaceEntry = WorkspaceEntry

type HubTemplateWorkspaceFile = WorkspaceFile
