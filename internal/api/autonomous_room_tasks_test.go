package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"csgclaw/internal/agenttask"
	"csgclaw/internal/apitypes"
	"csgclaw/internal/im"
	"csgclaw/internal/participant"
	"csgclaw/internal/roomtask"
	"csgclaw/internal/taskcore"
	"csgclaw/internal/worklease"
)

func createAutonomousTaskFixture(t *testing.T, h *Handler) (im.Room, im.Message) {
	t.Helper()
	room, err := h.im.CreateRoom(im.CreateRoomRequest{
		Title: "Gomoku", CreatorID: "admin", MemberIDs: []string{"dev", "qa"}, Type: apitypes.RoomTypeAutonomous,
	})
	if err != nil {
		t.Fatal(err)
	}
	source, err := h.im.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: "admin", Content: "Build a Gomoku game"})
	if err != nil {
		t.Fatal(err)
	}
	return room, source
}

func TestAutonomousTaskWholeClaimRacesWithThreadSplit(t *testing.T) {
	h := newAppTaskTestHandler(t)
	store, err := taskcore.NewStore(filepath.Join(t.TempDir(), "tasks"))
	if err != nil {
		t.Fatal(err)
	}
	core := taskcore.NewService(taskcore.WithStore(store))
	h.SetRoomTaskCore(core)
	room, source := createAutonomousTaskFixture(t, h)
	type outcome struct {
		result autonomousTaskResponse
		err    error
	}
	start := make(chan struct{})
	results := make(chan outcome, 2)
	run := func(actor, tool string, args map[string]any) {
		<-start
		value, err := h.runAutonomousTaskTool(actor, tool, args)
		results <- outcome{value.(autonomousTaskResponse), err}
	}
	go run("agent-dev", "autonomous_task_claim", map[string]any{"room_id": room.ID, "source_message_id": source.ID})
	go run("agent-qa", "autonomous_task_split", map[string]any{"room_id": room.ID, "thread_root_id": source.ID, "source_message_id": source.ID,
		"parts": []map[string]string{{"title": "Board", "scope": "board.ts"}, {"title": "Strategy", "scope": "strategy.ts"}}})
	close(start)
	wins := 0
	for range 2 {
		got := <-results
		if got.err != nil || len(got.result.Tasks) == 0 || got.result.NotificationPending {
			t.Fatalf("unexpected outcome: %+v", got)
		}
		if got.result.Accepted {
			wins++
		} else if got.result.Reason == "" {
			t.Fatal("conflict did not explain the current decision")
		}
	}
	reopened := taskcore.NewService(taskcore.WithStore(store))
	tasks := reopened.ListByAssignment(taskcore.AssignmentTypeRoom, room.ID)
	var roots int
	for _, task := range tasks {
		if task.ParentID == "" {
			roots++
			if task.SourceMessageID != source.ID || task.AssignedTo == "" {
				t.Fatalf("invalid persisted owner: %+v", task)
			}
		}
	}
	if wins != 1 || roots != 1 || (len(tasks) != 1 && len(tasks) != 3) || len(h.roomTaskSvc.List("")) != 0 {
		t.Fatalf("wins=%d roots=%d tasks=%+v", wins, roots, tasks)
	}
	topic, err := h.im.GetThread(room.ID, source.ID)
	if err != nil || len(topic.Replies) != 1 {
		t.Fatalf("either winner should post one update in the original topic: %+v, %v", topic.Replies, err)
	}
	conversation := roomToolConversation(t, room.ID, "")
	for _, tc := range []struct{ tool, requested, want string }{
		{"message_send", "", source.ID},
		{"messages_read", "", ""},
		{"messages_read", source.ID, source.ID},
		{"messages_ack", "", ""},
		{"messages_ack", source.ID, source.ID},
	} {
		args := map[string]any{"room_id": room.ID, "thread_root_id": tc.requested}
		if err := h.scopeAppPlatformRoomConversation("agent-dev", tc.tool, conversation, source.ID, args); err != nil || args["thread_root_id"] != tc.want {
			t.Fatalf("%s with topic %q: %+v, %v", tc.tool, tc.requested, args, err)
		}
	}
}

func TestAutonomousCoalescedTurnCanReadAndAckConfirmedTaskTopic(t *testing.T) {
	h := newAppTaskTestHandler(t)
	room, first := createAutonomousTaskFixture(t, h)
	second, err := h.im.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: "admin", Content: "Add a score display"})
	if err != nil {
		t.Fatal(err)
	}
	if n, admitted, err := h.im.AdmitAutonomousNotification(room.ID, first.ID, "pt-dev"); err != nil || !admitted || n.Count != 2 {
		t.Fatalf("notification: %+v %v %v", n, admitted, err)
	}
	claim, err := h.runAutonomousTaskTool("agent-dev", "autonomous_task_claim", map[string]any{"room_id": room.ID, "source_message_id": second.ID})
	if err != nil || !claim.(autonomousTaskResponse).Accepted {
		t.Fatalf("claim: %+v %v", claim, err)
	}
	topic := claim.(autonomousTaskResponse).ThreadRootID
	if topic != second.ID {
		t.Fatalf("task topic = %s, want %s", topic, second.ID)
	}
	conversation := roomToolConversation(t, room.ID, "")
	for _, tool := range []string{"message_send", "messages_read", "messages_ack"} {
		args := map[string]any{"thread_root_id": topic}
		if err := h.scopeAppPlatformRoomConversation("agent-dev", tool, conversation, first.ID, args); err != nil || args["thread_root_id"] != topic || args["room_id"] != room.ID {
			t.Fatalf("%s could not use the coalesced task topic: %+v %v", tool, args, err)
		}
		if err := h.scopeAppPlatformRoomConversation("agent-dev", tool, conversation, first.ID, map[string]any{"thread_root_id": first.ID}); err == nil {
			t.Fatalf("%s accepted a topic without a confirmed task", tool)
		}
	}
}

func TestAutonomousRequestStopWithoutLeaseGuardsAndPausesRoom(t *testing.T) {
	h := newAppTaskTestHandler(t)
	h.serverNoAuth = true
	room, source := createAutonomousTaskFixture(t, h)
	metadata := map[string]any{"csgclaw": map[string]any{
		"delivery_kind": "activity",
		"request_id":    source.ID,
		"turn_progress": map[string]any{
			"id": "turn", "revision": float64(1), "status": "running",
			"capabilities": []any{"turn_stop_v1"},
			"started_at":   "2026-12-29T11:59:00Z", "updated_at": "2026-12-29T11:59:30Z", "items": []any{},
		},
	}}
	if _, err := h.im.DeliverMessage(im.DeliverMessageRequest{
		RoomID: room.ID, SenderID: "agent-dev", MessageID: "autonomous-progress-no-lease",
		Content: "partial", Metadata: metadata,
	}); err != nil {
		t.Fatal(err)
	}
	request := roomtask.TurnContextRequest{RoomID: room.ID, ParticipantID: "pt-dev", SourceID: source.ID, VideoFeedback: true}
	control := &roomStopControl{requestStopped: true}
	control.requestStopHook = func() {
		current, _ := h.im.Room(room.ID)
		if current.AutonomousState != nil && current.AutonomousState.Paused {
			t.Error("room paused before turn cancellation completed")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()
		queued := request
		queued.Context = ctx
		feedback, err := h.roomExecutionContext(queued)
		if err != nil || !feedback.Skip || ctx.Err() == nil {
			t.Errorf("feedback while request-scoped Stop is in progress: %+v, %v (context: %v)", feedback, err, ctx.Err())
		}
	}
	h.participantWork = control
	stopped := performParticipantWorkRequest(t, h, http.MethodPost, "/api/v1/channels/csgclaw/work:stop", map[string]any{
		"room_id": room.ID, "request_id": source.ID,
	})
	if stopped.Code != http.StatusAccepted {
		t.Fatalf("request-scoped autonomous stop status = %d, body=%s", stopped.Code, stopped.Body.String())
	}
	if !control.requestStopCalled {
		t.Fatal("runtime controller did not receive request-scoped autonomous stop")
	}
	current, _ := h.im.Room(room.ID)
	if current.AutonomousState == nil || !current.AutonomousState.Paused {
		t.Fatalf("autonomous room was not paused after stop: %+v", current.AutonomousState)
	}
	feedback, err := h.roomExecutionContext(roomtask.TurnContextRequest{
		RoomID: room.ID, ParticipantID: "pt-dev", SourceID: source.ID, VideoFeedback: true,
	})
	if err != nil || !feedback.Skip {
		t.Fatalf("feedback after request-scoped autonomous stop: %+v, %v", feedback, err)
	}
}

func TestAutonomousTaskToolsRecordIndependentPartsAndStayInScope(t *testing.T) {
	h := newAppTaskTestHandler(t)
	h.serverNoAuth = true
	room, source := createAutonomousTaskFixture(t, h)
	other, _ := createAutonomousTaskFixture(t, h)
	h.participant = participant.NewService(participant.NewMemoryStore([]apitypes.Participant{
		{ID: "pt-dev", Channel: participant.ChannelCSGClaw, Type: participant.TypeAgent, ChannelUserRef: "user-dev", LifecycleStatus: participant.LifecycleStatusActive},
		{ID: "pt-qa", Channel: participant.ChannelCSGClaw, Type: participant.TypeAgent, ChannelUserRef: "user-qa", LifecycleStatus: participant.LifecycleStatusActive},
	}))
	registry := worklease.NewRegistry(h.participant, h.im, worklease.NewBus())
	h.participantWork = registry
	for _, actor := range []string{"pt-dev", "pt-qa"} {
		if _, err := registry.StartOrRenew(context.Background(), worklease.ParticipantWorkLease{
			ParticipantID: actor, LeaseID: worklease.NewID(), RoomID: room.ID, ThreadRootID: source.ID, Kind: apitypes.ParticipantWorkKindAgentTurn,
		}); err != nil {
			t.Fatal(err)
		}
	}
	dev, qa := taskMCPClient(t, h, "agent-dev"), taskMCPClient(t, h, "agent-qa")
	var split autonomousTaskResponse
	callTaskTool(t, qa, "autonomous_task_split", map[string]any{"source_message_id": source.ID,
		"parts": []map[string]string{{"title": "Board", "scope": "board.ts"}, {"title": "Strategy", "scope": "strategy.ts"}}}, &split)
	if !split.Accepted || split.NotificationPending || len(split.Tasks) != 3 {
		t.Fatalf("split: %+v", split)
	}
	ids := make(map[string]string)
	for _, task := range split.Tasks {
		ids[task.Title] = task.ID
	}
	denyTaskTool(t, dev, "autonomous_task_claim", map[string]any{"task_id": ids["Board"], "room_id": other.ID})
	denyTaskTool(t, dev, "autonomous_tasks_list", map[string]any{"thread_root_id": "other-thread"})
	var claimed autonomousTaskResponse
	callTaskTool(t, dev, "autonomous_task_claim", map[string]any{"task_id": ids["Board"]}, &claimed)
	if !claimed.Accepted || claimed.NotificationPending {
		t.Fatalf("claim: %+v", claimed)
	}
	var conflict autonomousTaskResponse
	callTaskTool(t, qa, "autonomous_task_claim", map[string]any{"task_id": ids["Board"]}, &conflict)
	if conflict.Accepted || len(conflict.Tasks) != 3 {
		t.Fatalf("expected conflict with the existing assignment: %+v", conflict)
	}
	if _, err := h.agentTaskSvc.Claim(agenttask.ClaimInput{TaskID: ids["Strategy"], ParticipantID: "pt-dev"}); err == nil {
		t.Fatal("a personal task operation accepted a room task")
	}
	if _, err := h.agentTaskSvc.Update(agenttask.UpdateInput{TaskID: ids["Board"], ActorID: "pt-dev", Status: taskcore.StatusCompleted, Result: "wrong route"}); err == nil {
		t.Fatal("a personal task update accepted a room task")
	}
	var second autonomousTaskResponse
	callTaskTool(t, qa, "autonomous_task_claim", map[string]any{"task_id": ids["Strategy"]}, &second)
	if !second.Accepted {
		t.Fatalf("independent claim: %+v", second)
	}
	var handoff autonomousTaskResponse
	callTaskTool(t, dev, "autonomous_task_update", map[string]any{"task_id": ids["Board"], "status": "handed_off", "next_owner": "pt-qa", "summary": "Board is ready for integration"}, &handoff)
	if !handoff.Accepted || handoff.NotificationPending {
		t.Fatalf("handoff: %+v", handoff)
	}
	var takeover autonomousTaskResponse
	callTaskTool(t, qa, "autonomous_task_claim", map[string]any{"task_id": ids["Board"]}, &takeover)
	if !takeover.Accepted {
		t.Fatalf("takeover: %+v", takeover)
	}
	var premature autonomousTaskResponse
	callTaskTool(t, qa, "autonomous_task_update", map[string]any{"task_id": ids[source.Content], "status": "completed", "summary": "Integrated"}, &premature)
	if premature.Accepted {
		t.Fatal("parent completed before its parts")
	}
	for _, title := range []string{"Board", "Strategy", source.Content} {
		var completed autonomousTaskResponse
		callTaskTool(t, qa, "autonomous_task_update", map[string]any{"task_id": ids[title], "status": "completed", "summary": title + " verified"}, &completed)
		if !completed.Accepted || completed.NotificationPending {
			t.Fatalf("completion of %q: %+v", title, completed)
		}
	}
	view, err := h.im.GetThread(room.ID, source.ID)
	if err != nil || len(view.Replies) != 8 {
		t.Fatalf("want eight successful updates in original thread, got %d: %v", len(view.Replies), err)
	}
	unread, err := h.im.PrepareUnread(room.ID, "pt-dev", source.ID, 20, true)
	if err != nil || len(unread.Messages) != 6 {
		t.Fatalf("peer cannot read the task updates in the original thread: %+v, %v", unread, err)
	}
	out := httptest.NewRecorder()
	h.Routes().ServeHTTP(out, httptest.NewRequest(http.MethodGet, "/api/v1/rooms/"+room.ID+"/tasks", nil))
	if out.Code != http.StatusOK {
		t.Fatalf("room view: %d %s", out.Code, out.Body.String())
	}
}

func TestAutonomousVideoFeedbackDoesNotAdmitUnreadNotification(t *testing.T) {
	h := newAppTaskTestHandler(t)
	room, source := createAutonomousTaskFixture(t, h)
	request := roomtask.TurnContextRequest{RoomID: room.ID, ParticipantID: "pt-dev", SourceID: source.ID, VideoFeedback: true}
	feedback, err := h.roomExecutionContext(request)
	if err != nil || feedback.Skip || feedback.Role != roomtask.TurnRoleAutonomous || feedback.Notification != nil {
		t.Fatalf("video feedback context: %+v, %v", feedback, err)
	}
	request.VideoFeedback = false
	ordinary, err := h.roomExecutionContext(request)
	if err != nil || ordinary.Skip || ordinary.Notification == nil {
		t.Fatalf("ordinary notification context after feedback: %+v, %v", ordinary, err)
	}
}

func TestAutonomousVideoFeedbackHonorsRoomPause(t *testing.T) {
	h := newAppTaskTestHandler(t)
	room, source := createAutonomousTaskFixture(t, h)
	if err := h.im.PauseAutonomousRoom(room.ID, source.ID); err != nil {
		t.Fatal(err)
	}
	request := roomtask.TurnContextRequest{RoomID: room.ID, ParticipantID: "pt-dev", SourceID: source.ID, VideoFeedback: true}
	feedback, err := h.roomExecutionContext(request)
	if err != nil || !feedback.Skip || feedback.Notification != nil {
		t.Fatalf("video feedback after room pause: %+v, %v", feedback, err)
	}
	current, _ := h.im.Room(room.ID)
	if current.AutonomousState == nil || !current.AutonomousState.Paused {
		t.Fatal("video feedback changed the room pause state")
	}

	next, err := h.im.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: "admin", Content: "New request"})
	if err != nil {
		t.Fatal(err)
	}
	request.SourceID = next.ID
	request.VideoFeedback = false
	ordinary, err := h.roomExecutionContext(request)
	if err != nil || ordinary.Skip || ordinary.Notification == nil {
		t.Fatalf("new user message after room pause: %+v, %v", ordinary, err)
	}
	request.VideoFeedback = true
	feedback, err = h.roomExecutionContext(request)
	if err != nil || feedback.Skip || feedback.Role != roomtask.TurnRoleAutonomous || feedback.Notification != nil {
		t.Fatalf("video feedback after room resume: %+v, %v", feedback, err)
	}
}

func TestAutonomousVideoFeedbackWaitsForStopToSavePause(t *testing.T) {
	h := newAppTaskTestHandler(t)
	h.serverNoAuth = true
	room, source := createAutonomousTaskFixture(t, h)
	request := roomtask.TurnContextRequest{RoomID: room.ID, ParticipantID: "pt-dev", SourceID: source.ID, VideoFeedback: true}
	h.participantWork = &roomStopControl{confirm: func() {
		current, _ := h.im.Room(room.ID)
		if current.AutonomousState != nil && current.AutonomousState.Paused {
			t.Error("room paused before turn cancellation completed")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()
		queued := request
		queued.Context = ctx
		feedback, err := h.roomExecutionContext(queued)
		if err != nil || !feedback.Skip || ctx.Err() == nil {
			t.Errorf("feedback while Stop is in progress: %+v, %v (context: %v)", feedback, err, ctx.Err())
		}
	}}
	stopped := performParticipantWorkRequest(t, h, http.MethodPost, "/api/v1/channels/csgclaw/participants/dev/work:stop", map[string]any{
		"room_id": room.ID, "lease_id": worklease.NewID(), "request_id": source.ID,
	})
	if stopped.Code != http.StatusAccepted {
		t.Fatalf("stop: %d %s", stopped.Code, stopped.Body.String())
	}
	feedback, err := h.roomExecutionContext(request)
	if err != nil || !feedback.Skip {
		t.Fatalf("feedback after Stop: %+v, %v", feedback, err)
	}
}

func TestAutonomousRequestStopPauseFailureKeepsGuardAndReturnsAccepted(t *testing.T) {
	h := newAppTaskTestHandler(t)
	h.serverNoAuth = true
	path := filepath.Join(t.TempDir(), "im", "state.json")
	if err := im.SaveBootstrap(path, h.im.Bootstrap()); err != nil {
		t.Fatal(err)
	}
	persisted, err := im.NewServiceFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	h.im = persisted
	room, source := createAutonomousTaskFixture(t, h)
	metadata := map[string]any{"csgclaw": map[string]any{
		"delivery_kind": "activity",
		"request_id":    source.ID,
		"turn_progress": map[string]any{
			"id": "turn", "revision": float64(1), "status": "running",
			"capabilities": []any{"turn_stop_v1"},
			"started_at":   "2026-12-29T11:59:00Z", "updated_at": "2026-12-29T11:59:30Z", "items": []any{},
		},
	}}
	if _, err := h.im.DeliverMessage(im.DeliverMessageRequest{
		RoomID: room.ID, SenderID: "agent-dev", MessageID: "autonomous-progress-pause-failure",
		Content: "partial", Metadata: metadata,
	}); err != nil {
		t.Fatal(err)
	}
	control := &roomStopControl{requestStopped: true}
	h.participantWork = control

	sessionsDir := filepath.Join(filepath.Dir(path), "sessions")
	if err := os.RemoveAll(sessionsDir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sessionsDir, []byte("blocked"), 0o644); err != nil {
		t.Fatal(err)
	}
	stopBody := map[string]any{"room_id": room.ID, "request_id": source.ID}
	first := performParticipantWorkRequest(t, h, http.MethodPost, "/api/v1/channels/csgclaw/work:stop", stopBody)
	if first.Code != http.StatusAccepted {
		t.Fatalf("stop with failing room pause status = %d, body=%s; want 202", first.Code, first.Body.String())
	}
	h.autonomousStopsMu.Lock()
	guard := h.autonomousStops[room.ID]
	h.autonomousStopsMu.Unlock()
	if guard == nil || guard.count != 0 || !guard.pauseFailed {
		t.Fatalf("pending guard after failed room pause = %+v, want retained with count 0 and pauseFailed", guard)
	}
	select {
	case <-guard.done:
		t.Fatal("pending guard was released even though the room pause failed")
	default:
	}
	current, _ := h.im.Room(room.ID)
	if current.AutonomousState != nil && current.AutonomousState.Paused {
		t.Fatalf("room unexpectedly paused after save failure: %+v", current.AutonomousState)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	feedback, err := h.roomExecutionContext(roomtask.TurnContextRequest{
		RoomID: room.ID, ParticipantID: "pt-dev", SourceID: source.ID, VideoFeedback: true, Context: ctx,
	})
	if err != nil || !feedback.Skip || ctx.Err() == nil {
		t.Fatalf("feedback while pause guard retained: %+v, %v, ctx=%v", feedback, err, ctx.Err())
	}

	if err := os.Remove(sessionsDir); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(sessionsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	second := performParticipantWorkRequest(t, h, http.MethodPost, "/api/v1/channels/csgclaw/work:stop", stopBody)
	if second.Code != http.StatusAccepted {
		t.Fatalf("retry stop after restoring persistence status = %d, body=%s; want 202", second.Code, second.Body.String())
	}
	current, _ = h.im.Room(room.ID)
	if current.AutonomousState == nil || !current.AutonomousState.Paused {
		t.Fatalf("room not paused after retry: %+v", current.AutonomousState)
	}
	h.autonomousStopsMu.Lock()
	_, stillPending := h.autonomousStops[room.ID]
	h.autonomousStopsMu.Unlock()
	if stillPending {
		t.Fatal("pending guard was not cleared after successful room pause")
	}
	feedback, err = h.roomExecutionContext(roomtask.TurnContextRequest{
		RoomID: room.ID, ParticipantID: "pt-dev", SourceID: source.ID, VideoFeedback: true,
	})
	if err != nil || !feedback.Skip {
		t.Fatalf("feedback after persisted room pause: %+v, %v", feedback, err)
	}
}

func TestStickyAutonomousStopClearsWhenRoomResumes(t *testing.T) {
	h := newAppTaskTestHandler(t)
	h.serverNoAuth = true
	path := filepath.Join(t.TempDir(), "im", "state.json")
	if err := im.SaveBootstrap(path, h.im.Bootstrap()); err != nil {
		t.Fatal(err)
	}
	persisted, err := im.NewServiceFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	h.im = persisted
	room, source := createAutonomousTaskFixture(t, h)
	metadata := map[string]any{"csgclaw": map[string]any{
		"delivery_kind": "activity",
		"request_id":    source.ID,
		"turn_progress": map[string]any{
			"id": "turn", "revision": float64(1), "status": "running",
			"capabilities": []any{"turn_stop_v1"},
			"started_at":   "2026-12-29T11:59:00Z", "updated_at": "2026-12-29T11:59:30Z", "items": []any{},
		},
	}}
	if _, err := h.im.DeliverMessage(im.DeliverMessageRequest{
		RoomID: room.ID, SenderID: "agent-dev", MessageID: "autonomous-progress-resume",
		Content: "partial", Metadata: metadata,
	}); err != nil {
		t.Fatal(err)
	}
	h.participantWork = &roomStopControl{requestStopped: true}
	sessionsDir := filepath.Join(filepath.Dir(path), "sessions")
	if err := os.RemoveAll(sessionsDir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sessionsDir, []byte("blocked"), 0o644); err != nil {
		t.Fatal(err)
	}
	stopBody := map[string]any{"room_id": room.ID, "request_id": source.ID}
	first := performParticipantWorkRequest(t, h, http.MethodPost, "/api/v1/channels/csgclaw/work:stop", stopBody)
	if first.Code != http.StatusAccepted {
		t.Fatalf("stop with failing room pause status = %d, body=%s; want 202", first.Code, first.Body.String())
	}
	h.autonomousStopsMu.Lock()
	guard := h.autonomousStops[room.ID]
	h.autonomousStopsMu.Unlock()
	if guard == nil || !guard.pauseFailed || guard.count != 0 {
		t.Fatalf("pending guard after failed pause = %+v, want sticky guard", guard)
	}
	if err := os.Remove(sessionsDir); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(sessionsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	next, err := h.im.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: "admin", Content: "New human request resumes the room"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.im.AdmitAutonomousNotification(room.ID, next.ID, "pt-dev"); err != nil {
		t.Fatalf("admit new human request: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	feedback, err := h.roomExecutionContext(roomtask.TurnContextRequest{
		RoomID: room.ID, ParticipantID: "pt-dev", SourceID: next.ID, VideoFeedback: true, Context: ctx,
	})
	if err != nil || ctx.Err() != nil {
		t.Fatalf("feedback after room resumed was still blocked by stale guard: %+v, %v, ctx=%v", feedback, err, ctx.Err())
	}
	h.autonomousStopsMu.Lock()
	_, stillPending := h.autonomousStops[room.ID]
	h.autonomousStopsMu.Unlock()
	if stillPending {
		t.Fatal("stale pause guard survived room resume")
	}
	select {
	case <-guard.done:
	default:
		t.Fatal("stale pause guard done channel was not closed after room resume")
	}
}

func TestStickyAutonomousStopClearsWhenRoomMissing(t *testing.T) {
	h := newAppTaskTestHandler(t)
	room, _ := createAutonomousTaskFixture(t, h)
	release := h.beginAutonomousStop(room.ID)
	h.autonomousStopsMu.Lock()
	guard := h.autonomousStops[room.ID]
	h.autonomousStopsMu.Unlock()
	h.retainAutonomousStop(room.ID)
	release()
	if err := h.im.DeleteRoom(room.ID); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if _, ok := h.roomForExecution(roomtask.TurnContextRequest{RoomID: room.ID, VideoFeedback: true, Context: ctx}); ok || ctx.Err() != nil {
		t.Fatalf("roomForExecution on deleted room = ok:%v ctx:%v; want immediate false", ok, ctx.Err())
	}
	h.autonomousStopsMu.Lock()
	_, stillPending := h.autonomousStops[room.ID]
	h.autonomousStopsMu.Unlock()
	if stillPending {
		t.Fatal("sticky guard survived room deletion")
	}
	select {
	case <-guard.done:
	default:
		t.Fatal("sticky guard done channel was not closed after room deletion")
	}
}

func TestClearStickyAutonomousStopForRoomClosesDone(t *testing.T) {
	h := newAppTaskTestHandler(t)
	room, _ := createAutonomousTaskFixture(t, h)
	release := h.beginAutonomousStop(room.ID)
	h.autonomousStopsMu.Lock()
	guard := h.autonomousStops[room.ID]
	h.autonomousStopsMu.Unlock()
	h.retainAutonomousStop(room.ID)
	release()
	h.clearStickyAutonomousStopForRoom(room.ID)
	h.autonomousStopsMu.Lock()
	_, stillPending := h.autonomousStops[room.ID]
	h.autonomousStopsMu.Unlock()
	if stillPending {
		t.Fatal("sticky guard survived room deletion cleanup")
	}
	select {
	case <-guard.done:
	default:
		t.Fatal("sticky guard done channel was not closed by room deletion cleanup")
	}
}

func TestCommitAutonomousStopPauseClearsStickyGuardWhenRoomMissing(t *testing.T) {
	h := newAppTaskTestHandler(t)
	room, source := createAutonomousTaskFixture(t, h)
	release := h.beginAutonomousStop(room.ID)
	h.autonomousStopsMu.Lock()
	guard := h.autonomousStops[room.ID]
	h.autonomousStopsMu.Unlock()
	h.retainAutonomousStop(room.ID)
	if err := h.im.DeleteRoom(room.ID); err != nil {
		t.Fatal(err)
	}
	if err := h.commitAutonomousStopPause(room.ID, source.ID, release); err != nil {
		t.Fatalf("commit pause for missing room: %v", err)
	}
	h.autonomousStopsMu.Lock()
	_, stillPending := h.autonomousStops[room.ID]
	h.autonomousStopsMu.Unlock()
	if stillPending {
		t.Fatal("sticky guard survived after room disappeared")
	}
	select {
	case <-guard.done:
	default:
		t.Fatal("sticky guard done channel was not closed after room disappeared")
	}
}

func TestAutonomousConcurrentRequestStopIsIdempotent(t *testing.T) {
	h := newAppTaskTestHandler(t)
	h.serverNoAuth = true
	room, source := createAutonomousTaskFixture(t, h)
	metadata := map[string]any{"csgclaw": map[string]any{
		"delivery_kind": "activity",
		"request_id":    source.ID,
		"turn_progress": map[string]any{
			"id": "turn", "revision": float64(1), "status": "running",
			"capabilities": []any{"turn_stop_v1"},
			"started_at":   "2026-12-29T11:59:00Z", "updated_at": "2026-12-29T11:59:30Z", "items": []any{},
		},
	}}
	if _, err := h.im.DeliverMessage(im.DeliverMessageRequest{
		RoomID: room.ID, SenderID: "agent-dev", MessageID: "autonomous-progress-concurrent-stop",
		Content: "partial", Metadata: metadata,
	}); err != nil {
		t.Fatal(err)
	}
	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	control := &roomStopControl{requestStopped: true}
	control.requestStopHook = func() {
		entered <- struct{}{}
		<-release
	}
	h.participantWork = control
	router := h.Routes()
	body := `{"room_id":"` + room.ID + `","request_id":"` + source.ID + `"}`
	statuses := make(chan int, 2)
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/channels/csgclaw/work:stop", strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			statuses <- rec.Code
		}()
	}
	for range 2 {
		select {
		case <-entered:
		case <-time.After(time.Second):
			t.Fatal("concurrent stop did not reach runtime controller")
		}
	}
	close(release)
	wg.Wait()
	close(statuses)
	for code := range statuses {
		if code != http.StatusAccepted {
			t.Fatalf("concurrent stop status = %d, want 202", code)
		}
	}
	current, _ := h.im.Room(room.ID)
	if current.AutonomousState == nil || !current.AutonomousState.Paused {
		t.Fatalf("autonomous room not paused after concurrent stops: %+v", current.AutonomousState)
	}
	h.autonomousStopsMu.Lock()
	pending := len(h.autonomousStops)
	h.autonomousStopsMu.Unlock()
	if pending != 0 {
		t.Fatalf("pending autonomous stops after completion = %d, want 0", pending)
	}
}
