package api

import (
	"net/http/httptest"
	"path/filepath"
	"testing"

	"csgclaw/internal/agentengine"
	"csgclaw/internal/agentengine/agents"
	"csgclaw/internal/config"
)

func TestWorkerBridgeExposesOnlyScopedHarnessRoutes(t *testing.T) {
	controller, err := agents.NewControllerWithLLM(config.LLMConfig{}, config.ServerConfig{}, "", filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = controller.Close() })
	bridge := NewWorkerBridge(controller, agentengine.New(controller), nil)
	tests := []struct {
		method string
		path   string
		want   int
	}{
		{"POST", "/api/v1/agents/other/mcp", 401},
		{"POST", "/api/v1/agents/other/llm/v1/responses", 401},
		{"POST", "/api/v1/agents/other/llm/messages", 401},
		{"POST", "/api/v1/agents/other/llm/v1/messages", 401},
		{"POST", "/api/v1/agents/other/sessions/example/responses", 404},
		{"GET", "/api/v1/rooms", 404},
		{"GET", "/", 404},
	}
	for _, test := range tests {
		request := httptest.NewRequest(test.method, test.path, nil)
		request.Header.Set("Authorization", "Bearer unscoped-worker-key")
		response := httptest.NewRecorder()
		bridge.ServeHTTP(response, request)
		if response.Code != test.want {
			t.Errorf("%s %s = %d; want %d", test.method, test.path, response.Code, test.want)
		}
	}
}
