package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/scionworker"
	"csgclaw/internal/taskconfig"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type scionRemoteRequest struct {
	Operation string `json:"operation"`
	Number    int    `json:"number"`
	Epic      int    `json:"epic"`
	MemberID  string `json:"member_id"`
	Path      string `json:"path"`
	SourceID  string `json:"source_message_id"`
}

func (h *Handler) registerScionRemoteTool(agentID string) {
	fields := taskToolFields("room_id", "member_id", "path", "source_message_id")
	fields["operation"] = map[string]any{"type": "string", "enum": []string{"inspect", "dispatch", "status", "cancel"}}
	for _, key := range []string{"number", "epic"} {
		fields[key] = map[string]any{"type": "integer", "minimum": 1}
	}
	h.addAppPlatformTool(agentID, "room_scion_remote", "Local coordinator only. Inspect the existing epic graph, ready issues and eligible remote members. Dispatch an agreed ready issue using number, member_id and epic (if applicable). The worker selects the files needed for the issue. Optionally pass path to request a single file. Check status or cancel by issue number. Request review or testing on this issue before closing it.", fields, []string{"room_id", "operation"}, false, func(ctx context.Context, _ *mcp.CallToolRequest, args map[string]any) (any, error) {
		id := platformText(args, "room_id")
		if err := h.requirePlatformRoom(agentID, id); err != nil {
			return nil, err
		}
		if h.connectorReadOnlyAgent(agentID) {
			return nil, errors.New("read-only agent")
		}
		var in scionRemoteRequest
		raw, err := json.Marshal(args)
		if err != nil || json.Unmarshal(raw, &in) != nil {
			return nil, errors.New("invalid remote operation")
		}
		return h.scionRemoteOperation(ctx, id, h.agentPlatformParticipant(agentID), in)
	})
}

func (h *Handler) handleScionRemoteTasks(w http.ResponseWriter, r *http.Request) {
	room, ok := h.scionRemoteRoom(w, r)
	if !ok {
		return
	}
	if !usesRepositoryScionIssues(room) {
		http.Error(w, "repository required for issue dispatch", http.StatusBadRequest)
		return
	}
	var in scionRemoteRequest
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&in) != nil {
		http.Error(w, "invalid task", 400)
		return
	}
	result, err := h.scionRemoteOperation(r.Context(), room.ID, room.CoordinatorID, in)
	if err != nil {
		scionRegistryError(w, err)
		return
	}
	writeJSON(w, 200, result)
}

func (h *Handler) scionRemoteOperation(ctx context.Context, id, actor string, in scionRemoteRequest) (any, error) {
	defer h.scionRooms.lock(id)()
	room, err := h.scionConversationRoom(id, actor, false)
	if err != nil {
		return nil, err
	}
	if !usesRepositoryScionIssues(room) || !h.participantBridgeTargetForRoomMember(actor).matches(room.CoordinatorID) {
		return nil, errors.New("only the local Scion coordinator can dispatch remote work")
	}
	if in.Operation == "status" {
		return room.ScionRemoteTasks, nil
	}
	if in.Operation == "cancel" {
		return h.cancelScionRemoteTask(ctx, room, in.Number)
	}
	if in.Operation != "inspect" && in.Operation != "dispatch" {
		return nil, errors.New("invalid remote operation")
	}
	if h.relayContext == nil || h.relayContext.Err() != nil {
		return nil, errors.New("remote task service unavailable")
	}
	if existing := room.ScionRemoteTasks[in.Number]; in.Operation == "dispatch" && existing.Active() {
		if existing.MemberID != in.MemberID || in.Path != "" && in.Path != existing.Path {
			return nil, errors.New("cancel the existing task before changing its assignment")
		}
		if existing.ID == "" {
			return nil, errors.New("dispatch unconfirmed; inspect Scion tasks before retrying")
		}
		return existing, nil
	}
	c, err := h.connectScion(ctx, room)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	eligible, err := registryAgents(ctx, c, room.ScionRepository)
	if err != nil {
		return nil, err
	}
	if in.Operation == "inspect" {
		var graph, ready json.RawMessage
		args := map[string]any{}
		if in.Epic > 0 {
			args["epic"] = in.Epic
		}
		if err = c.Call(ctx, "issue_graph", args, &graph); err != nil {
			return nil, err
		}
		if err = c.Call(ctx, "issue_ready", args, &ready); err != nil {
			return nil, err
		}
		members := []registryAgent{}
		for _, a := range eligible {
			if remoteMember(room, "scion_remote:"+a.ID).ID != "" {
				members = append(members, a)
			}
		}
		return map[string]any{"members": members, "graph": graph, "ready": ready, "tasks": room.ScionRemoteTasks}, nil
	}
	member := remoteMember(room, in.MemberID)
	if member.ID == "" || !slices.ContainsFunc(eligible, func(a registryAgent) bool { return a.ID == member.AgentID && a.available() }) {
		return nil, errors.New("remote member is not eligible or has no available capacity")
	}
	if in.Number <= 0 {
		return nil, errors.New("issue number required")
	}
	issue, err := scionGet(ctx, c, in.Number)
	if err != nil {
		return nil, err
	}
	if issue.Kind == "epic" || issue.State != "open" || issue.Lane != "ready" || issue.Claim != nil || issue.Submission != nil || repositoryScionCheckpoint(issue).Commit != "" {
		return nil, errors.New("only ready, unclaimed execution issues can be dispatched")
	}
	if in.Epic < 0 {
		return nil, errors.New("invalid Epic number")
	}
	if in.Epic == 0 {
		in.Epic = issue.Parent
	}
	if in.Epic > 0 {
		epic, err := scionGet(ctx, c, in.Epic)
		if err != nil || epic.Kind != "epic" || epic.State != "open" {
			return nil, errors.New("select an open Epic in this repository")
		}
	}
	if err = checkScionRemoteReady(ctx, c, in.Epic, in.Number); err != nil {
		return nil, err
	}
	var paths []string
	if in.Path != "" {
		if file, err := repositoryScionDeliveryPath(scionIssue{}, in.Path); err != nil || file != in.Path {
			return nil, errors.New("invalid remote delivery path")
		}
		paths = []string{in.Path}
	}
	_, owner, err := h.activeScionAccount(ctx)
	if err != nil {
		return nil, err
	}
	executor, err := h.connectScionExecutor(ctx, room, member.ID)
	if err != nil {
		return nil, err
	}
	defer executor.Close()
	if session, ok := executor.(scionAgentSession); ok && session.readOnly {
		return nil, errors.New("repository write access required for delivery")
	}
	key := scionKey(room.ID, "issue", issue.Number)
	claimed, err := h.claimRepositoryScionIssue(ctx, executor, room, member.ID, issue, key, scionWorkInput{SourceID: in.SourceID})
	if err != nil {
		return nil, err
	}
	release := true
	defer func() {
		if release {
			h.releaseScionRemoteClaim(ctx, executor, key, member.ID)
		}
	}()
	if err = h.im.LinkScionIssue(room.ID, issue.Number, in.SourceID, 0); err != nil {
		return nil, err
	}
	prompt, err := scionRemotePrompt(room.ScionRepository, claimed, paths)
	if err != nil {
		return nil, err
	}
	task := apitypes.ScionRemoteTask{StartedAt: time.Now().UTC(), Target: claimed.TargetBranch, MemberID: member.ID, Owner: owner.Subject, Path: in.Path, Paths: paths, Revision: claimed.TargetRevision, State: "dispatching", Attempt: room.ScionRemoteTasks[issue.Number].Attempt + 1}
	if len(paths) == 1 {
		task.Path = paths[0]
	}
	if _, err = h.im.RecordScionRemoteTask(room.ID, issue.Number, task); err != nil {
		return nil, err
	}
	release = false
	var response scionDispatchResult
	args := map[string]any{"agent": member.AgentID, "async_mode": true, "idempotency_key": scionKey(key, "remote", task.Attempt), "max_action": "read", "prompt": prompt, "timeout_ms": 1800000}
	if err = c.Call(ctx, "agent_registry_invoke", args, &response); err != nil {
		// A lost response can follow a successful invocation. A retry uses the
		// same idempotency key, and never obtains a second claim.
		if ctx.Err() != nil {
			return nil, err
		}
		if err = c.Call(ctx, "agent_registry_invoke", args, &response); err != nil {
			return nil, err
		}
	}
	task.ID = response.taskID()
	if !agentSessionIDPattern.MatchString(task.ID) {
		return nil, errors.New("Scion did not confirm the task ID")
	}
	task.State = "working"
	if _, err = h.im.RecordScionRemoteTask(room.ID, issue.Number, task); err != nil {
		_ = h.cancelScionDispatch(ctx, task.ID)
		return nil, err
	}
	h.scionIssueEvent(room, room.CoordinatorID, issue.Number, "remote_working", task.ID, issue.Title, member.Name)
	h.watchScionRemoteTask(room.ID, issue.Number, task)
	return task, nil
}

func checkScionRemoteReady(ctx context.Context, c scionClient, epic, number int) error {
	args := map[string]any{"limit": 200}
	if epic > 0 {
		args["epic"] = epic
	}
	for {
		var page struct {
			Issues []scionIssue `json:"issues"`
			Next   string       `json:"next_page_token"`
		}
		if err := c.Call(ctx, "issue_ready", args, &page); err != nil {
			return err
		}
		for _, issue := range page.Issues {
			if issue.Number == number && issue.Claim == nil {
				return nil
			}
		}
		if page.Next == "" || page.Next == args["page_token"] {
			return errors.New("issue is not ready in this epic")
		}
		args["page_token"] = page.Next
	}
}

func scionRemotePrompt(repo string, issue scionIssue, paths []string) (string, error) {
	assignment := scionworker.Assignment{
		Kind: scionworker.IssueAssignment, Repository: repo, Issue: issue.Number,
		Title: issue.Title, Body: issue.Body, Acceptance: issue.Acceptance,
		Revision: issue.TargetRevision, Paths: paths,
	}
	if len(paths) == 0 {
		assignment.OutputInstructions = `Return only JSON: {"paths":["src/file.go","src/file_test.go"],"verification":"test results"}. List all new and modified text files needed for this issue as exact repository-relative paths. Exclude secrets, generated output and unrelated files.`
	}
	data, err := json.Marshal(assignment)
	if err != nil || len(data) > scionworker.MaxInput-8192 {
		return "", errors.New("remote task context too large")
	}
	return string(data), nil
}

func (h *Handler) releaseScionRemoteClaim(ctx context.Context, c scionClient, key, member string) {
	value, _ := h.scionRooms.leases.Load(key)
	if held, ok := value.(*conversationLease); ok && held.owner == member && !held.lease.finished {
		if c.Call(ctx, "issue_claim_release", held.lease.args(), nil) == nil {
			h.scionRooms.leases.Delete(key)
		}
	}
}

type scionDispatchResult struct {
	ID           string               `json:"task_id"`
	State        string               `json:"state"`
	ErrorCode    string               `json:"error_code"`
	ErrorMessage string               `json:"error_message"`
	Output       json.RawMessage      `json:"output"`
	OutputJSON   json.RawMessage      `json:"output_json"`
	Task         *scionDispatchResult `json:"task"`
}

func (result scionDispatchResult) resolved() scionDispatchResult {
	if result.Task != nil {
		nested := *result.Task
		if len(nested.Output) == 0 {
			nested.Output = result.Output
		}
		if len(nested.OutputJSON) == 0 {
			nested.OutputJSON = result.OutputJSON
		}
		if nested.ErrorCode == "" {
			nested.ErrorCode, nested.ErrorMessage = result.ErrorCode, result.ErrorMessage
		}
		result = nested
	}
	return result
}

func (r scionDispatchResult) taskID() string {
	if r.Task != nil {
		return r.Task.ID
	}
	return r.ID
}

func (h *Handler) cancelScionDispatch(ctx context.Context, id string) error {
	c, err := h.connectScion(ctx, apitypes.Room{})
	if err != nil {
		return err
	}
	defer c.Close()
	return c.Call(ctx, "agent_task_cancel", map[string]any{"task_id": id, "cascade": true}, nil)
}

func (h *Handler) cancelScionRemoteTask(ctx context.Context, room apitypes.Room, n int) (apitypes.ScionRemoteTask, error) {
	task := room.ScionRemoteTasks[n]
	if !task.Active() {
		return task, errors.New("no active remote task")
	}
	_, account, err := h.activeScionAccount(ctx)
	if err != nil || account.Subject != task.Owner {
		return task, errScionAccountRequired
	}
	if task.ID == "" {
		return task, errors.New("inspect the unconfirmed dispatch in Scion before releasing its claim")
	}
	if task.State != "delivering" {
		if err = h.cancelScionDispatch(ctx, task.ID); err != nil {
			return task, err
		}
	}
	task.State = "cancelled"
	return task, h.finishScionRemoteTask(ctx, room, n, task)
}

func (h *Handler) finishScionRemoteTask(ctx context.Context, room apitypes.Room, n int, task apitypes.ScionRemoteTask) error {
	if task.State != "review" {
		c, err := h.connectScionExecutor(ctx, room, task.MemberID)
		if err == nil {
			h.releaseScionRemoteClaim(ctx, c, scionKey(room.ID, "issue", n), task.MemberID)
			c.Close()
		}
	}
	notice, err := h.im.RecordScionRemoteTask(room.ID, n, task)
	if err != nil {
		return err
	}
	eventID := h.scionIssueEvent(room, room.CoordinatorID, n, "remote_"+task.State, fmt.Sprintf("%s/%d", task.ID, task.Attempt), "", remoteMember(room, task.MemberID).Name)
	if notice.ID != "" {
		// A dispatch from the task panel may have no originating chat message.
		// Use its visible review event as the topic for subsequent handoffs.
		if notice.RelatesTo == nil && eventID != "" {
			if err := h.im.LinkScionIssue(room.ID, n, eventID, task.Review); err != nil {
				slog.Warn("link remote review topic", "room", room.ID, "issue", n, "error", err)
			}
		}
		h.publishScionInboxNotice(room.ID, notice)
	}
	return nil
}

func (h *Handler) watchScionRemoteTask(id string, n int, task apitypes.ScionRemoteTask) {
	if task.ID == "" {
		return
	}
	reg := &h.scionRegistry
	if _, loaded := reg.dispatches.LoadOrStore(task.ID, true); loaded {
		return
	}
	reg.wg.Add(1)
	go func() {
		defer reg.wg.Done()
		defer reg.dispatches.Delete(task.ID)
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-h.relayContext.Done():
				return
			case <-ticker.C:
				ctx, cancel := context.WithTimeout(h.relayContext, 90*time.Second)
				done := h.pollScionRemoteTask(ctx, id, n, task)
				cancel()
				if done {
					return
				}
			}
		}
	}()
}

func (h *Handler) pollScionRemoteTask(ctx context.Context, id string, n int, task apitypes.ScionRemoteTask) bool {
	_, account, err := h.activeScionAccount(ctx)
	if err != nil || account.Subject != task.Owner {
		return false
	}
	c, err := h.connectScion(ctx, apitypes.Room{})
	if err != nil {
		return false
	}
	defer c.Close()
	var result scionDispatchResult
	if err = c.Call(ctx, "agent_task_get", map[string]any{"task_id": task.ID}, &result); err != nil {
		return false
	}
	result = result.resolved()
	if result.ID != task.ID {
		return false
	}
	defer h.scionRooms.lock(id)()
	room, ok := h.im.Room(id)
	current := room.ScionRemoteTasks[n]
	if !ok || !current.Active() || current.ID != task.ID || current.Attempt != task.Attempt {
		return true
	}
	if room.Archived || remoteMember(room, task.MemberID).ID == "" || !h.im.IsScionAgentMember(id, room.CoordinatorID) {
		if h.cancelScionDispatch(ctx, task.ID) != nil {
			return false
		}
		task.State = "cancelled"
	} else {
		switch result.State {
		case "cancelled", "canceled":
			task.State = "cancelled"
		case "failed", "timed_out", "timeout", "expired":
			task.State = "failed"
		case "completed", "succeeded", "success":
			task.State = "delivering"
			if _, err := h.im.RecordScionRemoteTask(id, n, task); err != nil {
				return false
			}
			if err = h.deliverScionRemoteResult(ctx, room, n, &task, result); err != nil {
				if errors.Is(err, errScionLeasePending) && time.Since(task.StartedAt) < time.Hour {
					return false
				}
				task.State = "needs_attention"
			}
		default:
			if time.Since(task.StartedAt) < time.Hour || h.cancelScionDispatch(ctx, task.ID) != nil {
				return false
			}
			task.State = "failed"
		}
	}
	return h.finishScionRemoteTask(ctx, room, n, task) == nil
}

var errScionLeasePending = errors.New("waiting for the previous Scion lease to expire")

func (h *Handler) deliverScionRemoteResult(ctx context.Context, room apitypes.Room, n int, task *apitypes.ScionRemoteTask, result scionDispatchResult) error {
	raw := result.Output
	if len(raw) == 0 || string(raw) == "null" {
		raw = result.OutputJSON
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		raw = []byte(text)
	}
	var output struct {
		scionworker.Delivery
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	if len(raw) > scionworker.MaxOutput || json.Unmarshal(raw, &output) != nil || output.Revision != task.Revision || strings.TrimSpace(output.Verification) == "" {
		return errors.New("missing or invalid remote delivery")
	}
	// Existing assignments may still return a single replacement file.
	if output.Path != "" && len(output.Files) == 0 && strings.TrimSpace(output.Content) != "" {
		output.Files = []scionworker.File{{Path: output.Path, Content: output.Content}}
	}
	if len(output.Files) == 0 || len(output.Files) > scionWorkspaceFileLimit {
		return errors.New("missing or invalid remote delivery")
	}
	c, err := h.connectScionExecutor(ctx, room, task.MemberID)
	if err != nil {
		return err
	}
	defer c.Close()
	issue, err := scionGet(ctx, c, n)
	if err != nil {
		return err
	}
	if issue.State != "open" {
		return errors.New("remote issue closed")
	}
	key := scionKey(room.ID, "issue", n)
	value, _ := h.scionRooms.leases.Load(key)
	if value == nil {
		// A restart drops the private lease handle. First reconcile any review
		// already submitted, then reclaim only the original, still-ready baseline.
		if issue.Submission != nil {
			checkpoint := linkedScionCheckpoint(issue, room.ScionIssueLinks[n])
			if checkpoint.Commit == "" {
				return errors.New("unconfirmed review")
			}
			review, err := h.repositoryScionReview(ctx, c, room, task.MemberID, issue, checkpoint, scionWorkInput{Operation: "review_status", ReviewNumber: issue.Submission.Review})
			if err != nil || review.Head != checkpoint.Commit || review.Target != task.Target || review.State != "open" && review.State != "landed" {
				return errors.New("unconfirmed review")
			}
			task.State = "review"
			task.Commit = review.Head
			task.Review = review.Number
			return nil
		}
		if issue.Claim != nil && issue.Claim.Agent == task.MemberID {
			return errScionLeasePending
		}
		if issue.Claim != nil || latestScionProgress(issue).Commit != "" || room.ScionIssueLinks[n].PendingReview.Head != "" {
			return errors.New("remote claim changed")
		}
		refs, err := scionBranches(ctx, c)
		if err != nil || refs.Tip(task.Target) != task.Revision {
			return errors.New("remote target advanced")
		}
		issue, err = h.claimRepositoryScionIssue(ctx, c, room, task.MemberID, issue, key, scionWorkInput{Target: task.Target})
		if err != nil {
			return err
		}
		value, _ = h.scionRooms.leases.Load(key)
	}
	if issue.Claim == nil || issue.Claim.Agent != task.MemberID {
		return errors.New("remote claim changed")
	}
	held, ok := value.(*conversationLease)
	if !ok || held.owner != task.MemberID || held.targetRevision != task.Revision {
		return errors.New("remote lease unavailable; inspect the existing task")
	}
	if err = c.Call(ctx, "issue_claim_heartbeat", held.lease.args(), nil); err != nil {
		return err
	}
	refs, err := scionBranches(ctx, c)
	if err != nil || refs.Tip(held.target) != held.targetRevision {
		return errors.New("remote target advanced")
	}
	dir, err := os.MkdirTemp("", "csgclaw-scion-delivery-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	paths, err := stageScionRemoteFiles(dir, issue, *task, output.Files)
	if err != nil {
		return err
	}
	// Only this delivery sees the staging area. The room's configured
	// workspace and other participants' files are independent of it.
	room.Configuration = &taskconfig.Config{WorkspaceDir: dir}
	issue, err = h.finishRepositoryDelivery(ctx, c, room, task.MemberID, issue, held, scionWorkInput{Number: n, WorkspaceFiles: paths, Revision: task.Revision, Progress: output.Verification, SourceID: held.sourceID})
	if err != nil {
		return err
	}
	if issue.WorkspaceReview <= 0 || issue.WorkspaceCommit == "" {
		return errors.New("Scion review unconfirmed")
	}
	task.State = "review"
	task.Review = issue.WorkspaceReview
	task.Commit = issue.WorkspaceCommit
	return nil
}

func stageScionRemoteFiles(dir string, issue scionIssue, task apitypes.ScionRemoteTask, files []scionworker.File) ([]string, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	scope := task.Paths
	if len(scope) == 0 && task.Path != "" {
		scope = []string{task.Path}
	}
	paths := make([]string, 0, len(files))
	for _, file := range files {
		name, err := repositoryScionDeliveryPath(issue, file.Path)
		if err != nil || name != file.Path || len(scope) > 0 && !slices.Contains(scope, name) || slices.Contains(paths, name) || strings.ContainsRune(file.Content, 0) {
			return nil, errors.New("invalid remote delivery file")
		}
		if err := root.MkdirAll(path.Dir(name), 0700); err != nil {
			return nil, err
		}
		if err := root.WriteFile(name, []byte(file.Content), 0600); err != nil {
			return nil, err
		}
		paths = append(paths, name)
	}
	return paths, nil
}
