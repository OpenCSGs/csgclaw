package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/im"
	"csgclaw/internal/roomtask"
	"csgclaw/internal/taskcore"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestScionCallErrorKeepsReasonsPrivate(t *testing.T) {
	const private = "private-run-do-not-expose"
	for _, tc := range []struct{ tool, detail, want string }{
		{"issue_update", "unknown assignee", "Hub profile"},
		{"issue_create", "PermissionDenied: cannot set assignees", "repository permissions"},
		{"agent_registry_invoke", "DELEGATION_DENIED", "agent permissions"},
		{"agent_registry_invoke", "PermissionDenied", "agent permissions"},
		{"issue_claim", "ALREADY_CLAIMED", "active claim"},
		{"issue_claim_heartbeat", "CLAIM_LOST", "Stop work"},
		{"issue_update", "unexpected failure", "Check permission"},
	} {
		result := &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: tc.detail + " " + private}}}
		structured := &mcp.CallToolResult{IsError: true, StructuredContent: map[string]any{"reason": tc.detail, "error": private}}
		for _, err := range []error{scionCallError(tc.tool, result, nil), scionCallError(tc.tool, structured, nil), scionCallError(tc.tool, nil, errors.New(tc.detail+" "+private))} {
			if !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), private) {
				t.Errorf("unsafe or missing reason for %s: %v", tc.tool, err)
			}
		}
	}
}

type testScion struct {
	branches        map[string]string
	review          scionDeliveryReview
	mergeBase       string
	otherReviews    map[int]scionDeliveryReview
	failComplete    bool
	failSubmit      bool
	failReviewRead  bool
	loseSubmitReply bool
	landDenied      bool
	failClose       bool
	reviews         int
	createdByKey    map[string]int
	issues          map[int]scionIssue
	graphEdges      []map[string]any
	deps            map[int][]int
	files           map[string]string
	publications    map[string]map[string]any
	claims          int
	commitAttempts  int
	commits, closed int
	mismatch        bool
	failRead        bool
	loseCommitReply bool
	nativeClaims    bool
	reviewKey       string
}

func (*testScion) Close() error { return nil }
func (s *testScion) Call(_ context.Context, name string, args map[string]any, dest any) error {
	n, _ := args["number"].(int)
	var reply any
	switch name {
	case "issue_claim_complete", "issue_claim_heartbeat", "issue_claim_release", "issue_claim_submit":
		if s.nativeClaims {
			issue := s.issues[n]
			if issue.Claim == nil {
				return errors.New("no active claim")
			}
			switch name {
			case "issue_claim_heartbeat":
				issue.Claim.Stage, _ = args["stage"].(string)
				issue.Claim.Progress, _ = args["progress"].(string)
				if commit, ok := args["commit"].(string); ok {
					issue.Progress = append(issue.Progress, scionProgress{
						Stage: issue.Claim.Stage, Created: int64(len(issue.Progress) + 1),
						Agent: issue.Claim.Agent, Branch: args["branch"].(string), Commit: commit, Summary: issue.Claim.Progress,
					})
				}
			case "issue_claim_release":
				issue.Claim, issue.Lane = nil, "ready"
			case "issue_claim_complete":
				if s.failComplete {
					return errors.New("claim completion unavailable")
				}
				issue.Claim, issue.Lane = nil, "ready"
			case "issue_claim_submit":
				if s.failSubmit || args["review"] != s.review.Number || s.review.State != "open" || len(issue.Progress) == 0 || issue.Progress[len(issue.Progress)-1].Commit != s.review.Head {
					return errors.New("submission unavailable")
				}
				issue.Claim, issue.Lane = nil, "verifying"
				issue.Submission = &scionSubmission{Review: s.review.Number, Phase: "submitted"}
				s.issues[n] = issue
				if s.loseSubmitReply {
					return errors.New("submission response lost")
				}
				reply = map[string]any{"issue": issue, "submission": map[string]any{"number": n, "run_id": "private-submission", "fencing_token": 9, "review": s.review.Number, "head": s.review.Head}}
			}
			s.issues[n] = issue
		}
		if reply == nil {
			return nil
		}
	case "merge_base":
		isBranchTip := func(revision any) bool {
			for _, tip := range s.branches {
				if tip == revision {
					return true
				}
			}
			return false
		}
		if isBranchTip(args["a"]) && isBranchTip(args["b"]) {
			base := args["a"].(string)
			if s.mergeBase != "" {
				base = s.mergeBase
			}
			reply = map[string]any{"bases": []string{base}}
			break
		}
		if args["b"] != s.review.Head || len(s.review.Revisions) == 0 || args["a"] != s.review.Revisions[0].Head {
			return errors.New("unexpected ancestry query")
		}
		reply = map[string]any{"bases": []string{s.mergeBase}}
	case "log":
		if dest == nil {
			return nil
		}
		var entries []map[string]any
		if entry := s.publications[args["revision"].(string)]; entry != nil {
			entries = append(entries, entry)
		}
		reply = map[string]any{"entries": entries}
	case "repo_list":
		if args["sort"] != "activity" || args["descending"] != true {
			return errors.New("expected most recently active repositories first")
		}
		reply = map[string]any{"repos": []map[string]any{
			{"name": "user/acme/demo", "mcp": scionOrigin + "/mcp/acme/demo", "last_activity_ms": 1234},
			{"name": "acme/archived", "archived": true}, {"name": "acme/private", "mcp": "https://example.org/mcp/acme/private"},
			{"name": "acme/removed", "deleted_at_ms": 42}, {"name": "acme/demo"}}}
	case "ref_list":
		var branches []map[string]string
		for b, id := range s.branches {
			branches = append(branches, map[string]string{"name": b, "changeset": id})
		}
		reply = map[string]any{"default_branch": "trunk", "branches": branches}
	case "branch_create":
		b := args["name"].(string)
		if s.branches[b] != "" || args["revision"] != s.branches["trunk"] && args["revision"] != s.branches["work"] {
			return errors.New("invalid branch creation")
		}
		s.branches[b] = args["revision"].(string)
		reply = map[string]string{"name": b, "changeset": s.branches[b]}
	case "review_create":
		if args["head"] != s.branches[args["source_branch"].(string)] || s.branches[args["target"].(string)] == "" {
			return errors.New("wrong review source or target")
		}
		key, _ := args["request_id"].(string)
		if s.nativeClaims && key != "" && key == s.reviewKey {
			reply = s.review
			break
		}
		s.reviewKey = key
		s.reviews++
		s.review = scionDeliveryReview{Number: s.reviews, Head: args["head"].(string), SourceBranch: args["source_branch"].(string), Target: args["target"].(string), State: "open"}
		reply = s.review
	case "review_get":
		if s.failReviewRead {
			return errors.New("review read unavailable")
		}
		if review, ok := s.otherReviews[n]; ok {
			reply = review
			break
		}
		if n != s.review.Number {
			return errors.New("unknown review")
		}
		reply = s.review
	case "review_push":
		if args["number"] != s.review.Number || args["expected_head"] != s.review.Head || args["head"] != s.branches[s.review.SourceBranch] || args["head"] == s.review.Head {
			return errors.New("review push did not match the expected head and source branch")
		}
		s.review.Head = args["head"].(string)
		s.review.Revisions = append(s.review.Revisions, scionReviewRevision{Revision: len(s.review.Revisions) + 1, Head: s.review.Head})
		reply = s.review
	case "review_land":
		if s.landDenied || args["delete_branch"] != false || args["expected_head"] != s.review.Head || n != s.review.Number {
			return errors.New("review land denied")
		}
		s.review.State = "landed"
		s.review.Landed = s.review.Head
		s.branches[s.review.Target] = s.review.Head
		for id, issue := range s.issues {
			if issue.Submission != nil && issue.Submission.Review == n {
				issue.Submission, issue.Lane = nil, "ready"
				s.issues[id] = issue
			}
		}
		reply = map[string]any{"action": "landed", "number": n, "tip": s.review.Head}
	case "list_dir":
		reply = map[string]any{"entries": []map[string]string{{"name": "a.md", "kind": "file"}}}
	case "issue_create":
		key := args["idempotency_key"].(string)
		if existing, found := s.createdByKey[key]; found {
			reply = s.issues[existing]
			break
		}
		if s.createdByKey == nil {
			s.createdByKey = make(map[string]int)
		}
		n = len(s.issues) + 1
		s.createdByKey[key] = n
		s.deps[n] = args["blocked_by"].([]int)
		kind, _ := args["kind"].(string)
		parent, _ := args["parent"].(int)
		title, _ := args["title"].(string)
		paths, _ := args["scope_paths"].([]string)
		assignees, _ := args["assignees"].([]string)
		s.issues[n] = scionIssue{Number: n, State: "open", Lane: "ready", Kind: kind, Parent: parent, Title: title, Paths: paths, Assignees: assignees}
		reply = s.issues[n]
	case "issue_list":
		if args["kind"] == "epic" && args["state"] == "all" && args["limit"] == 2000 {
			reply = map[string]any{"issues": []scionIssue{{Number: 16, Title: "Search", Body: "private", State: "closed"}}}
			break
		}
		if args["query"] != "body text" || args["state"] != "all" || args["limit"] != 2000 {
			return fmt.Errorf("unexpected search arguments: %v", args)
		}
		reply = map[string]any{"issues": []scionIssue{{Number: 2, Body: "body text"}}, "truncated": true}
	case "issue_graph":
		nodes := []scionIssue{s.issues[1]}
		if s.nativeClaims {
			nodes = make([]scionIssue, 0, len(s.issues))
			for _, issue := range s.issues {
				nodes = append(nodes, issue)
			}
			slices.SortFunc(nodes, func(a, b scionIssue) int { return a.Number - b.Number })
		}
		reply = map[string]any{"nodes": nodes, "edges": s.graphEdges, "truncated": false}
	case "issue_get":
		issue := s.issues[n]
		if issue.Kind == "epic" {
			issue.ChildSummary = &scionChildSummary{}
			for _, child := range s.issues {
				if child.Parent == n {
					issue.ChildSummary.Total++
					if child.State == "closed" && child.Reason == "completed" {
						issue.ChildSummary.Done++
					}
				}
			}
		}
		for _, dep := range s.deps[n] {
			if s.issues[dep].State != "closed" {
				issue.Lane = "blocked"
			}
		}
		reply = issue
	case "issue_comment":
		i, ok := s.issues[n]
		if !ok {
			return errors.New("issue not found")
		}
		comment := scionComment{ID: int64(len(i.Comments) + 1), Body: args["body"].(string), Author: "room-account"}
		i.Comments = append(i.Comments, comment)
		s.issues[n] = i
		reply = comment
	case "issue_claim_resume", "issue_claim":
		if name == "issue_claim_resume" {
			i := s.issues[n]
			if i.Submission == nil || args["run_id"] != "private-submission" || args["fencing_token"] != int64(9) {
				return errors.New("wrong submission handle")
			}
			i.Submission, i.Lane = nil, "ready"
			s.issues[n] = i
		}
		if s.nativeClaims {
			issue, ok := s.issues[n]
			if !ok || issue.Claim != nil || issue.State != "open" || issue.Lane != "ready" {
				return errors.New("issue unavailable")
			}
			issue.Claim = &scionIssueClaim{Agent: args["agent_name"].(string)}
			issue.Lane = "fixing"
			s.issues[n] = issue
		}
		s.claims++
		reply = map[string]any{"claim": map[string]any{"number": n, "run_id": fmt.Sprintf("private-run-%d", s.claims), "fencing_token": s.claims}}
	case "commit":
		s.commitAttempts++
		branch := args["branch"].(string)
		parent := s.branches[branch]
		if branch == "trunk" || parent == "" || args["base"] != branch && args["base"] != parent {
			return errors.New("unexpected publication branch")
		}
		s.commits++
		revision := fmt.Sprintf("%066x", s.commits)
		if s.files == nil {
			s.files = make(map[string]string)
		}
		for _, file := range args["files"].([]map[string]string) {
			s.files[revision+"/"+file["path"]] = file["content"]
		}
		s.branches[branch] = revision
		if s.publications == nil {
			s.publications = make(map[string]map[string]any)
		}
		s.publications[revision] = map[string]any{"id": revision, "parents": []string{parent}, "message": args["message"]}
		if s.loseCommitReply {
			return errors.New("publication response lost")
		}
		reply = map[string]any{"landed": map[string]any{"branch": args["branch"], "tip": revision}}
	case "read_file":
		if s.failRead {
			return errors.New("verification read failed")
		}
		path := args["path"].(string)
		body, ok := s.files[args["revision"].(string)+"/"+path]
		if !ok {
			return errors.New("missing file")
		}
		if s.mismatch {
			body = "different"
		}
		reply = map[string]any{"path": path, "content": body}
	case "issue_update":
		i, ok := s.issues[n]
		if !ok {
			return errors.New("issue not found")
		}
		if state, ok := args["state"].(string); ok {
			if state == "closed" && s.failClose {
				return errors.New("closure unavailable")
			}
			i.State = state
			i.Reason, _ = args["close_reason"].(string)
			i.ClosedBy, i.ClosedAt = "", 0
			if state == "closed" {
				s.closed++
				i.ClosedBy, i.ClosedAt = "room-account", 2300
				i.Timeline = append(i.Timeline, scionIssueEvent{Kind: "closed", Actor: i.ClosedBy, Detail: i.Reason})
			} else {
				i.Timeline = append(i.Timeline, scionIssueEvent{Kind: "reopened", Actor: "room-account"})
			}
		}
		if title, ok := args["title"].(string); ok {
			i.Title = title
		}
		if body, ok := args["body"].(string); ok {
			i.Body = body
		}
		if status, ok := args["test_status"].(string); ok {
			i.TestStatus = status
		}
		if assignees, ok := args["assignees"].([]string); ok {
			i.Assignees = slices.Clone(assignees)
		}
		s.issues[n] = i
		reply = i
	default:
		return fmt.Errorf("unexpected call %s", name)
	}
	if dest == nil {
		return nil
	}
	data, err := json.Marshal(reply)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, dest)
}

func TestScionIssueDetailsUpdateThroughNativeLifecycle(t *testing.T) {
	svc := im.NewService()
	room, err := svc.CreateRoom(im.CreateRoomRequest{
		Type: apitypes.RoomTypeScion, CreatorID: svc.CurrentUserID(), Title: "Scion", ScionRepository: "acme/demo",
	})
	if err != nil {
		t.Fatal(err)
	}
	h := &Handler{im: svc}
	remote := &testScion{issues: map[int]scionIssue{
		7: {Number: 7, State: "open", Title: "Review", Body: "Initial description", Acceptance: "Check upstream"},
	}}
	h.scionRooms.connect = func(context.Context, apitypes.Room) (scionClient, error) { return remote, nil }
	routes := h.Routes()
	patch := func(body, agent string, status int) scionIssue {
		t.Helper()
		req := httptest.NewRequest(http.MethodPatch, "/api/v1/rooms/"+room.ID+"/scion/issues/7", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-CSGClaw-Caller-Agent", agent)
		out := httptest.NewRecorder()
		routes.ServeHTTP(out, req)
		if out.Code != status {
			t.Fatalf("PATCH %s: got %d, want %d: %s", body, out.Code, status, out.Body.String())
		}
		var issue scionIssue
		if status == http.StatusOK {
			if err := json.NewDecoder(out.Body).Decode(&issue); err != nil {
				t.Fatal(err)
			}
		}
		return issue
	}
	patch(`{"state":"closed"}`, "", http.StatusBadRequest)
	patch(`{"state":"closed","close_reason":"not_planned"}`, "dev", http.StatusForbidden)
	closed := patch(`{"state":"closed","close_reason":"not_planned"}`, "", http.StatusOK)
	if closed.State != "closed" || closed.Reason != "not_planned" || closed.ClosedBy != "room-account" ||
		closed.ClosedAt == 0 || len(closed.Timeline) != 1 {
		t.Fatalf("native closure not reflected: %+v", closed)
	}
	patch(`{"state":"closed","close_reason":"not_planned"}`, "", http.StatusOK)
	patch(`{"state":"closed","close_reason":"completed"}`, "", http.StatusConflict)
	if remote.closed != 1 {
		t.Fatalf("close was repeated upstream %d times", remote.closed)
	}
	reopened := patch(`{"state":"open"}`, "", http.StatusOK)
	if reopened.State != "open" || reopened.Reason != "" || reopened.ClosedBy != "" || reopened.ClosedAt != 0 ||
		len(reopened.Timeline) != 2 || reopened.Timeline[1].Kind != "reopened" {
		t.Fatalf("native reopen not reflected: %+v", reopened)
	}
	edited := patch(`{"title":" Updated title ","body":"","test_status":"test"}`, "", http.StatusOK)
	if edited.Title != "Updated title" || edited.Body != "" || edited.TestStatus != "test" || edited.Acceptance != "Check upstream" {
		t.Fatalf("unexpected issue after editing: %+v", edited)
	}
}

func TestScionRoomApprovalAndVerifiedJoin(t *testing.T) {
	t.Run("independent branches", func(t *testing.T) { testScionJoin(t, "") })
	t.Run("legacy fixed branch", func(t *testing.T) { testScionJoin(t, "task/demo") })
}
func testScionJoin(t *testing.T, fixed string) {
	messages := im.NewService()
	agents := []string{"dev", "docs", "qa"}
	for _, id := range agents {
		if _, _, err := messages.EnsureAgentUser(im.EnsureAgentUserRequest{ID: id, Name: id, Role: "worker"}); err != nil {
			t.Fatal(err)
		}
	}
	room, err := messages.CreateRoom(im.CreateRoomRequest{Title: "Room", CreatorID: "admin", MemberIDs: agents, Type: apitypes.RoomTypeOnDemand})
	if err != nil {
		t.Fatal(err)
	}
	// Restore an existing hosted plan from the previous room format.
	state := messages.Bootstrap()
	for i := range state.Rooms {
		if state.Rooms[i].ID == room.ID {
			state.Rooms[i].ScionRepository = "acme/demo"
			state.Rooms[i].ScionBranch = fixed
		}
	}
	messages = im.NewServiceFromBootstrap(state)
	done := make(chan struct{})
	defer close(done)
	h := &Handler{im: messages, participantBridge: im.NewParticipantBridge(""), eventStreamShutdown: done}
	h.SetRoomTaskCore(taskcore.NewService())
	base := strings.Repeat("a", 66)
	remote := &testScion{branches: map[string]string{"trunk": base, "task/demo": base}, issues: map[int]scionIssue{}, deps: map[int][]int{}, files: map[string]string{}}
	h.scionRooms.connect = func(context.Context, apitypes.Room) (scionClient, error) { return remote, nil }
	root, err := h.roomTaskSvc.Create(room.ID, "msg", "admin", "Build", "")
	if err != nil {
		t.Fatal(err)
	}
	routes := h.Routes()
	call := func(method, resource, actor string, payload any, success bool) string {
		t.Helper()
		data, _ := json.Marshal(payload)
		out := httptest.NewRecorder()
		req := httptest.NewRequest(method, "/api/v1/rooms/"+room.ID+"/tasks/"+resource, bytes.NewReader(data))
		req.Header.Set("X-CSGClaw-Caller-Agent", actor)
		routes.ServeHTTP(out, req)
		if (out.Code == 200) != success || strings.Contains(out.Body.String(), "private-run") {
			t.Fatalf("%s %s: %d %s", method, resource, out.Code, out.Body.String())
		}
		return out.Body.String()
	}
	plan := apitypes.PlanRoomTaskRequest{AutoStart: true, Summary: "Join", Tasks: []apitypes.RoomTaskPlanItem{
		{IDRef: "a", Title: "dev", AssignedTo: "pt-dev", ScionPath: "demo/a.md"},
		{IDRef: "b", Title: "docs", AssignedTo: "pt-docs", ScionPath: "demo/b.md"},
		{IDRef: "c", Title: "qa", AssignedTo: "pt-qa", DependsOnRefs: []string{"a", "b"}},
	}}
	call("POST", root.ID+"/plan", "", plan, true)
	ids := map[string]string{}
	for _, task := range h.roomTaskSvc.List(room.ID) {
		if task.ParentID == root.ID {
			ids[task.Title] = task.ID
			if task.Attempt != 0 || task.ScionApproved {
				t.Fatal("unapproved plan started")
			}
		}
	}
	get := func(name string) taskcore.Task {
		item, ok := h.roomTaskSvc.Get(room.ID, ids[name])
		if !ok {
			t.Fatal("missing task", name)
		}
		return item
	}
	approve := map[string]any{"task_ids": []string{ids["qa"], ids["dev"], ids["docs"]}}
	call("POST", root.ID+"/scion", "agent-manager", approve, false)
	call("POST", root.ID+"/scion", "", map[string]any{"task_ids": []string{ids["qa"]}}, false)
	call("POST", ids["dev"]+"/dispatch", "", map[string]string{}, false)
	if len(remote.issues) != 0 {
		t.Fatal("remote mutation before approval")
	}
	call("POST", root.ID+"/scion", "", approve, true)
	if !slices.Equal(remote.deps[get("qa").ScionIssue], []int{get("dev").ScionIssue, get("docs").ScionIssue}) || get("dev").Attempt != 1 || get("docs").Attempt != 1 || get("qa").Attempt != 0 {
		t.Fatal("unexpected DAG", remote.deps, h.roomTaskSvc.List(room.ID))
	}
	for i, agent := range agents {
		id, actor := ids[agent], "agent-"+agent
		call("POST", id+"/claim", actor, map[string]int{"attempt": 1}, true)
		payload := map[string]any{"status": "completed", "result": "body-" + agent, "attempt": 1}
		if i == 0 {
			remote.mismatch = true
			call("PATCH", id, actor, payload, false)
			if get(agent).ScionCommit != "" || get(agent).Status != taskcore.StatusInProgress {
				t.Fatal("unverified checkpoint accepted")
			}
			remote.mismatch = false
		}
		call("PATCH", id, actor, payload, true)
		call("PATCH", id, actor, payload, true)
		task := get(agent)
		if task.Status != taskcore.StatusReview || task.ScionCommit == "" || remote.commits != i+1 {
			t.Fatal("missing or duplicated checkpoint", task)
		}
		if i < 2 && get("qa").Attempt != 0 {
			t.Fatal("premature join")
		}
		call("GET", id+"/artifact?commit=other", "", nil, false)
		if !strings.Contains(call("GET", id+"/artifact?commit="+task.ScionCommit, "", nil, true), "body-"+agent) {
			t.Fatal("wrong preview")
		}
		call("POST", id+"/review", "", map[string]any{"attempt": 1, "accept": true, "summary": "ok"}, true)
		call("POST", root.ID+"/scion", "", approve, true)
		if i == 0 && get("qa").Attempt != 0 || i > 0 && get("qa").Attempt != 1 {
			t.Fatal("join was early or repeated")
		}
	}
	if fixed == "" {
		if len(remote.branches) != 5 || remote.branches["trunk"] != base || remote.branches[get("dev").ScionBranch] != get("dev").ScionCommit || get("docs").ScionBranch == get("dev").ScionBranch || get("qa").ScionBase != base {
			t.Fatal("lost branch isolation", remote.branches)
		}
		dev := get("dev")
		if remote.reviews != 0 {
			t.Fatal("approval must not open a review")
		}
		review := dev.ID + "/scion/review"
		request := map[string]string{"target": "trunk", "commit": dev.ScionCommit}
		call("POST", review, "agent-manager", request, false)
		call("POST", review, "", map[string]string{"target": "trunk", "commit": "stale"}, false)
		call("POST", review, "", request, true)
		call("POST", review, "", request, true)
		if remote.reviews != 1 || get("dev").ScionReview != 1 || get("dev").ScionReviewTarget != "trunk" {
			t.Fatal("missing or repeated review")
		}
		ctx, err := h.participantBridge.RoomContext(roomtask.TurnContextRequest{RoomID: room.ID, ParticipantID: "pt-qa", TaskID: ids["qa"], SourceID: "test"})
		if err != nil || !ctx.ScionWorkspace || !strings.Contains(ctx.SnapshotJSON, dev.ScionBranch) || !strings.Contains(ctx.SnapshotJSON, get("docs").ScionCommit) {
			t.Fatal("missing predecessor versions", err)
		}
		if !ctx.Skip {
			t.Fatal("completed QA task was eligible for execution")
		}
	} else if len(remote.branches) != 2 || get("dev").ScionBranch != fixed {
		t.Fatal("legacy branch changed")
	}
	if remote.closed != 3 || len(remote.issues) != 3 {
		t.Fatal("expected one issue per delivery")
	}
}

func TestScionRoomScope(t *testing.T) {
	req := apitypes.CreateRoomRequest{Type: apitypes.RoomTypeOnDemand, ScionRepository: "https://scion.opencsg.com/acme/demo", ScionBranch: "task/demo"}
	if err := validateScionRoom(&req); err != nil || req.ScionRepository != "acme/demo" {
		t.Fatal("repository URL", err)
	}
	req.Type = apitypes.RoomTypeAutonomous
	if validateScionRoom(&req) == nil {
		t.Fatal("legacy fixed branches are limited to on-demand rooms")
	}
	req.ScionBranch = ""
	if validateScionRoom(&req) == nil {
		t.Fatal("roundtable accepted a Scion repository")
	}
	req.Type = apitypes.RoomTypeScion
	if err := validateScionRoom(&req); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/file", "../file", "a/../file", ".git/config", "a/**", "a\\file"} {
		if checkScionPlan([]roomtask.PlanItem{{ScionPath: path}}, "p") == nil {
			t.Fatal("accepted path", path)
		}
	}
}

func TestScionRemoteRepositoryAndFiles(t *testing.T) {
	svc := im.NewService()
	room, err := svc.CreateRoom(im.CreateRoomRequest{Type: apitypes.RoomTypeScion, CreatorID: "admin", Title: "remote", ScionRepository: "acme/demo"})
	if err != nil {
		t.Fatal(err)
	}
	h := &Handler{im: svc}
	h.SetRoomTaskCore(taskcore.NewService())
	rev := strings.Repeat("a", 66)
	connect := func(_ context.Context, target apitypes.Room) (scionClient, error) {
		if target.ScionRepository != "" && target.ScionRepository != "acme/demo" {
			t.Fatal("wrong repository")
		}
		return &testScion{
			nativeClaims: true,
			issues: map[int]scionIssue{
				1: {Number: 1, State: "open", Title: "outside plan", Paths: []string{"a.md"}},
				2: {Number: 2, State: "open", Layer: 1, IsHandoff: true, MilestoneTitle: "Beta"},
			},
			graphEdges: []map[string]any{{
				"from": 1, "from_repo": "acme/demo", "to": 2, "to_repo": "acme/demo", "kind": "blocked_by", "critical": true,
			}},
			branches: map[string]string{"trunk": rev}, files: map[string]string{rev + "/a.md": "remote content"},
		}, nil
	}
	routes := h.Routes()
	check := func(url, actor string, code int, expected string) {
		t.Helper()
		req := httptest.NewRequest("GET", "/api/v1/"+url, nil)
		req.Header.Set("X-CSGClaw-Caller-Agent", actor)
		out := httptest.NewRecorder()
		routes.ServeHTTP(out, req)
		if out.Code != code || !strings.Contains(out.Body.String(), expected) {
			t.Fatalf("%s: %d %s", url, out.Code, out.Body.String())
		}
	}
	check("connectors/scion/repositories", "", 401, `"code":"scion_account_required"`)
	h.scionRooms.connect = connect
	check("connectors/scion/repositories", "", 200, `"repos":["acme/demo"]`)
	check("connectors/scion/repositories", "", 200, `"last_activity_ms":{"acme/demo":1234}`)
	check("connectors/scion/repositories", "agent-dev", 403, "")
	check("rooms/"+room.ID+"/scion?scope=repository", "", 200, "outside plan")
	check("rooms/"+room.ID+"/scion?scope=repository", "", 200, `"milestone_title":"Beta","is_handoff":true`)
	check("rooms/"+room.ID+"/scion?scope=epics", "", 200, `{"issues":[{"number":16,"title":"Search"}],"truncated":false}`)
	check("rooms/"+room.ID+"/scion?scope=epics", "agent-dev", 403, "")
	check("rooms/"+room.ID+"/scion?scope=search&query=body+text", "", 200, `{"issues":[{"number":2}],"truncated":true}`)
	check("rooms/"+room.ID+"/scion?scope=search&query=+", "", 400, "")
	check("rooms/"+room.ID+"/scion?scope=search&query=body", "agent-dev", 403, "")
	check("rooms/"+room.ID+"/scion?scope=repository", "", 200, `"edges":[{"from":1,"from_repo":"acme/demo","to":2,"to_repo":"acme/demo","kind":"blocked_by","critical":true}]`)
	check("rooms/"+room.ID+"/scion?issue=1", "", 200, "a.md")
	check("rooms/"+room.ID+"/scion?scope=repository", "agent-dev", 403, "")
	endpoint := "rooms/" + room.ID + "/scion/files?operation="
	check(endpoint+"refs", "", 200, "trunk")
	check(endpoint+"list&revision="+rev, "", 200, "a.md")
	check(endpoint+"read&revision="+rev+"&path=a.md", "", 200, "remote content")
	check(endpoint+"read&revision="+rev+"&path=../a.md", "", 409, "")
	check(endpoint+"read&revision=trunk&path=a.md", "", 409, "")
	check(endpoint+"read&revision="+rev+"&path=a.md", "agent-dev", 403, "")
}

func TestPostScionRepositoryIssueComment(t *testing.T) {
	svc := im.NewService()
	room, err := svc.CreateRoom(im.CreateRoomRequest{
		Type: apitypes.RoomTypeScion, CreatorID: svc.CurrentUserID(), Title: "Scion", ScionRepository: "acme/demo",
	})
	if err != nil {
		t.Fatal(err)
	}
	remote := &testScion{issues: map[int]scionIssue{7: {Number: 7, State: "closed", Title: "Existing repository issue"}}}
	h := &Handler{im: svc}
	h.scionRooms.connect = func(_ context.Context, got apitypes.Room) (scionClient, error) {
		if got.ID != room.ID || got.ScionRepository != "acme/demo" {
			t.Fatalf("unexpected room binding: %s %s", got.ID, got.ScionRepository)
		}
		return remote, nil
	}
	routes := h.Routes()
	endpoint := "/api/v1/rooms/" + room.ID + "/scion"
	for _, tc := range []struct {
		number, contentType, actor, payload string
		status                              int
	}{
		{"7", "application/json", "", `{"body":"  已核对交付  "}`, http.StatusCreated},
		{"7", "application/json", "agent-dev", `{"body":"agent comment"}`, http.StatusForbidden},
		{"7", "text/plain", "", `{"body":"wrong content type"}`, http.StatusUnsupportedMediaType},
		{"7", "application/json", "", `{"body":" "}`, http.StatusBadRequest},
		{"0", "application/json", "", `{"body":"bad number"}`, http.StatusBadRequest},
		{"8", "application/json", "", `{"body":"missing issue"}`, http.StatusConflict},
	} {
		req := httptest.NewRequest(http.MethodPost, endpoint+"/issues/"+tc.number+"/comments", strings.NewReader(tc.payload))
		req.Header.Set("Content-Type", tc.contentType)
		req.Header.Set("X-CSGClaw-Caller-Agent", tc.actor)
		out := httptest.NewRecorder()
		routes.ServeHTTP(out, req)
		if out.Code != tc.status {
			t.Fatalf("%+v: got %d %s", tc, out.Code, out.Body.String())
		}
		if out.Code == http.StatusCreated {
			var comment scionComment
			if err := json.Unmarshal(out.Body.Bytes(), &comment); err != nil ||
				comment != (scionComment{ID: 1, Author: "room-account", Body: "已核对交付"}) {
				t.Fatalf("unexpected comment response: %s", out.Body.String())
			}
		}
	}
	out := httptest.NewRecorder()
	routes.ServeHTTP(out, httptest.NewRequest(http.MethodGet, endpoint+"?issue=7", nil))
	var issue scionIssue
	if err := json.Unmarshal(out.Body.Bytes(), &issue); out.Code != http.StatusOK || err != nil ||
		len(issue.Comments) != 1 || issue.Comments[0].Body != "已核对交付" {
		t.Fatalf("unexpected issue readback: %d %s", out.Code, out.Body.String())
	}
}

func TestScionConversationWorkspace(t *testing.T) {
	for _, direct := range []bool{false, true} {
		kind := apitypes.RoomTypeScion
		if direct {
			kind = apitypes.RoomTypeFree
		}
		req := apitypes.CreateRoomRequest{Title: "workspace", Type: kind, CreatorID: "admin", MemberIDs: []string{"dev"}, IsDirect: direct, TaskSession: true, ScionRepository: "acme/demo"}
		if err := validateScionRoom(&req); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), "state.json")
		svc, err := im.NewServiceFromPath(path)
		if err != nil {
			t.Fatal(err)
		}
		if !direct {
			if _, _, err := svc.EnsureAgentUser(im.EnsureAgentUserRequest{ID: "qa", Name: "QA", Role: "worker"}); err != nil {
				t.Fatal(err)
			}
			if _, _, err := svc.EnsureAgentUser(im.EnsureAgentUserRequest{ID: "writer", Name: "Writer", Role: "worker"}); err != nil {
				t.Fatal(err)
			}
			req.MemberIDs = append(req.MemberIDs, "writer", "qa")
			req.CoordinatorID = "qa"
		}
		if _, _, err := svc.EnsureAgentUser(im.EnsureAgentUserRequest{ID: "dev", Name: "dev", Role: "worker"}); err != nil {
			t.Fatal(err)
		}
		room, err := svc.CreateRoom(req)
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan struct{})
		defer close(done)
		h := &Handler{im: svc, eventStreamShutdown: done, participantBridge: im.NewParticipantBridge("")}
		base := strings.Repeat("a", 66)
		remote := &testScion{branches: map[string]string{"trunk": base}, issues: map[int]scionIssue{}, deps: map[int][]int{}, files: map[string]string{base + "/README.md": "remote"}, nativeClaims: !direct}
		h.scionRooms.connect = func(_ context.Context, target apitypes.Room) (scionClient, error) {
			if target.ScionRepository != "acme/demo" {
				t.Fatal("wrong repository")
			}
			return remote, nil
		}
		notice, err := svc.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: "admin", Content: "Document the API"})
		if err != nil {
			t.Fatal(err)
		}
		for _, member := range req.MemberIDs {
			turn, err := h.roomExecutionContext(roomtask.TurnContextRequest{RoomID: room.ID, ParticipantID: member, SourceID: notice.ID})
			if !direct && svc.ResolveUserID(member) != room.CoordinatorID {
				if err != nil || !turn.Skip {
					t.Fatalf("non-coordinator %s was admitted: %+v %v", member, turn, err)
				}
				continue
			}
			if err != nil || !turn.ScionWorkspace || (!direct && (turn.Role != roomtask.TurnRoleScion || turn.Notification == nil ||
				!strings.Contains(turn.TurnJSON, `"addressed_to_you":true`))) {
				t.Fatalf("%s did not receive the Scion turn: %+v %v", member, turn, err)
			}
			var scope struct {
				Dir  string `json:"workspace_dir"`
				Repo string `json:"scion_repository"`
			}
			if err := json.Unmarshal([]byte(turn.ScopeJSON), &scope); err != nil || scope.Dir != filepath.Join(filepath.Dir(path), "workspaces", room.ID) || scope.Repo != "acme/demo" {
				t.Fatalf("%s received the wrong workspace: %+v %v", member, scope, err)
			}
		}
		ctx := context.Background()
		if _, err := h.scionConversation(ctx, room.ID, "stranger", scionWorkInput{Operation: "list"}, true); err == nil {
			t.Fatal("non-member access")
		}
		if _, err := h.scionConversation(ctx, room.ID, "dev", scionWorkInput{Operation: "read", Path: "README.md"}, true); err != nil {
			t.Fatal(err)
		}
		if _, err := h.scionConversation(ctx, room.ID, "dev", scionWorkInput{Operation: "claim", Number: 42}, false); err == nil {
			t.Fatal("foreign issue claim")
		}
		for _, op := range []string{"create", "comment", "comment", "claim", "progress", "deliver", "deliver", "close"} {
			actor := "dev"
			if !direct && op == "create" {
				if _, err := h.scionConversation(ctx, room.ID, actor, scionWorkInput{Operation: op, Title: "Stray", Path: "stray.md"}, false); err == nil {
					t.Fatal("worker created a new unstaged issue")
				}
				actor = "qa"
			}
			result, err := h.scionConversation(ctx, room.ID, actor, scionWorkInput{Operation: op, Title: "Document feature", Body: "Check the API response", Number: 1, Path: "a.md", Stage: "test", Progress: "Testing", Content: "Done", OwnerID: "dev", Outcome: "branch_only"}, false)
			if err != nil {
				t.Fatalf("%s %s: %v", kind, op, err)
			}
			if !direct && op == "create" {
				_, err := h.scionConversation(ctx, room.ID, "qa", scionWorkInput{Operation: "claim", Number: 1}, false)
				if err == nil || !strings.Contains(err.Error(), "coordinator delegates execution") {
					t.Fatalf("coordinator claim was not denied: %v", err)
				}
				_, err = h.scionConversation(ctx, room.ID, "writer", scionWorkInput{Operation: "claim", Number: 1}, false)
				if err == nil || !strings.Contains(err.Error(), "assigned to another Scion identity") || remote.claims != 0 {
					t.Fatalf("claim by a different worker reached Scion: %v, claims=%d", err, remote.claims)
				}
			}
			out, _ := json.Marshal(result)
			if strings.Contains(string(out), "private-run") {
				t.Fatal("leaked lease")
			}
		}
		reader := req.MemberIDs[len(req.MemberIDs)-1]
		details, err := h.scionConversation(ctx, room.ID, reader, scionWorkInput{Operation: "issue", Number: 1}, true)
		if err != nil {
			t.Fatal(err)
		}
		comments := details.(scionIssue).Comments
		if len(comments) != 1 || comments[0].Body != "dev: Check the API response" {
			t.Fatalf("expected one attributed handoff: %+v", comments)
		}
		if _, err := h.scionConversation(ctx, room.ID, "dev", scionWorkInput{Operation: "comment", Number: 42, Body: "handoff"}, false); err == nil {
			t.Fatal("comment on unrelated issue")
		}
		current, _ := svc.Room(room.ID)
		validCheckpoint := len(current.ScionWork) == 1 && current.ScionWork[0].Commit != ""
		if !direct {
			validCheckpoint = len(current.ScionWork) == 0 && repositoryScionCheckpoint(details.(scionIssue)).Commit != ""
		}
		if !validCheckpoint || remote.closed != 1 || remote.commits != 1 || remote.branches["trunk"] != base {
			t.Fatal("missing checkpoint or duplicate publication")
		}
		if !direct {
			work := func(actor, op string) (any, error) {
				return h.scionConversation(ctx, room.ID, actor, scionWorkInput{Number: 1, ReviewNumber: 1, Operation: op, SourceID: notice.ID, Body: "Delivery merged"}, false)
			}
			if _, err := work("qa", "report"); err == nil {
				t.Fatal("reported completion before PR creation")
			}
			for _, actor := range []string{"dev", "qa"} {
				if _, err := work(actor, "open_review"); err != nil {
					t.Fatal(err)
				}
			}
			if remote.reviews != 1 {
				t.Fatal("duplicate review on retry")
			}
			remote.landDenied = true
			if _, err := work("dev", "merge_review"); err == nil {
				t.Fatal("permission denial lost")
			}
			if _, err := work("qa", "report"); err == nil {
				t.Fatal("reported completion of an open PR")
			}
			remote.landDenied = false
			for _, actor := range []string{"dev", "qa"} {
				got, err := work(actor, "merge_review")
				if err != nil || got.(scionDeliveryReview).State != "landed" {
					t.Fatalf("merge: %v %v", got, err)
				}
			}
			result, err := work("qa", "report")
			if err != nil {
				t.Fatal(err)
			}
			msg := result.(im.Message)
			if msg.RelatesTo != nil || len(msg.Mentions) != 1 || msg.Mentions[0].ID != svc.CurrentUserID() {
				t.Fatal("final report did not mention requester in main chat")
			}
		}
		for _, url := range []string{"/scion", "/scion/files?operation=refs", "/scion?scope=repository"} {
			r := httptest.NewRequest("GET", "/api/v1/rooms/"+room.ID+url, nil)
			w := httptest.NewRecorder()
			h.Routes().ServeHTTP(w, r)
			if w.Code != 200 {
				t.Fatalf("%s: %d %s", url, w.Code, w.Body.String())
			}
		}
		args := map[string]any{"room_id": "another"}
		if err := h.scopeAppPlatformRoomConversation("dev", "room_scion_work", "csgclaw-im:dev:room:"+room.ID, "", args); err == nil {
			t.Fatal("cross-room operation")
		}
	}
}

func TestScionRepositoryIssueLifecycleInNewRoom(t *testing.T) {
	h := newAppTaskTestHandler(t)
	room, err := h.im.CreateRoom(im.CreateRoomRequest{
		Title: "Existing issue", Type: apitypes.RoomTypeScion, CreatorID: "admin",
		MemberIDs: []string{"dev", "qa", "manager"}, CoordinatorID: "manager", ScionRepository: "acme/demo",
	})
	if err != nil {
		t.Fatal(err)
	}
	commit := strings.Repeat("a", 66)
	remote := &testScion{
		nativeClaims: true,
		branches:     map[string]string{"trunk": strings.Repeat("b", 66), "feature/frontend": commit},
		issues: map[int]scionIssue{
			14: {Number: 14, Title: "Existing frontend work", State: "open", Lane: "ready"},
			15: {Number: 15, Title: "Dependent work", State: "open", Lane: "ready"},
		},
		deps: map[int][]int{15: {14}},
	}
	h.scionRooms.connect = func(context.Context, apitypes.Room) (scionClient, error) { return remote, nil }
	work := func(actor string, in scionWorkInput) scionIssue {
		t.Helper()
		result, err := h.scionConversation(t.Context(), room.ID, actor, in, false)
		if err != nil {
			t.Fatalf("%s #%d: %v", in.Operation, in.Number, err)
		}
		return result.(scionIssue)
	}
	result, err := h.scionConversation(t.Context(), room.ID, "dev", scionWorkInput{Operation: "issues"}, true)
	if err != nil {
		t.Fatal(err)
	}
	graph := result.(struct {
		Nodes     []scionIssue `json:"nodes"`
		Truncated bool         `json:"truncated"`
	})
	if len(graph.Nodes) != 2 {
		t.Fatalf("a fresh room must discover existing repository work: %+v", graph.Nodes)
	}
	deny := func(actor string, in scionWorkInput, reason string) {
		t.Helper()
		_, err := h.scionConversation(t.Context(), room.ID, actor, in, false)
		if err == nil || !strings.Contains(err.Error(), reason) {
			t.Fatalf("%s #%d by %s: expected %q, got %v", in.Operation, in.Number, actor, reason, err)
		}
	}
	claim14 := scionWorkInput{Operation: "claim", Number: 14}
	claim15 := scionWorkInput{Operation: "claim", Number: 15}
	assign14 := scionWorkInput{Operation: "assign", Number: 14, OwnerID: "dev"}
	assign15 := scionWorkInput{Operation: "assign", Number: 15, OwnerID: "qa"}
	deny("manager", claim14, "delegates execution")
	deny("dev", claim15, "not ready for a claim")
	deny("qa", scionWorkInput{Operation: "progress", Number: 14, Stage: "plan", Progress: "Starting"}, "claim the repository issue")
	// A member can start existing, unassigned work without a coordinator write.
	for range 2 {
		got := work("dev", claim14)
		if got.Claim == nil || got.Claim.Agent != h.scionRoomAgentID("dev") || len(got.Assignees) != 0 || remote.claims != 1 {
			t.Fatalf("claim should reuse one lease without assigning the issue: %+v", got)
		}
	}
	deny("qa", claim14, "active claim")
	deny("qa", scionWorkInput{Operation: "release", Number: 14}, "claim the repository issue")
	work("dev", scionWorkInput{Operation: "progress", Number: 14, Stage: "impl", Progress: "Preparing work"})
	work("dev", scionWorkInput{Operation: "release", Number: 14})
	deny("dev", assign14, "only the room coordinator")
	deny("manager", scionWorkInput{Operation: "assign", Number: 14}, "active Agent in this room")
	deny("manager", scionWorkInput{Operation: "assign", Number: 14, OwnerID: "outsider"}, "active Agent in this room")
	if got := work("manager", assign15); got.Lane != "blocked" || !slices.Equal(got.Assignees, []string{h.scionRoomAgentID("qa")}) {
		t.Fatalf("assignment changed a blocked issue's readiness or failed to persist: %+v", got)
	}
	deny("qa", claim15, "not ready for a claim")
	work("manager", assign14)
	deny("qa", claim14, "assigned to another Scion identity")
	x := work("dev", claim14)
	if x.Number != 14 || x.Claim == nil || x.Claim.Agent != h.scionRoomAgentID("dev") {
		t.Fatalf("the original repository issue did not show its claimant: %+v", x)
	}
	delivery := scionWorkInput{Operation: "deliver", Number: 14, Branch: "feature/frontend", Revision: commit}
	for range 2 {
		if got := work("dev", delivery); got.Claim != nil || repositoryScionCheckpoint(got).Commit != commit {
			t.Fatalf("repository did not keep the original delivery: %+v", got)
		}
	}
	if dependent, err := scionGet(t.Context(), remote, 15); err != nil || dependent.Lane != "blocked" {
		t.Fatalf("delivery alone unlocked a dependency: %+v, %v", dependent, err)
	}
	deny("dev", scionWorkInput{Operation: "close", Number: 14}, "review is open")
	if _, err := h.scionConversation(t.Context(), room.ID, "manager", scionWorkInput{Operation: "merge_review", Number: 14}, false); err != nil {
		t.Fatal(err)
	}
	if closed := work("dev", scionWorkInput{Operation: "close", Number: 14}); closed.Reason != "completed" {
		t.Fatalf("original issue did not close: %+v", closed)
	}
	work("qa", claim15)
	assign15.OwnerID = "dev"
	deny("manager", assign15, "current coordinator turn")
	if got := remote.issues[15]; got.Claim == nil || got.Claim.Agent != h.scionRoomAgentID("qa") || !slices.Equal(got.Assignees, []string{h.scionRoomAgentID("qa")}) {
		t.Fatalf("unverified reassignment changed a live issue: %+v", got)
	}
	deny("dev", claim15, "active claim")
	work("qa", scionWorkInput{Operation: "release", Number: 15})
	work("manager", assign15)
	if got := work("dev", claim15); got.Claim == nil || got.Claim.Agent != h.scionRoomAgentID("dev") {
		t.Fatalf("replacement assignee could not claim the released issue: %+v", got)
	}
	saved, _ := h.im.Room(room.ID)
	if len(saved.ScionWork) != 0 || len(remote.issues) != 2 || remote.commits != 0 {
		t.Fatalf("repository execution produced room work or a replacement issue: %+v", saved.ScionWork)
	}
}

func TestScionConversationRecoversPublicationAfterRestart(t *testing.T) {
	for _, lostReply := range []bool{false, true} {
		t.Run(fmt.Sprintf("lost_reply=%t", lostReply), func(t *testing.T) {
			ctx := t.Context()
			path := filepath.Join(t.TempDir(), "state.json")
			svc, err := im.NewServiceFromPath(path)
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err := svc.EnsureAgentUser(im.EnsureAgentUserRequest{ID: "dev", Name: "Dev", Role: "worker"}); err != nil {
				t.Fatal(err)
			}
			room, err := svc.CreateRoom(im.CreateRoomRequest{Title: "Delivery", IsDirect: true, CreatorID: "admin", MemberIDs: []string{"dev"}, ScionRepository: "acme/demo"})
			if err != nil {
				t.Fatal(err)
			}
			remote := &testScion{
				branches: map[string]string{"trunk": strings.Repeat("a", 66)},
				issues:   make(map[int]scionIssue),
				deps:     make(map[int][]int),
				files:    make(map[string]string),
			}
			newHandler := func(service *im.Service, done <-chan struct{}) *Handler {
				h := &Handler{im: service, eventStreamShutdown: done, participantBridge: im.NewParticipantBridge("")}
				h.scionRooms.connect = func(context.Context, apitypes.Room) (scionClient, error) { return remote, nil }
				return h
			}
			firstDone := make(chan struct{})
			h := newHandler(svc, firstDone)
			claim := scionWorkInput{Operation: "claim", Number: 1}
			const content = "Verified document"
			for _, in := range []scionWorkInput{{Operation: "create", Title: "Document", Path: "a.md"}, claim} {
				if _, err := h.scionConversation(ctx, room.ID, "dev", in, false); err != nil {
					close(firstDone)
					t.Fatal(err)
				}
			}
			remote.failRead, remote.loseCommitReply = !lostReply, lostReply
			_, deliveryErr := h.scionConversation(ctx, room.ID, "dev", scionWorkInput{Operation: "deliver", Number: 1, Content: content}, false)
			close(firstDone)
			if deliveryErr == nil || remote.commits != 1 {
				t.Fatalf("expected a landed but unverified commit, commits=%d, error=%v", remote.commits, deliveryErr)
			}
			remote.failRead, remote.loseCommitReply = false, false
			restored, err := im.NewServiceFromPath(path)
			if err != nil {
				t.Fatal(err)
			}
			current, _ := restored.Room(room.ID)
			item := current.ScionWork[0]
			if item.Commit != "" || item.PublicationDigest != scionContentDigest(content) {
				t.Fatalf("pending publication did not survive restart: %+v", item)
			}
			done := make(chan struct{})
			defer close(done)
			h = newHandler(restored, done)
			tip := remote.branches[item.Branch]
			entry := remote.publications[tip]
			message := entry["message"]
			entry["message"] = "A different publication on the same branch"
			if _, err := h.scionConversation(ctx, room.ID, "dev", claim, false); err == nil || remote.claims != 1 {
				t.Fatalf("unrelated tip reached the claim: %v, claims=%d", err, remote.claims)
			}
			entry["message"] = message
			remote.mismatch = true
			if _, err := h.scionConversation(ctx, room.ID, "dev", claim, false); err == nil || remote.claims != 1 {
				t.Fatalf("unverified text reached the claim: %v, claims=%d", err, remote.claims)
			}
			remote.mismatch = false
			result, err := h.scionConversation(ctx, room.ID, "dev", claim, false)
			if err != nil || result.(apitypes.ScionWorkItem).Commit != tip {
				t.Fatalf("could not finish the original checkpoint: %+v, %v", result, err)
			}
			current, _ = restored.Room(room.ID)
			if current.ScionWork[0].Commit != tip || current.ScionWork[0].PublicationDigest != "" || remote.commits != 1 {
				t.Fatalf("recovery rewrote the publication or left an incomplete checkpoint: %+v, commits=%d", current.ScionWork[0], remote.commits)
			}
		})
	}
}

func TestScionAgentCanReplyUnderAnotherMessageInTheSameRoom(t *testing.T) {
	svc := im.NewService()
	if _, _, err := svc.EnsureAgentUser(im.EnsureAgentUserRequest{ID: "dev", Name: "Dev", Role: "worker"}); err != nil {
		t.Fatal(err)
	}
	req := im.CreateRoomRequest{
		Type: apitypes.RoomTypeScion, CreatorID: svc.CurrentUserID(), Title: "Scion", ScionRepository: "acme/demo", MemberIDs: []string{"dev"},
	}
	newRoot := func() (im.Room, im.Message) {
		t.Helper()
		room, err := svc.CreateRoom(req)
		if err != nil {
			t.Fatal(err)
		}
		msg, err := svc.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: svc.CurrentUserID(), Content: "Discuss this"})
		if err != nil {
			t.Fatal(err)
		}
		return room, msg
	}
	room, source := newRoot()
	_, outside := newRoot()
	chosen, err := svc.DeliverMessage(im.DeliverMessageRequest{RoomID: room.ID, SenderID: "dev", Content: "My initial plan"})
	if err != nil {
		t.Fatal(err)
	}
	h := &Handler{im: svc}
	args := map[string]any{"thread_root_id": chosen.ID}
	if err := h.bindAutonomousRoomMessage(args, "message_send", room.ID, source.ID, source.ID); err != nil || args["thread_root_id"] != chosen.ID {
		t.Fatalf("explicit topic rejected: %v %v", args, err)
	}
	args = map[string]any{"thread_root_id": outside.ID}
	if err := h.bindAutonomousRoomMessage(args, "message_send", room.ID, source.ID, source.ID); err == nil {
		t.Fatal("accepted a different room's topic")
	}
	args = map[string]any{"room_id": "another", "thread_root_id": chosen.ID}
	if err := h.bindAutonomousRoomMessage(args, "message_send", room.ID, source.ID, source.ID); err == nil {
		t.Fatal("allowed an outgoing message in a different room")
	}
	args = map[string]any{}
	if err := h.bindAutonomousRoomMessage(args, "message_send", room.ID, source.ID, source.ID); err != nil || args["thread_root_id"] != "" {
		t.Fatalf("an inherited unread scope created a thread reply: %v %v", args, err)
	}
}

func TestScionCoordinatorPatchAndIssueMention(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	svc, err := im.NewServiceFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"dev", "qa", "review", "outsider"} {
		if _, _, err := svc.EnsureAgentUser(im.EnsureAgentUserRequest{ID: id, Name: id, Role: "worker"}); err != nil {
			t.Fatal(err)
		}
	}
	room, err := svc.CreateRoom(im.CreateRoomRequest{
		Type: apitypes.RoomTypeScion, CreatorID: svc.CurrentUserID(), Title: "Scion", ScionRepository: "acme/demo",
		MemberIDs: []string{"dev", "qa", "review"}, CoordinatorID: "qa", Locale: "zh",
	})
	if err != nil || room.CoordinatorID != svc.ResolveUserID("qa") || !strings.Contains(room.CollaborationGuide, "Scion 议题") || !strings.Contains(room.CoordinatorDefaultInstructions, "议题评论") {
		t.Fatalf("default coordination: %+v %v", room, err)
	}
	bus := im.NewBus()
	h := &Handler{im: svc, imBus: bus, participantBridge: im.NewParticipantBridge("")}
	repo := &testScion{nativeClaims: true, issues: map[int]scionIssue{7: {Number: 7, State: "open", Title: "Existing issue", Acceptance: "Verify the fixture"}}}
	h.scionRooms.connect = func(context.Context, apitypes.Room) (scionClient, error) { return repo, nil }
	routes := h.Routes()
	base := "/api/v1/rooms/" + room.ID
	call := func(method, suffix, body, agent string, status int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, base+suffix, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if agent != "" {
			r.Header.Set("X-CSGClaw-Caller-Agent", agent)
		}
		w := httptest.NewRecorder()
		routes.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s: %d %s", method, suffix, w.Code, w.Body.String())
		}
		return w
	}
	call("PATCH", "", `{"coordinator_id":"outsider"}`, "", 400)
	call("PATCH", "", `{"collaboration_guide":"agent edit"}`, "dev", 403)
	call("PATCH", "", `{"coordinator_instructions":"agent edit"}`, "dev", 403)
	call("PATCH", "", `{"coordinator_id":"dev","collaboration_guide":"Use the current room guide.","coordinator_instructions":"Summarize only accepted work."}`, "", 200)
	message, err := svc.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: svc.CurrentUserID(), Content: "Check the workflow"})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"qa", "dev"} {
		turn, err := h.roomExecutionContext(roomtask.TurnContextRequest{RoomID: room.ID, ParticipantID: id, SourceID: message.ID})
		if err != nil || turn.Skip != (id == "qa") {
			t.Fatalf("%s: %+v %v", id, turn, err)
		}
		if id == "dev" && (!turn.ScionCoordinator || turn.CoordinatorInstructions != "Summarize only accepted work." || turn.CollaborationGuide != "Use the current room guide." || !strings.Contains(turn.ScopeJSON, "coordinator_id")) {
			t.Fatalf("next turn did not receive settings: %+v", turn)
		}
	}
	if _, err := svc.RemoveRoomMembers(im.AddRoomMembersRequest{RoomID: room.ID, InviterID: svc.CurrentUserID(), UserIDs: []string{"dev"}}); err == nil {
		t.Fatal("removed the active coordinator")
	}
	suffix := "/scion/issues/7/comments"
	call("POST", suffix, `{"body":"Invalid target","mention_ids":["outsider"]}`, "", 400)
	call("POST", suffix, `{"body":"Plain issue activity"}`, "", 201)
	afterPlain, _ := svc.Room(room.ID)
	plain := afterPlain.Messages[len(afterPlain.Messages)-1]
	if len(afterPlain.Messages) != len(room.Messages)+2 || plain.Event == nil || plain.Event.Key != im.ScionIssueCommentEventKey ||
		plain.Metadata[im.ScionCommentIDKey] != "1" || plain.Event.Title != "#7" || len(plain.Mentions) != 0 || plain.RoomSequence != 0 {
		t.Fatalf("expected one passive issue comment event: %+v", plain)
	}
	call("POST", suffix, `{"body":"Wrong quote","reply_to_comment_id":99}`, "", 400)
	call("POST", suffix, `{"body":"@qa please review the fixture","mention_ids":["qa","qa"],"reply_to_comment_id":1}`, "", 201)
	stored, _ := svc.Room(room.ID)
	notice := stored.Messages[len(stored.Messages)-1]
	visible := stored.Messages[len(stored.Messages)-2]
	if visible.Event == nil || visible.Event.Key != im.ScionIssueCommentEventKey || visible.Metadata[im.ScionCommentIDKey] != "2" ||
		!im.IsAutonomousCoordinationNotice(notice) || notice.Metadata[im.ScionCommentIDKey] != "2" {
		t.Fatalf("missing public comment or private notice: %+v %+v", visible, notice)
	}
	if len(repo.issues[7].Comments) != 2 || im.ScionIssueNoticeNumber(notice) != 7 || len(notice.Mentions) != 1 ||
		notice.Kind != im.MessageKindEvent || notice.Event == nil || notice.Event.Key != im.ScionIssueMentionEventKey {
		t.Fatalf("missing issue notice: %+v", notice)
	}
	if !strings.Contains(repo.issues[7].Comments[1].Body, "> Plain issue activity") {
		t.Fatal("the remote reply did not include a quote")
	}
	for _, id := range []string{"dev", "qa"} {
		target := h.participantBridgeTargetForRoomMember(id)
		delivered := h.participantBridge.MessageDeliveryState(room.ID, notice.ID, []string{target.bridgeID})
		if (delivered == "waiting") != (id == "qa") {
			t.Fatalf("issue comment queued for wrong participant %s: %s", id, delivered)
		}
		turn, err := h.roomExecutionContext(roomtask.TurnContextRequest{RoomID: room.ID, ParticipantID: id, SourceID: notice.ID})
		if err != nil || turn.Skip != (id == "dev") {
			t.Fatalf("issue comment notified wrong participant %s: %+v %v", id, turn, err)
		}
		if id == "qa" && (turn.Notification == nil || turn.Notification.Count != 1 || !strings.Contains(turn.TurnJSON, "@qa please review the fixture") ||
			!strings.Contains(turn.TurnJSON, "/issues/7") || !strings.Contains(turn.TurnJSON, `"reply_to_comment_id":"1"`)) {
			t.Fatalf("issue mention not included in the addressed Agent's context: %+v", turn)
		}
	}
	reply, err := h.scionConversation(context.Background(), room.ID, "qa", scionWorkInput{
		Operation: "comment", Number: 7, Body: "Output ready for review", ReplyTo: 2, MentionIDs: []string{"review"},
	}, false)
	if err != nil || reply.(scionComment).NoticeFailed {
		t.Fatalf("agent reply failed: %+v %v", reply, err)
	}
	afterReply, _ := svc.Room(room.ID)
	agentNotice := afterReply.Messages[len(afterReply.Messages)-1]
	turn, err := h.roomExecutionContext(roomtask.TurnContextRequest{RoomID: room.ID, ParticipantID: "review", SourceID: agentNotice.ID})
	if err != nil || turn.Skip || turn.ScionCoordinator || turn.CoordinatorInstructions != "" ||
		!strings.Contains(turn.TurnJSON, "Output ready for review") ||
		!strings.Contains(turn.TurnJSON, `"reply_to_comment_id":"2"`) {
		t.Fatalf("agent reply did not reach the next member directly: %+v %v", turn, err)
	}
	turn, err = h.roomExecutionContext(roomtask.TurnContextRequest{RoomID: room.ID, ParticipantID: "dev", SourceID: agentNotice.ID})
	if err != nil || !turn.Skip {
		t.Fatalf("agent handoff woke the coordinator: %+v %v", turn, err)
	}
	chat, err := svc.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: "review", MentionID: "qa", Content: "Follow up on the review", RelatesTo: &im.MessageRelation{RelType: im.RelationTypeThread, EventID: message.ID}})
	if err != nil {
		t.Fatal(err)
	}
	turn, err = h.roomExecutionContext(roomtask.TurnContextRequest{RoomID: room.ID, ParticipantID: "qa", SourceID: chat.ID})
	if err != nil || turn.Skip {
		t.Fatalf("chat handoff did not reach its recipient: %+v %v", turn, err)
	}
	turn, err = h.roomExecutionContext(roomtask.TurnContextRequest{RoomID: room.ID, ParticipantID: "dev", SourceID: chat.ID})
	if err != nil || !turn.Skip {
		t.Fatalf("chat handoff woke the coordinator: %+v %v", turn, err)
	}
	// The generic send tool can answer the current issue without a second
	// attempt from the Agent. A different issue number in the prose is just text.
	args := map[string]any{"content": "How does the result compare to #28?"}
	if err := h.bindAutonomousRoomMessage(args, "message_send", room.ID, "", agentNotice.ID); err != nil {
		t.Fatal(err)
	}
	if _, handled, err := h.sendScionIssueReply(context.Background(), "review", args); !handled || err != nil {
		t.Fatalf("bound issue send: %v %v", handled, err)
	}
	comments := repo.issues[7].Comments
	if len(comments) == 0 || !strings.Contains(comments[len(comments)-1].Body, "compare to #28") {
		t.Fatal("message_send did not post to the source issue")
	}
	// A normal automatic answer from the notified Agent is written to the
	// originating issue, including after the same delivery is retried.
	svc.SetScionIssueReplyWriter(h.postScionFinal)
	for range 2 {
		_, err := svc.DeliverMessage(im.DeliverMessageRequest{RoomID: room.ID, SenderID: "review", ReplySourceID: agentNotice.ID, MessageID: "auto-answer", Content: "Independent review passed"})
		if err != nil {
			t.Fatal(err)
		}
	}
	last := repo.issues[7].Comments
	count := 0
	for _, c := range last {
		if strings.Contains(c.Body, "Independent review passed") {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("automatic answer appeared %d times on issue 7", count)
	}
	afterAnswer, _ := svc.Room(room.ID)
	events := 0
	for _, event := range afterAnswer.Messages {
		if im.IsScionCommentEvent(event) && event.Metadata[im.ScionCommentIDKey] == strconv.FormatInt(last[len(last)-1].ID, 10) {
			events++
		}
	}
	if events != 1 {
		t.Fatalf("automatic answer appeared %d times in the room", events)
	}
	file, err := svc.DeliverMessage(im.DeliverMessageRequest{RoomID: room.ID, SenderID: "review", ReplySourceID: agentNotice.ID, Attachments: []im.MessageAttachmentUpload{{Name: "measurements.csv", Data: []byte("site,temp")}}})
	if err != nil || !im.IsAgentActivityMessage(file) {
		t.Fatalf("issue attachment: %v", err)
	}
	detail := call("GET", "/scion?issue=7", "", "", 200)
	if !strings.Contains(detail.Body.String(), "workspace_attachments") || !strings.Contains(detail.Body.String(), "measurements.csv") {
		t.Fatal("local issue has no file")
	}
	out := call("GET", "/scion", "", "", 200)
	if !strings.Contains(out.Body.String(), "Existing issue") || !strings.Contains(out.Body.String(), "linked_to_room") {
		t.Fatalf("issue not linked to the collaboration: %s", out.Body.String())
	}
	reloaded, err := im.NewServiceFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	saved, _ := reloaded.Room(room.ID)
	if saved.CoordinatorID != reloaded.ResolveUserID("dev") || saved.CollaborationGuide != "Use the current room guide." || saved.CoordinatorInstructions != "Summarize only accepted work." {
		t.Fatalf("room settings did not persist: %s, %s", saved.CoordinatorID, saved.CollaborationGuide)
	}
}

func TestScionCoordinatorInstructionsFollowRoleAndReset(t *testing.T) {
	s := im.NewService()
	for _, id := range []string{"dev", "qa"} {
		if _, _, err := s.EnsureAgentUser(im.EnsureAgentUserRequest{ID: id, Name: id, Role: "worker"}); err != nil {
			t.Fatal(err)
		}
	}
	room, err := s.CreateRoom(im.CreateRoomRequest{
		Type: apitypes.RoomTypeScion, CreatorID: s.CurrentUserID(), Title: "Scion", ScionRepository: "acme/demo",
		MemberIDs: []string{"dev", "qa"}, CoordinatorID: "dev", Locale: "en",
	})
	if err != nil {
		t.Fatal(err)
	}
	h := &Handler{im: s}
	check := func(id, want string) {
		t.Helper()
		message, err := s.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: s.CurrentUserID(), MentionID: id, Content: "Review scope"})
		if err != nil {
			t.Fatal(err)
		}
		turn, err := h.roomExecutionContext(roomtask.TurnContextRequest{RoomID: room.ID, ParticipantID: "pt-" + id, SourceID: message.ID})
		if err != nil || turn.Skip || turn.ScionCoordinator != (want != "") || turn.CoordinatorInstructions != want {
			t.Fatalf("%s received the wrong instructions: %+v %v", id, turn, err)
		}
	}
	defaultInstructions := room.CoordinatorDefaultInstructions
	if !strings.HasPrefix(defaultInstructions, "Confirm the goal") {
		t.Fatalf("missing localized default: %q", defaultInstructions)
	}
	check("dev", defaultInstructions)
	guide, next := "Review scope before discussing timing.", "qa"
	if _, err := s.UpdateRoom(room.ID, im.UpdateRoomRequest{CoordinatorInstructions: &guide, CoordinatorID: &next}); err != nil {
		t.Fatal(err)
	}
	check("dev", "")
	check("qa", guide)
	empty := ""
	if _, err := s.UpdateRoom(room.ID, im.UpdateRoomRequest{CoordinatorInstructions: &empty}); err != nil {
		t.Fatal(err)
	}
	check("qa", defaultInstructions)
}
