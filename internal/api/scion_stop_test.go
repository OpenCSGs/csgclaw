package api

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/im"
	"csgclaw/internal/roomtask"
)

type scionStopClient struct {
	*testScion
	releases []int
	t        *testing.T
}

func (c *scionStopClient) Call(ctx context.Context, name string, args map[string]any, out any) error {
	if name == "issue_claim_release" {
		n := args["number"].(int)
		want := len(c.releases) + 1
		if args["run_id"] != fmt.Sprintf("private-run-%d", want) || args["fencing_token"] != int64(want) {
			c.t.Fatal("wrong claim handle")
		}
		c.releases = append(c.releases, n)
	}
	return c.testScion.Call(ctx, name, args, out)
}

func TestScionStopGroupReleasesAndNotifiesWithoutClosing(t *testing.T) {
	h, room, remote := repositoryTestRoom(t)
	remote.issues[27] = scionIssue{Number: 27, Kind: "epic", State: "open"}
	remote.issues[28] = scionIssue{Number: 28, Parent: 27, State: "open", Lane: "ready", Title: "Build"}
	remote.issues[29] = scionIssue{Number: 29, Parent: 27, State: "open", Lane: "blocked", Title: "Test"}
	remote.issues[30] = scionIssue{Number: 30, State: "open", Lane: "ready"}
	client := &scionStopClient{testScion: remote, t: t}
	h.scionRooms.connect = func(context.Context, apitypes.Room) (scionClient, error) { return client, nil }
	post := func(target, text, topic string) string {
		t.Helper()
		req := im.CreateMessageRequest{RoomID: room.ID, SenderID: "admin", MentionID: target, Content: text}
		if topic != "" {
			req.RelatesTo = &im.MessageRelation{RelType: im.RelationTypeThread, EventID: topic}
		}
		m, err := h.im.CreateMessage(req)
		if err != nil {
			t.Fatal(err)
		}
		return m.ID
	}
	root := post("manager", "Build and test", "")
	for _, n := range []int{28, 29} {
		if err := h.im.LinkScionIssue(room.ID, n, root, 0); err != nil {
			t.Fatal(err)
		}
	}
	first := post("dev", "Start", root)
	claim := scionWorkInput{Operation: "claim", Number: 28, SourceID: first}
	if _, err := h.scionConversation(t.Context(), room.ID, "dev", claim, false); err != nil {
		t.Fatal(err)
	}
	queued := post("qa", "Test after build", root)
	control := &roomStopControl{leases: []apitypes.ParticipantWorkUpdate{
		{RoomID: room.ID, ParticipantID: "pt-dev", RequestID: first, ThreadRootID: root, LeaseID: "running"},
	}, confirm: func() {
		if len(client.releases) != 0 || remote.issues[28].Claim == nil {
			t.Fatal("claim released before the stop was confirmed")
		}
	}}
	h.participantWork = control
	h.imBus = im.NewBus()
	events, closeBus := h.imBus.Subscribe()
	defer closeBus()
	dev, closeDev := h.participantBridge.Subscribe("pt-dev")
	defer closeDev()
	qa, closeQA := h.participantBridge.Subscribe("pt-qa")
	defer closeQA()
	source := post("manager", "取消 Epic #27 的整组工作", root)
	req := roomtask.TurnContextRequest{RoomID: room.ID, ParticipantID: "pt-manager", SourceID: source}
	turn, err := h.roomExecutionContext(req)
	if err != nil || turn.Skip || turn.Notification == nil || remote.closed != 0 || len(control.stops) != 0 {
		t.Fatal("the coordinator must interpret the message before any mutation", err)
	}
	if _, err := h.scionConversation(t.Context(), room.ID, "manager", scionWorkInput{Operation: "close", Number: 27, CloseReason: "not_planned", SourceID: source}, false); err == nil {
		t.Fatal("stopping work authorized closing the epic")
	}
	input := scionWorkInput{Operation: "cancel", Number: 27, All: true, SourceID: source}
	for range 2 {
		out, err := h.scionConversation(t.Context(), room.ID, "manager", input, false)
		if err != nil || !slices.Equal(out.(scionStopResult).Stopped, []int{28, 29}) || len(out.(scionStopResult).NoticeFailed) > 0 {
			t.Fatal(out, err)
		}
	}
	if !slices.Equal(client.releases, []int{28}) || len(control.stops) != 1 || remote.closed != 0 || remote.issues[28].Claim != nil {
		t.Fatal("expected a single stop and release without closing anything")
	}
	for len(events) > 0 {
		h.PublishParticipantEvent(<-events)
	}
	for _, member := range []string{"pt-dev", "pt-qa"} {
		inbox := dev
		if member == "pt-qa" {
			inbox = qa
		}
		if len(inbox) != 1 {
			t.Fatal("missing or duplicate stop event", member, len(inbox))
		}
		event := <-inbox
		if event.ThreadRootID != root || !event.NotificationOnly {
			t.Fatal("unexpected stop event", event)
		}
		page, err := h.im.PrepareUnread(room.ID, member, root, 10, true)
		if err != nil || len(page.Messages) != 1 || page.Messages[0].ID != event.MessageID || !strings.Contains(page.Messages[0].Content, "#28, #29") {
			t.Fatal("stop notice missing from unread messages", member, err)
		}
		stopped, err := h.roomExecutionContext(roomtask.TurnContextRequest{RoomID: room.ID, ParticipantID: member, SourceID: event.MessageID})
		if err != nil || !stopped.Skip {
			t.Fatal("a stop notice must not start a model turn", err)
		}
	}
	if turn, err := h.roomExecutionContext(roomtask.TurnContextRequest{RoomID: room.ID, ParticipantID: "pt-qa", SourceID: queued}); err != nil || !turn.Skip {
		t.Fatal("queued work was admitted after the user's stop", err)
	}
	if _, err := h.scionConversation(t.Context(), room.ID, "dev", claim, false); err == nil {
		t.Fatal("the old execution reclaimed the stopped issue")
	}
	for _, member := range []string{"manager", "dev", "qa"} {
		next := post(member, "What was stopped?", "")
		turn, err := h.roomExecutionContext(roomtask.TurnContextRequest{RoomID: room.ID, ParticipantID: "pt-" + member, SourceID: next})
		if err != nil || turn.Skip || strings.Count(turn.SnapshotJSON, `"stopped_by_user":true`) != 2 || strings.Contains(turn.SnapshotJSON, "private-run") {
			t.Fatal("missing shared stop context", member, turn.SnapshotJSON, err)
		}
	}
	resume := post("dev", "Please resume #28", root)
	claim.SourceID = resume
	if _, err := h.scionConversation(t.Context(), room.ID, "dev", claim, false); err != nil {
		t.Fatal("new human request could not resume the issue", err)
	}
	if latest := h.im.ScionIssueContext(room.ID, resume); latest[0].StoppedByUser || latest[0].Number != 28 {
		t.Fatal("the resumed work was still marked stopped", latest)
	}
}

func TestScionStopNeedsCurrentHumanAndConfirmedExecution(t *testing.T) {
	h, room, remote := repositoryTestRoom(t)
	remote.issues[18] = scionIssue{Number: 18, State: "open", Lane: "ready"}
	root, err := h.im.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: "admin", Content: "Build", MentionID: "dev"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.scionConversation(t.Context(), room.ID, "dev", scionWorkInput{Operation: "claim", Number: 18, SourceID: root.ID}, false); err != nil {
		t.Fatal(err)
	}
	ctrl := &roomStopControl{leases: []apitypes.ParticipantWorkUpdate{
		{RoomID: room.ID, ParticipantID: "pt-dev", RequestID: root.ID, LeaseID: "running"},
	}, confirm: func() {}, pending: true}
	h.participantWork = ctrl
	request := func(sender, text string) scionWorkInput {
		t.Helper()
		msg, err := h.im.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: sender, MentionID: "manager", Content: text,
			RelatesTo: &im.MessageRelation{RelType: im.RelationTypeThread, EventID: root.ID}})
		if err != nil {
			t.Fatal(err)
		}
		return scionWorkInput{Operation: "cancel", Number: 18, SourceID: msg.ID}
	}
	for _, in := range []scionWorkInput{request("dev", "停止 #18"), request("admin", "不要停止 #18"), request("admin", "看看 #18")} {
		if _, err := h.scionConversation(t.Context(), room.ID, "manager", in, false); err == nil {
			t.Fatal("invalid stop request accepted")
		}
	}
	in := request("admin", "刚才那个先别做了")
	if _, err := h.scionConversation(t.Context(), room.ID, "qa", in, false); err == nil {
		t.Fatal("non-coordinator stopped another worker")
	}
	out, err := h.scionConversation(t.Context(), room.ID, "manager", in, false)
	if err != nil || !slices.Equal(out.(scionStopResult).StopUnconfirmed, []int{18}) || len(ctrl.stops) != 1 || remote.issues[18].Claim == nil || remote.closed != 0 {
		t.Fatal("unconfirmed stop released or closed the issue", out, err)
	}
	if latest := h.im.ScionIssueContext(room.ID, in.SourceID); !latest[0].StopUnconfirmed || !latest[0].StoppedByUser {
		t.Fatal("stop request was not visible to the next turn", latest)
	}
}

func TestScionStopSharedTurnReleasesEachClaimOnce(t *testing.T) {
	h, room, remote := repositoryTestRoom(t)
	client := &scionStopClient{testScion: remote, t: t}
	h.scionRooms.connect = func(context.Context, apitypes.Room) (scionClient, error) { return client, nil }
	root, err := h.im.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: "admin", Content: "Build", MentionID: "dev"})
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{18, 19} {
		remote.issues[n] = scionIssue{Number: n, State: "open", Lane: "ready"}
		if _, err := h.scionConversation(t.Context(), room.ID, "dev", scionWorkInput{Operation: "claim", Number: n, SourceID: root.ID}, false); err != nil {
			t.Fatal(err)
		}
	}
	ctrl := &roomStopControl{leases: []apitypes.ParticipantWorkUpdate{
		{RoomID: room.ID, ParticipantID: "pt-dev", RequestID: root.ID, LeaseID: "shared"},
	}, confirm: func() {}}
	h.participantWork = ctrl
	msg, err := h.im.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: "admin", MentionID: "manager", Content: "停止 #18、#19"})
	if err != nil {
		t.Fatal(err)
	}
	out, err := h.scionConversation(t.Context(), room.ID, "manager", scionWorkInput{Operation: "cancel", All: true, SourceID: msg.ID}, false)
	if err != nil || len(ctrl.stops) != 1 || !slices.Equal(client.releases, []int{18, 19}) || remote.closed != 0 {
		t.Fatal("shared turn did not stop once and release both claims", out, err)
	}
}
