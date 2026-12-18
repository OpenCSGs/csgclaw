package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"csgclaw/internal/activity"
	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/apitypes"
	"csgclaw/internal/im"
	"csgclaw/internal/relay"
	agentruntime "csgclaw/internal/runtime"
	"csgclaw/internal/team"
	"csgclaw/internal/worklease"
)

type managerTestWork struct {
	worklease.ParticipantWorkReporter
	active []apitypes.ParticipantWorkUpdate
}

func (w *managerTestWork) ActiveWorkForParticipant(string) []apitypes.ParticipantWorkUpdate {
	return w.active
}

func TestManagerDirectManagementAndDeletionConfirmation(t *testing.T) {
	h, alice, _, workerToken, _ := newAppPlatformAuthFixture(t)
	controller := h.svc.(*agent.Controller)
	manager, err := controller.EnsureManager(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	profile, err := controller.RuntimeHost().ResolveRuntimeProfile(agentruntime.Handle{RuntimeID: manager.RuntimeID})
	if err != nil {
		t.Fatal(err)
	}
	h.im = im.NewService()
	h.participantBridge = im.NewParticipantBridge("")
	for _, item := range []agent.Agent{alice, manager} {
		if _, _, err := h.im.EnsureAgentUser(im.EnsureAgentUserRequest{ID: item.ID, Name: item.Name, Role: item.Role}); err != nil {
			t.Fatal(err)
		}
	}
	human := h.im.CurrentUserID()
	managerUser := h.im.ResolveUserID(h.agentPlatformParticipant(manager.ID))
	workerUser := h.im.ResolveUserID(h.agentPlatformParticipant(alice.ID))
	direct, err := h.im.CreateRoom(im.CreateRoomRequest{Title: "Manager DM", CreatorID: human, MemberIDs: []string{managerUser}, Type: apitypes.RoomTypeFree, IsDirect: true, TaskSession: true})
	if err != nil {
		t.Fatal(err)
	}
	group, err := h.im.CreateRoom(im.CreateRoomRequest{Title: "Manager group", CreatorID: human, MemberIDs: []string{managerUser, workerUser}, Type: apitypes.RoomTypeOnDemand})
	if err != nil {
		t.Fatal(err)
	}
	adapter := team.NewCSGClawAdapter(h.im)
	h.teamSvc = team.NewService(team.WithProjector(newTestTeamProjector(adapter)))
	h.teamAdapters = newTestTeamAdapterRegistry(adapter)
	work := &managerTestWork{}
	h.participantWork = work
	request := func(token, method, path string, payload any, expected int) []byte {
		t.Helper()
		var body []byte
		if payload != nil {
			var err error
			body, err = json.Marshal(payload)
			if err != nil {
				t.Fatal(err)
			}
		}
		rec := appAuthRequest(t, h, method, path, string(body), token, nil)
		if rec.Code != expected {
			t.Fatalf("%s %s: got %d, want %d: %s", method, path, rec.Code, expected, rec.Body)
		}
		return rec.Body.Bytes()
	}
	slash := apitypes.CreateMessageRequest{RoomID: group.ID, SenderID: human, Content: "/Create Agent Team\nBuild a team"}
	if data := request(h.serverAccessToken, http.MethodPost, "/api/v1/channels/csgclaw/messages", slash, 403); !strings.Contains(string(data), "manager_direct_required") {
		t.Fatal(string(data))
	}
	slash.RoomID = direct.ID
	request(h.serverAccessToken, http.MethodPost, "/api/v1/channels/csgclaw/messages", slash, 201)
	payload := apitypes.CreateTeamRequest{Title: "Release", Description: "Review releases", CollaborationGuide: "Review and sign off", LeadAgentID: alice.ID}
	work.active = []apitypes.ParticipantWorkUpdate{{RoomID: group.ID, RequestID: "group-message", Kind: apitypes.ParticipantWorkKindAgentTurn}}
	request(profile.APIKey, http.MethodPost, "/api/v1/teams", payload, 403)
	work.active[0].RoomID, work.active[0].RequestID = direct.ID, "direct-message"
	request(workerToken, http.MethodPost, "/api/v1/teams", payload, 403)
	publicationPath := "/api/v1/agents/" + alice.ID + "/relay"
	cloudResources := "/api/v1/relay/agents/agt-example/resources?connection_id=site&type=skill&pagination=cursor"
	request(workerToken, http.MethodGet, cloudResources, nil, 403)
	request(workerToken, http.MethodPost, publicationPath, map[string]any{}, 403)
	request(profile.APIKey, http.MethodGet, cloudResources, nil, 409)
	request(profile.APIKey, http.MethodPost, cloudResources, nil, 403)
	request(profile.APIKey, http.MethodPost, publicationPath, map[string]any{"endpoint": "https://relay.example"}, 403)
	request(profile.APIKey, http.MethodDelete, publicationPath, nil, 403)
	agentPath := "/api/v1/agents/" + alice.ID
	// The bundled skill must use participant creation and scoped worker reads.
	request(profile.APIKey, http.MethodPost, "/api/v1/agents", nil, http.StatusForbidden)
	request(profile.APIKey, http.MethodGet, agentPath+"/logs", nil, http.StatusForbidden)
	request(profile.APIKey, http.MethodGet, agentPath+"/tools", nil, http.StatusForbidden)
	request(profile.APIKey, http.MethodDelete, agentPath, nil, http.StatusForbidden)
	repoPath := agentPath + "/connectors/scion/repository"
	repoPayload := map[string]string{"resource_id": "scion", "repository": "https://scion.opencsg.com/alice/repo"}
	if data := request(profile.APIKey, http.MethodPost, repoPath, repoPayload, http.StatusUnauthorized); !strings.Contains(string(data), "scion_account_required") {
		t.Fatal(string(data))
	}
	request(workerToken, http.MethodPost, repoPath, repoPayload, http.StatusForbidden)
	request(profile.APIKey, http.MethodPost, repoPath+"/extra", repoPayload, http.StatusForbidden)

	var worker apitypes.Agent
	patch := map[string]any{
		"runtime_kind":       "codex",
		"instructions":       "Keep QA reports concise.",
		"model_config_patch": map[string]any{"env": map[string]string{"QA_CHECK": "enabled"}},
	}
	workerJSON := request(profile.APIKey, http.MethodPatch, agentPath, patch, 200)
	if err := json.Unmarshal(workerJSON, &worker); err != nil || worker.Runtime.Name != "codex" || worker.Instructions != "Keep QA reports concise." {
		t.Fatalf("worker update = %s, error = %v", workerJSON, err)
	}
	var published atomic.Bool
	relayServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		remoteAgent := relay.Agent{ID: "agt-manager_fixture", SourceAgentID: alice.ID, Visibility: "public"}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/agents":
			var registration relay.PublishRequest
			if err := json.NewDecoder(r.Body).Decode(&registration); err != nil || registration.SourceAgentID != alice.ID || registration.Visibility != "public" {
				t.Errorf("unexpected registration: %+v (%v)", registration, err)
			}
			published.Store(true)
			writeJSON(w, http.StatusCreated, relay.Publication{Agent: remoteAgent})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/agents/"+remoteAgent.ID && published.Load():
			writeJSON(w, http.StatusOK, remoteAgent)
		case r.Method == http.MethodDelete && r.URL.Path == "/v1/agents/"+remoteAgent.ID:
			published.Store(false)
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(relayServer.Close)
	h.relayManager, err = relay.NewManager(t.Context(), t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.relayManager.Close)
	if err := h.relayManager.Configure(relayServer.URL, "fixture-token"); err != nil {
		t.Fatal(err)
	}
	request(profile.APIKey, http.MethodPost, agentPath+"/start", nil, 200)
	publicationStatus := func(data []byte, wantPublished bool) {
		t.Helper()
		var status relay.PublicationStatus
		if err := json.Unmarshal(data, &status); err != nil || status.Published != wantPublished || published.Load() != wantPublished {
			t.Fatalf("publication status = %s, want published=%v, error=%v", data, wantPublished, err)
		}
	}
	publicationStatus(request(profile.APIKey, http.MethodGet, publicationPath, nil, 200), false)
	publicationStatus(request(profile.APIKey, http.MethodPost, publicationPath, map[string]any{}, 200), true)
	publicationStatus(request(profile.APIKey, http.MethodGet, publicationPath, nil, 200), true)
	var created apitypes.Team
	data := request(profile.APIKey, http.MethodPost, "/api/v1/teams", payload, 201)
	if err := json.Unmarshal(data, &created); err != nil || created.CollaborationGuide != payload.CollaborationGuide || created.Description != payload.Description {
		t.Fatalf("creation = %s, %v", data, err)
	}
	var teams []apitypes.Team
	list := request(profile.APIKey, http.MethodGet, "/api/v1/teams", nil, 200)
	if err := json.Unmarshal(list, &teams); err != nil || len(teams) != 1 || teams[0].ID != created.ID {
		t.Fatalf("Manager private team list = %s, error = %v", list, err)
	}
	work.active[0].RoomID = group.ID
	request(profile.APIKey, http.MethodGet, cloudResources, nil, 403)
	request(profile.APIKey, http.MethodGet, publicationPath, nil, 403)
	list = request(profile.APIKey, http.MethodGet, "/api/v1/teams", nil, 200)
	if err := json.Unmarshal(list, &teams); err != nil || len(teams) != 0 {
		t.Fatalf("Manager group team list = %s, error = %v", list, err)
	}
	work.active[0].RoomID = direct.ID
	path := "/api/v1/teams/" + created.ID
	request(profile.APIKey, http.MethodPatch, path, map[string]any{"description": "Revised"}, 200)
	request(profile.APIKey, http.MethodDelete, path, nil, 403)
	// A Manager may start a task on behalf of its current human, with a
	// stable one-time first-message key and no ability to send later as that human.
	var started apitypes.Room
	roomBody := apitypes.CreateRoomRequest{Title: "Alice task", IsDirect: true, TaskSession: true, Type: apitypes.RoomTypeFree, MemberIDs: []string{workerUser}, ClientRequestID: "client-1"}
	data = request(profile.APIKey, http.MethodPost, "/api/v1/channels/csgclaw/rooms", roomBody, 201)
	if err := json.Unmarshal(data, &started); err != nil || started.CreatedBy != human || started.ClientRequestID == "client-1" {
		t.Fatalf("created task room = %s, %v", data, err)
	}
	firstMessage := apitypes.CreateMessageRequest{RoomID: started.ID, SenderID: human, Content: "Help with release", ClientMessageID: started.ClientRequestID + ":first"}
	request(profile.APIKey, http.MethodPost, "/api/v1/channels/csgclaw/messages", firstMessage, 201)
	request(profile.APIKey, http.MethodPost, "/api/v1/channels/csgclaw/messages", firstMessage, 201)
	firstMessage.ClientMessageID = "next"
	request(profile.APIKey, http.MethodPost, "/api/v1/channels/csgclaw/messages", firstMessage, 403)
	if items, err := h.im.ListMessages(started.ID); err != nil || len(slices.DeleteFunc(items, func(message im.Message) bool { return message.Kind == im.MessageKindEvent })) != 1 {
		t.Fatalf("delegated first message not idempotent: %d, %v", len(items), err)
	}
	work.active[0].RequestID = "structured-user-input-confirm"
	now := time.Now()
	answer := activity.UserInputSnapshot{
		ID: "confirm", RoomID: direct.ID, ResponderID: human, RequesterID: h.agentPlatformParticipant(manager.ID),
		Status: activity.UserInputStatusAnswered, ResolvedAt: &now,
		Answers: map[string]activity.UserInputAnswerSnapshot{"delete-team:wrong": {Answered: true, OptionLabel: "Confirm deletion"}},
	}
	responder := &fakeUserInputResponder{pending: answer}
	h.userInputResponder = responder
	publicationQuestion := "delete-publication:" + alice.ID
	request(profile.APIKey, http.MethodDelete, publicationPath, nil, 403)
	responder.pending.Answers[publicationQuestion] = activity.UserInputAnswerSnapshot{Answered: true, Text: "确认撤下 another-agent"}
	request(profile.APIKey, http.MethodDelete, publicationPath, nil, 403)
	responder.pending.Answers[publicationQuestion] = activity.UserInputAnswerSnapshot{Answered: true, OptionLabel: "Cancel", Text: "确认撤下 " + alice.ID}
	request(profile.APIKey, http.MethodDelete, publicationPath, nil, 403)
	responder.pending.Answers[publicationQuestion] = activity.UserInputAnswerSnapshot{Answered: true, Text: "确认撤下 " + alice.ID}
	publicationStatus(request(profile.APIKey, http.MethodDelete, publicationPath, nil, 200), false)
	request(profile.APIKey, http.MethodGet, agentPath, nil, 200)
	request(profile.APIKey, http.MethodDelete, path, nil, 403)
	question := "delete-team:" + created.ID
	responder.pending.Answers[question] = activity.UserInputAnswerSnapshot{Answered: true, OptionLabel: "Cancel"}
	request(profile.APIKey, http.MethodDelete, path, nil, 403)
	responder.pending.Answers[question] = activity.UserInputAnswerSnapshot{Answered: true, Text: "确认删除 another-team"}
	request(profile.APIKey, http.MethodDelete, path, nil, 403)
	responder.pending.Answers[question] = activity.UserInputAnswerSnapshot{Answered: true, OptionLabel: "Cancel", Text: "确认删除 " + created.ID}
	request(profile.APIKey, http.MethodDelete, path, nil, 403)
	responder.pending.Answers[question] = activity.UserInputAnswerSnapshot{Answered: true, Text: "确认删除 " + created.ID}
	request(profile.APIKey, http.MethodDelete, path, nil, 204)
	if _, ok := h.teamSvc.GetTeam(created.ID); ok {
		t.Fatal("the confirmed team still exists")
	}
}

func TestManagementSlashUsesExactNames(t *testing.T) {
	for _, text := range []string{"/创建智能体团队\n目标", "/创建智能体", "/创建房间　描述", " /Create Agent Team build it", "/Create Room"} {
		if !managementSlash(text) {
			t.Errorf("missed %q", text)
		}
	}
	for _, text := range []string{"/创建智能体团队名", "/Create Agents", "/new", "Discuss /Create Agent Team"} {
		if managementSlash(text) {
			t.Errorf("unexpected match for %q", text)
		}
	}
}
