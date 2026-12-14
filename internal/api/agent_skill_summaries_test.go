package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"csgclaw/internal/agentengine"
	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/agentengine/enginetest"
	"csgclaw/internal/apitypes"
	"csgclaw/internal/auth"
	"csgclaw/internal/im"
	"csgclaw/internal/participant"
	"csgclaw/internal/runtimecatalog"
	skillinstall "csgclaw/internal/skill/installstate"
	skilllocal "csgclaw/internal/skill/local"
	webui "csgclaw/web"
)

// Opt-in full Profile-page verification using real HTTP/Engine metadata reads.
func TestSkillSummariesBrowserFixture(t *testing.T) {
	ready := os.Getenv("CSGCLAW_SKILLS_E2E_READY_FILE")
	if ready == "" {
		t.Skip("set CSGCLAW_SKILLS_E2E_READY_FILE for headless Profile verification")
	}
	t.Cleanup(stubAuthStatus(func(*http.Request) (auth.Status, error) { return auth.Status{}, nil }))
	item := completeWorkerAgent("agent-skills", "Skills Verification")
	item.RuntimeKind = agent.RuntimeKindCodex
	item.MCPServers = map[string]any{"search": map[string]any{"url": "https://example.com/mcp"}}
	for i := 0; i < 30; i++ {
		item.MCPServers[fmt.Sprintf("server-%03d", i)] = map[string]any{"url": "https://example.com/mcp"}
	}
	controller := mustNewSeededServiceWithOptions(t, []agent.Agent{item}, agent.WithRuntime(&resourceEnablementRuntime{snapshotMCPServersRuntime: snapshotMCPServersRuntime{fakeCompatRuntime: fakeCompatRuntime{kind: agent.RuntimeKindCodex}}}))
	layout, err := controller.AgentLayout(item.ID)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 300; i++ {
		dir := filepath.Join(layout.SkillsRoot, fmt.Sprintf("skill-%03d", i))
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(fmt.Sprintf("---\ndescription: Batch description %03d\n---\n# Body loaded only on demand\n", i)), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for name, record := range map[string]skillinstall.Record{
		"skill-000": {Source: skillinstall.SourceMarket, Version: "v1.2.3"},
		"skill-001": {Source: skillinstall.SourceLocal, Version: "2.4.0"},
		"skill-002": {Source: skillinstall.SourceBuiltin, Version: strings.Repeat("a", 64)},
	} {
		if err := skillinstall.Update(layout.SkillsRoot, name, &record, nil); err != nil {
			t.Fatal(err)
		}
	}

	globalRoot, err := skilllocal.SkillsRoot()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"skill-000", "global-only"} {
		if err := os.MkdirAll(filepath.Join(globalRoot, name), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(globalRoot, name, "SKILL.md"), []byte("---\ndescription: Global library copy\nversion: 9.9.9\n---\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := skillinstall.Update(globalRoot, name, &skillinstall.Record{Source: skillinstall.SourceMarket, Version: "9.9.9"}, nil); err != nil {
			t.Fatal(err)
		}
	}
	engine := agentengine.New(controller)
	h := NewHandlerWithAuth(AgentServices{Records: controller, Workspace: controller.Workspace(), Models: controller.Models(), Runtime: controller}, engine, im.NewServiceFromBootstrap(im.Bootstrap{CurrentUserID: "user-admin", Users: []im.User{{ID: "user-admin", Name: "admin", Role: "admin"}, {ID: "agent-skills", Name: "Skills Verification", Role: "worker"}}, Rooms: []im.Room{{ID: "room-skills", Title: "Skills Verification", IsDirect: true, Members: []string{"user-admin", "agent-skills"}, Messages: []im.Message{}}}}), nil, nil, nil, nil, "", true)
	h.SetParticipantService(participant.NewService(participant.NewMemoryStore([]apitypes.Participant{{ID: "pt-skills", Channel: "csgclaw", Type: participant.TypeAgent, AgentID: item.ID, Name: "Skills Verification", ChannelUserRef: "agent-skills", ChannelUserKind: participant.ChannelUserKindLocalUserID}}), participant.WithAgentEngine(engine)))
	h.SetAgentRuntimeService(runtimecatalog.NewService())
	router := h.Routes()
	finished := make(chan struct{})
	router.Post("/__e2e/finish", func(w http.ResponseWriter, _ *http.Request) { close(finished); w.WriteHeader(204) })
	router.Handle("/*", webui.Handler())
	server := httptest.NewServer(router)
	defer server.Close()
	data, _ := json.Marshal(map[string]string{"url": server.URL})
	if err := os.WriteFile(ready, data, 0600); err != nil {
		t.Fatal(err)
	}
	select {
	case <-finished:
	case <-time.After(5 * time.Minute):
		t.Fatal("browser verification timed out")
	}
}

func TestAgentSkillSummariesThroughEngineHTTP(t *testing.T) {
	for _, kind := range []string{agent.RuntimeKindCodex, agent.RuntimeKindDSH, agent.RuntimeKindCodex} {
		t.Run(kind, func(t *testing.T) {
			item := completeWorkerAgent("agent-skills", "skills")
			item.RuntimeKind = kind
			controller := mustNewSeededServiceWithOptions(t, []agent.Agent{item}, agent.WithRuntime(fakeCompatRuntime{kind: kind}))
			layout, err := controller.AgentLayout(item.ID)
			if err != nil {
				t.Fatal(err)
			}
			for i := 0; i < 1000; i++ {
				dir := filepath.Join(layout.SkillsRoot, fmt.Sprintf("skill-%04d", i))
				if err := os.MkdirAll(dir, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(fmt.Sprintf("---\ndescription: Skill %d\n---\nprivate-body-marker", i)), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if err := skillinstall.Update(layout.SkillsRoot, "skill-0007", &skillinstall.Record{Source: skillinstall.SourceMarket, Version: "v1.2.3"}, nil); err != nil {
				t.Fatal(err)
			}
			engine := agentengine.New(controller)
			// This endpoint needs only the Engine, not API-owned Runtime paths.
			h := NewHandler(AgentServices{}, engine, nil, nil, nil, nil, nil)
			w := httptest.NewRecorder()
			h.Routes().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/agents/agent-skills/skill-summaries", nil))
			if w.Code != http.StatusOK {
				t.Fatalf("HTTP %d %s", w.Code, w.Body)
			}
			var items []agentengine.SkillSummary
			if err := json.Unmarshal(w.Body.Bytes(), &items); err != nil {
				t.Fatal(err)
			}
			if len(items) != 1000 || items[0].Name != "skill-0000" || items[999].Description != "Skill 999" {
				t.Fatalf("unexpected summaries: count=%d", len(items))
			}
			if items[0].Source != skillinstall.SourceUnknown || items[7].Source != skillinstall.SourceMarket || items[7].Version != "v1.2.3" {
				t.Fatalf("skill origins = %+v %+v", items[0], items[7])
			}
			if strings.Contains(w.Body.String(), "private-body-marker") || strings.Contains(w.Body.String(), layout.SkillsRoot) {
				t.Fatal("summary leaked body or Runtime path")
			}
			paged := httptest.NewRecorder()
			h.Routes().ServeHTTP(paged, httptest.NewRequest(http.MethodGet, "/api/v1/agents/agent-skills/skill-summaries?pagination=page&page=2&per=7", nil))
			var page resourcePage[agentengine.SkillSummary]
			if err := json.Unmarshal(paged.Body.Bytes(), &page); err != nil || paged.Code != http.StatusOK || len(page.Items) != 7 || page.Total != 1000 || page.Items[0].Name != "skill-0007" || page.Items[0].Source != skillinstall.SourceMarket || page.Items[0].Version != "v1.2.3" || paged.Header().Get("ETag") == "" {
				t.Fatalf("unexpected paged summaries: %d %s %v", paged.Code, paged.Body, err)
			}
			searched := httptest.NewRecorder()
			h.Routes().ServeHTTP(searched, httptest.NewRequest(http.MethodGet, "/api/v1/agents/agent-skills/skill-summaries?pagination=cursor&enabled=true&search=sk999&limit=20", nil))
			var batch resourcePage[agentengine.SkillSummary]
			if err := json.Unmarshal(searched.Body.Bytes(), &batch); err != nil || searched.Code != http.StatusOK || len(batch.Items) != 1 || batch.Items[0].Name != "skill-0999" || !batch.Items[0].Enabled || batch.HasMore {
				t.Fatalf("unexpected searched summaries: %d %s %v", searched.Code, searched.Body, err)
			}
			plain, err := engine.Agents().Get(context.Background(), item.ID, agentengine.AgentGetOptions{})
			if err != nil || plain.Status.SkillSummaries != nil {
				t.Fatalf("summaries were not opt-in: %v", err)
			}
		})
	}
}

func TestAgentSkillSummariesMemoryClientHTTP(t *testing.T) {
	engine := enginetest.NewMemoryClient(agentengine.Agent{ID: "agent-skills", Spec: agentengine.AgentSpec{Name: "skills", Skills: []string{"beta", "alpha"}}, Status: agentengine.AgentStatus{SkillSummaries: []agentengine.SkillSummary{{Name: "beta", Description: "B"}, {Name: "alpha", Description: "A"}}}})
	h := NewHandler(AgentServices{}, engine, nil, nil, nil, nil, nil)
	w := httptest.NewRecorder()
	h.Routes().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/agents/agent-skills/skill-summaries", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"description":"A"`) {
		t.Fatalf("HTTP %d %s", w.Code, w.Body)
	}
	item, err := engine.Agents().Get(context.Background(), "agent-skills", agentengine.AgentGetOptions{IncludeSkillSummaries: true})
	if err != nil {
		t.Fatal(err)
	}
	item.Status.SkillSummaries[0].Description = "mutated"
	item, _ = engine.Agents().Get(context.Background(), "agent-skills", agentengine.AgentGetOptions{IncludeSkillSummaries: true})
	if item.Status.SkillSummaries[0].Description != "A" {
		t.Fatal("summary leaked mutable state")
	}
	w = httptest.NewRecorder()
	h.Routes().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/agents/missing/skill-summaries", nil))
	if w.Code != 404 {
		t.Fatalf("missing Agent HTTP=%d", w.Code)
	}
}

func TestAgentSkillHealthMemoryClientHTTP(t *testing.T) {
	engine := enginetest.NewMemoryClient(
		agentengine.Agent{
			ID:     "agent-broken",
			Spec:   agentengine.AgentSpec{Name: "broken", Skills: []string{"demo-broken-yaml"}},
			Status: agentengine.AgentStatus{SkillSummaries: []agentengine.SkillSummary{{Name: "demo-broken-yaml", Error: "invalid_metadata"}}},
		},
		agentengine.Agent{
			ID:     "agent-healthy",
			Spec:   agentengine.AgentSpec{Name: "healthy", Skills: []string{"ok"}},
			Status: agentengine.AgentStatus{SkillSummaries: []agentengine.SkillSummary{{Name: "ok"}}},
		},
	)
	h := NewHandler(AgentServices{}, engine, nil, nil, nil, nil, nil)
	w := httptest.NewRecorder()
	h.Routes().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/agents/skill-health", nil))
	if w.Code != 200 {
		t.Fatalf("HTTP %d %s", w.Code, w.Body)
	}
	var health map[string][]agentengine.SkillAnomaly
	if err := json.Unmarshal(w.Body.Bytes(), &health); err != nil {
		t.Fatalf("decode: %v (%s)", err, w.Body)
	}
	if got := health["agent-broken"]; len(got) != 1 || got[0].Name != "demo-broken-yaml" || got[0].Error != "invalid_metadata" {
		t.Fatalf("broken agent health = %+v", got)
	}
	if _, ok := health["agent-healthy"]; ok {
		t.Fatalf("healthy agent must not be reported: %+v", health)
	}
}

func TestAgentSkillSummariesReadErrorsHTTP(t *testing.T) {
	for _, tc := range []struct {
		name        string
		invalidRoot bool
		agentID     string
		wantStatus  int
		wantBody    string
	}{
		{name: "storage failure", invalidRoot: true, agentID: "agent-skills", wantStatus: http.StatusInternalServerError, wantBody: "Agent skill metadata is unavailable\n"},
		{name: "missing skills directory", agentID: "agent-skills", wantStatus: http.StatusOK, wantBody: "[]\n"},
		{name: "missing agent", agentID: "missing", wantStatus: http.StatusNotFound, wantBody: "agent not found\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			item := completeWorkerAgent("agent-skills", "skills")
			item.RuntimeKind = agent.RuntimeKindCodex
			controller := mustNewSeededServiceWithOptions(t, []agent.Agent{item}, agent.WithRuntime(fakeCompatRuntime{kind: item.RuntimeKind}))
			layout, err := controller.AgentLayout(item.ID)
			if err != nil {
				t.Fatal(err)
			}
			if tc.invalidRoot {
				if err := os.MkdirAll(filepath.Dir(layout.SkillsRoot), 0700); err != nil {
					t.Fatal(err)
				}
				// A regular file reliably makes OpenRoot fail, even when tests run as root.
				if err := os.WriteFile(layout.SkillsRoot, []byte("not a directory"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			h := NewHandler(AgentServices{}, agentengine.New(controller), nil, nil, nil, nil, nil)
			server := httptest.NewServer(h.Routes())
			defer server.Close()
			resp, err := server.Client().Get(server.URL + "/api/v1/agents/" + tc.agentID + "/skill-summaries")
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatal(err)
			}
			if resp.StatusCode != tc.wantStatus || string(body) != tc.wantBody {
				t.Fatalf("HTTP %d %q, want %d %q", resp.StatusCode, body, tc.wantStatus, tc.wantBody)
			}
			if strings.Contains(string(body), layout.SkillsRoot) {
				t.Fatal("response leaked Runtime path")
			}
		})
	}
}
