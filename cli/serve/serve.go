package serve

import (
	"context"
	"csgclaw/internal/diagnostics"
	"csgclaw/internal/migrations"
	"csgclaw/internal/migrations/retiredclaws"
	"csgclaw/internal/sandbox"
	"csgclaw/internal/sandbox/boxlitecli"
	skillbuiltin "csgclaw/internal/skill/builtin"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"csgclaw/cli/command"
	"csgclaw/internal/agentengine"
	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/agentmanager"
	"csgclaw/internal/agentsession"
	"csgclaw/internal/agenttask"
	"csgclaw/internal/api"
	"csgclaw/internal/apitypes"
	appbootstrap "csgclaw/internal/app"
	"csgclaw/internal/app/channelwiring"
	"csgclaw/internal/app/runtimewiring"
	"csgclaw/internal/auth"
	"csgclaw/internal/channel"
	csgclawchannel "csgclaw/internal/channel/csgclaw"
	"csgclaw/internal/channel/csgclaw/binding"
	"csgclaw/internal/channel/csgclaw/delivery"
	"csgclaw/internal/channel/csgclaw/execution"
	"csgclaw/internal/channel/csgclaw/files"
	"csgclaw/internal/channel/csgclaw/ingress"
	csgclawinteraction "csgclaw/internal/channel/csgclaw/interaction"
	channelrender "csgclaw/internal/channel/csgclaw/render"
	csgclawsource "csgclaw/internal/channel/csgclaw/source"
	"csgclaw/internal/channel/feishu"
	feishubinding "csgclaw/internal/channel/feishu/binding"
	"csgclaw/internal/channel/feishu/participantprovider"
	feishutransport "csgclaw/internal/channel/feishu/transport"
	"csgclaw/internal/cliproxy"
	"csgclaw/internal/config"
	"csgclaw/internal/connectors"
	"csgclaw/internal/im"
	"csgclaw/internal/llm"
	"csgclaw/internal/localstore"
	"csgclaw/internal/mcp"
	"csgclaw/internal/modelprovider"
	internalonboard "csgclaw/internal/onboard"
	"csgclaw/internal/participant"
	agentruntime "csgclaw/internal/runtime"
	"csgclaw/internal/runtimecatalog"
	"csgclaw/internal/sandboxproviders"
	"csgclaw/internal/scheduledtask"
	"csgclaw/internal/server"
	"csgclaw/internal/taskcore"
	"csgclaw/internal/team"
	hub "csgclaw/internal/template"
	"csgclaw/internal/upgrade"
	appversion "csgclaw/internal/version"
	"csgclaw/internal/worklease"
)

var (
	RunServer                 = server.Run
	NewAgentService           = newAgentService
	NewIMService              = newIMService
	NewFeishuService          = newFeishuService
	NewLLMService             = newLLMService
	NewTeamService            = newTeamService
	NewAgentTaskService       = newAgentTaskService
	NewScheduledTaskService   = newScheduledTaskService
	NewAgentRuntimeService    = func() *runtimecatalog.Service { return runtimecatalog.NewService() }
	CheckModelProvider        = checkModelProvider
	CheckCatalogModelProvider = agent.CheckModelProvider
	EnsureCLIProxy            = func(ctx context.Context) error {
		return cliproxy.Default().EnsureStarted(ctx)
	}
	ShutdownCLIProxy = func(ctx context.Context) error {
		return cliproxy.Default().Shutdown(ctx)
	}
	DetectBootstrapState   = internalonboard.DetectState
	EnsureBootstrapState   = internalonboard.EnsureState
	EnsureBootstrapManager = func(ctx context.Context, svc *agent.Controller) error {
		if svc == nil {
			return nil
		}
		return svc.EnsureBootstrapManager(ctx, false)
	}
	StartConfiguredAgents = func(ctx context.Context, svc *agent.Controller) error {
		if svc == nil {
			return nil
		}
		return svc.StartConfiguredAgents(ctx)
	}
	StopRunningSandboxAgents = func(ctx context.Context, svc *agent.Controller) error {
		if svc == nil {
			return nil
		}
		return svc.StopRunningSandboxAgents(ctx)
	}
	NewFeishuBindingManager = newFeishuBindingManager
	NewCSGClawAdapterSource = newCSGClawAdapterSource
	OpenBrowser             = openBrowser
	WaitForHealthy          = waitForHealthy
	stopServerProcessByPID  = stopServerProcess
)

type serveCmd struct{}
type stopCmd struct{}
type internalServeCmd struct{}
type desktopServeCmd struct{}

type csgclawAdapterSource interface {
	Start(context.Context) error
	Reconcile(context.Context) error
	Close()
}

const cliproxyAutoLoginEnv = "CSGCLAW_CLIPROXY_AUTO_LOGIN"

func NewServeCmd() command.Command {
	return serveCmd{}
}

func NewStopCmd() command.Command {
	return stopCmd{}
}

func NewInternalServeCmd() command.Command {
	return internalServeCmd{}
}

func NewDesktopServeCmd() command.Command {
	return desktopServeCmd{}
}

func (serveCmd) Name() string {
	return "serve"
}

func (serveCmd) Summary() string {
	return "Start the local HTTP server."
}

func (c serveCmd) Run(ctx context.Context, run *command.Context, args []string, globals command.GlobalOptions) error {
	fs := run.NewFlagSet("serve", run.Program+" serve [-d|--daemon] [flags]", c.Summary())
	daemon := fs.Bool("daemon", false, "run server in background")
	fs.BoolVar(daemon, "d", false, "run server in background")
	browser := fs.Bool("browser", false, "open the browser after startup")
	noBrowser := fs.Bool("no-browser", false, "do not open the browser after startup (default)")
	noAuthDetect := fs.Bool("no-auth-detect", false, "disable automatic auth detection during startup")
	logLevel := fs.String("log-level", "info", "log level: debug, info, warn, error")

	defaultLogPath, err := defaultServerLogPath()
	if err != nil {
		return err
	}
	defaultPIDPath, err := defaultServerPIDPath()
	if err != nil {
		return err
	}
	logPath := fs.String("log", defaultLogPath, "log file path, daemon mode only")
	pidPath := fs.String("pid", defaultPIDPath, "pid file path, daemon mode only")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := validateServeInstallation(); err != nil {
		return err
	}
	instanceLock, err := appbootstrap.AcquireInstanceLock()
	if err != nil {
		return err
	}
	defer func() {
		if instanceLock != nil {
			_ = instanceLock.Release()
		}
	}()
	restoreAuthDetect := applyNoAuthDetectEnv(*noAuthDetect)
	defer restoreAuthDetect()

	restore, err := configureServeLogger(run.Stderr, *logLevel)
	if err != nil {
		return err
	}
	defer restore()

	if err := resetOutdatedLocalStore(nil); err != nil {
		return err
	}
	if *daemon {
		if err := prepareDaemonPaths(*logPath, *pidPath); err != nil {
			return err
		}
	} else {
		recordLogLocations(logLocations{foreground: true})
	}
	if err := migrateLocalStore(ctx, globals.Config, nil); err != nil {
		return err
	}
	if err := ensureServeBootstrapState(ctx, internalonboard.EnsureStateOptions{ConfigPath: globals.Config, NoAuthDetect: *noAuthDetect}); err != nil {
		return err
	}

	configPath := strings.TrimSpace(globals.Config)
	if configPath == "" {
		configPath, err = config.DefaultPath()
		if err != nil {
			return err
		}
	}
	cfg, err := loadConfig(configPath)
	if err != nil {
		return err
	}
	if globals.Endpoint != "" {
		cfg.Server.AdvertiseBaseURL = strings.TrimRight(globals.Endpoint, "/")
	}

	serveOpts := serveOptions{
		OpenBrowser:  *browser && !*noBrowser,
		NoAuthDetect: *noAuthDetect,
	}
	if *daemon {
		if err := instanceLock.Release(); err != nil {
			return err
		}
		instanceLock = nil
		serveGlobals := globals
		serveGlobals.Config = configPath
		return serveBackground(run, cfg, serveGlobals, *logPath, *pidPath, *logLevel, serveOpts)
	}
	return serveForegroundWithConfigPath(ctx, run, cfg, configPath, globals.Output, serveOpts)
}

func (stopCmd) Name() string {
	return "stop"
}

func (stopCmd) Summary() string {
	return "Stop the local HTTP server."
}

func (c stopCmd) Run(_ context.Context, run *command.Context, args []string, globals command.GlobalOptions) error {
	fs := run.NewFlagSet("stop", run.Program+" stop [flags]", c.Summary())
	defaultPIDPath, err := defaultServerPIDPath()
	if err != nil {
		return err
	}
	pidPath := fs.String("pid", defaultPIDPath, "pid file path")
	if err := fs.Parse(args); err != nil {
		return err
	}

	pid, err := readPIDFile(*pidPath)
	if err != nil {
		return err
	}
	if err := stopServerProcessByPID(pid); err != nil {
		if errors.Is(err, os.ErrProcessDone) {
			removePIDFile(*pidPath)
			return command.RenderAction(globals.Output, run.Stdout, command.ActionResult{
				Command: "stop",
				Action:  "stop",
				Status:  "stale_pid_removed",
				PID:     pid,
				PIDPath: *pidPath,
				Message: fmt.Sprintf("removed stale pid file %s", *pidPath),
			})
		}
		return fmt.Errorf("stop process %d: %w", pid, err)
	}
	return command.RenderAction(globals.Output, run.Stdout, command.ActionResult{
		Command: "stop",
		Action:  "stop",
		Status:  "signaled",
		PID:     pid,
		PIDPath: *pidPath,
		Message: fmt.Sprintf("requested server process %d to stop", pid),
	})
}

func (internalServeCmd) Name() string {
	return "_serve"
}

func (internalServeCmd) Summary() string {
	return "Internal server entrypoint."
}

func (internalServeCmd) Hidden() bool {
	return true
}

func (c internalServeCmd) Run(ctx context.Context, run *command.Context, args []string, globals command.GlobalOptions) error {
	fs := run.NewFlagSet("_serve", run.Program+" _serve [flags]", c.Summary())
	pidPath := fs.String("pid", "", "pid file path")
	logPath := fs.String("log", "", "inherited daemon log file path")
	configPathFlag := fs.String("config", globals.Config, "config file path")
	logLevel := fs.String("log-level", "info", "log level: debug, info, warn, error")
	browser := fs.Bool("browser", false, "open the browser after startup")
	noBrowser := fs.Bool("no-browser", false, "do not open the browser after startup (default)")
	noAuthDetect := fs.Bool("no-auth-detect", false, "disable automatic auth detection during startup")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := validateServeInstallation(); err != nil {
		return err
	}
	instanceLock, err := appbootstrap.AcquireInstanceLock()
	if err != nil {
		return err
	}
	defer func() {
		if instanceLock != nil {
			_ = instanceLock.Release()
		}
	}()
	restoreAuthDetect := applyNoAuthDetectEnv(*noAuthDetect)
	defer restoreAuthDetect()

	restore, err := configureServeLogger(run.Stderr, *logLevel)
	if err != nil {
		return err
	}
	defer restore()
	timer := newStartupTimer()
	defer timer.stop()

	if err := resetOutdatedLocalStore(timer); err != nil {
		return err
	}
	if err := prepareDaemonPaths(*logPath, *pidPath); err != nil {
		return err
	}
	recordLogLocations(logLocations{daemonLog: *logPath})

	if *pidPath != "" {
		if err := writePIDFile(*pidPath, os.Getpid()); err != nil {
			return err
		}
		defer removePIDFile(*pidPath)
	}

	configPath := strings.TrimSpace(*configPathFlag)
	if configPath == "" {
		configPath, err = config.DefaultPath()
		if err != nil {
			return err
		}
	}
	cfg, err := loadConfig(configPath)
	if err != nil {
		return err
	}
	if globals.Endpoint != "" {
		cfg.Server.AdvertiseBaseURL = strings.TrimRight(globals.Endpoint, "/")
	}
	serveOpts := serveOptions{OpenBrowser: *browser && !*noBrowser, NoAuthDetect: *noAuthDetect, StartupTimer: timer}
	closeListener, err := prepareRuntimeListener(&cfg.Server, &serveOpts)
	if err != nil {
		return err
	}
	defer closeListener()
	timer.begin("preflight_model_provider")
	_ = preflightDefaultModelProvider(ctx, cfg)
	if err := migrateLocalStore(ctx, configPath, timer); err != nil {
		return err
	}

	timer.begin("sync_bundled_skills")
	printEffectiveConfig(run, cfg, globals.Output)
	if err := skillbuiltin.SyncLocal(); err != nil {
		slog.Warn("bundled skills unavailable; continuing startup (retry on next start)", "error", err)
	}
	timer.begin("feishu_components")
	imBus := im.NewBus()
	feishuProvider, feishuSvc, err := buildFeishuComponents()
	if err != nil {
		return err
	}
	timer.begin("agent_service")
	svc, err := NewAgentService(cfg, feishuProvider)
	if err != nil {
		return err
	}
	timer.begin("im_service")
	imSvc, err := NewIMService(imBus)
	if err != nil {
		return err
	}
	return startServerWithConfigPath(ctx, run, cfg, svc, imSvc, imBus, feishuSvc, configPath, globals.Output, serveOpts)
}

func serveForeground(ctx context.Context, run *command.Context, cfg config.Config, output string) error {
	return serveForegroundWithConfigPath(ctx, run, cfg, "", output)
}

func validateServeInstallation() error {
	currentVersion := appversion.Current()
	support := (upgrade.Client{}).AutoUpgradeSupport(currentVersion)
	if support.Supported || support.Reason == "local_build" {
		return nil
	}
	platform, command := officialInstallGuidance(runtime.GOOS)
	return fmt.Errorf("refuse to start release %s: %w\nInstall the official bundle on %s with:\n  %s\n拒绝启动正式版本 %s：当前程序并非从官方 CSGClaw bundle 安装。\n请在 %s 上执行：\n  %s", currentVersion, upgrade.ErrNotOfficialBundle, platform, command, currentVersion, platform, command)
}

func officialInstallGuidance(goos string) (string, string) {
	if goos == "windows" {
		return "Windows", "curl.exe -fsSL https://csgclaw.opencsg.com/install.ps1 | powershell -ExecutionPolicy Bypass -Command -"
	}
	return "macOS/Linux", "curl -fsSL https://csgclaw.opencsg.com/install.sh | bash"
}

type serveOptions struct {
	OpenBrowser     bool
	NoAuthDetect    bool
	Quiet           bool
	Distribution    string
	Listener        net.Listener
	SandboxListener net.Listener
	Desktop         *server.DesktopOptions
	OnListening     func()
	RendererReady   <-chan struct{}
	StartupTimer    *startupTimer
}

// prepareRuntimeListener resolves callback ports before services capture the
// server configuration. Only a listener opened here is owned by the caller.
func prepareRuntimeListener(serverConfig *config.ServerConfig, opts *serveOptions) (func(), error) {
	closeListener := func() {}
	if opts.Listener == nil && config.ListenPort(serverConfig.ListenAddr) == "0" {
		listener, err := net.Listen("tcp", serverConfig.ListenAddr)
		if err != nil {
			return nil, fmt.Errorf("listen on server address: %w", err)
		}
		closeListener = func() { _ = listener.Close() }
		opts.Listener = listener
	}
	// Desktop runtimes use the sandbox listener; the renderer has its own URL.
	if opts.SandboxListener != nil {
		serverConfig.ListenAddr = opts.SandboxListener.Addr().String()
	} else if opts.Listener != nil {
		serverConfig.ListenAddr = opts.Listener.Addr().String()
	}
	return closeListener, nil
}

func serveForegroundWithConfigPath(ctx context.Context, run *command.Context, cfg config.Config, configPath string, output string, opts ...serveOptions) error {
	serveOpts := serveOptions{}
	if len(opts) > 0 {
		serveOpts = opts[0]
	}
	if serveOpts.StartupTimer == nil {
		serveOpts.StartupTimer = newStartupTimer()
	}
	timer := serveOpts.StartupTimer
	defer timer.stop()
	if err := validateServeInstallation(); err != nil {
		return err
	}
	closeListener, err := prepareRuntimeListener(&cfg.Server, &serveOpts)
	if err != nil {
		return err
	}
	defer closeListener()
	timer.begin("preflight_model_provider")
	_ = preflightDefaultModelProvider(ctx, cfg)
	if err := migrateLocalStore(ctx, configPath, timer); err != nil {
		return err
	}
	timer.begin("feishu_components")
	imBus := im.NewBus()
	feishuProvider, feishuSvc, err := buildFeishuComponents()
	if err != nil {
		return err
	}
	timer.begin("agent_service")
	svc, err := NewAgentService(cfg, feishuProvider)
	if err != nil {
		return err
	}
	timer.begin("im_service")
	imSvc, err := NewIMService(imBus)
	if err != nil {
		return err
	}
	apiURL := serveAPIBaseURL(cfg.Server, serveOpts)
	imURL := imOpenURL(apiURL)

	if serveOpts.Quiet {
		// Machine entrypoints own stdout and emit their versioned protocol messages.
	} else if output == "json" {
		if err := command.RenderAction(output, run.Stdout, command.ActionResult{
			Command:         "serve",
			Action:          "start",
			Status:          "starting",
			IMURL:           imURL,
			APIURL:          apiURL,
			EffectiveConfig: formatEffectiveConfig(cfg),
		}); err != nil {
			return err
		}
	} else {
		printEffectiveConfig(run, cfg, output)
		fmt.Fprintf(run.Stdout, "CSGClaw IM is available at: %s\n", imURL)
	}

	return startServerWithConfigPath(ctx, run, cfg, svc, imSvc, imBus, feishuSvc, configPath, output, serveOpts)
}

func serveBackground(run *command.Context, cfg config.Config, globals command.GlobalOptions, logPath, pidPath, logLevel string, opts serveOptions) error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("resolve executable: %w", err)
	}
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("open log file: %w", err)
	}
	defer logFile.Close()

	childArgs := backgroundServeArgs(globals.Config, pidPath, logPath, logLevel, opts)
	cmd := exec.Command(exe, childArgs...)
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.SysProcAttr = backgroundServeSysProcAttr()

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start daemon: %w", err)
	}
	apiURL := apiBaseURL(cfg.Server)
	if err := waitForHealthy(apiURL, 5*time.Second); err != nil {
		_ = cmd.Process.Kill()
		return fmt.Errorf("server process started (pid %d) but health check failed: %w; see %s", cmd.Process.Pid, err, logPath)
	}

	result := command.ActionResult{
		Command: "serve",
		Action:  "start",
		Status:  "started",
		PID:     cmd.Process.Pid,
		IMURL:   imOpenURL(apiURL),
		APIURL:  apiURL,
		LogPath: logPath,
		PIDPath: pidPath,
		Message: fmt.Sprintf("server started in background (pid %d)", cmd.Process.Pid),
	}
	if globals.Output == "json" {
		return command.RenderAction(globals.Output, run.Stdout, result)
	}

	fmt.Fprintln(run.Stdout, result.Message)
	fmt.Fprintf(run.Stdout, "im: %s\n", result.IMURL)
	fmt.Fprintf(run.Stdout, "api: %s\n", result.APIURL)
	fmt.Fprintf(run.Stdout, "log: %s\n", result.LogPath)
	fmt.Fprintf(run.Stdout, "pid: %s\n", result.PIDPath)
	return nil
}

func backgroundServeArgs(configPath, pidPath, logPath, logLevel string, opts serveOptions) []string {
	args := []string{"_serve", "--pid", pidPath, "--log", logPath}
	if configPath != "" {
		args = append(args, "--config", configPath)
	}
	if strings.TrimSpace(logLevel) != "" {
		args = append(args, "--log-level", logLevel)
	}
	if opts.OpenBrowser {
		args = append(args, "--browser")
	}
	if opts.NoAuthDetect {
		args = append(args, "--no-auth-detect")
	}
	return args
}

func applyNoAuthDetectEnv(disabled bool) func() {
	if !disabled {
		return func() {}
	}
	previous, hadPrevious := os.LookupEnv(cliproxyAutoLoginEnv)
	_ = os.Setenv(cliproxyAutoLoginEnv, "0")
	return func() {
		if hadPrevious {
			_ = os.Setenv(cliproxyAutoLoginEnv, previous)
			return
		}
		_ = os.Unsetenv(cliproxyAutoLoginEnv)
	}
}

func ensureServeBootstrapState(ctx context.Context, opts internalonboard.EnsureStateOptions) error {
	state, err := DetectBootstrapState(internalonboard.DetectStateOptions{ConfigPath: opts.ConfigPath})
	if err != nil {
		return err
	}
	if state.Complete() {
		return nil
	}

	slog.Info("bootstrap state incomplete; auto-initializing local state", "config_path", state.ConfigPath)
	_, err = EnsureBootstrapState(ctx, opts)
	return err
}

func configureServeLogger(w io.Writer, level string) (func(), error) {
	parsedLevel, err := parseServeLogLevel(level)
	if err != nil {
		return nil, err
	}
	if w == nil {
		w = os.Stderr
	}

	prev := slog.Default()
	logDir, _ := config.DefaultDomainDir(diagnosticLogsDir)
	journal := diagnostics.NewLogJournal(logDir)
	restoreJournal := diagnostics.SetCurrentLogs(journal)
	logger := slog.New(diagnostics.NewServerLogHandler(w, parsedLevel, journal))
	slog.SetDefault(logger)
	return func() {
		slog.SetDefault(prev)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = journal.Flush(ctx)
		restoreJournal()
	}, nil
}

func parseServeLogLevel(level string) (slog.Level, error) {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "", "info":
		return slog.LevelInfo, nil
	case "debug":
		return slog.LevelDebug, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		return 0, fmt.Errorf("unsupported log level %q", level)
	}
}

func startServer(ctx context.Context, run *command.Context, cfg config.Config, svc *agent.Controller, imSvc *im.Service, imBus *im.Bus, feishuSvc *feishu.Service, output string) error {
	return startServerWithConfigPath(ctx, run, cfg, svc, imSvc, imBus, feishuSvc, "", output)
}

func startServerWithConfigPath(ctx context.Context, run *command.Context, cfg config.Config, svc *agent.Controller, imSvc *im.Service, imBus *im.Bus, feishuSvc *feishu.Service, configPath, output string, opts ...serveOptions) (resultErr error) {
	// The channel workers and bindings use the runtime registry while draining.
	// Close its owner after startServerWithConfigPath has unwound their defers.
	if svc != nil {
		defer func() { resultErr = errors.Join(resultErr, svc.Close()) }()
	}
	if imSvc != nil {
		defer func() {
			flushCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = imSvc.Diagnostics().Flush(flushCtx)
		}()
	}
	serveOpts := serveOptions{}
	if len(opts) > 0 {
		serveOpts = opts[0]
	}
	if serveOpts.StartupTimer == nil {
		serveOpts.StartupTimer = newStartupTimer()
	}
	timer := serveOpts.StartupTimer
	defer timer.stop()
	if imSvc != nil {
		distribution := "cli"
		if serveOpts.Desktop != nil {
			distribution = "electron"
		}
		imSvc.Diagnostics().SetEnvironment(map[string]any{"distribution": distribution, "configuration": map[string]any{"listen_addr": cfg.Server.ListenAddr, "advertise_base_url": cfg.Server.AdvertiseBaseURL, "authentication_enabled": !cfg.Server.NoAuth, "config_path": configPath}})
	}
	restoreAuthDetect := applyNoAuthDetectEnv(serveOpts.NoAuthDetect)
	defer restoreAuthDetect()
	// The desktop can serve local state before any provider needs CLIProxy.
	if serveOpts.Distribution != "electron" {
		timer.begin("cliproxy")
		_ = EnsureCLIProxy(ctx)
	}
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = ShutdownCLIProxy(shutdownCtx)
	}()
	if serveOpts.NoAuthDetect && svc != nil {
		svc.SetStartupProfileDetectionDisabled(true)
	}
	timer.begin("model_provider_refresh")
	refreshConfigPath := configPath
	if serveOpts.Distribution == "electron" || (serveOpts.NoAuthDetect && cfg.IsCSGHubDeployment() && !auth.UsesSandboxEgress()) {
		refreshConfigPath = ""
	}
	if refreshed, results, err := refreshStartupModelProviders(ctx, cfg, refreshConfigPath, svc); err != nil {
		slog.Warn("refresh model provider catalog at startup failed", "error", err)
	} else {
		cfg = refreshed
		logStartupModelProviderRefresh(results)
	}
	timer.begin("reconcile_user_input")
	if err := reconcileInterruptedUserInputMessages(imSvc); err != nil {
		return err
	}
	timer.begin("channel_services")
	// Install the per-Agent gates before either the IM source or HTTP can
	// deliver work. Manager and Workers finish independently.
	if svc != nil {
		svc.PrepareConfiguredAgentsStartup()
		svc.PrepareManagerStartup()
	}
	// One Engine instance owns Agent administration, admission for HTTP
	// sessions, and direct channel execution.
	conversationEngine := agentengine.New(svc)
	participantSvc, err := newParticipantService(conversationEngine, imSvc)
	if err != nil {
		return err
	}
	participantBridge := im.NewParticipantBridge(cfg.Server.AccessToken)
	workBus := worklease.NewBus()
	workControlBus := worklease.NewControlBus()
	turnControlDispatcher := worklease.NewTurnControlDispatcher(workControlBus)
	workRegistry := worklease.NewRegistry(
		participantSvc,
		imSvc,
		workBus,
		worklease.WithControlBus(workControlBus),
		worklease.WithTurnControlDispatcher(turnControlDispatcher),
	)
	janitorCtx, stopJanitor := context.WithCancel(ctx)
	defer stopJanitor()
	go workRegistry.Run(janitorCtx)
	feishuBindingMgr, err := NewFeishuBindingManager(feishuSvc, conversationEngine)
	if err != nil {
		return err
	}
	llmSvc, err := NewLLMService(cfg, svc)
	if err != nil {
		return err
	}
	titleCtx, stopTaskTitles := context.WithCancel(ctx)
	defer stopTaskTitles()
	interactionCoordinator := csgclawinteraction.NewCoordinator(conversationEngine, participantSvc)
	imAdapterSource, err := NewCSGClawAdapterSource(titleCtx, conversationEngine, svc, imSvc, imBus, participantSvc, workRegistry, participantBridge, interactionCoordinator, llmSvc)
	if err != nil {
		return err
	}
	channelBindings := newChannelBindingCoordinator(imAdapterSource, feishuBindingMgr)
	var channelSteers api.ChannelSteerer
	if steerer, ok := imAdapterSource.(api.ChannelSteerer); ok {
		channelSteers = steerer
	}
	timer.begin("im_adapter_start")
	if imAdapterSource != nil {
		defer imAdapterSource.Close()
		if err := imAdapterSource.Start(ctx); err != nil {
			return err
		}
	}
	timer.begin("feishu_binding_start")
	if feishuBindingMgr != nil {
		defer feishuBindingMgr.Close()
		// Establish the binding-owned lifetime context before the HTTP server
		// accepts configuration updates. Reconciliation itself runs in the
		// manager goroutine, so startup is not blocked on Feishu networking.
		if err := feishuBindingMgr.Start(ctx); err != nil {
			return err
		}
	}
	timer.begin("application_services")
	apiURL := serveAPIBaseURL(cfg.Server, serveOpts)
	imURL := imOpenURL(apiURL)
	currentVersion := appversion.Current()
	upgradeChannel := upgrade.InferChannelFromVersion(currentVersion)
	upgradeClient := &upgrade.Client{
		HTTPClient: http.DefaultClient,
		Channel:    upgradeChannel,
		GOOS:       runtime.GOOS,
		GOARCH:     runtime.GOARCH,
	}
	upgradeSupport := upgradeClient.AutoUpgradeSupport(currentVersion)
	if serveOpts.Distribution == "electron" {
		upgradeSupport.Supported = false
		upgradeSupport.Reason = "desktop_managed"
	}
	upgradeManager := upgrade.NewManager(upgradeClient, currentVersion, upgrade.ManagerOptions{
		AutoUpgradeSupported:         upgradeSupport.Supported,
		AutoUpgradeUnsupportedReason: upgradeSupport.Reason,
		OnStatusChange: func(status apitypes.UpgradeStatus) {
			if imBus == nil {
				return
			}
			snapshot := status
			if snapshot.LastCheckedAt != nil {
				t := *snapshot.LastCheckedAt
				snapshot.LastCheckedAt = &t
			}
			imBus.Publish(im.Event{
				Type:    im.EventTypeUpgradeStatusChanged,
				Upgrade: &snapshot,
			})
		},
	})
	configureFeishuService(feishuSvc, svc)
	if serveOpts.Distribution != "electron" {
		if outcome, err := upgrade.ConsumeApplyStatus(configPath); err != nil {
			slog.Warn("load upgrade helper failure", "error", err)
		} else if outcome.Status == upgrade.ApplyStatusFailed && outcome.Message != "" {
			upgradeManager.MarkUpgradeFailedWithDetails(errors.New(outcome.Message), outcome.ErrorKind, outcome.LogPath)
		}
	}
	mcpSvc := mcp.NewService()
	ensureBootstrapManager := EnsureBootstrapManager
	startConfiguredAgents := StartConfiguredAgents
	agentRuntimeSvc := NewAgentRuntimeService()

	var (
		hubSvc           *hub.Service
		hubErr           error
		teamSvc          *team.Service
		teamAdapters     *team.AdapterRegistry
		teamErr          error
		agentTaskSvc     *agenttask.Service
		scheduledTaskSvc *scheduledtask.Service
		taskErr          error
		connectorSvc     *connectors.Service
		connectorErr     error
		sessionBindings  *agentsession.Store
		legacyStatePath  string
		sessionErr       error
	)
	var initWG sync.WaitGroup
	initWG.Add(5)
	go func() {
		defer initWG.Done()
		hubSvc, hubErr = newAgentTemplateHubService(cfg.Hub)
	}()
	go func() {
		defer initWG.Done()
		teamSvc, teamAdapters, teamErr = NewTeamService(imSvc, feishuSvc, participantSvc)
	}()
	go func() {
		defer initWG.Done()
		agentTaskSvc, taskErr = NewAgentTaskService(conversationEngine, imSvc, participantSvc)
		if taskErr != nil {
			return
		}
		scheduledTaskSvc, taskErr = NewScheduledTaskService(agentTaskSvc)
	}()
	go func() {
		defer initWG.Done()
		connectorStore, err := connectors.DefaultStore()
		if err != nil {
			connectorErr = err
			return
		}
		connectorSvc = connectors.NewService(connectorStore)
	}()
	go func() {
		defer initWG.Done()
		sessionBindingsDir, err := config.DefaultAgentSessionBindingsDir()
		if err != nil {
			sessionErr = err
			return
		}
		store, err := agentsession.NewStore(sessionBindingsDir)
		if err != nil {
			sessionErr = err
			return
		}
		statePath, err := config.DefaultStatePath()
		if err != nil {
			sessionErr = err
			return
		}
		if err := agentsession.ImportLegacyState(statePath, store); err != nil {
			sessionErr = err
			return
		}
		sessionBindings = store
		legacyStatePath = statePath
	}()
	initWG.Wait()
	for _, initErr := range []error{hubErr, teamErr, taskErr, connectorErr, sessionErr} {
		if initErr != nil {
			return initErr
		}
	}
	agentManagerSvc, err := newAgentManagerService(svc, ensureBootstrapManager, connectorSvc)
	if err != nil {
		return err
	}
	if agentManagerSvc != nil {
		defer agentManagerSvc.Close()
	}
	var beforeShutdown func(context.Context) error
	if serveOpts.Distribution == "electron" {
		beforeShutdown = func(shutdownCtx context.Context) error {
			return StopRunningSandboxAgents(shutdownCtx, svc)
		}
	}
	if svc != nil {
		svc.Workspace().StartDrivePage(ctx)
	}
	timer.begin("http_server")
	return RunServer(server.Options{
		ListenAddr:         cfg.Server.ListenAddr,
		Listener:           serveOpts.Listener,
		SandboxListener:    serveOpts.SandboxListener,
		AgentServices:      api.AgentServices{Records: svc, Workspace: svc.Workspace(), Models: svc.Models(), Runtime: svc},
		Hub:                hubSvc,
		MCP:                mcpSvc,
		Participant:        participantSvc,
		IM:                 imSvc,
		IMBus:              imBus,
		WorkReporter:       workRegistry,
		WorkBus:            workBus,
		WorkControlBus:     workControlBus,
		ParticipantBridge:  participantBridge,
		Feishu:             feishuSvc,
		LLM:                llmSvc,
		Team:               teamSvc,
		AgentTask:          agentTaskSvc,
		ScheduledTask:      scheduledTaskSvc,
		Connectors:         connectorSvc,
		AgentRuntimes:      agentRuntimeSvc,
		TeamAdapters:       teamAdapters,
		Upgrade:            upgradeManager,
		ActivityDecider:    interactionCoordinator,
		UserInputResponder: interactionCoordinator,
		AgentEngine:        conversationEngine,
		ChannelBindings:    channelBindings,
		ChannelSteers:      channelSteers,
		SessionBindings:    sessionBindings,
		ConfigPath:         configPath,
		AppsStatePath:      legacyStatePath,
		AccessToken:        cfg.Server.AccessToken,
		NoAuth:             cfg.Server.NoAuth,
		AdvertiseBaseURL:   apiURL,
		InternalBaseURL:    serveInternalBaseURL(cfg.Server, serveOpts),
		Desktop:            serveOpts.Desktop,
		Context:            ctx,
		BeforeShutdown:     beforeShutdown,
		OnListening: func() {
			timer.finish()
			if serveOpts.OnListening != nil {
				serveOpts.OnListening()
			}
		},
		OnReady: func(handler *api.Handler, router chi.Router) {
			deliver := channelwiring.WireNotificationParticipantPull(ctx, participantSvc, imSvc, apiURL, cfg.Server.AccessToken)
			handler.SetNotificationDeliver(deliver)
			if serveOpts.OpenBrowser && output != "json" && run != nil {
				waitForHealthy := WaitForHealthy
				openBrowser := OpenBrowser
				go func() {
					if err := waitForHealthy(apiURL, 5*time.Second); err != nil {
						fmt.Fprintln(run.Stdout, "Open this URL in your browser after startup.")
						return
					}
					if err := openBrowser(imURL); err != nil {
						fmt.Fprintln(run.Stdout, "Open this URL in your browser after startup.")
					} else {
						fmt.Fprintln(run.Stdout, "Opened this URL in your browser.")
					}
				}()
			}
			go func() {
				if svc != nil {
					defer svc.FinishManagerStartup()
				}
				if serveOpts.RendererReady != nil && !waitForDesktopRenderer(ctx, serveOpts.RendererReady) {
					return
				}
				var err error
				if agentManagerSvc != nil {
					err = agentManagerSvc.Start(ctx)
				} else {
					err = ensureBootstrapManager(ctx, svc)
				}
				if err != nil && ctx.Err() == nil {
					slog.Warn("bootstrap manager failed to start", "error", err)
				} else if err == nil && serveOpts.RendererReady != nil {
					slog.Info("desktop background manager setup finished")
				}
				if ctx.Err() == nil {
					handler.RetryStartupDeliveries(ctx)
				}
			}()
			go func() {
				if err := startConfiguredAgents(ctx, svc); err != nil {
					slog.Warn("some configured agents failed to start", "error", err)
				}
			}()
		},
	})
}

func reconcileInterruptedUserInputMessages(imSvc *im.Service) error {
	if imSvc == nil {
		return nil
	}
	now := time.Now().UTC()
	for _, req := range imSvc.MissingDeliveryReceipts() {
		if _, err := imSvc.DeliverMessage(req); err != nil {
			slog.Warn("unable to mark unconfirmed delivery", "room_id", req.RoomID, "error", err)
		}
	}
	for _, room := range imSvc.ActivityCandidates() {
		for _, message := range room.Messages {
			content, metadata, changed := channelrender.InterruptPendingQuestionActivity(message.Content, message.Metadata, now)
			if !changed {
				continue
			}
			threadRootID := ""
			if message.RelatesTo != nil && message.RelatesTo.RelType == im.RelationTypeThread {
				threadRootID = message.RelatesTo.EventID
			}
			if _, err := imSvc.DeliverMessage(im.DeliverMessageRequest{
				RoomID:       room.ID,
				SenderID:     message.SenderID,
				Content:      content,
				MessageID:    message.ID,
				ThreadRootID: threadRootID,
				Metadata:     metadata,
			}); err != nil {
				return fmt.Errorf("reconcile interrupted user input message %s: %w", message.ID, err)
			}
		}
	}
	return nil
}

func refreshStartupModelProviders(ctx context.Context, cfg config.Config, configPath string, svc *agent.Controller) (config.Config, []agent.ModelProviderCheckResult, error) {
	configPath = strings.TrimSpace(configPath)
	if configPath == "" {
		return cfg, nil, nil
	}
	llmCfg := cfg.Models
	if llmCfg.IsZero() && !cfg.LLM.IsZero() {
		llmCfg = cfg.LLM
	}
	var updatedLLM config.LLMConfig
	var results []agent.ModelProviderCheckResult
	var changed bool
	if cfg.IsCSGHubDeployment() {
		const id = agent.ModelProviderIDOpenCSG
		existing := llmCfg.Normalized().Providers[id].Resolved()
		refreshForLogin, err := prepareCSGHubStartupAccount(ctx, existing)
		if err != nil {
			return cfg, nil, err
		}
		var result agent.ModelProviderCheckResult
		if refreshForLogin {
			result = CheckCatalogModelProvider(ctx, agent.ModelProviderCheckInput{ID: id})
		} else {
			// Upgrades can leave a signed-in account with the old, unexpanded Auto selector.
			if !slices.Contains(existing.Models, modelprovider.OpenCSGAutoModel) ||
				slices.ContainsFunc(existing.Models, func(id string) bool {
					return modelprovider.OpenCSGAutoProfileForModel(id) != ""
				}) {
				return cfg, nil, nil
			}
			status, err := auth.Default().Status(ctx)
			if err != nil || !status.Authenticated {
				return cfg, nil, err
			}
			checkCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
			result = CheckCatalogModelProvider(checkCtx, agent.ModelProviderCheckInput{ID: id, Headers: existing.Headers})
			cancel()
		}
		results = []agent.ModelProviderCheckResult{result}

		var cleared bool
		if refreshForLogin {
			// The catalog can belong to an earlier login or environment.
			llmCfg, cleared = agent.ClearModelProviderCachedState(llmCfg, id)
		} else if result.Status != agent.ModelProviderStatusConnected || len(result.Models) == 0 {
			return cfg, results, nil
		}
		updatedLLM, changed = agent.ApplyModelProviderCheckResult(llmCfg, id, result)
		changed = cleared || changed
	} else {
		updatedLLM, results, changed = agent.RefreshModelProviderCatalog(ctx, llmCfg, CheckCatalogModelProvider)
	}
	if !changed {
		return cfg, results, nil
	}
	cfg.Models = updatedLLM
	cfg.LLM = updatedLLM
	// Only the catalog changed. Persisting the effective server configuration
	// would save temporary listener ports or command-line endpoint overrides.
	modelsPath, err := config.ModelsPathForConfigPath(configPath)
	if err != nil {
		return cfg, results, err
	}
	if err := config.SaveModels(modelsPath, updatedLLM); err != nil {
		return cfg, results, err
	}
	if svc != nil {
		svc.Models().SetLLMConfig(updatedLLM)
	}
	return cfg, results, nil
}

func logStartupModelProviderRefresh(results []agent.ModelProviderCheckResult) {
	for _, result := range results {
		if result.Status != agent.ModelProviderStatusConnected || len(result.Models) == 0 {
			continue
		}
		slog.Info("refreshed model provider catalog", "provider", result.ID, "models", len(result.Models))
	}
}

func configureFeishuService(feishuSvc *feishu.Service, svc *agent.Controller) {
	if feishuSvc == nil {
		return
	}
	provider := feishuSvc.ConfigProvider()
	if provider == nil {
		slog.Warn("skip feishu runtime wiring: provider is not configured")
		return
	}
}

func preflightDefaultModelProvider(ctx context.Context, cfg config.Config) error {
	if effectiveLLMConfig(cfg).IsZero() {
		return nil
	}
	llmCfg := effectiveLLMConfig(cfg)
	providerName := llmCfg.EffectiveDefaultProvider()
	_, modelCfg, err := llmCfg.Resolve("")
	if err != nil {
		return nil
	}
	if !requiresCSGHubLitePreflight(providerName, modelCfg.BaseURL) {
		return nil
	}
	if err := CheckModelProvider(ctx, modelCfg); err != nil {
		return fmt.Errorf("csghub-lite provider is not reachable at %s (%w); start it with `csghub-lite run <model>` or `csghub-lite serve`, then retry", strings.TrimRight(modelCfg.BaseURL, "/"), err)
	}
	return nil
}

func checkModelProvider(ctx context.Context, modelCfg config.ModelConfig) error {
	_, err := modelprovider.ListOpenAIModels(ctx, modelCfg.BaseURL, modelCfg.APIKey)
	return err
}

func requiresCSGHubLitePreflight(providerName, baseURL string) bool {
	if strings.TrimSpace(providerName) == modelprovider.CSGHubLiteProviderName {
		return true
	}
	parsed, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		return false
	}
	host := strings.ToLower(parsed.Hostname())
	port := parsed.Port()
	return port == "11435" && (host == "127.0.0.1" || host == "localhost")
}

func defaultServerLogPath() (string, error) {
	dir, err := config.DefaultDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "server.log"), nil
}

func defaultServerPIDPath() (string, error) {
	dir, err := config.DefaultDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "server.pid"), nil
}

func writePIDFile(path string, pid int) error {
	if err := os.WriteFile(path, []byte(strconv.Itoa(pid)+"\n"), 0o644); err != nil {
		return fmt.Errorf("write pid file: %w", err)
	}
	return nil
}

func readPIDFile(path string) (int, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, fmt.Errorf("read pid file: %w", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		return 0, fmt.Errorf("parse pid file: %w", err)
	}
	if pid <= 0 {
		return 0, fmt.Errorf("parse pid file: invalid pid %d", pid)
	}
	return pid, nil
}

func removePIDFile(path string) {
	_ = os.Remove(path)
}

func waitForHealthy(apiBaseURL string, timeout time.Duration) error {
	client := &http.Client{Timeout: 1 * time.Second}
	deadline := time.Now().Add(timeout)
	url := strings.TrimRight(apiBaseURL, "/") + "/healthz"

	var lastErr error
	for time.Now().Before(deadline) {
		resp, err := client.Get(url)
		if err == nil && resp.StatusCode == http.StatusOK {
			_ = resp.Body.Close()
			return nil
		}
		if err == nil {
			lastErr = fmt.Errorf("status %s", resp.Status)
			_ = resp.Body.Close()
		} else {
			lastErr = err
		}
		time.Sleep(200 * time.Millisecond)
	}

	if lastErr == nil {
		lastErr = errors.New("timed out")
	}
	return lastErr
}

func imOpenURL(apiBaseURL string) string {
	return strings.TrimRight(apiBaseURL, "/") + "/"
}

func openBrowser(rawURL string) error {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return fmt.Errorf("open browser: empty URL")
	}

	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", rawURL)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", rawURL)
	default:
		cmd = exec.Command("xdg-open", rawURL)
	}
	return cmd.Start()
}

func apiBaseURL(server config.ServerConfig) string {
	return config.ResolveAdvertiseBaseURL(server)
}

func serveAPIBaseURL(serverConfig config.ServerConfig, opts serveOptions) string {
	if opts.Desktop != nil {
		if baseURL := strings.TrimRight(strings.TrimSpace(opts.Desktop.BaseURL), "/"); baseURL != "" {
			return baseURL
		}
	}
	return apiBaseURL(serverConfig)
}

func serveInternalBaseURL(serverConfig config.ServerConfig, opts serveOptions) string {
	if opts.Desktop != nil {
		if baseURL := strings.TrimRight(strings.TrimSpace(opts.Desktop.BaseURL), "/"); baseURL != "" {
			return baseURL
		}
	}
	if opts.Listener != nil {
		serverConfig.ListenAddr = opts.Listener.Addr().String()
	}
	return config.ResolveLocalBaseURL(serverConfig)
}

func printEffectiveConfig(run *command.Context, cfg config.Config, output string) {
	if output == "json" {
		_ = command.RenderAction(output, run.Stdout, command.ActionResult{
			Command:         "_serve",
			Action:          "start",
			Status:          "starting",
			EffectiveConfig: formatEffectiveConfig(cfg),
		})
		return
	}
	fmt.Fprintf(run.Stdout, "effective config:\n%s", formatEffectiveConfig(cfg))
}

func formatEffectiveConfig(cfg config.Config) string {
	resolvedHub := cfg.Hub.Resolved()
	content := fmt.Sprintf(`[server]
listen_addr = %q
advertise_base_url = %q
access_token = %q
no_auth = %t
show_upgrade = %t

[bootstrap]
default_manager_template = %q
default_worker_template = %q
`, cfg.Server.ListenAddr, cfg.Server.AdvertiseBaseURL, partiallyMaskSecret(cfg.Server.AccessToken), cfg.Server.NoAuth, cfg.Server.ShowUpgrade, cfg.Bootstrap.ResolvedDefaultManagerTemplate(), cfg.Bootstrap.ResolvedDefaultWorkerTemplate())
	content += fmt.Sprintf(`
[hub]
default_registry = %q
default_publish_registry = %q
`, resolvedHub.DefaultRegistry, resolvedHub.DefaultPublishRegistry)
	for _, registry := range resolvedHub.Registries {
		if strings.EqualFold(strings.TrimSpace(registry.Kind), config.HubRegistryKindRemote) {
			continue
		}
		content += fmt.Sprintf(`
[[hub.registries]]
name = %q
kind = %q
`, registry.Name, registry.Kind)
		if registry.Path != "" {
			content += fmt.Sprintf("path = %q\n", registry.Path)
		}
		if registry.URL != "" {
			content += fmt.Sprintf("url = %q\n", registry.URL)
		}
		if registry.Token != "" {
			content += fmt.Sprintf("token = %q\n", partiallyMaskSecret(registry.Token))
		}
		content += fmt.Sprintf("enabled = %t\n", registry.Enabled)
	}

	return content
}

func partiallyMaskSecret(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	if len(value) <= 4 {
		return strings.Repeat("*", len(value))
	}
	return value[:2] + strings.Repeat("*", len(value)-4) + value[len(value)-2:]
}

func loadConfig(path string) (config.Config, error) {
	if path == "" {
		defaultPath, err := config.DefaultPath()
		if err != nil {
			return config.Config{}, err
		}
		path = defaultPath
	}
	cfg, err := config.Load(path)
	if err != nil {
		return config.Config{}, err
	}
	if cfg.NeedsMigrationRewrite() {
		migrations.RewriteConfigBestEffort(path, func() error { return cfg.Save(path) }, retiredclaws.GeneratedBackupEntry)
	}
	return cfg, nil
}

func validateModelConfig(cfg config.Config) error {
	if err := cfg.Bootstrap.Validate(); err != nil {
		return err
	}
	if effectiveLLMConfig(cfg).IsZero() {
		return nil
	}
	if err := effectiveLLMConfig(cfg).Validate(); err != nil {
		var validationErr *config.ModelValidationError
		if errors.As(err, &validationErr) && len(validationErr.MissingFields) > 0 {
			_ = validationErr
			return nil
		}
		return nil
	}
	return nil
}

func missingModelFlags(fields []string) []string {
	flags := make([]string, 0, len(fields))
	for _, field := range fields {
		switch field {
		case "base_url":
			flags = append(flags, "--base-url")
		case "api_key":
			flags = append(flags, "--api-key")
		case "model_id":
			flags = append(flags, "--models")
		case "default", "default_profile":
			flags = append(flags, "--models")
		default:
			flags = append(flags, field)
		}
	}
	return flags
}

func newAgentService(cfg config.Config, feishuProvider feishu.AgentCredentialProvider) (*agent.Controller, error) {
	agentsPath, err := config.DefaultAgentsPath()
	if err != nil {
		return nil, err
	}
	hubSvc, err := newAgentTemplateHubService(cfg.Hub)
	if err != nil {
		return nil, err
	}
	bootstrapDefaults, err := hub.ResolveBootstrapDefaults(context.Background(), cfg.Bootstrap, hubSvc)
	if err != nil {
		return nil, err
	}
	opts := []agent.ControllerOption{
		runtimewiring.WithCodexRuntime(),
		runtimewiring.WithDSHRuntime(),
		agent.WithBootstrapDefaultTemplates(cfg.Bootstrap),
	}

	workerID, err := provisionedTemplateWorkerID()
	if err != nil {
		return nil, err
	}
	if workerID != "" {
		opts = append(opts, agent.WithProvisionedTemplateWorker(workerID))
	}

	if hubSvc != nil {
		opts = append(opts, agent.WithHubService(hubSvc))
	}
	return agent.NewControllerWithLLM(effectiveLLMConfig(cfg), cfg.Server, bootstrapDefaults.ManagerImage, agentsPath, opts...)
}

func provisionedTemplateWorkerID() (string, error) {
	if _, set := os.LookupEnv(config.AutoRoutingProfileEnv); !set || os.Getenv("OPENCSG_SANDBOX_TYPE") != "csgclaw" {
		return "", nil
	}
	derivedID, participantID := participant.TemplateBootstrapIDs(os.Getenv("TEMPLATE_ID"))
	if derivedID == "" {
		return "", nil
	}
	path, err := defaultParticipantsPath()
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

type bootstrapManagerAgentService struct {
	svc    *agent.Controller
	ensure func(context.Context, *agent.Controller) error
}

func (s bootstrapManagerAgentService) EnsureManager(ctx context.Context, _ bool) (agent.Agent, error) {
	if s.svc == nil {
		return agent.Agent{}, nil
	}
	ensure := s.ensure
	if ensure == nil {
		ensure = EnsureBootstrapManager
	}
	if err := ensure(ctx, s.svc); err != nil {
		return agent.Agent{}, err
	}
	manager, ok := s.svc.Agent(agent.ManagerUserID)
	if !ok {
		return agent.Agent{}, nil
	}
	return manager, nil
}

func newAgentManagerService(svc *agent.Controller, ensure func(context.Context, *agent.Controller) error, connectorSvc *connectors.Service) (*agentmanager.Service, error) {
	if svc == nil {
		return nil, nil
	}
	credentialProvider := agentmanager.NewConnectorServiceCredentialProvider(connectorSvc, agentmanager.DefaultConnectorGrantPolicy{})
	return agentmanager.NewService(bootstrapManagerAgentService{svc: svc, ensure: ensure}, credentialProvider), nil
}

func newAgentTemplateHubService(cfg config.HubConfig) (*hub.Service, error) {
	return hub.NewService(cfg.Resolved(), hub.DefaultStoreFactory)
}

type feishuBindingManager interface {
	Start(context.Context) error
	Reconcile(context.Context) error
	Close()
}

type channelBindingReconciler interface {
	Reconcile(context.Context) error
}

// channelBindingCoordinator keeps binding configuration changes on their owning
// channel manager. Both built-in IM and Feishu bindings are deliberately
// independent from Agent runtime lifecycle.
type channelBindingCoordinator struct {
	csgclaw      channelBindingReconciler
	csgclawQueue api.ChannelQueue
	feishu       channelBindingReconciler
}

// Keep the queue surface checked at build time; a missing method silently
// disables every queue endpoint through newChannelBindingCoordinator.
var _ api.ChannelQueue = (*csgclawsource.Source)(nil)
var _ api.ChannelQueue = (*channelBindingCoordinator)(nil)
var _ api.ChannelBindingReconciler = (*channelBindingCoordinator)(nil)

func newChannelBindingCoordinator(csgclaw, feishu channelBindingReconciler) api.ChannelBindingReconciler {
	if csgclaw == nil && feishu == nil {
		return nil
	}
	coordinator := &channelBindingCoordinator{csgclaw: csgclaw, feishu: feishu}
	if queue, ok := csgclaw.(api.ChannelQueue); ok {
		coordinator.csgclawQueue = queue
	}
	return coordinator
}

func (a *channelBindingCoordinator) SnapshotQueue(ctx context.Context, participantID, roomID, threadRootID string) ([]channel.QueueItem, error) {
	if a == nil || a.csgclawQueue == nil {
		return nil, fmt.Errorf("%w: built-in IM queue controls are not configured", channel.ErrQueueUnavailable)
	}
	return a.csgclawQueue.SnapshotQueue(ctx, participantID, roomID, threadRootID)
}

func (a *channelBindingCoordinator) ReserveQueueItem(ctx context.Context, participantID, roomID, threadRootID, messageID string) (channel.QueueItem, error) {
	if a == nil || a.csgclawQueue == nil {
		return channel.QueueItem{}, fmt.Errorf("%w: built-in IM queue controls are not configured", channel.ErrQueueUnavailable)
	}
	return a.csgclawQueue.ReserveQueueItem(ctx, participantID, roomID, threadRootID, messageID)
}

func (a *channelBindingCoordinator) CommitQueueWithdraw(ctx context.Context, participantID, messageID, outcome string) error {
	if a == nil || a.csgclawQueue == nil {
		return fmt.Errorf("%w: built-in IM queue controls are not configured", channel.ErrQueueUnavailable)
	}
	return a.csgclawQueue.CommitQueueWithdraw(ctx, participantID, messageID, outcome)
}

func (a *channelBindingCoordinator) CancelQueueWithdraw(ctx context.Context, participantID, messageID string) error {
	if a == nil || a.csgclawQueue == nil {
		return fmt.Errorf("%w: built-in IM queue controls are not configured", channel.ErrQueueUnavailable)
	}
	return a.csgclawQueue.CancelQueueWithdraw(ctx, participantID, messageID)
}

func (a *channelBindingCoordinator) PromoteQueueItem(ctx context.Context, participantID, messageID string) error {
	if a == nil || a.csgclawQueue == nil {
		return fmt.Errorf("%w: built-in IM queue controls are not configured", channel.ErrQueueUnavailable)
	}
	return a.csgclawQueue.PromoteQueueItem(ctx, participantID, messageID)
}

func (a *channelBindingCoordinator) RefreshAgentChannel(ctx context.Context, _ agent.Agent, channel string) error {
	channel = strings.ToLower(strings.TrimSpace(channel))
	switch channel {
	case csgclawchannel.ChannelID:
		if a.csgclaw == nil {
			return fmt.Errorf("channel %q binding activator is not configured", channel)
		}
		return a.csgclaw.Reconcile(ctx)
	case feishu.ChannelID:
		if a.feishu == nil {
			return fmt.Errorf("channel %q binding activator is not configured", channel)
		}
		return a.feishu.Reconcile(ctx)
	default:
		return fmt.Errorf("unsupported agent channel %q", channel)
	}
}

func newFeishuBindingManager(feishuSvc *feishu.Service, engine agentengine.Interface) (feishuBindingManager, error) {
	if feishuSvc == nil || engine == nil {
		return nil, nil
	}
	provider := feishuSvc.ConfigProvider()
	if provider == nil {
		return nil, nil
	}
	root, err := config.DefaultChannelDir(feishu.ChannelID)
	if err != nil {
		return nil, err
	}
	workers, err := feishubinding.NewPipelineFactory(feishubinding.PipelineFactoryOptions{
		Engine:    engine,
		Transport: feishutransport.NewFactory(),
		MediaRoot: filepath.Join(root, "media"),
	})
	if err != nil {
		return nil, err
	}
	manager, err := feishubinding.NewManager(feishubinding.ManagerOptions{
		Agents:   engine.Agents(),
		Provider: provider,
		Workers:  workers,
		Messages: feishuSvc.MessageBus(),
	})
	if err != nil {
		return nil, err
	}
	return manager, nil
}

func newCSGClawAdapterSource(
	ctx context.Context,
	engine *agentengine.Engine,
	agentSvc *agent.Controller, imSvc *im.Service,
	imBus *im.Bus,
	participantSvc *participant.Service,
	workReporter worklease.ParticipantWorkReporter,
	participantBridge *im.ParticipantBridge,
	interactionCoordinator *csgclawinteraction.Coordinator,
	llmSvc *llm.Service,
) (csgclawAdapterSource, error) {
	if engine == nil || agentSvc == nil || imSvc == nil || participantSvc == nil || participantBridge == nil {
		return nil, nil
	}
	store, err := delivery.NewIMTranscriptStore(imSvc, participantSvc, engine)
	if err != nil {
		return nil, err
	}
	attachmentResolver, err := files.NewLocalResolver(imSvc, engine)
	if err != nil {
		return nil, err
	}
	rendererOptions := []delivery.RendererOption{delivery.WithInteractionProjector(interactionCoordinator)}
	if llmSvc != nil {
		rendererOptions = append(rendererOptions, delivery.WithTaskTitleCallback(delivery.NewTaskTitleCallback(ctx, imSvc, agentSvc.Models(), llmSvc)))
	}
	adapterOptions := []execution.Option{
		execution.WithDiagnostics(imSvc.Diagnostics()),
		execution.WithRoomContextProvider(participantBridge.RoomContext),
		execution.WithWorkerTurnEndHandler(participantBridge.EndWorkerTurn),
		execution.WithUnreadUpdates(imSvc.PendingAutonomousNotification, imSvc.AutonomousTaskThread),
		execution.WithResourceInputProvider(participantBridge.ResourceInput),
		execution.WithTaskRooms(imSvc.Room),
		execution.WithAttachmentResolver(attachmentResolver),
		execution.WithParticipantWorkReporter(workReporter),
	}
	if registrar, ok := workReporter.(agentruntime.TurnControllerRegistrar); ok {
		adapterOptions = append(adapterOptions, execution.WithTurnControllerRegistrar(registrar))
	}
	adapter, err := execution.New(engine, delivery.NewTranscriptRenderer(store, rendererOptions...), adapterOptions...)
	if err != nil {
		return nil, err
	}
	participantBridge.SetRoomContextResetter(adapter.ResetRoomContext)
	manager, err := binding.NewManager(adapter, ingress.WithMessageExists(imSvc.MessageExists))
	if err != nil {
		return nil, err
	}
	if interactionCoordinator != nil {
		interactionCoordinator.SetSubmitter(manager)
	}
	source, err := csgclawsource.New(participantBridge, imBus, participantSvc, engine.Agents(), manager)
	if err != nil {
		manager.Close()
		return nil, err
	}
	return source, nil
}

func sandboxServiceOptions(cfg config.SandboxConfig) ([]agent.ControllerOption, error) {
	return sandboxproviders.ServiceOptions(cfg)
}

func resetOutdatedLocalStore(timer *startupTimer) error {
	root, err := config.DefaultDir()
	if err != nil {
		return err
	}
	timer.begin("check_outdated_store")
	if _, err := localstore.ResetOutdatedStore(root, nil); err != nil {
		return fmt.Errorf("reset outdated local store: %w", err)
	}
	return nil
}

func migrateLocalStore(ctx context.Context, configPath string, timer *startupTimer) error {
	root, err := config.DefaultDir()
	if err != nil {
		return err
	}
	timer.begin("migrate_retired_agents")
	path := strings.TrimSpace(configPath)
	if path == "" {
		path, err = config.DefaultPath()
		if err != nil {
			return err
		}
	}
	// Loading models reads the same root state that migration locks. Resolve
	// configuration outside that lock, but require it only for stored sandboxes.
	cfg, providerErr := config.Load(path)
	if err := retiredclaws.MigrateAgents(ctx, root, func(ctx context.Context, agentID string) (sandbox.Runtime, error) {
		if providerErr != nil {
			return nil, providerErr
		}
		provider, err := sandboxproviders.Provider(cfg.Sandbox)
		if err != nil {
			return nil, err
		}
		return provider.Open(ctx, filepath.Join(root, config.AgentsDirName, agentID, config.RuntimeHomeDirName))
	}); err != nil {
		slog.Warn("retired runtime Agent migration failed; continuing startup with original records for retry", "error", err)
	}
	timer.begin("cleanup_retired_homes")
	if err := retiredclaws.CleanupAgentSandboxHomes(ctx, root, func(ctx context.Context, home string) error {
		return boxlitecli.NewProvider().CheckHomeStopped(ctx, home)
	}, path); err != nil {
		slog.Warn("retired Agent sandbox home cleanup incomplete; continuing startup and retrying later", "error", err)
	}
	timer.begin("rewrite_config")
	// Retry config cleanup after Agent migration so desktop and daemon startup
	// remove legacy provider input in the same successful upgrade.
	if cfg, err := config.Load(path); err == nil {
		cleanup := false
		if !retiredclaws.PendingAgents(root) {
			cleanup = cfg.ClearRetiredSandboxConfig()
		}
		if cleanup || cfg.NeedsMigrationRewrite() {
			migrations.RewriteConfigBestEffort(path, func() error { return cfg.Save(path) }, retiredclaws.GeneratedBackupEntry)
		}
	}
	return nil
}

func newIMService(bus *im.Bus) (*im.Service, error) {
	imStatePath, err := config.DefaultIMStatePath()
	if err != nil {
		return nil, err
	}
	return im.NewServiceFromPathWithBus(imStatePath, bus)
}

func newParticipantService(engine agentengine.Interface, imSvc *im.Service) (*participant.Service, error) {
	participantsPath, err := defaultParticipantsPath()
	if err != nil {
		return nil, err
	}
	store, err := participant.NewStore(participantsPath)
	if err != nil {
		return nil, err
	}
	participantSvc := participant.NewService(
		store,
		participant.WithAgentEngine(engine),
		participant.WithIMService(imSvc),
	)
	if deleted, err := participantSvc.RepairDanglingCSGClawAgentParticipants(); err != nil {
		return nil, err
	} else if len(deleted) > 0 {
		slog.Info("removed dangling CSGClaw agent participants", "count", len(deleted))
	}
	return participantSvc, nil
}

func newTeamService(imSvc *im.Service, feishuSvc *feishu.Service, participantSvc *participant.Service) (*team.Service, *team.AdapterRegistry, error) {
	teamsPath, err := config.DefaultTeamsPath()
	if err != nil {
		return nil, nil, err
	}
	store, err := team.NewStore(teamsPath)
	if err != nil {
		return nil, nil, err
	}
	adapter := team.NewCSGClawAdapter(imSvc, participantSvc)
	registry := team.NewAdapterRegistry(adapter, team.NewFeishuAdapter(feishuSvc, participantSvc))
	projector := team.NewProjectorWithRegistry(registry, nil)
	return team.NewService(team.WithStore(store), team.WithProjector(projector)), registry, nil
}

func newAgentTaskService(engine agentengine.Interface, imSvc *im.Service, participantSvc *participant.Service) (*agenttask.Service, error) {
	tasksDir, err := config.DefaultTasksDir()
	if err != nil {
		return nil, err
	}
	store, err := taskcore.NewStore(tasksDir)
	if err != nil {
		return nil, err
	}
	core := taskcore.NewService(taskcore.WithStore(store))
	return agenttask.NewService(core, imSvc, engine, participantSvc), nil
}

func newScheduledTaskService(agentTaskSvc *agenttask.Service) (*scheduledtask.Service, error) {
	dir, err := config.DefaultScheduledTasksDir()
	if err != nil {
		return nil, err
	}
	store, err := scheduledtask.NewStore(dir)
	if err != nil {
		return nil, err
	}
	return scheduledtask.NewService(store, agentTaskSvc)
}

func buildFeishuComponents() (feishu.AgentCredentialProvider, *feishu.Service, error) {
	participantsPath, err := defaultParticipantsPath()
	if err != nil {
		return nil, nil, err
	}
	provider := participantprovider.New(participantsPath)
	svc, err := NewFeishuService(provider)
	if err != nil {
		return nil, nil, err
	}
	return provider, svc, nil
}

func newFeishuService(provider feishu.Provider) (*feishu.Service, error) {
	return feishu.NewServiceWithProvider(provider), nil
}

func defaultParticipantsPath() (string, error) {
	return config.DefaultStatePath()
}

// prepareCSGHubStartupAccount runs only for CSGHub deployments.
func prepareCSGHubStartupAccount(ctx context.Context, cached config.ProviderConfig) (bool, error) {
	if auth.UsesSandboxEgress() {
		// The gateway catalog belongs to this sandbox even when home was reused.
		status, err := auth.Default().Status(ctx)
		return status.Authenticated, err
	}
	gateway := strings.TrimSpace(os.Getenv("CSGCLAW_LLM_BASE_URL"))
	if gateway == "" {
		gateway = os.Getenv("CSGHUB_AIGATEWAY_URL")
	}
	status, err := auth.Default().EnsureTokenLogin(ctx, os.Getenv("CSGHUB_USER_TOKEN"), auth.Environment{
		OpenCSGBaseURL:   os.Getenv("CSGHUB_BASE_URL"),
		CSGHubBaseURL:    os.Getenv("CSGHUB_API_BASE_URL"),
		AIGatewayBaseURL: gateway,
	})
	if err != nil || !status.Authenticated {
		return false, err
	}
	// A crash between saving the login and discovery may leave an older catalog.
	checkedAt, _ := time.Parse(time.RFC3339Nano, cached.LastCheckedAt)
	stale := status.LoggedInAt != nil && checkedAt.Before(*status.LoggedInAt)
	return stale || cached.Status != agent.ModelProviderStatusConnected, nil
}

func newLLMService(cfg config.Config, svc *agent.Controller) (*llm.Service, error) {
	if svc == nil {
		return nil, nil
	}
	_, modelCfg, err := effectiveLLMConfig(cfg).Resolve("")
	if err != nil {
		modelCfg = config.ModelConfig{}
	}
	if cfg.IsCSGHubDeployment() {
		return llm.NewCSGHubService(modelCfg, svc, llm.CSGHubGatewayConfig{
			GatewayURL: os.Getenv("CSGCLAW_LLM_BASE_URL"),
			HubURL:     os.Getenv("CSGHUB_API_BASE_URL"),
			UserToken:  os.Getenv("CSGHUB_USER_TOKEN"),
			UserName:   os.Getenv("CSGHUB_USER_NAME"),
			UserUUID:   os.Getenv("CSGHUB_USER_UUID"),
		}), nil
	}
	return llm.NewService(modelCfg, svc), nil
}

func effectiveLLMConfig(cfg config.Config) config.LLMConfig {
	if !cfg.Models.IsZero() {
		return cfg.Models.Normalized()
	}
	if !cfg.LLM.IsZero() {
		return cfg.LLM.Normalized()
	}
	return config.SingleProfileLLM(cfg.Model)
}

func formatEffectiveProviders(llmCfg config.LLMConfig) string {
	llmCfg = llmCfg.Normalized()
	var b strings.Builder
	for _, name := range sortedProviderNames(llmCfg.Providers) {
		provider := llmCfg.Providers[name].Resolved()
		fmt.Fprintf(&b, `
[models.providers.%s]
base_url = %q
api_key = %q
models = %s
`, name, provider.BaseURL, partiallyMaskSecret(provider.APIKey), formatModelList(provider.Models))
		if provider.ReasoningEffort != "" {
			fmt.Fprintf(&b, "reasoning_effort = %q\n", provider.ReasoningEffort)
		}
	}
	return b.String()
}

func sortedProviderNames(providers map[string]config.ProviderConfig) []string {
	names := make([]string, 0, len(providers))
	for name := range providers {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func formatModelList(models []string) string {
	if len(models) == 0 {
		return "[]"
	}
	quoted := make([]string, 0, len(models))
	for _, modelID := range models {
		modelID = strings.TrimSpace(modelID)
		if modelID == "" {
			continue
		}
		quoted = append(quoted, strconv.Quote(modelID))
	}
	if len(quoted) == 0 {
		return "[]"
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}
