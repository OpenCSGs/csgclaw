package api

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"csgclaw/internal/apitypes"
)

type scionDeliveryReview struct {
	SourceBranch string                `json:"source_branch,omitempty"`
	SourceRepo   string                `json:"source_repo,omitempty"`
	Revisions    []scionReviewRevision `json:"revisions,omitempty"`
	Number       int                   `json:"number"`
	State        string                `json:"state"`
	Head         string                `json:"head"`
	Target       string                `json:"target"`
	Landed       string                `json:"landed,omitempty"`
	URL          string                `json:"url"`
	Checks       string                `json:"checks_state,omitempty"`
	Readiness    map[string]any        `json:"readiness,omitempty"`
	Queued       bool                  `json:"queued,omitempty"`
}

type scionReviewRevision struct {
	Revision int    `json:"revision"`
	Head     string `json:"head"`
}

func (h *Handler) scionDeliveryReview(ctx context.Context, c scionClient, room apitypes.Room, actor string, item apitypes.ScionWorkItem, op string) (scionDeliveryReview, error) {
	var review scionDeliveryReview
	if !room.IsScion() || !scionRevision.MatchString(item.Commit) {
		return review, errors.New("a published Scion room delivery is required")
	}
	key := scionKey(room.ID, item.Commit, item.Number)
	if item.Review == 0 {
		if op != "open_review" {
			return review, errors.New("open a review for this delivery first")
		}
		refs, err := scionBranches(ctx, c)
		if err != nil {
			return review, err
		}
		if refs.Default == "" || refs.Default == item.Branch || refs.tip(item.Branch) != item.Commit {
			return review, errors.New("verify the delivery branch and target before opening a review")
		}
		issue, err := scionGet(ctx, c, item.Number)
		if err != nil {
			return review, err
		}
		err = c.Call(ctx, "review_create", map[string]any{"head": item.Commit, "source_branch": item.Branch, "target": refs.Default, "title": issue.Title, "description": fmt.Sprintf("Refs #%d\n\n%s", item.Number, item.Path), "request_id": key}, &review)
		if err != nil {
			return review, err
		}
		if review.Number <= 0 || review.Head != item.Commit || review.Target != refs.Default {
			return review, errors.New("Scion returned an unexpected review")
		}
		item.Review, item.ReviewTarget = review.Number, review.Target
		if err = h.im.RecordScionWork(room.ID, room.ScionRepository, item); err != nil {
			return review, err
		}
	}
	read := func() (scionDeliveryReview, error) {
		var current scionDeliveryReview
		err := c.Call(ctx, "review_get", map[string]any{"number": item.Review}, &current)
		current.URL = fmt.Sprintf("%s/%s/reviews/%d", scionOrigin, strings.TrimPrefix(room.ScionRepository, "user/"), item.Review)
		if err == nil && (current.Number != item.Review || current.Head != item.Commit || current.Target != item.ReviewTarget) {
			err = errors.New("the review no longer matches the verified delivery")
		}
		return current, err
	}
	review, err := read()
	if err != nil || op != "merge_review" || review.State == "landed" {
		return review, err
	}
	if review.State != "open" {
		return review, errors.New("the delivery review is closed")
	}
	if h.im.ScionFlowApprovalPending(room.ScionRepository, item.Number, review.Head) {
		return review, errors.New("the flow stage is awaiting human approval")
	}
	if _, delegated := c.(scionAgentSession); delegated {
		if err = h.upgradeLegacyScionGrant(ctx, room, actor); err != nil {
			return review, err
		}
	}
	var landed struct{ Queued bool }
	err = c.Call(ctx, "review_land", map[string]any{"number": item.Review, "expected_head": item.Commit, "delete_branch": false, "request_id": "land-" + key}, &landed)
	if err != nil {
		return review, fmt.Errorf("review #%d (%s): %w", review.Number, review.URL, err)
	}
	review, err = read()
	review.Queued = landed.Queued && review.State != "landed"
	return review, err
}

func (h *Handler) reportScionDelivery(ctx context.Context, room apitypes.Room, actor string, in scionWorkInput) (any, error) {
	if !room.IsScion() || !h.participantBridgeTargetForRoomMember(actor).matches(room.CoordinatorID) {
		return nil, errors.New("the room coordinator reports the outcome")
	}
	var item apitypes.ScionWorkItem
	for _, w := range room.ScionWork {
		if w.Number == in.Number {
			item = w
			break
		}
	}
	if item.Number == 0 || item.Kind == "epic" {
		return nil, errors.New("provide an issue from this room's task")
	}
	if in.Outcome == "" || in.Outcome == "merged" {
		c, err := h.connectScionAsAgent(ctx, room, actor)
		if err != nil {
			return nil, err
		}
		defer c.Close()
		for _, w := range room.ScionWork {
			if w.Kind == "epic" || (w.Number != item.Number && (item.ThreadRootID == "" || w.ThreadRootID != item.ThreadRootID)) {
				continue
			}
			if w.Commit == "" || w.Review == 0 {
				return nil, fmt.Errorf("issue #%d has no reviewed delivery; report needs_attention if blocked", w.Number)
			}
			review, err := h.scionDeliveryReview(ctx, c, room, actor, w, "review_status")
			if err != nil {
				return nil, err
			}
			if review.State != "landed" {
				return nil, fmt.Errorf("issue #%d review is %s: %s", w.Number, review.State, review.URL)
			}
		}
	} else if in.Outcome != "needs_attention" && in.Outcome != "branch_only" {
		return nil, errors.New("invalid report outcome")
	}
	return h.im.ReportScionResult(room.ID, actor, item.ThreadRootID, in.SourceID, in.Outcome == "needs_attention", in.Body)
}
