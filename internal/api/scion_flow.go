package api

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/im"
	"csgclaw/internal/taskcore"
)

func (h *Handler) flowRoom(w http.ResponseWriter, r *http.Request) (apitypes.Room, bool) {
	room, ok := h.scionRoomForUser(w, r)
	if !ok {
		return apitypes.Room{}, false
	}
	if room.Flow == nil {
		http.Error(w, "collaboration flow required", http.StatusNotFound)
		return apitypes.Room{}, false
	}
	return room, true
}

func (h *Handler) handleRoomFlow(w http.ResponseWriter, r *http.Request) {
	room, ok := h.flowRoom(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, h.flowView(room))
}

func (h *Handler) flowView(room apitypes.Room) *apitypes.CollaborationFlow {
	view := apitypes.FlowView(room)
	if view != nil {
		for i := range view.Stages {
			view.Stages[i].OwnerName = h.flowOwnerName(view.Stages[i].Owner)
		}
	}
	return view
}

// handleRoomFlowApprove lets a human release the stages that follow a review gate.
func (h *Handler) handleRoomFlowApprove(w http.ResponseWriter, r *http.Request) {
	room, ok := h.flowRoom(w, r)
	if !ok {
		return
	}
	defer h.scionRooms.lock(room.ID)()
	room, ok = h.im.Room(room.ID)
	user := h.im.CurrentUserID()
	if !ok || room.Archived || !slices.Contains(room.Members, user) {
		http.Error(w, "active room membership required", http.StatusForbidden)
		return
	}
	channel, ok := h.requireLocalChannel(w)
	if !ok {
		return
	}
	stageID := pathValue(r, "stage_id")
	stage := room.Flow.Stage(stageID)
	if stage == nil || !stage.HumanReview || stage.Commit == "" || stage.Status == apitypes.FlowStatusWaiting {
		http.Error(w, "no delivered stage awaiting approval", http.StatusConflict)
		return
	}
	if err := h.closeFlowDelivery(r.Context(), room, *stage); err != nil {
		roomTaskError(w, err)
		return
	}
	if _, err := h.im.ApproveFlowStage(room.ID, stageID); err != nil {
		roomTaskError(w, err)
		return
	}
	updated, _ := h.im.Room(room.ID)
	noticeID := "flow-approve-" + stageID
	for _, item := range updated.ScionWork {
		if item.Stage == stageID && item.DeliveryRound > 0 {
			noticeID = scionKey(room.ID, "flow-approve/"+stageID, item.DeliveryRound)
			break
		}
	}
	// Retrying after a lost response or a failed local send reuses this notice.
	message, created, err := channel.SendMessageOnce(apitypes.CreateMessageRequest{
		RoomID: room.ID, SenderID: user, ClientMessageID: noticeID,
		Content: h.flowApprovalNotice(updated, stageID), Locale: room.Locale,
	})
	if err != nil {
		roomTaskError(w, err)
		return
	}
	if created {
		h.publishMessageCreated(room.ID, message.SenderID, message)
	}
	writeJSON(w, http.StatusOK, h.flowView(updated))
}

func (h *Handler) closeFlowDelivery(ctx context.Context, room apitypes.Room, stage apitypes.FlowStage) error {
	if stage.Approved {
		return nil
	}
	c, err := h.connectScion(ctx, room)
	if err != nil {
		return err
	}
	defer c.Close()
	return h.finishScionRoomIssue(ctx, c, room, h.im.CurrentUserID(), taskcore.Task{ScionIssue: stage.Issue, ScionCommit: stage.Commit})
}

func (h *Handler) flowMentionTag(ownerID string) string {
	name := strings.NewReplacer("<", "", ">", "", `"`, "").Replace(h.flowOwnerName(ownerID))
	if strings.TrimSpace(name) == "" {
		name = ownerID
	}
	return fmt.Sprintf(`<at user_id="%s">%s</at>`, ownerID, name)
}

func (h *Handler) flowApprovalNotice(room apitypes.Room, stageID string) string {
	view := apitypes.FlowView(room)
	if view == nil {
		return ""
	}
	var title string
	var readyNext []string
	hasDownstream := false
	for _, stage := range view.Stages {
		if stage.ID == stageID {
			title = stage.Title
		}
		if slices.Contains(stage.DependsOn, stageID) {
			hasDownstream = true
			if stage.Status == apitypes.FlowStatusReady || stage.Status == apitypes.FlowStatusActive {
				readyNext = append(readyNext, h.flowMentionTag(stage.Owner)+" ("+stage.Title+")")
			}
		}
	}
	zh := strings.HasPrefix(strings.ToLower(strings.TrimSpace(room.Locale)), "zh")
	if len(readyNext) > 0 {
		if zh {
			return fmt.Sprintf("已批准阶段「%s」。接下来 %s 可以继续。", title, strings.Join(readyNext, "、"))
		}
		return fmt.Sprintf("Approved stage %q. Next: %s can continue.", title, strings.Join(readyNext, ", "))
	}
	if hasDownstream {
		if zh {
			return fmt.Sprintf("已批准阶段「%s」。待其余前置阶段验收后，后续阶段将自动就绪。", title)
		}
		return fmt.Sprintf("Approved stage %q. Downstream stages will unlock once their remaining inputs are accepted.", title)
	}
	if zh {
		return fmt.Sprintf("已批准最终阶段「%s」，协作流程已完成。", title)
	}
	return fmt.Sprintf("Approved final stage %q. The collaboration flow is complete.", title)
}

func (h *Handler) flowOwnerName(id string) string {
	if user, ok := h.im.User(id); ok && strings.TrimSpace(user.Name) != "" {
		return user.Name
	}
	return id
}

// flowSnapshot gives each participant the current stage board. Its digest changes
// with progress, so the private room context sends it as a delta.
func (h *Handler) flowSnapshot(room im.Room) []map[string]any {
	view := apitypes.FlowView(room)
	if view == nil {
		return nil
	}
	stages := make([]map[string]any, 0, len(view.Stages))
	for i, stage := range view.Stages {
		entry := map[string]any{
			"id": stage.ID, "title": stage.Title, "owner": h.flowOwnerName(stage.Owner), "owner_id": stage.Owner,
			"depends_on": stage.DependsOn, "human_review": stage.HumanReview, "status": stage.Status,
			"entry": i == 0,
		}
		if stage.Issue > 0 {
			entry["issue"] = stage.Issue
		}
		if stage.Commit != "" {
			entry["delivery"] = map[string]any{"path": stage.Path, "commit": stage.Commit}
		}
		stages = append(stages, entry)
	}
	return stages
}
