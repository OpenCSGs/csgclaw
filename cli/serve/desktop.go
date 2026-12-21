package serve

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/url"
	"os"
	"strings"
	"time"

	"csgclaw/cli/command"
	agent "csgclaw/internal/agentengine/agents"
	appbootstrap "csgclaw/internal/app"
	"csgclaw/internal/auth"
	"csgclaw/internal/config"
	"csgclaw/internal/desktop"
	internalonboard "csgclaw/internal/onboard"
	"csgclaw/internal/server"
)

const (
	maxDesktopControlMessageBytes = 64 * 1024
	desktopParentEOFGracePeriod   = 1500 * time.Millisecond
	desktopRendererListenAddr     = "127.0.0.1:" + config.DefaultHTTPPort
	// Allow a slow first render to complete before background setup competes for CPU and disk.
	desktopRendererReadyTimeout = 2 * time.Minute
)

func (desktopServeCmd) Name() string {
	return "_desktop-serve"
}

func (desktopServeCmd) Summary() string {
	return "Internal Electron sidecar entrypoint."
}

func (desktopServeCmd) Hidden() bool {
	return true
}

func (desktopServeCmd) Run(parent context.Context, run *command.Context, args []string, globals command.GlobalOptions) error {
	fs := run.NewFlagSet("_desktop-serve", run.Program+" _desktop-serve [flags]", "Internal Electron sidecar entrypoint.")
	configPathFlag := fs.String("config", globals.Config, "config file path")
	logLevel := fs.String("log-level", "info", "log level: debug, info, warn, error")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := validateServeInstallation(); err != nil {
		return err
	}

	restoreLogger, err := configureServeLogger(run.Stderr, *logLevel)
	if err != nil {
		return err
	}
	defer restoreLogger()
	// Marks when Go reached main; Electron logs the spawn time in backend.log.
	slog.Info("desktop sidecar process started", "pid", os.Getpid())
	timer := newStartupTimer()
	defer timer.stop()

	timer.begin("read_bootstrap")
	reader := bufio.NewReaderSize(run.Stdin, maxDesktopControlMessageBytes)
	bootstrap, err := readDesktopBootstrap(reader)
	if err != nil {
		return err
	}

	timer.begin("instance_lock")
	instanceLock, err := appbootstrap.AcquireInstanceLock()
	if err != nil {
		return err
	}
	defer func() {
		if instanceLock != nil {
			_ = instanceLock.Release()
		}
	}()

	if err := resetOutdatedLocalStore(timer); err != nil {
		return err
	}
	recordLogLocations(logLocations{desktopDir: bootstrap.LogDirectory})

	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	var rendererReady chan struct{}
	if bootstrap.WaitForRenderer {
		rendererReady = make(chan struct{})
	}
	go monitorDesktopControlChannel(ctx, cancel, reader, rendererReady)

	configPath := strings.TrimSpace(*configPathFlag)
	if configPath == "" {
		configPath, err = config.DefaultPath()
		if err != nil {
			return err
		}
	}
	timer.begin("bootstrap_state")
	// Bootstrap only local state before the renderer can connect. The serving
	// manager still detects providers after the listeners are ready.
	if err := ensureServeBootstrapState(ctx, internalonboard.EnsureStateOptions{
		ConfigPath: configPath, NoAuthDetect: true, DeferBundledSkills: true,
	}); err != nil {
		return err
	}
	timer.begin("load_config")
	cfg, err := loadConfig(configPath)
	if err != nil {
		return err
	}

	timer.begin("listen")
	rendererListener, sandboxListener, err := listenDesktopEndpoints()
	if err != nil {
		return err
	}
	defer rendererListener.Close()
	defer sandboxListener.Close()

	// Agent runtime configuration uses the sandbox listener, while Electron only
	// receives the separate Renderer loopback URL in the ready message.
	cfg.Server.ListenAddr = sandboxListener.Addr().String()
	cfg.Server.AdvertiseBaseURL = ""
	rendererBaseURL := "http://" + rendererListener.Addr().String()
	sandboxManagerBaseURL := agent.ResolveLocalRuntimeBaseURL(cfg.Server)

	ready, err := desktop.NewReadyMessage(bootstrap.InstanceID, rendererBaseURL)
	if err != nil {
		return err
	}

	go func() {
		if err := auth.Default().PrepareDesktopLogin(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("desktop sign-in discovery failed", "error", err)
		}
	}()

	return serveForegroundWithConfigPath(ctx, run, cfg, configPath, "", serveOptions{
		Quiet:           true,
		RendererReady:   rendererReady,
		Distribution:    "electron",
		Listener:        rendererListener,
		SandboxListener: sandboxListener,
		StartupTimer:    timer,
		Desktop: &server.DesktopOptions{
			BaseURL:           ready.BaseURL,
			SessionToken:      bootstrap.SessionToken,
			ServerAccessToken: cfg.Server.AccessToken,
			ServerAccessHosts: desktopServerAccessHosts(sandboxManagerBaseURL, sandboxListener.Addr()),
		},
		OnListening: func() {
			if err := json.NewEncoder(run.Stdout).Encode(ready); err != nil {
				cancel()
			}
		},
	})
}

func listenDesktopEndpoints() (net.Listener, net.Listener, error) {
	return listenDesktopEndpointsWith(net.Listen)
}

func listenDesktopEndpointsWith(listen func(string, string) (net.Listener, error)) (net.Listener, net.Listener, error) {
	rendererListener, err := listen("tcp4", desktopRendererListenAddr)
	if err != nil {
		return nil, nil, fmt.Errorf("listen on desktop renderer loopback address: %w", err)
	}
	sandboxListener, err := listen("tcp4", "0.0.0.0:0")
	if err != nil {
		_ = rendererListener.Close()
		return nil, nil, fmt.Errorf("listen on desktop sandbox address: %w", err)
	}
	return rendererListener, sandboxListener, nil
}

func desktopServerAccessHosts(runtimeBaseURL string, listenerAddr net.Addr) []string {
	if listenerAddr == nil {
		return nil
	}
	parsed, err := url.Parse(strings.TrimRight(strings.TrimSpace(runtimeBaseURL), "/"))
	if err != nil || parsed.Scheme != "http" || parsed.User != nil || parsed.Hostname() == "" {
		return nil
	}
	_, listenerPort, err := net.SplitHostPort(listenerAddr.String())
	if err != nil || parsed.Port() != listenerPort {
		return nil
	}
	loopbackHost := net.JoinHostPort("127.0.0.1", listenerPort)
	if strings.EqualFold(parsed.Host, loopbackHost) {
		return []string{loopbackHost}
	}
	return []string{loopbackHost, parsed.Host}
}

func readDesktopBootstrap(reader *bufio.Reader) (desktop.BootstrapMessage, error) {
	line, err := reader.ReadString('\n')
	if err != nil && !(err == io.EOF && len(line) > 0) {
		return desktop.BootstrapMessage{}, fmt.Errorf("read desktop bootstrap message: %w", err)
	}
	if len(line) > maxDesktopControlMessageBytes {
		return desktop.BootstrapMessage{}, fmt.Errorf("desktop bootstrap message is too large")
	}

	var message desktop.BootstrapMessage
	if err := json.Unmarshal([]byte(line), &message); err != nil {
		return desktop.BootstrapMessage{}, fmt.Errorf("decode desktop bootstrap message: %w", err)
	}
	if err := message.Validate(); err != nil {
		return desktop.BootstrapMessage{}, err
	}
	return message, nil
}

func waitForDesktopRenderer(ctx context.Context, ready <-chan struct{}) bool {
	timer := time.NewTimer(desktopRendererReadyTimeout)
	defer timer.Stop()

	timedOut := false
	select {
	case <-ctx.Done():
		return false
	case <-ready:
	case <-timer.C:
		timedOut = true
	}
	if ctx.Err() != nil {
		return false
	}
	if timedOut {
		slog.Warn("desktop renderer did not report ready; starting background manager setup", "timeout", desktopRendererReadyTimeout)
	} else {
		slog.Info("desktop renderer ready; starting background manager setup")
	}
	return true
}

func monitorDesktopControlChannel(ctx context.Context, cancel context.CancelFunc, reader *bufio.Reader, rendererReady chan struct{}) {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 1024), maxDesktopControlMessageBytes)
	for scanner.Scan() {
		var message desktop.ControlMessage
		if err := json.Unmarshal(scanner.Bytes(), &message); err != nil {
			continue
		}
		switch message.Type {
		case desktop.MessageTypeShutdown:
			cancel()
			return
		case desktop.MessageTypeRendererReady:
			if rendererReady != nil {
				close(rendererReady)
				rendererReady = nil
			}
		}
	}

	timer := time.NewTimer(desktopParentEOFGracePeriod)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
		cancel()
	}
}
