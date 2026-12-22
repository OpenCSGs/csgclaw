package runtimewiring

import (
	"testing"

	"csgclaw/internal/config"
	"csgclaw/internal/participant"
)

func TestProvisionedTemplateWorkerIDUsesSavedParticipantBinding(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("OPENCSG_SANDBOX_TYPE", "csgclaw")
	t.Setenv("TEMPLATE_ID", "official.worker")
	t.Setenv(config.AutoRoutingProfileEnv, "")
	derived, participantID := participant.TemplateBootstrapIDs("official.worker")
	got, err := provisionedTemplateWorkerID()
	if err != nil || got == "" || got != derived {
		t.Fatalf("new bootstrap worker = %q, err=%v", got, err)
	}
	path, err := config.DefaultStatePath()
	if err != nil {
		t.Fatal(err)
	}
	store, err := participant.NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	bound := participant.Participant{ID: participantID, Name: "worker", Channel: participant.ChannelCSGClaw, Type: participant.TypeAgent, AgentID: "agent-legacy"}
	if err := store.Save(bound); err != nil {
		t.Fatal(err)
	}
	got, err = provisionedTemplateWorkerID()
	if err != nil || got != bound.AgentID {
		t.Fatalf("existing bootstrap worker = %q, err=%v", got, err)
	}
}
