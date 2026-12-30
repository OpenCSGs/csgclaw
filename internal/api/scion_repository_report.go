package api

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	"csgclaw/internal/apitypes"
)

func (h *Handler) requireLandedScionReview(ctx context.Context, c scionClient, room apitypes.Room, actor string, issue scionIssue, checkpoint scionProgress, number int) (scionDeliveryReview, error) {
	review, err := h.repositoryScionReview(ctx, c, room, actor, issue, checkpoint, scionWorkInput{Operation: "review_status", ReviewNumber: number})
	if err == nil {
		err = review.CheckVerified()
	}
	if err == nil && review.State != "landed" {
		err = fmt.Errorf("issue #%d review is %s: %s", issue.Number, review.State, review.URL)
	}
	return review, err
}

func (h *Handler) reportRepositoryScionDelivery(ctx context.Context, c scionClient, room apitypes.Room, actor string, issue scionIssue, in scionWorkInput) (any, error) {
	// Include topic references from rooms created before repository-native work.
	links := make(map[int]apitypes.ScionIssueLink, len(room.ScionIssueLinks))
	maps.Copy(links, room.ScionIssueLinks)
	for n, link := range links {
		if topic := h.im.ScionIssueTopic(room.ID, n); topic != "" && link.ThreadRootID != topic {
			link.ThreadRootID = topic
			links[n] = link
		}
	}
	for _, item := range room.ScionWork {
		if item.Kind == "epic" {
			continue
		}
		link := links[item.Number]
		if item.ThreadRootID != "" {
			link.ThreadRootID = item.ThreadRootID
		}
		if link.Review == 0 {
			link.Review = item.Review
		}
		links[item.Number] = link
	}
	topic := links[issue.Number].ThreadRootID
	if topic == "" {
		var err error
		topic, err = h.im.ScionWorkTopic(room.ID, in.SourceID)
		if err != nil {
			return nil, err
		}
	}
	switch in.Outcome {
	case "", "merged":
		numbers := []int{issue.Number}
		for n, link := range links {
			if n != issue.Number && topic != "" && link.ThreadRootID == topic {
				numbers = append(numbers, n)
			}
		}
		slices.Sort(numbers[1:])
		for _, n := range numbers {
			current := issue
			if n != issue.Number {
				var err error
				current, err = scionGet(ctx, c, n)
				if err != nil {
					return nil, fmt.Errorf("verify issue #%d: %w", n, err)
				}
			}
			// An explicit review number only identifies the selected issue.
			review := links[n].Review
			if current.Submission != nil && current.Submission.Review > 0 {
				review = current.Submission.Review
			}
			if n == issue.Number && in.ReviewNumber != 0 {
				review = in.ReviewNumber
			}
			if _, err := h.requireLandedScionReview(ctx, c, room, actor, current, linkedScionCheckpoint(current, links[n]), review); err != nil {
				return nil, fmt.Errorf("verify issue #%d: %w", n, err)
			}
		}
	case "branch_only":
		if linkedScionCheckpoint(issue, links[issue.Number]).Commit == "" {
			return nil, errors.New("confirm the delivered revision before reporting a branch result")
		}
	case "needs_attention":
	default:
		return nil, errors.New("invalid report outcome")
	}
	return h.im.ReportScionResult(room.ID, actor, topic, in.SourceID, in.Outcome == "needs_attention", in.Body)
}
