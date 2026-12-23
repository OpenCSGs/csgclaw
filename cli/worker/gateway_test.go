package worker

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"csgclaw/internal/config"
	"csgclaw/internal/llm"
)

func TestWorkerFollowsPublishedGatewayModel(t *testing.T) {
	x, _, _ := newTemplateExecutor(t)
	gateway, err := llm.NewWorkerGateway("https://gateway.example.com/v1")
	if err != nil {
		t.Fatal(err)
	}
	x.gateway = gateway
	service := gateway.Service(config.ModelConfig{})
	// Inspect the model at startup, before the Worker acknowledges agent.apply.
	var want string
	x.start = func(ctx context.Context, id string) error {
		data, _, _, err := service.Models(ctx, id)
		if err != nil || !strings.Contains(string(data), `"id":"`+want+`"`) {
			t.Fatalf("expected published model %q at startup, got %s: %v", want, data, err)
		}
		return nil
	}
	for _, message := range []string{
		`{"agent_id":"managed_abc","adapter":"codex","generation":1,"model_id":"auto","auto_profile":"quality"}`,
		`{"agent_id":"managed_abc","adapter":"codex","generation":2,"model_id":"new-model"}`,
	} {
		var spec agentSpec
		if err := json.Unmarshal([]byte(message), &spec); err != nil {
			t.Fatal(err)
		}
		want = spec.ModelID
		if err := x.applyAssignment(t.Context(), spec); err != nil {
			t.Fatal(err)
		}
	}
	if x.generation != 2 {
		t.Fatal("new release not applied")
	}
}
