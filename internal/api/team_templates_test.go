package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"csgclaw/internal/agentengine"
	"csgclaw/internal/agentengine/enginetest"
	"csgclaw/internal/apitypes"
	"csgclaw/internal/config"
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
		WorkspaceRef: hub.WorkspaceRef{Kind: hub.WorkspaceKindDir, Path: w.root},
	}, nil
}

func TestTeamTemplateSaveAndCreate(t *testing.T) {
	controller := mustNewService(t)
	engine := enginetest.NewMemoryClient()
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
	}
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

	create := func() apitypes.Team {
		t.Helper()
		resp := post("/api/v1/teams", `{"template_id":"local.review-team","request_id":"create-review-team"}`)
		var result apitypes.Team
		if err := json.Unmarshal(resp.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	cloned := create()
	if cloned.ID == source.ID || cloned.LeadAgentID == source.LeadAgentID || len(cloned.MemberAgentIDs) != 1 ||
		cloned.CollaborationGuide != source.CollaborationGuide {
		t.Fatalf("cloned team = %+v", cloned)
	}
	h.teamSvc = team.NewService(team.WithStore(store))
	replay := create()
	if replay.ID != cloned.ID || replay.LeadAgentID != cloned.LeadAgentID {
		t.Fatalf("retry returned a new team: %+v", replay)
	}
	createdAgents, err := engine.Agents().List(t.Context(), agentengine.AgentListOptions{})
	if err != nil || len(createdAgents) != 2 {
		t.Fatalf("created agent count = %d, err = %v", len(createdAgents), err)
	}
}
