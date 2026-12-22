package codex

import (
	"context"
	"csgclaw/internal/agentengine/contract"
	"csgclaw/internal/diagnostics"
	"csgclaw/internal/modelcap"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	stdruntime "runtime"
	"slices"
	"strings"
	"sync"
	"time"

	agentruntime "csgclaw/internal/runtime"
	larkextension "csgclaw/internal/runtimeextension/larkcli"
)

type liveSession struct {
	shared      *sharedProcess
	lifetime    context.Context
	retire      context.CancelFunc
	calls       sync.RWMutex
	migrationMu sync.Mutex
	// Immutable projection of the logical Agent's tool environment.
	shellEnv              map[string]string
	diagnosticObserver    *diagnostics.RuntimeObserver
	serverInfo            json.RawMessage
	stopErr               error
	stopReason            string
	exitFailure           *contract.TurnError // Published by closing done.
	telemetry             *nativeTelemetry
	compactingThreads     map[string]bool
	compactionUsageReady  map[string]bool
	contextUsage          map[string]modelcap.ContextUsage
	threadModels          map[string]contract.TurnModel
	mu                    sync.Mutex
	conversationPersistMu sync.Mutex
	preparingThreads      map[string]chan struct{}
	defaultThreadLoaded   bool
	// Only threads created by this process can be replaced when upgrading room tools.
	unusedThreads          map[string]bool
	memoryCheckpointMu     sync.Mutex
	memoryMaintenanceMu    sync.Mutex
	staleCatalogs          map[string]uint64
	mcpReloadMu            sync.Mutex
	nodeREPLThreadPolicies map[nodeREPLThreadPolicy]struct{}
	mcpCatalogRevision     uint64
	session                *Session
	appClient              *appServerClient
	cmd                    *exec.Cmd
	stdin                  io.Closer
	stderr                 *diagnostics.StderrLog
	done                   chan struct{}
	spec                   SessionSpec
	conversationSessions   map[string]string
	routesClosed           bool
	routeBindings          map[string]routeBinding
	memoryCheckpointLast   map[string]time.Time
	memoryCheckpointBusy   map[string]bool
	memoryLastMaintenance  time.Time
	memoryMaintenanceID    string
	loadedConversations    map[string]bool
	filePublishingThreads  map[string]bool
	turnWaiters            map[string]*appServerTurnWaiter
	turnContexts           map[string]appServerTurnContext
	turnThreads            map[string]appServerTrackedTurn
	turnThreadOrder        []string
	commandOutputs         map[string]*appServerCommandOutputState
	legacyTools            map[string]*legacyTurnTools
	replayedAgentMessages  map[string]struct{}
	streamedAgentMessages  map[string]struct{}
	streamedAgentThreads   map[string]struct{}
	agentMessagePhases     map[string]string
	agentMessageStreams    map[string]*assistantStructuredOutputStream
	appProtocol            string
}

func (s *liveSession) sessionIDs() []string {
	if s == nil {
		return nil
	}
	seen := map[string]struct{}{}
	var ids []string
	add := func(sessionID string) {
		sessionID = strings.TrimSpace(sessionID)
		if sessionID == "" {
			return
		}
		if _, ok := seen[sessionID]; ok {
			return
		}
		seen[sessionID] = struct{}{}
		ids = append(ids, sessionID)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.session != nil {
		add(s.session.SessionID)
	}
	for _, sessionID := range s.conversationSessions {
		add(sessionID)
	}
	return ids
}

func buildSessionEnv(spec SessionSpec) []string {
	spec.Profile = spec.Profile.Normalized()
	envMap := make(map[string]string)
	if spec.ExecutionMode == ExecutionModeReadOnly {
		for _, key := range []string{"LANG", "LC_ALL", "PATH", "SSL_CERT_DIR", "SSL_CERT_FILE", "TMPDIR"} {
			if value := os.Getenv(key); value != "" {
				envMap[key] = value
			}
		}
	} else {
		for _, entry := range os.Environ() {
			key, value, ok := strings.Cut(entry, "=")
			if !ok {
				continue
			}
			if shouldOmitInheritedSessionEnvKey(key) {
				continue
			}
			envMap[key] = value
		}
	}
	if homeDir := strings.TrimSpace(spec.HomeDir); homeDir != "" {
		envMap["HOME"] = homeDir
	}
	envMap["CODEX_HOME"] = spec.CodexHomeDir
	envMap["LARKSUITE_CLI_CONFIG_DIR"] = larkextension.DisabledConfigDir(spec.CodexHomeDir)
	if apiKey := spec.Profile.APIKey; apiKey != "" {
		envMap["OPENAI_API_KEY"] = apiKey
	}
	if spec.ExecutionMode != ExecutionModeReadOnly {
		for key, value := range spec.Profile.Env {
			key = strings.TrimSpace(key)
			if key == "" {
				continue
			}
			if isReservedSessionEnvKey(key) {
				continue
			}
			envMap[key] = value
		}
	}
	// The built-in MCP is also available to read-only runtimes. Only the scoped
	// credential projected by the Controller may be used, never inherited state.
	if token := strings.TrimSpace(spec.Profile.Env[agentAccessTokenEnv]); token != "" {
		envMap[agentAccessTokenEnv] = token
	}
	keys := make([]string, 0, len(envMap))
	for key := range envMap {
		keys = append(keys, key)
	}
	out := make([]string, 0, len(keys))
	for _, key := range keys {
		out = append(out, key+"="+envMap[key])
	}
	return out
}

func shouldOmitInheritedSessionEnvKey(key string) bool {
	if agentruntime.IsManagedAgentEnvironmentKey(key) || larkextension.IsConfigurationEnv(key) {
		return true
	}
	switch strings.ToUpper(strings.TrimSpace(key)) {
	case "CSGCLAW_ACCESS_TOKEN", "CSGCLAW_CONNECTOR_CAPABILITY", "OPENAI_API_KEY", "ZDOTDIR", "BASH_ENV", "ENV", "LARKSUITE_CLI_CONFIG_DIR", "LARK_CHANNEL", "LARK_CHANNEL_HOME", "LARK_CHANNEL_PROFILE", "LARK_CHANNEL_CONFIG":
		return true
	default:
		return false
	}
}

func isReservedSessionEnvKey(key string) bool {
	if larkextension.IsConfigurationEnv(key) {
		return true
	}
	switch strings.ToUpper(strings.TrimSpace(key)) {
	case "CSGCLAW_ACCESS_TOKEN", "CSGCLAW_CONNECTOR_CAPABILITY", "HOME", "CODEX_HOME", "OPENAI_BASE_URL", "OPENAI_API_KEY", "OPENAI_MODEL", "LARKSUITE_CLI_CONFIG_DIR", "LARK_CHANNEL", "LARK_CHANNEL_HOME", "LARK_CHANNEL_PROFILE", "LARK_CHANNEL_CONFIG":
		return true
	default:
		return false
	}
}

func uniqueStrings(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	return out
}

func buildSessionEnvironment(spec SessionSpec) ([]string, map[string]string, error) {
	base := buildSessionEnv(spec)
	if strings.TrimSpace(spec.CodexHomeDir) == "" {
		return base, nil, nil
	}
	store, err := extensionStore(spec.CodexHomeDir)
	if err != nil {
		return nil, nil, err
	}
	projections, err := store.List()
	if err != nil {
		return nil, nil, err
	}
	return agentruntime.MergeExtensionEnvironment(base, spec.Profile.Env, projections)
}

func codexProxyEnvironment(environment []string, callbackURL string) []string {
	environment = agentruntime.WithLocalProxyBypass(environment, callbackURL)
	var bypass string
	for _, entry := range environment {
		key, value, _ := strings.Cut(entry, "=")
		if key == "no_proxy" {
			bypass = value
			break
		}
		if key == "NO_PROXY" || (stdruntime.GOOS == "windows" && strings.EqualFold(key, "NO_PROXY")) {
			bypass = value
		}
	}
	if bypass != "*" {
		return environment
	}
	environment = slices.DeleteFunc(environment, func(entry string) bool {
		key, _, _ := strings.Cut(entry, "=")
		switch agentruntime.CanonicalEnvironmentKey(key) {
		case "NO_PROXY":
			return true
		case "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY":
			// Windows cannot carry separate aliases. Keep curl direct by
			// withholding the environment proxies when all hosts are excluded.
			return stdruntime.GOOS == "windows"
		default:
			return false
		}
	})
	// Codex's HTTP client matches the wildcard against hostnames. Cover
	// numeric addresses explicitly, including when the proxy is system-wide.
	environment = append(environment, "NO_PROXY=*,0.0.0.0/0,::/0")
	if stdruntime.GOOS != "windows" {
		// curl requires the literal wildcard and prefers the lowercase alias.
		environment = append(environment, "no_proxy=*")
	}
	return environment
}
