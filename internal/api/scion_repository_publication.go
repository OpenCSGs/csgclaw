package api

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/roomtask"
	"csgclaw/internal/taskcore"
)

func (h *Handler) matchesScionDelivery(ctx context.Context, c scionClient, room apitypes.Room, actor string, issue scionIssue, checkpoint scionProgress, in scionWorkInput) (bool, error) {
	if len(in.WorkspaceFiles) != 0 {
		if checkpoint.Agent != h.scionRoomAgentID(actor) {
			return false, errors.New("only the submitter can retry a workspace_files delivery")
		}
		files, err := readScionWorkspaceFiles(room, issue, in)
		if err != nil {
			return false, err
		}
		defer files.close()
		if err := verifyScionPublication(ctx, c, checkpoint.Commit, in.Revision, checkpoint.Branch, scionWorkspaceTrailer(files.digest)); err != nil {
			return false, err
		}
		if err := verifyScionWorkspaceFiles(ctx, c, checkpoint.Commit, files); err != nil {
			return false, err
		}
		return true, nil
	}
	if in.Content != "" {
		path, err := repositoryScionDeliveryPath(issue, in.Path)
		if err != nil {
			return false, err
		}
		actual, err := scionRead(ctx, c, checkpoint.Commit, path)
		return actual == in.Content, err
	}
	return in.Revision == checkpoint.Commit && in.Branch == checkpoint.Branch, nil
}

func (h *Handler) deliverRepositoryScionIssue(ctx context.Context, c scionClient, room apitypes.Room, issue scionIssue, held *conversationLease, in scionWorkInput) (string, error) {
	inputs, err := repositoryInputVersions(ctx, c, room, issue)
	if err != nil {
		return "", err
	}
	if !maps.Equal(held.inputs, inputs) {
		return "", errors.New("prerequisite versions changed; release, reclaim and review the latest revisions before delivery")
	}
	lease := &held.lease
	if pending := room.ScionIssueLinks[issue.Number].PendingReview; pending.Head != "" && held.path == "" && held.workspaceDigest == "" {
		checkpoint := latestScionProgress(issue)
		if pending.CheckpointCandidate != "" && matchesScionPendingCheckpoint(checkpoint, pending) && checkpoint.Commit != pending.Head {
			// The previous checkpoint is still live. Retry only the pinned candidate.
			checkpoint.Commit = pending.Head
		}
		if checkpoint.Branch != pending.Branch || checkpoint.Commit != pending.Head || held.branch != pending.Branch {
			return "", errors.New("the pending review checkpoint changed after reclaim")
		}
		if held.createChecked && lease.commit != pending.Head {
			// The old checkpoint remains durable until the successor has a
			// checkpoint of its own. Only accept the exact tip tested at claim.
			if in.Branch != held.branch || in.Revision != lease.commit || in.Content != "" || len(in.WorkspaceFiles) != 0 {
				return "", errors.New("deliver the reconciled source_branch and source_revision returned by claim")
			}
			checkpoint.Commit = lease.commit
		} else if lease.commit != pending.Head {
			return "", errors.New("the pending publication changed after reclaim")
		}
		// A fresh claim returns the published tip. The workspace trailer must
		// still be checked against the parent used for the original commit.
		if len(in.WorkspaceFiles) != 0 && in.Revision == pending.Head {
			// Older links used the previous review head or the claim target.
			in.Revision = cmp.Or(pending.WorkspaceBase, pending.ExpectedHead, room.ScionIssueLinks[issue.Number].TargetRevision)
		}
		same, err := h.matchesScionDelivery(ctx, c, room, held.owner, issue, checkpoint, in)
		if err != nil {
			return "", err
		}
		if !same {
			return "", errors.New("retry the pending review with the source_branch and source_revision returned by claim")
		}
		in.Content, in.WorkspaceFiles = "", nil
		in.Branch, in.Revision = checkpoint.Branch, checkpoint.Commit
	}
	refs, err := scionBranches(ctx, c)
	if err != nil {
		return "", err
	}
	target := held.target
	if in.Target != "" {
		if target != "" && target != in.Target {
			return "", errors.New("retry this delivery with its original target branch")
		}
		target = in.Target
	}
	if target == "" {
		target = room.ScionIssueLinks[issue.Number].TargetBranch
	}
	if target == "" {
		target = refs.Default
	}
	if target == "" || refs.Tip(target) == "" {
		return "", errors.New("the selected target branch does not exist or cannot be read")
	}
	if in.Branch == target {
		return "", errors.New("the delivery source must be a different branch from the review target")
	}
	pendingReview := false
	if held.review > 0 {
		candidate := lease.commit
		if in.Content == "" && len(in.WorkspaceFiles) == 0 {
			if in.Branch != held.branch || in.Revision != refs.Tip(held.branch) {
				return "", errors.New("resumed delivery must use the current head of its existing review branch")
			}
			candidate = in.Revision
		}
		review, err := readScionDeliveryReview(ctx, c, room.ScionRepository, held, candidate)
		if err != nil {
			return "", err
		}
		pendingReview = held.submitting && review.Head == lease.commit && refs.Tip(held.branch) == lease.commit
	}
	if held.targetRevision == "" {
		held.targetRevision = refs.Tip(target)
	} else if refs.Tip(target) != held.targetRevision && !pendingReview {
		return "", fmt.Errorf("target branch %q advanced since claim. Reconcile and retest before refreshing the pinned revision", target)
	}
	held.target = target
	if len(in.WorkspaceFiles) != 0 {
		if err := h.publishScionWorkspaceFiles(ctx, c, room, issue, held, refs, in); err != nil {
			return "", err
		}
		in.Branch, in.Revision = held.branch, lease.commit
		refs, err = scionBranches(ctx, c)
		if err != nil {
			return "", err
		}
		if refs.Tip(held.target) != held.targetRevision && !pendingReview {
			return "", fmt.Errorf("target branch %q advanced during delivery. Reconcile its latest revision and retest before retrying", held.target)
		}
	} else if held.workspaceDigest != "" && !lease.checkpointed {
		return "", errors.New("retry with the original workspace_files and base revision to verify the publication")
	}
	if in.Content == "" {
		if held.path != "" || in.Branch == "" || !scionRevision.MatchString(in.Revision) || refs.Tip(in.Branch) != in.Revision {
			return "", errors.New("provide the verified branch and its current commit for this delivery")
		}
		if !pendingReview {
			if err := verifyScionTargetBase(ctx, c, refs.Tip(held.target), in.Revision); err != nil {
				return "", err
			}
		}
		if lease.commit != "" && (lease.commit != in.Revision || held.branch != in.Branch) {
			return "", errors.New("retry this delivery with its original commit")
		}
		lease.commit, held.branch = in.Revision, in.Branch
		progress := cmp.Or(strings.TrimSpace(in.Progress), "Delivery ready for review")
		if err := h.checkpointRepositoryDelivery(ctx, c, room, issue, held, "review", progress); err != nil {
			return "", err
		}
		return lease.commit, nil
	}
	if strings.TrimSpace(in.Content) == "" || in.Branch != "" || in.Revision != "" {
		return "", errors.New("provide text content or a verified branch and commit")
	}
	path, err := repositoryScionDeliveryPath(issue, in.Path)
	if err != nil {
		return "", err
	}
	if held.path != "" && held.path != path || held.path == "" && lease.commit != "" {
		return "", errors.New("retry this delivery with its original file")
	}
	publicationScope := room.ScionRepository + "/" + lease.Run
	item := apitypes.ScionWorkItem{Number: issue.Number, Path: path, Base: held.base}
	if item.Base == "" {
		item.Base = held.targetRevision
	}
	key := scionPublicationKey(publicationScope, item)
	item.Branch = "task/" + key[:28]
	if held.review > 0 && held.branch != "" {
		item.Branch = held.branch
	}
	if lease.content != "" && lease.content != in.Content {
		return "", errors.New("retry this delivery with the original file content")
	}
	if lease.commit == "" && lease.content != "" {
		item.PublicationDigest = scionContentDigest(in.Content)
		if held.review > 0 {
			// The review pins the source branch, which need not be a managed task branch.
			lease.commit, _, err = recoverScionPublicationTip(ctx, c, publicationScope, item, refs.Tip(held.branch))
		} else {
			lease.commit, _, err = recoverScionPublication(ctx, c, publicationScope, item)
		}
		if err != nil {
			return "", err
		}
	}
	task := taskcore.Task{ScionIssue: issue.Number, ScionPath: path, ScionBase: item.Base, ScionBranch: item.Branch, ScionCommit: lease.commit}
	if held.review > 0 {
		if err := verifyResumedScionBranch(refs, item.Branch, held.target, held.base, lease.commit); err != nil {
			return "", err
		}
	} else if err := ensureScionBranch(ctx, c, task); err != nil {
		return "", err
	}
	held.branch, held.base, held.path = item.Branch, item.Base, path
	if err := c.Call(ctx, "issue_claim_heartbeat", lease.args(), nil); err != nil {
		return "", err
	}
	if lease.commit == "" {
		if err := verifyScionCommitBase(ctx, c, held); err != nil {
			return "", err
		}
	}
	if err := writeScionFile(ctx, c, lease, task, key, in.Content, held.base); err != nil {
		return "", err
	}
	if !lease.checkpointed {
		if err := verifyScionPublicationRefs(ctx, c, held); err != nil {
			return "", err
		}
		if err := h.checkpointRepositoryDelivery(ctx, c, room, issue, held, "impl", scionDeliveryProgress(path)); err != nil {
			return "", err
		}
	}
	return lease.commit, nil
}

// Re-read both refs after the lease heartbeat, immediately before a local write.
func verifyScionCommitBase(ctx context.Context, c scionClient, held *conversationLease) error {
	refs, err := scionBranches(ctx, c)
	if err != nil {
		return err
	}
	if refs.Tip(held.target) != held.targetRevision {
		return fmt.Errorf("target branch %q advanced before publication. Reconcile its latest revision and retest", held.target)
	}
	return verifyResumedScionBranch(refs, held.branch, held.target, held.base, "")
}

func verifyResumedScionBranch(refs scionRefs, branch, target, base, commit string) error {
	if refs.Default == "" || branch == refs.Default {
		return errors.New("local publication requires a non-default review branch. Deliver the verified published branch and revision instead")
	}
	tip := refs.Tip(branch)
	if branch == "" || branch == target || tip == "" || tip != base && (commit == "" || tip != commit) {
		return fmt.Errorf("resumed review branch %q changed or points at its target. Inspect the live review and branch before publishing", branch)
	}
	return nil
}

func repositoryScionDeliveryPath(issue scionIssue, path string) (string, error) {
	path = strings.TrimSpace(path)
	// Older issues can supply a default for single-file deliveries. Scion
	// scope_paths describe scheduling overlap, not a delivery allowlist.
	if path == "" && len(issue.Paths) == 1 {
		path = issue.Paths[0]
	}
	if path == "" || path != ".gitignore" && checkScionPlan([]roomtask.PlanItem{{ScionPath: path}}, "") != nil {
		return "", errors.New("choose a visible repository-relative file path")
	}
	return path, nil
}

func repositoryScionCheckpoint(issue scionIssue) scionProgress {
	if !scionDeliveryConfirmed(issue) {
		return scionProgress{}
	}
	return latestScionProgress(issue)
}

func latestScionProgress(issue scionIssue) scionProgress {
	var checkpoint scionProgress
	for _, progress := range issue.Progress {
		if scionRevision.MatchString(progress.Commit) && progress.Branch != "" && (checkpoint.Commit == "" || progress.Created > checkpoint.Created) {
			checkpoint = progress
		}
	}
	return checkpoint
}
