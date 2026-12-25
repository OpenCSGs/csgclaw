package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/roomtask"
	"csgclaw/internal/taskcore"
)

// Lease handles never enter a room, task, model context or event log. If the
// process disappears, the remote lease expires and normal worker recovery applies.
type scionLease struct {
	Run          string `json:"run_id"`
	Fence        int64  `json:"fencing_token"`
	Number       int    `json:"number"`
	commit       string
	content      string
	checkpointed bool
	finished     bool
}

func (l *scionLease) args() map[string]any {
	return map[string]any{"number": l.Number, "run_id": l.Run, "fencing_token": l.Fence}
}
func (h *Handler) keepScionLease(room apitypes.Room, t taskcore.Task, key string, l *scionLease) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-h.eventStreamShutdown:
			return
		case <-ticker.C:
		}
		unlock := h.scionRooms.lock(key)
		if currentLease, ok := h.scionRooms.leases.Load(key); !ok || currentLease != l {
			unlock()
			return
		}
		current, ok := h.roomTaskSvc.Get(room.ID, t.ID)
		active := ok && current.Attempt == t.Attempt && current.Status == taskcore.StatusInProgress && !current.RecoveryRequired
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		c, err := h.connectScionAsAgent(ctx, room, t.AssignedTo)
		if err == nil {
			if active {
				err = c.Call(ctx, "issue_claim_heartbeat", l.args(), nil)
			} else if !l.finished {
				_ = c.Call(ctx, "issue_claim_release", l.args(), nil)
			}
			c.Close()
		}
		cancel()
		if !active || err != nil {
			h.scionRooms.leases.Delete(key)
			if active {
				_, _ = h.roomTaskSvc.UpdateExecution(room.ID, t.ID, t.AssignedTo, taskcore.StatusBlocked, "", "Scion lease renewal failed. Check the last published checkpoint before retrying.", t.Attempt)
			}
			unlock()
			return
		}
		unlock()
	}
}

func (h *Handler) updateScionWorker(w http.ResponseWriter, r *http.Request, room apitypes.Room, id, actor, status, result, reason string, attempt int) {
	key := scionKey(room.ID, id, attempt)
	defer h.scionRooms.lock(key)()
	t, ok := h.roomTaskSvc.Get(room.ID, id)
	if !ok || !t.ScionApproved || t.AssignedTo != actor || attempt < 1 || t.Attempt != attempt || t.RecoveryRequired {
		roomTaskError(w, errors.New("invalid Scion assignment"))
		return
	}
	if (status == taskcore.StatusCompleted || status == taskcore.StatusReview) && (t.Status == taskcore.StatusReview || t.Status == taskcore.StatusCompleted) && t.Result == result {
		writeJSON(w, 200, h.apiRoomTask(t))
		return
	}
	if t.Status != taskcore.StatusInProgress && !(status == taskcore.StatusInProgress && t.Status == taskcore.StatusAssigned) {
		roomTaskError(w, errors.New("claim this Scion dispatch before submitting"))
		return
	}
	parent, ok := h.roomTaskSvc.Get(room.ID, t.ParentID)
	if !ok || roomtask.Terminal(parent.Status) || parent.Status == taskcore.StatusStopping {
		roomTaskError(w, errors.New("inactive Scion plan"))
		return
	}
	ctx := r.Context()
	c, err := h.connectScionAsAgent(ctx, room, actor)
	if err != nil {
		roomTaskError(w, err)
		return
	}
	defer c.Close()
	value, exists := h.scionRooms.leases.Load(key)
	lease, _ := value.(*scionLease)
	if !exists && status == taskcore.StatusInProgress && t.Status == taskcore.StatusAssigned {
		var response struct{ Claim scionLease }
		name := h.scionRoomAgentID(actor)
		err = c.Call(ctx, "issue_claim", map[string]any{"number": t.ScionIssue, "agent_name": name}, &response)
		lease = &response.Claim
		if err != nil || lease.Run == "" || lease.Fence <= 0 || lease.Number != t.ScionIssue {
			roomTaskError(w, fmt.Errorf("Scion #%d could not be claimed; inspect the issue before retrying", t.ScionIssue))
			return
		}
		h.scionRooms.leases.Store(key, lease)
		go h.keepScionLease(room, t, key, lease)
	}
	commit := ""
	switch status {
	case taskcore.StatusInProgress:
		if lease == nil {
			roomTaskError(w, errors.New("Scion lease unavailable"))
			return
		}
	case taskcore.StatusCompleted, taskcore.StatusReview:
		if lease == nil || strings.TrimSpace(result) == "" {
			roomTaskError(w, errors.New("a live Scion lease and text deliverable are required"))
			return
		}
		if err = publishScionFile(ctx, c, lease, room, t, key, result, ""); err != nil {
			roomTaskError(w, err)
			return
		}
		commit = lease.commit
	case taskcore.StatusFailed, taskcore.StatusBlocked, taskcore.StatusCancelled:
		if strings.TrimSpace(reason) == "" {
			roomTaskError(w, errors.New("reason required"))
			return
		}
		if lease != nil && !lease.finished {
			_ = c.Call(ctx, "issue_claim_release", lease.args(), nil)
		}
	default:
		roomTaskError(w, errors.New("unsupported Scion task status"))
		return
	}
	saved, err := h.roomTaskSvc.UpdateWithCheckpoint(room.ID, id, actor, status, result, reason, attempt, commit)
	if saved.Status != taskcore.StatusInProgress {
		if err != nil && lease != nil && !lease.finished {
			_ = c.Call(ctx, "issue_claim_release", lease.args(), nil)
		}
		h.scionRooms.leases.Delete(key)
	}
	if err != nil {
		roomTaskError(w, err)
		return
	}
	writeJSON(w, 200, h.apiRoomTask(saved))
}

func publishScionFile(ctx context.Context, c scionClient, l *scionLease, room apitypes.Room, t taskcore.Task, key, content, expectedBase string) error {
	if l.finished {
		if l.content != "" && l.content != content {
			return errors.New("retry this publication with the original file content")
		}
		return nil
	}
	if t.ScionBranch == "" {
		t.ScionBranch = room.ScionBranch
	}
	if err := writeScionFile(ctx, c, l, t, key, content, expectedBase); err != nil {
		return err
	}
	if err := checkpointScionFile(ctx, c, l, t); err != nil {
		return err
	}
	if err := c.Call(ctx, "issue_claim_complete", l.args(), nil); err != nil {
		return err
	}
	l.finished = true
	return nil
}

func writeScionFile(ctx context.Context, c scionClient, l *scionLease, t taskcore.Task, key, content, expectedBase string) error {
	branch := t.ScionBranch
	if branch == "" {
		return errors.New("missing Scion work branch")
	}
	if l.content != "" && content != l.content {
		return errors.New("retry this publication with the original file content")
	}
	if err := c.Call(ctx, "issue_claim_heartbeat", l.args(), nil); err != nil {
		return err
	}
	if l.commit == "" {
		l.content = content
		base := branch
		message := fmt.Sprintf("docs: deliver Scion #%d\n\nRefs #%d", t.ScionIssue, t.ScionIssue)
		if expectedBase != "" {
			base = expectedBase
			message += "\n\n" + scionPublicationTrailer(key)
		}
		var reply struct {
			Landed struct {
				Tip, Branch string
				Rebased     bool
			}
		}
		args := map[string]any{"base": base, "branch": branch, "land": true, "request_id": key, "files": []map[string]string{{"path": t.ScionPath, "content": content}}, "message": message}
		if err := c.Call(ctx, "commit", args, &reply); err != nil {
			return err
		}
		if reply.Landed.Branch != branch || !scionRevision.MatchString(reply.Landed.Tip) || expectedBase != "" && reply.Landed.Rebased {
			return errors.New("Scion did not confirm the landed revision")
		}
		l.commit = reply.Landed.Tip
	}
	actual, err := scionRead(ctx, c, l.commit, t.ScionPath)
	if err != nil {
		return err
	}
	if actual != content {
		return errors.New("published Scion file differs from the submitted text")
	}
	return nil
}

func checkpointScionFile(ctx context.Context, c scionClient, l *scionLease, t taskcore.Task) error {
	if l.checkpointed {
		return nil
	}
	args := l.args()
	args["stage"], args["progress"], args["branch"], args["commit"] = "impl", scionDeliveryProgress(t.ScionPath), t.ScionBranch, l.commit
	if err := c.Call(ctx, "issue_claim_heartbeat", args, nil); err != nil {
		return err
	}
	l.checkpointed = true
	return nil
}
