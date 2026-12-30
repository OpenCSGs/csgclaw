package api

import (
	"cmp"
	"context"
	"errors"

	"strings"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/scion/publication"
)

// A checkpoint is a recoverable work in progress. It neither freezes the
// final publication nor creates the receipt used for acceptance.
func (h *Handler) checkpointScionVersion(ctx context.Context, c scionClient, room apitypes.Room, issue scionIssue, held *conversationLease, in scionWorkInput) (scionIssue, error) {
	v := publication.Version{Branch: in.Branch, Head: in.Revision, Target: held.target}
	if held.lease.commit != "" || room.ScionIssueLinks[issue.Number].PendingReview.Head != "" {
		return issue, errors.New("finish the outstanding publication before recording another checkpoint")
	}
	if held.branch != "" && held.branch != v.Branch {
		return issue, errors.New("use the current review branch")
	}
	refs, err := scionBranches(ctx, c)
	if err != nil {
		return issue, err
	}
	if err = v.Published(refs); err != nil {
		return issue, err
	}
	stage := cmp.Or(in.Stage, "impl")
	progress := cmp.Or(strings.TrimSpace(in.Progress), "Published work in progress")
	match := func(i scionIssue) bool {
		p := latestScionProgress(i)
		return i.Claim != nil && p.Created > 0 && p.Branch == v.Branch && p.Commit == v.Head && p.Stage == stage && p.Agent == i.Claim.Agent && p.Summary == progress
	}
	if !match(issue) {
		args := held.lease.args()
		args["branch"], args["commit"], args["stage"], args["progress"] = v.Branch, v.Head, stage, progress
		writeErr := c.Call(ctx, "issue_claim_heartbeat", args, nil)
		current, readErr := scionGet(ctx, c, issue.Number)
		if readErr != nil || !match(current) {
			return issue, errors.Join(errors.New("checkpoint not confirmed. Inspect the issue before retrying"), writeErr, readErr)
		}
		issue = current
	}
	held.checkoutBranch, held.published = v.Branch, v.Head
	held.describeRepositoryClaim(&issue, room.ScionRepository)
	return issue, nil
}
