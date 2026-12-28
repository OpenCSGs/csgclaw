package agents

import (
	"bytes"
	"context"
	"csgclaw/internal/agentengine/contract"
	"csgclaw/internal/agentengine/interactionstate"
	"csgclaw/internal/agentengine/registry"
	skillbuiltin "csgclaw/internal/skill/builtin"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"csgclaw/internal/agentengine/lifecycle"
	"csgclaw/internal/apitypes"
	"csgclaw/internal/assets"
	"csgclaw/internal/config"
	"csgclaw/internal/identity"
	"csgclaw/internal/mcpschema"
	agentruntime "csgclaw/internal/runtime"
	runtimeinstructions "csgclaw/internal/runtime/instructions"
	"csgclaw/internal/sandbox"
	hub "csgclaw/internal/template"
	"csgclaw/internal/utils"
)

const (
	ManagerName          = "manager"
	ManagerParticipantID = "pt-manager"
	ManagerUserID        = "agent-manager"
	managerHostPort      = 18790
	managerGuestPort     = 18790
	managerDebugMode     = true
	hostWorkspaceDir     = "workspace"
	hostProjectsDir      = "projects"
	gatewayLogPoll       = 200 * time.Millisecond
)

const agentListRuntimeProbeConcurrency = 4
const configuredHostAgentStartupConcurrency = 4

const stopRunningSandboxAgentsConcurrency = 4

var (
	stopRunningSandboxAgentsTimeout    = 3 * time.Second
	sandboxShutdownAvailabilityTimeout = time.Second
)

var localIPv4Resolver = localIPv4

var osRemoveAll = os.RemoveAll

// ErrHomeCleanup is returned when an agent's local runtime files cannot be
// removed after its runtime has been stopped. Callers may expose a stable,
// path-free message while retaining the wrapped error for local diagnostics.
var ErrHomeCleanup = errors.New("agent home cleanup failed")

var defaultSandboxProvider sandbox.Provider = unconfiguredSandboxProvider{}
var testDefaultServiceOption ControllerOption

var errDefaultTemplateRuntimeMismatch = errors.New("default template runtime mismatch")

type unconfiguredSandboxProvider struct{}

func (unconfiguredSandboxProvider) Name() string {
	return "unconfigured"
}

func (unconfiguredSandboxProvider) Open(context.Context, string) (sandbox.Runtime, error) {
	return nil, fmt.Errorf("sandbox provider is not configured")
}

func (unconfiguredSandboxProvider) ListImages(context.Context, string) ([]string, error) {
	return []string{}, nil
}

var (
	testEnsureRuntimeHook       func(*Controller, string) (sandbox.Runtime, error)
	testEnsureRuntimeAtHomeHook func(*Controller, string) (sandbox.Runtime, error)
	testGetBoxHook              func(*Controller, context.Context, sandbox.Runtime, string) (sandbox.Instance, error)
	testStartBoxHook            func(*Controller, context.Context, sandbox.Instance) error
	testStopBoxHook             func(*Controller, context.Context, sandbox.Instance, sandbox.StopOptions) error
	testBoxInfoHook             func(*Controller, context.Context, sandbox.Instance) (sandbox.Info, error)
	testCloseBoxHook            func(*Controller, sandbox.Instance) error
	testCloseRuntimeHook        func(*Controller, string, sandbox.Runtime) error
	testCreateBoxHook           func(*Controller, context.Context, sandbox.Runtime, sandbox.CreateSpec) (sandbox.Instance, error)
	testCreateGatewayBoxHook    func(*Controller, context.Context, sandbox.Runtime, string, string, string, AgentProfile) (sandbox.Instance, sandbox.Info, error)
	testForceRemoveBoxHook      func(*Controller, context.Context, sandbox.Runtime, string) error
	testRunBoxCommandHook       func(*Controller, context.Context, sandbox.Instance, string, []string, io.Writer) (int, error)
)

// SetTestHooks installs lightweight hooks for tests that need to bypass runtime/box creation.
func SetTestHooks(
	ensureRuntime func(*Controller, string) (sandbox.Runtime, error),
	createGatewayBox func(*Controller, context.Context, sandbox.Runtime, string, string, string, AgentProfile) (sandbox.Instance, sandbox.Info, error),
) {
	testEnsureRuntimeHook = ensureRuntime
	if ensureRuntime != nil {
		testEnsureRuntimeAtHomeHook = func(s *Controller, _ string) (sandbox.Runtime, error) {
			return ensureRuntime(s, ManagerUserID)
		}
	} else {
		testEnsureRuntimeAtHomeHook = nil
	}
	testCreateGatewayBoxHook = createGatewayBox
}

// ResetTestHooks clears hooks installed via SetTestHooks.
func ResetTestHooks() {
	testEnsureRuntimeHook = nil
	testEnsureRuntimeAtHomeHook = nil
	testGetBoxHook = nil
	testStartBoxHook = nil
	testStopBoxHook = nil
	testBoxInfoHook = nil
	testCloseBoxHook = nil
	testCloseRuntimeHook = nil
	testCreateBoxHook = nil
	testCreateGatewayBoxHook = nil
	testForceRemoveBoxHook = nil
	testRunBoxCommandHook = nil
}

// TestOnlySetSandboxProvider replaces the default sandbox provider for newly
// created services. It returns a restore function for test cleanup.
func TestOnlySetSandboxProvider(provider sandbox.Provider) func() {
	previous := defaultSandboxProvider
	if provider == nil {
		defaultSandboxProvider = unconfiguredSandboxProvider{}
	} else {
		defaultSandboxProvider = provider
	}
	return func() {
		defaultSandboxProvider = previous
	}
}

// TestOnlySetGetBoxHook installs a test hook for box lookup.
func TestOnlySetGetBoxHook(hook func(*Controller, context.Context, sandbox.Runtime, string) (sandbox.Instance, error)) {
	testGetBoxHook = hook
}

// TestOnlySetStartBoxHook installs a test hook for starting a box.
func TestOnlySetStartBoxHook(hook func(*Controller, context.Context, sandbox.Instance) error) {
	testStartBoxHook = hook
}

// TestOnlySetStopBoxHook installs a test hook for stopping a box.
func TestOnlySetStopBoxHook(hook func(*Controller, context.Context, sandbox.Instance, sandbox.StopOptions) error) {
	testStopBoxHook = hook
}

// TestOnlySetBoxInfoHook installs a test hook for reading box info.
func TestOnlySetBoxInfoHook(hook func(*Controller, context.Context, sandbox.Instance) (sandbox.Info, error)) {
	testBoxInfoHook = hook
}

// TestOnlySetRunBoxCommandHook installs a test hook for command execution inside a box.
func TestOnlySetRunBoxCommandHook(hook func(*Controller, context.Context, sandbox.Instance, string, []string, io.Writer) (int, error)) {
	testRunBoxCommandHook = hook
}

func TestOnlySetDefaultControllerOption(opt ControllerOption) func() {
	previous := testDefaultServiceOption
	testDefaultServiceOption = opt
	return func() {
		testDefaultServiceOption = previous
	}
}

type Controller struct {
	resourcesOnce sync.Once
	WorkspaceService
	ModelConfiguration
	Repository
	files          *contract.FileStore
	interactions   *interactionstate.Coordinator
	extensions     RuntimeExtensionsController
	interruptAgent func(string)

	server                 config.ServerConfig
	hub                    templateService
	preserveModelDefaults  bool
	defaultManagerTemplate string
	defaultWorkerTemplate  string
	managerImage           string

	sandbox            sandbox.Provider
	runtimes           map[string]sandbox.Runtime
	runtimeRegistry    *registry.Registry
	availability       map[string]RuntimeAvailability
	availabilityProbes map[string]struct{}
	// configuredAgentStartupPending is an ephemeral boot orchestration marker.
	// It is deliberately separate from both persisted lifecycle state and
	// runtime readiness: callers use it only to keep a roster fresh while the
	// configured-worker restore pass is still running.
	configuredAgentStartupPending bool
	startingAtBoot                map[string]chan struct{}
	agentLifecycleMu              sync.Mutex
	lifecycle                     *lifecycle.Coordinator
	startupProfileDetectOff       bool
	deferManagerRuntimeStart      bool
	deferBundledSkills            bool
	connectorCapabilityKey        []byte
	agentResourceCleanup          func(context.Context, string) error
	memoryCleanup                 func(string) error
	memoryTemplate                func(string, string) error
	runtimeConfigurationGuard     func(context.Context, string) error
}

type ControllerOption func(*Controller) error

// WithPreservedModelDefaults keeps provisioning from changing the user's selection.
func WithPreservedModelDefaults() ControllerOption {
	return func(c *Controller) error {
		c.preserveModelDefaults = true
		return nil
	}
}

// WithProvisionedTemplateWorker scopes the deployment model to the worker bound at startup.
func WithProvisionedTemplateWorker(id string) ControllerOption {
	return func(s *Controller) error {
		s.provisionedWorkerID = CanonicalID(id)
		return nil
	}
}

// AttachEngine supplies the shared process-local execution resources at composition.
func (s *Controller) AttachEngine(files *contract.FileStore, interactions *interactionstate.Coordinator, extensions RuntimeExtensionsController, interrupt ...func(string)) {
	s.bindResources()
	s.ModelConfiguration.Repository = &s.Repository
	s.files = files
	s.interactions = interactions
	s.extensions = extensions
	if len(interrupt) > 0 {
		s.interruptAgent = interrupt[0]
	}
}

type templateService interface {
	List(context.Context) ([]hub.Template, error)
	Get(context.Context, string) (hub.Template, error)
	FetchWorkspace(context.Context, string) (hub.WorkspaceRef, error)
}

func runtimeMemoryPath(layout agentruntime.Layout, runtimeKind string) string {
	kind := agentruntime.RuntimeConfigForKind(runtimeKind).LegacyKind()
	if (kind != RuntimeKindCodex && kind != RuntimeKindDSH) || strings.TrimSpace(layout.SkillsRoot) == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(layout.SkillsRoot), "memories", "memory_summary.md")
}

func WithSandboxProvider(provider sandbox.Provider) ControllerOption {
	return func(s *Controller) error {
		if provider == nil {
			return fmt.Errorf("sandbox provider is required")
		}
		s.sandbox = provider
		if provider.Name() == config.CSGHubProvider {
			s.server.DeploymentMode = config.CSGHubProvider
		}
		return nil
	}
}

func WithRuntime(rt agentruntime.Runtime) ControllerOption {
	return func(s *Controller) error {
		if s == nil {
			return fmt.Errorf("agent service is required")
		}
		if rt == nil {
			return fmt.Errorf("runtime is required")
		}
		kind := strings.TrimSpace(rt.Kind())
		if kind == "" {
			return fmt.Errorf("runtime kind is required")
		}
		if s.runtimeRegistry == nil {
			s.runtimeRegistry = &registry.Registry{}
		}
		return s.runtimeRegistry.Register(rt)
	}
}

func WithHubService(svc *hub.Service) ControllerOption {
	return func(s *Controller) error {
		if s == nil {
			return fmt.Errorf("agent service is required")
		}
		s.hub = svc
		return nil
	}
}

// SetHubService replaces the default template service used by operations that
// do not carry an HTTP request-scoped Hub.
func (s *Controller) SetHubService(hubSvc *hub.Service) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.hub = hubSvc
	s.mu.Unlock()
}

func WithBootstrapDefaultTemplates(cfg config.BootstrapConfig) ControllerOption {
	return func(s *Controller) error {
		if s == nil {
			return fmt.Errorf("agent service is required")
		}
		s.defaultManagerTemplate = strings.TrimSpace(cfg.ResolvedDefaultManagerTemplate())
		s.defaultWorkerTemplate = strings.TrimSpace(cfg.ResolvedDefaultWorkerTemplate())
		return nil
	}
}

func WithStartupProfileDetectionDisabled() ControllerOption {
	return func(s *Controller) error {
		if s == nil {
			return fmt.Errorf("agent service is required")
		}
		s.SetStartupProfileDetectionDisabled(true)
		return nil
	}
}

func (s *Controller) SetStartupProfileDetectionDisabled(disabled bool) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.startupProfileDetectOff = disabled
	s.mu.Unlock()
}

// WithDeferredManagerRuntimeStart keeps bootstrap limited to persisted state.
// The serving Controller starts the Manager after its required HTTP MCP
// endpoint is available.
func WithDeferredManagerRuntimeStart() ControllerOption {
	return func(s *Controller) error {
		if s == nil {
			return fmt.Errorf("agent service is required")
		}
		s.deferManagerRuntimeStart = true
		return nil
	}
}

// WithDeferredBundledSkills leaves installation to the serving Controller.
func WithDeferredBundledSkills() ControllerOption {
	return func(s *Controller) error {
		s.deferBundledSkills = true
		return nil
	}
}

func NewController(model config.ModelConfig, server config.ServerConfig, managerImage, statePath string, opts ...ControllerOption) (*Controller, error) {
	return NewControllerWithLLM(config.SingleProfileLLM(model), server, managerImage, statePath, opts...)
}

func NewControllerWithLLM(llmCfg config.LLMConfig, server config.ServerConfig, managerImage, statePath string, opts ...ControllerOption) (*Controller, error) {
	// agent.Service owns the persisted registry and runtime selection.
	defaultProfile, model, err := llmCfg.Resolve("")
	if err != nil {
		defaultProfile = strings.TrimSpace(llmCfg.Normalized().Default)
		if defaultProfile == "" {
			defaultProfile = strings.TrimSpace(llmCfg.Normalized().DefaultProfile)
		}
		model = config.ModelConfig{}.Resolved()
	}
	connectorCapabilityKey, err := newConnectorCapabilityKey()
	if err != nil {
		return nil, fmt.Errorf("generate connector capability key: %w", err)
	}
	svc := &Controller{

		server:       server,
		managerImage: managerImage,

		sandbox:  defaultSandboxProvider,
		runtimes: make(map[string]sandbox.Runtime),

		runtimeRegistry:    &registry.Registry{},
		availability:       make(map[string]RuntimeAvailability),
		availabilityProbes: make(map[string]struct{}),

		connectorCapabilityKey: connectorCapabilityKey, Repository: Repository{state: statePath,

			agents:         make(map[string]Agent),
			runtimeRecords: make(map[string]RuntimeRecord),

			profileDefaults: profileFromConfigModel("", "", model)}, ModelConfiguration: ModelConfiguration{model: model,
			llm: llmCfg.Normalized()}, WorkspaceService: WorkspaceService{agentsRoot: serviceAgentsRoot(statePath)},
	}
	svc.ModelConfiguration.Repository = &svc.Repository
	svc.bindResources()
	if testDefaultServiceOption != nil {
		if err := testDefaultServiceOption(svc); err != nil {
			return nil, err
		}
	}
	for _, opt := range opts {
		if opt == nil {
			continue
		}
		if err := opt(svc); err != nil {
			return nil, err
		}
	}
	if strings.TrimSpace(svc.llm.DefaultProfile) == "" {
		svc.llm.DefaultProfile = defaultProfile
	}
	svc.normalizeProfileReference = profileCatalogNormalizer(llmCfg)
	if err := svc.Reload(); err != nil {
		return nil, err
	}
	if err := svc.recoverWorkspaceSkillsTransactions(); err != nil {
		return nil, fmt.Errorf("recover interrupted workspace skills transactions: %w", err)
	}
	return svc, nil
}

func EnsureBootstrapState(ctx context.Context, statePath string, server config.ServerConfig, model config.ModelConfig, managerImage string, forceRecreate bool) error {
	return EnsureBootstrapStateWithLLM(ctx, statePath, server, config.SingleProfileLLM(model), managerImage, forceRecreate)
}

func EnsureBootstrapStateWithLLM(ctx context.Context, statePath string, server config.ServerConfig, llmCfg config.LLMConfig, managerImage string, forceRecreate bool) error {
	svc, err := NewControllerWithLLM(llmCfg, server, managerImage, statePath)
	if err != nil {
		return err
	}
	defer func() {
		_ = svc.Close()
	}()
	return svc.EnsureBootstrapManager(ctx, forceRecreate)
}

func (svc *Controller) EnsureBootstrapManager(ctx context.Context, forceRecreate bool) error {
	if svc == nil {
		return nil
	}
	if existing, ok := svc.agentSnapshot(ManagerUserID); ok && strings.TrimSpace(existing.RuntimeKind) != "" && !isHostRuntimeKind(existing.RuntimeKind) {
		slog.Warn("manager runtime is unavailable; keeping original record and continuing startup", "runtime", existing.RuntimeKind)
		return nil
	}
	_, err := svc.EnsureManager(ctx, forceRecreate)
	return err
}

func (s *Controller) logBootstrapManagerBoxProgress(elapsed time.Duration) {
	log.Printf(`still working on bootstrap manager %q [%s elapsed]`, ManagerName, elapsed.Round(time.Second))
}

func (s *Controller) EnsureManager(ctx context.Context, forceRecreate bool) (Agent, error) {
	return s.ensureManager(ctx, forceRecreate, "")
}

func (s *Controller) ensureManager(ctx context.Context, forceRecreate bool, runtimeOverride string) (Agent, error) {
	if s == nil {
		return Agent{}, fmt.Errorf("agent service is required")
	}
	ctx, release, err := s.acquireAgentLifecycle(ctx, ManagerUserID)
	if err != nil {
		return Agent{}, err
	}
	defer release()
	if err := validateCodexManagerRuntimeOverride(runtimeOverride); err != nil {
		return Agent{}, err
	}
	if existing, ok := s.agentSnapshot(ManagerUserID); ok && strings.TrimSpace(existing.RuntimeKind) != "" && !isHostRuntimeKind(existing.RuntimeKind) {
		return Agent{}, fmt.Errorf("manager runtime %q is unavailable; retry its migration before starting it", existing.RuntimeKind)
	}
	return s.ensureCodexManager(ctx, forceRecreate)
}

func validateCodexManagerRuntimeOverride(runtimeOverride string) error {
	runtimeOverride = strings.TrimSpace(runtimeOverride)
	if runtimeOverride == "" {
		return nil
	}
	cfg := agentruntime.RuntimeConfigForKind(runtimeOverride)
	if cfg.LegacyKind() == RuntimeKindCodex && cfg.Name == RuntimeNameCodex && !cfg.Sandboxed {
		return nil
	}
	return fmt.Errorf("manager runtime is fixed to codex")
}

func (s *Controller) ensureCodexManager(ctx context.Context, forceRecreate bool) (_ Agent, err error) {
	if !s.deferBundledSkills {
		if err := skillbuiltin.SyncLocalContext(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("bundled skill catalog unavailable; continuing manager bootstrap", "error", err)
		}
		// Bootstrap can run before a Codex runtime adapter has been registered.
		if _, runtimeErr := s.registry.Get(RuntimeKindCodex); runtimeErr == nil && ctx.Err() == nil {
			root, err := s.agentSkillsRoot(ManagerUserID, RuntimeKindCodex)
			if err != nil {
				return Agent{}, err
			}
			if err := skillbuiltin.SyncContext(ctx, root); err != nil && ctx.Err() == nil {
				slog.Warn("bundled manager skills unavailable; continuing bootstrap", "error", err)
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return Agent{}, err
	}
	managerDisplayName, managerDescription, managerInstructions, managerAvatar, managerCreatedAt := s.managerMetadata()
	managerMCPServers := s.managerMCPServers()
	startProfile, detectionResults := s.managerStartupProfile(ctx)
	startProfile = normalizeProfile(startProfile, managerDisplayName, managerDescription)

	if !startProfile.ProfileComplete {
		manager := s.newCodexManagerAgent(managerDisplayName, managerDescription, managerInstructions, managerAvatar, managerCreatedAt, "", agentruntime.StateUnknown, "profile_incomplete", startProfile, detectionResults)
		applyManagerMCPServers(&manager, managerMCPServers)
		manager.ProfileComplete = false
		return s.persistManagerAgent(ctx, manager, false)
	}
	if s.deferManagerRuntimeStart {
		manager := s.newCodexManagerAgent(managerDisplayName, managerDescription, managerInstructions, managerAvatar, managerCreatedAt, "", agentruntime.StateStopped, string(agentruntime.StateStopped), startProfile, detectionResults)
		applyManagerMCPServers(&manager, managerMCPServers)
		return s.persistManagerAgent(ctx, manager, false)
	}

	if err := s.checkRuntimeAvailability(ctx, RuntimeKindCodex); err != nil {
		manager := s.newCodexManagerAgent(managerDisplayName, managerDescription, managerInstructions, managerAvatar, managerCreatedAt, "", agentruntime.StateUnknown, StatusRuntimeUnavailable, startProfile, detectionResults)
		applyManagerMCPServers(&manager, managerMCPServers)
		return s.persistManagerAgent(ctx, manager, false)
	}

	runtimeImpl, err := s.runtimeForKind(RuntimeKindCodex)
	if err != nil {
		manager := s.newCodexManagerAgent(managerDisplayName, managerDescription, managerInstructions, managerAvatar, managerCreatedAt, "", agentruntime.StateUnknown, StatusRuntimeUnavailable, startProfile, detectionResults)
		applyManagerMCPServers(&manager, managerMCPServers)
		return s.persistManagerAgent(ctx, manager, false)
	}

	existing, _ := s.Agent(ManagerUserID)
	managerCredentials, managerInitShell := existing.RuntimeProvision()
	managerRuntimeOptions := utils.CloneAnyMap(existing.RuntimeOptions)
	if err := s.validateMCPServers(ctx, RuntimeKindCodex, mcpServersSnapshotForAgent(managerMCPServers)); err != nil {
		return Agent{}, err
	}
	runtimeAgent := s.newCodexManagerAgent(managerDisplayName, managerDescription, managerInstructions, managerAvatar, managerCreatedAt, "", agentruntime.StateCreated, string(agentruntime.StateCreated), startProfile, detectionResults)
	runtimeAgent.RuntimeOptions = utils.CloneAnyMap(managerRuntimeOptions)
	applyManagerMCPServers(&runtimeAgent, managerMCPServers)
	runtimeAgent.SetRuntimeProvision(managerCredentials, managerInitShell)
	runtimeProfile := s.runtimeProfileForAgentWithProfile(runtimeAgent, s.hydrateProfileFromCatalog(startProfile))
	provisionReq := agentruntime.ProvisionRequest{
		RuntimeID:           runtimeIDForAgentID(ManagerUserID),
		AgentID:             ManagerUserID,
		ParticipantID:       ManagerParticipantID,
		AgentName:           managerDisplayName,
		Profile:             runtimeProfile,
		RuntimeOptions:      utils.CloneAnyMap(managerRuntimeOptions),
		MCPServers:          cloneMCPServers(runtimeAgent.MCPServers),
		Credentials:         managerCredentials,
		PreviousCredentials: sortedStringKeys(managerCredentials),
		InitShell:           managerInitShell,
	}
	var (
		skillsPreservation *workspaceSkillsPreservation
		handle             agentruntime.Handle
		replacementCreated bool
		oldRuntimeStopped  bool
		oldRuntimeDeleted  bool
		committed          bool
	)
	defer func() {
		if committed {
			return
		}
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		if replacementCreated && skillsPreservation != nil && skillsPreservation.appliedRoot != "" {
			if _, stopErr := runtimeImpl.Stop(cleanupCtx, handle); stopErr != nil && !sandbox.IsNotFound(stopErr) && !errors.Is(stopErr, os.ErrNotExist) {
				err = errors.Join(err, fmt.Errorf("stop replacement manager runtime before skills recovery: %w", stopErr))
			}
		}
		skillsReverted := true
		if skillsPreservation != nil {
			if revertErr := skillsPreservation.RevertRestore(); revertErr != nil {
				skillsReverted = false
				err = errors.Join(err, fmt.Errorf("return restored manager skills to preservation dir: %w", revertErr))
			}
		}
		if replacementCreated && skillsReverted {
			deleteErr := runtimeImpl.Delete(cleanupCtx, handle)
			if deleteErr != nil && !sandbox.IsNotFound(deleteErr) && !errors.Is(deleteErr, os.ErrNotExist) {
				err = errors.Join(err, fmt.Errorf("cleanup replacement manager runtime: %w", deleteErr))
			}
		}
		if skillsPreservation != nil {
			if rollbackErr := skillsPreservation.Rollback(); rollbackErr != nil {
				err = errors.Join(err, fmt.Errorf("recover original manager skills: %w", rollbackErr))
			}
		}
		if oldRuntimeStopped && !oldRuntimeDeleted {
			if _, restartErr := runtimeImpl.Start(cleanupCtx, runtimeHandleForAgent(existing)); restartErr != nil {
				err = errors.Join(err, fmt.Errorf("restart original manager runtime: %w", restartErr))
			}
		}
	}()
	if forceRecreate && strings.TrimSpace(existing.RuntimeID) != "" {
		_, stopErr := runtimeImpl.Stop(ctx, runtimeHandleForAgent(existing))
		if stopErr != nil && !sandbox.IsNotFound(stopErr) && !errors.Is(stopErr, os.ErrNotExist) {
			return Agent{}, fmt.Errorf("stop existing manager runtime: %w", stopErr)
		}
		oldRuntimeStopped = stopErr == nil && strings.EqualFold(strings.TrimSpace(existing.Status), string(agentruntime.StateRunning))
	}
	if err := s.provisionRuntime(ctx, runtimeImpl, RuntimeKindCodex, provisionReq); err != nil {
		return Agent{}, fmt.Errorf("provision manager runtime: %w", err)
	}
	if forceRecreate {
		sourceRuntimeKind := strings.TrimSpace(existing.RuntimeKind)
		if sourceRuntimeKind == "" {
			sourceRuntimeKind = RuntimeKindCodex
		}
		skillsPreservation, err = s.prepareWorkspaceSkillsPreservation(ManagerUserID, sourceRuntimeKind, RuntimeKindCodex, RoleManager)
		if err != nil {
			return Agent{}, fmt.Errorf("preserve manager runtime skills: %w", err)
		}
		if strings.TrimSpace(existing.RuntimeID) != "" {
			if err := runtimeImpl.Delete(ctx, runtimeHandleForAgent(existing)); err != nil && !sandbox.IsNotFound(err) {
				return Agent{}, fmt.Errorf("remove existing manager runtime: %w", err)
			}
			oldRuntimeDeleted = true
		}
	}
	if _, err := s.persistManagerAgent(ctx, runtimeAgent, false); err != nil {
		return Agent{}, err
	}

	if err := s.prepareExtensions(ctx, ManagerUserID); err != nil {
		return Agent{}, err
	}
	if err := s.installDefaultSystemSkills(ManagerUserID, RuntimeKindCodex); err != nil {
		return Agent{}, fmt.Errorf("install manager system skills: %w", err)
	}
	handle, err = runtimeImpl.New(ctx, agentruntime.Spec{
		RuntimeID: runtimeIDForAgentID(ManagerUserID),
		AgentID:   ManagerUserID,
		AgentName: managerDisplayName,
		Image:     "",
		Profile:   runtimeProfile,
	})
	if err != nil {
		return Agent{}, fmt.Errorf("create manager runtime: %w", err)
	}
	replacementCreated = true
	if skillsPreservation != nil {
		if err := skillsPreservation.Restore(); err != nil {
			return Agent{}, fmt.Errorf("restore manager runtime skills: %w", err)
		}
	}
	// Restore user skills before filling optional defaults. The preservation
	// transaction must retain their original contents and installation origins.
	s.syncManagerBundledSkills()
	// Re-evaluate availability after restored skills replace the initial set.
	if refresher, ok := runtimeImpl.(interface {
		RefreshCodexHomeAgentsFile(context.Context, agentruntime.Handle) error
	}); ok && (skillsPreservation != nil || s.deferBundledSkills) {
		if err := refresher.RefreshCodexHomeAgentsFile(ctx, handle); err != nil {
			return Agent{}, fmt.Errorf("refresh restored Manager instructions: %w", err)
		}
	}
	if err := s.observeStartedExtensions(ctx, ManagerUserID); err != nil {
		return Agent{}, err
	}
	info, err := s.runtimeInfo(ctx, runtimeImpl, handle)
	if err != nil {
		return Agent{}, fmt.Errorf("read manager runtime info: %w", err)
	}
	if strings.TrimSpace(info.HandleID) == "" {
		info.HandleID = strings.TrimSpace(handle.HandleID)
	}
	if info.State == "" {
		info.State = agentruntime.StateRunning
	}
	manager := s.newCodexManagerAgent(managerDisplayName, managerDescription, managerInstructions, managerAvatar, managerCreatedAt, info.HandleID, info.State, string(info.State), startProfile, detectionResults)
	manager.RuntimeOptions = utils.CloneAnyMap(managerRuntimeOptions)
	applyManagerMCPServers(&manager, managerMCPServers)
	manager.SetRuntimeProvision(managerCredentials, managerInitShell)
	manager.AgentProfile.EnvRestartRequired = false
	manager.AgentProfile.ImageUpgradeRequired = false
	if !info.CreatedAt.IsZero() {
		manager.CreatedAt = info.CreatedAt.UTC()
	}
	persisted, err := s.persistManagerAgent(ctx, manager, true)
	if err != nil {
		return Agent{}, err
	}
	if !reflect.DeepEqual(managerMCPServers, persisted.MCPServers) {
		if err := s.reconcileMCPServers(ctx, manager, persisted); err != nil {
			return Agent{}, err
		}
	}
	if skillsPreservation != nil {
		if commitErr := skillsPreservation.Commit(); commitErr != nil {
			if skillsPreservation.phase != workspaceSkillsStateCommitted {
				return Agent{}, fmt.Errorf("commit manager skills restoration: %w", commitErr)
			}
			slog.WarnContext(context.WithoutCancel(ctx), "failed to clean committed manager skills transaction", "agent_id", ManagerUserID, "error", commitErr)
		}
	}
	committed = true
	return persisted, nil
}

func (s *Controller) managerMetadata() (name, description, instructions, avatar string, createdAt time.Time) {
	name = ManagerName
	avatar = assets.DefaultManagerAvatar
	if s == nil {
		return name, "", "", avatar, time.Time{}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if existing, ok := s.agents[ManagerUserID]; ok {
		return managerMetadataFromAgent(existing)
	}
	for _, existing := range s.agents {
		if isManagerAgent(existing) {
			return managerMetadataFromAgent(existing)
		}
	}
	return name, "", "", avatar, time.Time{}
}

func managerMetadataFromAgent(existing Agent) (name, description, instructions, avatar string, createdAt time.Time) {
	name = strings.TrimSpace(existing.Name)
	if name == "" {
		name = ManagerName
	}
	avatar = strings.TrimSpace(existing.Avatar)
	avatar = assets.NormalizeManagerAvatar(avatar)
	return name, strings.TrimSpace(existing.Description), strings.TrimSpace(existing.Instructions), avatar, existing.CreatedAt.UTC()
}

func (s *Controller) managerMCPServers() map[string]any {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if existing, ok := s.agents[ManagerUserID]; ok {
		return cloneMCPServers(existing.MCPServers)
	}
	for _, existing := range s.agents {
		if isManagerAgent(existing) {
			return cloneMCPServers(existing.MCPServers)
		}
	}
	return nil
}

func applyManagerMCPServers(manager *Agent, mcpServers map[string]any) {
	if manager == nil {
		return
	}
	manager.MCPServers = cloneMCPServers(mcpServers)
}

func (s *Controller) newCodexManagerAgent(name, description, instructions, avatar string, createdAt time.Time, handleID string, state agentruntime.State, status string, profile AgentProfile, detectionResults []ProfileDetectionResult) Agent {
	now := time.Now().UTC()
	if createdAt.IsZero() {
		createdAt = now
	}
	if status == "" {
		status = string(state)
	}
	if status == "" {
		status = string(agentruntime.StateRunning)
	}
	prof := cloneProfile(profile)
	existing, _ := s.agentSnapshot(ManagerUserID)
	return Agent{
		CreatedBy: existing.CreatedBy, NamedBy: existing.NamedBy,
		SkillStates:      maps.Clone(existing.SkillStates),
		ID:               ManagerUserID,
		Name:             strings.TrimSpace(name),
		Description:      strings.TrimSpace(description),
		Instructions:     strings.TrimSpace(instructions),
		RuntimeID:        runtimeIDForAgentID(ManagerUserID),
		RuntimeKind:      RuntimeKindCodex,
		RuntimeName:      RuntimeNameCodex,
		SandboxEnabled:   false,
		Image:            "",
		Avatar:           strings.TrimSpace(avatar),
		BoxID:            strings.TrimSpace(handleID),
		Role:             RoleManager,
		Status:           status,
		DesiredState:     DesiredStateRunning,
		CreatedAt:        createdAt,
		UpdatedAt:        now,
		Profile:          profileSelector(prof),
		AgentProfile:     prof,
		ProfileComplete:  prof.ProfileComplete,
		DetectionResults: append([]ProfileDetectionResult(nil), detectionResults...),
	}
}

func (s *Controller) persistManagerAgent(ctx context.Context, manager Agent, runtimeApplied bool) (Agent, error) {
	if s == nil {
		return Agent{}, fmt.Errorf("agent service is required")
	}
	manager.ID = ManagerUserID
	manager.Role = RoleManager
	manager.RuntimeID = runtimeIDForAgentID(ManagerUserID)
	manager.RuntimeKind = RuntimeKindCodex
	manager.RuntimeName = RuntimeNameCodex
	manager.SandboxEnabled = false
	manager.Image = ""
	manager.RuntimeOptions = utils.CloneAnyMap(manager.RuntimeOptions)
	if strings.TrimSpace(manager.Name) == "" {
		manager.Name = ManagerName
	}
	now := time.Now().UTC()
	if manager.CreatedAt.IsZero() {
		manager.CreatedAt = now
	}
	manager.UpdatedAt = now
	manager.AgentProfile = cloneProfile(manager.AgentProfile)
	manager.Profile = profileSelector(manager.AgentProfile)
	manager.ProfileComplete = manager.AgentProfile.ProfileComplete
	manager.DetectionResults = append([]ProfileDetectionResult(nil), manager.DetectionResults...)

	s.mu.Lock()
	existing, exists := s.agents[ManagerUserID]
	if exists {
		manager.DisplayName = existing.DisplayName
		if manager.RuntimeOptions == nil {
			manager.RuntimeOptions = utils.CloneAnyMap(existing.RuntimeOptions)
		}
		// A successful runtime start clears requirements already applied to that
		// runtime, but a concurrent config change must keep its recreate signal.
		runtimeInputsChangedAfterApply := runtimeApplied && (!reflect.DeepEqual(manager.MCPServers, existing.MCPServers) ||
			!reflect.DeepEqual(
				runtimeConfigSnapshotForAgent(manager.AgentProfile, manager.RuntimeOptions),
				runtimeConfigSnapshotForAgent(existing.AgentProfile, existing.RuntimeOptions),
			) ||
			!profilesEqualEnv(manager.AgentProfile, existing.AgentProfile))
		manager.MCPServers = cloneMCPServers(existing.MCPServers)
		if existing.AgentProfile.EnvRestartRequired && (!runtimeApplied || runtimeInputsChangedAfterApply) {
			manager.AgentProfile.EnvRestartRequired = true
		}
		if existing.AgentProfile.ImageUpgradeRequired && !runtimeApplied {
			manager.AgentProfile.ImageUpgradeRequired = true
		}
	}
	for id, existing := range s.agents {
		if isManagerAgent(existing) && id != ManagerUserID {
			delete(s.agents, id)
		}
	}
	s.putAgentLocked(ManagerUserID, manager)
	s.syncRuntimeRecordLocked(manager)
	if manager.AgentProfile.ProfileComplete && !exists {
		s.profileDefaults = profileDefaultsSnapshot(manager.AgentProfile)
	}
	s.detectionResults = append([]ProfileDetectionResult(nil), manager.DetectionResults...)
	err := s.saveLocked()
	s.mu.Unlock()
	if err != nil {
		return Agent{}, err
	}
	created, ok := s.Agent(ManagerUserID)
	if !ok {
		return Agent{}, fmt.Errorf("manager agent not found after save")
	}
	_ = runtimeApplied
	return created, nil
}

func (s *Controller) managerStartupProfile(ctx context.Context) (AgentProfile, []ProfileDetectionResult) {
	s.mu.RLock()
	if existing, ok := s.agents[ManagerUserID]; ok && existing.AgentProfile.ProfileComplete {
		name := strings.TrimSpace(existing.Name)
		if name == "" {
			name = ManagerName
		}
		profile := cloneProfile(existing.AgentProfile)
		results := append([]ProfileDetectionResult(nil), existing.DetectionResults...)
		s.mu.RUnlock()
		return normalizeProfile(profile, name, existing.Description), results
	}
	if s != nil && s.startupProfileDetectOff {
		if existing, ok := s.agents[ManagerUserID]; ok {
			name := strings.TrimSpace(existing.Name)
			if name == "" {
				name = ManagerName
			}
			profile := cloneProfile(existing.AgentProfile)
			results := append([]ProfileDetectionResult(nil), existing.DetectionResults...)
			s.mu.RUnlock()
			return normalizeProfile(profile, name, existing.Description), results
		}
		s.mu.RUnlock()
		return normalizeProfile(AgentProfile{Name: ManagerName, Provider: ProviderCSGHubLite}, ManagerName, ""), nil
	}
	llm := s.catalog()
	recommended := resolveCreationDefaults(s.creationDefaults, ModelProviderCatalogFromLLM(llm))
	s.mu.RUnlock()
	if s != nil {
		if profileName, model, err := llm.Resolve(""); err == nil {
			profile := profileFromConfigModel(profileName, "", model)
			profile.Name = ManagerName
			profile = normalizeProfile(profile, ManagerName, "")
			if profile.ProfileComplete {
				return profile, []ProfileDetectionResult{{
					Provider: profile.Provider,
					Status:   "ok",
					ModelID:  profile.ModelID,
				}}
			}
		}
	}
	// A fresh installation usually has no global model selector, even after
	// login has connected a provider with several models.
	recommended = normalizeProfile(recommended, ManagerName, "")
	if recommended.ProfileComplete {
		return recommended, []ProfileDetectionResult{{Provider: recommended.Provider, Status: "ok", ModelID: recommended.ModelID}}
	}
	return s.DetectDefaultProfile(ctx)
}

func (s *Controller) bootstrapManagerBoxIDOrName() string {
	s.mu.RLock()
	defer s.mu.RUnlock()

	for _, a := range s.agents {
		if !isManagerAgent(a) {
			continue
		}
		if boxID := strings.TrimSpace(a.BoxID); boxID != "" {
			return boxID
		}
	}
	return ManagerName
}

func (s *Repository) syncRuntimeRecordLocked(a Agent) {
	if s == nil {
		return
	}
	rt := runtimeRecordForAgent(a)
	if rt.ID == "" {
		return
	}
	s.runtimeRecords[rt.ID] = rt
}

func (s *Repository) deleteRuntimeRecordLocked(runtimeID string) {
	if s == nil {
		return
	}
	delete(s.runtimeRecords, normalizeRuntimeID(runtimeID, ""))
}

func (s *Controller) bootstrapManagerLookupKeys() []string {
	primary := s.bootstrapManagerBoxIDOrName()
	keys := make([]string, 0, 3)
	if primary != ManagerName {
		keys = appendLookupKey(keys, primary)
	}
	for _, key := range []string{sandboxNameForAgentID(ManagerUserID), ManagerName} {
		keys = appendLookupKey(keys, key)
	}
	return keys
}

func appendLookupKey(keys []string, key string) []string {
	key = strings.TrimSpace(key)
	if key == "" || slices.Contains(keys, key) {
		return keys
	}
	return append(keys, key)
}

func (s *Controller) CreateRecord(ctx context.Context, req CreateRequest) (Agent, error) {
	if req.Replace && strings.TrimSpace(req.Spec.FromTemplate) != "" {
		return Agent{}, fmt.Errorf("agent create --replace does not support from_template")
	}
	if isManagerCreateSpec(req.Spec) {
		if err := validateManagerRuntimeSpec(req.Spec); err != nil {
			return Agent{}, err
		}
		if err := validateWorkerRuntimeOptions(req.Spec.RuntimeOptions); err != nil {
			return Agent{}, err
		}
		if !req.Replace && createSpecSetsMCPServers(req.Spec) {
			return Agent{}, fmt.Errorf("manager mcpServers must be updated through the MCP servers endpoint")
		}
	}
	if req.Replace {
		return s.replace(ctx, req)
	}
	if shouldResolveTemplateCreateSpec(req.Spec) {
		var cleanup func()
		var err error
		var hubSvc templateService
		s.mu.RLock()
		defaultHubSvc := s.hub
		s.mu.RUnlock()
		if defaultHubSvc != nil {
			hubSvc = defaultHubSvc
		}
		if req.HubService != nil {
			hubSvc = req.HubService
		}
		req.Spec, cleanup, err = s.resolveTemplateCreateSpecWithService(ctx, req.Spec, hubSvc)
		if err != nil {
			return Agent{}, err
		}
		if cleanup != nil {
			defer cleanup()
		}
	}
	return s.createNew(ctx, req.Spec)
}

func (s *Controller) resolveTemplateCreateSpec(ctx context.Context, spec CreateAgentSpec) (CreateAgentSpec, func(), error) {
	s.mu.RLock()
	hubSvc := s.hub
	s.mu.RUnlock()
	return s.resolveTemplateCreateSpecWithService(ctx, spec, hubSvc)
}

func (s *Controller) resolveTemplateCreateSpecWithService(
	ctx context.Context,
	spec CreateAgentSpec,
	hubSvc templateService,
) (CreateAgentSpec, func(), error) {
	if s == nil {
		return CreateAgentSpec{}, nil, fmt.Errorf("agent service is required")
	}
	templateRef, expectedRole, usedDefault := s.templateRefForCreateSpec(spec)
	if templateRef == "" {
		return spec, nil, nil
	}
	if hubSvc == nil {
		if usedDefault {
			return CreateAgentSpec{}, nil, fmt.Errorf("default %s template %q requires hub service, but hub service is not configured", expectedRole, templateRef)
		}
		return CreateAgentSpec{}, nil, fmt.Errorf("hub service is not configured")
	}

	item, err := hubSvc.Get(ctx, templateRef)
	if err != nil {
		if usedDefault {
			return CreateAgentSpec{}, nil, fmt.Errorf("resolve default %s template %q: %w", expectedRole, templateRef, err)
		}
		return CreateAgentSpec{}, nil, err
	}
	if item.TemplateType == hub.TemplateTypeTeam || item.Team != nil {
		return CreateAgentSpec{}, nil, fmt.Errorf("team template %q must be created as a team", templateRef)
	}
	if usedDefault {
		if err := validateDefaultTemplateCompatibility(expectedRole, spec, item, templateRef); err != nil {
			if errors.Is(err, errDefaultTemplateRuntimeMismatch) {
				return spec, nil, nil
			}
			return CreateAgentSpec{}, nil, err
		}
	}
	spec.sourceTemplateRef = templateRef
	spec, err = s.applyTemplateDefaults(spec, item)
	if err != nil {
		return CreateAgentSpec{}, nil, err
	}
	workspace, err := hubSvc.FetchWorkspace(ctx, templateRef)
	if err != nil {
		if usedDefault {
			return CreateAgentSpec{}, nil, fmt.Errorf("fetch default %s template workspace %q: %w", expectedRole, templateRef, err)
		}
		return CreateAgentSpec{}, nil, err
	}

	cleanup := templateWorkspaceCleanup(item.Source.Kind, workspace)
	spec = applyTemplateEnvDefaults(spec, item)
	if strings.TrimSpace(workspace.Kind) == hub.WorkspaceKindDir {
		templateRuntimeKind := agentruntime.RuntimeConfigForKind(item.RuntimeKind).LegacyKind()
		if isHostRuntimeKind(templateRuntimeKind) {
			// Template creation seeds only the template/base document. Profile
			// instructions are introduced later through the managed block. Persist
			// the template's user-authored instructions so the first runtime refresh
			// does not replace them with an empty managed block.
			instructionsPath := filepath.Join(workspace.Path, "AGENTS.md")
			if data, readErr := os.ReadFile(instructionsPath); readErr == nil {
				spec.TemplateInstructions = string(data)
				if strings.TrimSpace(spec.Instructions) == "" {
					spec.Instructions = runtimeinstructions.ExtractUserInstructionsFromAgentsDocument(spec.TemplateInstructions)
				}
				if removeErr := os.Remove(instructionsPath); removeErr != nil {
					return CreateAgentSpec{}, cleanup, fmt.Errorf("separate host runtime template instructions: %w", removeErr)
				}
			} else if !errors.Is(readErr, os.ErrNotExist) {
				return CreateAgentSpec{}, cleanup, fmt.Errorf("read host runtime template instructions: %w", readErr)
			}
			if memoryPath := strings.TrimSpace(workspace.MemoryPath); (templateRuntimeKind == RuntimeKindCodex || templateRuntimeKind == RuntimeKindDSH) && memoryPath != "" {
				memoryPath, pathErr := validatedCodexTemplateMemoryPath(workspace.Path, memoryPath)
				if pathErr != nil {
					return CreateAgentSpec{}, cleanup, pathErr
				}
				if spec.RuntimeOptions[templateMemoryModeKey] != templateMemoryModeDisabled {
					data, readErr := os.ReadFile(memoryPath)
					if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
						return CreateAgentSpec{}, cleanup, fmt.Errorf("read codex template memory: %w", readErr)
					}
					if readErr == nil {
						spec.TemplateMemory = string(data)
						spec.TemplateMemorySet = true
					}
				}
				if removeErr := os.RemoveAll(filepath.Dir(memoryPath)); removeErr != nil {
					return CreateAgentSpec{}, cleanup, fmt.Errorf("remove staged codex template memory: %w", removeErr)
				}
			}
		}
		spec.FromTemplate = strings.TrimSpace(workspace.Path)
		if isHostRuntimeKind(templateRuntimeKind) {
			hasFiles, err := workspaceOverlayHasFiles(spec.FromTemplate)
			if err != nil {
				return CreateAgentSpec{}, cleanup, fmt.Errorf("inspect host template workspace overlay: %w", err)
			}
			if !hasFiles {
				spec.FromTemplate = ""
			}
		}
		if !createSpecSetsMCPServers(spec) && strings.TrimSpace(workspace.MCPServersJSON) != "" {
			templateMCP, err := templateServers(ctx, workspace.MCPServersJSON)
			if err != nil {
				return CreateAgentSpec{}, cleanup, err
			}
			spec.MCPServers, err = mcpschema.TemplateServerIDs(nil, templateMCP)
			if err != nil {
				return CreateAgentSpec{}, cleanup, err
			}
			spec.MCPServersSet = true
		}
	}
	return spec, cleanup, nil
}

func validatedCodexTemplateMemoryPath(workspaceRoot, memoryPath string) (string, error) {
	workspaceRoot, err := filepath.Abs(strings.TrimSpace(workspaceRoot))
	if err != nil {
		return "", fmt.Errorf("resolve template workspace path: %w", err)
	}
	memoryPath, err = filepath.Abs(strings.TrimSpace(memoryPath))
	if err != nil {
		return "", fmt.Errorf("resolve codex template memory path: %w", err)
	}
	rel, err := filepath.Rel(workspaceRoot, memoryPath)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) ||
		filepath.Base(filepath.Dir(memoryPath)) != ".csgclaw-template-memory" || filepath.Base(memoryPath) != "memory_summary.md" {
		return "", fmt.Errorf("invalid staged codex template memory path %q", memoryPath)
	}
	return memoryPath, nil
}

func shouldResolveTemplateCreateSpec(spec CreateAgentSpec) bool {
	if strings.TrimSpace(spec.FromTemplate) != "" {
		return true
	}
	return shouldCreateWorkerSpec(spec)
}

func (s *Controller) templateRefForCreateSpec(spec CreateAgentSpec) (templateRef, role string, usedDefault bool) {
	if explicit := strings.TrimSpace(spec.FromTemplate); explicit != "" {
		return explicit, createTemplateRole(spec), false
	}
	role = createTemplateRole(spec)
	switch role {
	case RoleManager:
		return strings.TrimSpace(s.defaultManagerTemplate), role, true
	case RoleWorker:
		return strings.TrimSpace(s.defaultWorkerTemplate), role, true
	default:
		return "", role, false
	}
}

func createTemplateRole(spec CreateAgentSpec) string {
	if isManagerCreateSpec(spec) {
		return RoleManager
	}
	if shouldCreateWorkerSpec(spec) {
		return RoleWorker
	}
	return ""
}

func validateManagerRuntimeSpec(spec CreateAgentSpec) error {
	if !managerRuntimeRequested(spec) {
		return nil
	}
	cfg, err := agentruntime.RuntimeConfigFromSelection(spec.RuntimeKind, spec.RuntimeName, spec.SandboxEnabled)
	if err != nil {
		return err
	}
	if cfg.LegacyKind() == RuntimeKindCodex && cfg.Name == RuntimeNameCodex && !cfg.Sandboxed {
		return nil
	}
	return fmt.Errorf("manager runtime is fixed to codex")
}

func validateDefaultTemplateCompatibility(expectedRole string, spec CreateAgentSpec, item hub.Template, templateRef string) error {
	if actualRole := normalizeRole(item.Role); actualRole != expectedRole {
		if actualRole == "" {
			return fmt.Errorf("default %s template %q does not identify itself as a %s template", expectedRole, templateRef, expectedRole)
		}
		return fmt.Errorf("default %s template %q points to a %s template", expectedRole, templateRef, actualRole)
	}
	requestedRuntime := agentruntime.RuntimeConfigForKind(spec.RuntimeKind).LegacyKind()
	templateRuntime := agentruntime.RuntimeConfigForKind(item.RuntimeKind).LegacyKind()
	if requestedRuntime != "" && templateRuntime != "" && requestedRuntime != templateRuntime {
		return fmt.Errorf("%w: default %s template %q uses runtime_kind %q, incompatible with requested runtime_kind %q", errDefaultTemplateRuntimeMismatch, expectedRole, templateRef, item.RuntimeKind, spec.RuntimeKind)
	}
	return nil
}

func (s *Repository) applyTemplateDefaults(spec CreateAgentSpec, item hub.Template) (CreateAgentSpec, error) {
	if item.ModelConfig != nil {
		modelConfig := *item.ModelConfig
		spec.TemplateModelConfig = &modelConfig
	}
	if model, id, ok := s.provisionedTemplateModel(spec.ID, spec.sourceTemplateRef); ok {
		if spec.TemplateModelConfig == nil {
			spec.TemplateModelConfig = &apitypes.TemplateModelConfig{}
		}
		spec.TemplateModelConfig.ModelID, spec.TemplateModelConfig.AutoProfile = model, id
	}
	if strings.TrimSpace(spec.Name) == "" {
		spec.Name = item.Name
	}
	if strings.TrimSpace(spec.Description) == "" {
		spec.Description = item.Description
	}
	if strings.TrimSpace(spec.Image) == "" {
		spec.Image = item.Image
	}
	if strings.TrimSpace(spec.RuntimeKind) == "" {
		spec.RuntimeKind = item.RuntimeKind
	}
	if len(item.RuntimeOptions) > 0 {
		options := utils.CloneAnyMap(item.RuntimeOptions)
		maps.Copy(options, spec.RuntimeOptions)
		if spec.workspaceSource == "" {
			spec.templateWorkspaceDir = templateWorkspaceDirectory(item.RuntimeOptions)
		}
		source, err := mergeTemplateWorkspace(options, spec.RuntimeOptions, spec.templateWorkspaceDir, spec.workspaceSource)
		if err != nil {
			return CreateAgentSpec{}, err
		}
		spec.workspaceSource = source
		spec.RuntimeOptions = options
	}
	return spec, nil
}

func applyTemplateEnvDefaults(spec CreateAgentSpec, item hub.Template) CreateAgentSpec {
	if len(item.ImageEnv) == 0 {
		return spec
	}
	env := spec.AgentProfile.Env
	if env == nil {
		env = make(map[string]string)
	}
	for _, contract := range item.ImageEnv {
		name := strings.TrimSpace(contract.Name)
		if name == "" {
			continue
		}
		if _, exists := env[name]; exists {
			continue
		}
		if defaultValue := strings.TrimSpace(contract.Default); defaultValue != "" {
			env[name] = defaultValue
		}
	}
	spec.AgentProfile.Env = env
	return spec
}

func templateWorkspaceCleanup(_ string, workspace hub.WorkspaceRef) func() {
	if strings.TrimSpace(workspace.Kind) != hub.WorkspaceKindDir {
		return nil
	}
	if !workspace.Temporary {
		return nil
	}
	path := strings.TrimSpace(workspace.Path)
	if path == "" {
		return nil
	}
	return func() {
		_ = os.RemoveAll(path)
	}
}

func (s *Controller) createNew(ctx context.Context, spec CreateAgentSpec) (Agent, error) {
	if isManagerCreateSpec(spec) {
		return s.EnsureManager(ctx, false)
	}
	if shouldCreateWorkerSpec(spec) {
		spec.Role = RoleWorker
		return s.CreateWorker(ctx, spec)
	}
	return Agent{}, fmt.Errorf("role must be one of %q or %q", RoleManager, RoleWorker)
}

func (s *Controller) replace(ctx context.Context, req CreateRequest) (Agent, error) {
	spec := req.Spec
	managerRuntimeRequested := managerRuntimeRequested(spec)
	id := normalizeCreateID(spec.ID)
	if id == "" {
		return Agent{}, fmt.Errorf("agent create --replace requires id")
	}
	ctx, release, err := s.acquireAgentLifecycle(ctx, id)
	if err != nil {
		return Agent{}, err
	}
	defer release()

	s.mu.RLock()
	existing, _, ok := s.agentByIDLocked(id)
	s.mu.RUnlock()
	if !ok {
		return Agent{}, fmt.Errorf("agent %q not found", id)
	}

	if len(req.FieldMask) > 0 {
		var err error
		spec, err = mergeReplaceSpec(existing, spec, req.FieldMask)
		if err != nil {
			return Agent{}, err
		}
	} else {
		spec.ID = existing.ID
		if strings.TrimSpace(spec.Image) == "" {
			spec.Image = existing.Image
		}
		if strings.TrimSpace(spec.Avatar) == "" {
			spec.Avatar = existing.Avatar
		}
		if strings.TrimSpace(spec.RuntimeKind) == "" && strings.TrimSpace(spec.RuntimeName) == "" {
			spec.SetRuntimeConfig(existing.RuntimeConfig())
		}
		if strings.TrimSpace(spec.Role) == "" {
			spec.Role = existing.Role
		}
	}
	runtimeCfg, err := agentruntime.RuntimeConfigFromSelection(spec.RuntimeKind, spec.RuntimeName, spec.SandboxEnabled)
	if err != nil {
		return Agent{}, err
	}
	spec.SetRuntimeConfig(runtimeCfg)

	if isManagerAgent(existing) || isManagerCreateSpec(spec) {
		if err := validateWorkerRuntimeOptions(spec.RuntimeOptions); err != nil {
			return Agent{}, err
		}
		if managerReplaceSetsMCPServers(req) {
			return Agent{}, fmt.Errorf("manager mcpServers must be updated through the MCP servers endpoint")
		}
		if managerRuntimeRequested {
			if err := validateManagerRuntimeSpec(spec); err != nil {
				return Agent{}, err
			}
			return s.ensureManager(ctx, true, spec.RuntimeKind)
		}
		return s.ensureManager(ctx, true, "")
	}
	if shouldCreateWorkerSpec(spec) || strings.EqualFold(existing.Role, RoleWorker) {
		spec.Role = RoleWorker
		if existing.workspaceSource != "" {
			options := maps.Clone(spec.RuntimeOptions)
			if options == nil && len(req.FieldMask) == 0 {
				if dir, ok := existing.RuntimeOptions[hub.LocalWorkspaceDirOption]; ok {
					options = map[string]any{hub.LocalWorkspaceDirOption: dir}
				}
			}
			spec.RuntimeOptions, spec.workspaceSource, err = existing.updatedWorkspaceOptions(options)
			if err != nil {
				return Agent{}, err
			}
			spec.templateWorkspaceDir = existing.templateWorkspaceDir
		}
		if err := s.validateReplaceWorkerSpecBeforeDelete(ctx, spec); err != nil {
			return Agent{}, err
		}
		return s.createWorker(ctx, spec, true)
	}

	if err := s.DeleteRecord(ctx, existing.ID); err != nil {
		return Agent{}, err
	}
	return s.createNew(ctx, spec)
}

func managerRuntimeRequested(spec CreateAgentSpec) bool {
	return strings.TrimSpace(spec.RuntimeKind) != "" || strings.TrimSpace(spec.RuntimeName) != "" || spec.SandboxEnabled
}

func managerReplaceSetsMCPServers(req CreateRequest) bool {
	if len(req.FieldMask) == 0 {
		return createSpecSetsMCPServers(req.Spec)
	}
	for _, field := range req.FieldMask {
		switch strings.ToLower(strings.TrimSpace(field)) {
		case "mcpservers":
			return true
		case "runtime", "runtime_options":
			if createSpecSetsMCPServers(req.Spec) {
				return true
			}
		}
	}
	return false
}

func createSpecSetsMCPServers(spec CreateAgentSpec) bool {
	return spec.MCPServersSet || spec.MCPServers != nil
}

func (s *Controller) validateReplaceWorkerSpecBeforeDelete(ctx context.Context, spec CreateAgentSpec) error {
	runtimeKind := strings.TrimSpace(spec.RuntimeKind)
	switch {
	case runtimeKind == "":
		return fmt.Errorf("runtime_kind is required")
	case isGatewayRuntimeKind(runtimeKind) && strings.TrimSpace(spec.Image) == "":
		return fmt.Errorf("image is required for runtime_kind %q", runtimeKind)
	}
	if _, err := s.runtimeForKind(runtimeKind); err != nil {
		return err
	}
	normalizedMCPServers, err := normalizeMCPServers(spec.MCPServers)
	if err != nil {
		return err
	}
	spec.MCPServers = normalizedMCPServers
	resolvedProfile, err := s.profileForCreateRequest(ctx, &spec)
	if err != nil {
		return err
	}
	if err := s.validateTemplateRuntimeConfig(ctx, spec.FromTemplate, runtimeKind, runtimeConfigSnapshotForAgent(s.hydrateProfileFromCatalog(resolvedProfile), spec.RuntimeOptions)); err != nil {
		return err
	}
	return s.validateMCPServers(ctx, runtimeKind, mcpServersSnapshotForAgent(spec.MCPServers))
}

func mergeReplaceSpec(existing Agent, next CreateAgentSpec, fieldMask []string) (CreateAgentSpec, error) {
	merged := CreateAgentSpec{
		ID:             existing.ID,
		Name:           existing.Name,
		Description:    existing.Description,
		Instructions:   existing.Instructions,
		Image:          existing.Image,
		Avatar:         existing.Avatar,
		RuntimeKind:    existing.RuntimeKind,
		RuntimeName:    existing.RuntimeName,
		SandboxEnabled: existing.SandboxEnabled,
		Role:           existing.Role,
		Status:         existing.Status,
		CreatedAt:      existing.CreatedAt,
		UpdatedAt:      existing.UpdatedAt,
		Profile:        existing.Profile,
		RuntimeOptions: utils.CloneAnyMap(existing.RuntimeOptions),
		MCPServers:     cloneMCPServers(existing.MCPServers),
		AgentProfile:   cloneProfile(existing.AgentProfile),
	}
	runtimeReplaced := false
	for _, field := range fieldMask {
		switch strings.ToLower(strings.TrimSpace(field)) {
		case "", "replace":
		case "id":
			if id := normalizeCreateID(next.ID); id != "" && id != existing.ID {
				return CreateAgentSpec{}, fmt.Errorf("replace id %q does not match existing agent %q", id, existing.ID)
			}
		case "name":
			merged.Name = next.Name
		case "description":
			merged.Description = next.Description
		case "instructions":
			merged.Instructions = next.Instructions
		case "image":
			merged.Image = next.Image
		case "avatar":
			merged.Avatar = next.Avatar
		case "runtime_kind":
			merged.RuntimeKind = next.RuntimeKind
			merged.RuntimeName = next.RuntimeName
			merged.SandboxEnabled = next.SandboxEnabled
		case "runtime_name":
			merged.RuntimeKind = next.RuntimeKind
			merged.RuntimeName = next.RuntimeName
		case "sandbox_enabled":
			merged.RuntimeKind = next.RuntimeKind
			merged.SandboxEnabled = next.SandboxEnabled
		case "runtime":
			runtimeReplaced = true
			merged.RuntimeKind = next.RuntimeKind
			merged.RuntimeName = next.RuntimeName
			merged.SandboxEnabled = next.SandboxEnabled
			merged.RuntimeOptions = utils.CloneAnyMap(next.RuntimeOptions)
			merged.RuntimeCredentials, merged.RuntimeInitShell = maps.Clone(next.RuntimeCredentials), next.RuntimeInitShell
		case "role":
			merged.Role = next.Role
		case "status":
			merged.Status = next.Status
		case "created_at":
			merged.CreatedAt = next.CreatedAt
		case "updated_at":
			merged.UpdatedAt = next.UpdatedAt
		case "profile":
			merged.Profile = next.Profile
			if strings.TrimSpace(next.Profile) != "" {
				merged.AgentProfile = AgentProfile{}
			}
		case "agent_profile", "model_config":
			merged.AgentProfile = cloneProfile(next.AgentProfile)
		case "runtime_options":
			merged.RuntimeOptions = utils.CloneAnyMap(next.RuntimeOptions)
		case "mcpservers":
			merged.MCPServers = cloneMCPServers(next.MCPServers)
		default:
			return CreateAgentSpec{}, fmt.Errorf("unsupported agent field mask path %q", field)
		}
	}
	runtimeCfg, err := agentruntime.RuntimeConfigFromSelection(merged.RuntimeKind, merged.RuntimeName, merged.SandboxEnabled)
	if err != nil {
		return CreateAgentSpec{}, err
	}
	merged.SetRuntimeConfig(runtimeCfg)
	if !runtimeReplaced && runtimeCfg == existing.RuntimeConfig() {
		merged.RuntimeCredentials, merged.RuntimeInitShell = existing.RuntimeProvision()
	}
	return merged, nil
}

func isManagerCreateSpec(spec CreateAgentSpec) bool {
	id := normalizeCreateID(spec.ID)
	name := strings.TrimSpace(spec.Name)
	role := strings.TrimSpace(spec.Role)
	return strings.EqualFold(id, ManagerName) ||
		strings.EqualFold(id, ManagerUserID) ||
		strings.EqualFold(name, ManagerName) ||
		strings.EqualFold(role, RoleManager)
}

func shouldCreateWorkerSpec(spec CreateAgentSpec) bool {
	role := strings.ToLower(strings.TrimSpace(spec.Role))
	return role == "" || role == RoleWorker
}

func normalizeCreateID(id string) string {
	return canonicalAgentID(id)
}

func (s *Controller) Agent(id string) (Agent, bool) {
	a, ok := s.agentSnapshot(id)
	if !ok {
		return Agent{}, false
	}
	ctx := context.Background()
	return s.withConfiguredAgentStartupStatus(s.withRuntimeImageMigrationStatus(ctx, s.hydrateAgentStatus(ctx, a))), true
}

// AgentByName resolves the unique case-insensitive display name used by public
// agent selector APIs.
func (s *Controller) AgentByName(name string) (Agent, bool) {
	a, ok := s.agentSnapshotByName(name)
	if !ok {
		return Agent{}, false
	}
	ctx := context.Background()
	return s.withConfiguredAgentStartupStatus(s.withRuntimeImageMigrationStatus(ctx, s.hydrateAgentStatus(ctx, a))), true
}

// ResolveAgentID resolves an ID or unique display name without probing runtime
// state. It is intended for API routing before an operation performs its own
// runtime or profile work.
func (s *Repository) ResolveAgentID(selector string) (string, bool) {
	a, ok := s.agentSnapshot(selector)
	if !ok {
		a, ok = s.agentSnapshotByName(selector)
	}
	if !ok {
		return "", false
	}
	return strings.TrimSpace(a.ID), true
}

func (s *Repository) AgentMetadata(id string) (AgentMetadata, bool) {
	a, ok := s.agentSnapshot(id)
	if !ok {
		return AgentMetadata{}, false
	}
	return AgentMetadata{
		ID:          strings.TrimSpace(a.ID),
		Name:        strings.TrimSpace(a.Name),
		Description: strings.TrimSpace(a.Description),
		Role:        strings.TrimSpace(a.Role),
	}, true
}

func (s *Repository) AgentDisplayName(id string) (string, bool) {
	a, ok := s.AgentMetadata(id)
	if !ok {
		return "", false
	}
	name := strings.TrimSpace(a.Name)
	if name == "" {
		name = strings.TrimSpace(a.ID)
	}
	return name, name != ""
}

func (s *Repository) agentSnapshot(id string) (Agent, bool) {
	if s == nil {
		return Agent{}, false
	}
	s.mu.RLock()
	a, _, ok := s.agentByIDLocked(id)
	s.mu.RUnlock()
	if !ok {
		return Agent{}, false
	}
	return *cloneAgent(&a), true
}

func (s *Repository) agentByIDLocked(id string) (Agent, string, bool) {
	for _, key := range agentIDAliases(id) {
		if a, ok := s.agents[key]; ok {
			return a, key, true
		}
	}
	return Agent{}, "", false
}

func (s *Repository) agentSnapshotByName(name string) (Agent, bool) {
	if s == nil {
		return Agent{}, false
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return Agent{}, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, a := range s.agents {
		if strings.EqualFold(strings.TrimSpace(a.Name), name) {
			return *cloneAgent(&a), true
		}
	}
	return Agent{}, false
}

func (s *Controller) resolveAgentBox(ctx context.Context, rt sandbox.Runtime, got Agent) (sandbox.Instance, string, error) {
	keys := make([]string, 0, 3)
	if boxID := strings.TrimSpace(got.BoxID); boxID != "" {
		keys = appendLookupKey(keys, boxID)
	}
	if name := sandboxNameForAgentID(got.ID); name != "" {
		keys = appendLookupKey(keys, name)
	}
	if name := strings.TrimSpace(got.Name); name != "" {
		keys = appendLookupKey(keys, name)
	}
	if len(keys) == 0 {
		return nil, "", fmt.Errorf("agent box identifier is required")
	}

	var lastNotFound error
	for _, key := range keys {
		box, err := s.getBox(ctx, rt, key)
		if err == nil {
			return box, key, nil
		}
		if sandbox.IsNotFound(err) {
			lastNotFound = err
			continue
		}
		return nil, "", fmt.Errorf("get agent box: %w", err)
	}
	if lastNotFound != nil {
		return nil, strings.TrimSpace(got.BoxID), lastNotFound
	}
	return nil, "", fmt.Errorf("agent box %q not found", got.Name)
}

func (s *Controller) refreshAgentBoxID(id string, got Agent, resolvedKey string, box sandbox.Instance) error {
	if box == nil {
		return nil
	}
	if strings.TrimSpace(got.BoxID) != "" && strings.TrimSpace(got.BoxID) == strings.TrimSpace(resolvedKey) {
		return nil
	}

	info, err := s.boxInfo(context.Background(), box)
	if err != nil {
		return fmt.Errorf("read agent box info: %w", err)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	current, key, ok := s.agentByIDLocked(id)
	if !ok {
		return nil
	}
	if strings.TrimSpace(current.BoxID) == info.ID {
		return nil
	}
	current.BoxID = info.ID
	s.putAgentLocked(key, current)
	s.syncRuntimeRecordLocked(current)
	return s.saveLocked()
}

func startupStageOutcome(stage string, result Agent, success bool) []slog.Attr {
	availability := result.Availability
	if availability == nil {
		return []slog.Attr{slog.Bool("success", success)}
	}
	if stage == "check_availability" {
		success = success && (availability.State == RuntimeAvailabilityReady || availability.State == RuntimeAvailabilityNotApplicable)
	}
	attrs := []slog.Attr{
		slog.Bool("success", success), slog.String("state", result.Status),
		slog.String("availability", string(availability.State)),
	}
	if availability.Reason != "" {
		attrs = append(attrs, slog.String("availability_reason", availability.Reason))
	}
	return attrs
}

func (s *Controller) Start(ctx context.Context, id string) (result Agent, startErr error) {
	started := time.Now()
	id = strings.TrimSpace(id)
	if id == "" {
		return Agent{}, fmt.Errorf("agent id is required")
	}
	ctx, release, err := s.acquireAgentLifecycle(ctx, id)
	if err != nil {
		return Agent{}, err
	}
	defer release()

	got, ok := s.Agent(id)
	if !ok {
		return Agent{}, fmt.Errorf("agent %q not found", id)
	}
	if got.ArchivedAt != nil {
		return Agent{}, archivedAgentError()
	}
	stage := "prepare_runtime"
	stageStarted := started
	finishStage := func(success bool) {
		now := time.Now()
		attrs := []slog.Attr{
			slog.String("agent_id", id), slog.String("runtime_id", got.RuntimeID),
			slog.String("stage", stage),
			slog.Int64("duration_ms", now.Sub(stageStarted).Milliseconds()),
			slog.Int64("total_ms", now.Sub(started).Milliseconds()),
		}
		attrs = append(attrs, startupStageOutcome(stage, result, success)...)
		slog.LogAttrs(ctx, slog.LevelInfo, "agent startup stage", attrs...)
		stageStarted = now
	}
	defer func() { finishStage(startErr == nil) }()
	if got.AgentProfile.EnvRestartRequired && !got.AgentProfile.ImageUpgradeRequired && isHostRuntimeKind(got.RuntimeKind) {
		stage = "restart_runtime"
		return s.restartRuntimeLocked(ctx, id)
	}
	if got.AgentProfile.EnvRestartRequired || got.AgentProfile.ImageUpgradeRequired {
		stage = "recreate_runtime"
		return s.RecreateRecord(ctx, id)
	}
	startProfile := s.hydrateProfileFromCatalog(normalizeProfileForAgentRuntime(got.AgentProfile, got.RuntimeOptions, got.Name, got.Description, got.RuntimeKind, nil))
	if err := s.validateRuntimeStartConfig(ctx, strings.TrimSpace(got.RuntimeKind), runtimeConfigSnapshotForAgent(startProfile, got.RuntimeOptions)); err != nil {
		return Agent{}, err
	}
	if err := s.validateMCPServers(ctx, strings.TrimSpace(got.RuntimeKind), mcpServersSnapshotForAgent(got.MCPServers)); err != nil {
		return Agent{}, err
	}

	runtimeImpl, err := s.runtimeForKind(strings.TrimSpace(got.RuntimeKind))
	if err != nil {
		return Agent{}, err
	}
	if err := s.provisionRuntimeForAgent(ctx, runtimeImpl, got, ""); err != nil {
		return Agent{}, fmt.Errorf("provision agent runtime: %w", err)
	}
	if err := s.prepareExtensions(ctx, id); err != nil {
		return Agent{}, err
	}
	handle := runtimeHandleForAgent(got)
	finishStage(true)
	stage = "start_runtime"
	state, err := runtimeImpl.Start(ctx, handle)
	if err != nil {
		if sandbox.IsNotFound(err) {
			finishStage(false)
			stage = "recreate_runtime"
			return s.RecreateRecord(ctx, id)
		}
		return Agent{}, err
	}
	finishStage(true)
	stage = "update_runtime_state"
	info, err := s.runtimeInfo(ctx, runtimeImpl, handle)
	if err != nil {
		return Agent{}, fmt.Errorf("read agent runtime info: %w", err)
	}
	if info.State == "" {
		info.State = state
	}
	updated, err := s.updateRuntimeState(id, info)
	if err != nil {
		return Agent{}, err
	}
	finishStage(true)
	stage = "check_availability"
	if err := s.observeStartedExtensions(ctx, id); err != nil {
		return Agent{}, err
	}
	return s.refreshRuntimeAvailability(ctx, updated), nil
}

func (s *Controller) Stop(ctx context.Context, id string) (Agent, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return Agent{}, fmt.Errorf("agent id is required")
	}
	ctx, release, err := s.LifecycleCoordinator().MutationInterrupt(ctx, canonicalAgentID(id), func() {
		if s.interruptAgent != nil {
			s.interruptAgent(canonicalAgentID(id))
		}
	})
	if err != nil {
		return Agent{}, err
	}
	defer release()

	got, ok := s.Agent(id)
	if !ok {
		return Agent{}, fmt.Errorf("agent %q not found", id)
	}

	runtimeImpl, err := s.runtimeForKind(strings.TrimSpace(got.RuntimeKind))
	if err != nil {
		return Agent{}, err
	}
	handle := runtimeHandleForAgent(got)
	state, err := runtimeImpl.Stop(ctx, handle)
	if err != nil {
		if sandbox.IsNotFound(err) {
			return Agent{}, fmt.Errorf("agent %q not found", id)
		}
		return Agent{}, err
	}
	info, err := s.runtimeInfo(ctx, runtimeImpl, handle)
	if err != nil {
		return Agent{}, fmt.Errorf("read agent runtime info: %w", err)
	}
	// Prefer Stop()'s reported state over Info when Stop returns a concrete terminal state.
	if state != "" {
		info.State = state
	}
	updated, err := s.updateRuntimeState(id, info)
	if err != nil {
		return Agent{}, err
	}
	if err := s.observeStoppedExtensions(ctx, id); err != nil {
		return Agent{}, err
	}
	return updated, nil
}

func (s *Controller) DeleteRecord(ctx context.Context, id string) (resultErr error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return fmt.Errorf("agent id is required")
	}
	ctx, release, err := s.acquireAgentLifecycle(ctx, id)
	if err != nil {
		return err
	}
	defer release()

	s.mu.RLock()
	existing, _, ok := s.agentByIDLocked(id)
	s.mu.RUnlock()
	if !ok {
		return fmt.Errorf("agent %q not found", id)
	}

	if existing.ArchivedAt != nil {
		restore, err := s.preserveDeletedWorkspace(existing)
		if err != nil {
			return err
		}
		defer func() { resultErr = errors.Join(resultErr, restore()) }()
	}
	if err := s.removeAgentRuntime(ctx, existing, false); err != nil {
		return err
	}
	s.mu.RLock()
	cleanup := s.agentResourceCleanup
	memoryCleanup := s.memoryCleanup
	s.mu.RUnlock()
	if cleanup != nil {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		err := cleanup(cleanupCtx, existing.ID)
		cancel()
		if err != nil {
			return fmt.Errorf("remove Agent resources: %w", err)
		}
	}

	if memoryCleanup != nil {
		if err := memoryCleanup(existing.ID); err != nil {
			return fmt.Errorf("remove Agent memory: %w", err)
		}
	}
	s.mu.Lock()

	current, key, ok := s.agentByIDLocked(id)
	if !ok {
		s.mu.Unlock()
		return fmt.Errorf("agent %q not found", id)
	}
	delete(s.agents, key)
	s.clearRuntimeAvailabilityLocked(current.ID)
	s.deleteRuntimeRecordLocked(current.RuntimeID)
	runtimeHome, err := s.sandboxRuntimeHome(current.ID)
	if err != nil {
		s.mu.Unlock()
		return err
	}
	if rt := s.runtimes[runtimeHome]; rt != nil {
		delete(s.runtimes, runtimeHome)
	}
	if err := s.saveLocked(); err != nil {
		s.mu.Unlock()
		return err
	}
	s.mu.Unlock()
	return nil
}

// removeAgentRuntime retires the old Adapter's files and process without
// deleting the Agent's desired state or independently managed child resources.
func (s *Controller) removeAgentRuntime(ctx context.Context, existing Agent, preserveMemory bool) error {
	rt, err := s.runtimeForKind(existing.RuntimeKind)
	if err != nil {
		return err
	}
	if err := rt.Delete(ctx, runtimeHandleForAgent(existing)); err != nil && !sandbox.IsNotFound(err) {
		return fmt.Errorf("remove Agent Runtime: %w", err)
	}
	agentHome, err := s.agentHomeDir(existing.ID)
	if err != nil {
		return err
	}
	if cleaner, ok := rt.(interface {
		DeleteAgentHistory(context.Context, string) error
	}); ok {
		if err := cleaner.DeleteAgentHistory(ctx, existing.ID); err != nil {
			return fmt.Errorf("remove Agent native history: %w", err)
		}
	}
	if err := removeAgentRuntimeHome(agentHome, preserveMemory); err != nil {
		return fmt.Errorf("%w: %v", ErrHomeCleanup, err)
	}
	runtimeHome, err := s.sandboxRuntimeHome(existing.ID)
	if err != nil {
		return err
	}
	s.mu.Lock()
	delete(s.runtimes, runtimeHome)
	s.mu.Unlock()
	return nil
}

func sandboxNameForAgentID(agentID string) string {
	return agentruntime.SandboxNameForAgentID(canonicalAgentID(agentID))
}

func removeAll(path string) error {
	return osRemoveAll(path)
}

func removeAgentRuntimeHome(home string, preserveMemory bool) error {
	if !preserveMemory {
		return removeAgentHome(home)
	}
	info, err := os.Lstat(home)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("Agent home must be a real directory")
	}
	info, err = os.Lstat(filepath.Join(home, "memory"))
	if errors.Is(err, os.ErrNotExist) {
		return removeAgentHome(home)
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("Agent memory must be a real directory")
	}
	children, err := os.ReadDir(home)
	if err != nil {
		return err
	}
	for _, child := range children {
		if child.Name() == "memory" {
			continue
		}
		if err := removeAgentHome(filepath.Join(home, child.Name())); err != nil {
			return err
		}
	}
	return nil
}

func removeAgentHome(path string) error {
	const attempts = 3
	var err error
	for attempt := range attempts {
		err = removeAll(path)
		if err == nil || !errors.Is(err, syscall.ENOTEMPTY) {
			return err
		}
		if attempt+1 < attempts {
			time.Sleep(time.Duration(attempt+1) * 25 * time.Millisecond)
		}
	}
	return err
}

func (s *Controller) ListRecords() []Agent {
	return s.ListRecordsContext(context.Background())
}

// ListContext returns the persisted agent registry with best-effort live runtime status.
// Runtime status probes must honor ctx so API callers can remain responsive when a
// sandbox runtime is unavailable or contended.
func (s *Controller) ListRecordsContext(ctx context.Context) []Agent {
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.RLock()
	agents := sortedAgentsFromMap(s.agents)
	s.mu.RUnlock()
	if len(agents) == 0 {
		return agents
	}

	workers := min(agentListRuntimeProbeConcurrency, len(agents))
	indices := make(chan int)
	var group sync.WaitGroup
	group.Add(workers)
	for range workers {
		go func() {
			defer group.Done()
			for idx := range indices {
				current := s.hydrateAgentStatus(ctx, agents[idx])
				// A readiness probe is intentionally not part of the normal
				// roster path. The only exception is a cached observation that
				// has reached its TTL: recheck it so the active workspace poll
				// can discover both failures and recoveries without probing every
				// running agent on every list request.
				agents[idx] = s.refreshExpiredRuntimeAvailability(ctx, current)
			}
		}()
	}
	for idx := range agents {
		indices <- idx
	}
	close(indices)
	group.Wait()

	for idx := range agents {
		agents[idx] = s.withConfiguredAgentStartupStatus(s.withRuntimeImageMigrationStatus(ctx, agents[idx]))
	}
	return agents
}

// PrepareConfiguredAgentsStartup marks the service as reconciling configured
// workers during process startup. The marker is transient and lets API clients
// keep polling while the server is already accepting HTTP requests.
//
// StartConfiguredAgents clears it when its restore pass finishes. It is public
// so a server can cover the small interval between opening its listener and
// scheduling that restore pass.
func (s *Controller) PrepareConfiguredAgentsStartup() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if !s.configuredAgentStartupPending {
		for _, a := range s.agents {
			if isConfiguredAgentStartupCandidate(a) && (!isHostRuntimeKind(a.RuntimeKind) || shouldRestoreConfiguredHostRuntime(a)) {
				s.markStartingLocked(CanonicalID(a.ID))
			}
		}
	}
	s.configuredAgentStartupPending = true
	s.mu.Unlock()
}

func (s *Controller) finishConfiguredAgentsStartup() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.configuredAgentStartupPending = false
	// Release candidates skipped by cancellation or a concurrent roster change.
	for id, done := range s.startingAtBoot {
		if id != ManagerUserID {
			close(done)
			delete(s.startingAtBoot, id)
		}
	}
	s.mu.Unlock()
}

func (s *Controller) StartConfiguredAgents(ctx context.Context) (startErr error) {
	if s == nil {
		return nil
	}
	started := time.Now()
	s.PrepareConfiguredAgentsStartup()
	agents := s.startupAgentCandidates()
	defer func() {
		s.finishConfiguredAgentsStartup()
		slog.InfoContext(ctx, "configured worker startup finished", "candidates", len(agents),
			"success", startErr == nil, "total_ms", time.Since(started).Milliseconds())
	}()
	startErrors := make([]error, len(agents))
	startAgent := func(index int, live Agent) {
		if _, err := s.Start(ctx, live.ID); err != nil {
			startErrors[index] = fmt.Errorf("%s: %w", live.Name, err)
		}
	}
	var hostStarts sync.WaitGroup
	hostSlots := make(chan struct{}, configuredHostAgentStartupConcurrency)
	runningGateways := make([]Agent, 0, len(agents))
	for index, a := range agents {
		if ctx.Err() != nil {
			break
		}
		if isHostRuntimeKind(a.RuntimeKind) {
			select {
			case hostSlots <- struct{}{}:
			case <-ctx.Done():
				continue
			}
			hostStarts.Go(func() {
				defer func() { <-hostSlots }()
				defer s.finishBootAgent(CanonicalID(a.ID))
				live := s.hydrateAgentStatus(ctx, a)
				if shouldRestoreConfiguredHostRuntime(live) {
					startAgent(index, live)
				}
			})
			continue
		}
		live := s.hydrateAgentStatus(ctx, a)
		if isRuntimeRunning(live) {
			runningGateways = append(runningGateways, live)
		} else {
			startAgent(index, live)
		}
		s.finishBootAgent(CanonicalID(a.ID))
	}
	hostStarts.Wait()
	if err := ctx.Err(); err != nil {
		return err
	}
	// Readiness observations are intentionally not persisted. Prime the running
	// gateway workers after a process restart so an already-dead gateway does
	// not look healthy until a user opens its detail endpoint. Each probe has a
	// deadline while the startup marker keeps the roster fresh.
	s.primeUnknownGatewayRuntimeAvailability(ctx, runningGateways)
	return errors.Join(startErrors...)
}

// StopRunningSandboxAgents stops every registered sandbox agent whose runtime
// is currently running. Desktop uses this before stopping its sidecar so
// sandbox processes cannot retain a callback URL from the previous instance.
// In-process runtimes are closed normally and keep their persisted running
// state so they can be restored on the next launch.
func (s *Controller) StopRunningSandboxAgents(ctx context.Context) error {
	if s == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.RLock()
	agents := sortedAgentsFromMap(s.agents)
	s.mu.RUnlock()

	candidates := agents[:0]
	for _, a := range agents {
		if isGatewayRuntimeKind(strings.TrimSpace(a.RuntimeKind)) {
			candidates = append(candidates, a)
		}
	}
	if len(candidates) == 0 {
		return nil
	}

	shutdownCtx, cancel := context.WithTimeout(ctx, stopRunningSandboxAgentsTimeout)
	defer cancel()
	if err := s.checkSandboxProviderForShutdown(shutdownCtx); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		slog.Info("sandbox provider unavailable during shutdown; skipping sandbox agent stops",
			"provider", s.sandboxProviderName(),
			"agent_count", len(candidates),
			"error", err,
		)
		return nil
	}

	workers := min(stopRunningSandboxAgentsConcurrency, len(candidates))
	jobs := make(chan Agent)
	results := make(chan error, len(candidates))
	for range workers {
		go func() {
			for a := range jobs {
				live := s.hydrateAgentStatus(shutdownCtx, a)
				if !isRuntimeRunning(live) {
					results <- nil
					continue
				}
				_, err := s.Stop(shutdownCtx, live.ID)
				if err != nil {
					err = fmt.Errorf("%s: %w", live.Name, err)
				}
				results <- err
			}
		}()
	}
	go func() {
		defer close(jobs)
		for _, a := range candidates {
			select {
			case jobs <- a:
			case <-shutdownCtx.Done():
				return
			}
		}
	}()

	var stopErr error
	for range candidates {
		select {
		case err := <-results:
			stopErr = errors.Join(stopErr, err)
		case <-shutdownCtx.Done():
			return errors.Join(stopErr, fmt.Errorf("stop running sandbox agents: %w", shutdownCtx.Err()))
		}
	}
	return stopErr
}

func (s *Controller) checkSandboxProviderForShutdown(ctx context.Context) error {
	if s == nil || s.sandbox == nil {
		return nil
	}
	checker, ok := s.sandbox.(sandbox.AvailabilityChecker)
	if !ok {
		return nil
	}
	probeCtx, cancel := context.WithTimeout(ctx, sandboxShutdownAvailabilityTimeout)
	defer cancel()
	return checker.CheckAvailability(probeCtx)
}

func (s *Controller) startupAgentCandidates() []Agent {
	s.mu.RLock()
	agents := sortedAgentsFromMap(s.agents)
	s.mu.RUnlock()

	candidates := agents[:0]
	for _, a := range agents {
		if !isConfiguredAgentStartupCandidate(a) {
			continue
		}
		candidates = append(candidates, a)
	}
	return candidates
}

func isConfiguredAgentStartupCandidate(a Agent) bool {
	if a.ArchivedAt != nil || isManagerAgent(a) || !isAgentProfileComplete(a) {
		return false
	}
	runtimeKind := strings.TrimSpace(a.RuntimeKind)
	return !strings.EqualFold(normalizeRole(a.Role), RoleWorker) ||
		runtimeKind == "" ||
		isGatewayRuntimeKind(runtimeKind) ||
		isHostRuntimeKind(runtimeKind)
}

func shouldRestoreConfiguredHostRuntime(a Agent) bool {
	switch strings.ToLower(strings.TrimSpace(a.DesiredState)) {
	case DesiredStateRunning:
		return true
	case DesiredStateStopped:
		return false
	default:
		// Records created before desired_state was introduced used the observed
		// runtime status as their lifecycle intent. Preserve that compatibility
		// while allowing current records to distinguish a service shutdown from
		// an explicit user stop.
		return !strings.EqualFold(strings.TrimSpace(a.Status), string(agentruntime.StateStopped))
	}
}

func (s *Controller) withConfiguredAgentStartupStatus(a Agent) Agent {
	a.StartupPending = false
	if s == nil || !isConfiguredAgentStartupCandidate(a) {
		return a
	}
	s.mu.RLock()
	pending := s.configuredAgentStartupPending
	s.mu.RUnlock()
	a.StartupPending = pending
	return a
}

func isAgentProfileComplete(a Agent) bool {
	return a.ProfileComplete || a.AgentProfile.ProfileComplete
}

func isRuntimeRunning(a Agent) bool {
	return strings.EqualFold(strings.TrimSpace(a.Status), string(sandbox.StateRunning))
}

// New agents must not inherit tool grants from templates or a supplied runtime map.
// Existing records keep their effective settings until explicitly changed.
func newAgentToolDefaults(options map[string]any) map[string]any {
	next := maps.Clone(options)
	delete(next, agentruntime.ToolStatesOption)
	return next
}

func (s *Controller) CreateWorker(ctx context.Context, spec CreateAgentSpec) (Agent, error) {
	return s.createWorker(ctx, spec, false)
}

func (s *Controller) createWorker(ctx context.Context, spec CreateAgentSpec, replacing bool) (_ Agent, err error) {
	if spec.sourceTemplateRef == "" && shouldResolveTemplateCreateSpec(spec) && !isResolvedWorkspacePath(spec.FromTemplate) {
		var cleanup func()
		var err error
		spec, cleanup, err = s.resolveTemplateCreateSpec(ctx, spec)
		if err != nil {
			return Agent{}, err
		}
		if cleanup != nil {
			defer cleanup()
		}
	}
	id := strings.TrimSpace(spec.ID)
	name := strings.TrimSpace(spec.Name)
	description := strings.TrimSpace(spec.Description)
	instructions := strings.TrimSpace(spec.Instructions)
	image := strings.TrimSpace(spec.Image)
	avatar := strings.TrimSpace(spec.Avatar)
	runtimeKindProvided := strings.TrimSpace(spec.RuntimeKind) != ""
	runtimeNameProvided := strings.TrimSpace(spec.RuntimeName) != ""
	runtimeCfg, err := agentruntime.RuntimeConfigFromSelection(spec.RuntimeKind, spec.RuntimeName, spec.SandboxEnabled)
	if err != nil {
		return Agent{}, err
	}
	spec.SetRuntimeConfig(runtimeCfg)
	normalizedMCPServers, err := normalizeMCPServers(spec.MCPServers)
	if err != nil {
		return Agent{}, err
	}
	spec.MCPServers = normalizedMCPServers
	runtimeKind := spec.RuntimeKind
	runtimeName := spec.RuntimeName
	sandboxed := spec.SandboxEnabled
	switch {
	case name == "":
		return Agent{}, fmt.Errorf("name is required")
	case strings.EqualFold(name, ManagerName):
		return Agent{}, fmt.Errorf("name %q is reserved", name)
	}
	if err := identity.ValidateAgentName(name); err != nil {
		return Agent{}, err
	}
	if id == "" {
		var err error
		id, err = newAgentID()
		if err != nil {
			return Agent{}, err
		}
	} else {
		var err error
		id, err = normalizeExplicitAgentID(id)
		if err != nil {
			return Agent{}, err
		}
	}
	ctx, release, err := s.acquireAgentLifecycle(ctx, id)
	if err != nil {
		return Agent{}, err
	}
	defer release()

	s.mu.RLock()
	existing, _, idExists := s.agentByIDLocked(id)
	nameExists := s.hasNameLocked(name)
	if replacing {
		nameExists = s.hasNameLockedExcept(name, id)
	}
	s.mu.RUnlock()
	if idExists && !replacing {
		return Agent{}, fmt.Errorf("agent id %q already exists", id)
	}
	if replacing && !idExists {
		return Agent{}, fmt.Errorf("agent id %q not found", id)
	}
	if nameExists {
		return Agent{}, fmt.Errorf("agent name %q %w", name, identity.ErrNameExists)
	}
	switch {
	case runtimeName == "":
		return Agent{}, fmt.Errorf("runtime_kind is required")
	case !sandboxed && runtimeName != RuntimeNameCodex && runtimeName != RuntimeNameDSH:
		return Agent{}, fmt.Errorf("runtime_name %q is not supported", runtimeName)
	case sandboxed:
		return Agent{}, fmt.Errorf("runtime_name %q is not supported with sandbox_enabled=true", runtimeName)
	}
	if !sandboxed {
		if err := s.checkRuntimeAvailability(ctx, runtimeKind); err != nil {
			return Agent{}, fmt.Errorf("runtime %q is unavailable: %w", runtimeName, err)
		}
		image = ""
	} else if image == "" {
		if latest, ok := s.currentDefaultImageForAgent(ctx, Agent{Role: RoleWorker, RuntimeKind: runtimeKind}); ok {
			image = strings.TrimSpace(latest.image)
		}
		if image == "" {
			if runtimeNameProvided && !runtimeKindProvided {
				return Agent{}, fmt.Errorf("default image is not configured for sandbox runtime %q", runtimeName)
			}
			return Agent{}, fmt.Errorf("image is required for runtime_kind %q", runtimeKind)
		}
	}

	runtimeImpl, err := s.runtimeForKind(runtimeKind)
	if err != nil {
		return Agent{}, err
	}
	s.RefreshCatalogFromState(s.state)
	resolvedProfile, err := s.profileForCreateRequest(ctx, &spec)
	if err != nil {
		return Agent{}, err
	}
	if isHostRuntimeKind(runtimeKind) {
		if replacing {
			spec.RuntimeOptions = preserveToolStates(existing.RuntimeOptions, maps.Clone(spec.RuntimeOptions))
		} else {
			spec.RuntimeOptions = newAgentToolDefaults(spec.RuntimeOptions)
		}
	}
	runtimeResolvedProfile := s.hydrateProfileFromCatalog(resolvedProfile)
	// Persist only the wire protocol resolved from the provider catalog; the
	// provider credentials stay in the catalog so built-in providers never leak
	// their upstream secrets into agents.json.
	storedProfile := s.resolveAPIProtocolForProfile(resolvedProfile)
	if err := s.validateTemplateRuntimeConfig(ctx, spec.FromTemplate, runtimeKind, runtimeConfigSnapshotForAgent(runtimeResolvedProfile, spec.RuntimeOptions)); err != nil {
		return Agent{}, err
	}
	if err := s.validateMCPServers(ctx, runtimeKind, mcpServersSnapshotForAgent(spec.MCPServers)); err != nil {
		return Agent{}, err
	}
	runtimeProfile := s.runtimeProfileForKind(runtimeKind, id, name, description, runtimeResolvedProfile)
	if replacing {
		if err := s.finishCredentialMigration(ctx, existing); err != nil {
			return Agent{}, err
		}
		if spec.workspaceSource != "" && spec.sourceTemplateRef == "" && runtimeKind == existing.RuntimeKind {
			spec.sourceTemplateRef = existing.SourceTemplateRef
		}
		if err := s.removeAgentRuntime(ctx, existing, true); err != nil {
			return Agent{}, err
		}
		if err := s.persistStartingWorker(ctx, id, name, description, instructions, image, avatar, runtimeKind, runtimeName, sandboxed, storedProfile, spec, true); err != nil {
			return Agent{}, err
		}
		defer func() {
			if err != nil {
				// Keep the replacement's desired state and extensions available
				// for retry even if its Adapter cannot start or support a tool.
				_, saveErr := s.updateRuntimeState(id, agentruntime.Info{State: agentruntime.StateFailed})
				err = errors.Join(err, saveErr)
			}
		}()
	}
	if err := s.provisionRuntime(ctx, runtimeImpl, runtimeKind, agentruntime.ProvisionRequest{
		RuntimeID:            runtimeIDForAgentID(id),
		AgentID:              id,
		ParticipantID:        participantIDForAgent(name, id),
		AgentName:            name,
		Instructions:         instructions,
		TemplateInstructions: spec.TemplateInstructions,
		TemplateMemory:       spec.TemplateMemory,
		TemplateMemorySet:    spec.TemplateMemorySet,
		Profile:              runtimeProfile,
		RuntimeOptions:       utils.CloneAnyMap(spec.RuntimeOptions),
		MCPServers:           cloneMCPServers(spec.MCPServers),
		Credentials:          cloneStringMap(spec.RuntimeCredentials),
		InitShell:            spec.RuntimeInitShell,
		WorkspaceOverlay:     strings.TrimSpace(spec.FromTemplate),
		PrivateCredentials:   spec.workspaceSource != "",
	}); err != nil {
		return Agent{}, fmt.Errorf("provision worker runtime: %w", err)
	}

	if !sandboxed && !replacing {
		if err := s.persistStartingWorker(ctx, id, name, description, instructions, image, avatar, runtimeKind, runtimeName, sandboxed, storedProfile, spec, false); err != nil {
			return Agent{}, err
		}
		defer func() {
			if err != nil {
				_ = s.removeStartingWorker(ctx, id)
			}
		}()
	}
	if err := s.prepareExtensions(ctx, id); err != nil {
		return Agent{}, err
	}
	if isHostRuntimeKind(runtimeKind) {
		if err := s.installDefaultSystemSkills(id, runtimeKind); err != nil {
			return Agent{}, fmt.Errorf("install worker system skills: %w", err)
		}
		if spec.Skills != nil {
			if err := s.ReplaceSkills(ctx, id, spec.Skills); err != nil {
				return Agent{}, fmt.Errorf("apply worker skill selection: %w", err)
			}
		}
	}
	handle, err := runtimeImpl.New(ctx, agentruntime.Spec{
		PreserveSkills: spec.Skills != nil,
		RuntimeID:      runtimeIDForAgentID(id),
		AgentID:        id,
		AgentName:      name,
		Image:          image,
		Profile:        runtimeProfile,
	})
	if err != nil {
		return Agent{}, fmt.Errorf("create worker box: %w", err)
	}
	if _, exists := s.agentSnapshot(id); exists {
		if err := s.observeStartedExtensions(ctx, id); err != nil {
			return Agent{}, err
		}
	}
	info := agentruntime.Info{
		HandleID:  strings.TrimSpace(handle.HandleID),
		State:     agentruntime.StateRunning,
		CreatedAt: time.Now().UTC(),
	}

	return s.persistCreatedWorker(ctx, id, name, description, instructions, image, avatar, runtimeKind, runtimeName, sandboxed, storedProfile, spec, info)
}

func (s *Controller) persistStartingWorker(ctx context.Context, id, name, description, instructions, image, avatar, runtimeKind, runtimeName string, sandboxEnabled bool, profile AgentProfile, spec CreateAgentSpec, replacing bool) error {
	s.mu.Lock()

	previous, previousKey, exists := s.agentByIDLocked(id)
	if exists && !replacing {
		s.mu.Unlock()
		return fmt.Errorf("agent id %q already exists", id)
	}
	if s.hasNameLockedExcept(name, id) {
		s.mu.Unlock()
		return fmt.Errorf("agent name %q %w", name, identity.ErrNameExists)
	}

	worker := newWorkerAgent(id, name, description, instructions, image, avatar, runtimeKind, runtimeName, sandboxEnabled, profile, spec, agentruntime.Info{
		State:     agentruntime.StateCreated,
		CreatedAt: time.Now().UTC(),
	})
	worker.CreatedBy, worker.NamedBy = identityActor(ctx), identityActor(ctx)
	if exists {
		worker.CreatedBy, worker.NamedBy = previous.CreatedBy, previous.NamedBy
		if previous.Name != name {
			worker.NamedBy = identityActor(ctx)
		}
		worker.SkillStates = maps.Clone(previous.SkillStates)
	}
	if exists && previousKey != worker.ID {
		worker.RuntimeExtensions = cloneRawMessages(previous.RuntimeExtensions)
		delete(s.agents, previousKey)
	}
	s.putAgentLocked(worker.ID, worker)
	s.syncRuntimeRecordLocked(worker)
	err := s.saveLocked()
	if err != nil && exists {
		delete(s.agents, worker.ID)
		s.putAgentLocked(previousKey, previous)
		s.syncRuntimeRecordLocked(previous)
	}
	s.mu.Unlock()
	if err != nil {
		if !exists {
			_ = s.removeStartingWorker(ctx, id)
		}
		return err
	}
	return nil
}

func (s *Controller) removeStartingWorker(ctx context.Context, id string) error {
	s.mu.Lock()
	current, ok := s.agents[id]
	if ok && strings.TrimSpace(current.BoxID) == "" && strings.EqualFold(strings.TrimSpace(current.Status), string(agentruntime.StateCreated)) {
		delete(s.agents, id)
		s.clearRuntimeAvailabilityLocked(current.ID)
		s.deleteRuntimeRecordLocked(current.RuntimeID)
	}
	err := s.saveLocked()
	s.mu.Unlock()
	return err
}

func (s *Controller) persistCreatedWorker(ctx context.Context, id, name, description, instructions, image, avatar, runtimeKind, runtimeName string, sandboxEnabled bool, profile AgentProfile, spec CreateAgentSpec, info agentruntime.Info) (Agent, error) {
	s.mu.Lock()

	previous, _, exists := s.agentByIDLocked(id)
	if exists && !isStartingWorker(previous) && !(previous.Status == string(agentruntime.StateCreated) && previous.BoxID == info.HandleID) {
		s.mu.Unlock()
		return Agent{}, fmt.Errorf("agent id %q already exists", id)
	}
	if s.hasNameLockedExcept(name, id) {
		s.mu.Unlock()
		return Agent{}, fmt.Errorf("agent name %q %w", name, identity.ErrNameExists)
	}

	worker := newWorkerAgent(id, name, description, instructions, image, avatar, runtimeKind, runtimeName, sandboxEnabled, profile, spec, info)
	worker.CreatedBy, worker.NamedBy = identityActor(ctx), identityActor(ctx)
	if exists {
		worker.CreatedBy, worker.NamedBy = previous.CreatedBy, previous.NamedBy
		if previous.Name != name {
			worker.NamedBy = identityActor(ctx)
		}
		worker.SkillStates = maps.Clone(previous.SkillStates)
	}
	s.clearRuntimeAvailabilityLocked(worker.ID)
	s.putAgentLocked(worker.ID, worker)
	s.syncRuntimeRecordLocked(worker)
	previousDefaults := cloneProfile(s.profileDefaults)
	if worker.AgentProfile.ProfileComplete && !s.preserveModelDefaults {
		s.profileDefaults = profileDefaultsSnapshot(worker.AgentProfile)
	}
	if err := s.saveLocked(); err != nil {
		s.profileDefaults = previousDefaults
		if exists {
			s.putAgentLocked(worker.ID, previous)
			s.syncRuntimeRecordLocked(previous)
		} else {
			delete(s.agents, worker.ID)
			s.deleteRuntimeRecordLocked(worker.RuntimeID)
		}
		s.mu.Unlock()
		return Agent{}, err
	}
	created := *cloneAgent(&worker)
	s.mu.Unlock()
	return created, nil
}

func newWorkerAgent(id, name, description, instructions, image, avatar, runtimeKind, runtimeName string, sandboxEnabled bool, profile AgentProfile, spec CreateAgentSpec, info agentruntime.Info) Agent {
	createdAt := info.CreatedAt.UTC()
	if info.CreatedAt.IsZero() {
		createdAt = time.Now().UTC()
	}
	state := info.State
	if state == "" {
		state = agentruntime.StateRunning
	}
	prof := cloneProfile(profile)
	var agentRX map[string]any
	if len(spec.RuntimeOptions) > 0 {
		agentRX = utils.CloneAnyMap(spec.RuntimeOptions)
	}
	runtimeCfg, _ := agentruntime.RuntimeConfigFromSelection(runtimeKind, runtimeName, sandboxEnabled)
	resolvedRuntimeKind := runtimeCfg.LegacyKind()
	resolvedRuntimeName := runtimeCfg.Name
	worker := Agent{
		ID:              id,
		Name:            name,
		RuntimeID:       runtimeIDForAgentID(id),
		RuntimeKind:     resolvedRuntimeKind,
		RuntimeName:     resolvedRuntimeName,
		SandboxEnabled:  runtimeCfg.Sandboxed,
		Image:           image,
		Avatar:          strings.TrimSpace(avatar),
		BoxID:           strings.TrimSpace(info.HandleID),
		Description:     description,
		Instructions:    strings.TrimSpace(instructions),
		Status:          string(state),
		CreatedAt:       createdAt,
		UpdatedAt:       createdAt,
		RuntimeOptions:  agentRX,
		MCPServers:      cloneMCPServers(spec.MCPServers),
		Profile:         profileSelector(prof),
		AgentProfile:    prof,
		ProfileComplete: prof.ProfileComplete,
		Role:            RoleWorker,
	}
	worker.SourceTemplateRef = spec.sourceTemplateRef
	worker.workspaceSource = spec.workspaceSource
	worker.templateWorkspaceDir = spec.templateWorkspaceDir
	worker.SetRuntimeProvision(spec.RuntimeCredentials, spec.RuntimeInitShell)
	return worker
}

func isStartingWorker(a Agent) bool {
	return strings.TrimSpace(a.BoxID) == "" && strings.EqualFold(strings.TrimSpace(a.Status), string(agentruntime.StateCreated))
}

func isResolvedWorkspacePath(path string) bool {
	path = strings.TrimSpace(path)
	if path == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func (s *Controller) provisionRuntimeRequest(ctx context.Context, rt agentruntime.Runtime, runtimeKind string, req agentruntime.ProvisionRequest) error {
	if rt == nil {
		return fmt.Errorf("runtime is required")
	}
	servers, err := s.materializeRuntimeMCPServers(ctx, runtimeKind, req.AgentID, req.MCPServers)
	if err != nil {
		return err
	}
	req.MCPServers = servers

	provisioner, ok := rt.(agentruntime.Provisioner)
	if !ok {
		return nil
	}
	s.mu.RLock()
	seed := s.memoryTemplate
	s.mu.RUnlock()
	content, hasTemplate := req.TemplateMemory, req.TemplateMemorySet
	if seed != nil {
		req.TemplateMemory, req.TemplateMemorySet = "", false
	}
	if err := provisioner.Provision(ctx, req); err != nil {
		return err
	}
	if seed != nil && hasTemplate {
		return seed(req.AgentID, content)
	}
	return nil
}

func (s *Controller) provisionRuntime(ctx context.Context, rt agentruntime.Runtime, runtimeKind string, req agentruntime.ProvisionRequest) error {
	if err := s.provisionRuntimeRequest(ctx, rt, runtimeKind, req); err != nil {
		return err
	}
	// Host runtime 在创建和重建时安装默认技能；普通配置更新保留用户选择的技能列表。
	if isGatewayRuntimeKind(strings.TrimSpace(runtimeKind)) {
		if err := s.installDefaultSystemSkills(req.AgentID, runtimeKind); err != nil {
			return fmt.Errorf("install default system skills: %w", err)
		}
	}
	return nil
}

func (s *Controller) provisionRuntimeForAgent(ctx context.Context, rt agentruntime.Runtime, got Agent, workspaceOverlay string) error {
	credentials, _ := got.RuntimeProvision()
	if err := s.provisionRuntimeForAgentWithPrevious(ctx, rt, got, sortedStringKeys(credentials), workspaceOverlay); err != nil {
		return err
	}
	return s.finishCredentialMigration(ctx, got)
}

func (s *Controller) provisionRuntimeForAgentWithPrevious(ctx context.Context, rt agentruntime.Runtime, got Agent, previousCredentials []string, workspaceOverlay string) error {
	if s == nil || rt == nil {
		return nil
	}
	if !agentruntime.KeepInstalledSkills(ctx) && got.Role == RoleWorker && isHostRuntimeKind(got.RuntimeKind) {
		root, err := s.agentSkillsRoot(got.ID, got.RuntimeKind)
		if err != nil {
			return err
		}
		if err = skillbuiltin.UpgradeSystemCopies(ctx, root); err != nil {
			return err
		}
	}
	credentials, initShell := got.RuntimeProvision()
	return s.provisionRuntime(ctx, rt, strings.TrimSpace(got.RuntimeKind), agentruntime.ProvisionRequest{
		RuntimeID:           normalizeRuntimeID(got.RuntimeID, got.ID),
		AgentID:             strings.TrimSpace(got.ID),
		ParticipantID:       participantIDForAgent(got.Name, got.ID),
		AgentName:           strings.TrimSpace(got.Name),
		Instructions:        strings.TrimSpace(got.Instructions),
		Profile:             s.runtimeProfileForAgent(got),
		RuntimeOptions:      utils.CloneAnyMap(got.RuntimeOptions),
		MCPServers:          cloneMCPServers(got.MCPServers),
		Credentials:         credentials,
		PreviousCredentials: append([]string(nil), previousCredentials...),
		InitShell:           initShell,
		WorkspaceOverlay:    strings.TrimSpace(workspaceOverlay),
		PrivateCredentials:  got.workspaceSource != "",

		VerifyCredentialWrites: got.credentialMigration != nil,
	})
}

func participantIDForAgent(agentName, agentID string) string {
	agentID = strings.TrimSpace(agentID)
	if managerGatewayMatch(agentName, agentID) {
		return ManagerParticipantID
	}
	return participantIDFromAgentID(agentID)
}

func sortedStringKeys(values map[string]string) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

func ParticipantIDForAgent(agentName, agentID string) string {
	return participantIDForAgent(agentName, agentID)
}

func participantIDFromAgentID(agentID string) string {
	agentID = strings.TrimSpace(agentID)
	if strings.HasPrefix(agentID, AgentIDPrefix) {
		suffix := strings.TrimPrefix(agentID, AgentIDPrefix)
		if suffix != "" {
			return "pt-" + suffix
		}
	}
	if strings.HasPrefix(agentID, "u-") {
		suffix := strings.TrimPrefix(agentID, "u-")
		suffix = strings.TrimPrefix(suffix, AgentIDPrefix)
		if suffix != "" {
			return "pt-" + suffix
		}
	}
	return agentID
}

func (s *Controller) resolveManagerBaseURL(server config.ServerConfig) string {
	return resolveManagerBaseURLForSandboxProvider(server, s.sandboxProviderName())
}

func streamHostGatewayLogPaths(ctx context.Context, logPaths []string, follow bool, lines int, w io.Writer) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := streamGatewayLogFile(ctx, logPaths, follow, lines, w); err != nil {
		if follow && errors.Is(err, context.Canceled) {
			return nil
		}
		return err
	}
	return nil
}

func streamGatewayLogFile(ctx context.Context, logPaths []string, follow bool, lines int, w io.Writer) error {
	file, err := openGatewayLogFile(ctx, logPaths, follow)
	if err != nil {
		return err
	}
	defer func() {
		_ = file.Close()
	}()

	offset, err := writeLastGatewayLogLines(file, lines, w)
	if err != nil || !follow {
		return err
	}
	return followGatewayLogFile(ctx, file, offset, w)
}

func openGatewayLogFile(ctx context.Context, logPaths []string, follow bool) (*os.File, error) {
	if len(logPaths) == 0 {
		return nil, os.ErrNotExist
	}
	for {
		var notFound error
		for _, logPath := range logPaths {
			file, err := os.Open(logPath)
			if err == nil {
				return file, nil
			}
			if !errors.Is(err, os.ErrNotExist) {
				return nil, err
			}
			if notFound == nil {
				notFound = err
			}
		}
		if !follow {
			if notFound != nil {
				return nil, notFound
			}
			return nil, os.ErrNotExist
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(gatewayLogPoll):
		}
	}
}

func writeLastGatewayLogLines(file *os.File, lines int, w io.Writer) (int64, error) {
	info, err := file.Stat()
	if err != nil {
		return 0, err
	}
	size := info.Size()
	if size <= 0 {
		return 0, nil
	}
	data, err := readLastGatewayLogLines(file, size, lines)
	if err != nil {
		return 0, err
	}
	if len(data) > 0 {
		if _, err := w.Write(data); err != nil {
			return 0, err
		}
	}
	return size, nil
}

func readLastGatewayLogLines(file *os.File, size int64, lines int) ([]byte, error) {
	const chunkSize int64 = 4096

	var data []byte
	var newlineCount int
	pos := size
	for pos > 0 && (lines <= 0 || newlineCount <= lines) {
		readSize := chunkSize
		if pos < readSize {
			readSize = pos
		}
		pos -= readSize
		chunk := make([]byte, int(readSize))
		if _, err := file.ReadAt(chunk, pos); err != nil && !errors.Is(err, io.EOF) {
			return nil, err
		}
		data = append(chunk, data...)
		newlineCount += bytes.Count(chunk, []byte{'\n'})
	}
	return trimLastGatewayLogLines(data, lines), nil
}

func trimLastGatewayLogLines(data []byte, lines int) []byte {
	if lines <= 0 || len(data) == 0 {
		return data
	}
	seen := 0
	for idx := len(data) - 1; idx >= 0; idx-- {
		if data[idx] != '\n' {
			continue
		}
		if idx == len(data)-1 {
			continue
		}
		seen++
		if seen == lines {
			return data[idx+1:]
		}
	}
	return data
}

func followGatewayLogFile(ctx context.Context, file *os.File, offset int64, w io.Writer) error {
	ticker := time.NewTicker(gatewayLogPoll)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}

		info, err := file.Stat()
		if err != nil {
			return err
		}
		size := info.Size()
		if size < offset {
			offset = 0
		}
		if size == offset {
			continue
		}
		if _, err := file.Seek(offset, io.SeekStart); err != nil {
			return err
		}
		n, err := io.CopyN(w, file, size-offset)
		offset += n
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
	}
}

func (s *Controller) hydrateAgentStatus(ctx context.Context, a Agent) (out Agent) {
	a = *cloneAgent(&a)
	if s.checkSkillRecovery(a.ID) != nil {
		return s.withRuntimeAvailability(a)
	}
	defer func() {
		out = s.withRuntimeAvailability(out)
	}()
	if strings.TrimSpace(a.Name) == "" {
		logHydrateUnknownStatus(a, "validate_name", fmt.Errorf("agent name is required"))
		a.Status = string(sandbox.StateUnknown)
		return a
	}

	runtimeImpl, err := s.runtimeForKind(strings.TrimSpace(a.RuntimeKind))
	if err != nil {
		if strings.TrimSpace(a.RuntimeKind) != "" && !isHostRuntimeKind(a.RuntimeKind) {
			a.Status = StatusRuntimeUnavailable
			return a
		}
		return statusAfterHydrateFailure(a, "select_runtime", err)
	}
	info, err := s.runtimeInfo(ctx, runtimeImpl, runtimeHandleForAgent(a))
	if err != nil {
		a = statusAfterHydrateFailure(a, "read_runtime_info", err)
		s.recordRuntimeAvailabilityFromLifecycleError(a, err)
		return a
	}
	if agentruntime.HydrateTrustPersistedStopped(runtimeImpl) && strings.EqualFold(strings.TrimSpace(a.Status), string(sandbox.StateStopped)) {
		if strings.TrimSpace(info.HandleID) != "" {
			a.BoxID = info.HandleID
		}
		a.RuntimeID = normalizeRuntimeID(a.RuntimeID, a.ID)
		return a
	}
	if strings.TrimSpace(info.HandleID) != "" {
		a.BoxID = info.HandleID
	}
	a.RuntimeID = normalizeRuntimeID(a.RuntimeID, a.ID)
	if info.State != "" {
		a.Status = string(info.State)
	}
	return a
}

func statusAfterHydrateFailure(a Agent, stage string, err error) Agent {
	// An explicitly stopped host Agent may not have created a process or
	// runtime metadata yet.
	if sandbox.IsNotFound(err) && isHostRuntimeKind(a.RuntimeKind) &&
		a.DesiredState == DesiredStateStopped && a.Status == string(agentruntime.StateStopped) && strings.TrimSpace(a.BoxID) == "" {
		return a
	}
	if status := strings.TrimSpace(a.Status); status != "" {
		if !sandbox.IsNotFound(err) {
			logHydrateStaleStatus(a, stage, err)
			return a
		}
		if strings.EqualFold(status, "profile_incomplete") {
			return a
		}
	}
	logHydrateUnknownStatus(a, stage, err)
	a.Status = string(sandbox.StateUnknown)
	return a
}

func logHydrateStaleStatus(a Agent, stage string, err error) {
	if strings.TrimSpace(stage) == "" {
		stage = "unknown_stage"
	}
	attrs := []any{
		"agent_id", strings.TrimSpace(a.ID),
		"agent_name", strings.TrimSpace(a.Name),
		"agent_box_id", strings.TrimSpace(a.BoxID),
		"agent_status", strings.TrimSpace(a.Status),
		"stage", stage,
		"error", err,
	}
	if sandbox.IsBusy(err) {
		slog.Debug("agent status refresh skipped; sandbox runtime is busy", attrs...)
		return
	}
	slog.Warn("agent status refresh failed; keeping last known status",
		attrs...,
	)
}

func logHydrateUnknownStatus(a Agent, stage string, err error) {
	if strings.TrimSpace(stage) == "" {
		stage = "unknown_stage"
	}
	slog.Warn("agent status downgraded to unknown",
		"agent_id", strings.TrimSpace(a.ID),
		"agent_name", strings.TrimSpace(a.Name),
		"agent_box_id", strings.TrimSpace(a.BoxID),
		"stage", stage,
		"error", err,
	)
}

func (s *Controller) Close() error {
	s.mu.Lock()
	sandboxRuntimes := make(map[string]sandbox.Runtime, len(s.runtimes))
	for name, rt := range s.runtimes {
		sandboxRuntimes[name] = rt
		delete(s.runtimes, name)
	}
	s.mu.Unlock()

	var closeErr error
	for name, rt := range sandboxRuntimes {
		if err := rt.Close(); err != nil {
			closeErr = errors.Join(closeErr, fmt.Errorf("close sandbox runtime %q: %w", name, err))
		}
	}
	closeErr = errors.Join(closeErr, s.runtimeRegistry.Close(), s.driveMounts.Close())
	return closeErr
}

// ResetSandboxRuntimes drops cached sandbox clients so the next operation
// reloads environment-sensitive credentials, such as the active CSGHub site
// and access token.
func (s *Controller) ResetSandboxRuntimes() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	sandboxRuntimes := make(map[string]sandbox.Runtime, len(s.runtimes))
	for name, rt := range s.runtimes {
		sandboxRuntimes[name] = rt
		delete(s.runtimes, name)
	}
	s.mu.Unlock()

	var closeErr error
	for name, rt := range sandboxRuntimes {
		if err := rt.Close(); err != nil {
			closeErr = errors.Join(closeErr, fmt.Errorf("close sandbox runtime %q: %w", name, err))
		}
	}
	return closeErr
}

func (s *Controller) hasNameLocked(name string) bool {
	return s.hasNameLockedExcept(name, "")
}

func (s *Controller) hasNameLockedExcept(name, exceptID string) bool {
	for _, existing := range s.agents {
		if strings.TrimSpace(exceptID) != "" && strings.EqualFold(canonicalAgentID(existing.ID), canonicalAgentID(exceptID)) {
			continue
		}
		if strings.EqualFold(existing.Name, name) {
			return true
		}
	}
	return false
}

func (s *Controller) RuntimeRegistry() *registry.Registry {
	s.bindResources()
	return s.runtimeRegistry
}
