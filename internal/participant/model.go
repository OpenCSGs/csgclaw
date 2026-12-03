package participant

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"unicode"

	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/apitypes"
	hub "csgclaw/internal/template"
)

const (
	ChannelCSGClaw = "csgclaw"
	ChannelFeishu  = "feishu"

	TypeHuman        = "human"
	TypeAgent        = "agent"
	TypeNotification = "notification"

	ChannelUserKindLocalUserID = "local_user_id"
	ChannelUserKindOpenID      = "open_id"
	ChannelUserKindAppID       = "app_id"

	BindingModeCreate = "create"
	BindingModeReuse  = "reuse"
	BindingModeNone   = "none"

	LifecycleStatusActive = "active"
)

type Participant = apitypes.Participant

type ChannelUserSpec struct {
	Ref  string `json:"ref,omitempty"`
	Kind string `json:"kind,omitempty"`
}

type AgentBindingSpec struct {
	Mode    string                 `json:"mode,omitempty"`
	AgentID string                 `json:"agent_id,omitempty"`
	Agent   *agent.CreateAgentSpec `json:"agent,omitempty"`
}

type CreateRequest struct {
	AutoPublish      bool             `json:"auto_publish,omitempty"`
	ID               string           `json:"id,omitempty"`
	Channel          string           `json:"channel,omitempty"`
	Type             string           `json:"type"`
	Name             string           `json:"name"`
	Avatar           string           `json:"-"`
	AgentHubService  *hub.Service     `json:"-"`
	ChannelAppRef    string           `json:"channel_app_ref,omitempty"`
	ChannelAppConfig map[string]any   `json:"channel_app_config,omitempty"`
	ChannelUser      ChannelUserSpec  `json:"channel_user,omitempty"`
	AgentBinding     AgentBindingSpec `json:"agent_binding,omitempty"`
	Metadata         map[string]any   `json:"metadata,omitempty"`
}

// ReconcilesBinding reports whether create may complete an existing worker binding.
func (req CreateRequest) ReconcilesBinding() bool {
	return strings.TrimSpace(req.ID) != "" && normalizeChannel(req.Channel) == ChannelCSGClaw &&
		normalizeType(req.Type) == TypeAgent && normalizeBindingMode(req.AgentBinding.Mode) == BindingModeCreate
}

type UpdateRequest struct {
	Name             *string        `json:"name,omitempty"`
	Avatar           *string        `json:"-"`
	ChannelUserRef   *string        `json:"channel_user_ref,omitempty"`
	ChannelUserKind  *string        `json:"channel_user_kind,omitempty"`
	ChannelAppConfig map[string]any `json:"channel_app_config,omitempty"`
	AgentID          *string        `json:"agent_id,omitempty"`
	Mentionable      *bool          `json:"mentionable,omitempty"`
	Metadata         map[string]any `json:"metadata,omitempty"`
}

type ListOptions struct {
	Channel string
	Type    string
	AgentID string
}

type DeleteOptions struct {
	DeleteAgent string
}

const DeleteAgentIfUnreferenced = "if_unreferenced"

// CanonicalID normalizes a local participant identity for protocol boundaries.
func CanonicalID(id string) string {
	return canonicalParticipantID(slugify(id))
}

// TemplateBootstrapIDs matches the worker and participant IDs chosen by sandbox-runtime.
func TemplateBootstrapIDs(templateID string) (agentID, participantID string) {
	if strings.Contains(templateID, "\\") || strings.IndexFunc(templateID, unicode.IsSpace) >= 0 {
		return "", ""
	}
	separator := "/"
	if !strings.Contains(templateID, separator) {
		separator = "."
	}
	if templateID[strings.LastIndex(templateID, separator)+1:] == "" {
		return "", ""
	}
	// Match sandbox-runtime's persisted worker IDs, including built-in prefixes.
	name := templateID[strings.LastIndex(templateID, "/")+1:]
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(templateID)))
	participantID = CanonicalID("pt-" + templateID[strings.LastIndex(templateID, separator)+1:])
	return agent.CanonicalID(name + "-" + digest[:7]), participantID
}
