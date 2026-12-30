package api

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/apps"
	"csgclaw/internal/im"
	"csgclaw/internal/roomtask"
)

func TestScionBranchOnlyFollowUp(t *testing.T) {
	h, room, remote := repositoryTestRoom(t)
	ctx := t.Context()
	resource, err := h.apps.Create(ctx, "", apps.CreateRequest{AppID: "scion", Kind: apps.KindCLI})
	if err != nil {
		t.Fatal(err)
	}
	if err = h.apps.SaveScionAccountCredential(resource.InstallationID, &apps.ScionAccountCredential{Subject: "acme", Token: "scn_pat_fixture"}); err != nil {
		t.Fatal(err)
	}
	if err = h.apps.SaveScionRoomIdentity(resource.InstallationID, apps.ScionRoomIdentity{Owner: "acme", AgentID: h.scionRoomAgentID("qa"), Repository: room.ScionRepository, Subject: "agent:test-qa", ExpiresAt: time.Now().Add(time.Hour), Token: "fixture"}); err != nil {
		t.Fatal(err)
	}
	root, err := h.im.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: "admin", Content: "Build"})
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{1, 2, 3, 4} {
		if err := h.im.LinkScionIssue(room.ID, n, root.ID, 0); err != nil {
			t.Fatal(err)
		}
	}
	remote.issues[1] = scionIssue{Number: 1, Title: "Engine", State: "open", Lane: "ready"}
	for _, n := range []int{2, 3, 4, 5} {
		var v scionIssue
		if err := json.Unmarshal([]byte(`{"state":"open","board_lane":"ready","relations":[{"kind":"blocked_by","number":1}]}`), &v); err != nil {
			t.Fatal(err)
		}
		v.Number = n
		if n == 2 {
			v.Assignees = []string{"agent:test-qa"}
		}
		if n == 4 {
			v.Claim = &scionIssueClaim{Agent: "other"}
		}
		remote.issues[n] = v
		remote.graphEdges = append(remote.graphEdges, map[string]any{"kind": "blocked_by", "from": 1, "to": n})
	}
	run := func(actor, op string) scionIssue {
		t.Helper()
		v, e := h.scionConversation(ctx, room.ID, actor, scionWorkInput{Number: 1, Operation: op, SourceID: root.ID, Branch: "work", Outcome: "branch_only", Revision: remote.branches["work"]}, false)
		if e != nil {
			t.Fatal(op, e)
		}
		return v.(scionIssue)
	}
	run("dev", "claim")
	for range 2 {
		run("dev", "deliver")
	}
	if remote.issues[1].State != "open" || remote.issues[1].Claim != nil || remote.closed != 0 {
		t.Fatal("delivery must not close the issue")
	}
	find := func(n int, action, who string) im.Message {
		t.Helper()
		live, _ := h.im.Room(room.ID)
		var found []im.Message
		for _, m := range live.Messages {
			if im.ScionHandoffIssue(m) == n && m.Metadata["follow_up"] == action {
				found = append(found, m)
			}
		}
		if len(found) != 1 || found[0].Event.TargetIDs[0] != h.im.ResolveUserID(who) || found[0].RoomSequence == 0 || found[0].RelatesTo != nil {
			t.Fatalf("wrong follow-up #%d %s to %s: %+v", n, action, who, found)
		}
		return found[0]
	}
	delivered := find(1, "verify", "manager")
	if delivered.Event.Key != "scion_issue_changed" || delivered.Metadata["revision"] != remote.branches["work"] {
		t.Fatal("missing publication proof")
	}
	live, _ := h.im.Room(room.ID)
	for i, id := range []string{"dev", "qa", "manager", "manager"} {
		turn, err := h.roomSceneContext(live, roomtask.TurnContextRequest{RoomID: room.ID, ParticipantID: id, SourceID: delivered.ID})
		if err != nil || turn.Skip != (i != 2) {
			t.Fatal(id, turn.Skip, err)
		}
		if !turn.Skip && (!strings.Contains(turn.TurnJSON, "verify") || !strings.Contains(turn.TurnJSON, remote.branches["work"])) {
			t.Fatal(turn.TurnJSON)
		}
	}
	_, err = h.scionConversation(ctx, room.ID, "manager", scionWorkInput{Number: 1, Operation: "close", Revision: strings.Repeat("a", 66)}, false)
	if err == nil || remote.closed != 0 {
		t.Fatal("a stale acceptance must not close the issue or wake a successor")
	}
	for range 2 {
		closed := run("manager", "close")
		if len(closed.FollowUps) != 2 {
			t.Fatalf("wrong set of successors: %+v", closed.FollowUps)
		}
	}
	for _, item := range []struct {
		n           int
		action, who string
	}{{2, "start", "qa"}, {3, "assign", "manager"}} {
		m := find(item.n, item.action, item.who)
		live, _ := h.im.Room(room.ID)
		for _, id := range []string{"dev", "qa", "manager"} {
			turn, err := h.roomSceneContext(live, roomtask.TurnContextRequest{RoomID: room.ID, ParticipantID: id, SourceID: m.ID})
			if err != nil || turn.Skip == (id == item.who) {
				t.Fatal(item.n, id, turn.Skip, err)
			}
		}
	}
	if remote.claims != 1 || remote.closed != 1 {
		t.Fatal("unexpected remote mutation")
	}
	// Reproduce the last verification turn: the event is an input, not a chat root.
	req := im.DeliverMessageRequest{RoomID: room.ID, SenderID: "manager", ReplySourceID: delivered.ID, ThreadRootID: delivered.ID, MessageID: "final", Content: "Verified. See branch work."}
	msg, err := h.im.DeliverMessage(req)
	if err != nil || msg.RelatesTo != nil || len(msg.Mentions) != 1 || msg.Mentions[0].ID != root.SenderID || !strings.Contains(msg.Content, "branch work") {
		t.Fatalf("missing main-chat result for original requester: %+v %v", msg, err)
	}
	req.MessageID = "second-turn"
	dup, err := h.im.DeliverMessage(req)
	if err != nil || !im.IsAgentActivityMessage(dup) || dup.RelatesTo != nil || len(dup.Mentions) != 0 {
		t.Fatal("second notification", dup, err)
	}
	req.Content = "<csgclaw-silent/>"
	req.MessageID = "silent"
	quiet, err := h.im.DeliverMessage(req)
	if err != nil || !im.IsAgentActivityMessage(quiet) || quiet.RelatesTo != nil || len(quiet.Mentions) != 0 {
		t.Fatal("silent turn was posted", err)
	}
}

func TestScionFollowUpGuards(t *testing.T) {
	h, room, remote := repositoryTestRoom(t)
	room.ScionIssueLinks = map[int]apitypes.ScionIssueLink{1: {}, 2: {}}
	closed := scionIssue{Number: 1, State: "closed", Reason: "completed"}
	remote.issues[1] = closed
	var next scionIssue
	if err := json.Unmarshal([]byte(`{"number":2,"state":"open","board_lane":"ready","relations":[{"kind":"blocked_by","number":1},{"kind":"blocked_by","number":3}]}`), &next); err != nil {
		t.Fatal(err)
	}
	remote.issues[2] = next
	remote.issues[3] = scionIssue{Number: 3, State: "open"}
	remote.graphEdges = []map[string]any{{"from": 1, "to": 2, "kind": "blocked_by"}}
	assertQuiet := func() {
		t.Helper()
		h.notifyScionSuccessors(t.Context(), remote, room, "manager", closed)
		live, _ := h.im.Room(room.ID)
		for _, m := range live.Messages {
			if im.IsScionHandoff(m) {
				t.Fatal("unexpected startup", m.ID)
			}
		}
	}
	assertQuiet()
	remote.issues[3] = scionIssue{Number: 3, State: "closed", Reason: "not_planned"}
	assertQuiet()
	remote.issues[3] = scionIssue{Number: 3, State: "closed", Reason: "completed"}
	room.ScionIssueLinks[2] = apitypes.ScionIssueLink{StopSourceID: "stopped"}
	assertQuiet()
	room.ScionIssueLinks[2] = apitypes.ScionIssueLink{}
	remote.graphEdges[0]["to_repo"] = "other/repo"
	assertQuiet()
	remote.graphEdges[0]["to_repo"] = ""
	closed.Reason = "not_planned"
	assertQuiet()

	// Replaying completion of either source after both have finished must
	// trigger a single wake-up, even when the source order changes.
	room.ScionIssueLinks[3] = apitypes.ScionIssueLink{}
	remote.graphEdges = append(remote.graphEdges, map[string]any{"from": 3, "to": 2, "kind": "blocked_by"})
	remote.issues[1] = scionIssue{Number: 1, State: "closed", Reason: "completed", ClosedAt: 10}
	remote.issues[3] = scionIssue{Number: 3, State: "closed", Reason: "completed", ClosedAt: 9}
	for i, n := range []int{1, 3} {
		next.Relations[0], next.Relations[1] = next.Relations[1], next.Relations[0]
		remote.issues[2] = next
		sent := h.notifyScionSuccessors(t.Context(), remote, room, []string{"manager", "dev"}[i], remote.issues[n])
		if len(sent) != 1 || sent[0].Status != []string{"sent", "already_sent"}[i] {
			t.Fatalf("retry after #%d: %+v", n, sent)
		}
	}
}

func TestScionFirstDispatchDoesNotRequireDelivery(t *testing.T) {
	h, room, remote := repositoryTestRoom(t)
	remote.issues[1] = scionIssue{Number: 1, State: "open", Lane: "ready"}
	in := scionWorkInput{Number: 1, Body: "Start on work", MentionIDs: []string{"dev"}, Revision: remote.branches["work"]}
	if _, err := h.handoffScionVersion(t.Context(), remote, room, "manager", in); err == nil || !strings.Contains(err.Error(), "initial dispatch") {
		t.Fatalf("expected first dispatch instructions, got %v", err)
	}
	in.Revision = ""
	got, err := h.handoffScionVersion(t.Context(), remote, room, "manager", in)
	if err != nil || len(got) != 1 || got[0].Status != "sent" {
		t.Fatal(got, err)
	}
}

func TestScionGraphUsesVerifiedDeliveryDetails(t *testing.T) {
	_, room, remote := repositoryTestRoom(t)
	p := scionProgress{Commit: remote.branches["work"], Branch: "work", Created: 21}
	room.ScionIssueLinks = map[int]apitypes.ScionIssueLink{1: {Receipt: scionReceipt(p)}, 2: {Receipt: "old"}, 3: {Receipt: scionReceipt(p), StopSourceID: "stop"}}
	graph := scionIssueGraph{}
	for _, n := range []int{1, 2, 3, 4} {
		v := scionIssue{Number: n, State: "open", Lane: "ready", CheckpointStep: 4}
		if n == 3 {
			v.Progress = []scionProgress{p}
		}
		graph.Nodes = append(graph.Nodes, v)
		v.Progress = []scionProgress{p}
		v.Body = "detail only"
		remote.issues[n] = v
	}
	graph.resolveRoomVersions(t.Context(), remote, room)
	for _, node := range graph.Nodes {
		if (node.Number == 1) != (node.WorkspaceCommit == p.Commit) || node.Body != "" || (node.Number != 3 && len(node.Progress) > 0) {
			t.Fatalf("incorrect summary %+v", node)
		}
	}
}
