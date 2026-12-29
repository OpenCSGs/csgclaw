package api

import (
	"context"
	"csgclaw/internal/apitypes"
	"csgclaw/internal/im"

	"csgclaw/internal/taskcore"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Keep unread cursors in their bound scope. Only outbound Scion messages can
// move to the main conversation or a different discussion in the same room.
func (h *Handler) bindScionMessage(args map[string]any, roomID, thread, source string) (bool, error) {
	if _, handoff := args["handoff_issue"]; handoff {
		if requested := platformText(args, "room_id"); requested != "" && requested != roomID {
			return true, errors.New("handoff must stay in the current collaboration room")
		}
		args["room_id"] = roomID
		if room, ok := h.im.Room(roomID); ok && usesRepositoryScionIssues(room) {
			topic := thread
			if topic == "" && source != "" {
				topic = h.im.ScionReplyTopic(roomID, source)
				// A new question in main chat can refer to a previously linked
				// issue. Route that follow-up to its original topic.
				if topic == "" {
					number, _ := strconv.Atoi(fmt.Sprint(args["handoff_issue"]))
					topic = h.im.ScionIssueTopic(roomID, number)
					if topic == "" {
						topic, _ = h.im.ScionWorkTopic(roomID, source)
					}
				}
			}
			if topic != "" {
				if dest, _, err := h.im.ScionMessageDestination(roomID, "", "", topic, "", ""); err == nil {
					topic = dest.ThreadRootID
				} else {
					// An inbox-only issue notice does not select a visible topic.
					topic = ""
				}
			}
			if topic != "" {
				if requested := platformText(args, "thread_root_id"); requested != "" && requested != topic {
					return true, errors.New("handoff must stay in the current task topic")
				}
				args["thread_root_id"] = topic
			}
		}
		return true, nil
	}
	dest, scion, err := h.im.ScionMessageDestination(roomID, source, thread, platformText(args, "thread_root_id"), platformText(args, "mention_id"), platformText(args, "content"))
	if !scion || err != nil {
		return scion, err
	}
	if requested := platformText(args, "room_id"); requested != "" && requested != roomID {
		return true, errors.New("message operation must stay in the current collaboration room")
	}
	args["room_id"], args["thread_root_id"] = roomID, dest.ThreadRootID
	if dest.Review > 0 {
		args["thread_root_id"] = source
	}
	if dest.Issue > 0 {
		// Agent-to-Agent coordination belongs in the visible task discussion.
		// An explicit comment or a direct answer can still use the issue.
		if room, ok := h.im.Room(roomID); ok && usesRepositoryScionIssues(room) && dest.MentionID != "" {
			topic := h.im.ScionIssueTopic(roomID, dest.Issue)
			if topic == "" {
				return true, errors.New("choose a visible task topic or use room_scion_work comment with the intended issue number")
			}
			args["thread_root_id"] = topic
		} else {
			args["thread_root_id"] = source
		}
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
	if dest.Issue == 0 && dest.Review == 0 {
		return nil, false, nil
	}
	input := scionWorkInput{Operation: "comment", Number: dest.Issue, Body: body}
	if dest.Review > 0 {
		input.Operation, input.ReviewNumber, input.ReplyTo = "review_comment", dest.Review, dest.ReviewReplyTo
	}
	if dest.MentionID != "" {
		input.MentionIDs = []string{dest.MentionID}
	}
	posted, err := h.scionConversation(ctx, room, actor, input, false)
	return posted, true, err
}

func (h *Handler) postScionReviewFinal(ctx context.Context, room, actor string, dest im.ScionMessageRoute, body string) error {
	input := scionWorkInput{Operation: "review_comment", ReviewNumber: dest.Review, ReplyTo: dest.ReviewReplyTo, Body: body}
	if dest.MentionID != "" {
		input.MentionIDs = []string{dest.MentionID}
	}
	result, err := h.scionConversation(ctx, room, actor, input, false)
	if err == nil && result.(scionComment).NoticeFailed {
		return fmt.Errorf("comment saved on Scion review #%d but the room event failed", dest.Review)
	}
	return err
}

func (h *Handler) postScionFinal(ctx context.Context, room, actor string, issue int, body, target string) error {
	input := scionWorkInput{Operation: "comment", Number: issue, Body: body}
	if target != "" {
		input.MentionIDs = []string{target}
	}
	result, err := h.scionConversation(ctx, room, actor, input, false)
	if err == nil {
		if posted, ok := result.(scionComment); ok && posted.NoticeFailed {
			return fmt.Errorf("comment saved on Scion issue #%d but the room event failed", issue)
		}
	}
	return err
}

type scionWorkInput struct {
	WorkspaceFiles  []string `json:"workspace_files"`
	WorkspaceSubdir string   `json:"workspace_subdir"`
	scionReadRange
	Kind                                                                         string `json:"kind"`
	CommentKind                                                                  string `json:"comment_kind"`
	CloseReason                                                                  string `json:"close_reason"`
	All                                                                          bool   `json:"all"`
	OwnerID                                                                      string `json:"owner_id"`
	Restart                                                                      bool   `json:"restart"`
	Outcome                                                                      string `json:"outcome"`
	SourceID                                                                     string `json:"source_message_id"`
	ReplyTo                                                                      int64  `json:"reply_to_comment_id"`
	Operation, Path, Title, Body, Content, Stage, Progress, Revision, Acceptance string
	Scope                                                                        string
	Target                                                                       string   `json:"target"`
	ConfirmTarget                                                                bool     `json:"confirm_target"`
	ConfirmNoReview                                                              bool     `json:"confirm_no_review"`
	FlowStage                                                                    string   `json:"flow_stage"`
	MentionIDs                                                                   []string `json:"mention_ids"`
	Number                                                                       int
	ReviewNumber                                                                 int    `json:"review_number"`
	Branch                                                                       string `json:"branch"`
	Parent                                                                       int
	Blockers                                                                     []int `json:"blocked_by"`
}

func (h *Handler) registerScionWorkspaceTools(agentID string) {
	h.registerScionMCPTools(agentID)
	h.registerScionRemoteTool(agentID)
	for _, op := range []struct {
		name, desc  string
		ops, fields []string
		read        bool
	}{
		{"room_scion_inspect", "Inspect the current Scion workspace. Use operation=repository to confirm the bound repository, URL, default branch and revision. Supply branch to check an existing branch and get its full revision (only this repository is in scope). List issues and dependencies (operation=issues; ordinary Scion rooms always use the repository), get issue details and comments by number, or list/read a relative path at the default branch or a specific commit. For read, while has_more is true, repeat with the returned revision, next_start_line as start_line and next_start_column as start_column if present.", []string{"repository", "issues", "issue", "list", "read", "flow"}, []string{"path", "revision", "branch"}, true},
		{"room_scion_work", "Scion conversations. Create agreed work. For a multi-issue goal, create or reuse a pathless kind=epic first. For each deliverable supply a title, optional body, kind (default task), acceptance, parent (Epic number) and blocked_by (prerequisites). In a configured flow, supply the path and your ready flow_stage. In Scion rooms without a flow, reuse existing issues. The coordinator can create with optional owner_id. Set file paths at delivery, not at creation. Use assign with number and owner_id to set or replace an assignee even while blocked. Changing the active worker stops the previous turn, releases its claim and posts both topic notices after verification. Do not send those notices again. Members can directly claim ready, unclaimed work that is unassigned or assigned to them. Claiming leaves assignees unchanged. On claim, target selects and pins the review target branch and full base revision; an existing review target is reused by default. If an explicit target conflicts with an existing review, confirm_target=true confirms keeping the existing review target. Without a target, the repository default is used. Use number to comment (body; mention_ids for issue questions), claim, progress (stage and progress), deliver (workspace_files and base revision for local text or binary files without a flow; path and content for a single text file; or branch and revision for already published code), release, or close an accepted delivery. For a human request to stop work, the coordinator uses cancel to stop the executions and release the claims, leaving the issues open. Use close_reason=not_planned only when the human explicitly requests closing issues. Without a configured flow, deliver opens and submits a review unless outcome=branch_only. Check workspace_commit and workspace_review. The original submitter can resume a tracked review for requested changes. Use open_review to retrieve it or open a missing review for a confirmed delivery. Pass review_number to review_status, merge_review, close or report. If the head advanced, verify it and pass its full revision to merge_review. For a landed review, refresh with review_status and close after acceptance without reclaiming. CSGClaw handles Scion credentials. Never run scn, git push, login, or look for tokens or Keychain entries. After delivery, record evidence with comment, then use message_send with handoff_issue and mention_id in the original topic. For review, testing or rework on this issue, send directly to each member before closure. Check each result before reporting a handoff. The coordinator uses report with the final body to notify the requester in main chat.", []string{"create", "assign", "comment", "claim", "resume", "progress", "deliver", "release", "cancel", "close", "open_review", "review_status", "merge_review", "report"}, []string{"title", "path", "body", "content", "progress", "acceptance", "branch", "revision", "target", "confirm_target"}, false},
	} {
		fields := taskToolFields(op.fields...)
		fields["room_id"] = map[string]any{"type": "string"}
		fields["number"] = map[string]any{"type": "integer", "minimum": 1}
		if op.read {
			addScionReadFields(fields)
			fields["scope"] = map[string]any{"type": "string", "enum": []string{"room", "repository"}}
		}
		if !op.read {
			op.ops = append(op.ops, "review_comment")
			op.desc += " For a review mention, use review_comment with review_number, body and reply_to_comment_id to reply in the review. Use mention_ids only to notify other active Agents in this room."
			fields["confirm_target"] = map[string]any{"type": "boolean", "description": "Confirm keeping an existing review target when a requested target conflicts."}
			fields["revision"] = map[string]any{"type": "string", "description": "For workspace_files pass the full source_revision returned by claim or resume when present, otherwise target_revision. If the target moved before publication, repeat claim with the same target and its latest full revision to refresh the pin."}
			fields["workspace_files"] = map[string]any{"type": "array", "minItems": 1, "maxItems": scionWorkspaceFileLimit, "uniqueItems": true, "items": map[string]any{"type": "string"}, "description": "Deliver local files without a flow. List exact visible repository-relative paths beneath workspace_dir or its workspace_subdir. Text and binary files (e.g. DOCX, PDF, images) can be mixed. Limit 100 MiB per file and 256 MiB total. CSGClaw uploads large files in chunks. Include the root .gitignore when needed. Exclude other hidden files, secrets and build outputs. Use source_revision from claim or resume when present, otherwise target_revision. CSGClaw publishes these files together on the selected review branch. Omit branch, content and path."}
			fields["workspace_subdir"] = map[string]any{"type": "string", "description": "Optional relative folder under workspace_dir containing the repository root for workspace_files. Omit when working at workspace_dir."}
			fields["close_reason"] = map[string]any{"type": "string", "enum": []string{"completed", "not_planned"}, "description": "For close only. completed (default) requires accepted work. Use not_planned only for a direct human request to close issues as abandoned. Use cancel to stop work and release claims."}
			fields["all"] = map[string]any{"type": "boolean", "description": "For cancel, use the number in the current human request, typed or selected. Pass number alone for one issue, number and all=true for an epic's open issues linked to this room, or all=true alone for the requested set in this topic or room. For explicit close with not_planned, all=true closes the requested set without number."}
			fields["outcome"] = map[string]any{"type": "string", "enum": []string{"merged", "needs_attention", "branch_only"}, "description": "Repository deliver opens a review by default. Only set branch_only for a requested unreviewed branch. For report, merged verifies all deliveries and needs_attention requests human action."}
			fields["comment_kind"] = map[string]any{"type": "string", "enum": []string{"delivery", "accepted", "changes_requested"}, "description": "For a repository delivery or verdict, include this and the exact revision. Record once without mentions. Omit for discussion and new questions."}
			fields["review_number"] = map[string]any{"type": "integer", "minimum": 1, "description": "For recovery, pass the original review number to claim after reconciling and retesting its source, or to deliver after an unconfirmed review creation."}
			fields["confirm_no_review"] = map[string]any{"type": "boolean", "description": "For an expired, unconfirmed review creation only. After checking no review was created, use this flag on claim or deliver. If the target advanced, reconcile and retest the source first, then claim and deliver the returned source_branch and source_revision."}
			fields["source_message_id"] = map[string]any{"type": "string", "description": "Supplied by the active turn."}
			fields["kind"] = map[string]any{"type": "string", "enum": scionIssueKinds}
			fields["owner_id"] = map[string]any{"type": "string", "description": "Active room Agent to assign, never a human Scion username. Required for assign, optional when creating a repository task without a flow. For human assignees use room_scion_people and native issue_update via room_scion_call. Omit for epics."}
			fields["restart"] = map[string]any{"type": "boolean", "description": "For assign only. Set true to restart with the same Agent. Changing the active worker automatically stops the old turn, releases its claim and sends both topic notices. Use content for the next action."}
			fields["parent"] = map[string]any{"type": "integer", "minimum": 1}
			fields["mention_ids"] = map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "uniqueItems": true}
			fields["reply_to_comment_id"] = map[string]any{"type": "integer", "minimum": 1, "description": "Quote an issue comment or reply to the root comment of a review thread."}
			fields["blocked_by"] = map[string]any{"type": "array", "items": map[string]any{"type": "integer", "minimum": 1}, "uniqueItems": true}
			fields["stage"] = map[string]any{"type": "string", "enum": []string{"plan", "impl", "test", "review", "blocked"}}
			fields["flow_stage"] = map[string]any{"type": "string", "description": "Collaboration flow stage id; required when the room has a flow."}
		}
		fields["operation"] = map[string]any{"type": "string", "enum": op.ops}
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
			result, err := h.scionConversation(ctx, id, h.agentPlatformParticipant(agentID), input, op.read)
			if issue, ok := result.(scionIssue); err == nil && input.Operation == "assign" && ok {
				room, _ := h.im.Room(id)
				link := room.ScionIssueLinks[issue.Number]
				hint := "Assignment saved. For new ready work send one message_send with handoff_issue and mention_id."
				if input.Restart || input.SourceID != "" && link.RestartSourceID == input.SourceID {
					hint = "Handoff posted in the task topic. The previous worker received a stop notice if applicable. The next worker must claim before editing. Do not send duplicate notices."
				} else if issue.Claim != nil {
					hint = "The current worker is still active. Only use restart=true for an explicit same-worker restart."
				}
				return struct {
					scionIssue
					Handoff string `json:"handoff_instructions"`
				}{issue, hint}, nil
			}
			if err != nil && !op.read && input.Operation == "create" {
				if room, ok := h.im.Room(id); ok && usesRepositoryScionIssues(room) && h.participantBridgeTargetForRoomMember(h.agentPlatformParticipant(agentID)).matches(room.CoordinatorID) {
					// An RPC failure may follow a successful remote write. Do not
					// retry blindly or expose the upstream error in chat.
					h.scionIssueEvent(room, h.agentPlatformParticipant(agentID), 0, "creation_unconfirmed", input.SourceID+"\x00"+input.Title+"\x00"+input.Path, input.Title, "")
				}
			}
			if err == nil && (input.Operation == "deliver" || input.Operation == "close" && input.CloseReason != "not_planned") {
				if room, ok := h.im.Room(id); ok && room.IsScion() {
					const hint = "If another Agent must continue, first record the result, commit/path and verification in a comment on this issue without mention_ids. Then call message_send with this issue number in handoff_issue, the next Agent in mention_id and the next action in content. A failed message can be retried independently."
					switch value := result.(type) {
					case apitypes.ScionWorkItem:
						return struct {
							apitypes.ScionWorkItem
							Handoff string `json:"handoff_instructions"`
						}{value, hint}, nil
					case scionIssue:
						guidance := hint
						if usesRepositoryScionIssues(room) && value.Kind != "epic" {
							guidance = "Record the result once with comment_kind and revision, without mentions. Inspect each successor and use message_send with handoff_issue and next_issue for each ready owner in the original topic."
							if value.State == "open" {
								guidance = "Record evidence once with comment_kind=delivery and revision=workspace_commit. For this issue, use message_send with handoff_issue and mention_id to notify the coordinator, QA, reviewers or the original developer for revisions. Check each send result and retry only failed notifications. Inspect workspace_review before merging and closing. Wait for closure before starting a different issue."
							}
						}
						return struct {
							scionIssue
							Handoff string `json:"handoff_instructions"`
						}{value, guidance}, nil
					}
				}
			}
			return result, err
		})
	}
}

type conversationLease struct {
	// A remote claim can outlive a failed local write. Retain the validated
	// review number until the claim metadata has been saved.
	claimPending     bool
	reconciledReview int
	stopUnconfirmed  bool
	turnStopped      bool

	inputs         map[int]string
	owner          string
	sourceID       string
	lease          scionLease
	branch         string
	target         string
	targetRevision string
	targetSource   string
	review         int
	submitting     bool // The verified review reached issue_claim_submit.
	createChecked  bool // The expired create was checked against the complete review list on reclaim.
	touched        time.Time
	stage          string
	stageChanges   int
	base           string
	path           string

	workspaceDigest    string
	workspaceChangeID  uuid.UUID
	workspaceChangeset string
}

func (h *Handler) scionConversationRoom(id, actor string, read bool) (apitypes.Room, error) {
	room, ok := h.im.Room(id)
	if !ok || room.ScionRepository == "" || actor == "" || (!read && !room.IsDirect && !room.IsScion()) || room.AutonomousState != nil && room.AutonomousState.Paused {
		return apitypes.Room{}, errors.New("Scion workspace unavailable for this operation")
	}
	member := false
	for _, m := range room.Members {
		if m == actor || h.participantBridgeTargetForRoomMember(actor).matches(m) {
			member = true
			break
		}
	}
	if !member || room.Archived {
		return apitypes.Room{}, errors.New("active room membership required")
	}
	return room, nil
}

func (h *Handler) scionConversation(ctx context.Context, id, actor string, in scionWorkInput, read bool) (any, error) {
	if !read {
		defer h.scionRooms.lock(id)()
	}
	room, err := h.scionConversationRoom(id, actor, read)
	if err != nil {
		return nil, err
	}
	if in.Restart && (read || in.Operation != "assign" || !usesRepositoryScionIssues(room)) {
		return nil, errors.New("restart requires an assignment in a Scion room without a configured flow")
	}
	if in.WorkspaceFiles != nil || in.WorkspaceSubdir != "" {
		if read || !usesRepositoryScionIssues(room) || in.Operation != "deliver" || len(in.WorkspaceFiles) == 0 || in.Path != "" || in.Content != "" || in.Branch != "" || !scionRevision.MatchString(in.Revision) {
			return nil, errors.New("workspace_files requires deliver without a flow. Pass the full source_revision from claim or resume when present, otherwise target_revision. Omit branch, path and content")
		}
	}
	if in.Operation == "cancel" {
		if read || !usesRepositoryScionIssues(room) || in.CloseReason != "" || in.Number < 0 || !in.All && in.Number == 0 {
			return nil, errors.New("cancel requires a Scion collaboration room without a flow, and number or all=true. Omit close_reason")
		}
		return h.cancelScionExecution(ctx, room, actor, in)
	}
	if in.CloseReason != "" || in.All {
		if read || in.Operation != "close" || (in.CloseReason != "completed" && in.CloseReason != "not_planned") {
			return nil, errors.New("close_reason is only valid for close with completed or not_planned")
		}
		if in.CloseReason == "not_planned" {
			return h.cancelScionIssues(ctx, room, actor, in)
		}
		if in.All {
			return nil, errors.New("only an explicit cancellation can close multiple issues")
		}
	}
	if in.Operation != "read" && in.scionReadRange != (scionReadRange{}) {
		return nil, errors.New("start_line, start_column and limit require operation=read")
	}
	if read && in.Operation == "flow" {
		return map[string]any{"flow": h.flowView(room)}, nil
	}
	if !read && in.Operation == "report" && !usesRepositoryScionIssues(room) {
		return h.reportScionDelivery(ctx, room, actor, in)
	}
	if !read && in.Operation == "assign" && !usesRepositoryScionIssues(room) {
		return nil, errors.New("room_scion_work assign requires a Scion room without a configured flow and only assigns room Agents. For human issue assignees in direct chats or Scion rooms, resolve the account with room_scion_people, then use native issue_update through room_scion_call. Do not retry assign in this conversation")
	}
	c, err := h.connectScionAsAgent(ctx, room, actor)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	if !read && in.Operation == "review_comment" {
		return h.commentScionReview(ctx, c, room, actor, in)
	}
	if read {
		switch in.Operation {
		case "repository":
			refs, err := scionBranches(ctx, c)
			if err != nil {
				return nil, err
			}
			branch := in.Branch
			if branch == "" {
				branch = refs.Default
			} else if refs.tip(branch) == "" {
				return nil, errors.New("Scion branch not found in the bound repository")
			}
			return map[string]string{
				"branch": branch, "revision": refs.tip(branch),
				"repository":     room.ScionRepository,
				"url":            scionOrigin + "/" + room.ScionRepository,
				"default_branch": refs.Default,
			}, nil
		case "issues":
			var graph struct {
				Nodes     []scionIssue `json:"nodes"`
				Truncated bool         `json:"truncated"`
			}
			if err = c.Call(ctx, "issue_graph", map[string]any{"all": true}, &graph); err != nil {
				return nil, err
			}
			if in.Scope == "repository" || usesRepositoryScionIssues(room) {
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
			issue, err := scionGet(ctx, c, in.Number)
			if err == nil && usesRepositoryScionIssues(room) {
				decorateRepositoryProgress(room, &issue)
				refreshRepositoryRevision(ctx, c, room, &issue)
			}
			return issue, err
		case "list", "read":
			if in.Revision == "" {
				refs, e := scionBranches(ctx, c)
				if e != nil {
					return nil, e
				}
				in.Revision = refs.tip(refs.Default)
			}
			result, e := browseScionForAgent(ctx, c, in.Operation, in.Revision, in.Path, in.scionReadRange)
			if e != nil {
				return nil, e
			}
			return map[string]any{"revision": in.Revision, "result": result}, nil
		}
		return nil, errors.New("invalid inspection")
	}
	if in.Operation == "create" {
		return h.createScionWork(ctx, c, room, actor, in)
	}
	if usesRepositoryScionIssues(room) {
		return h.repositoryScionWork(ctx, c, room, actor, in)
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

	if item.Kind == "epic" && in.Operation != "comment" {
		if in.Operation != "close" || !h.participantBridgeTargetForRoomMember(actor).matches(room.CoordinatorID) {
			return nil, errors.New("the coordinator closes the epic after its children are accepted")
		}
		return h.closeScionEpic(ctx, c, room, actor, item.Number)
	}
	if item.Stage != "" && in.Operation == "close" {
		return nil, errors.New("the flow closes accepted stages automatically")
	}
	stage := room.Flow.Stage(item.Stage)
	if stage != nil && stage.Status == apitypes.FlowStatusWaiting {
		switch in.Operation {
		case "claim", "progress", "deliver", "merge_review":
			return nil, fmt.Errorf("stage %q is waiting for accepted prerequisites", stage.ID)
		}
	}
	if in.Operation == "open_review" || in.Operation == "merge_review" || in.Operation == "review_status" {
		if room.Flow != nil && in.Operation != "review_status" {
			if err := checkScionWorkNotCancelled(ctx, c, item.Number); err != nil {
				return nil, err
			}
		}
		return h.scionDeliveryReview(ctx, c, room, actor, item, in.Operation)
	}
	if in.Operation == "claim" {
		if room.IsScion() && room.Flow == nil && h.participantBridgeTargetForRoomMember(actor).matches(room.CoordinatorID) {
			return nil, errors.New("the room coordinator delegates execution; mention the Agent who should claim this issue")
		}
		owner := item.OwnerID
		if stage != nil {
			owner = stage.Owner
		}
		if owner != "" && !h.participantBridgeTargetForRoomMember(actor).matches(owner) {
			return nil, errors.New("this issue is assigned to another member")
		}
	}
	if in.Operation == "comment" {
		return h.commentScionIssue(ctx, c, room, actor, in)
	}
	task := taskcore.Task{ScionIssue: item.Number, ScionBase: item.Base, ScionBranch: item.Branch, ScionPath: item.Path, ScionCommit: item.Commit}
	key := scionKey(id, "issue", item.Number)
	if item.Commit != "" {
		if in.Operation == "close" {
			if err = h.finishScionRoomIssue(ctx, c, room, actor, task); err != nil {
				return nil, err
			}
			return scionGet(ctx, c, item.Number)
		}
		if in.Operation == "deliver" {
			actual, e := scionRead(ctx, c, item.Commit, item.Path)
			if e != nil {
				return nil, e
			}
			if actual == in.Content {
				return h.finishScionDelivery(ctx, c, room, actor, item)
			}
		}
		return nil, errors.New("this issue already has a published delivery")
	}
	value, _ := h.scionRooms.leases.Load(key)
	held, _ := value.(*conversationLease)
	if held == nil && in.Operation == "claim" {
		issue, e := scionGet(ctx, c, item.Number)
		if e != nil {
			return nil, e
		}
		published, content, e := recoverScionPublication(ctx, c, id, item)
		if e != nil {
			return nil, e
		}
		if published != "" && scionPublicationCompleted(issue, item, published) {
			return h.recordScionPublication(ctx, c, room, actor, item, published)
		}
		if issue.State != "open" || issue.Lane != "ready" || issue.Claim != nil {
			return nil, errors.New("issue is not ready for a claim")
		}
		task.ScionCommit = published
		if e = ensureScionBranch(ctx, c, task); e != nil {
			return nil, e
		}
		var response struct{ Claim scionLease }
		name := h.scionRoomAgentID(actor)
		if u, found := h.im.User(actor); !usesScionAgentIdentity(room) && found && u.Name != "" {
			name = u.Name
		}
		if e = c.Call(ctx, "issue_claim", map[string]any{"number": item.Number, "agent_name": name}, &response); e != nil {
			return nil, e
		}
		l := response.Claim
		if l.Number != item.Number || l.Run == "" || l.Fence <= 0 {
			return nil, errors.New("invalid Scion claim")
		}
		l.commit = published
		held = &conversationLease{owner: actor, sourceID: in.SourceID, lease: l, touched: time.Now()}
		h.scionRooms.leases.Store(key, held)
		h.scionIssueEvent(room, actor, item.Number, "claimed", l.Run, issue.Title, "")
		go h.renewConversationLease(room, key, held)
		held.lease.content = content
	}
	if held == nil || held.owner != actor {
		return nil, errors.New("claim the issue before working on it")
	}
	held.touched = time.Now()
	held.sourceID = in.SourceID
	args := held.lease.args()
	switch in.Operation {
	case "claim":
		if held.lease.commit != "" && held.lease.content != "" {
			return h.publishScionConversationDelivery(ctx, c, room, actor, item, task, &held.lease, held.lease.content)
		}
		return item, nil
	case "progress":
		if in.Stage == "" || strings.TrimSpace(in.Progress) == "" {
			return nil, errors.New("stage and progress required")
		}
		args["stage"], args["progress"] = in.Stage, in.Progress
		err = c.Call(ctx, "issue_claim_heartbeat", args, nil)
		if err == nil && in.Stage != held.stage {
			held.stage = in.Stage
			held.stageChanges++
			h.scionIssueEvent(room, actor, item.Number, in.Stage, fmt.Sprintf("%s/%d", held.lease.Run, held.stageChanges), "", "")
		}
	case "release":
		err = c.Call(ctx, "issue_claim_release", args, nil)
		if err == nil {
			h.scionIssueEvent(room, actor, item.Number, "released", held.lease.Run, "", "")
			h.scionRooms.leases.Delete(key)
		}
	case "deliver":
		return h.publishScionConversationDelivery(ctx, c, room, actor, item, task, &held.lease, in.Content)
	default:
		return nil, errors.New("unsupported workspace operation")
	}
	if err != nil {
		return nil, err
	}
	return item, nil
}

func (h *Handler) commentScionIssue(ctx context.Context, c scionClient, room apitypes.Room, actor string, in scionWorkInput) (scionComment, error) {
	body := strings.TrimSpace(in.Body)
	if body == "" {
		return scionComment{}, errors.New("provide an issue comment")
	}
	targets, err := h.scionCommentTargets(room, h.im.ResolveUserID(actor), in.MentionIDs)
	if err != nil {
		return scionComment{}, err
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
	issue, err := scionGet(ctx, c, in.Number)
	if err != nil {
		return scionComment{}, err
	}
	body, err = scionQuotedReply(body, in.ReplyTo, issue.Comments)
	if err != nil {
		return scionComment{}, err
	}
	// Discussion remains free-form. Delivery evidence and verdicts have an
	// explicit identity that survives rewording, concurrent turns and restart.
	marker := ""
	if in.CommentKind != "" {
		if !usesRepositoryScionIssues(room) || len(targets) != 0 || in.ReplyTo != 0 ||
			(in.CommentKind != "delivery" && in.CommentKind != "accepted" && in.CommentKind != "changes_requested") {
			return scionComment{}, errors.New("record one repository delivery or verdict without mentions or quotes")
		}
		revision, err := repositoryDeliveryRevision(ctx, c, room, issue)
		if err != nil {
			return scionComment{}, err
		}
		if revision == "" || revision != in.Revision {
			return scionComment{}, errors.New("inspect the issue and supply its confirmed workspace_commit or updated review head as revision")
		}
		key := scionKey(h.im.ResolveUserID(actor), in.CommentKind+"/"+in.Revision, in.Number)
		marker = "\n\n<!-- " + key + " -->"
		body += marker
	}
	for _, comment := range issue.Comments {
		if (comment.Body == body || marker != "" && strings.HasSuffix(comment.Body, marker)) && (!delegated || comment.Author == session.identity.Subject) {
			comment.ReplyTo = in.ReplyTo
			comment.NoticeFailed = h.sendScionCommentNotice(room, h.im.ResolveUserID(actor), in.Number, comment, targets) != nil
			return comment, nil
		}
	}
	posted, err := scionPostComment(ctx, c, in.Number, body)
	if err != nil {
		return scionComment{}, err
	}
	posted.ReplyTo = in.ReplyTo
	posted.NoticeFailed = h.sendScionCommentNotice(room, h.im.ResolveUserID(actor), in.Number, posted, targets) != nil
	return posted, nil
}

// The checkpoint is durable before closing. A retry can finish the same issue
// after a restart without a lease or another commit.
func (h *Handler) finishScionDelivery(ctx context.Context, c scionClient, room apitypes.Room, actor string, item apitypes.ScionWorkItem) (apitypes.ScionWorkItem, error) {
	if !item.PendingClose {
		return item, nil
	}
	if err := h.finishScionRoomIssue(ctx, c, room, actor, taskcore.Task{ScionIssue: item.Number, ScionCommit: item.Commit}); err != nil {
		return item, err
	}
	item.PendingClose = false
	return item, h.im.RecordScionWork(room.ID, room.ScionRepository, item)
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
		if held.turnStopped || held.lease.finished && held.stopUnconfirmed {
			unlock()
			return
		}
		live, ok := h.im.Room(room.ID)
		active := ok && live.ScionRepository == room.ScionRepository && !live.Archived && (live.AutonomousState == nil || !live.AutonomousState.Paused)
		ttl := 30 * time.Minute
		member := false
		for _, id := range live.Members {
			if h.participantBridgeTargetForRoomMember(held.owner).matches(id) {
				member = true
			}
		}
		if task := live.ScionRemoteTasks[held.lease.Number]; task.Active() && task.MemberID == held.owner {
			member = remoteMember(live, held.owner).ID != ""
			ttl = time.Hour
		}
		active = active && member && !held.lease.finished && time.Since(held.touched) < ttl
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		c, err := h.connectScionExecutor(ctx, room, held.owner)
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

// prepareFlowStage enforces stage ownership and order. Approval and automatic
// delivery close their own issues. A dependent never closes a prerequisite.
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
	if stage.Status == apitypes.FlowStatusWaiting {
		return nil, fmt.Errorf("stage %q is waiting for accepted prerequisites", stage.ID)
	}
	for _, dep := range stage.DependsOn {
		number := byID[dep].Issue
		issue, err := scionGet(ctx, c, number)
		if err != nil {
			return nil, err
		}
		if issue.State != "closed" || issue.Reason != "completed" {
			return nil, fmt.Errorf("stage %q is waiting for prerequisite issue #%d", stage.ID, number)
		}
		if !slices.Contains(in.Blockers, number) {
			in.Blockers = append(in.Blockers, number)
		}
	}
	for _, w := range room.ScionWork {
		if w.Stage == stage.ID {
			if w.Path == in.Path {
				return &w, nil
			}
			return nil, fmt.Errorf("stage %q already has an issue", stage.ID)
		}
	}
	return nil, nil
}
