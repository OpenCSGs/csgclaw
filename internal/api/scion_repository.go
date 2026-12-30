package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path"
	"slices"
	"strings"
	"time"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/apps"
	"csgclaw/internal/scion/publication"
	"csgclaw/internal/taskcore"
	"golang.org/x/sync/errgroup"
)

type scionRefs = publication.Refs

func scionBranches(ctx context.Context, c scionClient) (scionRefs, error) {
	return publication.Read(ctx, c)
}

// New rooms pin the base at approval. Never attach a retry to an unrelated
// existing branch or implicitly publish to the repository default.
func ensureScionBranch(ctx context.Context, c scionClient, t taskcore.Task) error {
	refs, err := scionBranches(ctx, c)
	if err != nil {
		return err
	}
	if !scionRevision.MatchString(t.ScionBase) || t.ScionBranch == refs.Default || !strings.HasPrefix(t.ScionBranch, "task/csgclaw-") {
		return errors.New("invalid Scion work branch")
	}
	if tip := refs.Tip(t.ScionBranch); tip != "" {
		if tip != t.ScionBase && tip != t.ScionCommit {
			return fmt.Errorf("Scion branch %s has moved. Check the latest checkpoint", t.ScionBranch)
		}
		return nil
	}
	var created struct{ Name, Changeset string }
	base := t.ScionBase
	if t.ScionCommit != "" {
		base = t.ScionCommit
	}
	if err = c.Call(ctx, "branch_create", map[string]any{"name": t.ScionBranch, "revision": base}, &created); err != nil {
		return err
	}
	if created.Name != t.ScionBranch || created.Changeset != base {
		return errors.New("Scion did not confirm the task branch")
	}
	return nil
}

func (h *Handler) handleScionRepositories(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("X-CSGClaw-Caller-Agent") != "" {
		http.Error(w, "user access required", 403)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	c, owner, err := h.connectScionAccount(ctx, apitypes.Room{})
	if errors.Is(err, errScionAccountRequired) {
		writeCodedAPIError(w, http.StatusUnauthorized, "scion_account_required", err.Error())
		return
	}
	if err != nil {
		roomTaskError(w, err)
		return
	}
	defer c.Close()
	var result struct {
		Repos []struct {
			Name, MCP    string
			Archived     bool
			Deleted      *int64 `json:"deleted_at_ms"`
			LastActivity int64  `json:"last_activity_ms"`
		}
		Truncated bool
	}
	args := map[string]any{"limit": 1000, "sort": "activity", "descending": true}
	if prefix := strings.TrimSpace(r.URL.Query().Get("prefix")); prefix != "" {
		args["prefix"] = prefix
	}
	if err = c.Call(ctx, "repo_list", args, &result); err != nil {
		roomTaskError(w, err)
		return
	}
	repos := []string{}
	activity := map[string]int64{}
	for _, item := range result.Repos {
		if item.Archived || item.Deleted != nil {
			continue
		}
		name := strings.TrimPrefix(item.Name, "user/")
		if item.MCP != "" {
			prefix := scionOrigin + "/mcp/"
			if !strings.HasPrefix(item.MCP, prefix) {
				continue
			}
			name = strings.TrimPrefix(item.MCP, prefix)
		}
		if !scionRepoPath.MatchString(name) {
			continue
		}
		if _, seen := activity[name]; !seen {
			repos = append(repos, name)
		}
		activity[name] = max(activity[name], item.LastActivity)
	}
	if id := r.URL.Query().Get("agent_id"); id != "" {
		repos, err = scionChatRepositories(ctx, c, id, repos)
		if err != nil {
			scionRegistryError(w, err)
			return
		}
		// Only return activity for repositories the agent may actually use.
		for name := range activity {
			if !slices.Contains(repos, name) {
				delete(activity, name)
			}
		}
	}
	writeJSON(w, 200, map[string]any{
		"repos": repos, "truncated": result.Truncated, "owner": owner, "last_activity_ms": activity,
	})
}

// Narrow the caller's repository list by the agent's published scope before
// checking live eligibility. Grants and cross-namespace shares can change.
func scionChatRepositories(ctx context.Context, c scionClient, id string, repos []string) ([]string, error) {
	agents, err := registryAgents(ctx, c, "")
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(agents, func(a registryAgent) bool { return a.ID == id })
	if i < 0 {
		return nil, errors.New("Scion agent unavailable")
	}
	a := agents[i]
	p := apps.ScionPublication{Name: a.Name, Scope: a.Scope.Mode}
	for _, item := range a.Scope.Repos {
		p.Repos = append(p.Repos, item.Repo)
	}
	allowed := make([]bool, len(repos))
	group, ctx := errgroup.WithContext(ctx)
	group.SetLimit(4)
	for i, repo := range repos {
		if !scionWorkerAllowed(p, repo) {
			continue
		}
		group.Go(func() error {
			eligible, err := listRegistryAgents(ctx, c, "agent_registry_eligible", map[string]any{"repo": repo})
			allowed[i] = slices.ContainsFunc(eligible, func(a registryAgent) bool { return a.ID == id })
			return err
		})
	}
	if err := group.Wait(); err != nil {
		return nil, err
	}
	choices := []string{}
	for i, repo := range repos {
		if allowed[i] {
			choices = append(choices, repo)
		}
	}
	return choices, nil
}

type scionEntry struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
	Size int64  `json:"size"`
}
type scionText struct {
	Revision  string  `json:"revision,omitempty"`
	Content   *string `json:"content"`
	Binary    bool    `json:"binary"`
	Truncated bool    `json:"truncated"`
	Path      string  `json:"path"`
}

type scionDirectory struct {
	Entries []scionEntry `json:"entries"`
}

func validScionLocation(revision, file string) bool {
	if !scionRevision.MatchString(revision) || strings.HasPrefix(file, "/") || strings.ContainsAny(file, "\\\x00\r\n") {
		return false
	}
	return file == "" || (path.Clean(file) == file && file != "." && file != ".." && !strings.HasPrefix(file, "../"))
}

func browseScion(ctx context.Context, c scionClient, op, revision, file string) (any, error) {
	if !validScionLocation(revision, file) {
		return nil, errors.New("invalid Scion path or revision")
	}
	args := map[string]any{"revision": revision, "path": file}
	switch op {
	case "list":
		var dir scionDirectory
		if err := c.Call(ctx, "list_dir", args, &dir); err != nil {
			return nil, err
		}
		return dir, nil
	case "read":
		if file == "" {
			return nil, errors.New("file path required")
		}
		var text scionText
		if err := c.Call(ctx, "read_file", args, &text); err != nil {
			return nil, err
		}
		if text.Revision != "" && text.Revision != revision {
			return nil, errors.New("unexpected Scion file revision")
		}
		text.Revision = "" // Returned once in the outer response.
		if text.Path != file {
			return nil, errors.New("unexpected Scion file path")
		}
		if text.Binary {
			text.Content = nil
		}
		return text, nil
	default:
		return nil, errors.New("use list or read")
	}
}

func (h *Handler) handleScionFiles(w http.ResponseWriter, r *http.Request) {
	room, ok := h.scionRoomForUser(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	c, err := h.connectScion(ctx, room)
	if err != nil {
		roomTaskError(w, err)
		return
	}
	defer c.Close()
	q := r.URL.Query()
	var result any
	if q.Get("operation") == "binary" {
		h.serveScionBinary(w, r, room, c)
		return
	}
	if q.Get("operation") == "refs" {
		result, err = scionBranches(ctx, c)
	} else {
		result, err = browseScion(ctx, c, q.Get("operation"), q.Get("revision"), q.Get("path"))
	}
	if err != nil {
		roomTaskError(w, err)
		return
	}
	writeJSON(w, 200, result)
}

// Invoked through the platform's membership-checked room tool only. Workers
// can read the approved baseline while they hold the current assignment.
func (h *Handler) handleScionWorkerBrowse(w http.ResponseWriter, r *http.Request) {
	if !h.requireRoomTasks(w, r) {
		return
	}
	actor, ok := h.roomTaskRuntimeCaller(w, r)
	if !ok {
		return
	}
	var input struct {
		scionReadRange
		Attempt         int
		Operation, Path string
	}
	if json.NewDecoder(r.Body).Decode(&input) != nil {
		http.Error(w, "invalid request", 400)
		return
	}
	room, _ := h.im.Room(pathValue(r, "id"))
	t, ok := h.roomTaskSvc.Get(room.ID, pathValue(r, "task_id"))
	if !ok || room.ScionRepository == "" || t.Status != taskcore.StatusInProgress || t.RecoveryRequired || !t.ScionApproved || t.Attempt != input.Attempt || t.AssignedTo != actor.bridgeID || t.ScionBase == "" {
		http.Error(w, "active Scion assignment required", 403)
		return
	}
	if _, ok = h.scionRooms.leases.Load(scionKey(room.ID, t.ID, t.Attempt)); !ok {
		http.Error(w, "Scion lease required", 403)
		return
	}
	c, err := h.connectScionAsAgent(r.Context(), room, actor.bridgeID)
	if err != nil {
		roomTaskError(w, err)
		return
	}
	defer c.Close()
	data, err := browseScionForAgent(r.Context(), c, input.Operation, t.ScionBase, input.Path, input.scionReadRange)
	if err != nil {
		roomTaskError(w, err)
		return
	}
	writeJSON(w, 200, data)
}

func (h *Handler) handleScionOpenReview(w http.ResponseWriter, r *http.Request) {
	room, ok := h.scionPlanRoom(w, r)
	if !ok {
		return
	}
	var req struct{ Commit, Target string }
	if json.NewDecoder(r.Body).Decode(&req) != nil || req.Target == "" {
		http.Error(w, "review target required", 400)
		return
	}
	defer h.scionRooms.lock(room.ID)()
	t, ok := h.roomTaskSvc.Get(room.ID, pathValue(r, "task_id"))
	if !ok || !t.ScionApproved || t.Status != taskcore.StatusCompleted || !scionRevision.MatchString(req.Commit) || req.Commit != t.ScionCommit || req.Target == t.ScionBranch || t.ScionBranch == "" {
		http.Error(w, "review requires an accepted checkpoint and distinct target", 409)
		return
	}
	if t.ScionReview > 0 {
		if t.ScionReviewTarget != req.Target {
			http.Error(w, "a review already exists", 409)
			return
		}
		writeJSON(w, 200, h.apiRoomTask(t))
		return
	}
	ctx := r.Context()
	c, err := h.connectScion(ctx, room)
	if err != nil {
		roomTaskError(w, err)
		return
	}
	defer c.Close()
	refs, err := scionBranches(ctx, c)
	if err != nil {
		roomTaskError(w, err)
		return
	}
	if refs.Tip(req.Target) == "" || refs.Tip(t.ScionBranch) != req.Commit {
		http.Error(w, "check source and target branches before opening a review", 409)
		return
	}
	var review struct {
		Number       int
		Head, Target string
	}
	args := map[string]any{"title": t.Title, "description": fmt.Sprintf("Refs #%d\n\n%s", t.ScionIssue, t.ScionPath), "target": req.Target, "head": req.Commit, "source_branch": t.ScionBranch, "request_id": scionKey(room.ID, "review/"+t.ID, t.Attempt)}
	if err = c.Call(ctx, "review_create", args, &review); err != nil {
		roomTaskError(w, err)
		return
	}
	if review.Head != req.Commit || review.Target != req.Target {
		http.Error(w, "unexpected Scion review revision", 409)
		return
	}
	if err = h.roomTaskSvc.RecordScionReview(room.ID, t.ID, req.Commit, req.Target, review.Number); err != nil {
		roomTaskError(w, err)
		return
	}
	t, _ = h.roomTaskSvc.Get(room.ID, t.ID)
	writeJSON(w, 200, h.apiRoomTask(t))
}
