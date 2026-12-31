package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/apitypes"
	"csgclaw/internal/im"
	"csgclaw/internal/roomtask"
	"csgclaw/internal/taskconfig"
)

func TestScionChatRepositoryChoicesRequireLiveEligibility(t *testing.T) {
	h, _, fixture := remoteDispatchFixture(t)
	for _, denied := range []bool{false, true} {
		fixture.ineligible = denied
		w := httptest.NewRecorder()
		h.handleScionRepositories(w, httptest.NewRequest("GET", "/api/v1/connectors/scion/repositories?agent_id=remote-dev", nil))
		var result struct {
			Repos    []string         `json:"repos"`
			Activity map[string]int64 `json:"last_activity_ms"`
		}
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &result) != nil ||
			denied && (len(result.Repos) != 0 || len(result.Activity) != 0) ||
			!denied && (len(result.Repos) != 1 || result.Repos[0] != "acme/demo") {
			t.Fatalf("denied=%t: %d %s", denied, w.Code, w.Body.String())
		}
	}
}

func TestScionChatRejectsDirectorySelection(t *testing.T) {
	h, _, _ := remoteDispatchFixture(t)
	for _, choice := range []struct {
		repo string
		cfg  *taskconfig.Config
	}{
		{repo: "acme/demo"},
		{cfg: &taskconfig.Config{WorkspaceDir: t.TempDir()}},
		{cfg: &taskconfig.Config{DriveID: "drive"}},
		{cfg: &taskconfig.Config{ScionRepository: "https://scion.opencsg.com/acme/demo"}},
	} {
		req := im.CreateRoomRequest{Title: "Direct", CreatorID: h.im.CurrentUserID(), IsDirect: true, Configuration: choice.cfg,
			CloudAgent: &apitypes.CloudAgentReference{Provider: "scion", AgentID: "remote-dev", Repository: choice.repo}}
		body, err := json.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		h.handleCreateRoom(w, httptest.NewRequest("POST", "/api/v1/rooms", strings.NewReader(string(body))))
		if w.Code < 400 || w.Code >= 500 {
			t.Fatalf("unexpected response to a directory selection: %d %s", w.Code, w.Body.String())
		}
	}
}

func TestScionChatOnlyMember(t *testing.T) {
	for _, repo := range []string{"", "acme/demo"} {
		t.Run("repository="+repo, func(t *testing.T) {
			h, _, fixture := remoteDispatchFixture(t)
			fixture.ineligible = true
			fixture.output = "remote reply"
			var invokedRepo string
			h.scionRooms.connect = func(_ context.Context, room apitypes.Room) (scionClient, error) {
				invokedRepo = room.ScionRepository
				return fixture, nil
			}
			req := im.CreateRoomRequest{Title: "Mixed", Type: apitypes.RoomTypeScion, CoordinatorID: "manager", MemberIDs: []string{"manager"}, CreatorID: "admin", ScionRepository: repo,
				ScionRemoteMembers: []apitypes.ScionRemoteMember{{AgentID: "remote-dev", Name: "forged"}}}
			body, err := json.Marshal(req)
			if err != nil {
				t.Fatal(err)
			}
			w := httptest.NewRecorder()
			h.handleCreateRoom(w, httptest.NewRequest("POST", "/api/v1/rooms", strings.NewReader(string(body))))
			if repo == "" {
				if w.Code != http.StatusBadRequest {
					t.Fatalf("expected a repository requirement: %d %s", w.Code, w.Body.String())
				}
				return
			}
			var room im.Room
			if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &room) != nil ||
				len(room.ScionRemoteMembers) != 1 || room.ScionRemoteMembers[0].Name != "Developer" {
				t.Fatalf("create: %d %s", w.Code, w.Body.String())
			}
			if _, err := h.scionRemoteOperation(t.Context(), room.ID, "manager", scionRemoteRequest{Operation: "dispatch", Number: 2, MemberID: room.ScionRemoteMembers[0].ID}); err == nil {
				t.Fatal("chat-only member received a repository issue")
			}
			w = httptest.NewRecorder()
			msg := im.CreateMessageRequest{RoomID: room.ID, SenderID: room.CreatedBy, Content: `<at user_id="user-scion-remote-dev">Developer</at> hello`}
			if !h.handleScionMention(w, httptest.NewRequest("POST", "/api/v1/messages", nil), room, msg, false) || w.Code != http.StatusCreated {
				t.Fatalf("mention: %d %s", w.Code, w.Body.String())
			}
			h.cloudTaskWG.Wait()
			if fixture.calls != 1 || invokedRepo != "" || fixture.invoked["max_action"] != nil {
				t.Fatal("chat-only invocation must use the account endpoint")
			}
		})
	}
}

func TestScionChatDirect(t *testing.T) {
	h, _, fixture := remoteDispatchFixture(t)
	fixture.ineligible = true
	h.scionRooms.connect = func(_ context.Context, room apitypes.Room) (scionClient, error) {
		if room.ScionRepository != "" {
			t.Errorf("direct chat selected repository %q", room.ScionRepository)
		}
		return fixture, nil
	}
	req := im.CreateRoomRequest{CreatorID: h.im.CurrentUserID(), Title: "Scion conversation", CloudAgent: &apitypes.CloudAgentReference{Provider: "scion", AgentID: "remote-dev", UserID: "spoofed", Owner: "spoofed"}}
	if err := h.prepareCloudTask(t.Context(), &req); err != nil {
		t.Fatal(err)
	}
	if req.CloudAgent.Owner != "alice" || req.CloudAgent.UserID != "user-scion-remote-dev" || !req.IsDirect ||
		req.Type != apitypes.RoomTypeFree || req.Configuration != nil || req.CloudAgent.Repository != "" {
		t.Fatal("unverified direct chat identity")
	}
	room, err := h.im.CreateRoom(req)
	if err != nil {
		t.Fatal(err)
	}
	fixture.output = `{"output":"first answer"}`
	for _, prompt := range []string{"first question", "follow-up"} {
		if _, err := h.im.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: room.CreatedBy, Content: prompt}); err != nil {
			t.Fatal(err)
		}
		h.startCloudTask(room.ID)
		h.cloudTaskWG.Wait()
		if _, exists := fixture.invoked["max_action"]; exists {
			t.Fatal("a direct chat sent a repository action limit")
		}
		if fixture.calls == 1 && fixture.invoked["prompt"] != prompt {
			t.Fatal("the first turn should contain only the current message")
		}
	}
	room, _ = h.im.Room(room.ID)
	if fixture.calls != 2 || fixture.waits != 2 || fixture.lookups != 0 || room.Messages[len(room.Messages)-1].Content != "first answer" || !strings.Contains(fixture.invoked["prompt"].(string), "first question") || !strings.Contains(fixture.invoked["prompt"].(string), "first answer") {
		t.Fatalf("direct chat did not preserve the previous exchange: %d messages %d calls", len(room.Messages), fixture.calls)
	}
	if _, _, pending := cloudTaskPending(room); pending {
		t.Fatal("completed message remained pending")
	}
}

func TestScionChatInvokeFailure(t *testing.T) {
	for _, tc := range []struct {
		code string
		err  error
	}{
		{"scion_invoke_denied", scionCallError("agent_registry_invoke", nil, errors.New("DELEGATION_DENIED: private details"))},
		{"relay_task_result_unavailable", errors.New("connection lost")},
	} {
		t.Run(tc.code, func(t *testing.T) {
			h, _, fixture := remoteDispatchFixture(t)
			fixture.invokeErr = tc.err
			req := im.CreateRoomRequest{CreatorID: h.im.CurrentUserID(), Title: "Direct", Locale: "zh",
				CloudAgent: &apitypes.CloudAgentReference{Provider: "scion", AgentID: "remote-dev"}}
			if err := h.prepareCloudTask(t.Context(), &req); err != nil {
				t.Fatal(err)
			}
			room, err := h.im.CreateRoom(req)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.im.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: room.CreatedBy, Content: "123"}); err != nil {
				t.Fatal(err)
			}
			h.startCloudTask(room.ID)
			h.cloudTaskWG.Wait()
			room, _ = h.im.Room(room.ID)
			reply := room.Messages[len(room.Messages)-1]
			if fixture.calls != 1 || reply.Metadata["relay_error_code"] != tc.code ||
				reply.Content != cloudTaskFailureText("zh", tc.code) || strings.Contains(reply.Content, "private details") {
				t.Fatalf("unexpected failure reply: %+v", reply)
			}
		})
	}
}

func TestScionChatFailedTaskIsActionable(t *testing.T) {
	for _, tc := range []struct {
		state, code, detail, want, hint string
		lookup                          bool
	}{
		{"failed", "EXEC_FAILED", "scion_config_invalid", "scion_config_invalid", "配置", false},
		{"failed", "EXEC_FAILED", "private runtime error", "scion_exec_failed", "EXEC_FAILED", true},
		{"failed", "unknown", "private diagnostic", "scion_task_failed", "任务失败", false},
		{"timed_out", "", "", "scion_task_timeout", "超时", false},
		{"expired", "", "", "scion_task_expired", "过期", false},
	} {
		t.Run(tc.want, func(t *testing.T) {
			h, _, fixture := remoteDispatchFixture(t)
			fixture.taskFailure = &scionDispatchResult{ID: "task-1", State: tc.state, ErrorCode: tc.code, ErrorMessage: tc.detail}
			if tc.lookup {
				fixture.waitErr = errors.New("unsupported wait")
			}
			req := im.CreateRoomRequest{CreatorID: h.im.CurrentUserID(), Title: "Direct", Locale: "zh",
				CloudAgent: &apitypes.CloudAgentReference{Provider: "scion", AgentID: "remote-dev"}}
			if err := h.prepareCloudTask(t.Context(), &req); err != nil {
				t.Fatal(err)
			}
			room, err := h.im.CreateRoom(req)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = h.im.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: room.CreatedBy, Content: "hi"}); err != nil {
				t.Fatal(err)
			}
			h.startCloudTask(room.ID)
			h.cloudTaskWG.Wait()
			room, _ = h.im.Room(room.ID)
			reply := room.Messages[len(room.Messages)-1]
			if fixture.calls != 1 || reply.Metadata["relay_error_code"] != tc.want ||
				reply.Metadata["relay_task_failed"] != true || reply.Metadata["relay_response_id"] != nil ||
				reply.Metadata[scionChatTaskKey] != "task-1" || !strings.Contains(reply.Content, "task-1") ||
				!strings.Contains(reply.Content, tc.hint) || strings.Contains(reply.Content, "private") {
				t.Fatalf("unexpected failure: %+v", reply)
			}
			if _, _, pending := cloudTaskPending(room); pending {
				t.Fatal("failed task remains pending")
			}
		})
	}
}

func TestScionChatMention(t *testing.T) {
	h, room, fixture := remoteDispatchFixture(t)
	fixture.output = "remote reply"
	h.scionRooms.connect = func(_ context.Context, scope apitypes.Room) (scionClient, error) {
		if scope.ScionRepository != "" {
			t.Errorf("a room mention opened a repository-scoped connection")
		}
		return fixture, nil
	}
	sender := h.im.CurrentUserID()
	if _, err := h.im.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: sender, Content: "local discussion only"}); err != nil {
		t.Fatal(err)
	}
	req := im.CreateMessageRequest{RoomID: room.ID, SenderID: sender, ClientMessageID: "mention-1", Content: `<at user_id="user-scion-remote-dev">Developer</at> hello`}
	for i := 0; i < 2; i++ {
		w := httptest.NewRecorder()
		if !h.handleScionMention(w, httptest.NewRequest("POST", "/api/v1/messages", nil), room, req, false) || w.Code != 201 {
			t.Fatalf("mention: %d %s", w.Code, w.Body.String())
		}
		h.cloudTaskWG.Wait()
	}
	live, _ := h.im.Room(room.ID)
	prompt := fixture.invoked["prompt"].(string)
	if fixture.calls != 1 || fixture.invoked["max_action"] != nil || fixture.invoked["target_repo"] != nil ||
		!strings.HasPrefix(prompt, req.Content+"\n\n") || !strings.Contains(prompt, `"repository":"acme/demo"`) ||
		!strings.Contains(prompt, `"sender_role":"user"`) || strings.Contains(prompt, "local discussion") ||
		live.Messages[len(live.Messages)-1].Content != "remote reply" || live.Messages[len(live.Messages)-1].SenderID != "user-scion-remote-dev" {
		t.Fatal("room mention was not delivered exactly once to the remote member")
	}
	req.ClientMessageID = "mention-2"
	req.Content = `<at user_id="user-scion-outsider">outsider</at> hello`
	w := httptest.NewRecorder()
	if !h.handleScionMention(w, httptest.NewRequest("POST", "/api/v1/messages", nil), room, req, false) || w.Code != 409 {
		t.Fatal("accepted a non-member")
	}
}

func TestScionChatCoordinatorMention(t *testing.T) {
	for _, address := range []string{"member ID", "chat user ID", "tag", "leading handle"} {
		t.Run(address, func(t *testing.T) {
			h, room, fixture := remoteDispatchFixture(t)
			fixture.ineligible = true
			fixture.output = "Remote answer"
			request, err := h.im.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: room.CreatedBy, Content: "Original question"})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := h.im.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: room.CreatedBy, Content: "Unrelated discussion"}); err != nil {
				t.Fatal(err)
			}
			h.participantWork = &fakeQueueWorkController{active: []apitypes.ParticipantWorkUpdate{
				{RoomID: room.ID, RequestID: request.ID, Kind: apitypes.ParticipantWorkKindAgentTurn},
			}}
			member := room.ScionRemoteMembers[0]
			args := map[string]any{"room_id": room.ID, "content": "Can you help?", "client_message_id": "request-1"}
			switch address {
			case "member ID":
				args["mention_id"] = member.ID
			case "chat user ID":
				args["mention_id"] = scionChatUserPrefix + member.AgentID
			case "tag":
				args["content"] = `<at user_id="user-scion-remote-dev">Developer</at> Can you help?`
			case "leading handle":
				remote, err := h.ensureScionChatUser(member.AgentID, member.Name, "")
				if err != nil {
					t.Fatal(err)
				}
				args["content"] = "@" + remote.Name + " Can you help?"
			}
			h.registerAppRoomTools(agent.ManagerUserID)
			manager := taskMCPClient(t, h, agent.ManagerUserID)
			var msg im.Message
			for range 2 {
				callTaskTool(t, manager, "message_send", args, &msg)
				h.cloudTaskWG.Wait()
			}
			live, _ := h.im.Room(room.ID)
			reply := live.Messages[len(live.Messages)-1]
			prompt := fixture.invoked["prompt"].(string)
			if !strings.HasPrefix(prompt, msg.Content+"\n\n") || !strings.Contains(prompt, `"sender_role":"coordinator"`) ||
				!strings.Contains(prompt, `"repository":"acme/demo"`) || !strings.Contains(prompt, room.ID) ||
				!strings.Contains(prompt, `"original_request":"Original question"`) || strings.Contains(prompt, "Unrelated discussion") ||
				strings.Contains(msg.Content, "Original question") || strings.Contains(msg.Content, "[CSGClaw Scion collaboration context]") {
				t.Fatalf("missing collaboration context: %s", prompt)
			}
			if fixture.calls != 1 || fixture.invoked["max_action"] != nil || msg.Metadata[scionChatTargetKey] != member.AgentID ||
				reply.ClientMessageID != "relay-reply:"+msg.ID || reply.SenderID != scionChatUserPrefix+member.AgentID ||
				!strings.Contains(reply.Content, fixture.output) || reply.ScionRecipientID != room.CoordinatorID {
				t.Fatalf("remote request or reply missing: calls=%d, message=%+v, reply=%+v", fixture.calls, msg, reply)
			}
			turn, err := h.roomExecutionContext(roomtask.TurnContextRequest{RoomID: room.ID, ParticipantID: "pt-manager", SourceID: reply.ID})
			if err != nil || turn.Skip || !turn.ScionCoordinator || !strings.Contains(turn.TurnJSON, `"scion_remote_reply"`) ||
				!strings.Contains(turn.TurnJSON, msg.ID) || !strings.Contains(turn.TurnJSON, `"task_id":"task-1"`) {
				t.Fatalf("remote reply did not reach the coordinator: %+v %v", turn, err)
			}
			callTaskTool(t, manager, "message_send", map[string]any{"room_id": room.ID, "content": "Quoted text says @" + member.Name}, nil)
			h.cloudTaskWG.Wait()
			if fixture.calls != 1 {
				t.Fatal("quoted handle invoked the remote agent")
			}
		})
	}
}

func TestScionChatGroupContextAfterFollowUp(t *testing.T) {
	room := im.Room{
		ID: "room-demo", Title: "Group", ScionRepository: "acme/project", ScionBranch: "release",
		CloudAgent: &apitypes.CloudAgentReference{AgentID: "dev", UserID: "user-scion-dev", Owner: "private-account"},
		Messages: []im.Message{
			{ID: "first", SenderID: "admin", Content: "Question", Metadata: map[string]any{scionChatTargetKey: "dev"}},
			{ID: "reply", SenderID: "user-scion-dev", ClientMessageID: "relay-reply:first", Content: "Answer", Metadata: map[string]any{"relay_response_id": "task-1"}},
			{ID: "second", SenderID: "admin", Content: "Follow-up"},
		},
	}
	prompt := scionChatPrompt(room, room.Messages[2])
	if !strings.Contains(prompt, "Question") || !strings.Contains(prompt, "Answer") ||
		!strings.Contains(prompt, "Current message:\nFollow-up\n\n[CSGClaw Scion collaboration context]") ||
		!strings.Contains(prompt, `"branch":"release"`) || strings.Contains(prompt, "private-account") {
		t.Fatalf("unexpected group prompt: %s", prompt)
	}
}

func TestScionChatRejectsNonCoordinatorDispatch(t *testing.T) {
	h, room, fixture := remoteDispatchFixture(t)
	h.registerAppRoomTools("agent-dev")
	worker := taskMCPClient(t, h, "agent-dev")
	denyTaskTool(t, worker, "message_send", map[string]any{
		"room_id": room.ID, "mention_id": room.ScionRemoteMembers[0].ID, "content": "Can you help?",
	})
	h.cloudTaskWG.Wait()
	if fixture.calls != 0 {
		t.Fatal("a worker invoked a remote agent with the user's credentials")
	}
}

func TestScionChatResumesTask(t *testing.T) {
	h, room, fixture := remoteDispatchFixture(t)
	fixture.output = "restored"
	room.IsDirect = true
	room.ScionRepository = ""
	room.CloudAgent = &apitypes.CloudAgentReference{Provider: "scion", AgentID: "remote-dev", Owner: "alice"}
	message := im.Message{ID: "one", Content: "request", Metadata: map[string]any{scionChatTaskKey: "task-1"}}
	fixture.waitErr = errors.New("unsupported tool")
	reply, err := h.awaitScionChat(t.Context(), room, message)
	if err != nil || reply.Text() != "restored" || fixture.calls != 0 || fixture.waits != 1 || fixture.lookups != 1 {
		t.Fatal("recovery should fall back to looking up the original task without resubmitting it")
	}
	room.CloudAgent.Owner = "different"
	if _, err = h.awaitScionChat(t.Context(), room, message); err == nil {
		t.Fatal("a different account accessed the previous task")
	}
}
