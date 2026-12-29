package api

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/im"
	"csgclaw/internal/roomtask"
)

func TestScionCancellationMessageReportsWithoutModel(t *testing.T) {
	h, room, remote := repositoryTestRoom(t)
	remote.issues[27] = scionIssue{Number: 27, Kind: "epic", State: "open"}
	remote.issues[28] = scionIssue{Number: 28, Parent: 27, State: "open", Lane: "ready"}
	remote.issues[29] = scionIssue{Number: 29, Parent: 27, State: "open", Lane: "blocked"}
	remote.issues[30] = scionIssue{Number: 30, State: "open", Lane: "ready"}
	root, err := h.im.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: "admin", Content: "Build #28", MentionID: "dev"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = h.scionConversation(t.Context(), room.ID, "dev", scionWorkInput{Operation: "claim", Number: 28, SourceID: root.ID}, false)
	if err != nil {
		t.Fatal(err)
	}
	queued, err := h.im.CreateMessage(im.CreateMessageRequest{
		RoomID: room.ID, SenderID: "admin", Content: "Continue #28", MentionID: "dev",
		RelatesTo: &im.MessageRelation{RelType: im.RelationTypeThread, EventID: root.ID},
	})
	if err != nil {
		t.Fatal(err)
	}
	control := &roomStopControl{leases: []apitypes.ParticipantWorkUpdate{
		{RoomID: room.ID, ParticipantID: "pt-dev", RequestID: root.ID, LeaseID: "running"},
	}, confirm: func() {}}
	h.participantWork = control
	send := func(body string) string {
		t.Helper()
		msg, err := h.im.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: "admin", Content: body, MentionID: "manager"})
		if err != nil {
			t.Fatal(err)
		}
		req := roomtask.TurnContextRequest{RoomID: room.ID, ParticipantID: "pt-manager", SourceID: msg.ID}
		for range 2 {
			turn, err := h.roomExecutionContext(req)
			if err != nil || !turn.Skip {
				t.Fatal("cancellation entered the model", err)
			}
		}
		report, ok := h.im.MessageBody(room.ID, scionKey(room.ID, "cancellation/"+msg.ID, 0))
		if !ok {
			t.Fatal("missing cancellation report")
		}
		return report.Content
	}
	if report := send("取消 #27"); !strings.Contains(report, "#27 未取消") || !strings.Contains(report, "#28, #29") || remote.closed != 0 || len(control.stops) != 0 {
		t.Fatal(report)
	}
	if report := send("取消 #27、#28、#29"); !strings.Contains(report, "已取消 #28, #29, #27") || remote.closed != 3 || remote.issues[30].State != "open" || len(control.stops) != 1 {
		t.Fatal(report)
	}
	turn, err := h.roomExecutionContext(roomtask.TurnContextRequest{RoomID: room.ID, ParticipantID: "pt-dev", SourceID: queued.ID})
	if err != nil || !turn.Skip {
		t.Fatal("queued message woke a cancelled worker", err)
	}
}

func TestScionCancellationScope(t *testing.T) {
	for _, tc := range []struct {
		text       string
		numbers    []int
		repository bool
	}{
		{"请关闭 #18", []int{18}, false},
		{"把 #18、#19 和 #20 都取消吧", []int{18, 19, 20}, false},
		{"#19 不做了", []int{19}, false},
		{"全部关闭吧", nil, false},
		{"全部关了", nil, false},
		{"关闭本房间的所有议题", nil, false},
		{"把这个仓库里的所有 issue 都关闭吧", nil, true},
		{"请把当前仓库的议题全部关闭", nil, true},
		{"Please close all open issues in this repository.", nil, true},
		{"cancel #18 and #19", []int{18, 19}, false},
	} {
		scope, err := scionCancellationScope(im.Message{Content: tc.text})
		if err != nil || scope.repository != tc.repository || !slices.Equal(scope.numbers, tc.numbers) {
			t.Errorf("%s: %+v %v", tc.text, scope, err)
		}
	}
	for _, text := range []string{"不要全部关闭", "如何关闭 #18？", "如果测试失败就关闭 #18", "请解释“全部关闭吧”", "不要关闭 #19，关闭 #18", "取消 #18 19", "关闭 #18 吗", "close #1 after review", "cancel all except #19", "关闭 #1-#4", "请把 #18 标成已完成"} {
		if scope, err := scionCancellationScope(im.Message{Content: text}); err == nil {
			t.Errorf("unsafe cancellation %s: %+v", text, scope)
		}
	}
}

func TestScionCancellationRequiresBoundHumanAndCurrentCoordinator(t *testing.T) {
	h, room, remote := repositoryTestRoom(t)
	remote.issues[18] = scionIssue{Number: 18, State: "open", Lane: "blocked"}
	remote.issues[19] = scionIssue{Number: 19, State: "open", Lane: "ready"}
	send := func(who, content string) string {
		m, err := h.im.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: who, Content: content, MentionID: "manager"})
		if err != nil {
			t.Fatal(err)
		}
		return m.ID
	}
	work := func(actor string, in scionWorkInput) error {
		_, err := h.scionConversation(t.Context(), room.ID, actor, in, false)
		return err
	}
	in := scionWorkInput{Number: 18, Operation: "close", CloseReason: "not_planned"}
	deny := func(actor string, request scionWorkInput) {
		t.Helper()
		if err := work(actor, request); err == nil || remote.closed != 0 {
			t.Fatal("allowed cancellation", actor, request, err)
		}
	}
	deny("manager", in)
	in.SourceID = send("admin", "看看 #18")
	deny("manager", in)
	old := send("admin", "取消 #18")
	in.SourceID = old
	deny("dev", in)
	in.Number = 19
	deny("manager", in)
	in.Number = 18
	send("admin", "先不要取消")
	deny("manager", in)
	args := map[string]any{"source_message_id": old}
	if err := h.scopeAppPlatformRoomConversation("agent-manager", "room_scion_work", "csgclaw-im:manager:room:"+room.ID, "event", args); err != nil || args["source_message_id"] != "event" {
		t.Fatal("spoofed source", args, err)
	}
	notice, err := h.im.DeliverEvent(im.DeliverEventRequest{RoomID: room.ID, SenderID: "dev", Content: "取消 #18", Metadata: map[string]any{im.ScionIssueNoticeKey: "18"}, Event: &im.EventPayload{Key: im.ScionIssueMentionEventKey, TargetIDs: []string{h.im.ResolveUserID("manager")}}})
	if err != nil {
		t.Fatal(err)
	}
	in.SourceID = notice.ID
	deny("manager", in)
	in.SourceID = send("admin", "取消 #18")
	for _, reason := range []string{"", "completed", "forced"} {
		other := in
		other.CloseReason = reason
		deny("manager", other)
	}
	if err := work("manager", in); err != nil || remote.issues[18].Reason != "not_planned" || remote.issues[19].State != "open" {
		t.Fatal("coordinator could not cancel a blocked issue", err)
	}
	if err := work("manager", in); err != nil || remote.closed != 1 {
		t.Fatal("repeated cancellation", err)
	}
}

func TestScionCancellationUsesActualDiscussionScope(t *testing.T) {
	h, room, remote := repositoryTestRoom(t)
	message := func(body, topic string) im.Message {
		req := im.CreateMessageRequest{RoomID: room.ID, SenderID: "admin", Content: body}
		if topic != "" {
			req.RelatesTo = &im.MessageRelation{RelType: im.RelationTypeThread, EventID: topic}
		}
		m, err := h.im.CreateMessage(req)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	for _, n := range []int{18, 19, 20, 25} {
		remote.issues[n] = scionIssue{Number: n, State: "open", Lane: "ready"}
	}
	remote.issues[11] = scionIssue{Number: 11, State: "closed", Reason: "completed"}
	remote.issues[12] = scionIssue{Number: 12, State: "closed", Reason: "not_planned"}
	cancel := func(source im.Message) (scionCancellationResult, error) {
		out, err := h.scionConversation(t.Context(), room.ID, "manager", scionWorkInput{SourceID: source.ID, Operation: "close", CloseReason: "not_planned", All: true}, false)
		if err != nil {
			return scionCancellationResult{}, err
		}
		return out.(scionCancellationResult), nil
	}
	if _, err := cancel(message("全部关闭吧", "")); err == nil || remote.closed != 0 {
		t.Fatal("expanded an empty room to the whole repository")
	}
	a, b := message("Blog", ""), message("Other work", "")
	for n, root := range map[int]string{18: a.ID, 19: a.ID, 20: b.ID} {
		if err := h.im.LinkScionIssue(room.ID, n, root, 0); err != nil {
			t.Fatal(err)
		}
	}
	got, err := cancel(message("全部关闭吧", a.ID))
	if err != nil || !slices.Equal(got.Cancelled, []int{18, 19}) {
		t.Fatal(got, err)
	}
	got, err = cancel(message("全部关闭吧", ""))
	if err != nil || !slices.Equal(got.Cancelled, []int{20}) || remote.issues[25].State != "open" {
		t.Fatal(got, err)
	}
	got, err = cancel(message("关闭当前仓库所有议题", ""))
	if err != nil || !slices.Equal(got.Cancelled, []int{25}) || !slices.Equal(got.AlreadyClosed, []int{11, 12, 18, 19, 20}) || remote.issues[11].Reason != "completed" || remote.closed != 4 {
		t.Fatal(got, err)
	}
}

func TestScionCancellationLeavesOtherWorkInSameTurnRunning(t *testing.T) {
	h, room, remote := repositoryTestRoom(t)
	for _, n := range []int{18, 19} {
		remote.issues[n] = scionIssue{Number: n, State: "open", Lane: "ready"}
		if _, err := h.scionConversation(t.Context(), room.ID, "dev", scionWorkInput{Operation: "claim", Number: n, SourceID: "shared"}, false); err != nil {
			t.Fatal(err)
		}
	}
	tracker := &roomStopControl{leases: []apitypes.ParticipantWorkUpdate{
		{RoomID: room.ID, ParticipantID: h.participantBridgeTargetForRoomMember("dev").bridgeID, RequestID: "shared", LeaseID: "shared-lease"},
	}, confirm: func() { t.Fatal("the same turn still owns #19") }}
	h.participantWork = tracker
	msg, err := h.im.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: "admin", Content: "取消 #18"})
	if err != nil {
		t.Fatal(err)
	}
	res, err := h.scionConversation(t.Context(), room.ID, "manager", scionWorkInput{Operation: "close", CloseReason: "not_planned", Number: 18, SourceID: msg.ID}, false)
	if err != nil || !slices.Equal(res.(scionCancellationResult).StopUnconfirmed, []int{18}) || remote.issues[19].Claim == nil {
		t.Fatal("shared request status", res, err)
	}
}

func TestScionCancelFollowsCoordinatorChange(t *testing.T) {
	h, room, remote := repositoryTestRoom(t)
	remote.issues[18] = scionIssue{Number: 18, State: "open", Lane: "ready"}
	next := "qa"
	if _, err := h.im.UpdateRoom(room.ID, im.UpdateRoomRequest{CoordinatorID: &next}); err != nil {
		t.Fatal(err)
	}
	msg, err := h.im.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: "admin", Content: "请关闭 #18"})
	if err != nil {
		t.Fatal(err)
	}
	in := scionWorkInput{Operation: "close", Number: 18, CloseReason: "not_planned", SourceID: msg.ID}
	if _, err := h.scionConversation(t.Context(), room.ID, "manager", in, false); err == nil {
		t.Fatal("former coordinator retained authority")
	}
	if _, err := h.scionConversation(t.Context(), room.ID, next, in, false); err != nil || remote.issues[18].Reason != "not_planned" {
		t.Fatalf("new coordinator could not cancel: %v", err)
	}
}

func TestScionCancelRoomIncludesCreatedEpicAndKeepsUnrelatedWork(t *testing.T) {
	h, room, remote := repositoryTestRoom(t)
	goal, err := h.im.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: "admin", Content: "Build a blog"})
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range []scionWorkInput{{Kind: "epic", Title: "Blog"}, {Title: "Spec", Parent: 1}, {Title: "Frontend", Parent: 1}} {
		item.Operation, item.SourceID = "create", goal.ID
		if _, err = h.scionConversation(t.Context(), room.ID, "manager", item, false); err != nil {
			t.Fatal(err)
		}
	}
	remote.issues[4] = scionIssue{Number: 4, State: "open", Lane: "ready"}
	msg, err := h.im.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: "admin", Content: "全部关闭吧"})
	if err != nil {
		t.Fatal(err)
	}
	res, err := h.scionConversation(t.Context(), room.ID, "manager", scionWorkInput{Operation: "close", CloseReason: "not_planned", All: true, SourceID: msg.ID}, false)
	if err != nil || !slices.Equal(res.(scionCancellationResult).Cancelled, []int{2, 3, 1}) || remote.issues[4].State != "open" {
		t.Fatal(res, err)
	}
}

func TestScionCancellationStopsMatchingTurnWithoutDelivery(t *testing.T) {
	h, room, remote := repositoryTestRoom(t)
	remote.issues[18] = scionIssue{Number: 18, State: "open", Lane: "ready", Progress: []scionProgress{{Branch: "work", Commit: remote.branches["work"], Created: 1}}}
	remote.issues[19] = scionIssue{Number: 19, State: "open", Lane: "ready"}
	work := func(who string, in scionWorkInput) (any, error) {
		return h.scionConversation(t.Context(), room.ID, who, in, false)
	}
	for n, id := range map[int]string{18: "first", 19: "second"} {
		if _, err := work("dev", scionWorkInput{Operation: "claim", Number: n, SourceID: id}); err != nil {
			t.Fatal(err)
		}
	}
	participant := h.participantBridgeTargetForRoomMember("dev").bridgeID
	tracker := &roomStopControl{leases: []apitypes.ParticipantWorkUpdate{
		{RoomID: room.ID, ParticipantID: participant, RequestID: "second", LeaseID: "other"},
		{RoomID: room.ID, ParticipantID: participant, RequestID: "first", LeaseID: "target"},
	}, confirm: func() {}}
	h.participantWork = tracker
	before := remote.issues[18]
	m, err := h.im.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: "admin", Content: "关闭 #18"})
	if err != nil {
		t.Fatal(err)
	}
	in := scionWorkInput{Operation: "close", CloseReason: "not_planned", Number: 18, SourceID: m.ID}
	remote.failClose = true
	out, err := work("manager", in)
	if err != nil || len(out.(scionCancellationResult).Failed) != 1 || len(tracker.stops) != 0 {
		t.Fatal("failed closure stopped work", out, err)
	}
	remote.failClose = false
	out, err = work("manager", in)
	if err != nil || len(out.(scionCancellationResult).Cancelled) != 1 || len(tracker.stops) != 1 || tracker.stops[0].LeaseID != "target" {
		t.Fatal("wrong turn stopped", out, tracker.stops, err)
	}
	if _, ok := h.scionRooms.leases.Load(scionKey(room.ID, "issue", 18)); ok {
		t.Fatal("continued heartbeat")
	}
	if _, ok := h.scionRooms.leases.Load(scionKey(room.ID, "issue", 19)); !ok {
		t.Fatal("other task stopped")
	}
	if !reflect.DeepEqual(before.Progress, remote.issues[18].Progress) || remote.reviews != 0 || remote.commits != 0 {
		t.Fatal("changed existing files or reviewed cancelled work")
	}
	if _, err := work("dev", scionWorkInput{Number: 18, Operation: "deliver", Content: "late"}); err == nil {
		t.Fatal("late delivery")
	}
	if _, err := handoffRevision(remote.issues[18]); err == nil {
		t.Fatal("cancelled work handed off")
	}
	var successor scionIssue
	if err := json.Unmarshal([]byte(`{"relations":[{"kind":"blocked_by","number":18,"state":"closed","close_reason":"not_planned"}]}`), &successor); err != nil {
		t.Fatal(err)
	}
	if _, err := repositoryInputVersions(t.Context(), remote, room, successor); err == nil {
		t.Fatal("cancelled prerequisite unblocked work")
	}
}

type scionCancelTestClient struct {
	*testScion
	truncated bool
}

func (c *scionCancelTestClient) Call(ctx context.Context, name string, args map[string]any, out any) error {
	if name == "issue_graph" && c.truncated {
		return json.Unmarshal([]byte(`{"truncated":true}`), out)
	}
	if name == "issue_update" && args["number"] == 19 {
		return errors.New("permission denied")
	}
	err := c.testScion.Call(ctx, name, args, out)
	if name == "issue_update" && args["number"] == 18 && err == nil {
		return errors.New("response lost")
	}
	return err
}

func TestScionCancelEpicAfterChildrenAndRecoverLostReply(t *testing.T) {
	h, room, remote := repositoryTestRoom(t)
	client := &scionCancelTestClient{testScion: remote, truncated: true}
	h.scionRooms.connect = func(context.Context, apitypes.Room) (scionClient, error) { return client, nil }
	remote.issues[17] = scionIssue{Number: 17, Kind: "epic", State: "open"}
	for _, n := range []int{18, 19, 20} {
		remote.issues[n] = scionIssue{Number: n, Parent: 17, State: "open", Lane: "blocked"}
	}
	m, err := h.im.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: "admin", Content: "关闭当前仓库所有议题"})
	if err != nil {
		t.Fatal(err)
	}
	do := func() (any, error) {
		return h.scionConversation(t.Context(), room.ID, "manager", scionWorkInput{Operation: "close", CloseReason: "not_planned", SourceID: m.ID, All: true}, false)
	}
	if _, err := do(); err == nil || remote.closed != 0 {
		t.Fatal("truncated list")
	}
	client.truncated = false
	out, err := do()
	if err != nil {
		t.Fatal(err)
	}
	res := out.(scionCancellationResult)
	if !slices.Equal(res.Cancelled, []int{18, 20}) || len(res.Failed) != 2 || !strings.Contains(res.Failed[19], "permission") || remote.issues[17].State != "open" {
		t.Fatal(res)
	}
	remote.issues[19] = scionIssue{Number: 19, State: "closed", Reason: "completed", Parent: 17}
	out, err = do()
	if err != nil || !slices.Equal(out.(scionCancellationResult).Cancelled, []int{17}) || remote.closed != 3 {
		t.Fatal(out, err)
	}
}
