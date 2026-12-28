package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"csgclaw/internal/apitypes"
)

type scionReviewSummary struct {
	Number           int      `json:"number"`
	Title            string   `json:"title"`
	Author           string   `json:"author"`
	State            string   `json:"state"`
	Draft            bool     `json:"draft,omitempty"`
	Approved         bool     `json:"approved,omitempty"`
	SourceBranch     string   `json:"source_branch,omitempty"`
	SourceRepo       string   `json:"source_repo,omitempty"`
	Target           string   `json:"target"`
	Head             string   `json:"head"`
	Revision         int      `json:"revision"`
	Created          int64    `json:"created_at_ms"`
	Updated          int64    `json:"updated_at_ms"`
	Assignees        []string `json:"assignees,omitempty"`
	Labels           []string `json:"labels,omitempty"`
	Milestone        int      `json:"milestone,omitempty"`
	ReviewerRequests []struct {
		Name string `json:"name"`
	} `json:"reviewer_requests,omitempty"`
}

type scionReviewComment struct {
	scionComment
	Parent    int64  `json:"parent,omitempty"`
	Path      string `json:"path,omitempty"`
	Line      int    `json:"line,omitempty"`
	Revision  int    `json:"revision,omitempty"`
	Deleted   bool   `json:"deleted,omitempty"`
	Minimized bool   `json:"minimized,omitempty"`
	Resolved  bool   `json:"resolved,omitempty"`
}

type scionReviewDetail struct {
	scionReviewSummary
	Description string               `json:"description"`
	Locked      bool                 `json:"locked,omitempty"`
	Checks      string               `json:"checks_state,omitempty"`
	Reviewers   []string             `json:"requested_reviewers,omitempty"`
	Comments    []scionReviewComment `json:"comments"`
	ActorNames  map[string]string    `json:"actor_display_names,omitempty"`
}

type scionReviewDiff struct {
	Number   int `json:"number"`
	Revision int `json:"revision"`
	Files    []struct {
		Path   string `json:"path"`
		Status string `json:"status"`
		Binary bool   `json:"binary,omitempty"`
		Patch  string `json:"patch,omitempty"`
	} `json:"files"`
}

func (h *Handler) handleScionReviews(w http.ResponseWriter, r *http.Request) {
	room, ok := h.scionRoomForUser(w, r)
	if !ok {
		return
	}
	query := strings.TrimSpace(r.URL.Query().Get("query"))
	state := r.URL.Query().Get("state")
	if state == "" {
		state = "open"
	}
	if len(query) > 200 || (state != "open" && state != "landed" && state != "closed" && state != "all") {
		http.Error(w, "invalid review filter", http.StatusBadRequest)
		return
	}
	c, err := h.connectScion(r.Context(), room)
	if err != nil {
		roomTaskError(w, err)
		return
	}
	defer c.Close()
	var list struct {
		Reviews    []scionReviewSummary `json:"reviews"`
		Truncated  bool                 `json:"truncated"`
		ActorNames map[string]string    `json:"actor_display_names,omitempty"`
	}
	args := map[string]any{"state": state, "limit": 2000, "sort": "updated", "order": "desc"}
	if query != "" {
		args["query"] = query
	}
	if err := c.Call(r.Context(), "review_list", args, &list); err != nil {
		roomTaskError(w, err)
		return
	}
	list.ActorNames = h.scionRoomActorNames(r.Context(), room)
	writeJSON(w, http.StatusOK, list)
}

func (h *Handler) handleScionReview(w http.ResponseWriter, r *http.Request) {
	room, ok := h.scionRoomForUser(w, r)
	if !ok {
		return
	}
	number, err := strconv.Atoi(pathValue(r, "number"))
	if err != nil || number < 1 {
		http.Error(w, "invalid review number", http.StatusBadRequest)
		return
	}
	c, err := h.connectScion(r.Context(), room)
	if err != nil {
		roomTaskError(w, err)
		return
	}
	defer c.Close()
	var review scionReviewDetail
	if err := c.Call(r.Context(), "review_get", map[string]any{"number": number}, &review); err != nil {
		roomTaskError(w, err)
		return
	}
	if review.Number != number || review.State == "" {
		roomTaskError(w, errors.New("invalid Scion review"))
		return
	}
	for i := range review.Comments {
		comment := &review.Comments[i]
		if comment.Deleted || comment.Minimized {
			comment.Body = ""
		}
	}
	review.ActorNames = h.scionRoomActorNames(r.Context(), room)
	writeJSON(w, http.StatusOK, review)
}

func (h *Handler) handleScionReviewDiff(w http.ResponseWriter, r *http.Request) {
	room, ok := h.scionRoomForUser(w, r)
	if !ok {
		return
	}
	number, err := strconv.Atoi(pathValue(r, "number"))
	revision, revErr := strconv.Atoi(r.URL.Query().Get("revision"))
	path := r.URL.Query().Get("path")
	if err != nil || number < 1 || revErr != nil || revision < 1 || len(path) > 4096 || strings.ContainsRune(path, 0) {
		http.Error(w, "invalid review diff", http.StatusBadRequest)
		return
	}
	args := map[string]any{"number": number, "revision": revision}
	if path == "" {
		args["name_only"] = true
	} else {
		args["path"] = path
	}
	c, err := h.connectScion(r.Context(), room)
	if err != nil {
		roomTaskError(w, err)
		return
	}
	defer c.Close()
	var diff scionReviewDiff
	if err := c.Call(r.Context(), "review_diff", args, &diff); err != nil {
		roomTaskError(w, err)
		return
	}
	if diff.Number != number || diff.Revision != revision || path != "" && (len(diff.Files) != 1 || diff.Files[0].Path != path) {
		roomTaskError(w, errors.New("Scion did not return the requested review revision"))
		return
	}
	writeJSON(w, http.StatusOK, diff)
}

func scionPostReviewComment(ctx context.Context, c scionClient, number int, body string, replyTo int64) (scionComment, error) {
	if number < 1 || replyTo < 0 || strings.TrimSpace(body) == "" || len(body) > maxScionCommentBytes {
		return scionComment{}, errors.New("invalid Scion review comment")
	}
	args := map[string]any{"number": number, "body": body}
	if replyTo > 0 {
		args["reply_to"] = replyTo
	}
	var comment scionComment
	if err := c.Call(ctx, "review_comment", args, &comment); err != nil {
		return comment, err
	}
	if comment.ID <= 0 || comment.Body == "" {
		return comment, errors.New("invalid Scion review comment response")
	}
	comment.ReplyTo = replyTo
	return comment, nil
}

func (h *Handler) commentScionReview(ctx context.Context, c scionClient, room apitypes.Room, actor string, in scionWorkInput) (scionComment, error) {
	actor = h.im.ResolveUserID(actor)
	targets, err := h.scionCommentTargets(room, actor, in.MentionIDs)
	if err != nil {
		return scionComment{}, err
	}
	body := strings.TrimSpace(in.Body)
	if body == "" {
		return scionComment{}, errors.New("provide a review comment")
	}
	comment, err := scionPostReviewComment(ctx, c, in.ReviewNumber, body, in.ReplyTo)
	if err != nil {
		return comment, err
	}
	comment.NoticeFailed = h.sendScionReviewNotice(room, actor, in.ReviewNumber, comment, targets) != nil
	return comment, nil
}
