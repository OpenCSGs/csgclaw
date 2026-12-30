package api

import (
	"context"
	"sync"

	"csgclaw/internal/apitypes"
)

// Graph edges point from a prerequisite to the issue it blocks.
type scionGraphEdge struct {
	From     int    `json:"from"`
	FromRepo string `json:"from_repo,omitempty"`
	To       int    `json:"to"`
	ToRepo   string `json:"to_repo,omitempty"`
	Kind     string `json:"kind"`
	Critical bool   `json:"critical"`
}

type scionIssueGraph struct {
	Nodes     []scionIssue     `json:"nodes"`
	Edges     []scionGraphEdge `json:"edges,omitempty"`
	Truncated bool             `json:"truncated"`
}

func readScionGraph(ctx context.Context, c scionClient) (scionIssueGraph, error) {
	var g scionIssueGraph
	err := c.Call(ctx, "issue_graph", map[string]any{"all": true}, &g)
	return g, err
}

func inScionRoomRepository(room apitypes.Room, repo string) bool {
	return repo == "" || scionIdentityRepoKey(repo) == scionIdentityRepoKey(room.ScionRepository)
}

// issue_graph can omit progress and timeline. Only fetch details for this
// room's deliveries. Keep the graph compact and never infer a revision from
// a branch tip, an unconfirmed heartbeat or the checkpoint step alone.
func (g scionIssueGraph) resolveRoomVersions(ctx context.Context, c scionClient, room apitypes.Room) {
	if !usesRepositoryScionIssues(room) {
		return
	}
	var wg sync.WaitGroup
	slots := make(chan struct{}, 4)
	for i := range g.Nodes {
		node := &g.Nodes[i]
		link, linked := room.ScionIssueLinks[node.Number]
		if !inScionRoomRepository(room, node.Repository) {
			continue
		}
		decorateRepositoryProgress(room, node)
		if link.StopSourceID != "" {
			node.WorkspaceCommit = ""
			continue
		}
		if !linked || node.Claim != nil || node.Reason == "not_planned" ||
			(link.Receipt == "" && link.Review == 0 && node.Submission == nil && !scionDeliveryConfirmed(*node)) {
			continue
		}
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
			wg.Wait()
			return
		}
		wg.Go(func() {
			defer func() { <-slots }()
			detail := *node
			if len(node.Progress) == 0 || (node.State == "open" && node.Lane == "ready" && len(node.Timeline) == 0) {
				var err error
				detail, err = scionGet(ctx, c, node.Number)
				if err != nil || !inScionRoomRepository(room, detail.Repository) || detail.State != node.State || detail.Claim != nil || detail.Reason != node.Reason {
					node.WorkspaceCommit = ""
					node.ReviewError = "Refresh the issue to verify its delivery."
					return
				}
			}
			decorateRepositoryProgress(room, &detail)
			refreshRepositoryRevision(ctx, c, room, &detail)
			node.WorkspaceCommit, node.WorkspaceReview, node.ReviewError = detail.WorkspaceCommit, detail.WorkspaceReview, detail.ReviewError
		})
	}
	wg.Wait()
}
