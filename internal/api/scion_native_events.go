package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/im"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Observe confirmed writes from the bound session. Publishing a room event
// never requires an issue link or another write to Scion.
func (h *Handler) observeScionNative(ctx context.Context, session scionSession, room apitypes.Room, actor string, in scionMCPRequest, result *mcp.CallToolResult, targets []im.User) error {
	if in.name == "issue_update" {
		if err := in.verifyAssignees(ctx, session); err != nil {
			return err
		}
	}
	switch in.name {
	case "issue_comment", "review_comment":
		var input struct{ Number int }
		var comment scionComment
		raw, err := json.Marshal(result.StructuredContent)
		if err == nil && json.Unmarshal(in.arguments, &input) == nil && input.Number > 0 && json.Unmarshal(raw, &comment) == nil && comment.ID > 0 {
			if err := h.recordScionComment(room, h.im.ResolveUserID(actor), input.Number, comment, targets, in.name == "review_comment"); err == nil {
				return nil
			}
		}
		slog.Warn("could not record Scion comment event", "room", room.ID, "number", input.Number, "comment", comment.ID)
		if len(targets) > 0 {
			return fmt.Errorf("Scion accepted the comment on #%d but room notification is unconfirmed. Inspect the thread before taking further action. Do not repost the comment", input.Number)
		}
	case "issue_create", "issue_update":
		var issue scionIssue
		raw, err := json.Marshal(result.StructuredContent)
		if !room.IsScion() || err != nil || json.Unmarshal(raw, &issue) != nil || issue.Number <= 0 || issue.State == "" || (issue.Repository != "" && scionIdentityRepoKey(issue.Repository) != scionIdentityRepoKey(room.ScionRepository)) {
			return nil
		}
		if in.name == "issue_update" {
			if issue.Updated > 0 {
				h.scionIssueEvent(room, actor, issue.Number, "updated", strconv.FormatInt(issue.Updated, 10), issue.Title, "")
			}
			return nil
		}
		h.scionIssueEvent(room, actor, issue.Number, "created", "", issue.Title, "")
		if usesRepositoryScionIssues(room) && in.sourceID != "" && issue.Parent > 0 && issue.State == "open" && issue.Repository != "" && h.participantBridgeTargetForRoomMember(actor).matches(room.CoordinatorID) {
			if err := h.im.LinkScionIssue(room.ID, issue.Number, in.sourceID, 0); err != nil {
				slog.Warn("could not link created Scion issue", "room", room.ID, "number", issue.Number)
			}
		}
	case "review_create", "review_push", "review_land", "review_request":
		if room.IsScion() {
			h.recordNativeReview(ctx, session, room, actor, in.name, result.StructuredContent)
		}
	}
	return nil
}

type nativeReviewEvent struct {
	Number, Revision   int
	Head, State, Title string
	Reviewers          []string `json:"requested_reviewers"`
}

// Some mutations return only the review number or a landing receipt.
// When necessary read back the review before reporting an updated state.
func (h *Handler) recordNativeReview(ctx context.Context, session scionSession, room apitypes.Room, actor, operation string, value any) {
	var r nativeReviewEvent
	raw, err := json.Marshal(value)
	if err != nil || json.Unmarshal(raw, &r) != nil || r.Number <= 0 {
		return
	}
	if r.Head == "" || operation == "review_request" && len(r.Reviewers) == 0 {
		var current nativeReviewEvent
		if err := session.Call(ctx, "review_get", map[string]any{"number": r.Number}, &current); err != nil || current.Number != r.Number {
			return
		}
		r = current
	}
	if !scionRevision.MatchString(r.Head) {
		return
	}
	action := map[string]string{"review_create": "created", "review_push": "updated", "review_request": "requested", "review_land": "landed"}[operation]
	if operation == "review_land" && r.State != "landed" || operation == "review_request" && len(r.Reviewers) == 0 {
		return
	}
	actor = h.im.ResolveUserID(actor)
	label := fmt.Sprintf("#%d", r.Number)
	version := fmt.Sprintf("review/%s/%s/%d", action, r.Head, r.Revision)
	if operation == "review_request" {
		slices.Sort(r.Reviewers)
		version += fmt.Sprint(r.Reviewers)
	}
	_, err = h.im.DeliverEvent(im.DeliverEventRequest{
		RoomID: room.ID, SenderID: actor, MessageID: scionKey(room.ID, version, r.Number), Content: label + " · " + action,
		Event:    &im.EventPayload{Key: "scion_review_changed", ActorID: actor, Title: label},
		Metadata: map[string]any{"scion_action": action, "review_title": r.Title, "revision": r.Head, "review_revision": r.Revision},
	})
	if err != nil {
		slog.Warn("could not record Scion review event", "room", room.ID, "number", r.Number, "action", action)
	}
}

// Native issue_update replaces the whole assignee list. Verify the persisted
// result independently: a successful RPC alone must not become a success report.
func (in scionMCPRequest) verifyAssignees(ctx context.Context, session scionSession) error {
	var args map[string]json.RawMessage
	if json.Unmarshal(in.arguments, &args) != nil {
		return errors.New("invalid Scion issue update arguments")
	}
	raw, changed := args["assignees"]
	if !changed {
		return nil
	}
	const unconfirmed = "Scion issue_update was accepted but the requested assignees were not confirmed. Inspect issue_get before retrying; do not repeat the write blindly"
	var expected []string
	if json.Unmarshal(raw, &expected) != nil {
		return errors.New(unconfirmed)
	}
	read := map[string]json.RawMessage{"number": args["number"]}
	if org, ok := args["org"]; ok {
		read["org"] = org
	}
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "issue_get", Arguments: read})
	if err != nil || result == nil || result.IsError {
		return errors.New(unconfirmed)
	}
	data, err := json.Marshal(result.StructuredContent)
	var actual struct {
		Assignees *[]string `json:"assignees"`
	}
	if err != nil || json.Unmarshal(data, &actual) != nil || actual.Assignees == nil {
		return errors.New(unconfirmed)
	}
	// Order is irrelevant; adding/removing people must preserve every other
	// assignee in the list the caller constructed from the current issue.
	want, got := slices.Clone(expected), slices.Clone(*actual.Assignees)
	slices.Sort(want)
	slices.Sort(got)
	if !slices.Equal(slices.Compact(want), slices.Compact(got)) {
		return errors.New(unconfirmed)
	}
	return nil
}
