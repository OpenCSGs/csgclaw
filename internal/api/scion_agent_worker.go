package api

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"csgclaw/internal/apiclient"
	"csgclaw/internal/apitypes"
	"csgclaw/internal/apps"
	"csgclaw/internal/relay"
	"csgclaw/internal/scionworker"
)

var (
	errScionWorkerCredential = errors.New("Scion could not issue a usable worker credential")
	errScionWorkerInstall    = errors.New("could not install the managed Scion CLI")
	errScionWorkerStart      = errors.New("could not start the local Scion worker")
)

func issueScionWorkerCredential(ctx context.Context, c scionClient, agent string) (string, string, error) {
	var issued struct {
		Secret string `json:"secret"`
		Token  struct {
			ID      string `json:"token_id"`
			AgentID string `json:"agent_id"`
		} `json:"token"`
	}
	if err := c.Call(ctx, "agent_registry_token_create", map[string]any{"agent": agent, "name": "CSGClaw", "ttl_seconds": 2592000}, &issued); err != nil {
		return "", "", errScionWorkerCredential
	}
	if issued.Token.ID == "" || issued.Token.AgentID != agent || !strings.HasPrefix(issued.Secret, "scna_wk_") || strings.TrimSpace(issued.Secret) != issued.Secret {
		if issued.Token.ID != "" {
			_ = c.Call(ctx, "agent_registry_token_revoke", map[string]any{"agent": agent, "token_id": issued.Token.ID}, nil)
		}
		return "", "", errScionWorkerCredential
	}
	return issued.Token.ID, issued.Secret, nil
}

type scionWorker struct {
	cancel context.CancelFunc
	done   chan struct{}
}

func (h *Handler) setScionWorker(ctx context.Context, c scionClient, resource string, state apps.ScionRegistryState, id string, enabled bool) error {
	reg := &h.scionRegistry
	p := state.Publications[id]
	if worker := reg.workers[id]; worker != nil {
		if enabled && p.Enabled {
			return nil
		}
		worker.cancel()
		<-worker.done
		delete(reg.workers, id)
	}
	if p.TokenID != "" {
		if err := c.Call(ctx, "agent_registry_token_revoke", map[string]any{"agent": p.AgentID, "token_id": p.TokenID}, nil); err != nil {
			return err
		}
	}
	p.TokenID = ""
	p.Enabled = false
	state.Publications[id] = p
	if err := h.apps.SaveScionRegistry(resource, state); err != nil || !enabled {
		return err
	}
	if h.relayContext == nil || h.relayContext.Err() != nil || h.serverAccessToken == "" {
		return errScionWorkerStart
	}
	local, err := h.resolveSessionAgent(id)
	if err != nil || local.Spec.Runtime.Adapter != "codex" || local.Spec.Runtime.Sandboxed || h.connectorReadOnlyAgent(id) {
		return errors.New("Scion requires a local Codex agent")
	}
	exe, err := h.apps.ScionWorkerCLI(ctx)
	if err != nil {
		return errScionWorkerInstall
	}
	tokenID, secret, err := issueScionWorkerCredential(ctx, c, p.AgentID)
	if err != nil {
		return err
	}
	p.TokenID = tokenID
	p.Enabled = true
	state.Publications[id] = p
	if err = h.apps.SaveScionRegistry(resource, state); err == nil {
		err = h.launchScionWorker(exe, id, p, secret)
	}
	if err != nil {
		if revokeErr := h.setScionWorker(ctx, c, resource, state, id, false); revokeErr != nil {
			return revokeErr
		}
		return err
	}
	return nil
}

func (h *Handler) launchScionWorker(exe, id string, p apps.ScionPublication, token string) error {
	self, err := os.Executable()
	if err != nil {
		return errScionWorkerStart
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return errScionWorkerStart
	}
	key := rand.Text()
	ctx, cancel := context.WithCancel(h.relayContext)
	worker := &scionWorker{cancel: cancel, done: make(chan struct{})}
	server := &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+key)) != 1 {
			http.Error(w, "unauthorized", 401)
			return
		}
		var task scionworker.Task
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, scionworker.MaxInput)).Decode(&task) != nil || task.AgentID != p.AgentID || !scionWorkerAllowed(p, task.Repo) {
			http.Error(w, "invalid task", 400)
			return
		}
		result, err := h.executeScionTask(r.Context(), id, task, exe, r.Header.Get(scionworker.TaskTokenHeader))
		if err != nil {
			slog.Warn("Scion task failed", "agent_id", id, "task_id", task.ID, "error", err)
			code := scionworker.FailureCode(err.Error())
			if code == "" {
				code = "execution failed"
			}
			http.Error(w, code, http.StatusInternalServerError)
			return
		}
		_, _ = io.WriteString(w, result)
	})}
	cmd := exec.CommandContext(ctx, exe, "--endpoint", scionOrigin, "agent", "serve", "--agent", p.AgentID, "--protocol", "stdio", "--exec", self, "--exec-arg", "scion-worker", "--concurrency", "1", "--queue-capacity", "1")
	cmd.Dir = filepath.Dir(exe)
	cmd.Env = []string{"SCION_AGENT_WORKER_TOKEN=" + token, "CSGCLAW_SCION_WORKER_KEY=" + key, "CSGCLAW_SCION_WORKER_URL=http://" + listener.Addr().String()}
	for _, name := range []string{"PATH", "SYSTEMROOT", "TEMP", "TMP", "TMPDIR", "HTTPS_PROXY", "HTTP_PROXY", "NO_PROXY", "https_proxy", "http_proxy", "no_proxy", "SSL_CERT_FILE", "SSL_CERT_DIR"} {
		if value, ok := os.LookupEnv(name); ok {
			cmd.Env = append(cmd.Env, name+"="+value)
		}
	}
	if err = cmd.Start(); err != nil {
		cancel()
		listener.Close()
		return errScionWorkerStart
	}
	reg := &h.scionRegistry
	if reg.workers == nil {
		reg.workers = map[string]*scionWorker{}
	}
	reg.workers[id] = worker
	reg.wg.Add(1)
	go func() {
		defer reg.wg.Done()
		go func() { _ = server.Serve(listener) }()
		_ = cmd.Wait()
		cancel()
		_ = server.Close()
		close(worker.done)
		reg.mu.Lock()
		if reg.workers[id] == worker {
			delete(reg.workers, id)
		}
		reg.mu.Unlock()
	}()
	return nil
}

func scionWorkerAllowed(p apps.ScionPublication, repo string) bool {
	if repo == "" {
		return p.Scope == "no_repo" || p.Scope == "selected_repos" || p.Scope == "namespace_all"
	}
	if !scionRepoPath.MatchString(repo) || !strings.Contains(p.Name, "/") {
		return false
	}
	switch p.Scope {
	case "selected_repos":
		return slices.ContainsFunc(p.Repos, func(bound string) bool { return scionIdentityRepoKey(bound) == scionIdentityRepoKey(repo) })
	case "namespace_all":
		ns := p.Name[:strings.LastIndex(p.Name, "/")]
		if strings.HasPrefix(p.Name, "user/") {
			owner, _, _ := strings.Cut(strings.TrimPrefix(p.Name, "user/"), "/")
			return strings.HasPrefix(scionIdentityRepoKey(repo), owner+"/")
		}
		return !strings.HasPrefix(repo, "user/") && strings.HasPrefix(repo, ns+"/")
	}
	return false
}

func (h *Handler) executeScionTask(ctx context.Context, id string, task scionworker.Task, exe, taskToken string) (string, error) {
	fail := errors.New("Scion task execution failed")
	if !agentSessionIDPattern.MatchString(task.ID) || strings.TrimSpace(task.Prompt) == "" || len(task.Prompt) > scionworker.MaxInput-4096 {
		return "", fail
	}
	workspace, err := os.MkdirTemp("", "csgclaw-scion-")
	if err != nil {
		return "", fail
	}
	defer os.RemoveAll(workspace)
	assignment, err := prepareScionWorkspace(ctx, workspace, exe, taskToken, task)
	if err != nil {
		return "", err
	}
	// The temporary directory isolates the runtime. Only repository tasks need file tools.
	mode := relay.ExecutionReadOnly
	if task.Repo != "" {
		mode = relay.ExecutionStandard
	}
	executor := relay.LocalExecutor{
		Client: apiclient.New(h.internalBaseURL, h.serverAccessToken, nil), AgentID: id,
		Scope: "scion/" + task.AgentID, Personal: &relay.PersonalSettings{ExecutionMode: mode},
		ScionWorkspace: workspace,
	}
	if !executor.Ready(ctx) {
		return "", errors.New("agent_unavailable")
	}
	input, err := json.Marshal(task.Prompt)
	if err != nil {
		return "", fail
	}
	result := executor.Execute(ctx, relay.Frame{SessionID: task.ID, ResponseID: task.ID, Input: input, CallerDevice: "CSGScion"})
	if result.Error != nil {
		if code := scionworker.FailureCode(result.Error.Code); code != "" {
			return "", errors.New(code)
		}
	}
	if result.Type != "response.completed" || len(result.OutputText) > scionworker.MaxOutput {
		return "", fail
	}
	if strings.TrimSpace(result.OutputText) == "" {
		return "", errors.New("scion_empty_reply")
	}
	if assignment == nil {
		return result.OutputText, nil
	}
	return assignment.delivery(workspace, result.OutputText)
}

func (h *Handler) resumeScionServices() {
	ctx := h.relayContext
	if h.apps == nil || h.im == nil {
		return
	}
	reg := &h.scionRegistry
	reg.wg.Add(1)
	go func() {
		defer reg.wg.Done()
		reg.mu.Lock()
		defer reg.mu.Unlock()
		resource, state, err := h.scionRegistryState(ctx)
		if err != nil {
			return
		}
		for id, p := range state.Publications {
			if !p.Enabled || reg.workers[id] != nil {
				continue
			}
			c, err := h.connectScion(ctx, apitypes.Room{})
			if err != nil {
				continue
			}
			if err := h.setScionWorker(ctx, c, resource, state, id, true); err != nil && ctx.Err() == nil {
				slog.Warn("restore Scion worker", "agent_id", id, "error", err)
			}
			c.Close()
		}
		for _, room := range h.im.Bootstrap().Rooms {
			if room.CloudAgent != nil && room.CloudAgent.Provider == "scion" || room.CloudAgent == nil && len(room.ScionRemoteMembers) > 0 {
				if _, _, pending := cloudTaskPending(room); pending {
					h.startCloudTask(room.ID)
				}
			}
			for n, task := range room.ScionRemoteTasks {
				if task.Active() && task.Owner == state.Owner {
					h.watchScionRemoteTask(room.ID, n, task)
				}
			}
		}
	}()
}
