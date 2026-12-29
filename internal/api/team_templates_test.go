package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"csgclaw/internal/agentengine"
	"csgclaw/internal/apitypes"
	"csgclaw/internal/config"
	"csgclaw/internal/im"
	"csgclaw/internal/mcp"
	"csgclaw/internal/participant"
	"csgclaw/internal/team"
	hub "csgclaw/internal/template"
)

type teamTemplateWorkspace struct {
	AgentWorkspace
	root string
}

func (w teamTemplateWorkspace) HubPublishSpec(id string, _ bool) (hub.PublishSpec, error) {
	name := strings.TrimPrefix(id, "u-")
	return hub.PublishSpec{
		Name: name, DisplayName: name, RuntimeKind: "codex",
		MCPServers:   map[string]any{"docs": mcp.RemoteServer{ID: "docs", Name: "Docs", HubURL: "https://hub.example", URL: "https://mcp.example"}.Config()},
		WorkspaceRef: hub.WorkspaceRef{Kind: hub.WorkspaceKindDir, Path: w.root},
	}, nil
}

type unavailableTeamTemplateMCPProber struct{}

func (unavailableTeamTemplateMCPProber) Probe(context.Context, string, map[string]any) (mcp.ProbeResult, error) {
	return mcp.ProbeResult{}, errors.New("MCP unavailable")
}

func TestTeamTemplateSaveAndCreate(t *testing.T) {
	controller := mustNewService(t)
	engine := agentengine.New(controller)
	sourceWorkspace := t.TempDir()
	instructions := "Follow the team's review checklist.\n"
	if err := os.WriteFile(filepath.Join(sourceWorkspace, "AGENTS.md"), []byte(instructions), 0o600); err != nil {
		t.Fatal(err)
	}
	hubSvc, err := hub.NewService(config.HubConfig{
		DefaultRegistry: "local",
		Registries:      []config.HubRegistryConfig{{Name: "local", Kind: hub.RegistryKindLocal, Path: t.TempDir(), Enabled: true}},
	}, hub.DefaultStoreFactory)
	if err != nil {
		t.Fatal(err)
	}
	store, err := team.NewStore(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	h := &Handler{
		svc: controller, agentEngine: engine, hub: hubSvc, teamSvc: team.NewService(team.WithStore(store)),
		workspace: teamTemplateWorkspace{root: sourceWorkspace},
		mcp:       mcp.NewService(mcp.WithServerProber(unavailableTeamTemplateMCPProber{})),
	}
	h.im = im.NewService()
	h.participant = participant.NewService(participant.NewMemoryStore(nil), participant.WithAgentEngine(engine), participant.WithIMService(h.im))
	source, err := h.teamSvc.CreateTeam(team.CreateTeamInput{
		Title: "Review team", Description: "Reviews changes", CollaborationGuide: "Assign checks",
		LeadAgentID: "u-manager", MemberAgentIDs: []string{"u-reviewer"},
	})
	if err != nil {
		t.Fatal(err)
	}
	post := func(path, body string) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		h.Routes().ServeHTTP(w, httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)))
		if w.Code != http.StatusCreated {
			t.Fatalf("POST %s = %d: %s", path, w.Code, w.Body.String())
		}
		return w
	}
	saved := post("/api/v1/hub/templates", `{"team_id":"`+source.ID+`","name":"review-team","include_memory":true}`)
	var template apitypes.HubTemplate
	if err := json.Unmarshal(saved.Body.Bytes(), &template); err != nil {
		t.Fatal(err)
	}
	if template.Team == nil || template.Team.CollaborationGuide != source.CollaborationGuide ||
		template.Team.LeadMemberID != "member-01" || len(template.Team.Members) != 2 {
		t.Fatalf("saved template = %+v", template.Team)
	}
	file, err := hubSvc.ReadWorkspaceFile(t.Context(), template.ID, "agents/member-02/instructions/AGENTS.md")
	if err != nil || file.Content != instructions {
		t.Fatalf("saved instructions = %q, err = %v", file.Content, err)
	}

	preview := apitypes.CreateTeamRequest{
		TemplateID: template.ID, RequestID: "create-review-team",
		ExpectedTemplateUID: template.UID, ExpectedRevision: &template.Revision, ExpectedUpdatedAt: &template.UpdatedAt,
	}
	otherRevision := template.Revision + 1
	otherTime := template.UpdatedAt.Add(time.Nanosecond)
	for _, change := range []func(*apitypes.CreateTeamRequest){
		func(req *apitypes.CreateTeamRequest) { req.ExpectedRevision = &otherRevision },
		func(req *apitypes.CreateTeamRequest) { req.ExpectedTemplateUID = "replaced" },
		func(req *apitypes.CreateTeamRequest) { req.ExpectedUpdatedAt = &otherTime },
	} {
		stale := preview
		change(&stale)
		body, err := json.Marshal(stale)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		h.Routes().ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/teams", strings.NewReader(string(body))))
		if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "team_template_changed") {
			t.Fatalf("stale preview: %d %s", w.Code, w.Body.String())
		}
	}
	if agents, err := engine.Agents().List(t.Context(), agentengine.AgentListOptions{}); err != nil || len(agents) != 0 {
		t.Fatalf("stale preview provisioned %d agents, err = %v", len(agents), err)
	}
	create := func() (apitypes.Team, []teamTemplateMemberSkippedResources) {
		t.Helper()
		body, err := json.Marshal(preview)
		if err != nil {
			t.Fatal(err)
		}
		resp := post("/api/v1/teams", string(body))
		var result struct {
			apitypes.Team
			SkippedResourcesByMember []teamTemplateMemberSkippedResources `json:"skipped_resources_by_member"`
		}
		if err := json.Unmarshal(resp.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result.Team, result.SkippedResourcesByMember
	}
	cloned, skipped := create()
	memberUsers := make([]string, 0, 2)
	for _, id := range append([]string{cloned.LeadAgentID}, cloned.MemberAgentIDs...) {
		bindings := h.participant.List(participant.ListOptions{Channel: participant.ChannelCSGClaw, AgentID: id})
		if len(bindings) != 1 {
			t.Fatalf("agent %s bindings = %+v", id, bindings)
		}
		if _, ok := h.im.User(bindings[0].ChannelUserRef); !ok {
			t.Fatalf("agent %s has no chat user", id)
		}
		memberUsers = append(memberUsers, bindings[0].ChannelUserRef)
	}
	if _, err := h.im.CreateRoom(im.CreateRoomRequest{Title: "Team chat", CreatorID: im.AdminUserID, MemberIDs: memberUsers}); err != nil {
		t.Fatalf("create team chat: %v", err)
	}
	if cloned.ID == source.ID || cloned.LeadAgentID == source.LeadAgentID || len(cloned.MemberAgentIDs) != 1 ||
		cloned.CollaborationGuide != source.CollaborationGuide {
		t.Fatalf("cloned team = %+v", cloned)
	}
	if len(skipped) != 2 || skipped[0].Resources[0].Name != "Docs" {
		t.Fatalf("skipped team resources = %+v", skipped)
	}
	// A lost response must still replay after the source template changes.
	post("/api/v1/hub/templates", `{"team_id":"`+source.ID+`","name":"review-team"}`)
	h.teamSvc = team.NewService(team.WithStore(store))
	replay, replaySkipped := create()
	if replay.ID != cloned.ID || replay.LeadAgentID != cloned.LeadAgentID {
		t.Fatalf("retry returned a new team: %+v", replay)
	}
	if len(replaySkipped) != len(skipped) || len(replaySkipped) != 2 || replaySkipped[0].MemberID != skipped[0].MemberID ||
		replaySkipped[0].MemberName != skipped[0].MemberName || len(replaySkipped[0].Resources) != len(skipped[0].Resources) ||
		replaySkipped[0].Resources[0] != skipped[0].Resources[0] {
		t.Fatalf("retry skipped team resources = %+v, initial = %+v", replaySkipped, skipped)
	}
	createdAgents, err := engine.Agents().List(t.Context(), agentengine.AgentListOptions{})
	if err != nil || len(createdAgents) != 2 {
		t.Fatalf("created agent count = %d, err = %v", len(createdAgents), err)
	}
}

func TestTeamTemplateCreationRollbackUsesAgentController(t *testing.T) {
	controller := mustNewService(t)
	engine := agentengine.New(controller)
	hubRoot := t.TempDir()
	hubSvc, err := hub.NewService(config.HubConfig{
		DefaultRegistry: "local",
		Registries:      []config.HubRegistryConfig{{Name: "local", Kind: hub.RegistryKindLocal, Path: hubRoot, Enabled: true}},
	}, hub.DefaultStoreFactory)
	if err != nil {
		t.Fatal(err)
	}
	sourceRoot := t.TempDir()
	for _, id := range []string{"member-01", "member-02"} {
		workspace := t.TempDir()
		if err := os.WriteFile(filepath.Join(workspace, "AGENTS.md"), []byte("Team member instructions\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := hub.WriteAgentTemplateSnapshot(filepath.Join(sourceRoot, "agents", id), hub.PublishSpec{
			Name: id, RuntimeKind: "codex", WorkspaceRef: hub.WorkspaceRef{Kind: hub.WorkspaceKindDir, Path: workspace},
		}); err != nil {
			t.Fatal(err)
		}
	}
	_, err = hubSvc.Publish(t.Context(), hub.PublishSpec{
		Name: "rollback-team", TemplateType: hub.TemplateTypeTeam,
		Team: &hub.TeamTemplate{
			Title: "Rollback team", LeadMemberID: "member-01",
			Members: []hub.TeamTemplateMember{
				{ID: "member-01", Name: "Lead", Role: "lead", Path: "agents/member-01"},
				{ID: "member-02", Name: "Reviewer", Role: "member", Path: "agents/member-02"},
			},
		},
		WorkspaceRef: hub.WorkspaceRef{Kind: hub.WorkspaceKindDir, Path: sourceRoot},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(hubRoot, "templates", "rollback-team", "agents", "member-02", "agent.toml")); err != nil {
		t.Fatal(err)
	}
	store, err := team.NewStore(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	h := &Handler{
		svc: controller, agentEngine: engine, hub: hubSvc,
		teamSvc: team.NewService(team.WithStore(store)),
	}
	h.im = im.NewService()
	h.participant = participant.NewService(participant.NewMemoryStore(nil), participant.WithAgentEngine(engine), participant.WithIMService(h.im))
	listCount := func() int {
		t.Helper()
		items, err := engine.Agents().List(t.Context(), agentengine.AgentListOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return len(items)
	}
	initialCount := listCount()
	checkDetailError := func() {
		t.Helper()
		response := httptest.NewRecorder()
		h.Routes().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/hub/templates/local.rollback-team", nil))
		if response.Code != http.StatusBadGateway || !strings.Contains(response.Body.String(), "team_template_detail_failed") {
			t.Fatalf("broken team detail: %d %s", response.Code, response.Body.String())
		}
	}
	checkDetailError()
	for attempt := 0; attempt < 2; attempt++ {
		response := httptest.NewRecorder()
		h.Routes().ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/api/v1/teams", strings.NewReader(
			`{"template_id":"local.rollback-team","request_id":"rollback-request"}`,
		)))
		if response.Code != http.StatusNotFound {
			t.Fatalf("attempt %d status = %d, body = %s", attempt+1, response.Code, response.Body.String())
		}
		if got := listCount(); got != initialCount {
			t.Fatalf("attempt %d left %d agents; initial count was %d", attempt+1, got, initialCount)
		}
	}
	if err := os.Rename(filepath.Join(hubRoot, "templates", "rollback-team", "agents"), filepath.Join(hubRoot, "missing-agents")); err != nil {
		t.Fatal(err)
	}
	checkDetailError()
}
