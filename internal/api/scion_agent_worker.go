package api

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"

	"io"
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
		return errors.New("Scion worker requires an authenticated local server")
	}
	local, err := h.resolveSessionAgent(id)
	if err != nil || local.Spec.Runtime.Adapter != "codex" || local.Spec.Runtime.Sandboxed {
		return errors.New("Scion requires a local Codex agent")
	}
	exe, err := h.apps.ScionWorkerCLI(ctx)
	if err != nil {
		return errors.New("could not install the managed Scion CLI")
	}
	var issued struct {
		Token       string `json:"token"`
		WorkerToken string `json:"worker_token"`
		TokenID     string `json:"token_id"`
		ID          string `json:"id"`
	}
	if err = c.Call(ctx, "agent_registry_token_create", map[string]any{"agent": p.AgentID, "name": "CSGClaw", "ttl_seconds": 2592000}, &issued); err != nil {
		return err
	}
	if issued.Token == "" {
		issued.Token = issued.WorkerToken
	}
	if issued.TokenID == "" {
		issued.TokenID = issued.ID
	}
	if issued.TokenID == "" || !strings.HasPrefix(issued.Token, "scna_wk_") {
		if issued.TokenID != "" {
			_ = c.Call(ctx, "agent_registry_token_revoke", map[string]any{"agent": p.AgentID, "token_id": issued.TokenID}, nil)
		}
		return errors.New("invalid Scion worker credential")
	}
	p.TokenID = issued.TokenID
	p.Enabled = true
	state.Publications[id] = p
	if err = h.apps.SaveScionRegistry(resource, state); err == nil {
		err = h.launchScionWorker(exe, id, p, issued.Token)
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
		return errors.New("local executable unavailable")
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return errors.New("could not open local Scion worker")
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
		result, err := h.executeScionTask(r.Context(), id, task)
		if err != nil {
			http.Error(w, "execution failed", 500)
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
		return errors.New("could not start scn agent serve")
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
		return p.Scope == "no_repo"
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

func (h *Handler) executeScionTask(ctx context.Context, id string, task scionworker.Task) (string, error) {
	fail := errors.New("Scion task execution failed")
	if !agentSessionIDPattern.MatchString(task.ID) || strings.TrimSpace(task.Prompt) == "" || len(task.Prompt) > scionworker.MaxInput-4096 {
		return "", fail
	}
	workspace, err := os.MkdirTemp("", "csgclaw-scion-")
	if err != nil {
		return "", fail
	}
	defer os.RemoveAll(workspace)
	executor := relay.LocalExecutor{Client: apiclient.New(h.internalBaseURL, h.serverAccessToken, nil), AgentID: id, Scope: "scion/" + task.AgentID, Personal: &relay.PersonalSettings{ExecutionMode: relay.ExecutionReadOnly}, ScionWorkspace: workspace}
	if !executor.Ready(ctx) {
		return "", fail
	}
	input, err := json.Marshal(task.Prompt)
	if err != nil {
		return "", fail
	}
	result := executor.Execute(ctx, relay.Frame{SessionID: task.ID, ResponseID: task.ID, Input: input, CallerDevice: "CSGScion"})
	if result.Type != "response.completed" || result.OutputText == "" || len(result.OutputText) > scionworker.MaxOutput {
		return "", fail
	}
	return result.OutputText, nil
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
			_ = h.setScionWorker(ctx, c, resource, state, id, true)
			c.Close()
		}
		for _, room := range h.im.Bootstrap().Rooms {
			for n, task := range room.ScionRemoteTasks {
				if task.Active() && task.Owner == state.Owner {
					h.watchScionRemoteTask(room.ID, n, task)
				}
			}
		}
	}()
}
