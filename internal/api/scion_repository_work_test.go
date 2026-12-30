package api

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/im"
	"csgclaw/internal/roomtask"
	"csgclaw/internal/taskcore"
)

func repositoryTestRoom(t *testing.T) (*Handler, apitypes.Room, *testScion) {
	t.Helper()
	h := newAppTaskTestHandler(t)
	room, err := h.im.CreateRoom(im.CreateRoomRequest{
		Title: "Repository", Type: apitypes.RoomTypeScion, CreatorID: "admin",
		MemberIDs: []string{"dev", "qa", "manager"}, CoordinatorID: "manager", ScionRepository: "acme/demo",
	})
	if err != nil {
		t.Fatal(err)
	}
	remote := &testScion{
		nativeClaims: true, issues: map[int]scionIssue{}, deps: map[int][]int{},
		branches: map[string]string{"trunk": strings.Repeat("a", 66), "work": strings.Repeat("b", 66)},
	}
	h.scionRooms.connect = func(context.Context, apitypes.Room) (scionClient, error) { return remote, nil }
	return h, room, remote
}

func TestScionRestartActiveAssignment(t *testing.T) {
	for _, owner := range []string{"dev", "qa"} {
		t.Run(owner, func(t *testing.T) {
			h, room, remote := repositoryTestRoom(t)
			remote.issues[26] = scionIssue{Number: 26, State: "open", Lane: "ready", Assignees: []string{h.scionRoomAgentID("dev")}}
			post := func(target, text, topic string) string {
				req := im.CreateMessageRequest{RoomID: room.ID, SenderID: "admin", MentionID: target, Content: text}
				if topic != "" {
					req.RelatesTo = &im.MessageRelation{RelType: im.RelationTypeThread, EventID: topic}
				}
				msg, err := h.im.CreateMessage(req)
				if err != nil {
					t.Fatal(err)
				}
				return msg.ID
			}
			work := func(actor string, in scionWorkInput) error {
				_, err := h.scionConversation(t.Context(), room.ID, actor, in, false)
				return err
			}
			root := post("manager", "Build", "")
			if err := h.im.LinkScionIssue(room.ID, 26, root, 0); err != nil {
				t.Fatal(err)
			}
			handoffID := func() any {
				t.Helper()
				args := map[string]any{"room_id": room.ID, "handoff_issue": 26, "mention_id": "dev", "content": "Build"}
				if err := h.prepareScionHandoff(t.Context(), args, "manager"); err != nil {
					t.Fatal(err)
				}
				return args["client_message_id"]
			}
			initialID := handoffID()
			first := post("dev", "Start", root)
			claim := scionWorkInput{Operation: "claim", Number: 26, SourceID: first}
			if err := work("dev", claim); err != nil {
				t.Fatal(err)
			}
			supplement := post("dev", "Continue", root)
			queued := post("dev", "Old test", root)
			other := post("dev", "Independent task", "")
			restart := scionWorkInput{Operation: "assign", Number: 26, OwnerID: owner, Restart: owner == "dev", SourceID: post("manager", "Restart #26", root), Content: "Check the new requirement"}
			h.imBus = im.NewBus()
			events, closeBus := h.imBus.Subscribe()
			defer closeBus()
			oldEvents, closeOld := h.participantBridge.Subscribe("pt-dev")
			defer closeOld()
			newEvents := oldEvents
			if owner != "dev" {
				var closeNew func()
				newEvents, closeNew = h.participantBridge.Subscribe("pt-qa")
				defer closeNew()
			}
			tracker := &roomStopControl{leases: []apitypes.ParticipantWorkUpdate{
				{RoomID: room.ID, ParticipantID: "pt-dev", RequestID: supplement, ThreadRootID: root, LeaseID: "supplement"},
				{RoomID: room.ID, ParticipantID: "pt-dev", RequestID: other, LeaseID: "unrelated"},
			}, confirm: func() {
				if remote.issues[26].Claim == nil || remote.issues[26].Assignees[0] != h.scionRoomAgentID("dev") {
					t.Fatal("released or assigned before confirmation")
				}
			}}
			h.participantWork = tracker
			if err := work("manager", restart); err != nil {
				t.Fatal(err)
			}
			if len(tracker.stops) != 1 || tracker.stops[0].LeaseID != "supplement" || remote.issues[26].Claim != nil {
				t.Fatal("incorrect handoff", tracker.stops)
			}
			if err := work("manager", restart); err != nil {
				t.Fatal("reassignment retry", err)
			}
			for len(events) > 0 {
				h.PublishParticipantEvent(<-events)
			}
			unread, err := h.im.PrepareUnread(room.ID, "pt-dev", root, 10, true)
			if err != nil || len(unread.Messages) == 0 || unread.Messages[0].Metadata[im.ScionStopNoticeKey] != true {
				t.Fatal("stop notice missing from inbox", err)
			}
			stop := unread.Messages[0]
			if owner != "dev" {
				if len(oldEvents) != 1 {
					t.Fatal("expected a single stop event")
				}
				event := <-oldEvents
				if event.MessageID != stop.ID || !event.NotificationOnly || event.ThreadRootID != root {
					t.Fatal("unexpected stop event", event)
				}
				if _, pending := h.im.PendingAutonomousNotification(room.ID, "pt-dev", root, 0); pending {
					t.Fatal("stop notice left pending work")
				}
			}
			stopped, err := h.roomExecutionContext(roomtask.TurnContextRequest{RoomID: room.ID, ParticipantID: "pt-dev", SourceID: stop.ID})
			if err != nil || !stopped.Skip {
				t.Fatal("stop notice started a turn", err)
			}
			if len(newEvents) != 1 {
				t.Fatal("expected a single handoff event")
			}
			next := <-newEvents
			if !next.NotificationOnly || next.ThreadRootID != "" {
				t.Fatal("unexpected handoff event", next)
			}
			page, err := h.im.PrepareUnread(room.ID, "pt-"+owner, "", 10, true)
			if err != nil || !slices.ContainsFunc(page.Messages, func(m apitypes.UnreadMessage) bool {
				return m.ID == next.MessageID && strings.Contains(m.Content, restart.Content)
			}) {
				t.Fatal("handoff missing from inbox", err)
			}
			ready, err := h.roomExecutionContext(roomtask.TurnContextRequest{RoomID: room.ID, ParticipantID: "pt-" + owner, SourceID: next.MessageID})
			if err != nil || ready.Skip || remote.claims != 1 {
				t.Fatal("handoff should notify the recipient without taking its claim", err)
			}
			if owner == "dev" {
				newID := handoffID()
				if newID == initialID || newID != handoffID() {
					t.Fatal("restart did not produce a fresh, retryable handoff")
				}
			}
			turn, err := h.roomExecutionContext(roomtask.TurnContextRequest{RoomID: room.ID, ParticipantID: "pt-dev", SourceID: queued})
			if err != nil || !turn.Skip {
				t.Fatal("old message admitted", err)
			}
			turn, err = h.roomExecutionContext(roomtask.TurnContextRequest{RoomID: room.ID, ParticipantID: "pt-dev", SourceID: other})
			// Same-owner restart and an independent message now share the main
			// inbox. Both must be readable, with one wake-up for that batch.
			if err != nil || turn.Skip != (owner == "dev") {
				t.Fatal("unrelated work blocked or duplicated", err)
			}
			page, err = h.im.PrepareUnread(room.ID, "pt-dev", "", 10, true)
			if err != nil || !slices.ContainsFunc(page.Messages, func(m apitypes.UnreadMessage) bool { return m.ID == other }) {
				t.Fatal("independent main-chat work lost after reassignment", err)
			}
			claim.SourceID = next.MessageID
			if err := work(owner, claim); err != nil || remote.claims != 2 {
				t.Fatal("fresh claim", err)
			}
			claim.SourceID = queued
			if err := work("dev", claim); err == nil {
				t.Fatal("stale claimant resumed")
			}
			if err := work("manager", restart); err == nil || len(tracker.stops) != 1 {
				t.Fatal("restart replay interrupted the new claim", err)
			}
		})
	}
}

func TestScionRestartExpiredClaimStillStopsLocalTurn(t *testing.T) {
	h, room, remote := repositoryTestRoom(t)
	remote.issues[33] = scionIssue{Number: 33, State: "open", Lane: "ready"}
	if _, err := h.scionConversation(t.Context(), room.ID, "dev", scionWorkInput{Operation: "claim", Number: 33, SourceID: "old"}, false); err != nil {
		t.Fatal(err)
	}
	issue := remote.issues[33]
	issue.Claim, issue.Lane = nil, "ready"
	remote.issues[33] = issue
	control := &roomStopControl{leases: []apitypes.ParticipantWorkUpdate{
		{RoomID: room.ID, ParticipantID: "pt-dev", RequestID: "old", LeaseID: "working"},
	}, confirm: func() {
		if len(remote.issues[33].Assignees) != 0 {
			t.Fatal("assigned before the local turn stopped")
		}
	}}
	h.participantWork = control
	source, err := h.im.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: "admin", Content: "Transfer #33 to QA", MentionID: "manager"})
	if err != nil {
		t.Fatal(err)
	}
	in := scionWorkInput{Operation: "assign", Number: 33, OwnerID: "qa", SourceID: source.ID}
	if _, err := h.scionConversation(t.Context(), room.ID, "manager", in, false); err != nil || len(control.stops) != 1 || len(remote.issues[33].Assignees) != 1 {
		t.Fatal("expired claim handoff", err)
	}
}

func TestScionRestartRequiresConfirmedStop(t *testing.T) {
	h, room, remote := repositoryTestRoom(t)
	remote.issues[33] = scionIssue{Number: 33, State: "open", Lane: "ready"}
	if _, err := h.scionConversation(t.Context(), room.ID, "dev", scionWorkInput{Operation: "claim", Number: 33, SourceID: "old"}, false); err != nil {
		t.Fatal(err)
	}
	h.participantWork = &roomStopControl{leases: []apitypes.ParticipantWorkUpdate{
		{RoomID: room.ID, ParticipantID: "pt-dev", RequestID: "old", LeaseID: "working"},
	}, confirm: func() {}, pending: true}
	source, err := h.im.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: "admin", Content: "Transfer #33 to QA", MentionID: "manager"})
	if err != nil {
		t.Fatal(err)
	}
	in := scionWorkInput{Operation: "assign", Number: 33, OwnerID: "qa", SourceID: source.ID}
	if _, err := h.scionConversation(t.Context(), room.ID, "manager", in, false); err == nil || remote.issues[33].Claim == nil || len(remote.issues[33].Assignees) != 0 || len(h.participantWork.(*roomStopControl).stops) != 1 {
		t.Fatal("unconfirmed stop handed off the issue", err)
	}
}

func TestScionRepositoryIncompleteDelivery(t *testing.T) {
	h, room, remote := repositoryTestRoom(t)
	remote.issues[1] = scionIssue{Number: 1, State: "open", Lane: "ready"}
	remote.issues[2] = scionIssue{Number: 2, State: "open", Lane: "ready"}
	remote.deps[2] = []int{1}
	work := func(op string) error {
		_, err := h.scionConversation(t.Context(), room.ID, "dev", scionWorkInput{
			Operation: op, Number: 1, Branch: "work", Revision: remote.branches["work"], Outcome: "branch_only",
		}, false)
		return err
	}
	if err := work("claim"); err != nil {
		t.Fatal(err)
	}
	remote.failComplete = true
	if err := work("deliver"); err == nil || len(remote.issues[1].Progress) != 1 {
		t.Fatal("expected a checkpoint followed by a failed completion")
	}
	if err := work("release"); err != nil {
		t.Fatal(err)
	}
	for _, op := range []string{"deliver", "open_review", "close"} {
		if err := work(op); err == nil {
			t.Errorf("%s accepted a released checkpoint", op)
		}
	}
	if next, err := scionGet(t.Context(), remote, 2); err != nil || next.Lane != "blocked" || remote.closed != 0 || remote.reviews != 0 {
		t.Fatal("incomplete delivery changed review or dependency state")
	}
	remote.failComplete = false
	for _, op := range []string{"claim", "deliver", "close", "close"} {
		if err := work(op); err != nil {
			t.Fatalf("recovery %s: %v", op, err)
		}
	}
}

func TestScionRepositoryCloseRechecksDelivery(t *testing.T) {
	h, room, remote := repositoryTestRoom(t)
	task := taskcore.Task{ScionIssue: 1, ScionCommit: remote.branches["work"]}
	for _, next := range []scionIssue{
		{Number: 1, State: "open", Lane: "ready", Progress: []scionProgress{{Branch: "work", Commit: task.ScionCommit}}},
		{Number: 1, State: "open", Lane: "review", Progress: []scionProgress{{Branch: "other", Commit: strings.Repeat("c", 66)}}},
	} {
		remote.issues[1] = next
		if err := h.finishScionRoomIssue(t.Context(), remote, room, "manager", task); err == nil || remote.closed != 0 {
			t.Fatalf("closed stale delivery in lane %s", next.Lane)
		}
	}
}

func TestScionRepositoryReportChecksWholeTopic(t *testing.T) {
	h, room, remote := repositoryTestRoom(t)
	message := func(body string) string {
		m, err := h.im.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: "admin", Content: body})
		if err != nil {
			t.Fatal(err)
		}
		return m.ID
	}
	goal, other := message("Implement and verify"), message("Unrelated request")
	do := func(actor string, in scionWorkInput) {
		t.Helper()
		if _, err := h.scionConversation(t.Context(), room.ID, actor, in, false); err != nil {
			t.Fatalf("%s #%d: %v", in.Operation, in.Number, err)
		}
	}
	for i, title := range []string{"Implement", "Verify", "Unrelated", "Goal"} {
		in := scionWorkInput{Operation: "create", Title: title, SourceID: goal}
		if i == 2 {
			in.SourceID = other
		}
		if i == 3 {
			in.Kind = "epic"
		}
		do("manager", in)
	}
	deliver := func(number int, branch string) {
		do("dev", scionWorkInput{Operation: "claim", Number: number})
		do("dev", scionWorkInput{Operation: "deliver", Number: number, Branch: branch, Revision: remote.branches[branch]})
		do("dev", scionWorkInput{Operation: "open_review", Number: number})
	}
	deliver(1, "work")
	do("manager", scionWorkInput{Operation: "merge_review", Number: 1, ReviewNumber: 1})
	report := scionWorkInput{Operation: "report", Number: 1, ReviewNumber: 1, SourceID: goal, Outcome: "merged", Body: "All merged"}
	reject := func() {
		t.Helper()
		before, _ := h.im.Room(room.ID)
		_, err := h.scionConversation(t.Context(), room.ID, "manager", report, false)
		after, _ := h.im.Room(room.ID)
		if err == nil || !strings.Contains(err.Error(), "#2") || len(before.Messages) != len(after.Messages) {
			t.Fatalf("reported with an unfinished sibling: %v", err)
		}
	}
	reject()
	pending := report
	pending.Outcome, pending.Body = "needs_attention", "Verification still pending"
	do("manager", pending)
	report.Outcome, report.SourceID = "", other
	reject()
	remote.otherReviews = map[int]scionDeliveryReview{1: remote.review}
	remote.branches["verify"] = strings.Repeat("c", 66)
	deliver(2, "verify")
	reject()
	do("manager", scionWorkInput{Operation: "merge_review", Number: 2, ReviewNumber: 2})
	remote.review.Head = remote.branches["work"]
	reject()
	remote.review.Head = remote.branches["verify"]
	remote.review.Target = "non-default"
	reject()
	remote.review.Target = "trunk"
	do("manager", report)
}

func TestScionRepositoryRespectsFlowApprovalAcrossRooms(t *testing.T) {
	h, room, remote := repositoryTestRoom(t)
	flow, err := h.im.CreateRoom(im.CreateRoomRequest{
		Title: "Flow", Type: apitypes.RoomTypeScion, CreatorID: "admin", MemberIDs: []string{"dev", "qa"},
		ScionRepository: "user/acme/demo", Flow: &apitypes.CollaborationFlow{
			Kind: apitypes.FlowKindLinear, Stages: []apitypes.FlowStage{
				{ID: "draft", Title: "Draft", Owner: "dev", HumanReview: true},
				{ID: "check", Title: "Check", Owner: "qa", DependsOn: []string{"draft"}},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	commit := remote.branches["work"]
	remote.issues[1] = scionIssue{Number: 1, State: "open", Lane: "review", Progress: []scionProgress{{Commit: commit, Branch: "work"}}}
	remote.review = scionDeliveryReview{Number: 5, State: "open", Head: commit, Target: "trunk"}
	if err := h.im.RecordScionWork(flow.ID, flow.ScionRepository, apitypes.ScionWorkItem{
		Number: 1, Stage: "draft", Commit: commit, Branch: "work", Review: 5, ReviewTarget: "trunk",
	}); err != nil {
		t.Fatal(err)
	}
	if h.im.ScionFlowApprovalPending("different/demo", 1, commit) || h.im.ScionFlowApprovalPending("acme/demo", 2, strings.Repeat("c", 66)) {
		t.Fatal("pending approval blocked an unrelated delivery")
	}
	if !h.im.ScionFlowApprovalPending("acme/demo", 2, commit) {
		t.Fatal("same delivery bypassed approval through a different issue")
	}
	work := func(op string, review int) error {
		_, err := h.scionConversation(t.Context(), room.ID, "manager", scionWorkInput{Operation: op, Number: 1, ReviewNumber: review}, false)
		return err
	}
	if err := work("review_status", 5); err != nil {
		t.Fatal(err)
	}
	if err := work("merge_review", 5); err == nil || remote.review.State != "open" {
		t.Error("other room merged unapproved flow delivery")
	}
	if err := work("close", 0); err == nil || remote.closed != 0 {
		t.Error("other room closed unapproved flow delivery")
	}
	if _, err := h.im.ApproveFlowStage(flow.ID, "draft"); err != nil {
		t.Fatal(err)
	}
	if err := work("merge_review", 5); err != nil || remote.review.State != "landed" {
		t.Fatalf("approved merge: %v", err)
	}
	if err := work("close", 5); err != nil || remote.closed != 1 {
		t.Fatalf("approved close: %v", err)
	}
}

func TestScionReviewRejectsChangedInput(t *testing.T) {
	h, room, remote := repositoryTestRoom(t)
	source := scionIssue{Number: 1, State: "closed", Reason: "completed", Paths: []string{"quickstart.md"}}
	remote.issues[1] = source
	var review scionIssue
	if err := json.Unmarshal([]byte(`{"number":2,"state":"open","board_lane":"ready","relations":[{"kind":"blocked_by","number":1,"state":"closed","close_reason":"completed"}]}`), &review); err != nil {
		t.Fatal(err)
	}
	remote.issues[2] = review
	if _, err := repositoryInputVersions(t.Context(), remote, room, review); err == nil {
		t.Fatal("accepted local-only input")
	}
	source.Progress = []scionProgress{{Branch: "test", Commit: strings.Repeat("a", 66)}}
	remote.issues[1] = source
	inputs, err := repositoryInputVersions(t.Context(), remote, room, review)
	if err != nil || inputs[1] != source.Progress[0].Commit {
		t.Fatal(inputs, err)
	}
	source.Progress[0].Commit = strings.Repeat("b", 66)
	remote.issues[1] = source
	if _, err := h.deliverRepositoryScionIssue(t.Context(), remote, room, review, &conversationLease{inputs: inputs}, scionWorkInput{}); err == nil || !strings.Contains(err.Error(), "versions changed") {
		t.Fatal(err)
	}
}
