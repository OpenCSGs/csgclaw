package review

import (
	"context"
	"errors"
	"strings"

	"csgclaw/internal/scion/publication"
)

// Proposal binds an issue delivery to its Scion review.
// A failed push is retried against the original head, never a later author.
type Proposal struct {
	publication.Version
	Repository, Title, Description, RequestID string
	IssueGuard                                map[string]any
}

func (s Snapshot) InRepository(repo string) bool {
	return s.SourceRepo == "" || publication.RepositoryKey(s.SourceRepo) == publication.RepositoryKey(repo)
}

func Get(ctx context.Context, c publication.Client, repo string, number int) (Snapshot, error) {
	var s Snapshot
	if number <= 0 {
		return s, errors.New("specify a review number")
	}
	if err := c.Call(ctx, "review_get", map[string]any{"number": number}, &s); err != nil {
		return s, err
	}
	if s.Number != number || !s.InRepository(repo) || !publication.Revision.MatchString(s.Head) || s.Target == "" {
		return s, errors.New("the review does not match this repository or head")
	}
	err := s.Resolve(s.Head)
	return s, err
}

func (p Proposal) Create(ctx context.Context, c publication.Client) (Snapshot, error) {
	var s Snapshot
	if strings.TrimSpace(p.Title) == "" || p.RequestID == "" {
		return s, errors.New("provide a review title and a stable request ID")
	}
	args := map[string]any{"source_branch": p.Branch, "head": p.Head, "target": p.Target, "title": p.Title, "description": p.Description, "request_id": p.RequestID}
	if p.IssueGuard != nil {
		args["issue_guard"] = p.IssueGuard
	}
	if err := c.Call(ctx, "review_create", args, &s); err != nil {
		return s, err
	}
	if s.Number <= 0 || s.Head != p.Head || s.Target != p.Target || s.SourceBranch != "" && s.SourceBranch != p.Branch || !s.InRepository(p.Repository) {
		return s, errors.New("the review does not match this issue's delivery and target")
	}
	return s, nil
}

func (p Proposal) Push(ctx context.Context, c publication.Client, old Snapshot) error {
	if old.State != "open" || old.Target != p.Target || old.SourceBranch != p.Branch || !old.InRepository(p.Repository) || p.RequestID == "" || !publication.Revision.MatchString(p.Head) {
		return errors.New("the source or target of this open review changed")
	}
	if old.Head == p.Head {
		return nil
	}
	args := map[string]any{"number": old.Number, "head": p.Head, "request_id": p.RequestID}
	if p.IssueGuard != nil {
		args["issue_guard"] = p.IssueGuard
	}
	old.Guard(args)
	return c.Call(ctx, "review_push", args, nil)
}

func (s Snapshot) Land(ctx context.Context, c publication.Client, requestID string) (bool, error) {
	if err := s.CheckVerified(); err != nil {
		return false, err
	}
	if s.State != "open" || s.Draft {
		return false, errors.New("only an open, non-draft review can be merged")
	}
	args := map[string]any{"number": s.Number, "delete_branch": false, "request_id": requestID}
	s.Guard(args)
	var result struct{ Queued bool }
	err := c.Call(ctx, "review_land", args, &result)
	return result.Queued, err
}
