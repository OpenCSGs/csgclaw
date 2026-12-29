package api

import (
	"net/http/httptest"
	"strings"
	"testing"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/im"
)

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
