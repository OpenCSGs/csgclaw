package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/im"
	"csgclaw/internal/roomtask"
	"csgclaw/internal/taskcore"
)

type testScion struct {
	branches        map[string]string
	reviews         int
	issues          map[int]scionIssue
	deps            map[int][]int
	files           map[string]string
	commits, closed int
	mismatch        bool
}

func (*testScion) Close() error { return nil }
func (s *testScion) Call(_ context.Context, name string, args map[string]any, dest any) error {
	n, _ := args["number"].(int)
	var reply any
	switch name {
	case "log", "issue_claim_complete", "issue_claim_heartbeat", "issue_claim_release":
		return nil
	case "repo_list":
		reply = map[string]any{"repos": []map[string]any{
			{"name": "user/acme/demo", "mcp": scionOrigin + "/mcp/acme/demo"},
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
		if s.branches[b] != "" || args["revision"] != s.branches["trunk"] {
			return errors.New("invalid branch creation")
		}
		s.branches[b] = args["revision"].(string)
		reply = map[string]string{"name": b, "changeset": s.branches[b]}
	case "review_create":
		if args["head"] != s.branches[args["source_branch"].(string)] || args["target"] != "trunk" {
			return errors.New("wrong review source or target")
		}
		s.reviews++
		reply = map[string]any{"number": s.reviews, "head": args["head"], "target": args["target"]}
	case "list_dir":
		reply = map[string]any{"entries": []map[string]string{{"name": "a.md", "kind": "file"}}}
	case "issue_create":
		n = len(s.issues) + 1
		s.deps[n] = args["blocked_by"].([]int)
		s.issues[n] = scionIssue{Number: n, State: "open", Lane: "ready"}
		reply = s.issues[n]
	case "issue_graph":
		reply = map[string]any{"nodes": []scionIssue{s.issues[1]}, "truncated": false}
	case "issue_get":
		issue := s.issues[n]
		for _, dep := range s.deps[n] {
			if s.issues[dep].State != "closed" {
				issue.Lane = "blocked"
			}
		}
		reply = issue
	case "issue_claim":
		reply = map[string]any{"claim": map[string]any{"number": n, "run_id": "private-run", "fencing_token": 123}}
	case "commit":
		branch := args["branch"].(string)
		if branch == "trunk" || s.branches[branch] == "" || args["base"] != branch {
			return errors.New("unexpected publication branch")
		}
		s.commits++
		file := args["files"].([]map[string]string)[0]
		revision := fmt.Sprintf("%066x", s.commits)
		s.files[revision+"/"+file["path"]] = file["content"]
		s.branches[branch] = revision
		reply = map[string]any{"landed": map[string]any{"branch": args["branch"], "tip": revision}}
	case "read_file":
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
		i := s.issues[n]
		i.State = "closed"
		i.Reason = "completed"
		s.issues[n] = i
		s.closed++
		reply = i
	default:
		return fmt.Errorf("unexpected call %s", name)
	}
	data, err := json.Marshal(reply)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, dest)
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
	room, err := messages.CreateRoom(im.CreateRoomRequest{Title: "Room", CreatorID: "admin", MemberIDs: agents, Type: apitypes.RoomTypeOnDemand, ScionRepository: "acme/demo", ScionBranch: fixed})
	if err != nil {
		t.Fatal(err)
	}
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
		if err != nil || !ctx.ScionMode || !strings.Contains(ctx.SnapshotJSON, dev.ScionBranch) || !strings.Contains(ctx.SnapshotJSON, get("docs").ScionCommit) {
			t.Fatal("missing predecessor versions", err)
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
		t.Fatal("roundtable must remain independent")
	}
	for _, path := range []string{"/file", "../file", "a/../file", ".git/config", "a/**", "a\\file"} {
		if checkScionPlan([]roomtask.PlanItem{{ScionPath: path}}, "p") == nil {
			t.Fatal("accepted path", path)
		}
	}
}

func TestScionRemoteRepositoryAndFiles(t *testing.T) {
	svc := im.NewService()
	room, err := svc.CreateRoom(im.CreateRoomRequest{Type: apitypes.RoomTypeOnDemand, CreatorID: "admin", Title: "remote", ScionRepository: "acme/demo"})
	if err != nil {
		t.Fatal(err)
	}
	h := &Handler{im: svc}
	h.SetRoomTaskCore(taskcore.NewService())
	rev := strings.Repeat("a", 66)
	h.scionRooms.connect = func(_ context.Context, target apitypes.Room) (scionClient, error) {
		if target.ScionRepository != "" && target.ScionRepository != "acme/demo" {
			t.Fatal("wrong repository")
		}
		return &testScion{issues: map[int]scionIssue{1: {Number: 1, State: "open", Title: "outside plan", Paths: []string{"a.md"}}}, branches: map[string]string{"trunk": rev}, files: map[string]string{rev + "/a.md": "remote content"}}, nil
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
	check("connectors/scion/repositories", "", 200, `"repos":["acme/demo"]`)
	check("connectors/scion/repositories", "agent-dev", 403, "")
	check("rooms/"+room.ID+"/scion?scope=repository", "", 200, "outside plan")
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
