package api

import (
	"context"
	"csgclaw/internal/agenttask"
	"csgclaw/internal/im"
	"csgclaw/internal/taskcore"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"csgclaw/internal/agentengine"
	"csgclaw/internal/agentengine/enginetest"
	"csgclaw/internal/apitypes"
	"csgclaw/internal/participant"
	"csgclaw/internal/scheduledtask"
)

func TestScheduledTaskPatchCanClearValidity(t *testing.T) {
	store, err := scheduledtask.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStore() error = %v", err)
	}
	svc, err := scheduledtask.NewService(store, nil)
	if err != nil {
		t.Fatalf("NewService() error = %v", err)
	}
	h := &Handler{}
	h.SetScheduledTaskService(svc)

	createBody := `{
		"title":"Daily check",
		"agent_id":"worker",
		"prompt":"Report status.",
		"recurrence":"biweekly",
		"schedule_detail":{"weekdays":[0,2],"clock":"10:40","time_zone":"Asia/Shanghai"},
		"first_run_at":"2026-07-07T10:40:00+08:00",
		"starts_at":"2026-07-01T00:00:00+08:00",
		"expires_at":"2026-07-31T23:59:00+08:00"
	}`

	badCreateReq := httptest.NewRequest(http.MethodPost, "/api/v1/scheduled-tasks", strings.NewReader(
		strings.Replace(createBody, "2026-07-07T10:40:00+08:00", "2026-07-07T11:40:00+08:00", 1)))
	badCreateRec := httptest.NewRecorder()
	h.Routes().ServeHTTP(badCreateRec, badCreateReq)
	if badCreateRec.Code != http.StatusBadRequest || !strings.Contains(badCreateRec.Body.String(), "next_run_at does not match schedule") {
		t.Fatalf("mismatched clock create: %d %s", badCreateRec.Code, badCreateRec.Body.String())
	}

	createReq := httptest.NewRequest(http.MethodPost, "/api/v1/scheduled-tasks", strings.NewReader(createBody))
	createRec := httptest.NewRecorder()
	h.Routes().ServeHTTP(createRec, createReq)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("create status = %d, want %d: %s", createRec.Code, http.StatusCreated, createRec.Body.String())
	}
	var created apitypes.ScheduledTask
	if err := json.NewDecoder(createRec.Body).Decode(&created); err != nil {
		t.Fatalf("decode create response: %v", err)
	}
	if created.ExpiresAt == nil || created.StartsAt == nil || created.ScheduleDetail == nil ||
		len(created.ScheduleDetail.Weekdays) != 2 || created.ScheduleDetail.Weekdays[0] != 0 {
		t.Fatalf("create response lost schedule details: %+v", created)
	}

	invalidReq := httptest.NewRequest(http.MethodPatch, "/api/v1/scheduled-tasks/"+created.ID, strings.NewReader(
		`{"next_run_at":"2026-07-07T11:40:00+08:00"}`))
	invalidRec := httptest.NewRecorder()
	h.Routes().ServeHTTP(invalidRec, invalidReq)
	if invalidRec.Code != http.StatusBadRequest || !strings.Contains(invalidRec.Body.String(), "next_run_at does not match schedule") {
		t.Fatalf("mismatched clock patch: %d %s", invalidRec.Code, invalidRec.Body.String())
	}

	preserveReq := httptest.NewRequest(http.MethodPatch, "/api/v1/scheduled-tasks/"+created.ID, strings.NewReader(`{"enabled":false}`))
	preserveRec := httptest.NewRecorder()
	h.Routes().ServeHTTP(preserveRec, preserveReq)
	if preserveRec.Code != http.StatusOK {
		t.Fatalf("preserve patch status = %d, want %d: %s", preserveRec.Code, http.StatusOK, preserveRec.Body.String())
	}
	var preserved apitypes.ScheduledTask
	if err := json.NewDecoder(preserveRec.Body).Decode(&preserved); err != nil {
		t.Fatalf("decode preserve response: %v", err)
	}
	if preserved.ExpiresAt == nil || preserved.StartsAt == nil || preserved.ScheduleDetail == nil {
		t.Fatalf("metadata patch lost schedule details: %+v", preserved)
	}

	clearReq := httptest.NewRequest(http.MethodPatch, "/api/v1/scheduled-tasks/"+created.ID, strings.NewReader(`{"starts_at":null,"expires_at":null}`))
	clearRec := httptest.NewRecorder()
	h.Routes().ServeHTTP(clearRec, clearReq)
	if clearRec.Code != http.StatusOK {
		t.Fatalf("clear patch status = %d, want %d: %s", clearRec.Code, http.StatusOK, clearRec.Body.String())
	}
	var cleared apitypes.ScheduledTask
	if err := json.NewDecoder(clearRec.Body).Decode(&cleared); err != nil {
		t.Fatalf("decode clear response: %v", err)
	}
	if cleared.ExpiresAt != nil || cleared.StartsAt != nil || cleared.ScheduleDetail == nil {
		t.Fatalf("validity patch did not clear both bounds and preserve recurrence: %+v", cleared)
	}
}

func TestScheduledTaskRunsUseSeparateConversations(t *testing.T) {
	for _, existingCollaboration := range []bool{false, true} {
		t.Run(fmt.Sprintf("existing_collaboration=%t", existingCollaboration), func(t *testing.T) {
			bootstrap := im.Bootstrap{CurrentUserID: im.AdminUserID, Users: []im.User{
				{ID: im.AdminUserID, Name: "admin", Role: "admin"},
				{ID: "user-dev", Name: "dev", Role: "worker"},
			}}
			if existingCollaboration {
				bootstrap.Rooms = []im.Room{{ID: "collaboration", Title: "Shared work", Type: apitypes.RoomTypeOnDemand,
					Members: []string{im.AdminUserID, "user-dev"}}}
			}
			imSvc := im.NewServiceFromBootstrap(bootstrap)
			_, unusedRoom, err := imSvc.EnsureAgentUser(im.EnsureAgentUserRequest{ID: "agent-unused", Name: "unused"})
			if err != nil {
				t.Fatal(err)
			}
			core := taskcore.NewService()
			tasks := agenttask.NewService(core, imSvc, nil, nil)
			store, err := scheduledtask.NewStore(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			now := time.Now()
			svc, err := scheduledtask.NewService(store, tasks, scheduledtask.WithNowFunc(func() time.Time { return now }))
			if err != nil {
				t.Fatal(err)
			}
			firstRunAt := now.Add(time.Hour)
			schedule, err := svc.Create(scheduledtask.CreateInput{Title: "Check build", AgentID: "agent-dev",
				Prompt: "Report build status", Recurrence: "daily", FirstRunAt: firstRunAt, Enabled: true})
			if err != nil {
				t.Fatal(err)
			}
			h := &Handler{im: imSvc, agentTaskSvc: tasks, scheduledTaskSvc: svc}
			runNow := func() string {
				t.Helper()
				rec := httptest.NewRecorder()
				h.Routes().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/scheduled-tasks/"+schedule.ID+"/run-now", nil))
				if rec.Code != http.StatusCreated {
					t.Fatalf("run: %d %s", rec.Code, rec.Body.String())
				}
				var run apitypes.ScheduledTaskRun
				if err := json.Unmarshal(rec.Body.Bytes(), &run); err != nil {
					t.Fatal(err)
				}
				if run.Status != scheduledtask.StatusTriggered {
					t.Fatalf("run = %+v, want triggered", run)
				}
				return run.TaskID
			}
			assertVisible := func(roomID string) {
				t.Helper()
				rec := httptest.NewRecorder()
				h.listTaskConversations(rec, httptest.NewRequest(http.MethodGet, "/api/v1/conversations", nil))
				if rec.Code != http.StatusOK {
					t.Fatalf("conversations: %d %s", rec.Code, rec.Body.String())
				}
				var page taskConversationPage
				if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
					t.Fatal(err)
				}
				found := false
				for _, listed := range page.Rooms {
					if listed.ID == unusedRoom.ID {
						t.Fatal("unused bootstrap DM appeared in task history")
					}
					if listed.ID == roomID {
						found = true
					}
				}
				if !found {
					t.Fatalf("scheduled task room %q is missing from task history", roomID)
				}
			}
			seenRooms := make(map[string]bool)
			completeRun := func(taskID string) string {
				t.Helper()
				generated, ok := core.Get(taskID)
				if !ok {
					t.Fatalf("missing generated task %q", taskID)
				}
				room, ok := imSvc.Room(generated.RoomID)
				if !ok || !room.IsDirect || !room.TaskSession || room.Archived || room.Title != schedule.Title || seenRooms[room.ID] {
					t.Fatalf("task %q must use a new direct task conversation, got %+v", taskID, room)
				}
				seenRooms[room.ID] = true
				if len(room.Messages) != 2 || room.Messages[1].Event == nil ||
					room.Messages[1].Event.Key != "task_assigned" || !strings.Contains(room.Messages[1].Content, taskID) {
					t.Fatalf("room %q must contain this run's assignment, got %+v", room.ID, room.Messages)
				}
				assertVisible(room.ID)
				if _, err := tasks.Claim(agenttask.ClaimInput{TaskID: taskID, ParticipantID: "pt-dev"}); err != nil {
					t.Fatal(err)
				}
				if _, err := tasks.Update(agenttask.UpdateInput{TaskID: taskID, ActorID: "pt-dev", Status: taskcore.StatusCompleted, Result: "Build passed"}); err != nil {
					t.Fatal(err)
				}
				return room.ID
			}

			firstRoom := completeRun(runNow())
			now = firstRunAt
			runs := svc.TriggerDue(context.Background())
			if len(runs) != 1 || runs[0].Status != scheduledtask.StatusTriggered {
				t.Fatalf("automatic runs = %+v, want one triggered run", runs)
			}
			secondRoom := completeRun(runs[0].TaskID)
			assertVisible(firstRoom)

			if _, err := imSvc.UpdateRoom(secondRoom, im.UpdateRoomRequest{Archived: new(true)}); err != nil {
				t.Fatal(err)
			}
			now = now.Add(time.Minute)
			thirdRoom := completeRun(runNow())
			if archived, ok := imSvc.Room(secondRoom); !ok || !archived.Archived || len(archived.Messages) != 2 {
				t.Fatalf("archived run was changed: %+v", archived)
			}

			if err := imSvc.DeleteRoom(thirdRoom); err != nil {
				t.Fatal(err)
			}
			now = now.Add(time.Minute)
			completeRun(runNow())
			if _, ok := imSvc.Room(thirdRoom); ok {
				t.Fatalf("deleted room %q was recreated", thirdRoom)
			}
			if existingCollaboration {
				collaboration, _ := imSvc.Room("collaboration")
				if len(collaboration.Messages) != 0 || collaboration.IsDirect {
					t.Fatalf("scheduled task altered the collaboration room: %+v", collaboration)
				}
			}
		})
	}
}

func TestScheduledTasksReturnAgentName(t *testing.T) {
	store, err := scheduledtask.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStore() error = %v", err)
	}
	svc, err := scheduledtask.NewService(store, nil)
	if err != nil {
		t.Fatalf("NewService() error = %v", err)
	}
	participantSvc := participant.NewService(participant.NewMemoryStore([]apitypes.Participant{{
		ID:      "pt-gitlab",
		Channel: participant.ChannelCSGClaw,
		Type:    participant.TypeAgent,
		Name:    "gitlab",
		AgentID: "agent-acwxvj",
	}}))
	h := &Handler{participant: participantSvc}
	h.SetScheduledTaskService(svc)

	createReq := httptest.NewRequest(http.MethodPost, "/api/v1/scheduled-tasks", strings.NewReader(`{
		"title":"Daily check",
		"agent_id":"agent-acwxvj",
		"prompt":"Report status.",
		"recurrence":"daily",
		"first_run_at":"2026-07-07T10:40:00+08:00"
	}`))
	createRec := httptest.NewRecorder()
	h.Routes().ServeHTTP(createRec, createReq)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("create status = %d, want %d: %s", createRec.Code, http.StatusCreated, createRec.Body.String())
	}
	var created apitypes.ScheduledTask
	if err := json.NewDecoder(createRec.Body).Decode(&created); err != nil {
		t.Fatalf("decode create response: %v", err)
	}
	if created.AgentName != "gitlab" {
		t.Fatalf("created AgentName = %q, want gitlab", created.AgentName)
	}

	listReq := httptest.NewRequest(http.MethodGet, "/api/v1/scheduled-tasks", nil)
	listRec := httptest.NewRecorder()
	h.Routes().ServeHTTP(listRec, listReq)
	if listRec.Code != http.StatusOK {
		t.Fatalf("list status = %d, want %d: %s", listRec.Code, http.StatusOK, listRec.Body.String())
	}
	var listed []apitypes.ScheduledTask
	if err := json.NewDecoder(listRec.Body).Decode(&listed); err != nil {
		t.Fatalf("decode list response: %v", err)
	}
	if len(listed) != 1 || listed[0].AgentName != "gitlab" {
		t.Fatalf("listed tasks = %+v, want agent_name gitlab", listed)
	}
}

func TestManagerScheduleTriggersAtDueTimeAndCanComplete(t *testing.T) {
	now := time.Date(2026, 11, 2, 1, 59, 0, 0, time.UTC)
	store, err := scheduledtask.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	core := taskcore.NewService()
	imSvc := im.NewService()
	tasks := agenttask.NewService(core, imSvc, nil, nil)
	svc, err := scheduledtask.NewService(store, tasks, scheduledtask.WithNowFunc(func() time.Time { return now }))
	if err != nil {
		t.Fatal(err)
	}
	h := &Handler{im: imSvc, agentTaskSvc: tasks, scheduledTaskSvc: svc}
	request := httptest.NewRequest(http.MethodPost, "/api/v1/scheduled-tasks", strings.NewReader(`{"title":"Weekly review","agent_id":"u-manager","prompt":"Summarize last week","recurrence":"weekly","first_run_at":"2026-11-02T10:00:00+08:00"}`))
	rec := httptest.NewRecorder()
	h.Routes().ServeHTTP(rec, request)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create %d %s", rec.Code, rec.Body.String())
	}
	var created apitypes.ScheduledTask
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.AgentID != "agent-manager" {
		t.Fatalf("created=%+v", created)
	}
	if runs := svc.TriggerDue(context.Background()); len(runs) != 0 {
		t.Fatalf("triggered early: %+v", runs)
	}
	now = now.Add(time.Minute)
	runs := svc.TriggerDue(context.Background())
	if len(runs) != 1 || runs[0].Status != scheduledtask.StatusTriggered {
		t.Fatalf("runs=%+v", runs)
	}
	generated, ok := core.Get(runs[0].TaskID)
	if !ok || generated.AssignedTo != "pt-manager" || generated.Body != "Summarize last week" {
		t.Fatalf("task=%+v", generated)
	}
	if _, err := tasks.Claim(agenttask.ClaimInput{TaskID: generated.ID, ParticipantID: "pt-manager"}); err != nil {
		t.Fatal(err)
	}
	if _, err := tasks.Update(agenttask.UpdateInput{TaskID: generated.ID, ActorID: "pt-manager", Status: taskcore.StatusCompleted, Result: "Done"}); err != nil {
		t.Fatal(err)
	}
	next := svc.List()[0]
	if !next.NextRunAt.Equal(now.AddDate(0, 0, 7)) || !next.Enabled {
		t.Fatalf("next=%+v", next)
	}
	if again := svc.TriggerDue(context.Background()); len(again) != 0 {
		t.Fatalf("duplicate trigger=%+v", again)
	}
}

func TestScheduledTaskContextListsRealExecutorsWithoutCredentials(t *testing.T) {
	store, err := scheduledtask.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	svc, err := scheduledtask.NewService(store, nil)
	if err != nil {
		t.Fatal(err)
	}
	engine := enginetest.NewMemoryClient(agentengine.Agent{ID: "agent-manager", Spec: agentengine.AgentSpec{Name: "Manager", Role: agentengine.AgentRoleManager, Model: agentengine.ModelSpec{APIKey: "test-secret-must-not-leak", BaseURL: "https://private-model.invalid"}}})
	h := &Handler{scheduledTaskSvc: svc, agentEngine: engine}
	rec := httptest.NewRecorder()
	h.Routes().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/scheduled-tasks/context", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("context=%d %s", rec.Code, rec.Body.String())
	}
	var got struct {
		Now         time.Time `json:"now"`
		TimeZone    string    `json:"time_zone"`
		Recurrences []string  `json:"recurrences"`
		Agents      []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
			Role string `json:"role"`
		} `json:"agents"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	wantRecurrences := []string{"interval", "once", "daily", "weekly", "biweekly", "monthly", "yearly"}
	if got.Now.IsZero() || got.TimeZone == "Local" || !slices.Equal(got.Recurrences, wantRecurrences) || len(got.Agents) != 1 || got.Agents[0].ID != "agent-manager" || got.Agents[0].Role != "manager" {
		t.Fatalf("context=%+v", got)
	}
	if got.TimeZone != "" {
		location, err := time.LoadLocation(got.TimeZone)
		if err != nil {
			t.Fatal(err)
		}
		_, gotOffset := got.Now.Zone()
		_, namedOffset := got.Now.In(location).Zone()
		if gotOffset != namedOffset {
			t.Fatalf("context clock offset %d does not match zone %q (%d)", gotOffset, got.TimeZone, namedOffset)
		}
	}
	if strings.Contains(rec.Body.String(), "test-secret") || strings.Contains(rec.Body.String(), "private-model") {
		t.Fatal("scheduling context leaked model configuration")
	}
	if len(svc.List()) != 0 {
		t.Fatal("context mutated schedules")
	}
}
