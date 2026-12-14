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
	agent "csgclaw/internal/agentengine/agents"
)

// TestAgentSkillAnomaliesHTTP covers the batch anomaly endpoint end to end with
// real skill directories: an unparseable SKILL.md and an unreadable SKILL.md
// must both degrade to a 200 response with a per-item anomaly, and an Agent
// without a skills root must stay an empty map instead of an error.
func TestAgentSkillAnomaliesHTTP(t *testing.T) {
	broken := completeWorkerAgent("agent-broken", "broken")
	empty := completeWorkerAgent("agent-empty", "empty")

	controller := mustNewSeededServiceWithOptions(t, []agent.Agent{broken, empty}, agent.WithRuntime(fakeCompatRuntime{kind: broken.RuntimeKind}))
	layout, err := controller.AgentLayout(broken.ID)
	if err != nil {
		t.Fatal(err)
	}
	writeSkillFile(t, filepath.Join(layout.SkillsRoot, "broken-yaml"), "---\nname: broken-yaml\nversion: [\n---\n")
	if err := os.MkdirAll(filepath.Join(layout.SkillsRoot, "broken-read", "SKILL.md"), 0700); err != nil {
		t.Fatal(err)
	}

	h := NewHandler(AgentServices{}, agentengine.New(controller), nil, nil, nil, nil, nil)
	w := httptest.NewRecorder()
	h.Routes().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/agents/skill-health", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("HTTP %d %s", w.Code, w.Body)
	}
	if strings.Contains(w.Body.String(), `"enabled"`) || strings.Contains(w.Body.String(), `"source"`) {
		t.Fatalf("anomaly payload must stay lean: %s", w.Body)
	}
	var health map[string][]agentengine.SkillAnomaly
	if err := json.Unmarshal(w.Body.Bytes(), &health); err != nil {
		t.Fatalf("decode: %v (%s)", err, w.Body)
	}
	got := map[string]string{}
	for _, item := range health[broken.ID] {
		got[item.Name] = item.Error
	}
	if got["broken-yaml"] != "invalid_metadata" || got["broken-read"] != "metadata_unavailable" {
		t.Fatalf("anomalies = %+v", health[broken.ID])
	}
	if _, ok := health[empty.ID]; ok {
		t.Fatalf("missing skills root must not be reported: %+v", health)
	}
	if len(health) != 1 {
		t.Fatalf("health must contain the broken Agent only: %+v", health)
	}
}

// TestAgentSkillAnomaliesMissingRootHTTP keeps the empty-root case explicit:
// the endpoint answers 200 with an empty object, never a 500.
func TestAgentSkillAnomaliesMissingRootHTTP(t *testing.T) {
	empty := completeWorkerAgent("agent-empty", "empty")
	controller := mustNewSeededServiceWithOptions(t, []agent.Agent{empty}, agent.WithRuntime(fakeCompatRuntime{kind: empty.RuntimeKind}))
	h := NewHandler(AgentServices{}, agentengine.New(controller), nil, nil, nil, nil, nil)
	w := httptest.NewRecorder()
	h.Routes().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/agents/skill-health", nil))
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != "{}" {
		t.Fatalf("HTTP %d %q, want 200 {}", w.Code, w.Body)
	}
}

func writeSkillFile(t *testing.T, dir, content string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}
