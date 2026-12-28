package runtimewiring

import (
	"os"

	"csgclaw/internal/agentengine/agents"
	"csgclaw/internal/agentsession"
	"csgclaw/internal/config"
	"csgclaw/internal/llm"
	"csgclaw/internal/participant"
)

// NewLocalController opens the application registry and its native runtimes.
func NewLocalController(cfg config.Config, managerImage string, opts ...agents.ControllerOption) (*agents.Controller, error) {
	return newLocalController(cfg, managerImage, WithDSHRuntime(), opts...)
}

// Worker assignments stay fixed until all runs have been acknowledged.
// DSH can therefore share its process without the exclusive room configuration gate.
func NewWorkerController(cfg config.Config) (*agents.Controller, error) {
	return newLocalController(cfg, "", withDSHRuntime(false), agents.WithPreservedModelDefaults())
}

func newLocalController(cfg config.Config, managerImage string, dsh agents.ControllerOption, opts ...agents.ControllerOption) (*agents.Controller, error) {
	state, err := config.DefaultAgentsPath()
	if err != nil {
		return nil, err
	}
	workerID, err := provisionedTemplateWorkerID()
	if err != nil {
		return nil, err
	}
	defaults := []agents.ControllerOption{WithCodexRuntime(), dsh}
	if workerID != "" {
		defaults = append(defaults, agents.WithProvisionedTemplateWorker(workerID))
	}
	return agents.NewControllerWithLLM(cfg.EffectiveLLMConfig(), cfg.Server, managerImage, state, append(defaults, opts...)...)
}

func provisionedTemplateWorkerID() (string, error) {
	if _, set := os.LookupEnv(config.AutoRoutingProfileEnv); !set || os.Getenv("OPENCSG_SANDBOX_TYPE") != "csgclaw" {
		return "", nil
	}
	derivedID, participantID := participant.TemplateBootstrapIDs(os.Getenv("TEMPLATE_ID"))
	if derivedID == "" {
		return "", nil
	}
	path, err := config.DefaultStatePath()
	if err != nil {
		return "", err
	}
	store, err := participant.NewStore(path)
	if err != nil {
		return "", err
	}
	// Bootstrap reuses an existing binding even when its worker predates the derived ID.
	if bound, ok := store.Get(participant.ChannelCSGClaw, participantID); ok && bound.Type == participant.TypeAgent && bound.AgentID != "" {
		return bound.AgentID, nil
	}
	return derivedID, nil
}

// OpenSessionBindings makes saved external sessions available to either entry point.
func OpenSessionBindings(statePath string) (*agentsession.Store, error) {
	dir, err := config.DefaultAgentSessionBindingsDir()
	if err != nil {
		return nil, err
	}
	store, err := agentsession.NewStore(dir)
	if err != nil {
		return nil, err
	}
	if err := agentsession.ImportLegacyState(statePath, store); err != nil {
		return nil, err
	}
	return store, nil
}

// NewModelService uses the deployment gateway when configured.
func NewModelService(cfg config.Config, svc *agents.Controller, modelCfg config.ModelConfig) *llm.Service {
	if cfg.IsCSGHubDeployment() {
		return llm.NewCSGHubService(modelCfg, svc, llm.CSGHubGatewayConfig{
			GatewayURL: os.Getenv("CSGCLAW_LLM_BASE_URL"),
			HubURL:     os.Getenv("CSGHUB_API_BASE_URL"),
			UserToken:  os.Getenv("CSGHUB_USER_TOKEN"),
			UserName:   os.Getenv("CSGHUB_USER_NAME"),
			UserUUID:   os.Getenv("CSGHUB_USER_UUID"),
		})
	}
	return llm.NewService(modelCfg, svc)
}
