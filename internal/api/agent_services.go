package api

import (
	"context"
	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/auth"
	"csgclaw/internal/config"
	"csgclaw/internal/driveworkspace"
	"csgclaw/internal/modelprovider"
	agentruntime "csgclaw/internal/runtime"
	"csgclaw/internal/taskconfig"
	hub "csgclaw/internal/template"
	"io"
	"os"
)

// AgentServices supplies read-model, workspace, configuration and Runtime
// support. Agent mutations and conversations use the separately injected Engine.
type AgentServices struct {
	Records   AgentRecords
	Workspace AgentWorkspace
	Models    AgentModels
	Runtime   AgentRuntimeSupport
}
type AgentRecords interface {
	Agent(string) (agent.Agent, bool)
	AgentDisplayName(string) (string, bool)
	Reload() error
	SupportsMemory(string) bool
	AuthorizesConnectorCapability(string, string) bool
}
type AgentWorkspace interface {
	DriveFilesRoot(context.Context, driveworkspace.Session, string, bool) (*os.Root, error)
	ChangeAccount(context.Context, auth.Account, func() error) error
	SkillStatus(context.Context, string, string) (agent.WorkerSkillStatus, error)
	AgentLayout(string) (agentruntime.Layout, error)
	SkillsRoot(string) (string, error)
	WorkspaceRoot(string) (string, error)
	WorkspaceRootByID(string) (string, error)
	OpenTaskDirectory(context.Context, agent.TaskDirectory) (string, error)
	TaskDriveRoot(context.Context, taskconfig.Config) (string, error)
	ConfiguredWorkspaceRoot(string, map[string]any) (string, error)
	HubPublishSpec(string, bool) (hub.PublishSpec, error)
	StreamLogs(context.Context, string, bool, int, io.Writer) error
}
type AgentModels interface {
	ListModelsForRequest(context.Context, agent.ProfileModelRequest) ([]string, error)
	ProfileDefaultsView() agent.AgentProfileView
	CreationDefaultsView() agent.AgentProfileView
	SetCreationDefault(agent.CreationModelDefaultRequest) (agent.AgentProfileView, error)
	SetLLMConfig(config.LLMConfig)
	TranscribeSpeech(context.Context, *modelprovider.SpeechRecognitionConfig, string, io.Reader) (string, error)
}
type AgentRuntimeSupport interface {
	WithAgentLifecycle(context.Context, string, func(context.Context) error) error
	SandboxProviderName() string
	SetHubService(*hub.Service)
	ResetSandboxRuntimes() error
	RuntimeOptionsSchema(string) []agentruntime.RuntimeOptionSchema
	ToolControls(string, string) []agentruntime.ToolControl
}
