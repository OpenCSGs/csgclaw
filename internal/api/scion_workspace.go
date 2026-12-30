package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"path"

	"slices"
	"strconv"
	"strings"
	"time"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/im"
	"csgclaw/internal/roomtask"
	scionissue "csgclaw/internal/scion/issue"
	"csgclaw/internal/scion/publication"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

var scionBranchPattern = publication.Branch
var scionRevision = publication.Revision

func validateScionRoom(req *apitypes.CreateRoomRequest) error {
	if req.ScionRepository == "" && req.ScionBranch == "" {
		if req.Type == apitypes.RoomTypeScion {
			return errors.New("select a Scion repository for this collaboration")
		}
		return nil
	}
	repo := strings.TrimSpace(req.ScionRepository)
	if strings.HasPrefix(repo, scionOrigin+"/") {
		repo = scionRepository(repo)
	}
	branch := strings.TrimSpace(req.ScionBranch)
	group := !req.IsDirect && (req.Type == apitypes.RoomTypeScion || (req.Type == apitypes.RoomTypeOnDemand && branch != ""))
	direct := req.IsDirect && apitypes.NormalizeRoomType(req.Type) == apitypes.RoomTypeFree
	if (!group && !direct) || req.CloudAgent != nil || (branch != "" && req.Type != apitypes.RoomTypeOnDemand) || !scionRepoPath.MatchString(repo) || (branch != "" && (!scionBranchPattern.MatchString(branch) || strings.Contains(branch, "..") || path.Clean(branch) != branch || strings.HasSuffix(branch, "."))) {
		return errors.New("select a valid Scion repository for this collaboration")
	}
	req.ScionRepository, req.ScionBranch = repo, branch
	return nil
}

func checkScionPlan(items []roomtask.PlanItem, parent string) error {
	for i := range items {
		file := strings.TrimSpace(items[i].ScionPath)
		if file == "" {
			file = "deliveries/" + parent + "/" + items[i].IDRef + ".md"
		}
		if len(file) > 512 || strings.HasPrefix(file, "/") || path.Clean(file) != file || strings.ContainsAny(file, "\\\r\n\x00*?[]") {
			return errors.New("each Scion task needs a unique repository-relative output file")
		}
		for _, segment := range strings.Split(file, "/") {
			if strings.HasPrefix(segment, ".") {
				return errors.New("choose a visible Scion output path")
			}
		}
		items[i].ScionPath = file
	}
	return nil
}

type scionClient interface {
	Call(context.Context, string, map[string]any, any) error
	Close() error
}

type scionSession struct{ *mcp.ClientSession }
type scionTransport struct{ token string }

func (t scionTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Scheme != "https" || r.URL.Host != "scion.opencsg.com" {
		return nil, errors.New("invalid Scion endpoint")
	}
	req := r.Clone(r.Context())
	req.Header.Set("Authorization", "Bearer "+t.token)
	return http.DefaultTransport.RoundTrip(req)
}

func (h *Handler) connectScion(ctx context.Context, room apitypes.Room) (scionClient, error) {
	client, _, err := h.connectScionAccount(ctx, room)
	return client, err
}

func (h *Handler) connectScionAccount(ctx context.Context, room apitypes.Room) (scionClient, string, error) {
	if h.scionRooms.connect != nil {
		client, err := h.scionRooms.connect(ctx, room)
		return client, "", err
	}
	_, account, err := h.activeScionAccount(ctx)
	if err != nil {
		return nil, "", err
	}
	client, err := openScionSession(ctx, room.ScionRepository, account.Token)
	return client, account.Subject, err
}

func openScionSession(ctx context.Context, repo, token string) (scionClient, error) {
	endpoint := scionOrigin + "/mcp"
	if repo != "" {
		if !scionRepoPath.MatchString(repo) {
			return nil, errors.New("invalid Scion repository")
		}
		endpoint += "/" + repo
	}
	if token == "" {
		return nil, errors.New("Scion credential unavailable")
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "csgclaw-scion", Version: "1"}, nil)
	transport := &mcp.StreamableClientTransport{Endpoint: endpoint, DisableStandaloneSSE: true, MaxRetries: -1, HTTPClient: &http.Client{Transport: scionTransport{token}, Timeout: 25 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	session, err := client.Connect(ctx, transport, nil)
	if err != nil {
		return nil, errors.New("Scion connection failed. Check account access and retry")
	}
	return scionSession{session}, nil
}

func (c scionSession) callNative(ctx context.Context, name string, args any) (*mcp.CallToolResult, error) {
	result, err := c.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil || result == nil || result.IsError {
		return nil, scionCallError(name, result, err)
	}
	return result, nil
}

func (c scionSession) Call(ctx context.Context, name string, args map[string]any, out any) error {
	result, err := c.callNative(ctx, name, args)
	if err != nil {
		return err
	}
	if out == nil {
		return nil
	}
	raw, err := json.Marshal(result.StructuredContent)
	if err != nil || result.StructuredContent == nil || json.Unmarshal(raw, out) != nil {
		return fmt.Errorf("invalid Scion %s response", name)
	}
	return nil
}

// MCP errors can echo credentials, lease handles and repository text. Only
// return locally defined guidance to the caller, never the upstream payload.
func scionCallError(name string, result *mcp.CallToolResult, err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("Scion %s timed out. Inspect the current state before retrying", name)
	}
	var details string
	if err != nil {
		details = err.Error()
	} else if result != nil {
		if data, ok := result.StructuredContent.(map[string]any); ok {
			details = fmt.Sprint(data["reason"], " ", data["code"], " ", data["error"])
		}
		for _, part := range result.Content {
			if text, ok := part.(*mcp.TextContent); ok {
				details += " " + text.Text
			}
		}
	}
	details = strings.ToLower(details)
	switch {
	case strings.Contains(details, "permission_denied"), strings.Contains(details, "permissiondenied"), strings.Contains(details, "permission denied"):
		return fmt.Errorf("Scion %s failed. Check the calling identity's repository permissions", name)
	case (name == "issue_update" || name == "issue_create") && strings.Contains(details, "assignee"):
		return fmt.Errorf("Scion %s rejected the assignee. Check the target's Hub profile and repository access", name)
	case strings.Contains(details, "already_claimed"):
		return fmt.Errorf("Scion %s failed. The issue already has an active claim", name)
	case strings.Contains(details, "claim_lost"):
		return fmt.Errorf("Scion %s failed. %w", name, scionissue.ErrLost)
	}
	return fmt.Errorf("Scion %s failed. Check permission, branch and issue state before retrying", name)
}

type scionProgress struct {
	Stage   string `json:"stage,omitempty"`
	Created int64  `json:"created_at_ms,omitempty"`
	Agent   string `json:"agent_name"`
	AgentID string `json:"agent_id,omitempty"`
	Branch  string `json:"branch"`
	Commit  string `json:"commit"`
	Summary string `json:"progress"`
}
type scionComment struct {
	ID           int64  `json:"id"`
	Author       string `json:"author"`
	Body         string `json:"body"`
	Created      int64  `json:"created_at_ms,omitempty"`
	NoticeFailed bool   `json:"notice_failed,omitempty"`
	ReplyTo      int64  `json:"reply_to_comment_id,omitempty"`
}

type scionChildSummary struct {
	Total int `json:"total"`
	Done  int `json:"done,omitempty"`
}

type scionIssueClaim struct {
	Stage     string `json:"stage,omitempty"`
	LastStage string `json:"last_stage,omitempty"`
	Agent     string `json:"agent_name"`
	AgentID   string `json:"agent_id,omitempty"`
	Progress  string `json:"last_progress"`
}

type scionSubmission struct {
	Review int    `json:"review"`
	Phase  string `json:"phase"`
}

type scionIssue struct {
	RemoteTask        *apitypes.ScionRemoteTask `json:"remote_task,omitempty"`
	Repository        string                    `json:"repo,omitempty"`
	TargetBranch      string                    `json:"target_branch,omitempty"`
	TargetRevision    string                    `json:"target_revision,omitempty"`
	TargetSource      string                    `json:"target_source,omitempty"`
	SourceBranch      string                    `json:"source_branch,omitempty"`
	SourceRevision    string                    `json:"source_revision,omitempty"`
	Permissions       *scionIssuePermissions    `json:"permissions,omitempty"`
	CheckpointStep    int                       `json:"checkpoint_step,omitempty"`
	Step              int                       `json:"step,omitempty"`
	UnlocksCount      int                       `json:"unlocks_count,omitempty"`
	IndependentReview bool                      `json:"awaiting_independent_review,omitempty"`
	Acceptance        string                    `json:"acceptance,omitempty"`
	Milestone         int                       `json:"milestone,omitempty"`
	MilestoneTitle    string                    `json:"milestone_title,omitempty"`
	IsHandoff         bool                      `json:"is_handoff,omitempty"`
	Difficulty        string                    `json:"difficulty,omitempty"`
	ParentRepo        string                    `json:"parent_repo,omitempty"`
	CommentCount      int                       `json:"comments,omitempty"`
	Labels            []string                  `json:"labels,omitempty"`
	Author            string                    `json:"author,omitempty"`
	ActorNames        map[string]string         `json:"actor_display_names,omitempty"`
	Linked            bool                      `json:"linked_to_room,omitempty"`
	Body              string                    `json:"body,omitempty"`
	Comments          []scionComment            `json:"comment_list,omitempty"`
	WorkspaceReview   int                       `json:"workspace_review,omitempty"`
	ReviewError       string                    `json:"workspace_review_error,omitempty"`
	WorkspaceOwner    string                    `json:"workspace_owner,omitempty"`
	WorkspaceCommit   string                    `json:"workspace_commit,omitempty"`
	Kind              string                    `json:"kind,omitempty"`
	Priority          string                    `json:"priority,omitempty"`
	Parent            int                       `json:"parent_number,omitempty"`
	EffectiveLane     string                    `json:"effective_lane,omitempty"`
	Assignees         []string                  `json:"assignees,omitempty"`
	Updated           int64                     `json:"updated_at_ms,omitempty"`
	Created           int64                     `json:"created_at_ms,omitempty"`
	ClosedAt          int64                     `json:"closed_at_ms,omitempty"`
	ClosedBy          string                    `json:"closed_by,omitempty"`
	DesignDoc         string                    `json:"design_doc,omitempty"`
	TestStatus        string                    `json:"test_status,omitempty"`
	DeferredUntil     int64                     `json:"defer_until_ms,omitempty"`
	BlockedTriage     bool                      `json:"blocked_triage,omitempty"`
	Timeline          []scionIssueEvent         `json:"timeline,omitempty"`
	ChildSummary      *scionChildSummary        `json:"child_summary,omitempty"`
	Submission        *scionSubmission          `json:"submission,omitempty"`
	Layer             int                       `json:"layer"`
	Critical          bool                      `json:"critical"`
	Paths             []string                  `json:"scope_paths,omitempty"`
	Number            int                       `json:"number"`
	Title             string                    `json:"title"`
	State             string                    `json:"state"`
	Lane              string                    `json:"board_lane"`
	Reason            string                    `json:"close_reason"`
	Claim             *scionIssueClaim          `json:"claim,omitempty"`
	Progress          []scionProgress           `json:"progress,omitempty"`
	Relations         []struct {
		Kind   string `json:"kind"`
		Number int    `json:"number"`
		State  string `json:"state"`
		Title  string `json:"title,omitempty"`
		Reason string `json:"close_reason,omitempty"`
	} `json:"relations,omitempty"`
}

func scionGet(ctx context.Context, c scionClient, number int) (scionIssue, error) {
	var issue scionIssue
	if err := c.Call(ctx, "issue_get", map[string]any{"number": number}, &issue); err != nil {
		return issue, err
	}
	if issue.Number != number || issue.State == "" {
		return issue, errors.New("invalid Scion issue")
	}
	return issue, nil
}
func scionRead(ctx context.Context, c scionClient, commit, file string) (string, error) {
	if !scionRevision.MatchString(commit) || file == "" {
		return "", errors.New("missing Scion checkpoint")
	}
	var artifact scionText
	if err := c.Call(ctx, "read_file", map[string]any{"revision": commit, "path": file}, &artifact); err != nil {
		return "", err
	}
	if artifact.Content == nil || artifact.Binary || artifact.Truncated || artifact.Path != file {
		return "", errors.New("Scion could not return the complete text artifact")
	}
	return *artifact.Content, nil
}

func (h *Handler) scionRoomForUser(w http.ResponseWriter, r *http.Request) (apitypes.Room, bool) {
	if appRequestAgentID(r) != "" || r.Header.Get("X-CSGClaw-Caller-Agent") != "" {
		http.Error(w, "user access required", http.StatusForbidden)
		return apitypes.Room{}, false
	}
	if h.im == nil {
		http.Error(w, "room unavailable", 404)
		return apitypes.Room{}, false
	}
	room, ok := h.im.Room(pathValue(r, "id"))
	if !ok || room.ScionRepository == "" {
		http.Error(w, "Scion room required", http.StatusNotFound)
		return apitypes.Room{}, false
	}
	w.Header().Set("Cache-Control", "no-store")
	return room, true
}
func (h *Handler) scionPlanRoom(w http.ResponseWriter, r *http.Request) (apitypes.Room, bool) {
	room, ok := h.scionRoomForUser(w, r)
	if !ok || !h.requireRoomTasks(w, r) {
		return apitypes.Room{}, false
	}
	return room, true
}

const maxScionCommentBytes = 64 << 10

func (h *Handler) handleScionIssueComment(w http.ResponseWriter, r *http.Request) {
	h.handleScionComment(w, r, false)
}

func (h *Handler) handleScionReviewComment(w http.ResponseWriter, r *http.Request) {
	h.handleScionComment(w, r, true)
}

func (h *Handler) handleScionComment(w http.ResponseWriter, r *http.Request, review bool) {
	room, ok := h.scionRoomForUser(w, r)
	if !ok {
		return
	}
	if room.Archived || !slices.Contains(room.Members, h.im.CurrentUserID()) {
		http.Error(w, "room membership required", http.StatusForbidden)
		return
	}
	number, err := strconv.Atoi(pathValue(r, "number"))
	if err != nil || number <= 0 {
		http.Error(w, "invalid Scion number", http.StatusBadRequest)
		return
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		http.Error(w, "expected a JSON comment", http.StatusUnsupportedMediaType)
		return
	}
	// Scion limits comment bodies to 64 KiB. Allow for JSON escape sequences.
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 6*maxScionCommentBytes+1024))
	var input struct {
		Body       string   `json:"body"`
		MentionIDs []string `json:"mention_ids"`
		ReplyTo    int64    `json:"reply_to_comment_id"`
	}
	if err != nil || json.Unmarshal(raw, &input) != nil || input.ReplyTo < 0 {
		http.Error(w, "invalid comment", http.StatusBadRequest)
		return
	}
	body := strings.TrimSpace(input.Body)
	if body == "" || len(body) > maxScionCommentBytes {
		http.Error(w, "comment must contain between 1 and 65536 bytes", http.StatusBadRequest)
		return
	}
	targets, err := h.scionCommentTargets(room, h.im.CurrentUserID(), input.MentionIDs)
	if err != nil {
		writeCodedAPIError(w, http.StatusBadRequest, "scion_comment_mentions_invalid", err.Error())
		return
	}
	ctx := r.Context()
	c, err := h.connectScion(ctx, room)
	if err != nil {
		roomTaskError(w, err)
		return
	}
	defer c.Close()
	if review {
		comment, err := scionPostReviewComment(ctx, c, number, body, input.ReplyTo)
		if err != nil {
			roomTaskError(w, err)
			return
		}
		comment.NoticeFailed = h.sendScionReviewNotice(room, h.im.CurrentUserID(), number, comment, targets) != nil
		writeJSON(w, http.StatusCreated, comment)
		return
	}
	if input.ReplyTo != 0 {
		issue, err := scionGet(ctx, c, number)
		if err != nil {
			roomTaskError(w, err)
			return
		}
		body, err = scionQuotedReply(body, input.ReplyTo, issue.Comments)
		if err != nil || len(body) > maxScionCommentBytes {
			writeCodedAPIError(w, http.StatusBadRequest, "scion_comment_reply_invalid", "quoted comment is unavailable or the reply is too long")
			return
		}
	}
	comment, err := scionPostComment(ctx, c, number, body)
	if err != nil {
		roomTaskError(w, err)
		return
	}
	comment.ReplyTo = input.ReplyTo
	comment.NoticeFailed = h.sendScionCommentNotice(room, h.im.CurrentUserID(), number, comment, targets) != nil
	writeJSON(w, http.StatusCreated, comment)
}

// Store the quoted reference in remote Markdown so both Scion and CSGClaw can read it.
func scionQuotedReply(body string, replyTo int64, comments []scionComment) (string, error) {
	if replyTo == 0 {
		return body, nil
	}
	index := slices.IndexFunc(comments, func(comment scionComment) bool { return comment.ID == replyTo })
	if index < 0 || replyTo < 1 {
		return "", errors.New("the quoted comment is unavailable on this issue")
	}
	quoted := comments[index]
	author := strings.Join(strings.Fields(quoted.Author), " ")
	return fmt.Sprintf("> %s · #%d\n> %s\n\n%s", author, replyTo, strings.ReplaceAll(scionCommentExcerpt(quoted.Body, 400), "\n", "\n> "), body), nil
}

func scionCommentExcerpt(body string, limit int) string {
	excerpt := []rune(strings.TrimSpace(body))
	if len(excerpt) > limit {
		return string(excerpt[:limit]) + "…"
	}
	return string(excerpt)
}

func (h *Handler) scionCommentTargets(room apitypes.Room, actor string, ids []string) ([]im.User, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	if !room.IsScion() && !room.IsDirect {
		return nil, errors.New("agent mentions require a Scion conversation that supports direct mentions")
	}
	var targets []im.User
	seen := map[string]bool{}
	for _, id := range ids {
		id = h.resolveCSGClawParticipantUserID(id)
		if seen[id] {
			continue
		}
		user, found := h.im.User(id)
		if !found || user.ID == actor || !h.im.IsScionAgentMember(room.ID, user.ID) {
			return nil, errors.New("mention an active Agent in this room")
		}
		seen[id] = true
		targets = append(targets, user)
	}
	return targets, nil
}

func (h *Handler) sendScionCommentNotice(room apitypes.Room, actor string, number int, comment scionComment, targets []im.User) error {
	return h.recordScionComment(room, actor, number, comment, targets, false)
}

func (h *Handler) sendScionReviewNotice(room apitypes.Room, actor string, number int, comment scionComment, targets []im.User) error {
	return h.recordScionComment(room, actor, number, comment, targets, true)
}

func (h *Handler) recordScionComment(room apitypes.Room, actor string, number int, comment scionComment, targets []im.User, review bool) error {
	ids := make([]string, 0, len(targets))
	for _, target := range targets {
		ids = append(ids, target.ID)
	}
	slices.Sort(ids)
	key, noticeKey, eventKey := im.ScionIssueMentionEventKey, im.ScionIssueNoticeKey, im.ScionIssueCommentEventKey
	messageID := fmt.Sprintf("scion-comment-%d-%d-%s", number, comment.ID, actor)
	if review {
		key, noticeKey, eventKey = im.ScionReviewMentionEventKey, im.ScionReviewNoticeKey, im.ScionReviewCommentEventKey
		messageID = fmt.Sprintf("scion-review-comment-%d-%d-%s", number, comment.ID, actor)
	}
	label := fmt.Sprintf("#%d", number)
	commentID := strconv.FormatInt(comment.ID, 10)
	// Group mentions belong to an Agent inbox, potentially under a task topic.
	// Keep a single visible entry in the main chat, even for linked issues.
	var eventErr error
	if len(ids) == 0 || room.IsScion() {
		_, eventErr = h.im.DeliverEvent(im.DeliverEventRequest{
			RoomID: room.ID, SenderID: actor, Content: label,
			MessageID: scionKey(room.ID, eventKey+"/"+commentID, number),
			Event:     &im.EventPayload{Key: eventKey, ActorID: actor, Title: label, TargetIDs: ids},
			Metadata:  map[string]any{im.ScionCommentIDKey: commentID, "comment_excerpt": scionCommentExcerpt(comment.Body, 140)},
		})
		if len(ids) == 0 {
			return eventErr
		}
	}
	metadata := map[string]any{noticeKey: strconv.Itoa(number), im.ScionCommentIDKey: commentID}
	if review {
		metadata["scion_review_comment_id"] = commentID
	}
	if comment.ReplyTo > 0 {
		metadata["scion_reply_to_comment_id"] = strconv.FormatInt(comment.ReplyTo, 10)
	}
	message, err := h.im.DeliverEvent(im.DeliverEventRequest{
		RoomID: room.ID, SenderID: actor, Content: comment.Body,
		MessageID: messageID,
		Event:     &im.EventPayload{Key: key, ActorID: actor, Title: label, TargetIDs: ids},
		Metadata:  metadata,
	})
	if err != nil {
		return err
	}
	h.publishScionInboxNotice(room.ID, message)
	return eventErr
}

// The IM broadcast is best effort. Hand the persisted event to the
// participant bridge too, which deduplicates deliveries by event ID.
func (h *Handler) publishScionInboxNotice(roomID string, message im.Message) {
	if saved, ok := h.im.Room(roomID); ok {
		if sender, ok := h.im.User(message.SenderID); ok {
			missed := h.publishMessageParticipantEvent(saved, sender, message)
			h.reconnectMissedParticipantAgents(sender.ID, missed)
		}
	}
}

func scionPostComment(ctx context.Context, c scionClient, number int, body string) (scionComment, error) {
	if len(body) > maxScionCommentBytes {
		return scionComment{}, errors.New("Scion comment including the quote exceeds 65536 bytes")
	}
	var comment scionComment
	if err := c.Call(ctx, "issue_comment", map[string]any{"number": number, "body": body}, &comment); err != nil {
		return scionComment{}, err
	}
	if comment.ID <= 0 || comment.Body == "" {
		return scionComment{}, errors.New("invalid Scion comment response")
	}
	return comment, nil
}

// A repository issue can be linked without an inbox mention. Do not use
// an arbitrary progress commit (or a review number) as proof of delivery.
func decorateRepositoryProgress(room apitypes.Room, issue *scionIssue) {
	link, linked := room.ScionIssueLinks[issue.Number]
	issue.Linked = issue.Linked || linked
	issue.WorkspaceOwner = ""
	issue.WorkspaceReview = link.Review
	if issue.Submission != nil {
		issue.WorkspaceReview = issue.Submission.Review
	}
	issue.WorkspaceCommit = linkedScionCheckpoint(*issue, link).Commit
}

// Single-issue views can check the live review. Keep the board's bulk path
// local, and leave issue details readable if a review lookup fails.
func refreshRepositoryRevision(ctx context.Context, c scionClient, room apitypes.Room, issue *scionIssue) {
	revision, err := repositoryDeliveryRevision(ctx, c, room, *issue)
	issue.WorkspaceCommit = revision
	if err != nil {
		issue.ReviewError = "Cannot verify this delivery. Check review_status before retrying."
	}
}

func (h *Handler) handleScionBoard(w http.ResponseWriter, r *http.Request) {
	room, ok := h.scionRoomForUser(w, r)
	if !ok {
		return
	}
	c, err := h.connectScion(r.Context(), room)
	if err != nil {
		roomTaskError(w, err)
		return
	}
	defer c.Close()
	if r.URL.Query().Get("scope") == "references" {
		query := strings.TrimSpace(r.URL.Query().Get("query"))
		if len(query) > 200 {
			http.Error(w, "query is too long", http.StatusBadRequest)
			return
		}
		items, err := h.searchScionReferences(r.Context(), c, room, query, "")
		if err != nil {
			roomTaskError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"references": items})
		return
	}
	// Repository graphs omit Epic nodes. Fetch their labels in bulk only
	// when the issue browser needs them, without adding rows to the graph.
	if r.URL.Query().Get("scope") == "epics" {
		var epics struct {
			Issues []struct {
				Number int    `json:"number"`
				Title  string `json:"title"`
			} `json:"issues"`
			Truncated bool `json:"truncated"`
		}
		args := map[string]any{"kind": "epic", "state": "all", "limit": 2000}
		if err := c.Call(r.Context(), "issue_list", args, &epics); err != nil {
			roomTaskError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, epics)
		return
	}
	// issue_graph omits bodies. Search them in Scion and return only the
	// matching numbers for intersection with the current room or graph.
	if r.URL.Query().Get("scope") == "search" {
		query := strings.TrimSpace(r.URL.Query().Get("query"))
		if query == "" {
			http.Error(w, "missing issue query", http.StatusBadRequest)
			return
		}
		var matches struct {
			Issues []struct {
				Number int `json:"number"`
			} `json:"issues"`
			Truncated bool `json:"truncated"`
		}
		args := map[string]any{"query": query, "state": "all", "limit": 2000}
		if err := c.Call(r.Context(), "issue_list", args, &matches); err != nil {
			roomTaskError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, matches)
		return
	}
	names := h.scionRoomActorNames(r.Context(), room)
	linkedByDiscussion := map[int]bool{}
	for _, message := range room.Messages {
		if number := im.ScionIssueNoticeNumber(message); number > 0 {
			linkedByDiscussion[number] = true
		}
	}
	workByNumber := make(map[int]apitypes.ScionWorkItem, len(room.ScionWork))
	repositoryWork := usesRepositoryScionIssues(room)
	if !repositoryWork {
		for _, item := range room.ScionWork {
			workByNumber[item.Number] = item
		}
	}
	decorate := func(issue *scionIssue) {
		if task, ok := room.ScionRemoteTasks[issue.Number]; ok {
			issue.RemoteTask = &task
		}
		item, tracked := workByNumber[issue.Number]
		issue.Linked = tracked || linkedByDiscussion[issue.Number]
		if repositoryWork {
			decorateRepositoryProgress(room, issue)
			issue.addActorNames(names)
			return
		}
		issue.WorkspaceCommit, issue.WorkspaceReview = item.Commit, item.Review
		if item.OwnerID != "" {
			issue.WorkspaceOwner = h.flowOwnerName(item.OwnerID)
		} else if stage := room.Flow.Stage(item.Stage); stage != nil {
			issue.WorkspaceOwner = h.flowOwnerName(stage.Owner)
		}
		issue.addActorNames(names)
	}
	if raw := r.URL.Query().Get("issue"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			http.Error(w, "invalid issue", 400)
			return
		}
		issue, err := scionGet(r.Context(), c, n)
		if err != nil {
			roomTaskError(w, err)
			return
		}
		decorate(&issue)
		if repositoryWork {
			refreshRepositoryRevision(r.Context(), c, room, &issue)
		}
		issue.Permissions = h.scionPermissionsForIssue(r.Context(), room, issue)
		writeJSON(w, 200, struct {
			scionIssue
			Attachments []apitypes.MessageAttachment `json:"workspace_attachments,omitempty"`
		}{issue, h.im.ScionIssueAttachments(room.ID, n)})
		return
	}
	var graph struct {
		Nodes []scionIssue `json:"nodes"`
		// issue_graph returns dependency edges separately from issue_get relations.
		Edges []struct {
			From     int    `json:"from"`
			FromRepo string `json:"from_repo,omitempty"`
			To       int    `json:"to"`
			ToRepo   string `json:"to_repo,omitempty"`
			Kind     string `json:"kind"`
			Critical bool   `json:"critical"`
		} `json:"edges,omitempty"`
		Truncated bool `json:"truncated"`
	}
	if err := c.Call(r.Context(), "issue_graph", map[string]any{"all": true}, &graph); err != nil {
		roomTaskError(w, err)
		return
	}
	for i := range graph.Nodes {
		decorate(&graph.Nodes[i])
	}
	if r.URL.Query().Get("scope") == "repository" {
		writeJSON(w, 200, graph)
		return
	}
	if repositoryWork {
		writeJSON(w, 200, graph.Nodes)
		return
	}
	linked := linkedByDiscussion
	for _, item := range room.ScionWork {
		linked[item.Number] = true
	}
	if room.IsOnDemand() && h.roomTaskSvc != nil {
		for _, t := range h.roomTaskSvc.List(room.ID) {
			if t.ScionIssue > 0 {
				linked[t.ScionIssue] = true
			}
		}
	}
	nodes := []scionIssue{}
	for _, node := range graph.Nodes {
		if linked[node.Number] {
			nodes = append(nodes, node)
			delete(linked, node.Number)
		}
	}
	for n := range linked {
		issue, err := scionGet(r.Context(), c, n)
		if err != nil {
			roomTaskError(w, err)
			return
		}
		decorate(&issue)
		issue.Linked = true
		nodes = append(nodes, issue)
	}
	writeJSON(w, 200, nodes)
}
func (h *Handler) handleScionArtifact(w http.ResponseWriter, r *http.Request) {
	room, ok := h.scionPlanRoom(w, r)
	if !ok {
		return
	}
	t, found := h.roomTaskSvc.Get(room.ID, pathValue(r, "task_id"))
	if !found || t.ScionCommit == "" || t.ScionCommit != r.URL.Query().Get("commit") {
		http.Error(w, "checkpoint unavailable", 404)
		return
	}
	ctx := r.Context()
	c, err := h.connectScion(ctx, room)
	if err != nil {
		roomTaskError(w, err)
		return
	}
	defer c.Close()
	if r.URL.Query().Get("diff") == "1" {
		var diff struct {
			Files []struct{ Path, Patch string }
		}
		err = c.Call(ctx, "diff", map[string]any{"from": t.ScionCommit + "~1", "to": t.ScionCommit, "path": t.ScionPath}, &diff)
		if err != nil {
			roomTaskError(w, err)
			return
		}
		for _, f := range diff.Files {
			if f.Path == t.ScionPath {
				writeJSON(w, 200, map[string]string{"content": f.Patch})
				return
			}
		}
		writeJSON(w, 200, map[string]string{"content": ""})
		return
	}
	content, err := scionRead(ctx, c, t.ScionCommit, t.ScionPath)
	if err != nil {
		roomTaskError(w, err)
		return
	}
	writeJSON(w, 200, map[string]string{"content": content})
}
