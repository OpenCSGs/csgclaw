package identity

import (
	"strings"
	"testing"
)

func TestValidateMentionNameAcceptsUnicodeMentionSafeNames(t *testing.T) {
	for _, name := range []string{"qa", "qa.bot", "测试工程师", "agent_1", strings.Repeat("界", 64)} {
		if err := ValidateMentionName(name); err != nil {
			t.Fatalf("ValidateMentionName(%q) error = %v", name, err)
		}
	}
}

func TestValidateMentionNameRejectsUnsafeNames(t *testing.T) {
	longName := strings.Repeat("界", 65)
	for _, name := range []string{"", "qa bot", "@qa", "qa/bot", "<qa>", "qa😀", longName} {
		if err := ValidateMentionName(name); err == nil {
			t.Fatalf("ValidateMentionName(%q) error = nil, want error", name)
		}
	}
}

func TestValidateAgentName(t *testing.T) {
	for _, name := range []string{"QA 团队 (v2.1)", "数据助手 🚀", "Équipe_日本語!", "e\u0301", "_QA_", strings.Repeat("🚀", 64)} {
		if err := ValidateAgentName(name); err != nil {
			t.Errorf("ValidateAgentName(%q) error = %v", name, err)
		}
	}
	for _, name := range []string{" ", "@qa", "qa/bot", `qa\bot`, "<qa>", `"qa"`, "qa\nops", "qa\tbot", "qa\u202e", "\xff", strings.Repeat("🚀", 65)} {
		if err := ValidateAgentName(name); err == nil {
			t.Errorf("ValidateAgentName(%q) error = nil, want error", name)
		}
	}
}
