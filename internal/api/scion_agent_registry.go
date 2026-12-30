package api

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/apps"
)

type scionRegistry struct {
	mu         sync.Mutex
	wg         sync.WaitGroup
	workers    map[string]*scionWorker
	dispatches sync.Map
}

type registryAgent struct {
	ID          string `json:"agent_id"`
	Name        string `json:"canonical_name"`
	DisplayName string `json:"display_name"`
	Namespace   string `json:"namespace"`
	Visibility  string `json:"visibility,omitempty"`
	Creator     string `json:"created_by"`
	Description string `json:"description"`
	Scope       struct {
		Mode  string `json:"mode"`
		Repos []struct {
			Repo string `json:"repo"`
		} `json:"repos"`
	} `json:"repo_scope_policy"`
	Version struct {
		Skills []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"skills"`
	} `json:"version_detail"`
	Capacity struct {
		Online int `json:"online_workers"`
		Slots  int `json:"schedulable_slots"`
	} `json:"capacity"`
	Intake struct {
		State string `json:"state"`
	} `json:"intake"`
	Favorite bool   `json:"favorite"`
	LocalID  string `json:"local_id,omitempty"`
	Avatar   string `json:"avatar,omitempty"`
}

func (a registryAgent) available() bool {
	return a.ID != "" && a.Capacity.Online > 0 && a.Capacity.Slots > 0 && a.Intake.State == "accepting"
}

func registryAgents(ctx context.Context, c scionClient, repo string) ([]registryAgent, error) {
	if repo != "" {
		return listRegistryAgents(ctx, c, "repo_eligible_agents_list", map[string]any{})
	}
	return listRegistryAgents(ctx, c, "agent_registry_list", map[string]any{})
}

func listRegistryAgents(ctx context.Context, c scionClient, name string, args map[string]any) ([]registryAgent, error) {
	args["limit"] = 100
	agents := []registryAgent{}
	for {
		var page struct {
			Agents []json.RawMessage `json:"agents"`
			Next   string            `json:"next_page_token"`
		}
		if err := c.Call(ctx, name, args, &page); err != nil {
			return nil, err
		}
		for _, item := range page.Agents {
			var a registryAgent
			if name != "agent_registry_list" {
				var entry struct {
					Agent registryAgent `json:"agent"`
				}
				if err := json.Unmarshal(item, &entry); err != nil {
					return nil, err
				}
				a = entry.Agent
			} else if err := json.Unmarshal(item, &a); err != nil {
				return nil, err
			}
			if !agentSessionIDPattern.MatchString(a.ID) || a.Name == "" {
				return nil, errors.New("invalid Scion registry entry")
			}
			agents = append(agents, a)
		}
		if page.Next == "" {
			return agents, nil
		}
		if page.Next == args["page_token"] || len(agents) > 10000 || len(page.Agents) == 0 {
			return nil, errors.New("invalid Scion registry pagination")
		}
		args["page_token"] = page.Next
	}
}

func (h *Handler) scionRegistryState(ctx context.Context) (string, apps.ScionRegistryState, error) {
	resource, account, err := h.activeScionAccount(ctx)
	if err != nil {
		return "", apps.ScionRegistryState{}, err
	}
	state, err := h.apps.ScionRegistry(resource, account.Subject)
	return resource, state, err
}

func (h *Handler) handleScionAgents(w http.ResponseWriter, r *http.Request) {
	setNoStoreHeaders(w)
	if !scionRegistryUser(w, r) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	_, state, err := h.scionRegistryState(ctx)
	if err != nil {
		scionRegistryError(w, err)
		return
	}
	repo := r.URL.Query().Get("repository")
	c, err := h.connectScion(ctx, apitypes.Room{ScionRepository: repo})
	if err != nil {
		scionRegistryError(w, err)
		return
	}
	defer c.Close()
	agents, err := registryAgents(ctx, c, repo)
	if err != nil {
		scionRegistryError(w, err)
		return
	}
	for i := range agents {
		a := &agents[i]
		a.Favorite = state.Favorites[a.ID]
		a.LocalID, a.Avatar = "", ""
		for id, p := range state.Publications {
			if p.AgentID == a.ID {
				a.LocalID = id
				a.Avatar = h.scionLocalAvatar(id)
				break
			}
		}
	}
	writeJSON(w, 200, map[string]any{"agents": agents, "owner": state.Owner})
}

func (h *Handler) scionLocalAvatar(id string) string {
	if h.im != nil {
		for _, userID := range h.agentChatUserIDs(id) {
			if user, ok := h.im.User(userID); ok && user.Avatar != "" {
				return user.Avatar
			}
		}
	}
	if h.svc != nil {
		if local, ok := h.svc.Agent(id); ok {
			return local.Avatar
		}
	}
	return ""
}

func (h *Handler) handleScionNamespaces(w http.ResponseWriter, r *http.Request) {
	setNoStoreHeaders(w)
	if !scionRegistryUser(w, r) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	c, err := h.connectScion(ctx, apitypes.Room{})
	if err != nil {
		scionRegistryError(w, err)
		return
	}
	defer c.Close()
	var result struct {
		Orgs []struct {
			Name string `json:"name"`
			Role string `json:"hierarchy_role"`
		} `json:"orgs"`
	}
	if err := c.Call(ctx, "org_list", map[string]any{"mine": true}, &result); err != nil {
		scionRegistryError(w, err)
		return
	}
	namespaces := []string{}
	for _, org := range result.Orgs {
		if org.Role == "reporter" || org.Role == "" || strings.HasPrefix(org.Name, "user/") {
			continue
		}
		if (publicationRequest{Namespace: org.Name, Scope: "namespace_all"}).validate("") == nil {
			namespaces = append(namespaces, org.Name)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"namespaces": namespaces})
}

func scionRegistryUser(w http.ResponseWriter, r *http.Request) bool {
	if appRequestAgentID(r) != "" || r.Header.Get("X-CSGClaw-Caller-Agent") != "" {
		http.Error(w, "user access required", http.StatusForbidden)
		return false
	}
	return true
}

func scionRegistryError(w http.ResponseWriter, err error) {
	if errors.Is(err, errScionAccountRequired) {
		writeCodedAPIError(w, 401, "scion_account_required", err.Error())
		return
	}
	code := "scion_registry_failed"
	switch {
	case errors.Is(err, errScionWorkerCredential):
		code = "scion_worker_credential_failed"
	case errors.Is(err, errScionWorkerInstall):
		code = "scion_worker_install_failed"
	case errors.Is(err, errScionWorkerStart):
		code = "scion_worker_start_failed"
	}
	writeCodedAPIError(w, 409, code, err.Error())
}

func (h *Handler) handleScionFavorite(w http.ResponseWriter, r *http.Request) {
	if !scionRegistryUser(w, r) {
		return
	}
	var input struct {
		Favorite *bool `json:"favorite"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&input) != nil || input.Favorite == nil {
		http.Error(w, "favorite required", 400)
		return
	}
	h.scionRegistry.mu.Lock()
	defer h.scionRegistry.mu.Unlock()
	ctx := r.Context()
	id := pathValue(r, "agent_id")
	resource, state, err := h.scionRegistryState(ctx)
	if err != nil {
		scionRegistryError(w, err)
		return
	}
	if *input.Favorite {
		c, err := h.connectScion(ctx, apitypes.Room{})
		if err != nil {
			scionRegistryError(w, err)
			return
		}
		defer c.Close()
		var reply struct{ Agent registryAgent }
		if err = c.Call(ctx, "agent_registry_show", map[string]any{"agent": id}, &reply); err != nil {
			scionRegistryError(w, err)
			return
		}
		if reply.Agent.ID != id {
			http.Error(w, "invalid Scion Agent", 400)
			return
		}
		state.Favorites[id] = true
	} else {
		delete(state.Favorites, id)
	}
	if err := h.apps.SaveScionRegistry(resource, state); err != nil {
		scionRegistryError(w, err)
		return
	}
	w.WriteHeader(204)
}

type publicationRequest struct {
	Namespace string   `json:"namespace"`
	Scope     string   `json:"repo_scope_mode"`
	Repos     []string `json:"repos"`
	Enabled   *bool    `json:"enabled"`
}

var registryNamespace = regexp.MustCompile(`^[a-zA-Z0-9_-]+(?:/[a-zA-Z0-9_-]+)*$`)

func (in publicationRequest) validate(owner string) error {
	if !registryNamespace.MatchString(in.Namespace) || len(in.Namespace) > 200 || in.Namespace == "instance" || in.Namespace == "user" || strings.HasPrefix(in.Namespace, "user/") && in.Namespace != "user/"+owner {
		return errors.New("choose your personal or authorized organization namespace")
	}
	switch in.Scope {
	case "selected_repos":
		if len(in.Repos) == 0 || len(in.Repos) > 32 {
			return errors.New("choose 1 to 32 repositories")
		}
		for i, repo := range in.Repos {
			if !scionRepoPath.MatchString(repo) || slices.Contains(in.Repos[:i], repo) {
				return errors.New("invalid or duplicate repository")
			}
		}
	case "namespace_all", "no_repo":
		if len(in.Repos) > 0 {
			return errors.New("unexpected repository selection")
		}
	default:
		return errors.New("invalid repository scope")
	}
	return nil
}

func (h *Handler) handleScionPublication(w http.ResponseWriter, r *http.Request) {
	setNoStoreHeaders(w)
	if !scionRegistryUser(w, r) {
		return
	}
	id, ok := h.requireConnectorAgent(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	reg := &h.scionRegistry
	reg.mu.Lock()
	defer reg.mu.Unlock()
	resource, state, err := h.scionRegistryState(ctx)
	if err != nil {
		scionRegistryError(w, err)
		return
	}
	p := state.Publications[id]
	if r.Method == http.MethodGet && p.AgentID == "" {
		writeJSON(w, http.StatusOK, map[string]any{"owner": state.Owner, "registered": false, "enabled": false, "running": false})
		return
	}
	c, err := h.connectScion(ctx, apitypes.Room{})
	if err != nil {
		scionRegistryError(w, err)
		return
	}
	defer c.Close()
	if r.Method != http.MethodGet {
		var in publicationRequest
		if r.Method != http.MethodDelete && json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&in) != nil {
			http.Error(w, "invalid publication", 400)
			return
		}
		switch r.Method {
		case http.MethodPut:
			err = h.publishScionAgent(ctx, c, resource, state, id, in)
		case http.MethodPatch:
			if p.AgentID == "" || in.Enabled == nil {
				http.Error(w, "registered Agent and enabled required", 400)
				return
			}
			err = h.setScionWorker(ctx, c, resource, state, id, *in.Enabled)
		case http.MethodDelete:
			if p.AgentID != "" {
				err = h.setScionWorker(ctx, c, resource, state, id, false)
				if err == nil {
					err = c.Call(ctx, "agent_registry_unregister", map[string]any{"agent": p.AgentID}, nil)
				}
				if err == nil {
					delete(state.Publications, id)
					err = h.apps.SaveScionRegistry(resource, state)
				}
			}
		}
		if err != nil {
			scionRegistryError(w, err)
			return
		}
		p = state.Publications[id]
	}
	response := map[string]any{"owner": state.Owner, "registered": p.AgentID != "", "enabled": p.Enabled, "running": reg.workers[id] != nil}
	if p.AgentID != "" {
		var reply struct{ Agent registryAgent }
		if err = c.Call(ctx, "agent_registry_show", map[string]any{"agent": p.AgentID}, &reply); err != nil {
			scionRegistryError(w, err)
			return
		}
		response["agent"] = reply.Agent
		response["repo_scope_mode"] = p.Scope
		response["repos"] = p.Repos
	}
	writeJSON(w, 200, response)
}

func (h *Handler) publishScionAgent(ctx context.Context, c scionClient, resource string, state apps.ScionRegistryState, id string, in publicationRequest) error {
	p := state.Publications[id]
	if p.AgentID == "" && in.Scope == "" && len(in.Repos) == 0 {
		in.Scope = "namespace_all"
	}
	if err := in.validate(state.Owner); err != nil {
		return err
	}
	local, err := h.resolveSessionAgent(id)
	if err != nil || local.Spec.Runtime.Adapter != "codex" || local.Spec.Runtime.Sandboxed || h.connectorReadOnlyAgent(id) {
		return errors.New("Scion requires a local Codex agent")
	}
	agent, ok := h.svc.Agent(id)
	if !ok {
		return errors.New("local Agent unavailable")
	}
	digest := sha256.Sum256([]byte(id))
	name := fmt.Sprintf("%s/csgclaw-%x", in.Namespace, digest[:12])
	args := map[string]any{"display_name": agent.Name, "description": agent.Description, "repo_scope_mode": in.Scope, "repos": in.Repos, "protocol": "stdio", "access_mode": "tunnel", "max_concurrency": 1, "tags": []string{"csgclaw"}}
	if len(in.Repos) == 0 {
		delete(args, "repos")
	}
	tool := "agent_registry_register"
	if p.AgentID != "" {
		if p.Name != name {
			return errors.New("disconnect before changing the namespace")
		}
		tool = "agent_registry_update"
		args["agent"] = p.AgentID
		if err = h.setScionWorker(ctx, c, resource, state, id, false); err != nil {
			return err
		}
	} else {
		args["name"] = name
	}
	var reply struct{ Agent registryAgent }
	if err = c.Call(ctx, tool, args, &reply); err != nil {
		return err
	}
	if reply.Agent.ID == "" || reply.Agent.Name != name || p.AgentID != "" && p.AgentID != reply.Agent.ID {
		return errors.New("Scion did not confirm the registered identity")
	}
	state.Publications[id] = apps.ScionPublication{AgentID: reply.Agent.ID, Name: name, Scope: in.Scope, Repos: in.Repos}
	if err = h.apps.SaveScionRegistry(resource, state); err != nil {
		return err
	}
	return h.setScionWorker(ctx, c, resource, state, id, true)
}

func (h *Handler) guardScionAgentDeletion(ctx context.Context, id string) error {
	if h.apps == nil {
		return nil
	}
	h.scionRegistry.mu.Lock()
	defer h.scionRegistry.mu.Unlock()
	_, state, err := h.scionRegistryState(ctx)
	if errors.Is(err, errScionAccountRequired) {
		return nil
	}
	if err != nil {
		return err
	}
	if state.Publications[id].AgentID != "" {
		return errors.New("unregister this agent from CSGScion before deleting it")
	}
	return nil
}

func (h *Handler) stopScionPublications(ctx context.Context, resource string, account apps.ScionAccountCredential) error {
	h.scionRegistry.mu.Lock()
	defer h.scionRegistry.mu.Unlock()
	state, err := h.apps.ScionRegistry(resource, account.Subject)
	if err != nil || len(state.Publications) == 0 {
		return err
	}
	c, err := openScionSession(ctx, "", account.Token)
	if err != nil {
		return err
	}
	defer c.Close()
	for id := range state.Publications {
		if err = h.setScionWorker(ctx, c, resource, state, id, false); err != nil {
			return err
		}
	}
	return nil
}
