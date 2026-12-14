package conversationresource

import (
	"strings"
	"testing"

	"csgclaw/internal/apitypes"
)

func TestSelectionRulesAreTurnLocal(t *testing.T) {
	render := func(items ...ResolvedResource) string {
		t.Helper()
		s, err := Render(ResolvedSelection{Resources: items})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	skill := ResolvedResource{ResourceSnapshot: apitypes.ResourceSnapshot{ResourceReference: apitypes.ResourceReference{Source: "skill", ID: "old-skill"}}}
	app := ResolvedResource{ResourceSnapshot: apitypes.ResourceSnapshot{ResourceReference: apitypes.ResourceReference{Source: "app", ID: "next"}, Type: "knowledge_base"}, AppKind: "cli"}
	first := render(skill)
	if !strings.Contains(first, "SKILL.md") || !strings.Contains(first, "正文为空") || strings.Contains(first, "skill_names") {
		t.Fatal("skill-only guidance")
	}
	for _, s := range []string{render(), render([]ResolvedResource{}...)} {
		if !strings.Contains(s, `"resources":[]`) || strings.Contains(s, "old-skill") || strings.Contains(s, "SKILL.md") {
			t.Fatal("cancelled selection retained")
		}
	}
	next := render(app)
	if strings.Contains(next, "old-skill") || !strings.Contains(next, "skill_names") || !strings.Contains(next, "保留来源") || strings.Contains(next, "tool_names") {
		t.Fatal("wrong CLI selection")
	}
	app.AppKind = ""
	mcp := ResolvedResource{ResourceSnapshot: apitypes.ResourceSnapshot{ResourceReference: apitypes.ResourceReference{Source: "mcp", ID: "catalog"}}}
	mixed := render(skill, mcp, app)
	for _, rule := range []string{"结合使用", "mcp：", "tool_names", "SKILL.md", "权限与确认"} {
		if !strings.Contains(mixed, rule) {
			t.Errorf("missing %s", rule)
		}
	}
}
