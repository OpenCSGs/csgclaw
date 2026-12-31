package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/apps"
	"csgclaw/internal/im"
	"csgclaw/internal/roomtask"
	"csgclaw/internal/scionworker"
)

type scionRegistryFixture struct {
	*testScion
	calls       int
	invoked     map[string]any
	output      string
	offline     bool
	ineligible  bool
	invokeErr   error
	waitErr     error
	taskFailure *scionDispatchResult
	waits       int
	lookups     int
}

func (f *scionRegistryFixture) Call(ctx context.Context, name string, args map[string]any, out any) error {
	var reply any
	switch name {
	case "org_list":
		if args["mine"] != true {
			return fmt.Errorf("missing membership filter")
		}
		reply = map[string]any{"orgs": []map[string]string{
			{"name": "acme/team", "hierarchy_role": "maintainer"},
			{"name": "acme", "hierarchy_role": "reporter"},
			{"name": "user/bob", "hierarchy_role": "owner"},
		}}
	case "agent_registry_list", "repo_eligible_agents_list", "agent_registry_eligible":
		if name != "agent_registry_list" && f.ineligible {
			return reviewGuardReply(out, map[string]any{"agents": []any{}})
		}
		workers := 1
		if f.offline {
			workers = 0
		}
		agent := map[string]any{"agent_id": "remote-dev", "canonical_name": "acme/dev", "display_name": "Developer", "created_by": "bob", "capacity": map[string]int{"online_workers": workers, "schedulable_slots": workers}, "intake": map[string]string{"state": "accepting"}, "repo_scope_policy": map[string]string{"mode": "namespace_all"}}
		if name == "agent_registry_list" {
			reply = map[string]any{"agents": []any{agent}}
		} else {
			reply = map[string]any{"agents": []any{map[string]any{"agent": agent}}}
		}
	case "issue_ready":
		reply = map[string]any{"issues": []scionIssue{f.issues[2]}}
	case "agent_registry_invoke":
		f.calls++
		f.invoked = args
		if f.invokeErr != nil {
			return f.invokeErr
		}
		reply = map[string]any{"task_id": "task-1"}
	case "agent_task_wait":
		f.waits++
		if f.waitErr != nil {
			return f.waitErr
		}
		if !slices.Equal(args["task_ids"].([]string), []string{"task-1"}) || args["timeout_ms"] != 15000 {
			return fmt.Errorf("unexpected task wait")
		}
		if f.taskFailure != nil {
			reply = map[string]any{"tasks": []scionDispatchResult{*f.taskFailure}}
		} else {
			reply = map[string]any{"tasks": []map[string]any{{"task_id": "task-1", "state": "completed", "output": f.output}}}
		}
	case "agent_task_get":
		f.lookups++
		reply = map[string]any{"task": map[string]any{"task_id": "task-1", "state": "completed", "output": f.output}}
		if f.taskFailure != nil {
			reply = map[string]any{"task": f.taskFailure}
		}
	case "agent_task_cancel":
		if args["task_id"] != "task-1" {
			return fmt.Errorf("wrong task")
		}
		return nil
	default:
		return f.testScion.Call(ctx, name, args, out)
	}
	return reviewGuardReply(out, reply)
}

func remoteDispatchFixture(t *testing.T) (*Handler, apitypes.Room, *scionRegistryFixture) {
	t.Helper()
	h, room, repo := repositoryTestRoom(t)
	ctx, cancel := context.WithCancel(t.Context())
	h.relayContext = ctx
	t.Cleanup(func() { cancel(); h.scionRegistry.wg.Wait() })
	resource, err := h.apps.Create(ctx, "", apps.CreateRequest{AppID: "scion", Kind: apps.KindCLI})
	if err != nil {
		t.Fatal(err)
	}
	if err = h.apps.SaveScionAccountCredential(resource.InstallationID, &apps.ScionAccountCredential{Subject: "alice", Token: "fixture"}); err != nil {
		t.Fatal(err)
	}
	f := &scionRegistryFixture{testScion: repo}
	h.scionRooms.connect = func(context.Context, apitypes.Room) (scionClient, error) { return f, nil }
	requested := []apitypes.ScionRemoteMember{{AgentID: "remote-dev", Name: "forged"}}
	if _, err := h.resolveScionRemoteMembers(ctx, requested); err == nil {
		t.Fatal("a visible agent that was not added to My agents could join")
	}
	if err := h.apps.SaveScionRegistry(resource.InstallationID, apps.ScionRegistryState{
		Owner: "alice", Favorites: map[string]bool{"remote-dev": true},
	}); err != nil {
		t.Fatal(err)
	}
	members, err := h.resolveScionRemoteMembers(ctx, requested)
	if err != nil || members[0].Name != "Developer" {
		t.Fatalf("member resolution: %+v %v", members, err)
	}
	room, err = h.im.SetScionRemoteMembers(room.ID, members)
	if err != nil {
		t.Fatal(err)
	}
	repo.issues[1] = scionIssue{Number: 1, Kind: "epic", State: "open"}
	repo.issues[2] = scionIssue{Number: 2, Parent: 1, Title: "Implement", State: "open", Lane: "ready"}
	repo.issues[3] = scionIssue{Number: 3, Parent: 1, State: "open", Lane: "ready"}
	repo.deps[3] = []int{2}
	f.output = fmt.Sprintf(`{"path":"pkg/demo.go","revision":"%s","content":"package demo","verification":"checked"}`, repo.branches["trunk"])
	return h, room, f
}

func TestScionRemoteDispatchAndReview(t *testing.T) {
	h, room, f := remoteDispatchFixture(t)
	ctx := t.Context()
	in := scionRemoteRequest{Operation: "dispatch", Number: 2, Epic: 1, MemberID: room.ScionRemoteMembers[0].ID}
	if _, err := h.scionRemoteOperation(ctx, room.ID, "qa", in); err == nil {
		t.Fatal("non-coordinator dispatched")
	}
	for i := 0; i < 2; i++ {
		if _, err := h.scionRemoteOperation(ctx, room.ID, "manager", in); err != nil {
			t.Fatal(err)
		}
	}
	if f.calls != 1 || f.claims != 1 || f.invoked["agent"] != "remote-dev" || f.invoked["async_mode"] != true || f.invoked["max_action"] != "read" || f.invoked["idempotency_key"] == "" {
		t.Fatalf("unexpected dispatch %+v", f.invoked)
	}
	live, _ := h.im.Room(room.ID)
	task := live.ScionRemoteTasks[2]
	if f.issues[2].Claim == nil || f.issues[2].Claim.Agent != task.MemberID {
		t.Fatalf("wrong claim: %+v", f.issues[2].Claim)
	}
	if task.ID != "task-1" || task.State != "working" || task.MemberID == f.invoked["agent"] {
		t.Fatal("invalid task binding")
	}
	if _, err := h.im.SetScionRemoteMembers(room.ID, nil); err == nil {
		t.Fatal("removed active member")
	}
	if !h.pollScionRemoteTask(ctx, room.ID, 2, task) {
		t.Fatal("task did not finish")
	}
	live, _ = h.im.Room(room.ID)
	result := live.ScionRemoteTasks[2]
	if result.State != "review" || result.Review == 0 || result.Commit == "" || f.commits != 1 || f.reviews != 1 || f.closed != 0 {
		t.Fatalf("unverified result: %+v", result)
	}
	if issue, err := scionGet(ctx, f, 3); err != nil || issue.Lane != "blocked" {
		t.Fatal("unreviewed delivery unlocked dependent issue")
	}
	raw, _ := json.Marshal(live)
	if strings.Contains(string(raw), "private-run") || strings.Contains(string(raw), "private-submission") {
		t.Fatal("room exposed a private lease")
	}
}

func TestScionRemoteReviewWakesOnlyCoordinator(t *testing.T) {
	for _, origin := range []string{"topic", "task panel"} {
		t.Run(origin, func(t *testing.T) {
			h, room, f := remoteDispatchFixture(t)
			ctx := t.Context()
			in := scionRemoteRequest{Operation: "dispatch", Number: 2, MemberID: room.ScionRemoteMembers[0].ID}
			if origin == "topic" {
				msg, err := h.im.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: "admin", Content: "Implement #2 and ask QA to verify it"})
				if err != nil {
					t.Fatal(err)
				}
				in.SourceID = msg.ID
			}
			if _, err := h.scionRemoteOperation(ctx, room.ID, "manager", in); err != nil {
				t.Fatal(err)
			}
			lead := h.participantBridgeTargetForRoomMember(room.CoordinatorID).bridgeID
			live, _ := h.im.Room(room.ID)
			task := live.ScionRemoteTasks[2]
			if len(h.participantBridge.PendingEvents(lead)) != 0 {
				t.Fatal("dispatch woke the coordinator")
			}
			for range 2 {
				if !h.pollScionRemoteTask(ctx, room.ID, 2, task) {
					t.Fatal("remote task did not finish")
				}
			}
			live, _ = h.im.Room(room.ID)
			result := live.ScionRemoteTasks[2]
			events := h.participantBridge.PendingEvents(lead)
			if len(events) != 1 || !events[0].NotificationOnly || f.reviews != 1 {
				t.Fatalf("expected one coordinator notification and one review: %+v", events)
			}
			event := events[0]
			if event.Sender.Role != "system" || event.Sender.ID != task.MemberID {
				t.Fatal("review notification was attributed to the coordinator")
			}
			msg, ok := h.im.MessageBody(room.ID, event.MessageID)
			if !ok || !im.IsScionRemoteReviewNotice(msg) || !im.IsAutonomousCoordinationNotice(msg) || msg.Event.ActorID != task.MemberID {
				t.Fatalf("invalid inbox event: %+v", msg)
			}
			if origin == "topic" && event.ThreadRootID != in.SourceID {
				t.Fatal("review lost the original task topic")
			}
			if origin == "task panel" && h.im.ScionIssueTopic(room.ID, 2) == "" {
				t.Fatal("review has no visible topic for handoff")
			}
			for _, member := range []string{"dev", "qa"} {
				if _, admitted, err := h.im.AdmitAutonomousNotification(room.ID, msg.ID, member); err != nil || admitted {
					t.Fatalf("unexpected notification for %s: %v", member, err)
				}
			}
			request := roomtask.TurnContextRequest{RoomID: room.ID, ParticipantID: lead, SourceID: msg.ID}
			turn, err := h.roomSceneContext(live, request)
			if err != nil || turn.Skip || !turn.ScionCoordinator || !strings.Contains(turn.TurnJSON, result.Commit) ||
				!strings.Contains(turn.TurnJSON, fmt.Sprintf(`"review_number":%d`, result.Review)) || !strings.Contains(turn.TurnJSON, "handoff with mention_ids") || strings.Contains(turn.TurnJSON, "message_send") {
				t.Fatalf("coordinator did not receive review context: %+v %v", turn, err)
			}
			if replay, err := h.roomSceneContext(live, request); err != nil || !replay.Skip {
				t.Fatal("replay woke the coordinator twice")
			}
			page, err := h.im.PrepareUnread(room.ID, lead, event.ThreadRootID, 10, true)
			if err != nil || len(page.Messages) != 1 || page.Messages[0].Sender.Role != "system" || page.Messages[0].Message.ID != msg.ID {
				t.Fatalf("review not available to messages_read: %+v %v", page, err)
			}
			args := map[string]any{"room_id": room.ID, "handoff_issue": 2, "mention_id": "qa", "content": "Verify this delivery"}
			if _, err := h.bindScionMessage(args, room.ID, event.ThreadRootID, msg.ID); err != nil {
				t.Fatal(err)
			}
			if err := h.prepareScionHandoff(ctx, args, lead); err != nil || platformText(args, "thread_root_id") != "" {
				t.Fatalf("unable to hand off review without a chat thread: %+v %v", args, err)
			}
		})
	}
}

func TestScionRemoteMultiFileReview(t *testing.T) {
	h, room, f := remoteDispatchFixture(t)
	issue := f.issues[2]
	issue.Paths = []string{"pkg/demo.go"}
	f.issues[2] = issue
	in := scionRemoteRequest{Operation: "dispatch", Number: 2, MemberID: room.ScionRemoteMembers[0].ID}
	if _, err := h.scionRemoteOperation(t.Context(), room.ID, "manager", in); err != nil {
		t.Fatal(err)
	}
	var a scionworker.Assignment
	if err := json.Unmarshal([]byte(f.invoked["prompt"].(string)), &a); err != nil || len(a.Paths) != 0 || a.Kind != scionworker.IssueAssignment || a.OutputInstructions == "" {
		t.Fatal("expected the worker to select the files for delivery")
	}
	live, _ := h.im.Room(room.ID)
	task := live.ScionRemoteTasks[2]
	f.output = fmt.Sprintf(`{"revision":"%s","files":[{"path":"pkg/demo.go","content":"package demo"},{"path":"pkg/demo_test.go","content":"package demo"}],"verification":"checked"}`, task.Revision)
	if !h.pollScionRemoteTask(t.Context(), room.ID, 2, task) {
		t.Fatal("task did not finish")
	}
	live, _ = h.im.Room(room.ID)
	if live.ScionRemoteTasks[2].State != "review" || f.commits != 1 || f.reviews != 1 || f.files[live.ScionRemoteTasks[2].Commit+"/pkg/demo.go"] != "package demo" || f.files[live.ScionRemoteTasks[2].Commit+"/pkg/demo_test.go"] != "package demo" {
		t.Fatal("expected both files in one review")
	}
}

func TestScionRemoteDispatchGuards(t *testing.T) {
	for _, kind := range []string{"assigned", "blocked", "cancelled", "wrong revision", "wrong path", "stale target"} {
		t.Run(kind, func(t *testing.T) {
			h, room, f := remoteDispatchFixture(t)
			issue := f.issues[2]
			switch kind {
			case "assigned":
				issue.Assignees = []string{"human"}
			case "blocked":
				f.deps[2] = []int{1}
			}
			f.issues[2] = issue
			in := scionRemoteRequest{Operation: "dispatch", Number: 2, Epic: 1, MemberID: room.ScionRemoteMembers[0].ID}
			if kind == "wrong path" {
				in.Path = "pkg/demo.go"
			}
			_, err := h.scionRemoteOperation(t.Context(), room.ID, "manager", in)
			if kind == "assigned" || kind == "blocked" {
				if err == nil || f.claims != 0 || f.calls != 0 {
					t.Fatal("dispatched reserved or blocked issue")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			live, _ := h.im.Room(room.ID)
			task := live.ScionRemoteTasks[2]
			switch kind {
			case "cancelled":
				if _, err := h.scionRemoteOperation(t.Context(), room.ID, "manager", scionRemoteRequest{Operation: "cancel", Number: 2}); err != nil {
					t.Fatal(err)
				}
			case "wrong revision":
				f.output = strings.Replace(f.output, task.Revision, "other", 1)
			case "wrong path":
				f.output = strings.Replace(f.output, task.Path, "other.go", 1)
			case "stale target":
				f.branches["trunk"] = strings.Repeat("e", 66)
			}
			h.pollScionRemoteTask(t.Context(), room.ID, 2, task)
			if f.commits != 0 || f.reviews != 0 || f.issues[2].Claim != nil {
				t.Fatal("invalid remote result reached delivery")
			}
			live, _ = h.im.Room(room.ID)
			if slices.ContainsFunc(live.Messages, im.IsScionRemoteReviewNotice) {
				t.Fatal("invalid remote result triggered review")
			}
		})
	}
}

func TestScionRemoteMixedInvitation(t *testing.T) {
	h, room, f := remoteDispatchFixture(t)
	f.offline = true
	if _, err := h.im.SetScionRemoteMembers(room.ID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := h.im.RemoveRoomMembers(apitypes.AddRoomMembersRequest{RoomID: room.ID, InviterID: "admin", UserIDs: []string{"qa"}}); err != nil {
		t.Fatal(err)
	}
	invite := func(agent string) int {
		body := fmt.Sprintf(`{"room_id":%q,"inviter_id":"admin","user_ids":["qa"],"scion_remote_members":[{"agent_id":%q,"name":"forged"}]}`, room.ID, agent)
		w := httptest.NewRecorder()
		h.handleAddRoomMembers(w, httptest.NewRequest("POST", "/api/v1/rooms/invite", strings.NewReader(body)), "")
		return w.Code
	}
	if status := invite("other"); status < 400 {
		t.Fatalf("unexpected status: %d", status)
	}
	current, _ := h.im.Room(room.ID)
	if len(current.Members) != len(room.Members)-1 || len(current.ScionRemoteMembers) != 0 {
		t.Fatal("invited members after a rejected request")
	}
	if status := invite("remote-dev"); status != 200 {
		t.Fatalf("failed to invite mixed members: %d", status)
	}
	current, _ = h.im.Room(room.ID)
	if len(current.Members) != len(room.Members) || len(current.ScionRemoteMembers) != 1 || current.ScionRemoteMembers[0].Name != "Developer" {
		t.Fatal("did not add both members with the registry identity")
	}
}

func TestScionRemoteMembershipWithoutWorker(t *testing.T) {
	h, _, f := remoteDispatchFixture(t)
	f.offline = true
	members, err := h.resolveScionRemoteMembers(t.Context(), []apitypes.ScionRemoteMember{{AgentID: "remote-dev"}})
	if err != nil || len(members) != 1 || members[0].Name != "Developer" {
		t.Fatalf("offline registry member: %+v %v", members, err)
	}
}

func TestScionRegistryNamespaces(t *testing.T) {
	h, _, _ := remoteDispatchFixture(t)
	w := httptest.NewRecorder()
	h.handleScionNamespaces(w, httptest.NewRequest("GET", "/api/v1/connectors/scion/namespaces", nil))
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"namespaces":["acme/team"]}` {
		t.Fatalf("namespaces: %d %s", w.Code, w.Body.String())
	}
}

func TestScionRegistryScope(t *testing.T) {
	for _, in := range []publicationRequest{{Namespace: "user/bob", Scope: "no_repo"}, {Namespace: "acme", Scope: "selected_repos"}, {Namespace: "acme", Scope: "selected_repos", Repos: []string{"acme/demo", "acme/demo"}}, {Namespace: "acme", Scope: "namespace_all", Repos: []string{"acme/demo"}}} {
		if in.validate("alice") == nil {
			t.Fatalf("accepted %+v", in)
		}
	}
	p := apps.ScionPublication{Name: "acme/dev", Scope: "selected_repos", Repos: []string{"acme/demo"}}
	if !scionWorkerAllowed(p, "acme/demo") || scionWorkerAllowed(p, "acme/other") || !scionWorkerAllowed(p, "") {
		t.Fatal("worker accepted a repository outside publication scope")
	}
	p = apps.ScionPublication{Name: "user/alice/dev", Scope: "namespace_all"}
	if !scionWorkerAllowed(p, "alice/demo") || !scionWorkerAllowed(p, "user/alice/other") || scionWorkerAllowed(p, "bob/demo") || !scionWorkerAllowed(p, "") {
		t.Fatal("personal namespace scope did not match the owner's repositories")
	}
}

func TestScionRemoteRecoveryUsesExistingTask(t *testing.T) {
	h, room, f := remoteDispatchFixture(t)
	request := scionRemoteRequest{Operation: "dispatch", Number: 2, Epic: 1, MemberID: room.ScionRemoteMembers[0].ID}
	if _, err := h.scionRemoteOperation(t.Context(), room.ID, "manager", request); err != nil {
		t.Fatal(err)
	}
	live, _ := h.im.Room(room.ID)
	task := live.ScionRemoteTasks[2]
	h.scionRooms.leases.Delete(scionKey(room.ID, "issue", 2))
	if h.pollScionRemoteTask(t.Context(), room.ID, 2, task) || f.commits != 0 {
		t.Fatal("published without the live lease")
	}
	issue := f.issues[2]
	issue.Lane = "ready"
	issue.Claim = nil
	f.issues[2] = issue
	if !h.pollScionRemoteTask(t.Context(), room.ID, 2, task) {
		t.Fatal("could not resume after the previous lease expired")
	}
	live, _ = h.im.Room(room.ID)
	if live.ScionRemoteTasks[2].State != "review" || f.calls != 1 || f.reviews != 1 || f.commits != 1 {
		t.Fatalf("duplicate or missing delivery: %+v", live.ScionRemoteTasks[2])
	}
}
