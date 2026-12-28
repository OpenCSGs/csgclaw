package dsh

import (
	"context"
	"csgclaw/internal/diagnostics"
	"csgclaw/internal/modelcap"
	"csgclaw/internal/modelusage"
	"csgclaw/internal/runtime/conversationconfig"
	skill "csgclaw/internal/skill/state"
	"csgclaw/internal/taskconfig"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"

	"csgclaw/internal/agentengine/contract"
	"csgclaw/internal/dshcli"
	"csgclaw/internal/identity"
	"csgclaw/internal/modelpreset"
	"csgclaw/internal/modelprovider"
	agentruntime "csgclaw/internal/runtime"
	runtimeinstructions "csgclaw/internal/runtime/instructions"
	runtimeworkspace "csgclaw/internal/runtime/workspace"
	larkextension "csgclaw/internal/runtimeextension/larkcli"
	templateembed "csgclaw/internal/template/embed"
)

const (
	hostStateDirName      = ".dsh"
	homeDirName           = "home"
	workspaceDirName      = "workspace"
	runtimeFileName       = "runtime.json"
	stderrFileName        = "stderr.log"
	settingsFileName      = "settings.yaml"
	sessionsDirName       = "sessions"
	patchFileName         = "csgclaw.patch.yml"
	contextPatchFileName  = "csgclaw-context.patch.yml"
	llmAPIKeyEnvName      = "CSGCLAW_DSH_LLM_API_KEY"
	permissionModeEnvName = "DSH_PERMISSION_MODE"
)

const runtimePatch = `- insert:
    - id: tool-present
      name: '@deepseek-ai/dsh-tool-present'
`

type AgentRef struct {
	SkillStates    map[string]skill.State
	ID             string
	Name           string
	RuntimeID      string
	Instructions   string
	RuntimeOptions map[string]any
	MCPServers     map[string]any
	Profile        agentruntime.Profile
}

type BinaryResolver func(context.Context) (dshcli.Info, error)

type Dependencies struct {
	DisableNativeMemory   bool
	ResolveRoomProfile    func(string, string, taskconfig.Config) (agentruntime.Profile, error)
	ResolveBinary         BinaryResolver
	ResolveAgent          func(agentruntime.Handle) (AgentRef, error)
	MaterializeMCPServers func(context.Context, string, map[string]any) (map[string]any, error)
	AgentHome             func(string) (string, error)
}

type Runtime struct {
	conversationSettings sync.Map
	deps                 Dependencies

	mu                       sync.Mutex
	mcpRefreshMu             sync.Mutex
	mcpCatalogMu             sync.RWMutex
	mcpCatalogRevisions      map[string]uint64
	mcpCatalogRevisionSource func(string) uint64
	processes                map[string]*process
	roots                    map[string]string
	pending                  map[string]*pendingPermission
	nextPerm                 uint64
}

type process struct {
	stopping             bool
	presentUnavailable   bool
	diagnosticObserver   *diagnostics.RuntimeObserver
	cleanupErr           error
	contextUsage         map[string]modelcap.ContextUsage
	cmd                  *exec.Cmd
	stdin                io.WriteCloser
	client               *acpClient
	stderr               *diagnostics.StderrLog
	root                 string
	workspace            string
	profile              agentruntime.Profile
	imagePrompts         bool
	mcp                  []acpMCPServer
	mcpCatalogRevision   uint64
	meta                 runtimeMetadata
	environment          []string
	extensionDigests     map[string]string
	extensionExecutables map[string]string
	done                 chan struct{}

	metadataMu          sync.Mutex
	mu                  sync.Mutex
	active              map[string]*activeTurn
	inFlightTurns       int
	ready               map[string]bool
	appMCPSessionTokens map[string]string
}

type activeTurn struct {
	ctx              context.Context
	tokenUsage       modelusage.Usage
	tokenRequests    map[string]bool
	diagnostic       *diagnostics.Record
	contextExceeded  bool
	compactionFailed bool
	request          contract.TurnRequest
	sink             contract.EventSink
	seq              uint64
	output           strings.Builder
	thoughtPrefixes  map[string][]int64
	tools            map[string]contract.ToolActivity
	presentedFiles   []presentedFile
	presentedPaths   map[string]bool
	interactionError *contract.TurnError
	nativeStopReason string
	nativeError      *contract.TurnError
}

type presentedFile struct {
	Path string
}

type pendingPermission struct {
	diagnostic     *diagnostics.Record
	diagnosticSpan string
	runtimeID      string
	conversation   contract.ConversationKey
	request        contract.InteractionRequest
	requestID      json.RawMessage
	client         *acpClient
	allowedOptions map[string]bool
}

type runtimeMetadata struct {
	RuntimeID      string             `json:"runtime_id"`
	AgentID        string             `json:"agent_id"`
	Executable     string             `json:"executable"`
	Version        string             `json:"version"`
	PermissionMode string             `json:"permission_mode,omitempty"`
	Generation     string             `json:"generation,omitempty"`
	WorkspaceDir   string             `json:"workspace_dir,omitempty"`
	PID            int                `json:"pid,omitempty"`
	State          agentruntime.State `json:"state"`
	CreatedAt      time.Time          `json:"created_at"`
	Sessions       map[string]string  `json:"sessions,omitempty"`
}

var (
	_ agentruntime.Runtime                     = (*Runtime)(nil)
	_ agentruntime.Provisioner                 = (*Runtime)(nil)
	_ agentruntime.LogStreamer                 = (*Runtime)(nil)
	_ agentruntime.RuntimeOptionSchemaProvider = (*Runtime)(nil)
	_ agentruntime.RuntimeConfigController     = (*Runtime)(nil)
	_ agentruntime.MCPServersController        = (*Runtime)(nil)
	_ agentruntime.MCPServersReconciler        = (*Runtime)(nil)
	_ contract.ConversationProvider            = (*Runtime)(nil)
	_ io.Closer                                = (*Runtime)(nil)
)

func New(deps Dependencies) *Runtime {
	if deps.ResolveBinary == nil {
		deps.ResolveBinary = func(ctx context.Context) (dshcli.Info, error) {
			return (dshcli.Provider{}).Resolve(ctx)
		}
	}
	return &Runtime{
		deps:      deps,
		processes: map[string]*process{},
		roots:     map[string]string{},
		pending:   map[string]*pendingPermission{},
	}
}

func (r *Runtime) Kind() string { return agentruntime.KindDSH }

func (r *Runtime) Layout(agentHome string) agentruntime.Layout {
	root := filepath.Join(agentHome, hostStateDirName)
	return agentruntime.Layout{
		WorkspaceRoot:    filepath.Join(root, workspaceDirName),
		SkillsRoot:       filepath.Join(root, homeDirName, "skills"),
		InstructionsPath: filepath.Join(root, homeDirName, "AGENTS.md"),
		HostLogPaths:     []string{filepath.Join(root, stderrFileName)},
	}
}

func (r *Runtime) ensureRuntimeDirs(agentHome string) (agentruntime.Layout, error) {
	layout := r.Layout(agentHome)
	root := filepath.Dir(layout.WorkspaceRoot)
	for _, path := range []string{root, layout.WorkspaceRoot, filepath.Join(root, homeDirName)} {
		if err := os.MkdirAll(path, 0o755); err != nil {
			return agentruntime.Layout{}, fmt.Errorf("create DSH runtime dir %s: %w", path, err)
		}
	}
	return layout, nil
}

func (r *Runtime) Conversation(runtimeID string) contract.RuntimeConversation {
	return r.configuredConversation(strings.TrimSpace(runtimeID))
}

func (r *Runtime) Provision(ctx context.Context, req agentruntime.ProvisionRequest) error {
	agentID := identity.CanonicalAgentID(req.AgentID)
	if agentID == "" || r.deps.AgentHome == nil {
		return fmt.Errorf("DSH agent home resolver is required")
	}
	if err := validateExecutionProfile(req.Profile); err != nil {
		return err
	}
	agentHome, err := r.deps.AgentHome(agentID)
	if err != nil {
		return err
	}
	layout, err := r.ensureRuntimeDirs(agentHome)
	if err != nil {
		return err
	}
	root := filepath.Dir(layout.WorkspaceRoot)
	if err := runtimeworkspace.EnsureEmbeddedWorkspace(ctx, templateembed.DSHWorkerRoot, layout.WorkspaceRoot); err != nil {
		return fmt.Errorf("seed DSH worker workspace: %w", err)
	}
	overlay := strings.TrimSpace(req.WorkspaceOverlay)
	if overlay != "" {
		if err := runtimeworkspace.OverlayWorkspaceTree(overlay, layout.WorkspaceRoot); err != nil {
			return fmt.Errorf("overlay DSH worker workspace: %w", err)
		}
	}
	if overlay != "" && !agentruntime.KeepInstalledSkills(ctx) {
		templateSkills := filepath.Join(overlay, "skills")
		if info, statErr := os.Stat(templateSkills); statErr == nil && info.IsDir() {
			if err := runtimeworkspace.OverlayWorkspaceTree(templateSkills, layout.SkillsRoot); err != nil {
				return fmt.Errorf("install DSH template skills: %w", err)
			}
		} else if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
			return fmt.Errorf("inspect DSH template skills: %w", statErr)
		}
	}
	seededBase, removeSeed, err := embeddedWorkspaceInstructions(root)
	if err != nil {
		return err
	}
	base := stripManagedInstructions(req.TemplateInstructions)
	if base == "" {
		if data, readErr := os.ReadFile(layout.InstructionsPath); readErr == nil {
			base = stripManagedInstructions(string(data))
		} else if !errors.Is(readErr, os.ErrNotExist) {
			return fmt.Errorf("read DSH home instructions: %w", readErr)
		}
	}
	if base == "" {
		base = seededBase
	}
	fragments, err := managedExtensionInstructions(filepath.Join(root, homeDirName))
	if err != nil {
		return fmt.Errorf("read DSH Runtime extensions: %w", err)
	}
	block := runtimeinstructions.RenderRuntimeAgentsInstructionsBlockWithOptions(agentID, req.Instructions, runtimeinstructions.RuntimeManagedInstructionsOptions{Extensions: fragments})
	document := mergeDSHInstructionsDocument(base, block)
	if err := os.WriteFile(layout.InstructionsPath, []byte(document), 0o644); err != nil {
		return fmt.Errorf("write DSH AGENTS.md: %w", err)
	}
	if removeSeed {
		if err := os.Remove(filepath.Join(layout.WorkspaceRoot, "AGENTS.md")); err != nil {
			return fmt.Errorf("remove duplicate DSH workspace instructions: %w", err)
		}
	}
	if err := writeStandingInstructions(root, agentID, req.AgentName, req.Profile.Env["CSGCLAW_CLI"]); err != nil {
		return err
	}
	if err := writeSettings(filepath.Join(root, homeDirName, settingsFileName), req.Profile); err != nil {
		return err
	}
	options, _ := DecodeRuntimeOptions(req.RuntimeOptions)
	if err := writeRuntimePatch(filepath.Join(root, patchFileName), req.Profile, req.RuntimeOptions, "", options.PermissionMode, layout.WorkspaceRoot); err != nil {
		return err
	}
	if !r.deps.DisableNativeMemory {
		if err := provisionMemory(root, req); err != nil {
			return fmt.Errorf("provision DSH memory: %w", err)
		}
	}
	r.mu.Lock()
	r.roots[strings.TrimSpace(req.RuntimeID)] = root
	r.mu.Unlock()
	return nil
}

func stripManagedInstructions(current string) string {
	start, end := runtimeinstructions.AgentsInstructionsBlockMarkers()
	startAt := strings.Index(current, start)
	if startAt < 0 {
		return strings.TrimSpace(current)
	}
	endAt := strings.Index(current[startAt:], end)
	if endAt < 0 {
		return strings.TrimSpace(current[:startAt])
	}
	endAt = startAt + endAt + len(end)
	return strings.TrimSpace(current[:startAt] + current[endAt:])
}

func writeSettings(path string, profile agentruntime.Profile) error {
	profile = profile.Normalized()
	settings := map[string]any{"llm-deepseek": dshProviderSettings(profile)}
	data, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return fmt.Errorf("encode DSH settings: %w", err)
	}
	data = append(data, '\n')
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return fmt.Errorf("write DSH settings: %w", err)
	}
	return nil
}

func writeRuntimePatch(path string, profile agentruntime.Profile, options map[string]any, generation, permissionMode, workspaceRoot string) error {
	enabled := profile.AutoCompact == nil || *profile.AutoCompact
	bridgePath := filepath.Join(filepath.Dir(path), "context-bridge.mjs")
	if err := os.WriteFile(bridgePath, []byte(contextBridgeModule), 0o600); err != nil {
		return err
	}
	providerConfig, err := json.Marshal(dshProviderSettings(profile))
	if err != nil {
		return err
	}
	patch := fmt.Sprintf("- id: llm-deepseek\n  config: %s\n- id: acp\n  config:\n    provider: deepseek-official\n    model: %q\n- id: compaction-basic\n  config:\n    thresholdRatio: 0.75\n    maxOverflowRetries: 1\n    auto: %t\n- insert:\n    - id: csgclaw-context\n      name: %q\n", providerConfig, profile.ModelID, enabled, moduleFileURL(bridgePath))
	patch += fmt.Sprintf("\n- id: skill-filesystem\n  config:\n    dshHome: %q\n    includeDefaultRoots: true\n", filepath.Join(filepath.Dir(path), "skill-view"))
	patch += permissionPatch(generation, permissionMode, workspaceRoot)
	if err := os.WriteFile(filepath.Join(filepath.Dir(path), contextPatchFileName), []byte(patch+disabledBuiltinToolPatch(options)), 0o600); err != nil {
		return err
	}

	if err := os.WriteFile(path, []byte(runtimePatch), 0o600); err != nil {
		return fmt.Errorf("write CSGClaw DSH patch: %w", err)
	}
	return nil
}

// permissionPatch pins the sandbox and approval policy for DSH generations
// that resolve permissions through the permission-presets plugin. Legacy
// releases keep reading DSH_PERMISSION_MODE from the environment.
func permissionPatch(generation, permissionMode, workspaceRoot string) string {
	if generation != dshcli.GenerationModern {
		return ""
	}
	sandbox, approval := PermissionModeWorkspaceWrite, "ask"
	switch strings.TrimSpace(permissionMode) {
	case PermissionModeReadOnly:
		sandbox = PermissionModeReadOnly
	case PermissionModeWorkspaceWrite:
		sandbox = PermissionModeWorkspaceWrite
	case PermissionModeDangerFullAccess:
		sandbox, approval = PermissionModeDangerFullAccess, "never"
	}
	return fmt.Sprintf("- id: sandbox-policy\n  config:\n    mode: %q\n    workspaceRoot: %q\n- id: approval\n  config:\n    policy: %q\n- id: permission\n  config:\n    presets:\n      read-only: { sandbox: read-only, approval: ask }\n      workspace-write: { sandbox: workspace-write, approval: ask }\n      danger-full-access: { sandbox: danger-full-access, approval: never }\n", sandbox, workspaceRoot, approval)
}

func (r *Runtime) New(ctx context.Context, spec agentruntime.Spec) (agentruntime.Handle, error) {
	h := agentruntime.Handle{RuntimeID: strings.TrimSpace(spec.RuntimeID), HandleID: strings.TrimSpace(spec.RuntimeID)}
	if _, err := r.start(ctx, h, &spec); err != nil {
		return agentruntime.Handle{}, err
	}
	return h, nil
}

func (r *Runtime) Start(ctx context.Context, h agentruntime.Handle) (agentruntime.State, error) {
	return r.start(ctx, h, nil)
}

func (r *Runtime) start(ctx context.Context, h agentruntime.Handle, spec *agentruntime.Spec) (agentruntime.State, error) {
	runtimeID := strings.TrimSpace(h.RuntimeID)
	if runtimeID == "" {
		return agentruntime.StateUnknown, fmt.Errorf("DSH runtime id is required")
	}
	r.mu.Lock()
	if existing := r.processes[runtimeID]; processRunning(existing) {
		r.mu.Unlock()
		return agentruntime.StateRunning, nil
	}
	r.mu.Unlock()
	if r.deps.ResolveAgent == nil || r.deps.AgentHome == nil {
		return agentruntime.StateUnknown, fmt.Errorf("DSH runtime dependencies are incomplete")
	}
	ref, err := r.resolveAgent(h)
	if err != nil {
		return agentruntime.StateUnknown, err
	}
	if spec != nil && !executionProfileComplete(ref.Profile) {
		ref.Profile = spec.Profile
	}
	ref.Profile = ref.Profile.Normalized()
	if err := validateExecutionProfile(ref.Profile); err != nil {
		return agentruntime.StateUnknown, err
	}
	opts, err := DecodeRuntimeOptions(ref.RuntimeOptions)
	if err != nil {
		return agentruntime.StateUnknown, err
	}
	binary, err := r.deps.ResolveBinary(ctx)
	if err != nil {
		return agentruntime.StateUnknown, err
	}
	// The effective profile may come from a room or task override applied while
	// the previous process was running, so the public start path has to re-check
	// the protocol against the binary it is about to launch.
	if err := ensureAgentProfileProtocolSupported(ref.Profile, binary.Version); err != nil {
		return agentruntime.StateUnknown, err
	}
	generation := dshcli.Generation(binary.Version)
	agentHome, err := r.deps.AgentHome(identity.CanonicalAgentID(ref.ID))
	if err != nil {
		return agentruntime.StateUnknown, err
	}
	layout, err := r.ensureRuntimeDirs(agentHome)
	if err != nil {
		return agentruntime.StateUnknown, err
	}
	workspace, err := ResolveWorkspaceDir(agentHome, ref.RuntimeOptions)
	if err != nil {
		return agentruntime.StateUnknown, err
	}
	if info, statErr := os.Stat(workspace); statErr != nil {
		return agentruntime.StateUnknown, fmt.Errorf("open DSH workspace %s: %w", workspace, statErr)
	} else if !info.IsDir() {
		return agentruntime.StateUnknown, fmt.Errorf("DSH workspace %s is not a directory", workspace)
	}
	root := filepath.Dir(layout.WorkspaceRoot)
	servers, mcpRevision, err := r.runtimeMCPServers(ctx, ref.ID, ref.Profile, ref.MCPServers)
	if err != nil {
		return agentruntime.StateUnknown, err
	}
	mcpServers, err := buildACPMCPServers(servers)
	if err != nil {
		return agentruntime.StateUnknown, err
	}
	if r.deps.ResolveRoomProfile != nil {
		if err := conversationconfig.ImportLegacy(agentHome, hostStateDirName, runtimeFileName, []string{"sessions"}, []string{"home/sessions", "home/storages/session_projcache/sessions"}); err != nil {
			return agentruntime.StateUnknown, err
		}
	}

	meta := runtimeMetadata{RuntimeID: runtimeID, AgentID: ref.ID, Executable: binary.Path, Version: binary.Version, PermissionMode: opts.PermissionMode, Generation: generation, WorkspaceDir: workspace, State: agentruntime.StateCreated, CreatedAt: time.Now().UTC(), Sessions: map[string]string{}}
	if persisted, readErr := readMetadata(root); readErr == nil {
		meta.CreatedAt = persisted.CreatedAt
		var configChanged bool
		meta.Sessions, configChanged = sessionsForRuntimeConfig(persisted, generation, opts.PermissionMode, workspace, layout.WorkspaceRoot)
		if r.deps.ResolveRoomProfile != nil && persistedGeneration(persisted) == generation {
			meta.Sessions = persisted.Sessions
			configChanged = false
		}
		if configChanged && len(persisted.Sessions) > 0 {
			slog.Info("DSH workspace, permission mode, or runtime generation changed; starting fresh sessions", "runtime_id", runtimeID, "previous_mode", persistedPermissionMode(persisted), "permission_mode", opts.PermissionMode, "previous_workspace", persistedWorkspaceDir(persisted, layout.WorkspaceRoot), "workspace", workspace, "previous_generation", persistedGeneration(persisted), "generation", generation, "session_count", len(persisted.Sessions))
		}
	} else if !errors.Is(readErr, os.ErrNotExist) {
		return agentruntime.StateUnknown, readErr
	}
	if meta.Sessions == nil {
		meta.Sessions = map[string]string{}
	}
	if err := writeStandingInstructions(root, ref.ID, ref.Name, ref.Profile.Env["CSGCLAW_CLI"]); err != nil {
		return agentruntime.StateUnknown, err
	}
	settingsPath := filepath.Join(root, homeDirName, settingsFileName)
	if generation == dshcli.GenerationModern {
		// 0.1.7+ imports a legacy settings.yaml into the active profile and
		// renames it; a stale copy from an older runtime would shadow the
		// runtime patch. Drop both the file and its import marker so a
		// downgrade/upgrade never resurrects the legacy protocol config.
		for _, stale := range []string{settingsPath, settingsPath + ".imported"} {
			if err := os.Remove(stale); err != nil && !errors.Is(err, os.ErrNotExist) {
				return agentruntime.StateUnknown, fmt.Errorf("remove legacy DSH settings: %w", err)
			}
		}
	} else if err := writeSettings(settingsPath, ref.Profile); err != nil {
		return agentruntime.StateUnknown, err
	}
	if err := writeRuntimePatch(filepath.Join(root, patchFileName), ref.Profile, ref.RuntimeOptions, generation, opts.PermissionMode, workspace); err != nil {
		return agentruntime.StateUnknown, err
	}
	if !r.deps.DisableNativeMemory {
		if err := writeMemoryPatch(root, ref.RuntimeOptions, ref.Profile); err != nil {
			return agentruntime.StateUnknown, err
		}
	}
	if err := projectSkills(root, layout.SkillsRoot, ref.SkillStates); err != nil {
		return agentruntime.StateUnknown, err
	}
	projections, err := r.ExtensionProjections(ref.ID)
	if err != nil {
		return agentruntime.StateUnknown, err
	}
	if err := r.renderExtensionInstructions(ctx, layout.InstructionsPath, ref.ID, &ref.Instructions, projections); err != nil {
		return agentruntime.StateUnknown, err
	}
	environment, extensionDigests, err := buildEnvironmentWithExtensions(ref.Profile, filepath.Join(root, homeDirName), opts.PermissionMode, generation, projections)
	if err != nil {
		return agentruntime.StateUnknown, err
	}
	environment = agentruntime.WithLocalProxyBypass(environment, ref.Profile.Env["CSGCLAW_BASE_URL"])
	extensionExecutables := managedExtensionExecutables(projections)
	enablePresent := agentruntime.ToolEnabled(ref.RuntimeOptions, presentToolControl)
	proc, err := r.launch(ctx, root, workspace, binary.Path, ref.Profile, mcpServers, meta, environment, extensionDigests, extensionExecutables, enablePresent)
	if err != nil && enablePresent {
		patchErr := err
		slog.Warn("DSH present tool overlay unavailable; retrying base ACP profile", "runtime_id", runtimeID, "version", binary.Version, "error", patchErr)
		proc, err = r.launch(ctx, root, workspace, binary.Path, ref.Profile, mcpServers, meta, environment, extensionDigests, extensionExecutables, false)
		if err != nil {
			return agentruntime.StateUnknown, errors.Join(patchErr, err)
		}
		proc.presentUnavailable = true
	}
	if err != nil {
		return agentruntime.StateUnknown, err
	}
	proc.mcpCatalogRevision = mcpRevision
	r.mu.Lock()
	r.processes[runtimeID] = proc
	r.roots[runtimeID] = root
	r.mu.Unlock()
	return agentruntime.StateRunning, nil
}

func (r *Runtime) launch(ctx context.Context, root, workspace, binary string, profile agentruntime.Profile, mcp []acpMCPServer, meta runtimeMetadata, environment []string, extensionDigests, extensionExecutables map[string]string, enablePresent bool) (*process, error) {
	stderr, err := os.OpenFile(filepath.Join(root, stderrFileName), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open DSH stderr log: %w", err)
	}
	stderrOffset := int64(0)
	if info, statErr := stderr.Stat(); statErr == nil {
		stderrOffset = info.Size()
	}
	args := dshLaunchArgs(root, enablePresent)
	if r.deps.DisableNativeMemory {
		args = append(args[:4], args[6:]...)
	}
	cmd := exec.Command(binary, args...)
	configureProcessGroup(cmd)
	cmd.Dir = workspace
	cmd.Env = environment
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		stderr.Close()
		return nil, err
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		stderr.Close()
		return nil, err
	}
	workerLog, err := diagnostics.StartWithStderr(cmd, stderr, "dsh", meta.RuntimeID)
	if err != nil {
		stderr.Close()
		diagnostics.ReportFailure(ctx, "runtime.process_start", err, map[string]any{"runtime_id": meta.RuntimeID, "stderr_path": stderr.Name()})
		return nil, fmt.Errorf("start DSH ACP process: %w", err)
	}
	client := newACPClient(stdout, stdin)
	proc := &process{
		diagnosticObserver: workerLog.Observer, cmd: cmd, stdin: stdin, client: client, stderr: workerLog, root: root, workspace: workspace, profile: profile.Normalized(), mcp: mcp, meta: meta, environment: append([]string(nil), environment...), extensionDigests: extensionDigests, extensionExecutables: extensionExecutables, done: make(chan struct{}), active: map[string]*activeTurn{}, ready: map[string]bool{}}
	client.setHandlers(
		func(request serverRequest) { r.handleServerRequest(proc, request) },
		func(note notification) { r.handleNotification(proc, note) },
	)
	var initialized struct {
		ProtocolVersion   int `json:"protocolVersion"`
		AgentCapabilities struct {
			PromptCapabilities struct {
				Image bool `json:"image"`
			} `json:"promptCapabilities"`
			MCPCapabilities struct {
				HTTP bool `json:"http"`
			} `json:"mcpCapabilities"`
		} `json:"agentCapabilities"`
	}
	// Cold Node.js startup must fit inside the caller's startup budget.
	initCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if err := client.call(initCtx, "initialize", map[string]any{"protocolVersion": 1, "clientCapabilities": map[string]any{}}, &initialized, nil); err != nil {
		_ = terminateProcessTree(cmd.Process.Pid, true)
		_ = cmd.Wait()
		_ = workerLog.Close()
		return nil, fmt.Errorf("initialize DSH ACP: %w", err)
	}
	if initialized.ProtocolVersion != 1 {
		_ = terminateProcessTree(cmd.Process.Pid, true)
		_ = cmd.Wait()
		_ = workerLog.Close()
		return nil, fmt.Errorf("DSH ACP protocol version %d is unsupported", initialized.ProtocolVersion)
	}
	if requiresHTTPMCP(mcp) && !initialized.AgentCapabilities.MCPCapabilities.HTTP {
		_ = terminateProcessTree(cmd.Process.Pid, true)
		_ = cmd.Wait()
		_ = workerLog.Close()
		return nil, fmt.Errorf("DSH ACP does not advertise HTTP MCP support required by this Agent")
	}
	// DSH only warns on stderr when an entry fails to activate, then serves the
	// ACP handshake anyway. Treat a failed LLM provider entry as a launch error
	// so the UI reports the runtime as broken instead of showing it online while
	// every message fails.
	if activationErr := dshActivationError(stderr.Name(), stderrOffset); activationErr != nil {
		_ = terminateProcessTree(cmd.Process.Pid, true)
		_ = cmd.Wait()
		_ = workerLog.Close()
		slog.Error("DSH runtime failed to activate a required entry", "runtime_id", meta.RuntimeID, "version", meta.Version, "error", activationErr)
		diagnostics.ReportFailure(ctx, "runtime.activation", activationErr, map[string]any{"runtime_id": meta.RuntimeID, "version": meta.Version, "stderr_path": stderr.Name()})
		return nil, activationErr
	}
	proc.imagePrompts = initialized.AgentCapabilities.PromptCapabilities.Image
	if err := proc.updateMetadata(func(meta *runtimeMetadata) {
		meta.PID = cmd.Process.Pid
		meta.State = agentruntime.StateRunning
	}); err != nil {
		_ = terminateProcessTree(cmd.Process.Pid, true)
		_ = cmd.Wait()
		_ = workerLog.Close()
		return nil, err
	}
	proc.diagnosticObserver.Bind(ctx)
	defer proc.diagnosticObserver.End(ctx)
	go r.waitProcess(proc)
	return proc, nil
}

func dshLaunchArgs(root string, enablePresent bool) []string {
	args := []string{"--profile", "acp", "--patch", filepath.Join(root, contextPatchFileName), "--patch", filepath.Join(root, memoryPatchFileName)}
	if enablePresent {
		args = append(args, "--patch", filepath.Join(root, patchFileName))
	}
	return args
}

// dshActivationError reports a DeepSeek LLM provider that DSH could not
// activate. Other failed entries stay non-fatal because the ACP session still
// works without them.
func dshActivationError(path string, offset int64) error {
	file, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || info.Size() <= offset {
		return nil
	}
	const limit = 1 << 20
	data, err := io.ReadAll(io.NewSectionReader(file, offset, min(info.Size()-offset, limit)))
	if err != nil || len(data) == 0 {
		return nil
	}
	text := string(data)
	lower := strings.ToLower(text)
	if !strings.Contains(lower, "protocol is not configurable") &&
		!(strings.Contains(lower, "llm-deepseek") && strings.Contains(lower, "did not activate")) {
		return nil
	}
	detail := ""
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		lowerLine := strings.ToLower(line)
		if strings.Contains(lowerLine, "protocol is not configurable") || (strings.Contains(lowerLine, "llm-deepseek") && strings.Contains(lowerLine, "did not activate")) {
			detail = line
			break
		}
	}
	if detail == "" {
		detail = "llm-deepseek entry did not activate"
	}
	return fmt.Errorf("DSH LLM provider failed to activate: %s", detail)
}

func requiresHTTPMCP(servers []acpMCPServer) bool {
	for _, server := range servers {
		if server.Type == "http" {
			return true
		}
	}
	return false
}

func buildEnvironment(profile agentruntime.Profile, home, permissionMode, generation string) []string {
	blocked := map[string]bool{
		"DSH_HOME": true, "DSH_AGENTS_HOME": true, llmAPIKeyEnvName: true, permissionModeEnvName: true,
		"LARKSUITE_CLI_CONFIG_DIR": true, "LARK_CHANNEL": true, "LARK_CHANNEL_HOME": true,
		"LARK_CHANNEL_PROFILE": true, "LARK_CHANNEL_CONFIG": true,
	}
	values := make(map[string]string, len(os.Environ())+len(profile.Env)+4)
	for _, item := range os.Environ() {
		key, value, found := strings.Cut(item, "=")
		if !found {
			continue
		}
		if !blocked[agentruntime.CanonicalEnvironmentKey(key)] && !agentruntime.IsManagedAgentEnvironmentKey(key) && !larkextension.IsConfigurationEnv(key) {
			values[key] = value
		}
	}
	for key, value := range profile.Env {
		key = strings.TrimSpace(key)
		if key != "" && !blocked[agentruntime.CanonicalEnvironmentKey(key)] && !larkextension.IsConfigurationEnv(key) {
			values[key] = value
		}
	}
	values["LARKSUITE_CLI_CONFIG_DIR"] = larkextension.DisabledConfigDir(home)
	values["DSH_HOME"] = home
	values["DSH_AGENTS_HOME"] = filepath.Join(home, "agents")
	values[llmAPIKeyEnvName] = profile.APIKey
	// 0.1.7+ reads the sandbox/approval pair from the patched permission
	// presets instead; exporting the legacy variable would be ignored there and
	// could mislead diagnostics that still inspect the environment.
	if generation != dshcli.GenerationModern {
		values[permissionModeEnvName] = permissionMode
	}
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	env := make([]string, 0, len(keys))
	for _, key := range keys {
		env = append(env, key+"="+values[key])
	}
	return env
}

func buildEnvironmentWithExtensions(profile agentruntime.Profile, home, permissionMode, generation string, projections []agentruntime.ExtensionProjection) ([]string, map[string]string, error) {
	return agentruntime.MergeExtensionEnvironment(buildEnvironment(profile, home, permissionMode, generation), profile.Env, projections)
}

func (r *Runtime) waitProcess(proc *process) {
	waitErr := proc.cmd.Wait()
	cleanupErr := terminateProcessTree(proc.cmd.Process.Pid, true)
	proc.mu.Lock()
	proc.cleanupErr = cleanupErr
	proc.mu.Unlock()
	code := 0
	if waitErr != nil {
		code = 1
		var exit *exec.ExitError
		if errors.As(waitErr, &exit) {
			code = exit.ExitCode()
		}
	}
	proc.stderr.Drain()
	proc.diagnosticObserver.Exit(code, waitErr, cleanupErr)
	_ = proc.stderr.Close()
	_ = proc.updateMetadata(func(meta *runtimeMetadata) {
		if cleanupErr == nil {
			meta.PID = 0
		}
		meta.State = agentruntime.StateExited
	})
	r.mu.Lock()
	if cleanupErr == nil && r.processes[proc.meta.RuntimeID] == proc {
		delete(r.processes, proc.meta.RuntimeID)
	}
	r.mu.Unlock()
	_ = os.Remove(filepath.Join(proc.root, "context-control.json"))
	close(proc.done)
}

func (r *Runtime) Stop(ctx context.Context, h agentruntime.Handle) (agentruntime.State, error) {
	runtimeID := strings.TrimSpace(h.RuntimeID)
	r.mu.Lock()
	proc := r.processes[runtimeID]
	if proc != nil {
		proc.mu.Lock()
		proc.stopping = true
		proc.mu.Unlock()
	}
	r.mu.Unlock()
	if proc == nil {
		root, err := r.rootFor(h)
		if err != nil {
			return agentruntime.StateUnknown, err
		}
		meta, err := readMetadata(root)
		if errors.Is(err, os.ErrNotExist) {
			return agentruntime.StateStopped, nil
		}
		if err != nil {
			return agentruntime.StateUnknown, err
		}
		if meta.PID > 0 {
			if err := terminateProcessTree(meta.PID, true); err != nil {
				return agentruntime.StateUnknown, err
			}
			meta.PID = 0
			meta.State = agentruntime.StateStopped
			if err := writeMetadata(root, meta); err != nil {
				return agentruntime.StateUnknown, err
			}
		}
		return agentruntime.StateStopped, nil
	}
	_ = proc.stdin.Close()
	exited := false
	select {
	case <-proc.done:
		exited = true
	case <-ctx.Done():
	case <-time.After(3 * time.Second):
	}
	if !exited {
		_ = terminateProcessTree(proc.cmd.Process.Pid, false)
		select {
		case <-proc.done:
			exited = true
		case <-time.After(500 * time.Millisecond):
		}
	}
	if !exited {
		_ = terminateProcessTree(proc.cmd.Process.Pid, true)
		select {
		case <-proc.done:
			exited = true
		case <-time.After(time.Second):
		}
	}
	if !exited {
		return agentruntime.StateUnknown, fmt.Errorf("DSH process tree did not exit")
	}
	if err := terminateProcessTree(proc.cmd.Process.Pid, true); err != nil {
		return agentruntime.StateUnknown, err
	}
	if err := proc.updateMetadata(func(meta *runtimeMetadata) {
		meta.PID = 0
		meta.State = agentruntime.StateStopped
	}); err != nil {
		return agentruntime.StateUnknown, err
	}
	r.mu.Lock()
	if r.processes[runtimeID] == proc {
		delete(r.processes, runtimeID)
	}
	r.mu.Unlock()
	return agentruntime.StateStopped, ctx.Err()
}

func (r *Runtime) Delete(ctx context.Context, h agentruntime.Handle) error {
	if _, err := r.Stop(ctx, h); err != nil && !errors.Is(err, context.Canceled) {
		return fmt.Errorf("stop DSH runtime before delete: %w", err)
	}
	root, err := r.rootFor(h)
	if err != nil {
		return err
	}
	preserved, err := preserveRecreateState(root)
	if err != nil {
		return err
	}
	if preserved != nil {
		defer preserved.Cleanup()
	}
	removeErr := os.RemoveAll(root)
	restoreErr := preserved.Restore()
	if removeErr != nil || restoreErr != nil {
		return errors.Join(removeErr, restoreErr)
	}
	r.mu.Lock()
	delete(r.roots, strings.TrimSpace(h.RuntimeID))
	r.mu.Unlock()
	return nil
}

func (r *Runtime) State(ctx context.Context, h agentruntime.Handle) (agentruntime.State, error) {
	info, err := r.Info(ctx, h)
	return info.State, err
}

func (r *Runtime) Info(_ context.Context, h agentruntime.Handle) (agentruntime.Info, error) {
	runtimeID := strings.TrimSpace(h.RuntimeID)
	r.mu.Lock()
	proc := r.processes[runtimeID]
	r.mu.Unlock()
	if processRunning(proc) {
		return agentruntime.Info{HandleID: runtimeID, State: agentruntime.StateRunning, CreatedAt: proc.meta.CreatedAt}, nil
	}
	root, err := r.rootFor(h)
	if err != nil {
		return agentruntime.Info{}, err
	}
	meta, err := readMetadata(root)
	if err != nil {
		return agentruntime.Info{}, err
	}
	state := meta.State
	if state == agentruntime.StateRunning {
		state = agentruntime.StateExited
	}
	return agentruntime.Info{HandleID: runtimeID, State: state, CreatedAt: meta.CreatedAt}, nil
}

func (r *Runtime) rootFor(h agentruntime.Handle) (string, error) {
	runtimeID := strings.TrimSpace(h.RuntimeID)
	r.mu.Lock()
	root := r.roots[runtimeID]
	r.mu.Unlock()
	if root != "" {
		return root, nil
	}
	if r.deps.ResolveAgent == nil || r.deps.AgentHome == nil {
		return "", fmt.Errorf("DSH runtime %q location is unavailable", runtimeID)
	}
	ref, err := r.resolveAgent(h)
	if err != nil {
		return "", err
	}
	home, err := r.deps.AgentHome(identity.CanonicalAgentID(ref.ID))
	if err != nil {
		return "", err
	}
	return filepath.Join(home, hostStateDirName), nil
}

func readMetadata(root string) (runtimeMetadata, error) {
	data, err := os.ReadFile(filepath.Join(root, runtimeFileName))
	if err != nil {
		return runtimeMetadata{}, err
	}
	var meta runtimeMetadata
	if err := json.Unmarshal(data, &meta); err != nil {
		return runtimeMetadata{}, fmt.Errorf("decode DSH runtime metadata: %w", err)
	}
	return meta, nil
}

func writeMetadata(root string, meta runtimeMetadata) error {
	data, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(root, runtimeFileName)
	tmp, err := os.CreateTemp(root, ".runtime-*.tmp")
	if err != nil {
		return fmt.Errorf("create temporary DSH runtime metadata: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temporary DSH runtime metadata: %w", err)
	}
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temporary DSH runtime metadata: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync temporary DSH runtime metadata: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temporary DSH runtime metadata: %w", err)
	}
	if err := replaceMetadataFile(tmpPath, path); err != nil {
		return fmt.Errorf("replace DSH runtime metadata: %w", err)
	}
	cleanup = false
	return nil
}

func (p *process) updateMetadata(update func(*runtimeMetadata)) error {
	if p == nil {
		return fmt.Errorf("DSH process is unavailable")
	}
	p.metadataMu.Lock()
	defer p.metadataMu.Unlock()
	p.mu.Lock()
	if update != nil {
		update(&p.meta)
	}
	meta := cloneRuntimeMetadata(p.meta)
	p.mu.Unlock()
	return writeMetadata(p.root, meta)
}

func cloneRuntimeMetadata(meta runtimeMetadata) runtimeMetadata {
	clone := meta
	clone.Sessions = make(map[string]string, len(meta.Sessions))
	for key, sessionID := range meta.Sessions {
		clone.Sessions[key] = sessionID
	}
	return clone
}

func persistedPermissionMode(meta runtimeMetadata) string {
	if mode := strings.TrimSpace(meta.PermissionMode); mode != "" {
		return mode
	}
	// Metadata without a permission mode predates the full-access default.
	return PermissionModeWorkspaceWrite
}

func persistedWorkspaceDir(meta runtimeMetadata, defaultWorkspace string) string {
	if workspace := meta.WorkspaceDir; workspace != "" {
		return filepath.Clean(workspace)
	}
	return defaultWorkspace
}

func persistedGeneration(meta runtimeMetadata) string {
	if generation := strings.TrimSpace(meta.Generation); generation != "" {
		return generation
	}
	// Metadata written before generation tracking can still be classified from
	// the executable version it recorded at launch time.
	return dshcli.Generation(meta.Version)
}

func sessionsForRuntimeConfig(meta runtimeMetadata, generation, permissionMode, workspace, defaultWorkspace string) (map[string]string, bool) {
	changed := persistedGeneration(meta) != generation || persistedPermissionMode(meta) != strings.TrimSpace(permissionMode) || persistedWorkspaceDir(meta, defaultWorkspace) != workspace
	sessions := make(map[string]string, len(meta.Sessions))
	if changed {
		return sessions, true
	}
	for key, sessionID := range meta.Sessions {
		sessions[key] = sessionID
	}
	return sessions, false
}

func (r *Runtime) ValidateConfig(ctx context.Context, current agentruntime.RuntimeConfigSnapshot) error {
	profile := current.Profile
	// Host runtimes receive an Agent-scoped LLM Bridge URL and token only after
	// the catalog profile has passed this validation. Built-in providers keep
	// their upstream credentials out of the persisted Agent profile, so requiring
	// BaseURL/APIKey here would reject valid OpenCSG, Codex, and Claude references
	// before the bridge profile can be materialized.
	if strings.TrimSpace(profile.ModelID) == "" {
		return fmt.Errorf("DSH requires a model ID")
	}
	provider := strings.ToLower(strings.TrimSpace(profile.Provider))
	switch provider {
	case "csghub", "opencsg", "codex", "claude_code", "claude-code":
		// These providers resolve credentials dynamically in the local LLM Bridge.
	default:
		if strings.TrimSpace(profile.BaseURL) == "" || strings.TrimSpace(profile.APIKey) == "" {
			return fmt.Errorf("DSH provider %q requires API key and base URL", provider)
		}
	}
	if _, err := DecodeRuntimeOptions(current.Options); err != nil {
		return err
	}
	info, err := r.deps.ResolveBinary(ctx)
	if err != nil {
		return err
	}
	if err := ensureModelProtocolSupported(profile, info.Version); err != nil {
		return err
	}
	return nil
}

// ensureModelProtocolSupported rejects model profiles whose wire protocol the
// resolved DSH release cannot consume. DSH 0.1.7 and later send Anthropic
// Messages requests; the Responses protocol has no Claude translator in
// CLIProxyAPI, so such an agent would be created successfully and then fail on
// its first message with an opaque 502.
func ensureModelProtocolSupported(profile agentruntime.RuntimeProfileConfig, version string) error {
	return ensureProtocolSupported(profile.APIProtocol, profile.ModelID, version)
}

// ensureAgentProfileProtocolSupported is the runtime.Profile variant used on the
// start path, where the effective profile can be overridden per room.
func ensureAgentProfileProtocolSupported(profile agentruntime.Profile, version string) error {
	return ensureProtocolSupported(profile.APIProtocol, profile.ModelID, version)
}

func ensureProtocolSupported(apiProtocol, modelID, version string) error {
	protocol := strings.ToLower(strings.TrimSpace(apiProtocol))
	if protocol != modelpreset.Responses {
		return nil
	}
	switch dshcli.Generation(version) {
	case dshcli.GenerationModern:
		return fmt.Errorf(
			"DSH %s sends Anthropic Messages requests, so model %q cannot use the %q protocol (no request translator is available); choose a model that uses %q or %q",
			strings.TrimSpace(version),
			modelID,
			modelpreset.Responses,
			modelpreset.ChatCompletions,
			modelpreset.AnthropicMessages,
		)
	case dshcli.GenerationLegacy:
		return nil
	default:
		return fmt.Errorf(
			"cannot determine the installed DeepSeek Harness version (%q), so model %q cannot be checked against the %q protocol; reinstall or upgrade DeepSeek Harness and retry",
			strings.TrimSpace(version),
			modelID,
			modelpreset.Responses,
		)
	}
}

func (r *Runtime) RestartRequired(change agentruntime.RuntimeConfigChange) (bool, error) {
	if _, err := DecodeRuntimeOptions(change.Current.Options); err != nil {
		return false, err
	}
	return !reflect.DeepEqual(change.Previous, change.Current), nil
}

func (r *Runtime) ReconcileConfig(ctx context.Context, h agentruntime.Handle, change agentruntime.RuntimeConfigChange) error {
	r.conversationState(h.RuntimeID).Clear()
	root, err := r.rootFor(h)
	if err != nil {
		return err
	}
	profile := agentruntime.Profile{
		Provider:        change.Current.Profile.Provider,
		OpenCSGGateway:  change.Current.Profile.OpenCSGGateway,
		BaseURL:         change.Current.Profile.BaseURL,
		APIKey:          change.Current.Profile.APIKey,
		ModelID:         change.Current.Profile.ModelID,
		ModelMetadata:   change.Current.Profile.ModelMetadata,
		AutoCompact:     change.Current.Profile.AutoCompact,
		ReasoningEffort: change.Current.Profile.ReasoningEffort,
	}
	var ref AgentRef
	if r.deps.ResolveAgent != nil {
		ref, err = r.resolveAgent(h)
		if err != nil {
			return err
		}
		profile = ref.Profile
	}
	if err := validateExecutionProfile(profile); err != nil {
		return err
	}
	generation := ""
	if meta, metaErr := readMetadata(root); metaErr == nil {
		generation = persistedGeneration(meta)
	}
	settingsPath := filepath.Join(root, homeDirName, settingsFileName)
	if generation == dshcli.GenerationModern {
		if err := os.Remove(settingsPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove legacy DSH settings: %w", err)
		}
	} else if err := writeSettings(settingsPath, profile); err != nil {
		return err
	}
	if r.deps.ResolveAgent == nil {
		return nil
	}
	projections, err := r.ExtensionProjections(ref.ID)
	if err != nil {
		return err
	}
	path := filepath.Join(root, homeDirName, "AGENTS.md")
	if err := r.renderExtensionInstructions(ctx, path, ref.ID, &ref.Instructions, projections); err != nil {
		return err
	}
	return nil
}

func validateExecutionProfile(profile agentruntime.Profile) error {
	if !executionProfileComplete(profile) {
		return fmt.Errorf("DSH runtime profile requires API key, base URL, and model ID")
	}
	return nil
}

func executionProfileComplete(profile agentruntime.Profile) bool {
	profile = profile.Normalized()
	return profile.APIKey != "" && profile.BaseURL != "" && profile.ModelID != ""
}

func (r *Runtime) ValidateMCPServers(_ context.Context, current agentruntime.MCPServersSnapshot) error {
	if _, reserved := current.Servers[agentMCPServerName]; reserved {
		return fmt.Errorf("mcpServers.%s is reserved for Agent Apps", agentMCPServerName)
	}
	_, err := buildACPMCPServers(current.Servers)
	return err
}

func (r *Runtime) MCPServersRestartRequired(change agentruntime.MCPServersChange) (bool, error) {
	if err := r.ValidateMCPServers(context.Background(), change.Current); err != nil {
		return false, err
	}
	return agentruntime.MCPServersNeedsRestart(change.Previous.Servers, change.Current.Servers)
}

func (r *Runtime) ReconcileMCPServers(_ context.Context, _ agentruntime.Handle, change agentruntime.MCPServersChange) error {
	return r.ValidateMCPServers(context.Background(), change.Current)
}

func (r *Runtime) Close() error {
	r.mu.Lock()
	handles := make([]agentruntime.Handle, 0, len(r.processes))
	for runtimeID := range r.processes {
		handles = append(handles, agentruntime.Handle{RuntimeID: runtimeID})
	}
	r.mu.Unlock()
	var result error
	for _, handle := range handles {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_, err := r.Stop(ctx, handle)
		cancel()
		result = errors.Join(result, err)
	}
	return result
}

func (r *Runtime) process(runtimeID string) (*process, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	proc := r.processes[strings.TrimSpace(runtimeID)]
	if !processRunning(proc) {
		return nil, fmt.Errorf("DSH runtime %q is not running", runtimeID)
	}
	return proc, nil
}

func processRunning(proc *process) bool {
	if proc == nil || proc.done == nil {
		return false
	}
	select {
	case <-proc.done:
		return false
	default:
		return true
	}
}

func dshProviderSettings(profile agentruntime.Profile) map[string]any {
	profile = profile.Normalized()
	inputModalities := append([]string(nil), profile.InputModalities...)
	if len(inputModalities) == 0 {
		inputModalities = []string{"text"}
	}
	metadata := profile.ModelMetadata.Normalized()
	const defaultOutputBudget = 8 * 1024
	const maxOutputBudget = 64 * 1024
	outputBudget := metadata.MaxOutputTokens
	if outputBudget <= 0 {
		outputBudget = defaultOutputBudget
		// Auto selects the upstream after DSH has budgeted the request.
		// Use the DSH ceiling, subject to the context limit below.
		if profile.OpenCSGGateway && (profile.ModelID == modelprovider.OpenCSGAutoModel || modelprovider.OpenCSGAutoProfileForModel(profile.ModelID) != "") {
			outputBudget = maxOutputBudget
		}
	}
	outputBudget = max(1, min(outputBudget, maxOutputBudget, metadata.ContextWindow/4))
	return map[string]any{
		"baseURL":   profile.BaseURL,
		"apiKeyEnv": llmAPIKeyEnvName,
		"models": []map[string]any{{
			"id":              profile.ModelID,
			"inputModalities": inputModalities,
			"contextWindow":   metadata.ContextWindow,
			"maxTokens":       outputBudget,
		}},
	}
}

func writeStandingInstructions(root, id, name, cliPath string) error {
	text := runtimeinstructions.StandingInstructions(id, name, cliPath)
	return os.WriteFile(filepath.Join(root, "standing-instructions.txt"), []byte(text), 0600)
}
