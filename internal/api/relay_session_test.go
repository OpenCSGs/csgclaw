package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"csgclaw/internal/agentengine"
	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/apitypes"
	"csgclaw/internal/auth"
	"csgclaw/internal/im"
	"csgclaw/internal/participant"
	"csgclaw/internal/worklease"
)

func TestScionRelaySessionUsesEphemeralWorkspace(t *testing.T) {
	for _, mode := range []string{"standard", "read_only"} {
		t.Run(mode, func(t *testing.T) {
			testScionRelaySession(t, mode)
		})
	}
}

func testScionRelaySession(t *testing.T, mode string) {
	dir := t.TempDir()
	engine := &fakeSessionEngine{run: func(_ context.Context, _ string, req agentengine.TurnRequest, _ agentengine.EventSink) agentengine.TurnResult {
		room := req.RoomConfiguration
		if room == nil || !room.ScionWorkspace || room.Configuration.WorkspaceDir != dir || room.Configuration.ExecutionMode != mode {
			t.Fatal("missing Scion workspace")
		}
		return agentengine.TurnResult{Status: agentengine.TurnSucceeded, Output: "checked", Dispatched: true}
	}}
	h, messages, _, _ := newAgentSessionTestHandler(t, []agent.Agent{sessionCodexAgent("agent-alpha", "Alpha")}, engine, "")
	if _, _, err := messages.EnsureAgentUser(im.EnsureAgentUserRequest{ID: "agent-alpha", Name: "Alpha", Role: "worker", SkipDirectRoom: true}); err != nil {
		t.Fatal(err)
	}
	rec := performAgentSessionRequest(t, h, "agent-alpha", "relay-fixture", map[string]any{
		"input": "hello", "relay_turn": map[string]string{"response_id": "resp_first", "execution_mode": mode, "scion_workspace": dir},
	})
	if rec.Code != http.StatusOK {
		t.Fatal(rec.Code, rec.Body.String())
	}
	for _, room := range messages.Bootstrap().Rooms {
		if room.Configuration != nil && room.Configuration.WorkspaceDir == dir {
			t.Fatal("persisted a temporary directory")
		}
	}
}

func TestRelaySessionRecordsRemoteTurnsInOneLocalTask(t *testing.T) {
	var calls int
	engine := &fakeSessionEngine{run: func(_ context.Context, _ string, req agentengine.TurnRequest, _ agentengine.EventSink) agentengine.TurnResult {
		calls++
		if req.RoomConfiguration == nil || req.RoomConfiguration.Configuration.ExecutionMode != "read_only" {
			t.Fatalf("remote read-only policy was not applied: %+v", req.RoomConfiguration)
		}
		return agentengine.TurnResult{Status: agentengine.TurnSucceeded, Output: "local reply", Dispatched: true}
	}}
	h, messages, _, _ := newAgentSessionTestHandler(t, []agent.Agent{sessionCodexAgent("agent-alpha", "Alpha")}, engine, "")
	if _, _, err := messages.EnsureAgentUser(im.EnsureAgentUserRequest{ID: "agent-alpha", Name: "Alpha", Role: "worker", SkipDirectRoom: true}); err != nil {
		t.Fatal(err)
	}

	h.imBus = im.NewBus()
	events, unsubscribe := h.imBus.Subscribe()
	defer unsubscribe()
	var roomID string
	for i, responseID := range []string{"resp_first", "resp_second"} {
		rec := performAgentSessionRequest(t, h, "agent-alpha", "relay-fixture", map[string]any{
			"input": "remote input", "relay_turn": map[string]string{"response_id": responseID, "execution_mode": "read_only", "caller_device": []string{"Mac Studio", "Windows PC"}[i]},
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("turn %d returned %d: %s", i, rec.Code, rec.Body)
		}
		var result agentSessionResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		got := result.Metadata["room_id"]
		if got == "" || i > 0 && roomID != got {
			t.Fatalf("turn %d uses unexpected room %q (previous %q)", i, got, roomID)
		}
		roomID = got
	}
	for _, name := range []string{"Mac Studio", "", "Windows PC", ""} {
		select {
		case event := <-events:
			if event.Type != im.EventTypeMessageCreated || event.RoomID != roomID || event.Message == nil {
				t.Fatalf("invalid message event: %+v", event)
			}
			if event.Message.RelayTranscript == nil || !*event.Message.RelayTranscript {
				t.Fatalf("missing Relay provenance: %+v", event.Message)
			}
			if name != "" && (event.Message.Metadata["relay_origin"] != true || event.Message.Metadata["relay_device"] != name) {
				t.Fatalf("missing device metadata: %+v", event.Message.Metadata)
			}
		case <-time.After(time.Second):
			t.Fatal("did not broadcast the relay message")
		}
	}
	room, ok := messages.Room(roomID)
	if !ok || !room.TaskSession || room.Description != "AgenticHub" || room.Title != "AgenticHub · Mac Studio" || calls != 2 {
		t.Fatalf("unexpected mirrored task: %+v, calls %d", room, calls)
	}
	var content []string
	for _, message := range room.Messages {
		if message.Event == nil && message.Content != "" {
			content = append(content, message.Content)
		}
	}
	if got := strings.Join(content, ","); got != "remote input,local reply,remote input,local reply" {
		t.Fatalf("unexpected transcript %q", got)
	}

	h.serverNoAuth = true
	req := httptest.NewRequest(http.MethodPost, "/api/v1/agents/agent-alpha/sessions/relay-fixture/responses",
		strings.NewReader(`{"input":"spoof","relay_turn":{"response_id":"spoof","execution_mode":"standard"}}`))
	rec := httptest.NewRecorder()
	h.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized || calls != 2 {
		t.Fatalf("unauthenticated request made a relay turn: %d %s", rec.Code, rec.Body)
	}
}

func TestRelaySessionShowsCrossAccountIdentity(t *testing.T) {
	engine := &fakeSessionEngine{run: func(_ context.Context, _ string, _ agentengine.TurnRequest, _ agentengine.EventSink) agentengine.TurnResult {
		return agentengine.TurnResult{Status: agentengine.TurnSucceeded, Output: "local reply", Dispatched: true}
	}}
	h, messages, _, _ := newAgentSessionTestHandler(t, []agent.Agent{sessionCodexAgent("agent-alpha", "Alpha")}, engine, "")
	if _, _, err := messages.EnsureAgentUser(im.EnsureAgentUserRequest{ID: "agent-alpha", Name: "Alpha", Role: "worker", SkipDirectRoom: true}); err != nil {
		t.Fatal(err)
	}
	rec := performAgentSessionRequest(t, h, "agent-alpha", "relay-cross-account", map[string]any{
		"input": "remote input",
		"relay_turn": map[string]string{
			"response_id": "resp_cross_account", "execution_mode": "standard",
			"caller_account": "user-uuid", "caller_name": "alice", "caller_device": "Work PC",
		},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("relay response returned %d: %s", rec.Code, rec.Body)
	}
	var result agentSessionResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	room, ok := messages.Room(result.Metadata["room_id"])
	if !ok || room.Title != "AgenticHub · alice" {
		t.Fatalf("unexpected relay task: %+v", room)
	}
	for _, msg := range room.Messages {
		if msg.Content == "remote input" {
			if msg.Metadata["relay_account"] != "user-uuid" || msg.Metadata["relay_account_name"] != "alice" || msg.Metadata["relay_device"] != nil {
				t.Fatalf("unexpected identity metadata: %+v", msg.Metadata)
			}
			return
		}
	}
	t.Fatal("missing mirrored remote input")
}

func TestRelaySessionCanStopFromPublishingWorkspace(t *testing.T) {
	engine := &fakeSessionEngine{run: func(ctx context.Context, _ string, _ agentengine.TurnRequest, _ agentengine.EventSink) agentengine.TurnResult {
		select {
		case <-ctx.Done():
			return agentengine.TurnResult{Status: agentengine.TurnCanceled, Dispatched: true}
		case <-time.After(4 * time.Second):
			return agentengine.TurnResult{Status: agentengine.TurnSucceeded, Output: "Stop was not delivered"}
		}
	}}
	h, messages, _, _ := newAgentSessionTestHandler(t, []agent.Agent{sessionCodexAgent("agent-alpha", "Alpha")}, engine, "")
	user, _, err := messages.EnsureAgentUser(im.EnsureAgentUserRequest{ID: "agent-alpha", Name: "Alpha", Role: "worker", SkipDirectRoom: true})
	if err != nil {
		t.Fatal(err)
	}
	participants := participant.NewService(participant.NewMemoryStore([]apitypes.Participant{{
		ID: "pt-alpha", AgentID: "agent-alpha", Channel: participant.ChannelCSGClaw, Type: participant.TypeAgent,
		ChannelUserRef: user.ID, LifecycleStatus: participant.LifecycleStatusActive,
	}}))
	h.SetParticipantService(participants)
	bus := worklease.NewBus()
	events, unsubscribe := bus.Subscribe()
	defer unsubscribe()
	controlBus := worklease.NewControlBus()
	registry := worklease.NewRegistry(participants, messages, bus, worklease.WithControlBus(controlBus))
	h.SetParticipantWorkService(registry, bus, controlBus)
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		done <- performAgentSessionRequest(t, h, "agent-alpha", "relay-stop-test", map[string]any{
			"input": "remote input", "relay_turn": map[string]string{"response_id": "resp_stop", "execution_mode": "standard"},
		})
	}()
	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	for {
		select {
		case event := <-events:
			// Stop as soon as the initial lease exists; do not wait for the
			// first status PATCH. The initial lease must already advertise
			// turn_stop_v1 and be stoppable.
			if event.Work.Reason != apitypes.ParticipantWorkReasonStarted {
				continue
			}
			work := event.Work
			advertised := false
			for _, capability := range work.Capabilities {
				if capability == apitypes.ParticipantWorkCapabilityTurnStopV1 {
					advertised = true
				}
			}
			if !advertised {
				t.Fatalf("initial Relay lease capabilities = %v, want turn_stop_v1", work.Capabilities)
			}
			response, err := registry.RequestStop(t.Context(), work.ParticipantID, apitypes.ParticipantWorkStopRequest{
				RoomID: work.RoomID, RequestID: work.RequestID, LeaseID: work.LeaseID,
			})
			if err != nil || !response.Accepted {
				t.Fatalf("could not stop Relay turn: %+v %v", response, err)
			}
			select {
			case rec := <-done:
				var result agentSessionResponse
				if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil || rec.Code != http.StatusOK || result.Status != "cancelled" {
					t.Fatalf("Relay turn did not return cancellation: %d %s", rec.Code, rec.Body)
				}
			case <-timer.C:
				t.Fatal("Relay turn failed to stop")
			}
			return
		case <-timer.C:
			t.Fatal("missing stoppable Relay work status")
		}
	}
}

type failingRelayStatusRegistry struct {
	*worklease.Registry
	failParticipantID string
}

func (r *failingRelayStatusRegistry) UpdateStatus(ctx context.Context, participantID, leaseID string, request apitypes.ParticipantWorkStatusPatchRequest) (apitypes.ParticipantWorkUpdate, bool, error) {
	if participantID == r.failParticipantID {
		return apitypes.ParticipantWorkUpdate{}, false, worklease.ErrUnavailable
	}
	return r.Registry.UpdateStatus(ctx, participantID, leaseID, request)
}

func TestRelayWorkStatusFailureKeepsOtherParticipantsStoppable(t *testing.T) {
	h, messages, _, _ := newAgentSessionTestHandler(t, nil, &fakeSessionEngine{}, "")
	workerA, _, err := messages.EnsureAgentUser(im.EnsureAgentUserRequest{ID: "user-worker-a", Name: "Worker A", Role: "worker", SkipDirectRoom: true})
	if err != nil {
		t.Fatal(err)
	}
	workerB, _, err := messages.EnsureAgentUser(im.EnsureAgentUserRequest{ID: "user-worker-b", Name: "Worker B", Role: "worker", SkipDirectRoom: true})
	if err != nil {
		t.Fatal(err)
	}
	participants := participant.NewService(participant.NewMemoryStore([]apitypes.Participant{
		{
			ID: "pt-worker", Channel: participant.ChannelCSGClaw, Type: participant.TypeAgent,
			ChannelUserRef: workerA.ID, LifecycleStatus: participant.LifecycleStatusActive,
		},
		{
			ID: "pt-second", Channel: participant.ChannelCSGClaw, Type: participant.TypeAgent,
			ChannelUserRef: workerB.ID, LifecycleStatus: participant.LifecycleStatusActive,
		},
	}))
	bus := worklease.NewBus()
	controlBus := worklease.NewControlBus()
	registry := worklease.NewRegistry(participants, messages, bus, worklease.WithControlBus(controlBus))
	wrapped := &failingRelayStatusRegistry{Registry: registry, failParticipantID: "pt-second"}
	h.SetParticipantWorkService(wrapped, bus, controlBus)
	room, err := messages.CreateRoom(im.CreateRoomRequest{
		CreatorID: im.AdminUserID, MemberIDs: []string{workerA.ID, workerB.ID}, Title: "relay isolation",
	})
	if err != nil {
		t.Fatal(err)
	}
	input := agentSessionInput{relayRoom: &room, relayParticipantIDs: []string{"pt-worker", "pt-second"}}
	finish := h.reportRelayWork(context.Background(), agentSessionTurn{agentID: "agent-alpha"}, input, "request-relay-isolation")
	active := registry.ActiveWork(room.ID)
	if len(active) != 1 || active[0].ParticipantID != "pt-worker" {
		t.Fatalf("active Relay leases = %+v, want only pt-worker after pt-second status failure", active)
	}
	if got := registry.ActiveCount(room.ID, "pt-second"); got != 0 {
		t.Fatalf("failed participant active leases = %d, want 0", got)
	}
	finish(false)
	if active := registry.ActiveWork(room.ID); len(active) != 0 {
		t.Fatalf("active Relay leases after finish = %+v, want none", active)
	}
}

func TestRelaySessionRotatesLeaseAfterRenewMissAndKeepsStopBound(t *testing.T) {
	previousRenewEvery := relayWorkRenewEvery
	relayWorkRenewEvery = 5 * time.Millisecond
	t.Cleanup(func() { relayWorkRenewEvery = previousRenewEvery })

	engine := &fakeSessionEngine{run: func(ctx context.Context, _ string, _ agentengine.TurnRequest, _ agentengine.EventSink) agentengine.TurnResult {
		select {
		case <-ctx.Done():
			return agentengine.TurnResult{Status: agentengine.TurnCanceled, Dispatched: true}
		case <-time.After(4 * time.Second):
			return agentengine.TurnResult{Status: agentengine.TurnSucceeded, Output: "Stop was not delivered"}
		}
	}}
	h, messages, _, _ := newAgentSessionTestHandler(t, []agent.Agent{sessionCodexAgent("agent-alpha", "Alpha")}, engine, "")
	user, _, err := messages.EnsureAgentUser(im.EnsureAgentUserRequest{ID: "agent-alpha", Name: "Alpha", Role: "worker", SkipDirectRoom: true})
	if err != nil {
		t.Fatal(err)
	}
	participants := participant.NewService(participant.NewMemoryStore([]apitypes.Participant{{
		ID: "pt-alpha", AgentID: "agent-alpha", Channel: participant.ChannelCSGClaw, Type: participant.TypeAgent,
		ChannelUserRef: user.ID, LifecycleStatus: participant.LifecycleStatusActive,
	}}))
	h.SetParticipantService(participants)
	bus := worklease.NewBus()
	events, unsubscribe := bus.Subscribe()
	defer unsubscribe()
	controlBus := worklease.NewControlBus()
	var clockMu sync.Mutex
	now := time.Now().UTC()
	clock := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	registry := worklease.NewRegistry(participants, messages, bus, worklease.WithControlBus(controlBus), worklease.WithClock(clock))
	h.SetParticipantWorkService(registry, bus, controlBus)
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		done <- performAgentSessionRequest(t, h, "agent-alpha", "relay-rotate-test", map[string]any{
			"input": "remote input", "relay_turn": map[string]string{"response_id": "resp_rotate", "execution_mode": "standard"},
		})
	}()
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for {
		select {
		case event := <-events:
			if event.Work.Reason != apitypes.ParticipantWorkReasonStatusUpdated || event.Work.State != apitypes.ParticipantWorkStateWorking {
				continue
			}
			firstLease := event.Work.LeaseID
			clockMu.Lock()
			now = now.Add(16 * time.Second)
			expiredAt := now
			clockMu.Unlock()
			registry.Sweep(expiredAt)
			clockMu.Lock()
			now = now.Add(worklease.ExpiredLeaseRetention + time.Second)
			cleanupAt := now
			clockMu.Unlock()
			registry.Sweep(cleanupAt)

			var rotated apitypes.ParticipantWorkUpdate
		waitingRotated:
			for {
				select {
				case next := <-events:
					if next.Work.LeaseID != firstLease &&
						next.Work.State == apitypes.ParticipantWorkStateWorking &&
						next.Work.Reason == apitypes.ParticipantWorkReasonStarted {
						rotated = next.Work
						break waitingRotated
					}
				case <-timer.C:
					t.Fatal("missing rotated Relay work lease")
				}
			}
			response, err := registry.RequestStop(t.Context(), rotated.ParticipantID, apitypes.ParticipantWorkStopRequest{
				RoomID: rotated.RoomID, RequestID: rotated.RequestID, LeaseID: rotated.LeaseID,
			})
			if err != nil || !response.Accepted {
				t.Fatalf("could not stop rotated Relay turn: %+v %v", response, err)
			}
			select {
			case rec := <-done:
				var result agentSessionResponse
				if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil || rec.Code != http.StatusOK || result.Status != "cancelled" {
					t.Fatalf("Rotated Relay turn did not return cancellation: %d %s", rec.Code, rec.Body)
				}
			case <-timer.C:
				t.Fatal("Rotated Relay turn failed to stop")
			}
			return
		case <-timer.C:
			t.Fatal("missing initial Relay work status")
		}
	}
}

func TestRelayTranscriptIsBroadcastWithoutParticipantDispatchOrReplay(t *testing.T) {
	user := im.User{ID: im.AdminUserID, Name: "Admin"}
	worker := im.User{ID: "manager", Name: "Manager"}
	ordinary := im.Message{
		ID: "msg-local", SenderID: user.ID, Content: "local input", CreatedAt: time.Now(),
		ClientMessageID: "relay:local:input", RelayTranscript: new(false),
	}
	incoming := im.Message{
		ID: "msg-relay-input", SenderID: user.ID, Content: "remote input", CreatedAt: time.Now(),
		ClientMessageID: "relay:resp_legacy:input",
	}
	reply := im.Message{
		ID: "msg-relay-output", SenderID: worker.ID, Content: "remote reply", CreatedAt: time.Now(),
		ClientMessageID: "relay:resp_legacy:output",
	}
	room := im.Room{
		ID: "room-1", IsDirect: true, TaskSession: true, CreatedBy: user.ID, Description: "AgenticHub",
		ClientRequestID: "relay-" + strings.Repeat("a", 64),
		Members:         []string{user.ID, worker.ID}, Messages: []im.Message{ordinary, incoming, reply},
	}
	bridge := im.NewParticipantBridge("")
	participantEvents, closeParticipant := bridge.Subscribe(worker.ID)
	defer closeParticipant()
	uiBus := im.NewBus()
	uiEvents, closeUI := uiBus.Subscribe()
	defer closeUI()
	h := &Handler{
		im:                im.NewServiceFromBootstrap(im.Bootstrap{CurrentUserID: user.ID, Users: []im.User{user, worker}, Rooms: []im.Room{room}}),
		participantBridge: bridge, imBus: uiBus,
	}
	h.publishMessageCreated(room.ID, user.ID, incoming)
	select {
	case event := <-uiEvents:
		if event.Message == nil || event.Message.ID != incoming.ID {
			t.Fatalf("unexpected UI event: %+v", event)
		}
		h.PublishParticipantEvent(event)
	case <-time.After(time.Second):
		t.Fatal("mirror did not reach the UI bus")
	}
	select {
	case event := <-participantEvents:
		t.Fatalf("Relay input triggered a participant turn: %+v", event)
	default:
	}
	h.replayRecentParticipantMessages(worker.ID, "")
	select {
	case event := <-participantEvents:
		if event.MessageID != ordinary.ID {
			t.Fatalf("only the local message should be replayed: %+v", event)
		}
	case <-time.After(time.Second):
		t.Fatal("Relay reply suppressed replay of an unrelated local message")
	}
	select {
	case event := <-participantEvents:
		t.Fatalf("Relay transcript was replayed: %+v", event)
	default:
	}
}

func TestRelayLikeClientMessageIDDoesNotSuppressOrdinaryTaskDelivery(t *testing.T) {
	admin := im.User{ID: im.AdminUserID, Name: "Admin"}
	worker := im.User{ID: "manager", Name: "Manager"}
	message := im.Message{
		ID: "msg-local", SenderID: admin.ID, Content: "local input",
		ClientMessageID: "relay:ordinary:input", CreatedAt: time.Now(),
	}
	room := im.Room{
		ID: "room-local", IsDirect: true, TaskSession: true, CreatedBy: admin.ID,
		Members: []string{admin.ID, worker.ID}, Messages: []im.Message{message},
	}
	for _, replay := range []bool{false, true} {
		bridge := im.NewParticipantBridge("")
		events, closeEvents := bridge.Subscribe(worker.ID)
		h := &Handler{
			im: im.NewServiceFromBootstrap(im.Bootstrap{
				CurrentUserID: admin.ID, Users: []im.User{admin, worker}, Rooms: []im.Room{room},
			}),
			participantBridge: bridge,
		}
		if replay {
			h.replayRecentParticipantMessages(worker.ID, "")
		} else {
			h.PublishParticipantEvent(im.Event{
				Type: im.EventTypeMessageCreated, RoomID: room.ID, Sender: &admin, Message: &message,
			})
		}
		select {
		case event := <-events:
			if event.MessageID != message.ID {
				t.Errorf("replay=%t: unexpected event %+v", replay, event)
			}
		case <-time.After(time.Second):
			t.Errorf("replay=%t: ordinary message was not delivered", replay)
		}
		closeEvents()
	}
}

func TestRelayTranscriptSurvivesFreshExecutionSessionAfterStop(t *testing.T) {
	var conversationKeys []agentengine.ConversationKey
	engine := &fakeSessionEngine{run: func(_ context.Context, _ string, req agentengine.TurnRequest, _ agentengine.EventSink) agentengine.TurnResult {
		conversationKeys = append(conversationKeys, req.ConversationKey)
		if len(conversationKeys) == 1 {
			return agentengine.TurnResult{Status: agentengine.TurnCanceled}
		}
		return agentengine.TurnResult{Status: agentengine.TurnSucceeded, Output: "continued"}
	}}
	h, messages, _, _ := newAgentSessionTestHandler(t, []agent.Agent{sessionCodexAgent("agent-alpha", "Alpha")}, engine, "")
	if _, _, err := messages.EnsureAgentUser(im.EnsureAgentUserRequest{ID: "agent-alpha", Name: "Alpha", Role: "worker", SkipDirectRoom: true}); err != nil {
		t.Fatal(err)
	}
	var roomID string
	for i, session := range []string{"relay-initial", "relay-recovery"} {
		turn := map[string]string{
			"response_id":    []string{"resp_stopped", "resp_recovered"}[i],
			"execution_mode": "standard",
			"caller_device":  "Windows PC",
		}
		if i == 1 {
			// The legacy initial turn identified its room by execution session.
			turn["transcript_id"] = "relay-initial"
		}
		rec := performAgentSessionRequest(t, h, "agent-alpha", session, map[string]any{"input": "Weather", "relay_turn": turn})
		var result agentSessionResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil || rec.Code != http.StatusOK {
			t.Fatalf("unexpected result: %d %s", rec.Code, rec.Body)
		}
		id := result.Metadata["room_id"]
		if id == "" || roomID != "" && id != roomID {
			t.Fatalf("fresh execution forked the transcript: %q then %q", roomID, id)
		}
		roomID = id
	}
	if len(conversationKeys) != 2 || conversationKeys[0] == conversationKeys[1] {
		t.Fatalf("recovery must use fresh runtime context, got %v", conversationKeys)
	}
	room, ok := messages.Room(roomID)
	if !ok || len(room.Messages) != 4 || room.Messages[2].Metadata["relay_device"] != "Windows PC" {
		t.Fatalf("expected two inputs and one reply in the same task: %+v", room.Messages)
	}
}

func TestRelayIdentityDeviceVisibility(t *testing.T) {
	for _, tc := range []struct {
		name, uuid          string
		authenticated, want bool
	}{
		{"same account", "user-uuid", true, true},
		{"different account", "other", true, false},
		{"signed out", "user-uuid", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			restore := stubAuthStatus(func(*http.Request) (auth.Status, error) {
				return auth.Status{Authenticated: tc.authenticated, UserUUID: tc.uuid}, nil
			})
			defer restore()
			turn := agentSessionRelayTurn{CallerAccount: "user-uuid", CallerName: "alice", CallerDevice: "Work PC"}
			m := turn.originMetadata(httptest.NewRequest(http.MethodPost, "/", nil))
			if (m["relay_device"] == "Work PC") != tc.want || m["relay_account_name"] != "alice" {
				t.Fatalf("unexpected metadata: %v", m)
			}
		})
	}
}

func TestRelayStoredDeviceVisibility(t *testing.T) {
	var viewer auth.Status
	restore := stubAuthStatus(func(*http.Request) (auth.Status, error) { return viewer, nil })
	defer restore()
	stored := im.Message{ID: "old", SenderID: "u-admin", Content: "hello", Metadata: map[string]any{"relay_origin": true, "relay_account": "owner", "relay_account_name": "Alice", "relay_device": "Private Laptop"}}
	h := &Handler{im: im.NewServiceFromBootstrap(im.Bootstrap{CurrentUserID: "u-admin", Users: []im.User{{ID: "u-admin"}}, Rooms: []im.Room{{ID: "room-1", Members: []string{"u-admin"}, Messages: []im.Message{stored}}}})}
	routes := h.Routes()
	var tag string
	for _, tc := range []struct {
		name, uuid        string
		signedIn, visible bool
	}{
		{"legacy cross-account", "other", true, false},
		{"owner", "owner", true, true},
		{"signed out", "owner", false, false},
		{"signed in again", "owner", true, true},
		{"switched", "other", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			viewer = auth.Status{Authenticated: tc.signedIn, UserUUID: tc.uuid}
			for _, query := range []string{"", "&limit=10&validate=true&refresh_id=old"} {
				req := httptest.NewRequest("GET", "/api/v1/messages?room_id=room-1"+query, nil)
				if query != "" && tag != "" {
					req.Header.Set("If-None-Match", tag)
				}
				rec := httptest.NewRecorder()
				routes.ServeHTTP(rec, req)
				body := rec.Body.String()
				if rec.Code != 200 || !strings.Contains(body, "Alice") || strings.Contains(body, "Private Laptop") != tc.visible {
					t.Fatalf("unexpected response %d %s", rec.Code, body)
				}
				if query != "" {
					tag = rec.Header().Get("ETag")
					if tag == "" {
						t.Fatal("missing ETag")
					}
				}
			}
		})
	}
}

func TestRelayStoredDeviceNestedCopies(t *testing.T) {
	m := im.Message{Metadata: map[string]any{"relay_origin": true, "relay_account": "owner", "relay_device": "Private Laptop"}}
	root := im.Message{Thread: &im.ThreadSummary{LatestReply: &m}}
	event := imEventResponse{Message: &root, Thread: &im.ThreadView{Root: m, Context: []im.Message{m}, Replies: []im.Message{m}, Summary: *root.Thread}, Room: &im.Room{SidebarMessages: []im.Message{m}, Messages: []im.Message{root}}}
	hidden := relayViewer(func() string { return "other" }).event(event)
	body, err := json.Marshal(hidden)
	if err != nil || strings.Contains(string(body), "relay_device") {
		t.Fatalf("nested device: %s, %v", body, err)
	}
	if event.Thread.Context[0].Metadata["relay_device"] != "Private Laptop" || root.Thread.LatestReply.Metadata["relay_device"] != "Private Laptop" {
		t.Fatal("redaction mutated source")
	}
}
