package api

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/im"
	"csgclaw/internal/scion/review"
)

type scionHandoffResult struct {
	Member string `json:"member"`
	Status string `json:"status"`
	Error  string `json:"error,omitempty"`
}

// Pin the handoff once. Delivery and deduplication are per recipient, so a
// temporarily unavailable member cannot roll back another member's notice.
func (h *Handler) handoffScionVersion(ctx context.Context, c scionClient, room apitypes.Room, actor string, in scionWorkInput) ([]scionHandoffResult, error) {
	if !room.IsScion() || len(in.MentionIDs) == 0 || strings.TrimSpace(in.Body) == "" {
		return nil, errors.New("select room recipients and describe the next action")
	}
	if in.NextIssue > 0 && in.Number <= 0 {
		return nil, errors.New("next_issue needs a completed prerequisite")
	}
	var head string
	label := in.Branch
	staged := false
	body := strings.TrimSpace(in.Body)
	if in.Number > 0 {
		label = fmt.Sprintf("#%d", in.Number)
		issue, err := scionGet(ctx, c, in.Number)
		if err != nil {
			return nil, err
		}
		if issue.State == "closed" && issue.Reason != "completed" {
			return nil, errors.New("the issue was cancelled")
		}
		head, err = repositoryDeliveryRevision(ctx, c, room, issue)
		if err != nil {
			return nil, err
		}
		if in.ReviewNumber > 0 {
			// A staged review can be tested before formal submission. It carries
			// no acceptance receipt and cannot unlock a different issue.
			if issue.Claim != nil {
				link := room.ScionIssueLinks[in.Number]
				if link.StopSourceID != "" || in.NextIssue != 0 || link.Review != in.ReviewNumber {
					return nil, errors.New("only the active issue review can be checked during development")
				}
				stage, err := lookupRepositoryReview(ctx, c, room, issue, scionProgress{}, scionWorkInput{Operation: "review_status", ReviewNumber: in.ReviewNumber})
				if err != nil {
					return nil, err
				}
				head, staged = stage.Head, true
			}
			decorateRepositoryProgress(room, &issue)
			if issue.WorkspaceReview != in.ReviewNumber || head == "" {
				return nil, errors.New("select the current issue review")
			}
		}
	}
	if in.ReviewNumber > 0 {
		current, err := review.Get(ctx, c, room.ScionRepository, in.ReviewNumber)
		if err != nil {
			return nil, err
		}
		if head != "" && current.Head != head || in.ReviewRevision > 0 && in.ReviewRevision != current.Revision || current.State == "closed" {
			return nil, errors.New("refresh the current review before handoff")
		}
		head = current.Head
		label = fmt.Sprintf("#%d", current.Number)
	} else if in.Number == 0 {
		refs, err := scionBranches(ctx, c)
		if err != nil {
			return nil, err
		}
		head = refs.Tip(in.Branch)
		if !scionRevision.MatchString(head) {
			return nil, errors.New("provide a published branch or a review number")
		}
	}
	if in.Number > 0 && head == "" && in.Revision != "" {
		return nil, errors.New("this issue has no confirmed delivery. For initial dispatch, provide number, mention_ids and body only. Describe the starting branch and base in body")
	}
	if head != in.Revision || (head != "" && !scionRevision.MatchString(head)) {
		return nil, errors.New("hand off the verified current revision")
	}
	number := in.Number
	if in.NextIssue > 0 {
		number = in.NextIssue
		label = fmt.Sprintf("#%d", number)
	}
	var origin string
	if number == 0 || h.im.ScionIssueTopic(room.ID, number) == "" {
		origin, _ = h.im.ScionRequester(room.ID, in.SourceID)
	}
	results := make([]scionHandoffResult, 0, len(in.MentionIDs))
	seen := map[string]bool{}
	for _, id := range in.MentionIDs {
		targets, err := h.scionCommentTargets(room, h.im.ResolveUserID(actor), []string{id})
		if err != nil {
			results = append(results, scionHandoffResult{Member: id, Status: "failed", Error: err.Error()})
			continue
		}
		target := targets[0].ID
		if seen[target] {
			continue
		}
		seen[target] = true
		result := scionHandoffResult{Member: target}

		if in.Number > 0 && !staged {
			args := map[string]any{"room_id": room.ID, "mention_id": target, "content": body, "handoff_issue": in.Number, "handoff_revision": head}
			if in.NextIssue > 0 {
				args["next_issue"] = in.NextIssue
			}
			err = h.checkScionHandoff(ctx, args, actor, false)
			if err != nil {
				result.Status, result.Error = "failed", err.Error()
				results = append(results, result)
				continue
			}
		}
		key := fmt.Sprintf("handoff/%s/%s/%s/%d/%d/%s/%s/%s", actor, target, in.Branch, in.ReviewNumber, in.NextIssue, head, room.ScionIssueLinks[number].RestartSourceID, body)
		if origin != "" {
			key = origin + "/" + key
		}
		id := scionKey(room.ID, key, in.Number)
		sender := h.im.ResolveUserID(actor)
		metadata := map[string]any{"revision": head, "branch": in.Branch, "review_number": in.ReviewNumber}
		if origin != "" {
			metadata[im.ScionRequestKey] = origin
		}
		if number > 0 {
			metadata["handoff_issue"] = fmt.Sprint(number)
		}
		if in.NextIssue > 0 {
			metadata["prerequisite"] = in.Number
		}
		_, created, err := h.deliverScionHandoff(im.DeliverEventRequest{
			RoomID: room.ID, MessageID: id, SenderID: sender, Content: body,
			Event: &im.EventPayload{Key: im.ScionHandoffEventKey, ActorID: sender, TargetIDs: []string{target}, Title: label}, Metadata: metadata,
		})
		switch {
		case err != nil:
			result.Status, result.Error = "failed", err.Error()
		case created:
			result.Status = "sent"
		default:
			result.Status = "already_sent"
		}
		results = append(results, result)
	}
	return results, nil
}

// Only newly persisted events wake a participant, including on tool retries.
func (h *Handler) deliverScionHandoff(req im.DeliverEventRequest) (im.Message, bool, error) {
	message, created, err := h.im.DeliverEventOnce(req)
	if created {
		h.publishScionInboxNotice(req.RoomID, message)
	}
	return message, created, err
}
