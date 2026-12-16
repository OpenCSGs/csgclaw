package api

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sync"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/roomtask"
	"csgclaw/internal/taskcore"
)

type scionRooms struct {
	locks        [256]sync.Mutex
	leases       sync.Map
	connect      func(context.Context, apitypes.Room) (scionClient, error)
	dialIdentity func() (scionRoomRPC, error)
	agentConnect func(context.Context, string, string) (scionClient, error)
}

func (s *scionRooms) lock(key string) func() {
	mu := &s.locks[sha256.Sum256([]byte(key))[0]]
	mu.Lock()
	return mu.Unlock
}

func scionKey(room, id string, attempt int) string {
	return fmt.Sprintf("csgclaw-%x", sha256.Sum256([]byte(fmt.Sprintf("%s/%s/%d", room, id, attempt))))
}

func (h *Handler) handleScionApprove(w http.ResponseWriter, r *http.Request) {
	room, ok := h.scionPlanRoom(w, r)
	if !ok {
		return
	}
	var req struct {
		IDs []string `json:"task_ids"`
	}
	if json.NewDecoder(r.Body).Decode(&req) != nil || len(req.IDs) == 0 {
		http.Error(w, "review the plan first", 400)
		return
	}
	parent := pathValue(r, "task_id")
	defer h.scionRooms.lock(room.ID)()
	root, found := h.roomTaskSvc.Get(room.ID, parent)
	if !found || root.ParentID != "" || roomtask.Terminal(root.Status) || root.Status == taskcore.StatusStopping {
		roomTaskError(w, errors.New("inactive Scion plan"))
		return
	}
	children := map[string]taskcore.Task{}
	for _, t := range h.roomTaskSvc.List(room.ID) {
		if t.ParentID == parent {
			children[t.ID] = t
		}
	}
	if len(req.IDs) != len(children) {
		roomTaskError(w, errors.New("plan changed, refresh before approving"))
		return
	}
	seen := map[string]bool{}
	for _, id := range req.IDs {
		if seen[id] || children[id].ScionPath == "" {
			roomTaskError(w, errors.New("invalid plan selection"))
			return
		}
		seen[id] = true
	}
	ctx := r.Context()
	c, err := h.connectScionAsAgent(ctx, room, room.ManagerID)
	if err != nil {
		roomTaskError(w, err)
		return
	}
	defer c.Close()
	base := ""
	if room.ScionBranch != "" {
		err = c.Call(ctx, "log", map[string]any{"revision": room.ScionBranch, "max_count": 1}, nil)
	} else {
		var refs scionRefs
		refs, err = scionBranches(ctx, c)
		base = refs.tip(refs.Default)
		if err == nil && !scionRevision.MatchString(base) {
			err = errors.New("initialize the Scion repository default branch before starting work")
		}
	}
	if err != nil {
		roomTaskError(w, err)
		return
	}
	if err = h.publishScionPlan(ctx, c, room, parent, children, req.IDs, base); err != nil {
		roomTaskError(w, err)
		return
	}
	if err = h.advanceScion(ctx, c, room, parent); err != nil {
		roomTaskError(w, err)
		return
	}
	writeJSON(w, 200, h.roomTasksResponse(room.ID))
}

func (h *Handler) publishScionPlan(ctx context.Context, c scionClient, room apitypes.Room, parent string, tasks map[string]taskcore.Task, ids []string, base string) error {
	// Local planning has already checked cycles. Issue numbers are assigned by Scion.
	remaining := len(ids)
	done := map[string]bool{}
	for remaining > 0 {
		before := remaining
		for _, id := range ids {
			if done[id] {
				continue
			}
			t := tasks[id]
			blockers := []int{}
			for _, dep := range t.DependsOn {
				if done[dep] {
					blockers = append(blockers, tasks[dep].ScionIssue)
				}
			}
			if len(blockers) != len(t.DependsOn) {
				continue
			}
			if t.ScionIssue == 0 {
				var created scionIssue
				branch := room.ScionBranch
				if branch == "" {
					branch = "task/" + scionKey(room.ID, id, 0)[:20]
				}
				args := map[string]any{"title": t.Title, "kind": "task", "body": t.Body, "scope_paths": []string{t.ScionPath}, "blocked_by": blockers, "idempotency_key": scionKey(room.ID, id, 0), "acceptance": fmt.Sprintf("%s @ %s", t.ScionPath, branch)}
				if err := c.Call(ctx, "issue_create", args, &created); err != nil {
					return err
				}
				if err := h.roomTaskSvc.BindScionIssue(room.ID, id, created.Number, branch, base); err != nil {
					return err
				}
				t.ScionIssue = created.Number
				tasks[id] = t
			}
			done[id] = true
			remaining--
		}
		if remaining == before {
			return errors.New("invalid Scion dependencies")
		}
	}
	return h.roomTaskSvc.ApproveScionPlan(room.ID, parent, ids)
}

// A reviewed predecessor must have an independently readable file. Scion may
// impose additional blockers, so only a ready issue can wake the worker.
func (h *Handler) advanceScion(ctx context.Context, c scionClient, room apitypes.Room, parent string) error {
	children := []taskcore.Task{}
	for _, t := range h.roomTaskSvc.List(room.ID) {
		if t.ParentID == parent && t.ScionApproved {
			children = append(children, t)
		}
	}
	for _, t := range children {
		if t.Status != taskcore.StatusCompleted || t.ScionClosed {
			continue
		}
		if err := finishScionIssue(ctx, c, t); err != nil {
			return err
		}
		if err := h.roomTaskSvc.MarkScionClosed(room.ID, t.ID, t.ScionCommit); err != nil {
			return err
		}
	}
	var errs []error
	for _, t := range children {
		if t.Status != taskcore.StatusPending {
			continue
		}
		ready := true
		for _, id := range t.DependsOn {
			dep, ok := h.roomTaskSvc.Get(room.ID, id)
			if !ok || dep.Status != taskcore.StatusCompleted || dep.ScionCommit == "" {
				ready = false
				break
			}
		}
		if !ready {
			continue
		}
		if err := h.startScionTask(ctx, c, room, t, t.AssignedTo); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func finishScionIssue(ctx context.Context, c scionClient, t taskcore.Task) error {
	_, err := completeScionIssue(ctx, c, t, apitypes.Room{})
	return err
}

func completeScionIssue(ctx context.Context, c scionClient, t taskcore.Task, room apitypes.Room) (scionIssue, error) {
	issue, err := scionGet(ctx, c, t.ScionIssue)
	if err != nil {
		return scionIssue{}, err
	}
	if issue.State == "closed" && issue.Reason == "completed" {
		return scionIssue{}, nil
	}
	if issue.State != "open" || issue.Claim != nil || t.ScionCommit == "" {
		return scionIssue{}, fmt.Errorf("check Scion issue #%d before closing", t.ScionIssue)
	}
	// A review lookup can span a release, reopen or replacement delivery.
	if usesRepositoryScionIssues(room) && linkedScionCheckpoint(issue, room.ScionIssueLinks[t.ScionIssue]).Commit != t.ScionCommit {
		return scionIssue{}, fmt.Errorf("Scion delivery for issue #%d changed before closing", issue.Number)
	}
	var closed scionIssue
	if err = c.Call(ctx, "issue_update", map[string]any{"number": t.ScionIssue, "state": "closed", "close_reason": "completed"}, &closed); err != nil {
		return scionIssue{}, err
	}
	if closed.Number != t.ScionIssue || closed.State != "closed" || closed.Reason != "completed" {
		return scionIssue{}, errors.New("Scion closure not confirmed")
	}
	return closed, nil
}

func (h *Handler) startScionTask(ctx context.Context, c scionClient, room apitypes.Room, t taskcore.Task, assignee string) error {
	if !t.ScionApproved || t.ScionIssue == 0 {
		return errors.New("confirm the Scion plan in the task panel first")
	}
	for _, id := range t.DependsOn {
		dep, ok := h.roomTaskSvc.Get(room.ID, id)
		if !ok || dep.Status != taskcore.StatusCompleted || !dep.ScionClosed {
			return errors.New("waiting for predecessor acceptance")
		}
		data, err := scionRead(ctx, c, dep.ScionCommit, dep.ScionPath)
		if err != nil {
			return err
		}
		if data != dep.Result {
			return errors.New("Scion input differs from its verified checkpoint")
		}
	}
	issue, err := scionGet(ctx, c, t.ScionIssue)
	if err != nil {
		return err
	}
	if issue.State != "open" || issue.Lane != "ready" || issue.Claim != nil {
		return fmt.Errorf("Scion #%d is not ready for execution", t.ScionIssue)
	}
	if room.ScionBranch == "" {
		if err := ensureScionBranch(ctx, c, t); err != nil {
			return err
		}
	}
	return h.roomTaskSvc.Dispatch(room.ID, t.ID, assignee)
}

func (h *Handler) dispatchScionRetry(w http.ResponseWriter, r *http.Request, room apitypes.Room, id, assignee string) {
	defer h.scionRooms.lock(room.ID)()
	task, ok := h.roomTaskSvc.Get(room.ID, id)
	if !ok || !task.ScionApproved {
		roomTaskError(w, errors.New("wait for human confirmation in the Scion task panel"))
		return
	}
	if !slices.Contains([]string{taskcore.StatusBlocked, taskcore.StatusFailed, taskcore.StatusCancelled, taskcore.StatusPending}, task.Status) {
		writeJSON(w, 200, h.apiRoomTask(task))
		return
	}
	c, err := h.connectScionAsAgent(r.Context(), room, room.ManagerID)
	if err != nil {
		roomTaskError(w, err)
		return
	}
	defer c.Close()
	if err = h.startScionTask(r.Context(), c, room, task, assignee); err != nil {
		roomTaskError(w, err)
		return
	}
	task, _ = h.roomTaskSvc.Get(room.ID, id)
	writeJSON(w, 200, h.apiRoomTask(task))
}

func (h *Handler) reviewScionTask(w http.ResponseWriter, r *http.Request, room apitypes.Room, id string, req apitypes.ReviewRoomTaskRequest) {
	defer h.scionRooms.lock(room.ID)()
	t, ok := h.roomTaskSvc.Get(room.ID, id)
	if !ok || !t.ScionApproved || t.Attempt != req.Attempt || (req.Accept && (t.ScionCommit == "" || (t.Status != taskcore.StatusReview && t.Status != taskcore.StatusCompleted))) {
		roomTaskError(w, errors.New("Scion review requires a current checkpoint"))
		return
	}
	var c scionClient
	if req.Accept {
		var err error
		c, err = h.connectScionAsAgent(r.Context(), room, room.ManagerID)
		if err != nil {
			roomTaskError(w, err)
			return
		}
		defer c.Close()
	}
	if err := h.roomTaskSvc.Review(room.ID, id, req.Attempt, req.Accept, req.Summary); err != nil {
		roomTaskError(w, err)
		return
	}
	if req.Accept {
		if err := h.advanceScion(r.Context(), c, room, t.ParentID); err != nil {
			roomTaskError(w, err)
			return
		}
	}
	t, _ = h.roomTaskSvc.Get(room.ID, id)
	writeJSON(w, 200, h.apiRoomTask(t))
}
