package worker

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"csgclaw/cli/command"
	"csgclaw/internal/agentengine"
	"csgclaw/internal/agentengine/contract"
	"csgclaw/internal/api"
	"csgclaw/internal/app"
	"csgclaw/internal/app/runtimewiring"
	"csgclaw/internal/config"
	"csgclaw/internal/llm"

	"github.com/gorilla/websocket"
)

const protocol = "agent-control-plane.v2"
const runLimit = 32

type workerCommand struct{}

func NewCmd() command.Command         { return workerCommand{} }
func (workerCommand) Name() string    { return "worker" }
func (workerCommand) Summary() string { return "Execute tasks from Agent Control Plane" }

func (c workerCommand) Run(ctx context.Context, cli *command.Context, args []string, globals command.GlobalOptions) error {
	flags := cli.NewFlagSet("worker", "csgclaw [--config FILE] worker --url URL --computer ID --token-file FILE", c.Summary())
	endpoint := flags.String("url", os.Getenv("AGENT_CONTROL_PLANE_URL"), "Worker WebSocket endpoint")
	computer := flags.String("computer", os.Getenv("AGENT_COMPUTER_ID"), "Assigned Computer ID")
	tokenFile := flags.String("token-file", os.Getenv("AGENT_WORKER_TOKEN_FILE"), "Mounted Worker credential file")
	mcpConfig := flags.String("mcp-config", os.Getenv("AGENT_WORKER_MCP_CONFIG"), "Operator-provisioned Agent MCP server configuration")
	readinessAddress := flags.String("readiness-listen", os.Getenv("AGENT_WORKER_READINESS_LISTEN"), "Optional Worker readiness HTTP address")
	maxRuns := flags.Int("max-concurrent-runs", runLimit, "Local limit for concurrent runs across sessions (1-32)")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *maxRuns < 1 || *maxRuns > runLimit {
		return fmt.Errorf("--max-concurrent-runs must be between 1 and %d", runLimit)
	}
	temporaryToken := strings.TrimSpace(os.Getenv("AGENT_WORKER_TOKEN"))
	_ = os.Unsetenv("AGENT_WORKER_TOKEN")
	if flags.NArg() != 0 || *computer == "" || (*tokenFile == "" && temporaryToken == "") {
		return errors.New("worker requires a Computer ID and a scoped Worker credential")
	}
	address, err := workerURL(*endpoint, *computer)
	if err != nil {
		return err
	}
	lock, err := app.AcquireInstanceLock()
	if err != nil {
		return err
	}
	defer lock.Release()
	var cfg config.Config
	if globals.Config == "" {
		cfg, err = config.LoadDefault()
	} else {
		cfg, err = config.Load(globals.Config)
	}
	if err != nil {
		return err
	}
	statePath, err := config.DefaultStatePath()
	if err != nil {
		return err
	}
	bindings, err := runtimewiring.OpenSessionBindings(statePath)
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer listener.Close()
	cfg.Server.ListenAddr = listener.Addr().String()
	cfg.Server.AdvertiseBaseURL = "http://" + listener.Addr().String()
	cfg.Server.AccessToken = rand.Text()
	cfg.Server.NoAuth = false
	controller, err := runtimewiring.NewWorkerController(cfg)
	if err != nil {
		return err
	}
	defer controller.Close()
	var servers map[string]contract.MCPServerConfig
	if *mcpConfig != "" {
		data, err := os.ReadFile(*mcpConfig)
		if err != nil || json.Unmarshal(data, &servers) != nil || servers == nil {
			return errors.New("Worker MCP configuration must be a JSON object of named servers")
		}
	}
	selector, model, err := controller.Models().DefaultModel()
	if err != nil || model.ModelID == "" {
		return errors.New("Worker requires a configured default model")
	}
	engine := agentengine.New(controller)
	var gateway *llm.WorkerGateway
	var modelService *llm.Service
	if base := os.Getenv("CSGCLAW_LLM_BASE_URL"); base != "" && os.Getenv("AGENT_WORKER_ENROLLMENT_URL") != "" {
		gateway, err = llm.NewWorkerGateway(base)
		if err != nil {
			return err
		}
		modelService = gateway.Service(model)
	} else {
		modelService = runtimewiring.NewModelService(cfg, controller, model)
	}
	bridge := &http.Server{Handler: api.NewWorkerBridge(controller, engine, modelService, api.WorkerGateway{Token: cfg.Server.AccessToken, EnrollmentURL: os.Getenv("AGENT_WORKER_ENROLLMENT_URL")}), ReadHeaderTimeout: 5 * time.Second}
	defer bridge.Close()
	go func() { _ = bridge.Serve(listener) }()
	readToken := func() (string, error) {
		if *tokenFile == "" {
			value := temporaryToken
			if value == "" {
				return "", errors.New("Worker credential is unavailable")
			}
			return value, nil
		}
		token, err := os.ReadFile(*tokenFile)
		if err != nil || strings.TrimSpace(string(token)) == "" {
			return "", errors.New("Worker credential file is unavailable or empty")
		}
		return strings.TrimSpace(string(token)), nil
	}
	instance := rand.Text()
	service := executor{
		maxRuns: *maxRuns,
		gateway: gateway,
		engine:  engine, state: filepath.Dir(statePath), bindings: bindings, mcp: servers,
		files: newAttachmentTransport(address, readToken, instance),
		history: func(ctx context.Context, agent, session, bound string) (contract.NativeHistory, error) {
			target, err := engine.Agents().Get(ctx, agent, contract.AgentGetOptions{})
			if err != nil {
				return contract.NativeHistory{}, err
			}
			rt, err := controller.Runtime(target.Status.RuntimeKind)
			if err != nil {
				return contract.NativeHistory{}, err
			}
			reader, ok := rt.(contract.NativeHistoryReader)
			if !ok {
				return contract.NativeHistory{}, errors.New("native history unavailable")
			}
			binding, ok := bindings.Lookup(target.ID, session)
			if !ok {
				return contract.NativeHistory{}, errors.New("session binding unavailable")
			}
			return reader.ReadNativeHistory(ctx, target.Status.RuntimeID, contract.ConversationKey(binding.ConversationKey), bound)
		},
		start: func(ctx context.Context, id string) error {
			_, err := controller.Start(ctx, id)
			return err
		},
		model: contract.ModelSpec{Selector: selector, Provider: model.Provider, BaseURL: model.BaseURL,
			APIProtocol: model.APIProtocol, ModelID: model.ModelID, ReasoningEffort: model.ReasoningEffort},
	}
	if *readinessAddress != "" {
		probe, err := listenReadiness(*readinessAddress, service.ready.Load)
		if err != nil {
			return err
		}
		defer probe.Close()
	}
	waitingForCredential := false
	for ctx.Err() == nil {
		// Re-read the mounted credential for every connection to permit rotation.
		token, err := readToken()
		if err != nil {
			return err
		}
		header := http.Header{"Authorization": []string{"Bearer " + token}}
		dial := websocket.Dialer{Subprotocols: []string{protocol}, HandshakeTimeout: 8 * time.Second}
		conn, response, err := dial.DialContext(ctx, service.connectionURL(address, instance), header)
		if err != nil && response != nil {
			response.Body.Close()
			switch response.StatusCode {
			case http.StatusUnauthorized:
				if *tokenFile == "" {
					return fmt.Errorf("Agent Control Plane rejected the Worker connection (HTTP %d)", response.StatusCode)
				}
				// The credential provisioner can lag behind the first reconnect
				// when a suspended Computer wakes after its credential expired.
				if !waitingForCredential {
					fmt.Fprintln(cli.Stderr, "Worker is waiting for its mounted credential to refresh")
					waitingForCredential = true
				}
			case http.StatusForbidden, http.StatusUpgradeRequired:
				return fmt.Errorf("Agent Control Plane rejected the Worker connection (HTTP %d)", response.StatusCode)
			}
		}
		if err == nil {
			waitingForCredential = false
			if conn.Subprotocol() != protocol {
				conn.Close()
				return errors.New("Agent Control Plane did not negotiate the Worker protocol")
			}
			// The control plane sends WebSocket pings every eight seconds.
			err = service.connect(ctx, conn, 30*time.Second)
			if ctx.Err() == nil && err != nil {
				fmt.Fprintln(cli.Stderr, "Worker connection ended:", err)
			}
		}
		select {
		case <-ctx.Done():
		case <-time.After(time.Second):
		}
	}
	return nil
}

func (s *executor) connectionURL(address, instance string) string {
	u, _ := url.Parse(address) // validated by workerURL
	query := u.Query()
	query.Set("instance", instance)
	query.Set("max_concurrent_runs", strconv.Itoa(s.maxRuns))
	for id := range s.active {
		query.Add("last_run", id)
	}
	sort.Strings(query["last_run"])
	u.RawQuery = query.Encode()
	return u.String()
}

func listenReadiness(address string, ready func() bool) (*http.Server, error) {
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return nil, fmt.Errorf("listen for Worker readiness: %w", err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, _ *http.Request) {
		if !ready() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	probe := &http.Server{Addr: listener.Addr().String(), Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = probe.Serve(listener) }()
	return probe, nil
}

func workerURL(raw, computer string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" {
		return "", errors.New("invalid Worker WebSocket endpoint")
	}
	if u.Scheme != "wss" && !(u.Scheme == "ws" && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1" || u.Hostname() == "::1")) {
		return "", errors.New("Worker requires wss outside loopback")
	}
	query := u.Query()
	query.Set("computer_id", computer)
	u.RawQuery = query.Encode()
	return u.String(), nil
}
