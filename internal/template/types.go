package template

import (
	"time"

	"csgclaw/internal/apitypes"
)

const (
	TemplateTypeAgent = "agent"
	TemplateTypeTeam  = "team"

	RegistryKindBuiltin = "builtin"
	RegistryKindLocal   = "local"
	RegistryKindRemote  = "remote"

	WorkspaceKindDir     = "dir"
	WorkspaceKindTarball = "tarball"
)

type Template struct {
	TemplateType   string
	Team           *TeamTemplate
	Recommended    bool `json:"recommended"`
	VersionCount   int
	LatestRevision int
	Publications   []apitypes.TemplatePublication
	UID            string
	Revision       int
	SourceAgentID  string
	ID             string
	Namespace      string
	Avatar         string
	DisplayName    string
	Name           string
	Description    string
	Role           string
	RuntimeKind    string
	Version        string
	Image          string
	ImageEnv       []apitypes.ImageEnvContract
	RuntimeOptions map[string]any
	ModelConfig    *apitypes.TemplateModelConfig
	Metadata       *TemplateMetadata
	WorkspaceRef   WorkspaceRef
	Source         RegistryRef
	UpdatedAt      time.Time
}

type TemplateMetadata struct {
	SensitiveCheck *TemplateSensitiveCheck
}

type TemplateSensitiveCheck struct {
	Status         string
	FailureDetails []TemplateSensitiveCheckFailure
}

type TemplateSensitiveCheckFailure struct {
	Path    string
	Status  string
	Message string
}

type RegistryRef struct {
	Name string
	Kind string
}

type WorkspaceRef struct {
	// Keep the manifest that was actually materialized for team snapshot validation.
	teamManifest     *templateManifest
	Kind             string
	Path             string
	InstructionsPath string
	SkillsPath       string
	MemoryPath       string
	MCPServersJSON   string
	Temporary        bool
}

type PublishSpec struct {
	TemplateType     string
	Team             *TeamTemplate
	RequireExactName bool
	ReplaceRemote    bool
	RemotePath       string
	UID              string
	Revision         int
	SourceAgentID    string
	CommitMessage    string
	Author           *VersionAuthor
	Registry         string
	IncludeMemory    bool
	ID               string
	Avatar           string
	DisplayName      string
	Name             string
	Description      string
	RuntimeKind      string
	Version          string
	Image            string
	ImageEnv         []apitypes.ImageEnvContract
	RuntimeOptions   map[string]any
	ModelConfig      *apitypes.TemplateModelConfig
	WorkspaceRef     WorkspaceRef
	MCPServers       map[string]any
	UpdatedAt        time.Time
}

// TeamTemplate describes member agent snapshots stored under a team template's
// workspace. Each member path contains a regular agent template layout.
type TeamTemplate struct {
	Title              string               `json:"title" toml:"title"`
	Description        string               `json:"description,omitempty" toml:"description,omitempty"`
	CollaborationGuide string               `json:"collaboration_guide,omitempty" toml:"collaboration_guide,omitempty"`
	LeadMemberID       string               `json:"lead_member_id" toml:"lead_member_id"`
	Members            []TeamTemplateMember `json:"members" toml:"members"`
}

type TeamTemplateMember struct {
	ID   string `json:"id" toml:"id"`
	Name string `json:"name" toml:"name"`
	Role string `json:"role,omitempty" toml:"role,omitempty"`
	Path string `json:"path" toml:"path"`
}

func cloneTeamTemplate(value *TeamTemplate) *TeamTemplate {
	if value == nil {
		return nil
	}
	clone := *value
	clone.Members = append([]TeamTemplateMember(nil), value.Members...)
	return &clone
}
