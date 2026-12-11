package api

import (
	"context"
	"strings"
	"testing"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/im"
)

func TestScionHandoffFromIssueCommentPostsOnceInOriginalTaskTopic(t *testing.T) {
	h := newAppTaskTestHandler(t)
	h.registerAppRoomTools("agent-dev")
	client := taskMCPClient(t, h, "agent-dev")
	room, err := h.im.CreateRoom(im.CreateRoomRequest{Title: "Scion", CreatorID: "admin", Type: apitypes.RoomTypeScion, MemberIDs: []string{"dev", "qa", "manager"}, CoordinatorID: "manager", ScionRepository: "user/acme/demo"})
	if err != nil {
		t.Fatal(err)
	}
	input := func(text string) im.Message {
		msg, err := h.im.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: "admin", Content: text})
		if err != nil {
			t.Fatal(err)
		}
		return msg
	}
	original, other := input("Research report"), input("Unrelated request")
	remote := &testScion{issues: map[int]scionIssue{}, deps: map[int][]int{}, files: map[string]string{}, branches: map[string]string{"trunk": strings.Repeat("a", 66)}}
	h.scionRooms.connect = func(context.Context, apitypes.Room) (scionClient, error) { return remote, nil }
	work := func(actor string, in scionWorkInput) any {
		t.Helper()
		out, err := h.scionConversation(context.Background(), room.ID, actor, in, false)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	epic := work("manager", scionWorkInput{Operation: "create", Kind: "epic", Title: "Research", SourceID: original.ID}).(apitypes.ScionWorkItem)
	if epic.Path != "" || epic.Branch != "" || epic.Kind != "epic" {
		t.Fatalf("epic: %+v", epic)
	}
	child := scionWorkInput{Operation: "create", Kind: "feature", Title: "Collect evidence", Path: "sources.md", OwnerID: "dev", SourceID: original.ID, Parent: epic.Number}
	item := work("manager", child).(apitypes.ScionWorkItem)
	if work("manager", child).(apitypes.ScionWorkItem).Number != item.Number || item.OwnerID != h.resolveCSGClawParticipantUserID("dev") || remote.issues[item.Number].Kind != "feature" || remote.issues[item.Number].Parent != epic.Number {
		t.Fatalf("assignment or hierarchy lost: %+v %+v", item, remote.issues)
	}
	next := work("manager", scionWorkInput{Operation: "create", Title: "Verify", Path: "report.md", SourceID: original.ID, Parent: epic.Number, OwnerID: "qa", Blockers: []int{item.Number}}).(apitypes.ScionWorkItem)
	if next.Kind != "task" || len(remote.deps[next.Number]) != 1 || remote.deps[next.Number][0] != item.Number {
		t.Fatalf("incorrect prerequisite: %+v", remote.deps)
	}
	if _, err := h.scionConversation(context.Background(), room.ID, "manager", scionWorkInput{Operation: "close", Number: epic.Number}, false); err == nil {
		t.Fatal("closed epic before children were accepted")
	}
	for _, op := range []string{"claim", "claim", "progress", "progress", "deliver", "deliver", "close", "close"} {
		work("dev", scionWorkInput{Operation: op, Number: item.Number, Stage: "test", Progress: "Verified", Content: "Evidence"})
	}
	saved, _ := h.im.Room(room.ID)
	var steps []string
	for _, event := range saved.Messages {
		if event.Event == nil || event.Event.Key != "scion_issue_changed" || event.Event.Title != "#2" {
			continue
		}
		action, _ := event.Metadata["scion_action"].(string)
		steps = append(steps, action)
		if action == "created" && event.Metadata["issue_assignee"] != item.OwnerID {
			t.Fatalf("missing assignment: %+v", event)
		}
		if event.RelatesTo != nil || len(event.Mentions) > 0 || event.CreatedAt.IsZero() {
			t.Fatalf("misrouted state event: %+v", event)
		}
		_, admitted, err := h.im.AdmitAutonomousNotification(room.ID, event.ID, "qa")
		if admitted || err != nil {
			t.Fatalf("state event woke a member: %+v %v", event, err)
		}
	}
	if strings.Join(steps, ",") != "created,claimed,test,delivered,closed" {
		t.Fatalf("expected one event for each confirmed transition: %v", steps)
	}
	body := "Verified the sources and published sources.md."
	work("dev", scionWorkInput{Operation: "comment", Number: item.Number, Body: body})
	if len(remote.issues[item.Number].Comments) != 1 {
		t.Fatal("missing evidence comment")
	}
	event, err := h.im.DeliverEvent(im.DeliverEventRequest{RoomID: room.ID, SenderID: "qa", Content: "Please check.", Metadata: map[string]any{im.ScionIssueNoticeKey: "2"}, Event: &im.EventPayload{Key: im.ScionIssueMentionEventKey, TargetIDs: []string{h.im.ResolveUserID("dev")}}})
	if err != nil {
		t.Fatal(err)
	}
	// Even a turn woken by an issue comment sends this explicitly chosen handoff to the topic.
	args := map[string]any{"room_id": room.ID, "handoff_issue": item.Number, "mention_id": "qa", "content": "Sources verified. Please start #3."}
	if err := h.bindAutonomousRoomMessage(args, "message_send", room.ID, original.ID, event.ID); err != nil {
		t.Fatal(err)
	}
	var sent, retry im.Message
	callTaskTool(t, client, "message_send", args, &sent)
	callTaskTool(t, client, "message_send", args, &retry)
	if sent.ID == "" || sent.ID != retry.ID || sent.RelatesTo == nil || sent.RelatesTo.EventID != original.ID || !h.participantBridgeTargetForRoomMember("dev").matches(sent.SenderID) || !strings.Contains(sent.Content, "[#2](https://scion.opencsg.com/acme/demo/issues/2)") {
		t.Fatalf("bad visible handoff: %+v %+v", sent, retry)
	}
	thread, err := h.im.GetThread(room.ID, original.ID)
	if err != nil {
		t.Fatal(err)
	}
	copies := 0
	for _, msg := range thread.Replies {
		if msg.ID == sent.ID {
			copies++
		}
	}
	if copies != 1 || len(remote.issues[item.Number].Comments) != 1 {
		t.Fatalf("duplicated handoff: topic copies %d, comments %+v", copies, remote.issues[item.Number].Comments)
	}
	for _, id := range []string{"qa", "manager", "admin"} {
		_, admitted, err := h.im.AdmitAutonomousNotification(room.ID, sent.ID, id)
		if err != nil || admitted != (id == "qa") {
			t.Fatalf("recipient %s: %v %v", id, admitted, err)
		}
	}
	args["thread_root_id"] = other.ID
	denyTaskTool(t, client, "message_send", args)
	delete(args, "thread_root_id")
	args["mention_id"] = "admin"
	denyTaskTool(t, client, "message_send", args)
	args["mention_id"] = "outsider"
	denyTaskTool(t, client, "message_send", args)
	args["mention_id"] = "qa"
	args["handoff_issue"] = 999
	denyTaskTool(t, client, "message_send", args)

	for _, op := range []string{"claim", "deliver", "close"} {
		work("qa", scionWorkInput{Operation: op, Number: next.Number, Content: "Accepted"})
	}
	closed := work("manager", scionWorkInput{Operation: "close", Number: epic.Number}).(scionIssue)
	if closed.State != "closed" || closed.Reason != "completed" {
		t.Fatalf("completed epic stayed open: %+v", closed)
	}
}
