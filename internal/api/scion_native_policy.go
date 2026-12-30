package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/im"
)

// The room owns renewal and fencing credentials. Never return a live issue
// lease to the model or mutate it behind the renewal loop.
func managedScionLease(name string) bool {
	switch name {
	case "issue_claim", "issue_claim_next", "issue_claim_resume", "issue_claim_heartbeat",
		"issue_claim_submit", "issue_claim_complete", "issue_claim_release", "issue_claim_release_submission":
		return true
	}
	return false
}

// Inspect only fields relevant to local invariants. Forward the original JSON,
// including server-specific fields, through the same session after this check.
func (h *Handler) checkScionNativeWrite(ctx context.Context, c scionClient, room apitypes.Room, in scionMCPRequest) error {
	if managedScionLease(in.name) {
		return errors.New("use room_scion_work for tracked claims and submissions")
	}
	switch in.name {
	case "issue_update":
		var change struct {
			State       string
			CloseReason string `json:"close_reason"`
		}
		if json.Unmarshal(in.arguments, &change) != nil || strings.EqualFold(strings.TrimSpace(change.State), "closed") || change.CloseReason != "" {
			return errors.New("use room_scion_work close so the room can verify acceptance or the human cancellation request")
		}
	case "edit_file", "commit", "land":
		var write struct {
			Branch string
			Land   *bool
			DryRun bool `json:"dry_run"`
		}
		if err := json.Unmarshal(in.arguments, &write); err != nil {
			return errors.New("invalid Scion publication arguments")
		}
		// edit_file publishes by default, whereas commit creates an unlanded changeset.
		publish := in.name == "edit_file"
		if write.Land != nil {
			publish = *write.Land
		}
		if in.name == "land" {
			publish = !write.DryRun
		}
		if !publish {
			return nil
		}
		if strings.TrimSpace(write.Branch) == "" {
			return errors.New("specify a task branch before publishing. Use land=false to create an unpublished change")
		}
		refs, err := scionBranches(ctx, c)
		if err != nil {
			return err
		}
		if refs.Default == "" || strings.TrimSpace(write.Branch) == refs.Default {
			return errors.New("publish to a task branch and use a review for the default branch")
		}
	case "review_push", "review_land", "review_auto_merge":
		var args struct {
			Number       int
			ExpectedHead string `json:"expected_head"`
		}
		if json.Unmarshal(in.arguments, &args) != nil || args.Number < 1 {
			return errors.New("provide a review number")
		}
		for n, link := range room.ScionIssueLinks {
			if link.Review == args.Number {
				return fmt.Errorf("review belongs to tracked issue #%d. Use room_scion_work with that number for guarded updates or merge_review", n)
			}
		}
		for _, item := range room.ScionWork {
			if item.Review == args.Number {
				return errors.New("follow the configured delivery and approval steps for this review")
			}
		}
		if in.name == "review_auto_merge" {
			return nil
		}
		if !scionRevision.MatchString(args.ExpectedHead) {
			return errors.New("inspect review_get and provide its full expected_head")
		}
		if in.name == "review_land" && h.im.ScionFlowApprovalPending(room.ScionRepository, 0, args.ExpectedHead) {
			return errors.New("human approval is pending")
		}
	}
	return nil
}

// Issue and review numbers are independent. Only guard a collision in
// the current turn. Unrelated past reviews never reserve an issue number.
func checkScionCommentTarget(room apitypes.Room, source, sender string, number int) error {
	if !room.IsScion() || source == "" || number <= 0 {
		return nil
	}
	id := fmt.Sprint(number)
	label := "#" + id
	review := false
	for i := len(room.Messages) - 1; i >= 0; i-- {
		m := room.Messages[i]
		if m.ID != source && m.SenderID != sender {
			continue
		}
		// A handoff can name both an issue and a review. In a downstream
		// handoff the review belongs to the prerequisite, not the new task.
		if im.IsScionHandoff(m) {
			if im.ScionHandoffIssue(m) == number {
				return nil
			}
			if m.Metadata["prerequisite"] == nil && fmt.Sprint(m.Metadata["review_number"]) == id {
				review = true
			}
		}
		if m.ID == source {
			if im.ScionIssueNoticeNumber(m) == number {
				return nil
			}
			for _, ref := range scionReferencesForTurn(m.Content) {
				if ref["id"] != id || scionIdentityRepoKey(ref["repository"]) != scionIdentityRepoKey(room.ScionRepository) {
					continue
				}
				if ref["type"] == "issue" {
					return nil
				}
				review = review || ref["type"] == "review"
			}
			if review || im.ScionReviewNoticeNumber(m) == number {
				return fmt.Errorf("this turn addresses Review %s, not Issue %s. Do not post a status report to the same-number issue. Reply to the requester directly or use review_comment if requested", label, label)
			}
			break
		}
		if m.Event == nil || m.Event.Title != label {
			continue
		}
		if m.Event.Key == "scion_issue_changed" {
			return nil
		}
		review = review || m.Event.Key == "scion_review_changed"
	}
	return nil
}
