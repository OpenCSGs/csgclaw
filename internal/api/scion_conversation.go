package api

import (
	"context"
	"csgclaw/internal/apitypes"
	"csgclaw/internal/im"
	"csgclaw/internal/roomtask"
	"csgclaw/internal/taskcore"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"slices"
	"strings"
	"time"
)

// Keep unread cursors in their bound scope. Only outbound Scion messages can
// move to the main conversation or a different discussion in the same room.
func (h *Handler) bindScionMessage(args map[string]any, roomID, thread, source string) (bool, error) {
	dest, scion, err := h.im.ScionMessageDestination(roomID, source, thread, platformText(args, "thread_root_id"), platformText(args, "mention_id"), platformText(args, "content"))
	if !scion || err != nil {
		return scion, err
	}
	if requested := platformText(args, "room_id"); requested != "" && requested != roomID {
		return true, errors.New("message operation must stay in the current collaboration room")
	}
	args["room_id"], args["thread_root_id"] = roomID, dest.ThreadRootID
	if dest.Issue > 0 {
		// The stored notification identifies the issue in this room. Keep that
		// exact source for message_send, even when several issues share a topic.
		args["thread_root_id"] = source
	}
	if dest.MentionID != "" {
		args["mention_id"] = dest.MentionID
	}
	return true, nil
}

// An ordinary reply to a bound issue notification uses the same comment
// and handoff path as an explicit room_scion_work comment.
func (h *Handler) sendScionIssueReply(ctx context.Context, actor string, args map[string]any) (any, bool, error) {
	source := platformText(args, "thread_root_id")
	if source == "" {
		return nil, false, nil
	}
	room, body := platformText(args, "room_id"), platformText(args, "content")
	dest, _, _ := h.im.ScionMessageDestination(room, source, "", "", platformText(args, "mention_id"), body)
	if dest.Issue == 0 {
		return nil, false, nil
	}
	input := scionWorkInput{Operation: "comment", Number: dest.Issue, Body: body}
	if dest.MentionID != "" {
		input.MentionIDs = []string{dest.MentionID}
	}
	posted, err := h.scionConversation(ctx, room, actor, input, false)
	return posted, true, err
}

func (h *Handler) postScionFinal(ctx context.Context, room, actor string, issue int, body, target string) error {
	input := scionWorkInput{Operation: "comment", Number: issue, Body: body}
	if target != "" {
		input.MentionIDs = []string{target}
	}
	result, err := h.scionConversation(ctx, room, actor, input, false)
	if err == nil {
		if posted, ok := result.(scionComment); ok && posted.NoticeFailed {
			return fmt.Errorf("comment saved on Scion issue #%d but notification failed", issue)
		}
	}
	return err
}

type scionWorkInput struct {
	Outcome                                                                      string `json:"outcome"`
	SourceID                                                                     string `json:"source_message_id"`
	ReplyTo                                                                      int64  `json:"reply_to_comment_id"`
	Operation, Path, Title, Body, Content, Stage, Progress, Revision, Acceptance string
	Scope                                                                        string
	FlowStage                                                                    string   `json:"flow_stage"`
	MentionIDs                                                                   []string `json:"mention_ids"`
	Number                                                                       int
	Parent                                                                       int
	Blockers                                                                     []int `json:"blocked_by"`
}

func (h *Handler) registerScionWorkspaceTools(agentID string) {
	for _, op := range []struct {
		name, desc  string
		ops, fields []string
		read        bool
	}{
		{"room_scion_inspect", "Inspect the current Scion workspace. List room work (issues), use scope=repository to list all repository issues, get issue details and comments by number, or list/read a relative path at the default branch or a specific commit.", []string{"issues", "issue", "list", "read", "flow"}, []string{"path", "revision"}, true},
		{"room_scion_work", "Scion conversations. Create an agreed issue with title, path, optional body, acceptance criteria, parent issue and blocked_by numbers (in a flow room also pass flow_stage, the id of your ready stage). Use number to comment (body and mention_ids for direct Agent handoffs), claim, progress (stage and progress), deliver (full content), release, or close an accepted delivery. For a delivered issue use open_review, review_status or merge_review by issue number. Scion enforces repository permissions. The coordinator uses report with the final body to notify the requester in main chat.", []string{"create", "comment", "claim", "progress", "deliver", "release", "close", "open_review", "review_status", "merge_review", "report"}, []string{"title", "path", "body", "content", "progress", "acceptance"}, false},
	} {
		fields := taskToolFields(op.fields...)
		fields["room_id"] = map[string]any{"type": "string"}
		fields["number"] = map[string]any{"type": "integer", "minimum": 1}
		fields["operation"] = map[string]any{"type": "string", "enum": op.ops}
		if op.read {
			fields["scope"] = map[string]any{"type": "string", "enum": []string{"room", "repository"}}
		}
		if !op.read {
			fields["outcome"] = map[string]any{"type": "string", "enum": []string{"merged", "needs_attention", "branch_only"}, "description": "For report: merged (default) verifies the topic deliveries, needs_attention requests human action, branch_only is for an explicitly requested unmerged deliverable."}
			fields["source_message_id"] = map[string]any{"type": "string", "description": "Supplied by the active turn."}
			fields["parent"] = map[string]any{"type": "integer", "minimum": 1}
			fields["mention_ids"] = map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "uniqueItems": true}
			fields["reply_to_comment_id"] = map[string]any{"type": "integer", "minimum": 1, "description": "Quote a comment from this issue by its ID."}
			fields["blocked_by"] = map[string]any{"type": "array", "items": map[string]any{"type": "integer", "minimum": 1}, "uniqueItems": true}
			fields["stage"] = map[string]any{"type": "string", "enum": []string{"plan", "impl", "test", "review", "blocked"}}
			fields["flow_stage"] = map[string]any{"type": "string", "description": "Collaboration flow stage id; required when the room has a flow."}
		}
		h.addAppPlatformTool(agentID, op.name, op.desc, fields, []string{"room_id", "operation"}, op.read, func(ctx context.Context, _ *mcp.CallToolRequest, args map[string]any) (any, error) {
			id := platformText(args, "room_id")
			if err := h.requirePlatformRoom(agentID, id); err != nil {
				return nil, err
			}
			var input scionWorkInput
			raw, err := json.Marshal(args)
			if err != nil || json.Unmarshal(raw, &input) != nil {
				return nil, errors.New("invalid workspace operation")
			}
			return h.scionConversation(ctx, id, h.agentPlatformParticipant(agentID), input, op.read)
		})
	}
}

type conversationLease struct {
	owner   string
	lease   scionLease
	touched time.Time
}

func (h *Handler) scionConversation(ctx context.Context, id, actor string, in scionWorkInput, read bool) (any, error) {
	if !read {
		defer h.scionRooms.lock(id)()
	}
	room, ok := h.im.Room(id)
	if !ok || room.ScionRepository == "" || actor == "" || (!read && !room.IsDirect && !room.IsScion()) || room.AutonomousState != nil && room.AutonomousState.Paused {
		return nil, errors.New("Scion workspace unavailable for this operation")
	}
	member := false
	for _, m := range room.Members {
		if m == actor || h.participantBridgeTargetForRoomMember(actor).matches(m) {
			member = true
			break
		}
	}
	if !member || room.Archived {
		return nil, errors.New("active room membership required")
	}
	if read && in.Operation == "flow" {
		return map[string]any{"flow": h.flowView(room)}, nil
	}
	if !read && in.Operation == "report" {
		return h.reportScionDelivery(ctx, room, actor, in)
	}
	c, err := h.connectScionAsAgent(ctx, room, actor)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	if read {
		switch in.Operation {
		case "issues":
			var graph struct {
				Nodes     []scionIssue `json:"nodes"`
				Truncated bool         `json:"truncated"`
			}
			if err = c.Call(ctx, "issue_graph", map[string]any{"all": true}, &graph); err != nil {
				return nil, err
			}
			if in.Scope == "repository" {
				return graph, nil
			}
			linked := map[int]bool{}
			for _, message := range room.Messages {
				if number := im.ScionIssueNoticeNumber(message); number > 0 {
					linked[number] = true
				}
			}
			for _, w := range room.ScionWork {
				linked[w.Number] = true
			}
			if room.IsOnDemand() && h.roomTaskSvc != nil {
				for _, task := range h.roomTaskSvc.List(id) {
					if task.ScionIssue > 0 {
						linked[task.ScionIssue] = true
					}
				}
			}
			items := []scionIssue{}
			for _, n := range graph.Nodes {
				if linked[n.Number] {
					items = append(items, n)
				}
			}
			return map[string]any{"nodes": items, "truncated": graph.Truncated}, nil
		case "issue":
			return scionGet(ctx, c, in.Number)
		case "list", "read":
			if in.Revision == "" {
				refs, e := scionBranches(ctx, c)
				if e != nil {
					return nil, e
				}
				in.Revision = refs.tip(refs.Default)
			}
			result, e := browseScion(ctx, c, in.Operation, in.Revision, in.Path)
			if e != nil {
				return nil, e
			}
			return map[string]any{"revision": in.Revision, "result": result}, nil
		}
		return nil, errors.New("invalid inspection")
	}
	if in.Operation == "create" {
		if room.IsScion() && room.Flow == nil && !h.participantBridgeTargetForRoomMember(actor).matches(room.CoordinatorID) {
			return nil, errors.New("the Scion coordinator creates and assigns task issues; ask them in the task topic")
		}
		in.Title = strings.TrimSpace(in.Title)
		in.Path = strings.TrimSpace(in.Path)
		if in.Title == "" || in.Path == "" || checkScionPlan([]roomtask.PlanItem{{ScionPath: in.Path}}, "") != nil {
			return nil, errors.New("provide a title and a repository-relative file path")
		}
		if room.Flow == nil && in.FlowStage != "" {
			return nil, errors.New("this room has no collaboration flow")
		}
		if room.Flow != nil {
			if existing, e := h.prepareFlowStage(ctx, c, room, actor, &in); e != nil || existing != nil {
				if existing != nil {
					return *existing, nil
				}
				return nil, e
			}
		}
		refs, e := scionBranches(ctx, c)
		if e != nil {
			return nil, e
		}
		base := refs.tip(refs.Default)
		if !scionRevision.MatchString(base) {
			return nil, errors.New("initialize a default branch first")
		}
		if in.Blockers == nil {
			in.Blockers = []int{}
		}
		topic, err := h.im.ScionWorkTopic(id, in.SourceID)
		if err != nil {
			return nil, err
		}
		workKey := in.Title + "\x00" + in.Path
		if topic != "" {
			workKey = topic + "\x00" + workKey
		}
		key := scionKey(id, workKey, 0)
		var issue scionIssue
		args := map[string]any{"title": in.Title, "body": in.Body, "kind": "task", "scope_paths": []string{in.Path}, "blocked_by": in.Blockers, "idempotency_key": key}
		if in.Parent > 0 {
			args["parent"] = in.Parent
		}
		if in.Acceptance != "" {
			args["acceptance"] = in.Acceptance
		}
		if e = c.Call(ctx, "issue_create", args, &issue); e != nil {
			return nil, e
		}
		for _, w := range room.ScionWork {
			if w.Number == issue.Number {
				return w, nil
			}
		}
		w := apitypes.ScionWorkItem{Number: issue.Number, ThreadRootID: topic, Base: base, Path: in.Path, Branch: "task/" + key[:20], Stage: in.FlowStage}
		if e = h.im.RecordScionWork(id, room.ScionRepository, w); e != nil {
			return nil, e
		}
		return w, nil
	}
	var item apitypes.ScionWorkItem
	for _, w := range room.ScionWork {
		if w.Number == in.Number {
			item = w
			break
		}
	}
	if item.Number == 0 {
		if in.Operation != "comment" || !slices.ContainsFunc(room.Messages, func(message apitypes.Message) bool {
			return in.Number > 0 && im.ScionIssueNoticeNumber(message) == in.Number
		}) {
			return nil, errors.New("this conversation can comment on linked issues and update issues it created")
		}
		item.Number = in.Number
	}

	if in.Operation == "open_review" || in.Operation == "merge_review" || in.Operation == "review_status" {
		return h.scionDeliveryReview(ctx, c, room, actor, item, in.Operation)
	}
	if item.Stage != "" && in.Operation == "close" {
		return nil, errors.New("the flow closes accepted stages automatically")
	}
	if item.Stage != "" && in.Operation == "claim" && room.Flow != nil {
		for _, stage := range room.Flow.Stages {
			if stage.ID == item.Stage && !h.flowOwns(actor, stage) {
				return nil, fmt.Errorf("stage %q belongs to another member", stage.ID)
			}
		}
	}
	if in.Operation == "comment" {
		body := strings.TrimSpace(in.Body)
		if body == "" {
			return nil, errors.New("provide an issue comment")
		}
		targets, err := h.scionCommentTargets(room, h.im.ResolveUserID(actor), in.MentionIDs)
		if err != nil {
			return nil, err
		}
		mentions := make([]string, 0, len(targets))
		for _, target := range targets {
			mentions = append(mentions, "@"+target.ID)
		}
		slices.Sort(mentions)
		body = strings.Join(append(mentions, body), " ")
		session, delegated := c.(scionAgentSession)
		if !delegated {
			body = actor + ": " + body
		}
		issue, err := scionGet(ctx, c, item.Number)
		if err != nil {
			return nil, err
		}
		body, err = scionQuotedReply(body, in.ReplyTo, issue.Comments)
		if err != nil {
			return nil, err
		}
		for _, comment := range issue.Comments {
			if comment.Body == body && (!delegated || comment.Author == session.subject) {
				comment.ReplyTo = in.ReplyTo
				comment.NoticeFailed = h.sendScionCommentNotice(room, h.im.ResolveUserID(actor), item.Number, comment, targets) != nil
				return comment, nil
			}
		}
		posted, err := scionPostComment(ctx, c, item.Number, body)
		if err != nil {
			return nil, err
		}
		posted.ReplyTo = in.ReplyTo
		posted.NoticeFailed = h.sendScionCommentNotice(room, h.im.ResolveUserID(actor), item.Number, posted, targets) != nil
		return posted, nil
	}
	task := taskcore.Task{ScionIssue: item.Number, ScionBase: item.Base, ScionBranch: item.Branch, ScionPath: item.Path, ScionCommit: item.Commit}
	key := scionKey(id, "issue", item.Number)
	if item.Commit != "" {
		if in.Operation == "close" {
			if err = finishScionIssue(ctx, c, task); err != nil {
				return nil, err
			}
			return scionGet(ctx, c, item.Number)
		}
		if in.Operation == "deliver" {
			actual, e := scionRead(ctx, c, item.Commit, item.Path)
			if e == nil && actual == in.Content {
				return item, nil
			}
		}
		return nil, errors.New("this issue already has a published delivery")
	}
	value, _ := h.scionRooms.leases.Load(key)
	held, _ := value.(*conversationLease)
	if held == nil && in.Operation == "claim" {
		if room.IsScion() && room.Flow == nil && h.participantBridgeTargetForRoomMember(actor).matches(room.CoordinatorID) {
			return nil, errors.New("the room coordinator delegates execution; mention the Agent who should claim this issue")
		}
		issue, e := scionGet(ctx, c, item.Number)
		if e != nil {
			return nil, e
		}
		if issue.State != "open" || issue.Lane != "ready" || issue.Claim != nil {
			return nil, errors.New("issue is not ready for a claim")
		}
		if e = ensureScionBranch(ctx, c, task); e != nil {
			return nil, e
		}
		var response struct{ Claim scionLease }
		name := h.scionRoomAgentID(actor)
		if u, found := h.im.User(actor); !scionCollaboration(room) && found && u.Name != "" {
			name = u.Name
		}
		if e = c.Call(ctx, "issue_claim", map[string]any{"number": item.Number, "agent_name": name}, &response); e != nil {
			return nil, e
		}
		l := response.Claim
		if l.Number != item.Number || l.Run == "" || l.Fence <= 0 {
			return nil, errors.New("invalid Scion claim")
		}
		held = &conversationLease{owner: actor, lease: l, touched: time.Now()}
		h.scionRooms.leases.Store(key, held)
		go h.renewConversationLease(room, key, held)
	}
	if held == nil || held.owner != actor {
		return nil, errors.New("claim the issue before working on it")
	}
	held.touched = time.Now()
	args := held.lease.args()
	switch in.Operation {
	case "claim":
		return item, nil
	case "progress":
		if in.Stage == "" || strings.TrimSpace(in.Progress) == "" {
			return nil, errors.New("stage and progress required")
		}
		args["stage"], args["progress"] = in.Stage, in.Progress
		err = c.Call(ctx, "issue_claim_heartbeat", args, nil)
	case "release":
		err = c.Call(ctx, "issue_claim_release", args, nil)
		if err == nil {
			h.scionRooms.leases.Delete(key)
		}
	case "deliver":
		if strings.TrimSpace(in.Content) == "" {
			return nil, errors.New("text delivery required")
		}
		if err = publishScionFile(ctx, c, &held.lease, room, task, key, in.Content); err == nil {
			item.Commit = held.lease.commit
			err = h.im.RecordScionWork(id, room.ScionRepository, item)
			if err == nil {
				h.scionRooms.leases.Delete(key)
				if item.Stage != "" && room.Flow != nil {
					for _, stage := range room.Flow.Stages {
						if stage.ID == item.Stage && !stage.HumanReview {
							task.ScionCommit = item.Commit
							_ = finishScionIssue(ctx, c, task)
							break
						}
					}
				}
			}
		}
	default:
		return nil, errors.New("unsupported workspace operation")
	}
	if err != nil {
		return nil, err
	}
	return item, nil
}

func (h *Handler) renewConversationLease(room apitypes.Room, key string, held *conversationLease) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-h.eventStreamShutdown:
			return
		case <-ticker.C:
		}
		unlock := h.scionRooms.lock(room.ID)
		if current, _ := h.scionRooms.leases.Load(key); current != held {
			unlock()
			return
		}
		live, ok := h.im.Room(room.ID)
		active := ok && live.ScionRepository == room.ScionRepository && !live.Archived && time.Since(held.touched) < 30*time.Minute && (live.AutonomousState == nil || !live.AutonomousState.Paused)
		member := false
		for _, id := range live.Members {
			if h.participantBridgeTargetForRoomMember(held.owner).matches(id) {
				member = true
			}
		}
		active = active && member && !held.lease.finished
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		c, err := h.connectScionAsAgent(ctx, room, held.owner)
		if err == nil {
			if active {
				err = c.Call(ctx, "issue_claim_heartbeat", held.lease.args(), nil)
			} else if !held.lease.finished {
				_ = c.Call(ctx, "issue_claim_release", held.lease.args(), nil)
			}
			c.Close()
		}
		cancel()
		if !active || err != nil {
			h.scionRooms.leases.Delete(key)
			unlock()
			return
		}
		unlock()
	}
}

func (h *Handler) flowOwns(actor string, stage apitypes.FlowStage) bool {
	return actor == stage.Owner || h.participantBridgeTargetForRoomMember(actor).matches(stage.Owner)
}

// prepareFlowStage enforces stage ownership and order. Accepted upstream issues
// are closed here so their dependents become ready in Scion. A non-nil result is
// the existing work item for a retry of the same creation.
func (h *Handler) prepareFlowStage(ctx context.Context, c scionClient, room apitypes.Room, actor string, in *scionWorkInput) (*apitypes.ScionWorkItem, error) {
	byID := map[string]apitypes.FlowStage{}
	for _, stage := range room.Flow.Stages {
		byID[stage.ID] = stage
	}
	stage, ok := byID[in.FlowStage]
	if !ok {
		return nil, errors.New("choose one of this room's flow stages with flow_stage")
	}
	if !h.flowOwns(actor, stage) {
		return nil, fmt.Errorf("stage %q belongs to another member", stage.ID)
	}
	for _, w := range room.ScionWork {
		if w.Stage == stage.ID {
			if w.Path == in.Path {
				return &w, nil
			}
			return nil, fmt.Errorf("stage %q already has an issue", stage.ID)
		}
	}
	for _, dep := range stage.DependsOn {
		if !apitypes.FlowAccepted(byID[dep], room.ScionWork) {
			return nil, fmt.Errorf("stage %q is not ready: %q must be delivered and accepted first", stage.ID, byID[dep].ID)
		}
	}
	for _, dep := range stage.DependsOn {
		for _, w := range room.ScionWork {
			if w.Stage != dep {
				continue
			}
			if err := finishScionIssue(ctx, c, taskcore.Task{ScionIssue: w.Number, ScionCommit: w.Commit}); err != nil {
				return nil, err
			}
			if !slices.Contains(in.Blockers, w.Number) {
				in.Blockers = append(in.Blockers, w.Number)
			}
		}
	}
	return nil, nil
}
