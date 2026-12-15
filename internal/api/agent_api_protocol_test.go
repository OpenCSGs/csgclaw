package api

import (
	"encoding/json"
	"testing"

	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/modelpreset"
)

func TestProfileResponseIncludesAPIProtocol(t *testing.T) {
	payload, err := json.Marshal(profileResponseFromAgentView(agent.AgentProfileView{
		ModelProviderID: "custom-responses",
		ModelID:         "mock-model",
		APIProtocol:     modelpreset.Responses,
	}))
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(payload, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded["api_protocol"] != modelpreset.Responses {
		t.Fatalf("api_protocol = %v, want %q", decoded["api_protocol"], modelpreset.Responses)
	}
}

func TestProfileResponseOmitsEmptyAPIProtocol(t *testing.T) {
	payload, err := json.Marshal(profileResponseFromAgentView(agent.AgentProfileView{ModelID: "mock-model"}))
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(payload, &decoded); err != nil {
		t.Fatal(err)
	}
	if _, ok := decoded["api_protocol"]; ok {
		t.Fatalf("api_protocol should be omitted when empty: %s", payload)
	}
}
