package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/im"
	"csgclaw/internal/relay"
)

func newCloudTaskTestRelay(t *testing.T, ctx context.Context, agentID string, responses http.HandlerFunc) (*relay.Manager, string) {
	t.Helper()
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/agents":
			_ = json.NewEncoder(w).Encode(relay.Publication{Agent: relay.Agent{ID: agentID}})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/agents/"+agentID:
			_ = json.NewEncoder(w).Encode(relay.Agent{ID: agentID, Status: "online", Capabilities: []string{relay.CapabilityInputFiles}})
		case strings.HasPrefix(r.URL.Path, "/v1/responses") || strings.HasPrefix(r.URL.Path, "/v1/files"):
			responses(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(remote.Close)
	manager, err := relay.NewManager(t.Context(), t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(manager.Close)
	if err := manager.Configure(remote.URL, "test-token"); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Publish(ctx, relay.PublishRequest{SourceAgentID: "local", Visibility: "public"}); err != nil {
		t.Fatal(err)
	}
	entries := manager.Catalog(ctx)
	if len(entries) != 1 {
		t.Fatalf("expected one published Relay agent, got %d", len(entries))
	}
	return manager, entries[0].ConnectionID
}

func cloudTaskTestBootstrap(room im.Room) im.Bootstrap {
	room.CreatedBy = im.AdminUserID
	room.Members = []string{im.AdminUserID, room.CloudAgent.UserID}
	return im.Bootstrap{
		CurrentUserID: im.AdminUserID,
		Users: []im.User{
			{ID: im.AdminUserID, Name: "admin", Role: "admin"},
			{ID: room.CloudAgent.UserID, Name: "cloud", Role: "cloud"},
		},
		Rooms: []im.Room{room},
	}
}

func newPersistedCloudTaskTestService(t *testing.T, path string, room im.Room) *im.Service {
	t.Helper()
	if err := im.SaveBootstrap(path, cloudTaskTestBootstrap(room)); err != nil {
		t.Fatal(err)
	}
	svc, err := im.NewServiceFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	return svc
}

func TestCloudTaskRecoversKnownResponseAfterRestart(t *testing.T) {
	var calls atomic.Int32
	var polls atomic.Int32
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	m, connectionID := newCloudTaskTestRelay(t, ctx, "agt_cloud", func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "GET" && r.URL.Path == "/v1/responses/resp_saved":
			if polls.Add(1) == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "resp_saved", "model": "agt_cloud", "status": "completed", "output": []any{map[string]any{"type": "message", "content": []any{map[string]string{"type": "output_text", "text": "recovered result"}}}}})
		case r.URL.Path == "/v1/responses":
			calls.Add(1)
			w.WriteHeader(500)
		default:
			w.WriteHeader(404)
		}
	})
	// Keep the on-disk field name literal to verify compatibility on restart.
	room := im.Room{ID: "cloud-task", Title: "Task", TaskSession: true, IsDirect: true, CloudAgent: &apitypes.CloudAgentReference{AgentID: "agt_cloud", ConnectionID: connectionID, UserID: "relay-user"}, Messages: []im.Message{{ID: "pending", SenderID: im.AdminUserID, Content: "hello", CreatedAt: time.Now().Add(-time.Hour), Metadata: map[string]any{"relay_pending_response_id": "resp_saved"}}}}
	path := filepath.Join(t.TempDir(), "state.json")
	svc := newPersistedCloudTaskTestService(t, path, room)
	h := &Handler{im: svc, relayManager: m, relayContext: ctx}
	h.startCloudTask(room.ID)
	h.startCloudTask(room.ID)
	done := make(chan struct{})
	go func() { h.cloudTaskWG.Wait(); close(done) }()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("recovery timed out")
	}
	saved, _ := svc.Room(room.ID)
	if len(saved.Messages) != 2 || saved.Messages[1].Content != "recovered result" {
		t.Fatal("recovery failed")
	}
	if _, _, pending := cloudTaskPending(saved); pending {
		t.Fatal("reply did not consume pending message")
	}
	if got := polls.Load(); got != 2 {
		t.Fatalf("expected one poll and one retry, got %d polls", got)
	}
	if calls.Load() != 0 {
		t.Fatal("reissued an already accepted operation")
	}
	reloaded, err := im.LoadBootstrap(path)
	if err != nil || len(reloaded.Rooms) != 1 || reloaded.Rooms[0].CloudAgent == nil || reloaded.Rooms[0].CloudAgent.ConnectionID != connectionID {
		t.Fatal("cloud task reference did not survive persistence")
	}
}

func TestCloudTaskRestoresAttachmentsWhenSavedResponseRequiresRetry(t *testing.T) {
	for _, code := range []string{"agent_busy", "relay_branch_unsupported"} {
		t.Run(code, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			var mu sync.Mutex
			var requests []string
			var uploadKey string
			m, connectionID := newCloudTaskTestRelay(t, ctx, "agt_cloud", func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				requests = append(requests, r.Method+" "+r.URL.Path)
				switch r.URL.Path {
				case "/v1/responses/resp_saved":
					_ = json.NewEncoder(w).Encode(relay.Response{ID: "resp_saved", Model: "agt_cloud", Status: "failed", Error: &relay.ProtocolError{Code: code}})
				case "/v1/files":
					uploadKey = r.Header.Get("Idempotency-Key")
					_ = json.NewEncoder(w).Encode(relay.File{ID: "file_saved", Status: "available"})
				case "/v1/responses":
					var req relay.CallRequest
					if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
						t.Error(err)
					}
					want := `[{"content":[{"file_id":"file_saved","type":"input_file"}],"role":"user"}]`
					if string(req.Input) != want {
						t.Errorf("retry input = %s, want %s", req.Input, want)
					}
					if code == "relay_branch_unsupported" && req.PreviousResponseID != "" {
						t.Errorf("context recovery retained parent %q", req.PreviousResponseID)
					}
					_ = json.NewEncoder(w).Encode(relay.Response{ID: "resp_retry", Model: "agt_cloud", Status: "completed"})
				default:
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			})
			room := im.Room{ID: "cloud-task", TaskSession: true, IsDirect: true, CloudAgent: &apitypes.CloudAgentReference{AgentID: "agt_cloud", ConnectionID: connectionID, UserID: "relay-user"}}
			svc := newPersistedCloudTaskTestService(t, filepath.Join(t.TempDir(), "state.json"), room)
			message, err := svc.CreateMessage(im.CreateMessageRequest{
				RoomID: room.ID, SenderID: im.AdminUserID,
				Metadata:    map[string]any{cloudTaskResponseKey: "resp_saved"},
				Attachments: []im.MessageAttachmentUpload{{Name: "input.txt", Data: []byte("original input")}},
			})
			if err != nil {
				t.Fatal(err)
			}
			h := &Handler{im: svc, relayManager: m}
			result, err := h.awaitCloudTask(ctx, room, message, "resp_previous")
			if err != nil || result.ID != "resp_retry" {
				t.Fatalf("recovery got %+v, %v", result, err)
			}
			mu.Lock()
			defer mu.Unlock()
			expectedFileKey := fmt.Sprintf("input:%x", sha256.Sum256([]byte(message.ID+"\x00"+message.Attachments[0].ID)))
			if uploadKey != expectedFileKey {
				t.Errorf("upload key = %q, want %q", uploadKey, expectedFileKey)
			}
			want := []string{"GET /v1/responses/resp_saved", "POST /v1/files", "POST /v1/responses"}
			if !slices.Equal(requests, want) {
				t.Fatalf("requests = %v, want %v", requests, want)
			}
		})
	}
}

func TestCloudTaskInvalidOutputAttachmentsPreserveReplyAndContinue(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var calls atomic.Int32
	const report = "report contents"
	m, connectionID := newCloudTaskTestRelay(t, ctx, "agt_cloud", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/v1/files/") {
			switch r.URL.Path {
			case "/v1/files/file_valid/content", "/v1/files/file_later/content":
				_, _ = w.Write([]byte(report))
			case "/v1/files/file_missing/content":
				w.WriteHeader(http.StatusNotFound)
			default:
				t.Errorf("unexpected file request: %s", r.URL.Path)
				w.WriteHeader(http.StatusNotFound)
			}
			return
		}
		if r.Method != http.MethodPost || r.URL.Path != "/v1/responses" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		call := calls.Add(1)
		content := []relay.Content{{Type: "output_text", Text: "response text"}}
		if call == 1 {
			for i := range im.MaxAttachmentsPerMessage + 1 {
				content = append(content, relay.Content{Type: "output_file", File: &relay.File{ID: fmt.Sprintf("file_%d", i), Name: "report.txt", Size: 0}})
			}
			content = append(content, relay.Content{Type: "output_file", File: &relay.File{
				ID: "file_valid", Name: "report.txt", Size: int64(len(report)), SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(report))),
			}})
		} else {
			var req relay.CallRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.PreviousResponseID != "resp_1" {
				t.Errorf("follow-up lost the session tip: %+v, %v", req, err)
			}
			for _, id := range []string{"file_valid", "file_missing", "file_later"} {
				content = append(content, relay.Content{Type: "output_file", File: &relay.File{
					ID: id, Name: id + ".txt", Size: int64(len(report)), SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(report))),
				}})
			}
		}
		_ = json.NewEncoder(w).Encode(relay.Response{
			ID: fmt.Sprintf("resp_%d", call), Model: "agt_cloud", Status: "completed",
			Output: []relay.Output{{Content: content}},
		})
	})
	room := im.Room{ID: "cloud-task", TaskSession: true, IsDirect: true, Locale: "en", CloudAgent: &apitypes.CloudAgentReference{AgentID: "agt_cloud", ConnectionID: connectionID, UserID: "relay-user"}}
	svc := newPersistedCloudTaskTestService(t, filepath.Join(t.TempDir(), "state.json"), room)
	for _, content := range []string{"generate reports", "follow up"} {
		if _, err := svc.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: im.AdminUserID, Content: content}); err != nil {
			t.Fatal(err)
		}
	}
	h := &Handler{im: svc, relayManager: m, relayContext: ctx}
	h.runCloudTask(room.ID)
	saved, _ := svc.Room(room.ID)
	if len(saved.Messages) != 4 {
		t.Fatalf("got %d messages, want two requests and two replies", len(saved.Messages))
	}
	reply := saved.Messages[2]
	want := "response text\n\n" + cloudTaskFailureText(room.Locale, "file_delivery_partial")
	if reply.Content != want || len(reply.Attachments) != 1 || reply.Metadata["relay_error_code"] != "file_delivery_partial" {
		t.Fatalf("unexpected fallback reply: %+v", reply)
	}
	followUp := saved.Messages[3]
	wantPartial := "response text\n\n" + cloudTaskFailureText(room.Locale, "file_delivery_partial")
	if followUp.Content != wantPartial || followUp.Metadata["relay_error_code"] != "file_delivery_partial" ||
		followUp.Metadata["relay_response_id"] != "resp_2" || len(followUp.Attachments) != 2 {
		t.Fatalf("follow-up attachments were not partially delivered: %+v", followUp)
	}
	for i, name := range []string{"file_valid.txt", "file_later.txt"} {
		attachment := followUp.Attachments[i]
		file, err := svc.RoomAttachmentFile(room.ID, attachment.ID)
		if err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(file.Path)
		if err != nil || attachment.Name != name || string(data) != report {
			t.Fatalf("delivered attachment %s = %q, %v", attachment.Name, data, err)
		}
	}
}

func TestCloudTaskUsesCancelledResponseAsTranscriptAnchor(t *testing.T) {
	room := im.Room{CloudAgent: &apitypes.CloudAgentReference{UserID: "cloud"}, Messages: []im.Message{
		{ID: "user-message", SenderID: im.AdminUserID, Metadata: map[string]any{cloudTaskResponseKey: "resp_cancelled"}},
		{ID: "agent-message", SenderID: "cloud", ClientMessageID: "relay-reply:user-message", Metadata: map[string]any{"relay_task_cancelled": true}},
		{ID: "next-message", SenderID: im.AdminUserID, Metadata: map[string]any{cloudTaskResponseKey: "resp_current"}},
	}}
	if got := cloudTaskTranscriptAnchor(room, "next-message"); got != "resp_cancelled" {
		t.Fatalf("transcript anchor = %q, want cancelled response", got)
	}
}

func TestCloudTaskReportsStoppedTurnToCaller(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	const roomID = "cloud-task"
	manager, connectionID := newCloudTaskTestRelay(t, ctx, "agt_cloud", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/responses" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(relay.Response{ID: "resp_stopped", Model: "agt_cloud", Status: "cancelled"})
	})
	svc := newPersistedCloudTaskTestService(t, filepath.Join(t.TempDir(), "state.json"), im.Room{
		ID: roomID, Locale: "zh",
		CloudAgent: &apitypes.CloudAgentReference{AgentID: "agt_cloud", UserID: "cloud", ConnectionID: connectionID},
		Messages: []im.Message{{
			ID: "pending", SenderID: im.AdminUserID, Content: "Continue", CreatedAt: time.Now(),
			Metadata: map[string]any{cloudTaskUnsubmittedKey: true},
		}},
	})
	h := &Handler{im: svc, relayManager: manager, relayContext: ctx}
	h.runCloudTask(roomID)
	room, _ := svc.Room(roomID)
	if len(room.Messages) != 2 {
		t.Fatalf("expected the request and stopped reply, got %+v", room.Messages)
	}
	reply := room.Messages[1]
	if reply.Content != "云端智能体已停止处理这条消息。" || reply.Metadata["relay_task_cancelled"] != true || reply.Metadata["relay_task_failed"] != nil {
		t.Fatalf("unexpected stopped reply: %+v", reply)
	}
}

func TestCloudTaskModelFailureIsActionable(t *testing.T) {
	for _, locale := range []string{"zh", "en"} {
		text := cloudTaskFailureText(locale, "model_protocol_unsupported")
		if !strings.Contains(text, "Responses") {
			t.Fatal("lost actionable model protocol diagnosis")
		}
		if text == cloudTaskFailureText(locale, "execution_failed") {
			t.Fatal("model failure rendered as generic execution failure")
		}
	}
}

func TestCloudTaskResumesAfterTemporaryWriteFailure(t *testing.T) {
	for _, phase := range []string{"checkpoint", "reply"} {
		t.Run(phase, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			const roomID = "cloud-task"
			path := filepath.Join(t.TempDir(), "state.json")
			submitted := make(chan struct{}, 2)
			var submissions atomic.Int32
			manager, connectionID := newCloudTaskTestRelay(t, ctx, "agt_cloud", func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/v1/responses" {
					http.NotFound(w, r)
					return
				}
				submissions.Add(1)
				select {
				case submitted <- struct{}{}:
				default:
				}
				_ = json.NewEncoder(w).Encode(relay.Response{ID: "resp_done", Model: "agt_cloud", Status: "completed"})
			})
			svc := newPersistedCloudTaskTestService(t, path, im.Room{
				ID:         roomID,
				CloudAgent: &apitypes.CloudAgentReference{AgentID: "agt_cloud", UserID: "cloud", ConnectionID: connectionID},
				Messages: []im.Message{{
					ID: "pending", SenderID: im.AdminUserID, Content: "Continue", CreatedAt: time.Now(),
					Metadata: map[string]any{cloudTaskUnsubmittedKey: true},
				}},
			})
			// The reply writes the room index, while the checkpoint only writes
			// the room's message log. Block the file needed for this phase.
			blockedPath := path
			if phase == "checkpoint" {
				blockedPath = filepath.Join(filepath.Dir(path), "sessions", roomID+".jsonl")
			}
			if err := os.Rename(blockedPath, blockedPath+".saved"); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(blockedPath, 0o700); err != nil {
				t.Fatal(err)
			}
			h := &Handler{im: svc, relayManager: manager, relayContext: ctx}
			h.startCloudTask(roomID)
			done := make(chan struct{})
			go func() { h.cloudTaskWG.Wait(); close(done) }()
			defer func() { cancel(); <-done }()
			if phase == "reply" {
				select {
				case <-submitted:
				case <-ctx.Done():
					t.Fatal("task did not submit before the reply write")
				}
			}
			select {
			case <-done:
				t.Fatal("worker exited on a temporary write failure")
			case <-submitted:
				t.Fatal("task submitted with a blocked checkpoint or repeated its POST")
			case <-time.After(100 * time.Millisecond):
			}
			if err := os.Remove(blockedPath); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(blockedPath+".saved", blockedPath); err != nil {
				t.Fatal(err)
			}
			select {
			case <-done:
			case <-ctx.Done():
				t.Fatal("worker did not resume after storage was restored")
			}
			room, _ := svc.Room(roomID)
			if submissions.Load() != 1 || len(room.Messages) != 2 || room.Messages[1].Metadata["relay_response_id"] != "resp_done" {
				t.Fatalf("expected one submission and its reply, got %d submissions and %d messages", submissions.Load(), len(room.Messages))
			}
		})
	}
}

func TestCloudTaskDeliversResourceFailureWithRecoveryAction(t *testing.T) {
	for _, code := range []string{"resource_not_attached", "resource_disabled", "resource_unavailable", "invalid_resource_reference"} {
		for _, locale := range []string{"zh", "en"} {
			t.Run(code+"/"+locale, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()
				manager, connection := newCloudTaskTestRelay(t, ctx, "agt_cloud", func(w http.ResponseWriter, r *http.Request) {
					_ = json.NewEncoder(w).Encode(relay.Response{ID: "resp_failed", Model: "agt_cloud", Status: "failed", Error: &relay.ProtocolError{Code: code, Message: "private-upstream-diagnostic"}})
				})
				room := im.Room{ID: "cloud-task", Locale: locale, CloudAgent: &apitypes.CloudAgentReference{AgentID: "agt_cloud", ConnectionID: connection, UserID: "cloud"},
					Messages: []im.Message{{ID: "pending", SenderID: im.AdminUserID, Content: "Search the release notes.", CreatedAt: time.Now(), Metadata: map[string]any{cloudTaskUnsubmittedKey: true}}}}
				svc := im.NewServiceFromBootstrap(cloudTaskTestBootstrap(room))
				h := &Handler{im: svc, relayManager: manager, relayContext: ctx}
				h.runCloudTask(room.ID)
				saved, _ := svc.Room(room.ID)
				if len(saved.Messages) != 2 {
					t.Fatalf("expected failure reply, got %d messages", len(saved.Messages))
				}
				reply := saved.Messages[1]
				if reply.Metadata["relay_error_code"] != code || reply.Content != cloudTaskFailureText(locale, code) || strings.Contains(reply.Content, "private-upstream-diagnostic") {
					t.Fatalf("resource recovery action was lost: %+v", reply)
				}
			})
		}
	}
}

func TestCloudTaskReportsExpiredRecoveryAsUnconfirmed(t *testing.T) {
	const roomID = "cloud-task"
	now := time.Now()
	svc := im.NewServiceFromBootstrap(cloudTaskTestBootstrap(im.Room{
		ID: roomID, Locale: "en",
		CloudAgent: &apitypes.CloudAgentReference{AgentID: "agt_cloud", UserID: "cloud"},
		Messages: []im.Message{{
			ID: "pending", SenderID: im.AdminUserID, Content: "Continue", CreatedAt: now.Add(-time.Hour),
			Metadata: map[string]any{
				cloudTaskRecoveryKey:      "Saved recovery input",
				cloudTaskRecoveryStartKey: now.Add(-11 * time.Minute).Format(time.RFC3339Nano),
			},
		}},
	}))
	h := &Handler{im: svc}
	h.runCloudTask(roomID)
	room, _ := svc.Room(roomID)
	if len(room.Messages) != 2 {
		t.Fatalf("expected an unconfirmed-result reply, got %d messages", len(room.Messages))
	}
	reply := room.Messages[1]
	if reply.Metadata["relay_error_code"] != "relay_task_result_unavailable" || !strings.Contains(reply.Content, "Check whether it completed") {
		t.Fatalf("expected an unconfirmed-result warning, got %q", reply.Content)
	}
}

func TestCloudTaskManagementGuardsPersistedPendingWork(t *testing.T) {
	h, svc, _, _ := newAgentSessionTestHandler(t, nil, &fakeSessionEngine{}, "")
	user, _, err := svc.EnsureAgentUser(im.EnsureAgentUserRequest{ID: "relay-review", Name: "CloudReview", Role: "cloud", SkipDirectRoom: true})
	if err != nil {
		t.Fatal(err)
	}
	room, err := svc.CreateRoom(im.CreateRoomRequest{Title: "Pending cloud task", Type: apitypes.RoomTypeFree, IsDirect: true, TaskSession: true, CreatorID: im.AdminUserID, MemberIDs: []string{user.ID}, CloudAgent: &apitypes.CloudAgentReference{AgentID: "agt_review", ConnectionID: "connection", UserID: user.ID}})
	if err != nil {
		t.Fatal(err)
	}
	message, err := svc.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: im.AdminUserID, Content: "Still running"})
	if err != nil {
		t.Fatal(err)
	}
	for _, operation := range []string{"delete", "archive", "clear"} {
		t.Run(operation, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			switch operation {
			case "delete":
				h.handleLocalRoomByID(recorder, httptest.NewRequest(http.MethodDelete, "/", nil), room.ID)
			case "archive":
				h.handleLocalRoomByID(recorder, httptest.NewRequest(http.MethodPatch, "/", strings.NewReader(`{"archived":true}`)), room.ID)
			case "clear":
				req := httptest.NewRequest(http.MethodDelete, "/", nil)
				req.SetPathValue("id", room.ID)
				h.handleClearRoomMessages(recorder, req)
			}
			if recorder.Code != http.StatusConflict {
				t.Fatalf("pending cloud task was not protected: %d", recorder.Code)
			}
			saved, found := svc.Room(room.ID)
			if !found || saved.Archived || len(saved.Messages) != 2 {
				t.Fatal("pending room changed")
			}
		})
	}
	if _, err = svc.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: user.ID, Content: "Done", ClientMessageID: "relay-reply:" + message.ID}); err != nil {
		t.Fatal(err)
	}
	if !h.allowRoomManagement(httptest.NewRecorder(), room.ID) {
		t.Fatal("completed task remained locked")
	}
}

func TestCloudTaskSubmissionRetriesKeepIdentity(t *testing.T) {
	var submits atomic.Int32
	var firstKey string
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	m, connection := newCloudTaskTestRelay(t, ctx, "agt_review", func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "POST" && r.URL.Path == "/v1/responses":
			if submits.Add(1) == 1 {
				firstKey = r.Header.Get("Idempotency-Key")
				w.WriteHeader(503)
				return
			}
			if firstKey == "" || r.Header.Get("Idempotency-Key") != firstKey {
				t.Error("changed submission key")
			}
			w.WriteHeader(409)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": relay.ProtocolError{Code: "response_in_progress", ResponseID: "resp_existing"}})
		case r.Method == "GET" && r.URL.Path == "/v1/responses/resp_existing":
			_ = json.NewEncoder(w).Encode(relay.Response{ID: "resp_existing", Model: "agt_review", Status: "completed"})
		default:
			w.WriteHeader(404)
		}
	})
	svc := im.NewService()
	room, err := svc.CreateRoom(im.CreateRoomRequest{Title: "Review", CreatorID: im.AdminUserID, Type: apitypes.RoomTypeFree})
	if err != nil {
		t.Fatal(err)
	}
	message, err := svc.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: im.AdminUserID, Content: "Work"})
	if err != nil {
		t.Fatal(err)
	}
	room.CloudAgent = &apitypes.CloudAgentReference{AgentID: "agt_review", ConnectionID: connection}
	h := &Handler{im: svc, relayManager: m}
	oversized, err := svc.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: im.AdminUserID, Content: strings.Repeat("x", 1<<20)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.awaitCloudTask(ctx, room, oversized, ""); !errors.Is(err, relay.ErrRequestTooLarge) || submits.Load() != 0 {
		t.Fatalf("oversized task was retried or submitted: %v", err)
	}
	response, err := h.awaitCloudTask(ctx, room, message, "")
	if err != nil || response.Status != "completed" || submits.Load() != 2 {
		t.Fatalf("retry failed: status=%s submissions=%d error=%v", response.Status, submits.Load(), err)
	}
	saved, _ := svc.Room(room.ID)
	if saved.Messages[len(saved.Messages)-2].Metadata[cloudTaskResponseKey] != "resp_existing" {
		t.Fatal("response identity was not persisted")
	}
}

func TestCloudTaskRestoresExpiredParentAfterCallerContextProbeFailure(t *testing.T) {
	const id = "agt_123456789012345678901234"
	var reconnecting atomic.Bool
	var rejectedParent atomic.Int32
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/agent/instances":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []relay.CommunityInstance{{
				ID: 1, Type: "csgclaw", Source: "external", Kind: "runtime", ContentID: id, Editable: true,
				Relay: &relay.RelayRegistration{AgentID: id},
			}}})
		case "/api/v1/relay/v1/agents/" + id:
			agent := relay.Agent{ID: id, Status: "online", CallerContextAvailable: true}
			if reconnecting.Swap(false) {
				agent.Status, agent.CallerContextAvailable = "offline", false
			}
			_ = json.NewEncoder(w).Encode(agent)
		case "/api/v1/relay/v1/responses":
			var req relay.CallRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if req.CallerContext == nil || req.CallerContext.AnchorResponseID != "resp_expired" {
				t.Errorf("missing transcript anchor: %+v", req.CallerContext)
			}
			if req.PreviousResponseID == "resp_expired" {
				rejectedParent.Add(1)
				w.WriteHeader(http.StatusNotFound)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": relay.ProtocolError{Code: "response_not_found"}})
				return
			}
			_ = json.NewEncoder(w).Encode(relay.Response{ID: "resp_restored", Model: id, Status: "completed"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer remote.Close()
	source := func() (relay.SiteCredentials, error) {
		return relay.SiteCredentials{Site: remote.URL, Token: "caller", User: "caller"}, nil
	}
	m, err := relay.NewManager(t.Context(), t.TempDir(), nil, relay.WithCommunity(relay.HubCommunity{Credentials: source}, source))
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	entries, err := m.Discover(t.Context())
	if err != nil || len(entries) != 1 {
		t.Fatalf("discover: %v, entries: %v", err, entries)
	}
	reconnecting.Store(true)
	message := im.Message{ID: "followup", SenderID: im.AdminUserID, Content: "Continue", CreatedAt: time.Now(),
		Metadata: map[string]any{cloudTaskUnsubmittedKey: true}}
	room := im.Room{ID: "room", CloudAgent: &apitypes.CloudAgentReference{AgentID: id, ConnectionID: entries[0].ConnectionID, UserID: "cloud"},
		Messages: []im.Message{
			{ID: "reply", SenderID: "cloud", Metadata: map[string]any{"relay_response_id": "resp_expired"}},
			message,
		}}
	h := &Handler{im: im.NewServiceFromBootstrap(cloudTaskTestBootstrap(room)), relayManager: m}
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	result, err := h.awaitCloudTask(ctx, room, message, "resp_expired")
	if err != nil || result.ID != "resp_restored" || rejectedParent.Load() != 1 {
		t.Fatalf("expected recovery after failed probe and expired parent, got %+v, rejected=%d, error=%v", result, rejectedParent.Load(), err)
	}
}

func TestCloudTaskRestoresLostContextInSameRoom(t *testing.T) {
	const original = "task:room:followup"
	const recovery = "task-recovery:room:followup"
	const next = "task:room:next"
	type exchange struct {
		request string // POST idempotency key or GET path
		reply   func(http.ResponseWriter)
	}
	poll := func(id string) string { return "/v1/responses/" + id }
	rotate := func(key, id string) string {
		return fmt.Sprintf("task-recovery:%x", sha256.Sum256([]byte(key+"\x00"+id)))
	}
	failure := func(status int, code, id string) func(http.ResponseWriter) {
		return func(w http.ResponseWriter) {
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": relay.ProtocolError{Code: code, ResponseID: id}})
		}
	}
	response := func(id, status, code string) func(http.ResponseWriter) {
		return func(w http.ResponseWriter) {
			result := relay.Response{ID: id, Model: "agt_cloud", Status: status}
			if code != "" {
				result.Error = &relay.ProtocolError{Code: code}
			}
			_ = json.NewEncoder(w).Encode(result)
		}
	}
	missing := failure(404, "response_not_found", "")
	offline := failure(503, "agent_offline", "")
	unauthorized := failure(401, "unauthorized", "")
	restored := response("resp_restored", "completed", "")
	rotatedOriginal := rotate(original, "resp_admitted")
	rotatedBusy := rotate(recovery, "resp_busy")
	rotatedOffline := rotate(recovery, "resp_offline")
	recoveryRejections := map[string]string{rotatedBusy: "resp_busy", rotatedOffline: "resp_offline"}
	for _, tc := range []struct {
		name, pending        string
		restore, old, legacy bool
		before, after        []exchange
		errorCode            string
	}{
		{name: "missing parent", restore: true, old: true, before: []exchange{{original, missing}}},
		{
			name: "missing checkpoint", pending: "resp_pending", restore: true, old: true,
			before: []exchange{{poll("resp_pending"), response("resp_pending", "failed", "relay_branch_unsupported")}},
			after: []exchange{
				{recovery, failure(409, "agent_busy", "")},
				{recovery, failure(409, "agent_busy", "resp_busy")},
				{poll("resp_busy"), response("resp_busy", "failed", "agent_busy")},
				{rotatedBusy, restored},
			},
		},
		{
			name: "missing submitted result", before: []exchange{
				{original, func(w http.ResponseWriter) { w.Header().Set("X-Response-Id", "resp_admitted"); missing(w) }},
				{poll("resp_admitted"), missing},
			},
		},
		{name: "missing polled result", pending: "resp_pending", before: []exchange{{poll("resp_pending"), missing}}},
		{name: "unauthorized poll", pending: "resp_pending", before: []exchange{{poll("resp_pending"), unauthorized}}},
		{name: "interrupted execution", pending: "resp_pending", before: []exchange{{poll("resp_pending"), response("resp_pending", "failed", "execution_interrupted")}}},
		{name: "execution timeout", pending: "resp_pending", before: []exchange{{poll("resp_pending"), response("resp_pending", "failed", "execution_timeout")}}},
		{name: "unconfirmed cancellation", pending: "resp_pending", before: []exchange{{poll("resp_pending"), response("resp_pending", "failed", "cancellation_unconfirmed")}}},
		{
			name: "persistent invalid poll responses", pending: "resp_pending", old: true,
			before: []exchange{
				{poll("resp_pending"), func(w http.ResponseWriter) { _, _ = fmt.Fprint(w, "{}") }},
				{poll("resp_pending"), func(w http.ResponseWriter) { _, _ = fmt.Fprint(w, "{") }},
				{poll("resp_pending"), response("resp_pending", "", "")},
			},
		},
		{name: "lost response", before: []exchange{{original, nil}, {original, offline}, {original, missing}}},
		{
			name: "recovery identity mismatch after lost response",
			before: []exchange{
				{original, missing},
				{recovery, nil},
				{recovery, response("resp_reused", "failed", "relay_invocation_identity_mismatch")},
			},
		},
		{name: "lost response before restart", before: []exchange{{original, nil}}, after: []exchange{{original, missing}}},
		{name: "unauthorized retry after lost response", before: []exchange{{original, nil}, {original, unauthorized}}},
		{name: "unauthorized retry after restart", before: []exchange{{original, nil}}, after: []exchange{{original, unauthorized}}},
		{name: "unauthorized first submission", before: []exchange{{original, unauthorized}}, errorCode: "execution_failed"},
		{name: "legacy pending message", legacy: true, before: []exchange{{original, missing}}},
		{name: "agent offline", restore: true, before: []exchange{{original, offline}, {original, missing}}},
		{
			name: "agent offline with response ID", restore: true,
			before: []exchange{
				{original, failure(503, "agent_offline", "resp_admitted")},
				{poll("resp_admitted"), response("resp_admitted", "failed", "agent_offline")},
				{rotatedOriginal, missing},
			},
		},
		{
			name: "agent unhealthy", restore: true,
			before: []exchange{{original, failure(503, "agent_unhealthy", "")}, {original, missing}},
		},
		{
			name: "lost offline response", before: []exchange{
				{original, failure(503, "agent_offline", "resp_admitted")}, {poll("resp_admitted"), missing},
			},
		},
		{
			name: "recorded recovery offline", restore: true, before: []exchange{{original, missing}},
			after: []exchange{
				{recovery, failure(503, "agent_offline", "resp_offline")},
				{poll("resp_offline"), response("resp_offline", "failed", "agent_offline")},
				{rotatedOffline, restored},
			},
		},
		{
			name: "truncated recovery response", restore: true, before: []exchange{{original, missing}},
			after: []exchange{
				{recovery, func(w http.ResponseWriter) {
					w.Header().Set("X-Response-Id", "resp_restored")
					_, _ = fmt.Fprint(w, "{")
				}},
				{poll("resp_restored"), response("resp_restored", "", "")},
				{poll("resp_restored"), restored},
			},
		},
		{
			name: "recovery response without model", restore: true, before: []exchange{{original, missing}},
			after: []exchange{
				{recovery, func(w http.ResponseWriter) {
					_ = json.NewEncoder(w).Encode(relay.Response{ID: "resp_restored", Status: "completed"})
				}},
				{poll("resp_restored"), restored},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before, after := tc.before, tc.after
			if tc.restore {
				before = append(before, exchange{recovery, nil})
				if len(after) == 0 {
					after = []exchange{{recovery, restored}}
				}
				after = append(after, exchange{next, response("resp_next", "completed", "")})
			}
			script := append(before, after...)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			path := filepath.Join(t.TempDir(), "state.json")
			var calls atomic.Int32
			var firstRecoveryInput atomic.Value
			m, connectionID := newCloudTaskTestRelay(t, ctx, "agt_cloud", func(w http.ResponseWriter, r *http.Request) {
				request := r.URL.Path
				if r.Method == http.MethodPost && request == "/v1/responses" {
					request = r.Header.Get("Idempotency-Key")
				}
				index := int(calls.Add(1)) - 1
				if index >= len(script) || script[index].request != request {
					t.Errorf("unexpected Relay request %d: %s", index, request)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				if r.Method == http.MethodPost {
					var req relay.CallRequest
					if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
						t.Error(err)
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					var input string
					_ = json.Unmarshal(req.Input, &input)
					switch request {
					case original, rotatedOriginal:
						if req.PreviousResponseID != "resp_old" || input != "Where is it?" {
							t.Errorf("unexpected continuation: parent %q, input %q", req.PreviousResponseID, input)
						}
					case next:
						if req.PreviousResponseID != "resp_restored" || input != "Future message" {
							t.Errorf("unexpected next turn: parent %q, input %q", req.PreviousResponseID, input)
						}
					default:
						if req.PreviousResponseID != "" || !strings.Contains(input, "Remember the report") ||
							!strings.Contains(input, "Saved in the project folder") || !strings.HasSuffix(input, "Where is it?") ||
							strings.Contains(input, "Failed request") || strings.Contains(input, "Future message") {
							t.Errorf("unexpected recovery input: parent %q, input %q", req.PreviousResponseID, input)
						}
						if first := firstRecoveryInput.Load(); first == nil {
							firstRecoveryInput.Store(input)
						} else if first != input {
							t.Error("recovery input changed after restart or retry")
						}
					}
					if rejectedID := recoveryRejections[request]; rejectedID != "" {
						state, err := im.LoadBootstrap(path)
						if err != nil || len(state.Rooms) != 1 {
							t.Errorf("could not read persisted recovery state: %v", err)
						} else if pending, _, found := cloudTaskPending(state.Rooms[0]); !found ||
							pending.Metadata[cloudTaskRecoveryRetryKey] != rejectedID ||
							pending.Metadata[cloudTaskResponseKey] != nil {
							t.Error("replacement recovery attempt was not saved before submission")
						}
					}
				}
				if reply := script[index].reply; reply != nil {
					reply(w)
					return
				}
				conn, _, err := w.(http.Hijacker).Hijack()
				if err != nil {
					t.Error(err)
					return
				}
				if len(after) != 0 && index+1 == len(before) {
					cancel()
				}
				_ = conn.Close()
			})
			message := im.Message{ID: "followup", SenderID: im.AdminUserID, Content: "Where is it?", CreatedAt: time.Now()}
			switch {
			case tc.pending != "":
				message.Metadata = map[string]any{cloudTaskResponseKey: tc.pending}
			case !tc.legacy:
				message.Metadata = map[string]any{cloudTaskUnsubmittedKey: true}
			}
			if tc.old {
				message.CreatedAt = time.Now().Add(-11 * time.Minute)
			}
			room := im.Room{
				ID:         "room",
				CloudAgent: &apitypes.CloudAgentReference{AgentID: "agt_cloud", ConnectionID: connectionID, UserID: "cloud"},
				Messages: []im.Message{
					{ID: "prior", SenderID: im.AdminUserID, Content: "Remember the report"},
					{ID: "failed", SenderID: im.AdminUserID, Content: "Failed request"},
					message,
					{ID: "prior-reply", SenderID: "cloud", ClientMessageID: "relay-reply:prior", Content: "Saved in the project folder", Metadata: map[string]any{"relay_response_id": "resp_old"}},
					{ID: "failed-reply", SenderID: "cloud", ClientMessageID: "relay-reply:failed", Content: "Failed", Metadata: map[string]any{"relay_task_failed": true}},
				},
			}
			if tc.restore {
				room.Messages = append(room.Messages, im.Message{ID: "next", SenderID: im.AdminUserID, Content: "Future message", CreatedAt: time.Now()})
			}
			svc := newPersistedCloudTaskTestService(t, path, room)
			h := &Handler{im: svc, relayManager: m, relayContext: ctx}
			h.runCloudTask(room.ID)
			if len(after) != 0 {
				if int(calls.Load()) != len(before) {
					t.Fatal("did not stop at the expected restart point")
				}
				reloaded, err := im.NewServiceFromPath(path)
				if err != nil {
					t.Fatal(err)
				}
				svc = reloaded
				saved, _ := svc.Room(room.ID)
				pending, _, found := cloudTaskPending(saved)
				if !found || pending.Metadata[cloudTaskUnsubmittedKey] != nil || pending.Metadata[cloudTaskResponseKey] != nil {
					t.Fatal("submission checkpoint did not survive restart")
				}
				if tc.restore && (pending.Metadata[cloudTaskRecoveryKey] == nil || pending.Metadata[cloudTaskRecoveryStartKey] == nil) {
					t.Fatal("recovery checkpoint was not saved before submission")
				}
				resumed, stop := context.WithTimeout(t.Context(), 10*time.Second)
				defer stop()
				h = &Handler{im: svc, relayManager: m, relayContext: resumed}
				h.runCloudTask(room.ID)
			}
			if int(calls.Load()) != len(script) {
				t.Fatalf("Relay requests = %d, want %d", calls.Load(), len(script))
			}
			saved, _ := svc.Room(room.ID)
			if tc.restore {
				if len(saved.Messages) != 8 || saved.Messages[6].Metadata["relay_response_id"] != "resp_restored" ||
					saved.Messages[7].Metadata["relay_response_id"] != "resp_next" {
					t.Fatal("recovered turn or its follow-up did not finish in the original room")
				}
				return
			}
			wantCode := tc.errorCode
			if wantCode == "" {
				wantCode = "relay_task_result_unavailable"
			}
			if len(saved.Messages) != 6 {
				t.Fatalf("expected one failure reply, got %d messages", len(saved.Messages))
			}
			reply := saved.Messages[5]
			if got := reply.Metadata["relay_error_code"]; got != wantCode || reply.Content != cloudTaskFailureText(saved.Locale, wantCode) {
				t.Fatalf("expected %s failure reply, got %v: %q", wantCode, got, reply.Content)
			}
		})
	}
}

func TestCloudTaskRecoveryInputSkipsOversizedTurns(t *testing.T) {
	message := im.Message{ID: "current", SenderID: im.AdminUserID, Content: "What is the project called?"}
	room := im.Room{
		CreatedBy:  im.AdminUserID,
		CloudAgent: &apitypes.CloudAgentReference{UserID: "cloud"},
		Messages: []im.Message{
			{ID: "prior", SenderID: im.AdminUserID, Content: "The project is called Oak."},
			{ID: "prior-reply", SenderID: "cloud", ClientMessageID: "relay-reply:prior", Content: "Understood.", Metadata: map[string]any{"relay_response_id": "resp_prior"}},
			{ID: "report", SenderID: im.AdminUserID, Content: "Print the detailed report."},
			{ID: "report-reply", SenderID: "cloud", ClientMessageID: "relay-reply:report", Metadata: map[string]any{"relay_response_id": "resp_report"}},
			message,
		},
	}
	for _, content := range []string{strings.Repeat("report ", 3000), strings.Repeat("<", 3000)} {
		room.Messages[3].Content = content
		input := cloudTaskRecoveryInput(room, message)
		if !strings.Contains(input, "The project is called Oak.") || !strings.Contains(input, "Understood.") ||
			strings.Contains(input, "Print the detailed report.") || !strings.HasSuffix(input, message.Content) {
			t.Fatal("recovery did not retain the earlier complete turn within the size budget")
		}
	}
}

func TestCloudTaskRecoveryInputPreservesHistoricalResources(t *testing.T) {
	for _, tc := range []struct {
		name, content string
		ref           apitypes.ResourceSnapshot
	}{
		{"connector", "Search the release notes.", apitypes.ResourceSnapshot{ResourceReference: apitypes.ResourceReference{Source: "mcp", ID: "private-search"}, Type: "connector", Name: "Private search"}},
		{"skill only", "", apitypes.ResourceSnapshot{ResourceReference: apitypes.ResourceReference{Source: "skill", ID: "review"}, Type: "skill", Name: "Review"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			selection := &apitypes.ResourceSelection{Version: 1, AgentID: "agt", Refs: []apitypes.ResourceSnapshot{tc.ref}}
			current := im.Message{ID: "current", SenderID: im.AdminUserID, Content: "Continue the previous task."}
			room := im.Room{CreatedBy: im.AdminUserID, CloudAgent: &apitypes.CloudAgentReference{UserID: "cloud"}, Messages: []im.Message{
				{ID: "prior", SenderID: im.AdminUserID, Content: tc.content, Metadata: apitypes.WithResourceSelection(nil, selection)},
				{ID: "reply", SenderID: "cloud", ClientMessageID: "relay-reply:prior", Content: "Done.", Metadata: map[string]any{"relay_response_id": "resp_prior"}},
				current,
			}}
			got := cloudTaskRecoveryInput(room, current)
			start := strings.Index(got, "\n[")
			end := strings.LastIndex(got, "]\n\nCurrent user message:")
			if start < 0 || end < start {
				t.Fatalf("missing recovery history: %q", got)
			}
			var turns []struct {
				User      string                      `json:"user"`
				Agent     string                      `json:"agent"`
				Resources *apitypes.ResourceSelection `json:"resource_selection"`
			}
			if err := json.Unmarshal([]byte(got[start+1:end+1]), &turns); err != nil {
				t.Fatal(err)
			}
			if len(turns) != 1 || turns[0].User != tc.content || turns[0].Agent != "Done." || turns[0].Resources == nil ||
				turns[0].Resources.AgentID != selection.AgentID || turns[0].Resources.Version != 1 || !slices.Equal(turns[0].Resources.Refs, selection.Refs) {
				t.Fatalf("historical selection lost: %+v", turns)
			}
			if !strings.Contains(got, "do not apply them to the current turn unless selected again") || !strings.HasSuffix(got, "Current user message:\n"+current.Content) {
				t.Fatalf("historical selections must remain background: %q", got)
			}
			// The serialized snapshot must count toward the history budget.
			selection.Refs[0].Name = strings.Repeat("x", 16<<10)
			room.Messages[0].Metadata = apitypes.WithResourceSelection(nil, selection)
			if got := cloudTaskRecoveryInput(room, current); got != current.Content {
				t.Fatalf("oversized resource turn was not skipped: %q", got)
			}
		})
	}
}

func TestCloudTaskRecoveryInputFlagsUnavailableHistoricalAttachments(t *testing.T) {
	current := im.Message{ID: "current", SenderID: im.AdminUserID, Content: "Expand the second section."}
	prior := im.Message{ID: "prior", SenderID: im.AdminUserID, Content: strings.Repeat("x", 16<<10)}
	reply := im.Message{SenderID: "cloud", ClientMessageID: "relay-reply:prior", Metadata: map[string]any{"relay_response_id": "resp_prior"}}
	room := im.Room{CreatedBy: im.AdminUserID, CloudAgent: &apitypes.CloudAgentReference{UserID: "cloud"},
		Messages: []im.Message{prior, reply, current}}
	for _, index := range []int{0, 1} {
		room.Messages[index].Attachments = []im.MessageAttachment{{Name: "report.docx"}}
		got := cloudTaskRecoveryInput(room, current)
		if !strings.Contains(got, "Attachments from earlier turns are unavailable") ||
			!strings.Contains(got, "ask the user to attach it again") || !strings.HasSuffix(got, current.Content) {
			t.Fatalf("history attachment warning missing for message %d: %q", index, got)
		}
		room.Messages[index].Attachments = nil
	}
	current.Attachments = []im.MessageAttachment{{Name: "new.docx"}}
	room.Messages[2] = current
	if got := cloudTaskRecoveryInput(room, current); got != current.Content {
		t.Fatalf("current attachments unexpectedly triggered the warning: %q", got)
	}
}

func TestCloudTaskShutdownDoesNotConsumePendingMessage(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	room := im.Room{ID: "cloud-shutdown", Title: "Pending", CreatedBy: im.AdminUserID, Members: []string{im.AdminUserID, "user-cloud"}, CloudAgent: &apitypes.CloudAgentReference{AgentID: "agt", ConnectionID: "conn", UserID: "user-cloud"}, Messages: []im.Message{{ID: "job", SenderID: im.AdminUserID, Content: "Work", CreatedAt: time.Now(), Metadata: map[string]any{cloudTaskResponseKey: "resp_pending"}}}}
	svc := im.NewServiceFromBootstrap(im.Bootstrap{Users: []im.User{{ID: im.AdminUserID, Name: "admin", Role: "admin"}, {ID: "user-cloud", Name: "cloud", Role: "cloud"}}, Rooms: []im.Room{room}})
	h := &Handler{im: svc, relayContext: ctx}
	h.runCloudTask(room.ID)
	saved, _ := svc.Room(room.ID)
	if len(saved.Messages) != 1 {
		t.Fatal("shutdown wrote a terminal failure")
	}
	if _, _, pending := cloudTaskPending(saved); !pending {
		t.Fatal("shutdown lost the recoverable request")
	}
	if h.allowRoomManagement(httptest.NewRecorder(), room.ID) {
		t.Fatal("unconfirmed work became deletable after shutdown")
	}
}

func TestCloudTaskAcceptsRegisteredCommunityAgentWithoutLocalPublication(t *testing.T) {
	const id = "agt_0123456789abcdef01234567"
	var slowLookup atomic.Bool
	var delayedLookups, submissions atomic.Int32
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/agent/instances":
			if r.URL.Query().Get("registered") != "true" {
				t.Error("missing registered discovery filter")
			}
			if slowLookup.Load() {
				delayedLookups.Add(1)
				select {
				case <-r.Context().Done():
					return
				case <-time.After(time.Second):
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{{"id": 42, "kind": "runtime", "source": "external", "type": "csgclaw", "public": true, "name": "Remote worker", "relay": map[string]string{"agent_id": id}}}, "total": 1})
		case "/api/v1/relay/v1/agents/" + id:
			_ = json.NewEncoder(w).Encode(relay.Agent{ID: id, Name: "Remote worker", Status: "online", Visibility: "public"})
		case "/api/v1/relay/v1/responses":
			submissions.Add(1)
			_ = json.NewEncoder(w).Encode(relay.Response{ID: "resp_late", Model: id, Status: "completed"})
		default:
			t.Error("unexpected cloud task discovery request")
			w.WriteHeader(404)
		}
	}))
	defer remote.Close()
	source := func() (relay.SiteCredentials, error) {
		return relay.SiteCredentials{Site: remote.URL, Token: "caller", User: "caller"}, nil
	}
	m, err := relay.NewManager(context.Background(), t.TempDir(), nil, relay.WithCommunity(relay.HubCommunity{Credentials: source}, source))
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	entries, err := m.Discover(context.Background())
	if err != nil || len(entries) != 1 {
		t.Fatalf("discovery failed: %v", err)
	}
	if len(m.Catalog(context.Background())) != 0 {
		t.Fatal("unexpected local publication")
	}
	h := &Handler{im: im.NewService(), relayManager: m}
	req := &apitypes.CreateRoomRequest{CloudAgent: &apitypes.CloudAgentReference{AgentID: id, ConnectionID: entries[0].ConnectionID}}
	if err = h.prepareCloudTask(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if req.CloudAgent.UserID == "" || !req.TaskSession || len(req.MemberIDs) != 1 {
		t.Fatal("did not prepare the remote cloud task")
	}
	t.Run("lookup cannot outlast submission window", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
		defer cancel()
		slowLookup.Store(true)
		now := time.Now()
		message := im.Message{
			ID: "pending", SenderID: im.AdminUserID, Content: "Continue", CreatedAt: now,
			Metadata: map[string]any{
				cloudTaskRecoveryKey:      "Saved recovery input",
				cloudTaskRecoveryStartKey: now.Add(-10*time.Minute + 500*time.Millisecond).Format(time.RFC3339Nano),
			},
		}
		room := im.Room{ID: "community-task", CloudAgent: req.CloudAgent, Messages: []im.Message{message}}
		svc := im.NewServiceFromBootstrap(cloudTaskTestBootstrap(room))
		h := &Handler{im: svc, relayManager: m}
		_, err := h.awaitCloudTask(ctx, room, message, "")
		if delayedLookups.Load() != 1 || submissions.Load() != 0 || !errors.Is(err, errCloudTaskResultUnavailable) {
			t.Fatalf("lookups=%d submissions=%d error=%v", delayedLookups.Load(), submissions.Load(), err)
		}
	})
}

func TestCloudAttachmentPreflightDoesNotBlockOtherRooms(t *testing.T) {
	h, svc, _, _ := newAgentSessionTestHandler(t, nil, &fakeSessionEngine{}, "")
	entered := make(chan struct{})
	var slow atomic.Bool
	release := make(chan struct{})
	defer close(release)
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/agents":
			writeJSON(w, http.StatusOK, relay.Publication{Agent: relay.Agent{ID: "agt_preflight"}})
		case r.URL.Path == "/v1/agents/agt_preflight":
			if !slow.Load() {
				writeJSON(w, http.StatusOK, relay.Agent{ID: "agt_preflight", Status: "online"})
				return
			}
			select {
			case <-entered:
			default:
				close(entered)
			}
			select {
			case <-release:
			case <-r.Context().Done():
			}
			writeJSON(w, http.StatusOK, relay.Agent{ID: "agt_preflight", Capabilities: []string{relay.CapabilityInputFiles}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer remote.Close()
	manager, err := relay.NewManager(t.Context(), t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Close()
	if err := manager.Configure(remote.URL, "token"); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Publish(t.Context(), relay.PublishRequest{SourceAgentID: "local", Visibility: "public"}); err != nil {
		t.Fatal(err)
	}
	// Keep background cloud workers stopped so this test isolates message admission.
	stopped, stop := context.WithCancel(t.Context())
	stop()
	h.relayContext, h.relayManager = stopped, manager
	user, _, err := svc.EnsureAgentUser(im.EnsureAgentUserRequest{ID: "preflight-cloud", Name: "PreflightCloud", Role: "cloud", SkipDirectRoom: true})
	if err != nil {
		t.Fatal(err)
	}
	var rooms []im.Room
	for _, name := range []string{"attachment", "text"} {
		room, err := svc.CreateRoom(im.CreateRoomRequest{Title: name, Type: apitypes.RoomTypeFree, IsDirect: true,
			TaskSession: true, CreatorID: im.AdminUserID, MemberIDs: []string{user.ID},
			CloudAgent: &apitypes.CloudAgentReference{AgentID: "agt_preflight", ConnectionID: manager.Catalog(t.Context())[0].ConnectionID, UserID: user.ID}})
		if err != nil {
			t.Fatal(err)
		}
		rooms = append(rooms, room)
	}
	send := func(roomID string, attachment bool) *httptest.ResponseRecorder {
		body := fmt.Sprintf(`{"room_id":%q,"sender_id":%q,"content":"test","client_message_id":%q}`, roomID, im.AdminUserID, roomID)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/messages", strings.NewReader(body))
		if attachment {
			var buffer bytes.Buffer
			form := multipart.NewWriter(&buffer)
			_ = form.WriteField("payload", body)
			file, _ := form.CreateFormFile("files", "input.txt")
			_, _ = file.Write([]byte("test attachment"))
			_ = form.Close()
			req = httptest.NewRequest(http.MethodPost, "/api/v1/messages", &buffer)
			req.Header.Set("Content-Type", form.FormDataContentType())
		}
		w := httptest.NewRecorder()
		h.handleCreateMessage(w, req)
		return w
	}
	slow.Store(true)
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- send(rooms[0].ID, true) }()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("preflight did not start")
	}
	textDone := make(chan *httptest.ResponseRecorder, 1)
	go func() { textDone <- send(rooms[1].ID, false) }()
	select {
	case w := <-textDone:
		if w.Code != http.StatusCreated {
			t.Fatalf("text send: %d %s", w.Code, w.Body.String())
		}
	case <-time.After(time.Second):
		t.Fatal("text send blocked behind another room's capability lookup")
	}
	// The preflight must also finish on its own bounded deadline.
	select {
	case w := <-done:
		if w.Code != http.StatusConflict {
			t.Fatalf("preflight timeout: %d %s", w.Code, w.Body.String())
		}
	case <-time.After(4 * time.Second):
		t.Fatal("preflight did not respect its deadline")
	}
}

func TestCloudAttachmentReplayAfterRestartUsesSavedFileReferences(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var submissions atomic.Int32
	manager, connectionID := newCloudTaskTestRelay(t, ctx, "agt_replay", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/responses" {
			t.Errorf("recovery attempted an upload: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		submissions.Add(1)
		var request relay.CallRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || !strings.Contains(string(request.Input), "file_saved") {
			t.Errorf("saved attachment missing: %s, %v", request.Input, err)
		}
		if r.Header.Get("Idempotency-Key") != "task:replay-room:pending" {
			t.Error("replay key changed")
		}
		writeJSON(w, http.StatusOK, relay.Response{ID: "resp_saved", Model: "agt_replay", Status: "completed"})
	})
	room := im.Room{ID: "replay-room", CloudAgent: &apitypes.CloudAgentReference{AgentID: "agt_replay", ConnectionID: connectionID, UserID: "cloud"},
		Messages: []im.Message{{ID: "pending", SenderID: im.AdminUserID, Content: "read file", CreatedAt: time.Now(),
			Attachments: []im.MessageAttachment{{ID: "local_input", Name: "input.txt"}},
			Metadata:    map[string]any{cloudTaskInputFilesKey: []relay.File{{ID: "file_saved"}}}}}}
	path := filepath.Join(t.TempDir(), "state.json")
	_ = newPersistedCloudTaskTestService(t, path, room)
	svc, err := im.NewServiceFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	saved, _ := svc.Room(room.ID)
	h := &Handler{im: svc, relayManager: manager}
	result, err := h.awaitCloudTask(ctx, saved, saved.Messages[0], "")
	if err != nil || result.ID != "resp_saved" || submissions.Load() != 1 {
		t.Fatalf("saved attachment replay = %+v, %v, submissions=%d", result, err, submissions.Load())
	}
}

func TestCloudTaskResourceSelectionSurvivesSubmissionRetry(t *testing.T) {
	var submits atomic.Int32
	var key string
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	manager, connection := newCloudTaskTestRelay(t, ctx, "agt_resources", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/v1/responses" {
			t.Errorf("resource task bypassed Relay response endpoint: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
			return
		}
		var body relay.CallRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if len(body.ResourceRefs) != 1 || body.ResourceRefs[0].ID != "review" || body.PreviousResponseID != "resp_parent" {
			t.Errorf("resource selection or parent lost: %+v", body)
		}
		if submits.Add(1) == 1 {
			key = r.Header.Get("Idempotency-Key")
			w.WriteHeader(503)
			return
		}
		if key == "" || r.Header.Get("Idempotency-Key") != key {
			t.Error("resource retry changed idempotency key")
		}
		_ = json.NewEncoder(w).Encode(relay.Response{ID: "resp_done", Model: "agt_resources", Status: "completed"})
	})
	svc := im.NewService()
	room, err := svc.CreateRoom(im.CreateRoomRequest{Title: "Resources", CreatorID: im.AdminUserID, Type: apitypes.RoomTypeFree})
	if err != nil {
		t.Fatal(err)
	}
	selection := &apitypes.ResourceSelection{Version: 1, AgentID: "agt_resources", Refs: []apitypes.ResourceSnapshot{{ResourceReference: apitypes.ResourceReference{Source: "skill", ID: "review"}, Type: "skill", Name: "Review"}}}
	message, err := svc.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: im.AdminUserID, ResourceSelection: selection, Metadata: map[string]any{cloudTaskUnsubmittedKey: true}})
	if err != nil {
		t.Fatal(err)
	}
	room.CloudAgent = &apitypes.CloudAgentReference{AgentID: "agt_resources", ConnectionID: connection}
	h := &Handler{im: svc, relayManager: manager}
	response, err := h.awaitCloudTask(ctx, room, message, "resp_parent")
	if err != nil || response.Status != "completed" || submits.Load() != 2 {
		t.Fatalf("resource retry failed: %+v %v", response, err)
	}
	saved, _ := svc.Room(room.ID)
	for _, persisted := range saved.Messages {
		if persisted.ID != message.ID {
			continue
		}
		if got := apitypes.ResourceSelectionFromMetadata(persisted.Metadata); got == nil || len(got.Refs) != 1 || got.Refs[0].ID != "review" {
			t.Fatalf("checkpoint lost resource selection: %+v", got)
		}
		return
	}
	t.Fatal("resource message missing after checkpoint")
}
