package api

import (
	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/apitypes"
	"csgclaw/internal/config"
	"csgclaw/internal/driveworkspace"
	"csgclaw/internal/im"
	"csgclaw/internal/llm"
	"csgclaw/internal/taskconfig"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

type taskRecordsFixture struct{ AgentRecords }

func (taskRecordsFixture) Agent(id string) (agent.Agent, bool) {
	return agent.Agent{ID: "agent-manager", Name: "manager", Role: agent.RoleManager}, agent.CanonicalID(id) == "agent-manager"
}

type taskModelsFixture struct{ AgentModels }

func (taskModelsFixture) ResolvedTaskProfile(_ string, cfg taskconfig.Config) (agent.AgentProfile, error) {
	return agent.AgentProfile{ModelID: cfg.ModelID}, nil
}
func (taskModelsFixture) ValidateTaskConfiguration(_ string, cfg taskconfig.Config) (taskconfig.Config, error) {
	return cfg, nil
}

func TestTaskLLMReadsRoomProfileAndRejectsOtherAgents(t *testing.T) {
	svc := im.NewServiceFromBootstrap(im.Bootstrap{Rooms: []im.Room{{ID: "own", IsDirect: true, Members: []string{"user-admin", "manager"}, Configuration: &taskconfig.Config{ModelID: "session-model"}}, {ID: "other", IsDirect: true, Members: []string{"user-admin", "unrelated"}, Configuration: &taskconfig.Config{ModelID: "other-model"}}}})
	h := &Handler{svc: taskRecordsFixture{}, im: svc, agentModels: taskModelsFixture{}, llm: llm.NewService(config.ModelConfig{}, nil), serverNoAuth: true}
	for _, test := range []struct {
		room   string
		status int
	}{{"own", 200}, {"other", 403}, {"missing", 404}} {
		rec := httptest.NewRecorder()
		h.Routes().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/agents/agent-manager/tasks/"+test.room+"/llm/v1/models", nil))
		if rec.Code != test.status {
			t.Fatalf("%s: %d %s", test.room, rec.Code, rec.Body.String())
		}
		if test.status == 200 && !strings.Contains(rec.Body.String(), "session-model") {
			t.Fatal("did not use task profile")
		}
	}
	if !h.authorizeAgentPlatformRoute(httptest.NewRequest(http.MethodPost, "/api/v1/agents/agent-manager/tasks/own/llm/responses", nil), "agent-manager") {
		t.Fatal("own task route is blocked")
	}
	if h.authorizeAgentPlatformRoute(httptest.NewRequest(http.MethodPost, "/api/v1/agents/agent-manager/tasks/other/llm/responses", nil), "agent-manager") {
		t.Fatal("another task route is permitted")
	}
}

func TestTaskConfigurationPatchRejectsRunningWork(t *testing.T) {
	svc := im.NewService()
	room, err := svc.CreateRoom(im.CreateRoomRequest{Title: "Task", CreatorID: "user-admin", MemberIDs: []string{"manager"}, IsDirect: true, TaskSession: true})
	if err != nil {
		t.Fatal(err)
	}
	h := &Handler{im: svc, participantWork: taskEntryWorkReporter{}}
	rec := httptest.NewRecorder()
	h.handleLocalRoomByID(rec, httptest.NewRequest(http.MethodPatch, "/", strings.NewReader(`{"configuration":{"model_provider_id":"codex","model_id":"new-model"}}`)), room.ID)
	if rec.Code != http.StatusConflict {
		t.Fatalf("%d: %s", rec.Code, rec.Body.String())
	}
	current, _ := svc.Room(room.ID)
	data, _ := json.Marshal(current)
	var result apitypes.Room
	_ = json.Unmarshal(data, &result)
	if result.Configuration != nil {
		t.Fatal("mutated running conversation")
	}
}

type configuredDriveRecords struct {
	taskRecordsFixture
	directory string
}

func (records configuredDriveRecords) Agent(id string) (agent.Agent, bool) {
	got, ok := records.taskRecordsFixture.Agent(id)
	got.RuntimeOptions = map[string]any{"local_workspace_dir": records.directory}
	return got, ok
}
func TestTaskConfigurationChecksInferredDriveBeforeMounting(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	dir := filepath.Join(home, "CSGDrive", "account", "project")
	h := &Handler{svc: configuredDriveRecords{directory: dir}, workspace: new(agent.WorkspaceService), agentModels: taskModelsFixture{}}
	r := httptest.NewRequest(http.MethodPost, "/api/v1/im/rooms", nil)
	r.Header.Set("X-CSGClaw-Caller-Agent", "agent-manager")
	direct := apitypes.Room{IsDirect: true, Members: []string{"agent-manager"}}
	group := apitypes.Room{Type: apitypes.RoomTypeOnDemand}
	for _, test := range []struct {
		room apitypes.Room
		cfg  *taskconfig.Config
	}{
		{direct, nil}, {direct, &taskconfig.Config{}}, {direct, &taskconfig.Config{WorkspaceDir: dir}},
		{group, &taskconfig.Config{WorkspaceDir: dir}}, {group, &taskconfig.Config{DriveID: "personal-alice"}},
	} {
		_, err := h.validateTaskConfiguration(r, test.room, test.cfg)
		if !errors.Is(err, agent.ErrDriveSelectionDenied) {
			t.Fatalf("drive selection allowed: %v", err)
		}
	}
	local := t.TempDir()
	cfg, err := h.validateTaskConfiguration(r, direct, &taskconfig.Config{WorkspaceDir: local})
	if err != nil || cfg.DriveID != "" || cfg.WorkspaceDir != local {
		t.Fatalf("local selection: %v %v", cfg, err)
	}
}

func TestScionTaskConfigurationUsesRoomWorkspace(t *testing.T) {
	signInDriveTestAccount(t)
	drive, err := driveworkspace.PersonalTaskDrive()
	if err != nil {
		t.Fatal(err)
	}
	h := &Handler{svc: configuredDriveRecords{directory: drive.Point}, workspace: new(agent.WorkspaceService), agentModels: taskModelsFixture{}}
	r := httptest.NewRequest(http.MethodPost, "http://localhost/api/v1/im/rooms", nil)
	r.RemoteAddr = "127.0.0.1:1234"
	r.Header.Set("Origin", "http://localhost")
	room := apitypes.Room{IsDirect: true, Members: []string{"agent-manager"}, ScionRepository: "acme/demo"}

	cfg, err := h.validateTaskConfiguration(r, room, &taskconfig.Config{ModelID: "model"})
	if err != nil || cfg == nil || cfg.WorkspaceDir != "" || cfg.DriveID != "" || cfg.ModelID != "model" {
		t.Fatalf("expected model selection with automatic workspace, got %+v, %v", cfg, err)
	}
	for _, selection := range []taskconfig.Config{{DriveID: drive.ID}, {WorkspaceDir: drive.Point}} {
		if _, err := h.validateTaskConfiguration(r, room, &selection); err == nil || !strings.Contains(err.Error(), "Scion tasks require a local working directory") {
			t.Fatalf("expected Scion to reject cloud workspace %+v, got %v", selection, err)
		}
	}
}

func TestTaskConfigurationScionRepository(t *testing.T) {
	h := &Handler{svc: taskRecordsFixture{}, agentModels: taskModelsFixture{}}
	r := httptest.NewRequest(http.MethodPatch, "/api/v1/im/rooms/task", nil)
	directory := t.TempDir()
	room := apitypes.Room{
		IsDirect: true, Members: []string{"agent-manager"},
		Configuration: &taskconfig.Config{WorkspaceDir: directory, ScionRepository: scionOrigin + "/owner/old"},
	}
	for _, test := range []struct {
		name, repository, want string
		group                  bool
		roomRepository         string
	}{
		{name: "switch", repository: scionOrigin + "/user/owner/new/", want: scionOrigin + "/user/owner/new"},
		{name: "clear"},
		{name: "branch path", repository: scionOrigin + "/owner/repo/-/tree/main"},
		{name: "branch query", repository: scionOrigin + "/owner/repo?branch=main"},
		{name: "other host", repository: "https://example.com/owner/repo"},
		{name: "group", repository: scionOrigin + "/owner/repo", group: true},
		{name: "room workspace", repository: scionOrigin + "/owner/repo", roomRepository: "owner/workspace"},
	} {
		t.Run(test.name, func(t *testing.T) {
			target := room
			target.IsDirect = !test.group
			target.ScionRepository = test.roomRepository
			cfg, err := h.validateTaskConfiguration(r, target, &taskconfig.Config{
				WorkspaceDir: directory, ScionRepository: test.repository,
			})
			if test.repository != "" && test.want == "" {
				if err == nil {
					t.Fatal("invalid repository configuration accepted")
				}
				return
			}
			if err != nil || cfg.ScionRepository != test.want || cfg.WorkspaceDir != directory {
				t.Fatalf("configuration = %+v, error = %v", cfg, err)
			}
		})
	}
}
