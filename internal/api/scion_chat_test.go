package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/im"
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
	req := im.CreateRoomRequest{CreatorID: h.im.CurrentUserID(), Title: "Direct", CloudAgent: &apitypes.CloudAgentReference{Provider: "scion", AgentID: "remote-dev", Repository: "acme/demo"}}
	if err := h.prepareCloudTask(t.Context(), &req); err == nil {
		t.Fatal("a forged repository selection was accepted")
	}
	req.CloudAgent.Repository = ""
	local := t.TempDir()
	req.Configuration = &taskconfig.Config{WorkspaceDir: local}
	if err := h.prepareCloudTask(t.Context(), &req); err != nil {
		t.Fatal(err)
	}
	room, err := h.im.CreateRoom(req)
	if err != nil || room.Configuration == nil || room.Configuration.WorkspaceDir != local {
		t.Fatalf("local directory was not preserved: %v", err)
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
			if fixture.calls != 1 || invokedRepo != "" {
				t.Fatal("chat-only invocation must use the account endpoint")
			}
		})
	}
}

func TestScionChatDirect(t *testing.T) {
	h, _, fixture := remoteDispatchFixture(t)
	req := im.CreateRoomRequest{CreatorID: h.im.CurrentUserID(), Title: "Scion conversation", CloudAgent: &apitypes.CloudAgentReference{Provider: "scion", AgentID: "remote-dev", Repository: "acme/demo", UserID: "spoofed", Owner: "spoofed"}}
	if err := h.prepareCloudTask(t.Context(), &req); err != nil {
		t.Fatal(err)
	}
	if req.CloudAgent.Owner != "alice" || req.CloudAgent.UserID != "user-scion-remote-dev" || !req.IsDirect {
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
	}
	room, _ = h.im.Room(room.ID)
	if fixture.calls != 2 || room.Messages[len(room.Messages)-1].Content != "first answer" || !strings.Contains(fixture.invoked["prompt"].(string), "first question") || !strings.Contains(fixture.invoked["prompt"].(string), "first answer") {
		t.Fatalf("direct chat did not preserve the previous exchange: %d messages %d calls", len(room.Messages), fixture.calls)
	}
	if _, _, pending := cloudTaskPending(room); pending {
		t.Fatal("completed message remained pending")
	}
}

func TestScionChatMention(t *testing.T) {
	h, room, fixture := remoteDispatchFixture(t)
	fixture.output = "remote reply"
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
	if fixture.calls != 1 || strings.Contains(fixture.invoked["prompt"].(string), "local discussion") || live.Messages[len(live.Messages)-1].Content != "remote reply" || live.Messages[len(live.Messages)-1].SenderID != "user-scion-remote-dev" {
		t.Fatal("room mention was not delivered exactly once to the remote member")
	}
	req.ClientMessageID = "mention-2"
	req.Content = `<at user_id="user-scion-outsider">outsider</at> hello`
	w := httptest.NewRecorder()
	if !h.handleScionMention(w, httptest.NewRequest("POST", "/api/v1/messages", nil), room, req, false) || w.Code != 409 {
		t.Fatal("accepted a non-member")
	}
}

func TestScionChatResumesTask(t *testing.T) {
	h, room, fixture := remoteDispatchFixture(t)
	fixture.output = "restored"
	room.CloudAgent = &apitypes.CloudAgentReference{Provider: "scion", AgentID: "remote-dev", Repository: room.ScionRepository, Owner: "alice"}
	message := im.Message{ID: "one", Content: "request", Metadata: map[string]any{scionChatTaskKey: "task-1"}}
	reply, err := h.awaitScionChat(t.Context(), room, message)
	if err != nil || reply.Text() != "restored" || fixture.calls != 0 {
		t.Fatal("recovery should only poll the original task")
	}
	room.CloudAgent.Owner = "different"
	if _, err = h.awaitScionChat(t.Context(), room, message); err == nil {
		t.Fatal("a different account accessed the previous task")
	}
}
