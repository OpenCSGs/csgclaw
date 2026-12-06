package agents

import (
	"context"
	"strings"
	"testing"

	"csgclaw/internal/config"
)

func TestValidatePersistentInstructionsRejectsTaskHypotheses(t *testing.T) {
	tests := []struct {
		name         string
		instructions string
		wantErr      bool
	}{
		{name: "standing role", instructions: "You review Go changes. Report only verified facts."},
		{name: "chinese heading", instructions: "## 指定假设\nH1=lifecycle gate 被持有", wantErr: true},
		{name: "english heading", instructions: "## Task Hypotheses\nH1=the gate is held", wantErr: true},
		{name: "inline mention", instructions: "Challenge every task hypothesis before accepting it."},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := validatePersistentInstructions(test.instructions)
			if (err != nil) != test.wantErr {
				t.Fatalf("validatePersistentInstructions() error = %v, wantErr %v", err, test.wantErr)
			}
		})
	}
}

func TestUpdateRecordRejectsTaskScopedInstructions(t *testing.T) {
	svc, err := NewController(testModelConfig(), config.ServerConfig{}, "manager-image:test", "")
	if err != nil {
		t.Fatal(err)
	}
	svc.agents["u-dev"] = Agent{ID: "u-dev", Name: "dev", Role: RoleWorker, Instructions: "standing role"}

	bad := "## 指定假设\nH1=lifecycle gate 被持有"
	if _, err := svc.UpdateRecord(context.Background(), "u-dev", UpdateRequest{Instructions: &bad}); err == nil || !strings.Contains(err.Error(), "standing role only") {
		t.Fatalf("UpdateRecord() error = %v, want task-scope rejection", err)
	}
	if got := svc.agents["u-dev"].Instructions; got != "standing role" {
		t.Fatalf("instructions changed after rejection: %q", got)
	}

	good := "You review Go changes. Report only verified facts."
	if _, err := svc.UpdateRecord(context.Background(), "u-dev", UpdateRequest{Instructions: &good}); err != nil {
		t.Fatalf("UpdateRecord() rejected standing role: %v", err)
	}
	if got := svc.agents["u-dev"].Instructions; got != good {
		t.Fatalf("instructions = %q, want %q", got, good)
	}
}
