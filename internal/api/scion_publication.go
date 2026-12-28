package api

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strings"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/taskcore"
)

func scionPublicationKey(room string, item apitypes.ScionWorkItem) string {
	if item.DeliveryRound == 0 {
		return scionKey(room, "issue", item.Number)
	}
	return scionKey(room, fmt.Sprintf("issue/%d/delivery", item.Number), item.DeliveryRound)
}

func scionPublicationTrailer(key string) string { return "CSGClaw-Publication: " + key }

func scionDeliveryProgress(path string) string {
	return "[impl] " + path + " | verified by CSGClaw | pending review"
}

func scionContentDigest(content string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(content)))
}

// Progress also survives release. A verifying issue must have a tracked review.
func scionDeliveryConfirmed(issue scionIssue) bool {
	return issue.Claim == nil && (issue.State == "closed" && issue.Reason == "completed" ||
		issue.State == "open" && (issue.Lane == "review" || issue.Lane == "done" ||
			issue.Lane == "verifying" && issue.Submission != nil && issue.Submission.Review > 0))
}

func scionPublicationCompleted(issue scionIssue, item apitypes.ScionWorkItem, commit string) bool {
	if !scionDeliveryConfirmed(issue) {
		return false
	}
	return issue.State == "closed" || slices.ContainsFunc(issue.Progress, func(progress scionProgress) bool {
		return progress.Commit == commit && progress.Branch == item.Branch && progress.Summary == scionDeliveryProgress(item.Path)
	})
}

// Recover only the publication recorded before the remote write. A different
// tip, parent, or file is not a checkpoint even when it belongs to this branch.
func recoverScionPublication(ctx context.Context, c scionClient, room string, item apitypes.ScionWorkItem) (commit, content string, err error) {
	if item.PublicationDigest == "" {
		return "", "", nil
	}
	refs, err := scionBranches(ctx, c)
	if err != nil {
		return "", "", err
	}
	if refs.Default == "" || item.Branch == refs.Default || !strings.HasPrefix(item.Branch, "task/csgclaw-") || !scionRevision.MatchString(item.Base) {
		return "", "", errors.New("unexpected Scion publication branch")
	}
	return recoverScionPublicationTip(ctx, c, room, item, refs.tip(item.Branch))
}

func recoverScionPublicationTip(ctx context.Context, c scionClient, room string, item apitypes.ScionWorkItem, tip string) (commit, content string, err error) {
	if tip == "" || tip == item.Base {
		return "", "", nil
	}
	if !scionRevision.MatchString(tip) {
		return "", "", errors.New("invalid Scion publication revision")
	}
	if err := verifyScionPublication(ctx, c, tip, item.Base, item.Branch, scionPublicationTrailer(scionPublicationKey(room, item))); err != nil {
		return "", "", err
	}
	content, err = scionRead(ctx, c, tip, item.Path)
	if err != nil {
		return "", "", err
	}
	if scionContentDigest(content) != item.PublicationDigest {
		return "", "", errors.New("published Scion file differs from the submitted text")
	}
	return tip, content, nil
}

func verifyScionPublication(ctx context.Context, c scionClient, tip, base, branch, trailer string) error {
	var log struct {
		Entries []struct {
			ID, Message string
			Parents     []string
		}
	}
	if err := c.Call(ctx, "log", map[string]any{"revision": tip, "max_count": 1}, &log); err != nil {
		return err
	}
	if len(log.Entries) != 1 || log.Entries[0].ID != tip || !slices.Equal(log.Entries[0].Parents, []string{base}) ||
		!slices.Contains(strings.Split(log.Entries[0].Message, "\n"), trailer) {
		return fmt.Errorf("Scion branch %s has moved. Check the latest checkpoint", branch)
	}
	return nil
}

func (h *Handler) recordScionPublication(ctx context.Context, c scionClient, room apitypes.Room, actor string, item apitypes.ScionWorkItem, commit string) (apitypes.ScionWorkItem, error) {
	item.Commit, item.PublicationDigest = commit, ""
	stage := room.Flow.Stage(item.Stage)
	item.PendingClose = stage != nil && !stage.HumanReview
	if err := h.im.RecordScionWork(room.ID, room.ScionRepository, item); err != nil {
		return item, err
	}
	h.scionRooms.leases.Delete(scionKey(room.ID, "issue", item.Number))
	h.scionIssueEvent(room, actor, item.Number, "delivered", item.Commit, "", "")
	return h.finishScionDelivery(ctx, c, room, actor, item)
}

func (h *Handler) publishScionConversationDelivery(ctx context.Context, c scionClient, room apitypes.Room, actor string, item apitypes.ScionWorkItem, task taskcore.Task, lease *scionLease, content string) (apitypes.ScionWorkItem, error) {
	if strings.TrimSpace(content) == "" {
		return item, errors.New("text delivery required")
	}
	digest := scionContentDigest(content)
	if item.PublicationDigest == "" {
		item.PublicationDigest = digest
		if err := h.im.RecordScionWork(room.ID, room.ScionRepository, item); err != nil {
			return item, err
		}
	} else if item.PublicationDigest != digest {
		return item, errors.New("retry this publication with the original file content")
	}
	if lease.commit == "" {
		commit, _, err := recoverScionPublication(ctx, c, room.ID, item)
		if err != nil {
			return item, err
		}
		lease.commit = commit
	}
	if err := publishScionFile(ctx, c, lease, room, task, scionPublicationKey(room.ID, item), content, item.Base); err != nil {
		return item, err
	}
	return h.recordScionPublication(ctx, c, room, actor, item, lease.commit)
}
