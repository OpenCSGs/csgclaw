package api

import (
	"bytes"
	"context"
	"csgclaw/internal/apitypes"
	"csgclaw/internal/im"
	"csgclaw/internal/roomtask"
	"csgclaw/internal/taskcore"
	"csgclaw/internal/worklease"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestRoomTaskQuestionKeepsAttemptActiveThroughManagerReply(t *testing.T) {
	messages := im.NewService()
	if _, _, err := messages.EnsureAgentUser(im.EnsureAgentUserRequest{ID: "agent-dev", Name: "dev", Role: "worker"}); err != nil {
		t.Fatal(err)
	}
	room, err := messages.CreateRoom(im.CreateRoomRequest{Title: "Room", CreatorID: "admin", MemberIDs: []string{"dev"}, Type: apitypes.RoomTypeOnDemand})
	if err != nil {
		t.Fatal(err)
	}
	h := &Handler{im: messages, participantBridge: im.NewParticipantBridge("")}
	h.SetRoomTaskCore(taskcore.NewService())
	source, err := messages.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: "admin", Content: "Build"})
	if err != nil {
		t.Fatal(err)
	}
	root, err := h.roomTaskSvc.Create(room.ID, source.ID, "admin", "Build", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := h.roomTaskSvc.Plan(room.ID, root.ID, "Build page", []roomtask.PlanItem{{IDRef: "dev", Title: "Build page", AssignedTo: "pt-dev"}}, true); err != nil {
		t.Fatal(err)
	}
	var child taskcore.Task
	for _, candidate := range h.roomTaskSvc.List(room.ID) {
		if candidate.ParentID == root.ID {
			child = candidate
		}
	}
	if child.ID == "" {
		t.Fatal("child task missing")
	}
	if err := h.roomTaskSvc.Dispatch(room.ID, child.ID, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := h.roomTaskSvc.UpdateExecution(room.ID, child.ID, "pt-dev", taskcore.StatusInProgress, "", "", 1); err != nil {
		t.Fatal(err)
	}

	routes := h.Routes()
	requestAs := func(payload any, caller string) *httptest.ResponseRecorder {
		data, _ := json.Marshal(payload)
		out := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/rooms/"+room.ID+"/tasks/"+child.ID+"/messages", bytes.NewReader(data))
		req.Header.Set("X-CSGClaw-Caller-Agent", caller)
		routes.ServeHTTP(out, req)
		return out
	}
	question := apitypes.RoomTaskMessageRequest{MessageID: "question-1", Content: "Which API key should I use?"}
	if got := requestAs(question, "agent-dev"); got.Code != http.StatusOK {
		t.Fatalf("worker question: %d %s", got.Code, got.Body.String())
	}
	waiting, _ := h.roomTaskSvc.Get(room.ID, child.ID)
	if !waiting.WaitingOnManager || waiting.Status != taskcore.StatusInProgress {
		t.Fatalf("question state = %+v, want an active waiting attempt", waiting)
	}
	if err := h.endRoomWorkerTurn(roomtask.WorkerTurnEnd{RoomID: room.ID, TaskID: child.ID, ParticipantID: "pt-dev", Attempt: 1, Succeeded: true, Result: "I asked the Manager"}); err != nil {
		t.Fatal(err)
	}
	if afterQuestion, _ := h.roomTaskSvc.Get(room.ID, child.ID); afterQuestion.Status != taskcore.StatusInProgress {
		t.Fatalf("question turn closed the task: %+v", afterQuestion)
	}

	answer := apitypes.RoomTaskMessageRequest{MessageID: "answer-1", Content: "Use the staging key."}
	if got := requestAs(answer, "agent-manager"); got.Code != http.StatusOK {
		t.Fatalf("manager answer: %d %s", got.Code, got.Body.String())
	}
	if resumed, _ := h.roomTaskSvc.Get(room.ID, child.ID); !resumed.WaitingOnManager {
		t.Fatalf("manager answer cleared the waiting state before the worker re-claimed: %+v", resumed)
	}
	// The previous turn may end after the answer is delivered. It must not be
	// reviewed as the result; the resumed claim is what closes the question.
	if err := h.endRoomWorkerTurn(roomtask.WorkerTurnEnd{RoomID: room.ID, TaskID: child.ID, ParticipantID: "pt-dev", Attempt: 1, Succeeded: true, Result: "I asked the Manager"}); err != nil {
		t.Fatal(err)
	}
	if late, _ := h.roomTaskSvc.Get(room.ID, child.ID); late.Status != taskcore.StatusInProgress {
		t.Fatalf("late turn end was reviewed as the answer: %+v", late)
	}
	if _, err := h.roomTaskSvc.UpdateExecution(room.ID, child.ID, "pt-dev", taskcore.StatusInProgress, "", "", 1); err != nil {
		t.Fatalf("resumed worker could not re-claim: %v", err)
	}
	if err := h.endRoomWorkerTurn(roomtask.WorkerTurnEnd{RoomID: room.ID, TaskID: child.ID, ParticipantID: "pt-dev", Attempt: 1, Succeeded: true, Result: "page.html"}); err != nil {
		t.Fatal(err)
	}
	done, _ := h.roomTaskSvc.Get(room.ID, child.ID)
	if done.Status != taskcore.StatusReview || done.Result != "page.html" || done.WaitingOnManager {
		t.Fatalf("resumed worker turn = %+v, want review with page.html", done)
	}
}

func TestRoomTaskAPIWithoutTeam(t *testing.T) {
	messages := im.NewService()
	for _, id := range []string{"agent-dev", "agent-qa"} {
		if _, _, err := messages.EnsureAgentUser(im.EnsureAgentUserRequest{ID: id, Name: id, Role: "worker"}); err != nil {
			t.Fatal(err)
		}
	}
	h := &Handler{im: messages}
	h.SetRoomTaskCore(taskcore.NewService())
	svc := h.roomTaskSvc
	room, err := messages.CreateRoom(im.CreateRoomRequest{Title: "Collaboration", CreatorID: "admin", MemberIDs: []string{"dev", "qa"}, Type: apitypes.RoomTypeOnDemand})
	if err != nil {
		t.Fatal(err)
	}
	meta, ok := h.roomSchedulingContext(room.ID)
	if !ok || meta.ManagerID == "" || len(meta.WorkerIDs) != 2 {
		t.Fatalf("context: %+v %v", meta, ok)
	}
	source, err := messages.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: "admin", Content: "Build and test"})
	if err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(apitypes.CreateRoomTaskRequest{Title: "Build", SourceMessageID: source.ID})
	routes := h.Routes()
	for range 2 {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/rooms/"+room.ID+"/tasks", bytes.NewReader(payload))
		out := httptest.NewRecorder()
		routes.ServeHTTP(out, req)
		if out.Code != http.StatusOK {
			t.Fatalf("create: %d %s", out.Code, out.Body.String())
		}
		var task apitypes.TeamTask
		if err := json.Unmarshal(out.Body.Bytes(), &task); err != nil {
			t.Fatal(err)
		}
		if task.TeamID != "" || task.AssignmentType != "room" || task.RoomID != room.ID || task.CreatedBy != "pt-admin" {
			t.Fatalf("wrong task ownership: %+v", task)
		}
	}
	if h.teamSvc != nil || len(svc.List("")) != 1 {
		t.Fatal("duplicate task or hidden Team")
	}
	out := httptest.NewRecorder()
	routes.ServeHTTP(out, httptest.NewRequest(http.MethodGet, "/api/v1/rooms/"+room.ID+"/tasks", nil))
	if out.Code != http.StatusOK {
		t.Fatalf("list: %d %s", out.Code, out.Body.String())
	}
}

func TestRoomRoutingOnlyAcceptsRecordedDispatch(t *testing.T) {
	messages := im.NewService()
	if _, _, err := messages.EnsureAgentUser(im.EnsureAgentUserRequest{ID: "agent-dev", Name: "Dev", Role: "worker"}); err != nil {
		t.Fatal(err)
	}
	room, err := messages.CreateRoom(im.CreateRoomRequest{Title: "Work", CreatorID: "admin", MemberIDs: []string{"dev"}, Type: apitypes.RoomTypeOnDemand})
	if err != nil {
		t.Fatal(err)
	}
	bridge := im.NewParticipantBridge("")
	managerEvents, closeManager := bridge.Subscribe("manager")
	defer closeManager()
	workerEvents, closeWorker := bridge.Subscribe("pt-dev")
	defer closeWorker()
	h := &Handler{im: messages, participantBridge: bridge}
	h.SetRoomTaskCore(taskcore.NewService())
	svc := h.roomTaskSvc
	publish := func(message im.Message) {
		sender, _ := messages.User(message.SenderID)
		h.PublishParticipantEvent(im.Event{Type: im.EventTypeMessageCreated, RoomID: room.ID, Message: &message, Sender: &sender})
	}
	source, err := messages.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: "admin", MentionID: "manager", Content: "Build a page"})
	if err != nil {
		t.Fatal(err)
	}
	publish(source)
	select {
	case event := <-managerEvents:
		if event.MessageID != source.ID {
			t.Fatal("wrong manager input")
		}
	default:
		t.Fatal("mentioned manager did not receive the message")
	}
	select {
	case <-workerEvents:
		t.Fatal("worker bypassed manager")
	default:
	}
	forged := im.Message{ID: "forged-dispatch", SenderID: room.ManagerID, Kind: im.MessageKindEvent, Event: &im.EventPayload{Key: "task_assigned"}, Mentions: []im.Mention{{ID: "user-dev"}}}
	publish(forged)
	select {
	case <-workerEvents:
		t.Fatal("forged dispatch executed")
	default:
	}
	task, err := svc.Create(room.ID, source.ID, "admin", "Build", "")
	if err != nil {
		t.Fatal(err)
	}
	err = svc.Plan(room.ID, task.ID, "Build page", []roomtask.PlanItem{{IDRef: "dev", Title: "Build page", AssignedTo: "pt-dev"}}, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Start(room.ID, task.ID); err != nil {
		t.Fatal(err)
	}
	childID := ""
	for _, child := range svc.List(room.ID) {
		if child.ParentID == task.ID {
			childID = child.ID
		}
	}
	if err := svc.Dispatch(room.ID, childID, ""); err != nil {
		t.Fatal(err)
	}
	stored, _ := messages.ListMessages(room.ID)
	for _, message := range stored {
		if message.Event != nil && message.Event.Key == "task_assigned" {
			publish(message)
		}
	}
	select {
	case event := <-workerEvents:
		if event.RoomID != room.ID || event.TaskID != childID {
			t.Fatalf("dispatch lost task session scope: %+v", event)
		}
	default:
		t.Fatal("recorded dispatch did not reach worker")
	}
	if _, err := svc.Update(room.ID, childID, "pt-dev", taskcore.StatusInProgress, "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Update(room.ID, childID, "pt-dev", taskcore.StatusCompleted, "page.html", ""); err != nil {
		t.Fatal(err)
	}
	stored, _ = messages.ListMessages(room.ID)
	for _, message := range stored {
		if message.Event != nil && message.Event.Key == "task_feedback" {
			publish(message)
		}
	}
	select {
	case event := <-managerEvents:
		if event.TaskID != childID || !event.RoomManager {
			t.Fatalf("manager feedback lost root session: %+v", event)
		}
	default:
		t.Fatal("manager did not receive completion feedback")
	}
}

func TestRoomTaskStructuredPlanAndScopedMessages(t *testing.T) {
	messages := im.NewService()
	for _, id := range []string{"dev", "qa"} {
		if _, _, err := messages.EnsureAgentUser(im.EnsureAgentUserRequest{ID: id, Name: id, Role: "worker"}); err != nil {
			t.Fatal(err)
		}
	}
	room, err := messages.CreateRoom(im.CreateRoomRequest{Title: "Room", CreatorID: "admin", MemberIDs: []string{"dev", "qa"}, Type: apitypes.RoomTypeOnDemand})
	if err != nil {
		t.Fatal(err)
	}
	h := &Handler{im: messages, participantBridge: im.NewParticipantBridge("")}
	h.SetRoomTaskCore(taskcore.NewService())
	source, err := messages.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: "admin", Content: "Build", MentionID: "manager"})
	if err != nil {
		t.Fatal(err)
	}
	root, err := h.roomTaskSvc.Create(room.ID, source.ID, "admin", "Build", "")
	if err != nil {
		t.Fatal(err)
	}
	routes := h.Routes()
	requestAs := func(method, path string, payload any, caller string) *httptest.ResponseRecorder {
		data, _ := json.Marshal(payload)
		out := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, bytes.NewReader(data))
		req.Header.Set("X-CSGClaw-Caller-Agent", caller)
		routes.ServeHTTP(out, req)
		return out
	}
	request := func(method, path string, payload any) *httptest.ResponseRecorder {
		return requestAs(method, path, payload, "")
	}
	base := "/api/v1/rooms/" + room.ID + "/tasks/"
	plan := apitypes.PlanRoomTaskRequest{AutoStart: true, Summary: "Concrete work", Tasks: []apitypes.RoomTaskPlanItem{{IDRef: "dev", Title: "Build page", AssignedTo: "pt-dev"}, {IDRef: "qa", Title: "Test page", AssignedTo: "pt-qa", DependsOnRefs: []string{"dev"}}}}
	got := request(http.MethodPost, base+root.ID+"/plan", plan)
	if got.Code != http.StatusOK {
		t.Fatalf("plan: %d %s", got.Code, got.Body.String())
	}
	var result apitypes.PlanTeamTaskResponse
	if err := json.Unmarshal(got.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.CreatedTasks) != 2 || result.Task.TeamID != "" || !h.participantBridgeTargetForRoomMember(result.Task.AssignedTo).matches(room.ManagerID) {
		t.Fatalf("plan response: %+v", result)
	}
	childID := result.CreatedTasks[0].ID
	for _, c := range result.CreatedTasks {
		if c.AssignedTo == "pt-dev" {
			childID = c.ID
		}
	}
	msgReq := apitypes.RoomTaskMessageRequest{MessageID: "task-question-1", Content: "Need clarification"}
	if got = request(http.MethodPost, base+childID+"/messages", msgReq); got.Code != http.StatusForbidden {
		t.Fatalf("message without runtime caller = %d, want forbidden", got.Code)
	}
	got = requestAs(http.MethodPost, base+childID+"/messages", msgReq, "agent-dev")
	if got.Code != http.StatusOK {
		t.Fatalf("message: %d %s", got.Code, got.Body.String())
	}
	var msg im.Message
	if err := json.Unmarshal(got.Body.Bytes(), &msg); err != nil {
		t.Fatal(err)
	}
	if msg.Metadata["task_id"] != childID {
		t.Fatal("message lost task association")
	}
	events, closeEvents := h.participantBridge.Subscribe("manager")
	defer closeEvents()
	sender, _ := messages.User(msg.SenderID)
	h.PublishParticipantEvent(im.Event{Type: im.EventTypeMessageCreated, RoomID: room.ID, Message: &msg, Sender: &sender})
	select {
	case event := <-events:
		if event.TaskID != childID || !event.RoomManager {
			t.Fatal("manager task session lost")
		}
	default:
		t.Fatal("explicit task mention did not wake manager")
	}
	activity := msg
	activity.ID = "tool-record"
	activity.Content = `{"type":"com.opencsg.csgclaw.agent.activity","content":{"msgtype":"com.opencsg.csgclaw.agent.tool"}}`
	h.PublishParticipantEvent(im.Event{Type: im.EventTypeMessageCreated, RoomID: room.ID, Message: &activity, Sender: &sender})
	select {
	case <-events:
		t.Fatal("tool activity woke manager")
	default:
	}
	msgReq.MessageID = "worker-to-worker"
	if got := requestAs(http.MethodPost, base+childID+"/messages", msgReq, "agent-dev"); got.Code != http.StatusOK {
		t.Fatalf("worker message should be routed to manager: %d", got.Code)
	}

	forwarded := requestAs(http.MethodPost, base+childID+"/messages", msgReq, "agent-dev")
	if err := json.Unmarshal(forwarded.Body.Bytes(), &msg); err != nil {
		t.Fatal(err)
	}
	qaEvents, closeQA := h.participantBridge.Subscribe("pt-qa")
	defer closeQA()
	sender, _ = messages.User(msg.SenderID)
	h.PublishParticipantEvent(im.Event{Type: im.EventTypeMessageCreated, RoomID: room.ID, Message: &msg, Sender: &sender})
	select {
	case event := <-events:
		if event.SenderID != msg.SenderID || event.TaskID != childID || !event.RoomManager || len(event.Mentions) != 1 {
			t.Fatalf("lost original Worker intent: %+v", event)
		}
	default:
		t.Fatal("Worker @Worker did not reach Manager")
	}
	select {
	case <-qaEvents:
		t.Fatal("Worker mention bypassed Manager")
	default:
	}
	if h.teamSvc != nil {
		t.Fatal("Room task API required a Team service")
	}
	got = request(http.MethodGet, "/api/v1/tasks", nil)
	if got.Code != http.StatusOK {
		t.Fatal(got.Body.String())
	}
	var global []apitypes.GlobalTask
	if err := json.Unmarshal(got.Body.Bytes(), &global); err != nil || len(global) != 3 {
		t.Fatal("room plan missing from global task list", err, len(global))
	}
}

func TestRoomManagerActionsRejectWorkerAndCreateOwnParent(t *testing.T) {
	messages := im.NewService()
	_, _, err := messages.EnsureAgentUser(im.EnsureAgentUserRequest{ID: "dev", Name: "Dev", Role: "worker"})
	if err != nil {
		t.Fatal(err)
	}
	room, err := messages.CreateRoom(im.CreateRoomRequest{Title: "Work", CreatorID: "admin", MemberIDs: []string{"dev"}, Type: apitypes.RoomTypeOnDemand})
	if err != nil {
		t.Fatal(err)
	}
	h := &Handler{im: messages}
	h.SetRoomTaskCore(taskcore.NewService())
	routes := h.Routes()
	call := func(path, caller string, payload any) *httptest.ResponseRecorder {
		data, _ := json.Marshal(payload)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/rooms/"+room.ID+"/tasks"+path, bytes.NewReader(data))
		req.Header.Set("X-CSGClaw-Caller-Agent", caller)
		out := httptest.NewRecorder()
		routes.ServeHTTP(out, req)
		return out
	}
	request := apitypes.CreateRoomTaskRequest{SourceMessageID: "manager-coordination-1", Title: "Coordinate follow-up"}
	if got := call("", "pt-dev", request); got.Code != http.StatusForbidden {
		t.Fatal("worker created parent", got.Code)
	}
	created := call("", "manager", request)
	if created.Code != http.StatusOK {
		t.Fatal(created.Body.String())
	}
	var parent apitypes.RoomTask
	if err := json.Unmarshal(created.Body.Bytes(), &parent); err != nil {
		t.Fatal(err)
	}
	if parent.CreatedBy != "pt-manager" {
		t.Fatalf("synthetic Manager task creator = %q, want pt-manager", parent.CreatedBy)
	}
	for _, action := range []string{"plan", "start", "dispatch", "review", "report", "stop", "recover"} {
		if got := call("/"+parent.ID+"/"+action, "pt-dev", map[string]any{}); got.Code != http.StatusForbidden {
			t.Fatalf("worker allowed %s: %d", action, got.Code)
		}
	}
	plan := apitypes.PlanRoomTaskRequest{AutoStart: true, Tasks: []apitypes.RoomTaskPlanItem{{IDRef: "dev", Title: "Deliver", AssignedTo: "pt-dev"}}}
	planned := call("/"+parent.ID+"/plan", "manager", plan)
	if planned.Code != http.StatusOK {
		t.Fatal(planned.Body.String())
	}
	var children apitypes.PlanRoomTaskResponse
	if err := json.Unmarshal(planned.Body.Bytes(), &children); err != nil {
		t.Fatal(err)
	}
	id := children.CreatedTasks[0].ID
	extension := apitypes.PlanRoomTaskRequest{Append: true, RequestID: "follow-up-1", Tasks: []apitypes.RoomTaskPlanItem{{IDRef: "regression", Title: "Retest", AssignedTo: "pt-dev", DependsOnRefs: []string{id}}}}
	if got := call("/"+parent.ID+"/plan", "pt-dev", extension); got.Code != http.StatusForbidden {
		t.Fatal("worker extended plan", got.Code)
	}
	for i := 0; i < 2; i++ {
		got := call("/"+parent.ID+"/plan", "manager", extension)
		var result apitypes.PlanRoomTaskResponse
		if got.Code != http.StatusOK || json.Unmarshal(got.Body.Bytes(), &result) != nil || len(result.CreatedTasks) != 2 {
			t.Fatal("extension or retry", got.Code, got.Body.String())
		}
	}
	if got := call("/"+id+"/plan", "manager", plan); got.Code != http.StatusConflict {
		t.Fatal("room API exposed nested planning", got.Code)
	}
	if got := call("/"+id+"/dispatch", "manager", map[string]any{}); got.Code != http.StatusOK {
		t.Fatal(got.Body.String())
	}
	if got := call("/"+id+"/claim", "pt-dev", apitypes.ClaimRoomTaskRequest{}); got.Code != http.StatusConflict {
		t.Fatal("claim accepted missing attempt", got.Code)
	}
	if got := call("/"+id+"/claim", "", apitypes.ClaimRoomTaskRequest{Attempt: 1}); got.Code != http.StatusForbidden {
		t.Fatal("claim accepted missing runtime caller", got.Code)
	}
	if got := call("/"+id+"/claim", "pt-dev", apitypes.ClaimRoomTaskRequest{Attempt: 1}); got.Code != http.StatusOK {
		t.Fatal(got.Body.String())
	}
}

func TestModeratedManualPauseAndResume(t *testing.T) {
	for _, action := range []string{"all", "manager"} {
		t.Run(action, func(t *testing.T) {
			messages := im.NewService()
			for _, id := range []string{"dev", "qa"} {
				if _, _, err := messages.EnsureAgentUser(im.EnsureAgentUserRequest{ID: id, Name: id, Role: "worker"}); err != nil {
					t.Fatal(err)
				}
			}
			room, err := messages.CreateRoom(im.CreateRoomRequest{Title: "Room", CreatorID: "admin", MemberIDs: []string{"dev", "qa"}, Type: apitypes.RoomTypeOnDemand, Locale: "zh"})
			if err != nil {
				t.Fatal(err)
			}
			control := &roomStopControl{}
			h := &Handler{im: messages, participantBridge: im.NewParticipantBridge(""), participantWork: control}
			h.SetRoomTaskCore(taskcore.NewService())
			manager, closeManager := h.participantBridge.Subscribe("manager")
			defer closeManager()
			s := h.roomTaskSvc
			original, err := messages.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: "admin", Content: "Build and test"})
			if err != nil {
				t.Fatal(err)
			}
			parent, err := s.Create(room.ID, original.ID, "admin", "Build and test", "")
			if err != nil {
				t.Fatal(err)
			}
			plan := []roomtask.PlanItem{{IDRef: "dev", Title: "Build", AssignedTo: "pt-dev"}, {IDRef: "qa", Title: "Test", AssignedTo: "pt-qa"}}
			if err := s.Plan(room.ID, parent.ID, "", plan, true); err != nil {
				t.Fatal(err)
			}
			for _, c := range s.List(room.ID) {
				if c.ParentID != parent.ID {
					continue
				}
				if err := s.Dispatch(room.ID, c.ID, ""); err != nil {
					t.Fatal(err)
				}
				if _, err := s.UpdateExecution(room.ID, c.ID, c.AssignedTo, taskcore.StatusInProgress, "", "", 1); err != nil {
					t.Fatal(err)
				}
				control.leases = append(control.leases, apitypes.ParticipantWorkUpdate{
					ParticipantID: c.AssignedTo, RoomID: room.ID, TaskID: c.ID, TaskAttempt: 1, LeaseID: worklease.NewID(),
					RequestID: "turn-" + c.ID, Capabilities: []string{apitypes.ParticipantWorkCapabilityTurnStopV1},
				})
			}

			stop := func(l apitypes.ParticipantWorkUpdate, query string) {
				t.Helper()
				path := "/api/v1/channels/csgclaw/participants/" + l.ParticipantID + "/work:stop" + query
				out := performParticipantWorkRequest(t, h, http.MethodPost, path, apitypes.ParticipantWorkStopRequest{RoomID: room.ID, LeaseID: l.LeaseID, RequestID: l.RequestID})
				if out.Code != http.StatusAccepted {
					t.Fatal(out.Code, out.Body.String())
				}
			}
			worker := control.leases[0]
			if action == "all" {
				for _, l := range control.leases {
					control.confirm = func() {
						if err := h.endRoomWorkerTurn(roomtask.WorkerTurnEnd{RoomID: room.ID, TaskID: l.TaskID, ParticipantID: l.ParticipantID, Attempt: 1, Stopped: true}); err != nil {
							t.Fatal(err)
						}
					}
					stop(l, "?stop_all=true")
				}
			} else {
				managerTurn := apitypes.ParticipantWorkUpdate{ParticipantID: "pt-manager", RoomID: room.ID, LeaseID: worklease.NewID(), RequestID: original.ID, Capabilities: worker.Capabilities}
				control.leases = append(control.leases, managerTurn)
				control.confirm = func() {}
				stop(managerTurn, "")
				if err := s.WorkerSucceeded(room.ID, worker.TaskID, worker.ParticipantID, 1, "saved work"); err != nil {
					t.Fatal(err)
				}
				if len(control.stops) != 1 {
					t.Fatal("manager stop interrupted workers")
				}
			}
			if len(manager) != 0 {
				t.Fatal("worker feedback woke paused Manager")
			}
			if got, _ := s.Get(room.ID, parent.ID); !got.UserPaused || got.Report != "" || roomtask.Terminal(got.Status) {
				t.Fatalf("goal not paused: %+v", got)
			}
			queued, err := h.roomExecutionContext(roomtask.TurnContextRequest{RoomID: room.ID, ParticipantID: "pt-manager", TaskID: worker.TaskID, SourceID: "old-event"})
			if err != nil || !queued.Skip {
				t.Fatal("queued feedback admitted", err)
			}
			start := func(source string) int {
				return performParticipantWorkRequest(t, h, http.MethodPost, "/api/v1/rooms/"+room.ID+"/tasks/"+parent.ID+"/start", map[string]string{"source_message_id": source}).Code
			}
			if start(original.ID) != 409 || start("") != 409 {
				t.Fatal("stale or missing source resumed work")
			}
			send := func(content string) string {
				t.Helper()
				msg, err := messages.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: "admin", Content: content})
				if err != nil {
					t.Fatal(err)
				}
				sender, _ := messages.User(msg.SenderID)
				h.PublishParticipantEvent(im.Event{Type: im.EventTypeMessageCreated, RoomID: room.ID, Message: &msg, Sender: &sender})
				select {
				case event := <-manager:
					ctx, err := h.roomExecutionContext(roomtask.TurnContextRequest{RoomID: room.ID, ParticipantID: "pt-manager", SourceID: event.MessageID})
					if event.MessageID != msg.ID || err != nil || ctx.Skip || !strings.Contains(ctx.SnapshotJSON, `"user_paused":true`) {
						t.Fatalf("missing paused goal: %+v %v", ctx, err)
					}
				default:
					t.Fatal("user did not wake Manager")
				}
				return msg.ID
			}
			status := send("进度怎么样？")
			if s.Dispatch(room.ID, worker.TaskID, "") == nil || start("") != 409 {
				t.Fatal("progress query resumed work")
			}
			resume := send("继续")
			if start(status) != 409 || start(resume) != 200 {
				t.Fatal("only the latest user instruction can resume")
			}
			if got, _ := s.Get(room.ID, parent.ID); got.UserPaused {
				t.Fatal("goal stayed paused")
			}
			if action == "manager" {
				if result, _ := s.Get(room.ID, worker.TaskID); result.Status != taskcore.StatusReview || result.Result != "saved work" {
					t.Fatal("lost the worker result")
				}
				return
			}
			if err := s.Dispatch(room.ID, worker.TaskID, ""); err != nil {
				t.Fatal(err)
			}
			if task, _ := s.Get(room.ID, worker.TaskID); task.Attempt != 2 || task.ParentID != parent.ID {
				t.Fatal("original plan was not reused")
			}
			if len(manager) != 0 {
				t.Fatal("replayed old feedback")
			}
		})
	}
}

func TestRoomParentStopTargetsOnlyItsCurrentExecution(t *testing.T) {
	messages := im.NewService()
	if _, _, err := messages.EnsureAgentUser(im.EnsureAgentUserRequest{ID: "dev", Name: "Dev", Role: "worker"}); err != nil {
		t.Fatal(err)
	}
	room, err := messages.CreateRoom(im.CreateRoomRequest{Title: "Work", CreatorID: "admin", MemberIDs: []string{"dev"}, Type: apitypes.RoomTypeOnDemand})
	if err != nil {
		t.Fatal(err)
	}
	h := &Handler{im: messages}
	h.SetRoomTaskCore(taskcore.NewService())
	root, err := h.roomTaskSvc.Create(room.ID, "goal", "manager", "Build", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := h.roomTaskSvc.Plan(room.ID, root.ID, "", []roomtask.PlanItem{{IDRef: "dev", Title: "Build", AssignedTo: "pt-dev"}}, true); err != nil {
		t.Fatal(err)
	}
	var child taskcore.Task
	for _, c := range h.roomTaskSvc.List(room.ID) {
		if c.ParentID != "" {
			child = c
		}
	}
	if err := h.roomTaskSvc.Dispatch(room.ID, child.ID, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := h.roomTaskSvc.UpdateExecution(room.ID, child.ID, "pt-dev", taskcore.StatusInProgress, "", "", 1); err != nil {
		t.Fatal(err)
	}
	var source string
	stored, _ := messages.ListMessages(room.ID)
	for _, m := range stored {
		if m.Event != nil && m.Event.Key == "task_assigned" {
			source = m.ID
		}
	}
	if source == "" {
		t.Fatal("dispatch source missing")
	}
	control := &roomStopControl{leases: []apitypes.ParticipantWorkUpdate{
		{ParticipantID: "pt-manager", RoomID: room.ID, RequestID: "manager-feedback-turn", TaskID: child.ID, TaskAttempt: 1, LeaseID: "manager"},
		{ParticipantID: "pt-dev", RoomID: "other", RequestID: "other-task", LeaseID: "other"},
	}}
	h.participantWork = control
	stop := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/rooms/"+room.ID+"/tasks/"+root.ID+"/stop", strings.NewReader(`{}`))
		out := httptest.NewRecorder()
		h.Routes().ServeHTTP(out, req)
		return out
	}
	if out := stop(); out.Code != http.StatusConflict {
		t.Fatalf("stop with Manager coordination only = %d %s", out.Code, out.Body.String())
	}
	if len(control.stops) != 0 {
		t.Fatalf("Manager coordination was stopped: %+v", control.stops)
	}

	control.leases = append(control.leases,
		apitypes.ParticipantWorkUpdate{ParticipantID: "pt-dev", RoomID: room.ID, RequestID: "structured-user-input-answer", TaskID: child.ID, TaskAttempt: 1, LeaseID: "current"},
	)
	control.confirm = func() {
		if err := h.roomTaskSvc.WorkerStopped(room.ID, child.ID, "pt-dev", 1); err != nil {
			t.Error(err)
		}
	}
	out := stop()
	if out.Code != http.StatusOK {
		t.Fatal(out.Code, out.Body.String())
	}
	if len(control.stops) != 1 || control.stops[0].LeaseID != "current" {
		t.Fatal(control.stops)
	}
	stopped, _ := h.roomTaskSvc.Get(room.ID, child.ID)
	if stopped.Status != taskcore.StatusCancelled {
		t.Fatal(stopped)
	}
	parent, _ := h.roomTaskSvc.Get(room.ID, root.ID)
	if parent.Status != taskcore.StatusStopping || parent.Report != "" {
		t.Fatal("Manager must summarize stopped work", parent)
	}
}

func TestParticipantWorkLeaseStopPausesManagerGoalWithLiveControllerWithoutCapability(t *testing.T) {
	messages := im.NewService()
	if _, _, err := messages.EnsureAgentUser(im.EnsureAgentUserRequest{ID: "dev", Name: "dev", Role: "worker"}); err != nil {
		t.Fatal(err)
	}
	room, err := messages.CreateRoom(im.CreateRoomRequest{
		Title: "Room", CreatorID: "admin", MemberIDs: []string{"dev"},
		Type: apitypes.RoomTypeOnDemand, Locale: "zh",
	})
	if err != nil {
		t.Fatal(err)
	}
	control := &roomStopControl{requestStopped: true}
	control.confirm = func() {}
	h := &Handler{im: messages, participantBridge: im.NewParticipantBridge(""), participantWork: control}
	h.SetRoomTaskCore(taskcore.NewService())
	s := h.roomTaskSvc
	original, err := messages.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: "admin", Content: "Build"})
	if err != nil {
		t.Fatal(err)
	}
	parent, err := s.Create(room.ID, original.ID, "admin", "Build", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Plan(room.ID, parent.ID, "", []roomtask.PlanItem{{IDRef: "dev", Title: "Build", AssignedTo: "pt-dev"}}, true); err != nil {
		t.Fatal(err)
	}
	leaseID := worklease.NewID()
	control.leases = []apitypes.ParticipantWorkUpdate{{
		ParticipantID: "pt-manager", RoomID: room.ID, LeaseID: leaseID, RequestID: original.ID,
	}}
	rec := performParticipantWorkRequest(t, h, http.MethodPost,
		"/api/v1/channels/csgclaw/participants/pt-manager/work:stop",
		map[string]any{"room_id": room.ID, "lease_id": leaseID, "request_id": original.ID})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("manager stop without capability but live controller status = %d, body=%s", rec.Code, rec.Body.String())
	}
	parent, _ = s.Get(room.ID, parent.ID)
	if !parent.UserPaused {
		t.Fatalf("manager goal not paused with live controller: %+v", parent)
	}
}

func TestParticipantWorkStopByRequestPausesRoomTaskGoalWithoutLease(t *testing.T) {
	for _, tc := range []struct {
		name             string
		matchedLeaseRace bool
	}{
		{name: "no_lease"},
		{name: "matched_lease_disappears", matchedLeaseRace: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			messages := im.NewService()
			for _, id := range []string{"dev", "qa"} {
				if _, _, err := messages.EnsureAgentUser(im.EnsureAgentUserRequest{ID: id, Name: id, Role: "worker"}); err != nil {
					t.Fatal(err)
				}
			}
			room, err := messages.CreateRoom(im.CreateRoomRequest{
				Title: "Room", CreatorID: "admin", MemberIDs: []string{"dev", "qa"},
				Type: apitypes.RoomTypeOnDemand, Locale: "zh",
			})
			if err != nil {
				t.Fatal(err)
			}
			control := &roomStopControl{
				requestStopped:      true,
				requestParticipants: []string{"pt-dev"},
			}
			h := &Handler{im: messages, participantBridge: im.NewParticipantBridge(""), participantWork: control}
			h.SetRoomTaskCore(taskcore.NewService())
			s := h.roomTaskSvc
			original, err := messages.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: "admin", Content: "Build and test"})
			if err != nil {
				t.Fatal(err)
			}
			parent, err := s.Create(room.ID, original.ID, "admin", "Build and test", "")
			if err != nil {
				t.Fatal(err)
			}
			if err := s.Plan(room.ID, parent.ID, "", []roomtask.PlanItem{{IDRef: "dev", Title: "Build", AssignedTo: "pt-dev"}}, true); err != nil {
				t.Fatal(err)
			}
			var child taskcore.Task
			for _, c := range s.List(room.ID) {
				if c.ParentID == parent.ID {
					child = c
				}
			}
			if child.ID == "" {
				t.Fatal("room task child missing")
			}
			if err := s.Dispatch(room.ID, child.ID, ""); err != nil {
				t.Fatal(err)
			}
			if _, err := s.UpdateExecution(room.ID, child.ID, child.AssignedTo, taskcore.StatusInProgress, "", "", 1); err != nil {
				t.Fatal(err)
			}
			stored, _ := messages.ListMessages(room.ID)
			dispatchID := ""
			for _, m := range stored {
				if m.Event != nil && m.Event.Key == "task_assigned" {
					dispatchID = m.ID
				}
			}
			if dispatchID == "" {
				t.Fatal("dispatch source message missing")
			}
			metadata := map[string]any{"csgclaw": map[string]any{
				"delivery_kind": "activity",
				"request_id":    dispatchID,
				"turn_progress": map[string]any{
					"id": "turn", "revision": float64(1), "status": "running",
					"capabilities": []any{"turn_stop_v1"},
					"started_at":   "2026-12-29T11:59:00Z", "updated_at": "2026-12-29T11:59:30Z", "items": []any{},
				},
			}}
			if _, err := messages.DeliverMessage(im.DeliverMessageRequest{
				RoomID: room.ID, SenderID: "agent-dev", MessageID: "progress-without-lease",
				Content: "partial", Metadata: metadata,
			}); err != nil {
				t.Fatal(err)
			}
			if tc.matchedLeaseRace {
				control.leases = []apitypes.ParticipantWorkUpdate{{
					ParticipantID: "pt-dev", RoomID: room.ID, TaskID: child.ID, TaskAttempt: 1,
					LeaseID: worklease.NewID(), RequestID: dispatchID,
					Capabilities: []string{apitypes.ParticipantWorkCapabilityTurnStopV1},
				}}
				control.requestStopErr = worklease.ErrLeaseNotFound
			}
			control.requestStopHook = func() {
				parent, ok := s.Get(room.ID, parent.ID)
				if !ok || !parent.UserPaused {
					t.Errorf("room task goal not paused before runtime stop: %+v ok=%v", parent, ok)
				}
			}
			rec := performParticipantWorkRequest(t, h, http.MethodPost, "/api/v1/channels/csgclaw/work:stop", map[string]any{
				"room_id": room.ID, "request_id": dispatchID,
			})
			if rec.Code != http.StatusAccepted {
				t.Fatalf("stop without lease status = %d, body=%s", rec.Code, rec.Body.String())
			}
			if !control.requestStopCalled {
				t.Fatal("runtime controller did not receive request-scoped stop")
			}
			parent, _ = s.Get(room.ID, parent.ID)
			if !parent.UserPaused {
				t.Fatalf("goal was not paused after stop: %+v", parent)
			}
		})
	}
}

func TestRoomTaskRecoveryIgnoresManagerCoordinationLease(t *testing.T) {
	messages := im.NewService()
	if _, _, err := messages.EnsureAgentUser(im.EnsureAgentUserRequest{ID: "dev", Name: "Dev", Role: "worker"}); err != nil {
		t.Fatal(err)
	}
	room, err := messages.CreateRoom(im.CreateRoomRequest{Title: "Work", CreatorID: "admin", MemberIDs: []string{"dev"}, Type: apitypes.RoomTypeOnDemand})
	if err != nil {
		t.Fatal(err)
	}
	h := &Handler{im: messages}
	h.SetRoomTaskCore(taskcore.NewService())
	root, err := h.roomTaskSvc.Create(room.ID, "goal", "manager", "Build", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := h.roomTaskSvc.Plan(room.ID, root.ID, "", []roomtask.PlanItem{{IDRef: "dev", Title: "Build", AssignedTo: "pt-dev"}}, true); err != nil {
		t.Fatal(err)
	}
	var child taskcore.Task
	for _, task := range h.roomTaskSvc.List(room.ID) {
		if task.ParentID == root.ID {
			child = task
		}
	}
	if err := h.roomTaskSvc.Dispatch(room.ID, child.ID, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := h.roomTaskSvc.UpdateExecution(room.ID, child.ID, "pt-dev", taskcore.StatusInProgress, "", "", 1); err != nil {
		t.Fatal(err)
	}
	if err := h.roomTaskSvc.Recover(); err != nil {
		t.Fatal(err)
	}

	control := &roomStopControl{leases: []apitypes.ParticipantWorkUpdate{
		{ParticipantID: "pt-manager", RoomID: room.ID, RequestID: "manager-feedback-turn", TaskID: child.ID, TaskAttempt: 1, LeaseID: "manager"},
		{ParticipantID: "pt-dev", RoomID: room.ID, RequestID: "worker-turn", TaskID: child.ID, TaskAttempt: 1, LeaseID: "worker"},
	}}
	h.participantWork = control
	recoverTask := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/rooms/"+room.ID+"/tasks/"+child.ID+"/recover", strings.NewReader(`{"attempt":1,"assessment":"verified previous execution stopped"}`))
		out := httptest.NewRecorder()
		h.Routes().ServeHTTP(out, req)
		return out
	}
	if out := recoverTask(); out.Code != http.StatusConflict {
		t.Fatalf("recover with active Worker = %d %s", out.Code, out.Body.String())
	}

	control.leases = control.leases[:1]
	if out := recoverTask(); out.Code != http.StatusOK {
		t.Fatalf("recover with Manager coordination only = %d %s", out.Code, out.Body.String())
	}
	recovered, _ := h.roomTaskSvc.Get(room.ID, child.ID)
	if recovered.RecoveryRequired {
		t.Fatalf("recovery was not resolved: %+v", recovered)
	}
}

func TestDeleteRoomRejectsUnfinishedRoomTasks(t *testing.T) {
	messages := im.NewService()
	if _, _, err := messages.EnsureAgentUser(im.EnsureAgentUserRequest{ID: "dev", Name: "Dev", Role: "worker"}); err != nil {
		t.Fatal(err)
	}
	room, err := messages.CreateRoom(im.CreateRoomRequest{Title: "Work", CreatorID: "admin", MemberIDs: []string{"dev"}, Type: apitypes.RoomTypeOnDemand})
	if err != nil {
		t.Fatal(err)
	}
	h := &Handler{im: messages}
	h.SetRoomTaskCore(taskcore.NewService())
	root, err := h.roomTaskSvc.Create(room.ID, "goal", "manager", "Build", "")
	if err != nil {
		t.Fatal(err)
	}
	remove := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodDelete, "/api/v1/rooms/"+room.ID, nil)
		out := httptest.NewRecorder()
		h.Routes().ServeHTTP(out, req)
		return out
	}
	assertAPIErrorCode(t, remove(), http.StatusConflict, "room_has_active_tasks")
	if _, found := messages.Room(room.ID); !found {
		t.Fatal("room was deleted despite unfinished work")
	}
	if _, err := h.roomTaskSvc.Report(room.ID, root.ID, "stopped", "No work was started"); err != nil {
		t.Fatal(err)
	}
	if got := remove(); got.Code != http.StatusNoContent {
		t.Fatalf("delete terminal room = %d %s", got.Code, got.Body.String())
	}
}

type roomStopControl struct {
	leases  []apitypes.ParticipantWorkUpdate
	stops   []apitypes.ParticipantWorkStopRequest
	confirm func()
	pending bool

	requestStopped      bool
	requestStopErr      error
	requestStopCalled   bool
	requestStopHook     func()
	requestParticipants []string
	mu                  sync.Mutex
}

func (c *roomStopControl) ActiveWork(string) []apitypes.ParticipantWorkUpdate { return c.leases }
func (*roomStopControl) StartOrRenew(context.Context, worklease.ParticipantWorkLease) (apitypes.ParticipantWorkUpdate, error) {
	return apitypes.ParticipantWorkUpdate{}, nil
}
func (*roomStopControl) Stop(context.Context, string, string) error { return nil }
func (*roomStopControl) UpdateStatus(context.Context, string, string, apitypes.ParticipantWorkStatusPatchRequest) (apitypes.ParticipantWorkUpdate, bool, error) {
	return apitypes.ParticipantWorkUpdate{}, true, nil
}
func (c *roomStopControl) RequestStop(_ context.Context, _ string, r apitypes.ParticipantWorkStopRequest) (apitypes.ParticipantWorkStopResponse, error) {
	if c.requestStopErr != nil {
		return apitypes.ParticipantWorkStopResponse{}, c.requestStopErr
	}
	c.stops = append(c.stops, r)
	if c.confirm != nil {
		c.confirm()
	}
	state := apitypes.ParticipantWorkStopStateStopped
	if c.pending {
		state = "stop_requested"
	}
	return apitypes.ParticipantWorkStopResponse{Accepted: true, State: state}, nil
}
func (c *roomStopControl) StopTurnByRequest(context.Context, string, string, string, string) (bool, error) {
	c.mu.Lock()
	c.requestStopCalled = true
	hook := c.requestStopHook
	stopped := c.requestStopped
	c.mu.Unlock()
	if hook != nil {
		hook()
	}
	return stopped, nil
}
func (c *roomStopControl) HasTurnTargetByRequest(string, string, string, string) bool {
	return c.requestStopped
}
func (c *roomStopControl) TurnParticipantsByRequest(string, string, string, string) []string {
	return c.requestParticipants
}

func TestEndRoomWorkerTurnSubmitsSuccessfulTurnForReview(t *testing.T) {
	messages := im.NewService()
	if _, _, err := messages.EnsureAgentUser(im.EnsureAgentUserRequest{ID: "agent-dev", Name: "Dev", Role: "worker"}); err != nil {
		t.Fatal(err)
	}
	room, err := messages.CreateRoom(im.CreateRoomRequest{Title: "Work", CreatorID: "admin", MemberIDs: []string{"agent-dev"}, Type: apitypes.RoomTypeOnDemand})
	if err != nil {
		t.Fatal(err)
	}
	h := &Handler{im: messages}
	h.SetRoomTaskCore(taskcore.NewService())
	root, err := h.roomTaskSvc.Create(room.ID, "goal", "manager", "Build", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := h.roomTaskSvc.Plan(room.ID, root.ID, "", []roomtask.PlanItem{{IDRef: "dev", Title: "Build", AssignedTo: "pt-dev"}}, true); err != nil {
		t.Fatal(err)
	}
	var child taskcore.Task
	for _, task := range h.roomTaskSvc.List(room.ID) {
		if task.ParentID == root.ID {
			child = task
		}
	}
	if err := h.roomTaskSvc.Dispatch(room.ID, child.ID, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := h.roomTaskSvc.UpdateExecution(room.ID, child.ID, "pt-dev", taskcore.StatusInProgress, "", "", 1); err != nil {
		t.Fatal(err)
	}

	if err := h.endRoomWorkerTurn(roomtask.WorkerTurnEnd{
		RoomID: room.ID, TaskID: child.ID, ParticipantID: "pt-dev", Attempt: 1,
		Succeeded: true, Result: "page.html",
	}); err != nil {
		t.Fatal(err)
	}
	got, _ := h.roomTaskSvc.Get(room.ID, child.ID)
	if got.Status != taskcore.StatusReview || got.Result != "page.html" {
		t.Fatalf("task = %+v, want review with result", got)
	}
}

func TestFailedWorkerTurnKeepsDeliverableThroughHandler(t *testing.T) {
	messages := im.NewService()
	if _, _, err := messages.EnsureAgentUser(im.EnsureAgentUserRequest{ID: "agent-dev", Name: "Dev", Role: "worker"}); err != nil {
		t.Fatal(err)
	}
	room, err := messages.CreateRoom(im.CreateRoomRequest{Title: "Work", CreatorID: "admin", MemberIDs: []string{"agent-dev"}, Type: apitypes.RoomTypeOnDemand})
	if err != nil {
		t.Fatal(err)
	}
	h := &Handler{im: messages}
	h.SetRoomTaskCore(taskcore.NewService())
	root, err := h.roomTaskSvc.Create(room.ID, "goal", "manager", "Build", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := h.roomTaskSvc.Plan(room.ID, root.ID, "", []roomtask.PlanItem{{IDRef: "dev", Title: "Build", AssignedTo: "pt-dev"}}, true); err != nil {
		t.Fatal(err)
	}
	var child taskcore.Task
	for _, task := range h.roomTaskSvc.List(room.ID) {
		if task.ParentID == root.ID {
			child = task
		}
	}
	if err := h.roomTaskSvc.Dispatch(room.ID, child.ID, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := h.roomTaskSvc.UpdateExecution(room.ID, child.ID, "pt-dev", taskcore.StatusInProgress, "", "", 1); err != nil {
		t.Fatal(err)
	}
	if err := h.endRoomWorkerTurn(roomtask.WorkerTurnEnd{
		RoomID: room.ID, TaskID: child.ID, ParticipantID: "pt-dev", Attempt: 1,
		Succeeded: false, Result: "page.html", Failure: "delivery failed",
	}); err != nil {
		t.Fatal(err)
	}
	got, _ := h.roomTaskSvc.Get(room.ID, child.ID)
	if got.Status != taskcore.StatusFailed || got.Result != "page.html" {
		t.Fatalf("failed turn dropped its deliverable: %+v", got)
	}
	if err := h.roomTaskSvc.Review(room.ID, child.ID, 1, true, "accepted the delivered file"); err != nil {
		t.Fatalf("failed turn with a deliverable was not reviewable: %v", err)
	}
}
