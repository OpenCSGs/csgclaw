package api

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/im"
	"csgclaw/internal/roomtask"
	"csgclaw/internal/scion/issue"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestScionIndependentDevelopmentAndReview(t *testing.T) {
	h, room, remote := repositoryTestRoom(t)
	request, err := h.im.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: "admin", Content: "Develop and test on work"})
	if err != nil {
		t.Fatal(err)
	}
	run := func(actor, op string, in scionWorkInput) any {
		t.Helper()
		in.SourceID, in.Operation = request.ID, op
		result, err := h.scionConversation(t.Context(), room.ID, actor, in, false)
		if err != nil {
			t.Fatal(op, err)
		}
		return result
	}
	// Use real MCP transports for the remote path. No workspace is configured.
	serveNativeRepository(t, h, remote)
	call := func(agent, name string, args map[string]any, wantErr bool) map[string]any {
		t.Helper()
		raw, err := json.Marshal(args)
		if err != nil {
			t.Fatal(err)
		}
		result, err := h.scionMCP(t.Context(), "agent-"+agent, room.ID, scionMCPRequest{name: name, arguments: raw})
		if (err != nil) != wantErr {
			t.Fatalf("%s: %v", name, err)
		}
		if err != nil {
			return nil
		}
		return result.(*mcp.CallToolResult).StructuredContent.(map[string]any)
	}
	base := remote.branches["work"]
	files := []map[string]string{{"path": "login.go", "content": "updated login"}, {"path": "login_test.go", "content": "test login"}}
	commit := call("dev", "commit", map[string]any{"branch": "work", "base": base, "message": "fix: load", "files": files, "land": true, "fast_forward_only": true, "request_id": "commit-1"}, false)
	head := commit["landed"].(map[string]any)["tip"].(string)
	if remote.commits != 1 || head == base || head != remote.branches["work"] {
		t.Fatal(commit)
	}
	for _, f := range files {
		if remote.files[head+"/"+f["path"]] != f["content"] {
			t.Fatal(f)
		}
	}
	for range 2 {
		created := call("dev", "review_create", map[string]any{"source_branch": "work", "target": "trunk", "title": "Fix loading", "head": head, "request_id": "review-1"}, false)
		if created["head"] != head || created["number"] != float64(1) {
			t.Fatal(created)
		}
	}
	for _, who := range []string{"qa", "manager"} {
		if got := call(who, "review_diff", map[string]any{"number": 1}, false); got["head"] != head {
			t.Fatal(got)
		}
	}
	call("dev", "review_request", map[string]any{"number": 1, "reviewers": []string{"alice"}}, false)
	if got := call("dev", "review_get", map[string]any{"number": 1}, false); got["requested_reviewers"].([]any)[0] != "alice" {
		t.Fatal(got)
	}
	notify := scionWorkInput{ReviewNumber: 1, Revision: head, MentionIDs: []string{"manager", "not-in-room", "qa"}, Body: "Test the current head"}
	for _, status := range []string{"sent", "already_sent"} {
		got := run("dev", "handoff", notify).([]scionHandoffResult)
		if len(got) != 3 || got[0].Status != status || got[1].Status != "failed" || got[2].Status != status {
			t.Fatal(got)
		}
	}
	current, _ := h.im.Room(room.ID)
	if err := checkScionCommentTarget(current, request.ID, h.im.ResolveUserID("dev"), 1); err == nil {
		t.Fatal("review mistaken for same-number issue")
	}
	if err := checkScionCommentTarget(current, request.ID, h.im.ResolveUserID("dev"), 2); err != nil {
		t.Fatal(err)
	}
	newHead := strings.Repeat("c", 66)
	remote.branches["work"] = newHead
	push := map[string]any{"number": 1, "head": newHead, "expected_head": base}
	call("dev", "review_push", push, true)
	push["expected_head"] = head
	call("dev", "review_push", push, false)
	notify.Operation = "handoff"
	if _, err := h.scionConversation(t.Context(), room.ID, "dev", notify, false); err == nil {
		t.Fatal("stale notice")
	}
	notify.Revision = newHead
	if run("dev", "handoff", notify).([]scionHandoffResult)[2].Status != "sent" {
		t.Fatal("new revision not sent")
	}
	land := map[string]any{"number": 1, "delete_branch": false, "expected_head": head}
	call("manager", "review_land", land, true)
	land["expected_head"] = newHead
	call("manager", "review_land", land, false)
	if got := call("manager", "review_get", map[string]any{"number": 1}, false); got["state"] != "landed" || got["head"] != newHead {
		t.Fatal(got)
	}
	saved, _ := h.im.Room(room.ID)
	counts := map[string]int{}
	for _, m := range saved.Messages[len(room.Messages)+1:] {
		if m.Event == nil || m.RelatesTo != nil {
			t.Fatalf("unexpected discussion post: %s", m.ID)
		}
		if im.IsScionHandoff(m) {
			if len(m.Event.TargetIDs) != 1 || m.Metadata["revision"] == "" || m.RoomSequence == 0 {
				t.Fatal(m)
			}
			counts["handoff"]++
			continue
		}
		if m.Event.Key != "scion_review_changed" || m.RoomSequence != 0 {
			t.Fatalf("unexpected review event: %+v", m)
		}
		counts[m.Metadata["scion_action"].(string)]++
	}
	if counts["created"] != 1 || counts["updated"] != 1 || counts["requested"] != 1 || counts["landed"] != 1 || counts["handoff"] != 4 {
		t.Fatal(counts)
	}
	if len(saved.ScionIssueLinks) != 0 || len(remote.issues) != 0 || remote.claims != 0 || remote.reviews != 1 {
		t.Fatalf("unexpected implicit association: %+v", saved.ScionIssueLinks)
	}
}

func TestScionStagedPublicationRetainsClaim(t *testing.T) {
	f := newReviewGuardFixture(t)
	f.loseCheckpoint = true
	for range 2 {
		got := f.must("checkpoint", f.published)
		if got.Claim == nil || got.SourceRevision != f.published.Revision || got.WorkspaceCommit != "" {
			t.Fatal(got)
		}
	}
	if len(f.issues[516].Progress) != 1 || f.reviews != 0 {
		t.Fatal("duplicate checkpoint or automatic review")
	}
	f.loseCheckpoint = false
	if _, err := f.do("publish_review", f.published); err != nil {
		t.Fatal(err)
	}
	if f.issues[516].Claim == nil || f.issues[516].Submission != nil {
		t.Fatal("staging ended work")
	}
	handoff := scionWorkInput{ReviewNumber: f.review.Number, Revision: f.published.Revision, Body: "Run integration tests", MentionIDs: []string{"manager"}}
	if sent, err := f.do("handoff", handoff); err != nil || sent.([]scionHandoffResult)[0].Status != "sent" {
		t.Fatalf("cannot test staged version: %v %v", sent, err)
	}
	handoff.NextIssue = 517
	if _, err := f.do("handoff", handoff); err == nil {
		t.Fatal("staging unlocked dependent issue")
	}
	f.published.Revision = strings.Repeat("f", 66)
	f.branches["feature"] = f.published.Revision
	got := f.must("submit", f.published)
	if got.Claim != nil || got.WorkspaceCommit != f.published.Revision || f.reviews != 1 || f.claims != 1 {
		t.Fatal(got)
	}
	f.must("submit", f.published)
	if f.reviews != 1 {
		t.Fatal("created duplicate review")
	}
}

func TestScionVerifyRebasedLandingAndUnblock(t *testing.T) {
	h, room, remote := repositoryTestRoom(t)
	remote.issues[3] = scionIssue{Number: 3, State: "open", Lane: "ready"}
	remote.issues[4] = scionIssue{Number: 4, State: "open", Lane: "ready"}
	remote.deps[4] = []int{3}
	run := func(who, op string, in scionWorkInput, wantErr bool) any {
		t.Helper()
		in.Operation = op
		if in.Number == 0 {
			in.Number = 3
		}
		got, err := h.scionConversation(t.Context(), room.ID, who, in, false)
		if (err != nil) != wantErr {
			t.Fatalf("%s: got %v, want error %v", op, err, wantErr)
		}
		return got
	}
	old := remote.branches["work"]
	run("dev", "claim", scionWorkInput{}, false)
	run("dev", "deliver", scionWorkInput{Branch: "work", Revision: old}, false)
	head := strings.Repeat("d", 66)
	remote.review.Head, remote.review.State, remote.review.Landed = head, "landed", strings.Repeat("e", 66)
	remote.review.Revisions = []scionReviewRevision{{Revision: 1, Head: old}, {Revision: 2, Head: head}}
	remote.mergeBase = remote.branches["trunk"]
	remote.branches["trunk"] = remote.review.Landed
	delete(remote.branches, "work")
	current := remote.issues[3]
	current.Submission, current.Lane = nil, "ready"
	remote.issues[3] = current
	confirmation := scionWorkInput{ReviewNumber: 1, ReviewRevision: 2, Revision: head, Body: "Reviewed the rebased diff and reran the suite"}
	if got := run("manager", "review_status", scionWorkInput{}, false).(scionDeliveryReview); !got.RequiresVerification || got.Revision != 2 {
		t.Fatal(got)
	}
	run("manager", "close", confirmation, true)
	run("dev", "confirm_revision", confirmation, true)
	stale := confirmation
	stale.ReviewRevision = 1
	run("manager", "confirm_revision", stale, true)
	run("manager", "confirm_revision", confirmation, false)
	if got := run("manager", "close", confirmation, false).(scionIssue); got.WorkspaceCommit != head || got.State != "closed" {
		t.Fatal(got)
	}
	run("manager", "close", confirmation, false)
	if remote.reviews != 1 || remote.claims != 1 || remote.closed != 1 {
		t.Fatal("duplicate delivery")
	}
	run("dev", "claim", scionWorkInput{Number: 4}, false)
}

type leaseTestClient struct {
	*testScion
	heartbeatErr error
}

func (c *leaseTestClient) Call(ctx context.Context, name string, args map[string]any, out any) error {
	if name == "issue_claim_heartbeat" && c.heartbeatErr != nil {
		return c.heartbeatErr
	}
	return c.testScion.Call(ctx, name, args, out)
}

func TestScionLeaseTracksActualWork(t *testing.T) {
	for _, test := range []string{"long build", "network outage", "different request", "terminal loss", "remote release", "remote reassignment"} {
		t.Run(test, func(t *testing.T) {
			h, room, remote := repositoryTestRoom(t)
			client := &leaseTestClient{testScion: remote}
			h.scionRooms.connect = func(context.Context, apitypes.Room) (scionClient, error) { return client, nil }
			remote.issues[32] = scionIssue{Number: 32, State: "open", Lane: "ready"}
			source, err := h.im.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: "admin", Content: "Work on this"})
			if err != nil {
				t.Fatal(err)
			}
			work := &roomStopControl{confirm: func() {}, leases: []apitypes.ParticipantWorkUpdate{{RoomID: room.ID, ParticipantID: "pt-dev", RequestID: source.ID, LeaseID: "current"}}}
			h.participantWork = work
			in := scionWorkInput{Number: 32, Operation: "claim", SourceID: source.ID}
			if _, err := h.scionConversation(t.Context(), room.ID, "dev", in, false); err != nil {
				t.Fatal(err)
			}
			key := scionKey(room.ID, "issue", 32)
			value, _ := h.scionRooms.leases.Load(key)
			lease := value.(*conversationLease)
			switch test {
			case "different request":
				work.leases[0].RequestID = "unrelated"
			case "network outage":
				client.heartbeatErr = errors.New("offline")
			case "terminal loss":
				client.heartbeatErr = issue.ErrLost
			case "remote release", "remote reassignment":
				client.heartbeatErr = errors.New("unclassified server reply")
				changed := remote.issues[32]
				changed.Claim = nil
				if test == "remote reassignment" {
					changed.Claim = &scionIssueClaim{Agent: "someone-else"}
				}
				remote.issues[32] = changed
			}
			keep := h.renewScionClaim(room, key, lease, lease.touched.Add(46*time.Minute))
			if test == "different request" || test == "terminal loss" || strings.HasPrefix(test, "remote ") {
				if test != "different request" && (len(work.stops) != 1 || work.stops[0].LeaseID != "current" || !lease.turnStopped) {
					t.Fatal("lost claim did not stop the matching local work", work.stops)
				}
				if _, ok := h.scionRooms.leases.Load(key); ok || keep {
					t.Fatal("stale work renewed")
				}
				return
			}
			if !keep || lease.renewalPending != (test == "network outage") {
				t.Fatal("active lease dropped or outage not detected")
			}
			client.heartbeatErr = nil
			in.Operation, in.Branch, in.Revision = "deliver", "work", remote.branches["work"]
			if _, err := h.scionConversation(t.Context(), room.ID, "dev", in, false); err != nil || remote.claims != 1 || remote.reviews != 1 {
				t.Fatal("first delivery", err)
			}
		})
	}
}

func TestScionCoordinatorExecutesOnlyAssignedIssues(t *testing.T) {
	h, room, remote := repositoryTestRoom(t)
	remote.issues[5] = scionIssue{Number: 5, State: "open", Lane: "ready"}
	call := func(op string) error {
		_, err := h.scionConversation(t.Context(), room.ID, "manager", scionWorkInput{Operation: op, Number: 5, OwnerID: "manager"}, false)
		return err
	}
	if call("claim") == nil {
		t.Fatal("implicit coordinator takeover")
	}
	if err := call("assign"); err != nil {
		t.Fatal(err)
	}
	if err := call("claim"); err != nil {
		t.Fatal(err)
	}
	if remote.claims != 1 {
		t.Fatal(remote.claims)
	}
}

func TestScionWorkingCopiesAreIndependent(t *testing.T) {
	dir := t.TempDir()
	paths := map[string]bool{}
	for _, v := range []struct{ owner, branch, revision string }{{"dev", "feat", ""}, {"qa", "feat", ""}, {"dev", "next", ""}, {"qa", "main", "r1"}, {"qa", "main", "r2"}} {
		path, err := checkoutDirectory(dir, "acme/demo", v.owner, v.branch, v.revision)
		if err != nil || paths[path] {
			t.Fatal("workspace collision", path, err)
		}
		paths[path] = true
	}
}

// Adapt the shared repository fixture to wire JSON without registering any
// Scion-specific tools on the runtime or creating a local checkout.
func serveNativeRepository(t *testing.T, h *Handler, repo *testScion) {
	t.Helper()
	server := mcp.NewServer(&mcp.Implementation{Name: "scion", Version: "1"}, nil)
	var requested []any
	for _, name := range []string{"ref_list", "grep", "read_file", "commit", "review_create", "review_get", "review_diff", "review_request", "review_push", "review_land"} {
		server.AddTool(&mcp.Tool{Name: name, Annotations: &mcp.ToolAnnotations{ReadOnlyHint: name == "grep" || name == "read_file" || name == "review_get" || name == "review_diff" || name == "ref_list"}, InputSchema: map[string]any{"type": "object"}}, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			var args map[string]any
			if err := json.Unmarshal(req.Params.Arguments, &args); err != nil {
				return nil, err
			}
			if n, ok := args["number"].(float64); ok {
				args["number"] = int(n)
			}
			if name == "commit" {
				var change struct{ Files []map[string]string }
				if err := json.Unmarshal(req.Params.Arguments, &change); err != nil {
					return nil, err
				}
				args["files"] = change.Files
			}
			var out map[string]any
			switch name {
			case "grep":
				out = map[string]any{"changeset": repo.branches["work"], "matches": []map[string]any{{"path": "login.go", "line": 1, "text": "findLogin"}}}
			case "review_request":
				requested = args["reviewers"].([]any)
				out = map[string]any{"number": 1}
			case "review_diff":
				out = map[string]any{"head": repo.review.Head}
			default:
				if err := repo.Call(ctx, name, args, &out); err != nil {
					return platformToolFailure(err), nil
				}
				if name == "review_get" {
					out["requested_reviewers"] = requested
				}
			}
			data, _ := json.Marshal(out)
			return &mcp.CallToolResult{StructuredContent: out, Content: []mcp.Content{&mcp.TextContent{Text: string(data)}}}, nil
		})
	}
	h.scionRooms.connect = func(ctx context.Context, _ apitypes.Room) (scionClient, error) {
		st, ct := mcp.NewInMemoryTransports()
		if _, err := server.Connect(ctx, st, nil); err != nil {
			return nil, err
		}
		client, err := mcp.NewClient(&mcp.Implementation{Name: "agent", Version: "1"}, nil).Connect(ctx, ct, nil)
		if err != nil {
			return nil, err
		}
		return scionAgentSession{scionClient: scionSession{client}}, nil
	}
}

func TestScionDirectedEventsWithoutTopic(t *testing.T) {
	h, room, remote := repositoryTestRoom(t)
	head := remote.branches["work"]
	note := scionWorkInput{Branch: "work", Revision: head, Body: `Test this build. Quoted <at user_id="user-manager">manager</at>`, MentionIDs: []string{"qa", "qa"}}
	for _, want := range []string{"sent", "already_sent"} {
		sent, err := h.handoffScionVersion(t.Context(), remote, room, "dev", note)
		if err != nil || len(sent) != 1 || sent[0].Status != want {
			t.Fatal(sent, err)
		}
	}
	live, _ := h.im.Room(room.ID)
	if len(live.Messages) != len(room.Messages)+1 || len(live.Threads) > 0 {
		t.Fatal("handoff duplicated in transcript")
	}
	m := live.Messages[len(live.Messages)-1]
	if !im.IsScionHandoff(m) || im.IsAutonomousCoordinationNotice(m) {
		t.Fatal("handoff must be visible")
	}
	for i, id := range []string{"manager", "dev", "qa", "qa"} {
		turn, err := h.roomSceneContext(live, roomtask.TurnContextRequest{RoomID: room.ID, ParticipantID: id, SourceID: m.ID})
		if err != nil || turn.Skip != (i != 2) {
			t.Fatal(id, turn.Skip, err)
		}
		if !turn.Skip && (!strings.Contains(turn.TurnJSON, "scion_handoffs") || !strings.Contains(turn.TurnJSON, head) || !strings.Contains(turn.TurnJSON, "Test this build")) {
			t.Fatal(turn.TurnJSON)
		}
	}
}

func TestScionNativeEventReceipt(t *testing.T) {
	h, room, _ := repositoryTestRoom(t)
	targets, err := h.scionCommentTargets(room, h.im.ResolveUserID("dev"), []string{"qa"})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"issue_create", "issue_comment", "review_comment"} {
		req := scionMCPRequest{name: name, arguments: json.RawMessage(`{"number":18}`)}
		data := map[string]any{"repo": room.ScionRepository, "state": "open", "number": 18, "title": "No parent"}
		if name != "issue_create" {
			data = map[string]any{"id": 43, "body": "Check tests " + strings.Repeat("a", 600)}
		}
		for range 2 {
			if err := h.observeScionNative(t.Context(), scionSession{}, room, "dev", req, &mcp.CallToolResult{StructuredContent: data}, targets); err != nil {
				t.Fatal(err)
			}
		}
	}
	live, _ := h.im.Room(room.ID)
	events := live.Messages[len(room.Messages):]
	if len(events) != 5 || len(live.ScionIssueLinks) > 0 || events[0].Metadata["scion_action"] != "created" {
		t.Fatalf("missing or duplicated independent event: %d", len(events))
	}
	for _, i := range []int{1, 3} {
		m := events[i]
		if !im.IsScionCommentEvent(m) || len(m.Event.TargetIDs) != 1 || m.RoomSequence != 0 || !strings.Contains(m.Metadata["comment_excerpt"].(string), "Check tests") {
			t.Fatal(m)
		}
	}
	ctx, err := h.roomSceneContext(live, roomtask.TurnContextRequest{RoomID: room.ID, ParticipantID: "qa", SourceID: events[2].ID})
	if err != nil || ctx.Skip || !strings.Contains(ctx.TurnJSON, "scion_review_mentions") || !strings.Contains(ctx.TurnJSON, "scion_issue_mentions") || !strings.Contains(ctx.TurnJSON, "Check tests") || strings.Contains(ctx.TurnJSON, strings.Repeat("a", 500)) {
		t.Fatal(ctx.TurnJSON, err)
	}
}

func TestScionRemoteBranchReads(t *testing.T) {
	h, room, repo := repositoryTestRoom(t)
	head := repo.branches["work"]
	repo.files = map[string]string{head + "/a": "good"}
	for _, in := range []scionWorkInput{{Branch: "work"}, {Revision: "work"}, {Revision: head}, {Branch: "missing"}, {Branch: "work", Revision: head}} {
		in.Operation = "read"
		in.Requests = []scionReadRequest{{Path: "a"}}
		got, err := h.scionConversation(t.Context(), room.ID, "dev", in, true)
		if in.Branch == "missing" || in.Branch != "" && in.Revision != "" {
			if err == nil {
				t.Fatal("ambiguous or missing branch fell back to default")
			}
			continue
		}
		if err != nil || got.(scionReadBatch).Revision != head || got.(scionReadBatch).Results[0].Error != "" {
			t.Fatal(got, err)
		}
	}
}

func TestScionReviewHandoffCommentTarget(t *testing.T) {
	handoff := im.Message{
		ID: "handoff", SenderID: "dev",
		Event:    &im.EventPayload{Key: im.ScionHandoffEventKey, Title: "#31", TargetIDs: []string{"qa"}},
		Metadata: map[string]any{"handoff_issue": "48", "review_number": 31},
	}
	room := im.Room{Type: apitypes.RoomTypeScion, Messages: []im.Message{{ID: "request"}, handoff}}
	for _, turn := range []struct{ source, sender string }{{"handoff", "qa"}, {"request", "dev"}} {
		if checkScionCommentTarget(room, turn.source, turn.sender, 31) == nil {
			t.Errorf("%s: Review #31 must not imply Issue #31", turn.sender)
		}
		if err := checkScionCommentTarget(room, turn.source, turn.sender, 48); err != nil {
			t.Errorf("%s: linked Issue #48 should remain available: %v", turn.sender, err)
		}
	}
	for _, data := range []map[string]any{
		{"handoff_issue": "31", "review_number": 31},
		{"handoff_issue": "49", "review_number": 31, "prerequisite": 48},
		{"branch": "#31", "review_number": 0},
	} {
		room.Messages[1].Metadata = data
		if err := checkScionCommentTarget(room, "handoff", "qa", 31); err != nil {
			t.Errorf("unrelated review guard for %v: %v", data, err)
		}
	}
}
