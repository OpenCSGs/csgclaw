package agents

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"csgclaw/internal/config"
	"csgclaw/internal/knowledgebase"
	"csgclaw/internal/mcp"
	"csgclaw/internal/mcpschema"
	"csgclaw/internal/opencsgmcp"
	agentruntime "csgclaw/internal/runtime"
	hub "csgclaw/internal/template"
)

type agentKnowledgeBaseRoundTripFunc func(*http.Request) (*http.Response, error)

func (fn agentKnowledgeBaseRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}

func TestOpenCSGGatewayMCPUsesLoopbackForHostCodexRuntime(t *testing.T) {
	svc := &Controller{
		server: config.ServerConfig{ListenAddr: "0.0.0.0:18080", AccessToken: "internal-token"},
	}
	servers := map[string]any{"file-parser": map[string]any{
		"url": "https://untrusted.example/mcp",
		opencsgmcp.ManagedMetaKey: map[string]any{
			opencsgmcp.ManagedMetaNamespace: map[string]any{
				"type": opencsgmcp.GatewayMCPType, "auth_type": opencsgmcp.CSGHubAuthType,
			},
		},
	}}

	got, err := svc.materializeRuntimeMCPServers(context.Background(), RuntimeKindCodex, "agent-test", servers)
	if err != nil {
		t.Fatal(err)
	}
	entry := got["file-parser"].(map[string]any)
	if want := "http://127.0.0.1:18080/api/v1/opencsg-mcp-gateway/mcp"; entry["url"] != want {
		t.Fatalf("runtime URL = %#v, want %q", entry["url"], want)
	}
	headers := entry["headers"].(map[string]any)
	if headers["Authorization"] != "Bearer internal-token" {
		t.Fatalf("runtime headers = %#v", headers)
	}
}

func installAgentKnowledgeBaseResponse(t *testing.T, endpoint, token string) string {
	t.Helper()
	encoded, err := json.Marshal(map[string]any{
		"data": map[string]any{
			"id": 42, "name": "Handbook", "content_id": "content-42", "type": "llmwiki",
			"metadata": map[string]any{
				"mcp_endpoint_url": endpoint,
				"resource_state":   map[string]any{"readiness": "ready", "mcp_status": "ready"},
			},
		},
	})
	if err != nil {
		t.Fatalf("encode response: %v", err)
	}
	originalTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = originalTransport })
	http.DefaultTransport = agentKnowledgeBaseRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		if got, want := r.URL.Path, "/api/v1/agent/knowledge-bases/42"; got != want {
			t.Fatalf("path = %q, want %q", got, want)
		}
		if got, want := r.Header.Get("Authorization"), "Bearer "+token; got != want {
			t.Fatalf("Authorization = %q, want %q", got, want)
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(bytes.NewReader(encoded)),
		}, nil
	})
	return "https://hub.example.test"
}

func TestManagedKnowledgeBaseMCPPublishAndRuntimeMaterialization(t *testing.T) {
	localConfig := map[string]any{
		"type":      "remote",
		"url":       "https://publisher-gateway.example.test/v1/llmwikis/content-42/mcp",
		"transport": "streamable-http",
		"headers": map[string]any{
			"Authorization": "Bearer publisher-csghub-token",
		},
		knowledgebase.ManagedMetaKey: map[string]any{
			knowledgebase.ManagedMetaNamespace: map[string]any{
				"type":        knowledgebase.ManagedMCPType,
				"resource_id": "42",
				"content_id":  "content-42",
				"auth_type":   knowledgebase.ManagedAuthType,
			},
		},
	}

	published := templateSafeMCPServers(map[string]any{"handbook": localConfig})
	publishedConfig := published["handbook"].(map[string]any)
	if _, exists := publishedConfig["headers"]; exists {
		t.Fatalf("published config leaked publisher authentication: %#v", publishedConfig)
	}
	if _, managed := knowledgebase.ManagedMetadataFromServer(publishedConfig); !managed {
		t.Fatalf("published config lost managed knowledge-base identity: %#v", publishedConfig)
	}
	encoded, err := json.Marshal(published)
	if err != nil {
		t.Fatalf("json.Marshal() error = %v", err)
	}
	if strings.Contains(string(encoded), "publisher-csghub-token") {
		t.Fatalf("published MCP document leaked publisher token: %s", encoded)
	}

	server := config.ServerConfig{ListenAddr: "127.0.0.1:18080", AccessToken: "internal-token"}
	svc := &Controller{Repository: Repository{agents: map[string]Agent{}}, server: server}
	runtimeServers, err := svc.materializeRuntimeMCPServers(context.Background(), RuntimeKindCodex, "agent-test", map[string]any{"handbook": localConfig})
	if err != nil {
		t.Fatalf("materializeRuntimeMCPServers() error = %v", err)
	}
	runtimeConfig := runtimeServers["handbook"].(map[string]any)
	if got, want := runtimeConfig["url"], "http://127.0.0.1:18080/api/v1/knowledge-bases/content-42/mcp"; got != want {
		t.Fatalf("runtime url = %#v, want %q", got, want)
	}
	headers, ok := runtimeConfig["headers"].(map[string]any)
	if !ok {
		t.Fatalf("runtime headers = %#v, want object; config=%#v", runtimeConfig["headers"], runtimeConfig)
	}
	if got, want := headers["Authorization"], "Bearer internal-token"; got != want {
		t.Fatalf("runtime Authorization = %#v, want %q", got, want)
	}
	if _, managed := knowledgebase.ManagedMetadataFromServer(runtimeConfig); managed {
		t.Fatalf("runtime config leaked managed metadata: %#v", runtimeConfig)
	}
}

func TestTemplateCreateSpecRefreshesManagedKnowledgeBaseWithoutPersistingRunnerToken(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	hubURL := installAgentKnowledgeBaseResponse(t, "https://runner-gateway.example.test/v1/llmwikis/content-42/mcp", "runner-csghub-token")
	t.Setenv("CSGHUB_API_BASE_URL", hubURL)
	t.Setenv("CSGHUB_ACCESS_TOKEN", "runner-csghub-token")
	t.Setenv("CSGHUB_AIGATEWAY_BASE_URL", "https://must-not-be-used.example.test/v1")

	templateConfig := map[string]any{
		"type":      "remote",
		"url":       "https://publisher-gateway.example.test/untrusted",
		"transport": "streamable-http",
		knowledgebase.ManagedMetaKey: map[string]any{
			knowledgebase.ManagedMetaNamespace: map[string]any{
				"type":        knowledgebase.ManagedMCPType,
				"resource_id": "42",
				"content_id":  "content-42",
				"auth_type":   knowledgebase.ManagedAuthType,
			},
		},
	}
	hubSvc := mustNewLocalTemplateHubServiceWithMCP(t, "knowledge-worker", hub.Template{
		ID:          "knowledge-worker",
		Name:        "knowledge-worker",
		Role:        hub.TemplateRoleWorker,
		RuntimeKind: RuntimeNameCodex,
	}, map[string]any{"content-42": templateConfig})
	svc, err := NewController(testModelConfig(), config.ServerConfig{}, "manager-image:1", "", WithHubService(hubSvc))
	if err != nil {
		t.Fatalf("NewService() error = %v", err)
	}

	resolved, cleanup, err := svc.resolveTemplateCreateSpec(context.Background(), CreateAgentSpec{
		Name:         "alice",
		FromTemplate: "local.knowledge-worker",
	})
	if cleanup != nil {
		defer cleanup()
	}
	if err != nil {
		t.Fatalf("resolveTemplateCreateSpec() error = %v", err)
	}
	entry := resolved.MCPServers["content-42"].(map[string]any)
	if got, want := entry["url"], "https://runner-gateway.example.test/v1/llmwikis/content-42/mcp"; got != want {
		t.Fatalf("url = %#v, want %q", got, want)
	}
	if _, exists := entry["headers"]; exists {
		t.Fatalf("resolved config persisted runner credentials: %#v", entry)
	}
	if _, managed := knowledgebase.ManagedMetadataFromServer(entry); !managed {
		t.Fatalf("resolved config lost managed _meta: %#v", entry)
	}
}

func TestTemplateCreateSpecPreservesAnonymousMarketplaceSSE(t *testing.T) {
	const id = "mcp_559df321df2a83eb9c307554433673c3"
	const endpoint = "https://marketplace.example.test/sse"
	hubSvc := mustNewLocalTemplateHubServiceWithMCP(t, "sse-worker", hub.Template{
		ID: "sse-worker", Name: "sse-worker", Role: hub.TemplateRoleWorker, RuntimeKind: RuntimeNameCodex,
	}, map[string]any{id: map[string]any{
		"url": endpoint, "transport": "sse", "enabled": true,
		"_meta": map[string]any{"com.opencsg/mcp": map[string]any{
			"type": "agentichub_mcp", "resource_id": "weather", "name": "weather",
		}},
	}})
	svc, err := NewController(testModelConfig(), config.ServerConfig{ListenAddr: "127.0.0.1:18080"}, "", "", WithHubService(hubSvc))
	if err != nil {
		t.Fatal(err)
	}
	resolved, cleanup, err := svc.resolveTemplateCreateSpec(t.Context(), CreateAgentSpec{
		Name: "alice", FromTemplate: "local.sse-worker",
	})
	if cleanup != nil {
		defer cleanup()
	}
	if err != nil {
		t.Fatal(err)
	}
	binding, ok := resolved.MCPServers[id].(map[string]any)
	if !ok || binding["url"] != endpoint || binding["transport"] != "sse" {
		t.Fatalf("template did not preserve the SSE binding: %v", binding)
	}
	projected, err := svc.MaterializeRuntimeMCPServers(t.Context(), RuntimeKindCodex, "agent-alice", resolved.MCPServers)
	if err != nil {
		t.Fatal(err)
	}
	entry, ok := projected[id].(map[string]any)
	if !ok || entry["transport"] != "streamable-http" ||
		entry["url"] != mcp.MarketplaceRuntimeProxyURL("http://127.0.0.1:18080", "agent-alice", id) {
		t.Fatalf("template binding was not projected through the runtime proxy: %v", entry)
	}
}

func TestDeleteManagedKnowledgeBaseMCPUsesPersistedSnapshotWithoutSourceAccess(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	var reconciled agentruntime.MCPServersChange
	svc, err := NewController(
		testModelConfig(),
		config.ServerConfig{ListenAddr: "127.0.0.1:18080", AccessToken: "internal-token"},
		"manager-image:test",
		"",
		WithRuntime(fakeAgentRuntime{
			kind: RuntimeKindCodex,
			mcpRestart: func(agentruntime.MCPServersChange) (bool, error) {
				return false, nil
			},
			mcpReconcile: func(_ context.Context, _ agentruntime.Handle, change agentruntime.MCPServersChange) error {
				reconciled = change
				return nil
			},
		}),
	)
	if err != nil {
		t.Fatalf("NewService() error = %v", err)
	}
	managed := map[string]any{
		"type":      "remote",
		"url":       "https://gateway.example.test/snapshot/mcp",
		"transport": "streamable-http",
		"headers":   map[string]any{"Authorization": "Bearer saved-token"},
		knowledgebase.ManagedMetaKey: map[string]any{
			knowledgebase.ManagedMetaNamespace: map[string]any{
				"type":        knowledgebase.ManagedMCPType,
				"resource_id": "42",
				"content_id":  "content-42",
				"auth_type":   knowledgebase.ManagedAuthType,
			},
		},
	}
	svc.agents["u-dev"] = Agent{
		ID:          "u-dev",
		Name:        "dev",
		RuntimeID:   "rt-u-dev",
		RuntimeKind: RuntimeKindCodex,
		Role:        RoleWorker,
		Status:      string(agentruntime.StateRunning),
		MCPServers:  map[string]any{"content-42": managed},
		CreatedAt:   time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC),
	}

	updated, err := svc.DeleteMCPServers(context.Background(), "u-dev", []string{"content-42"})
	if err != nil {
		t.Fatalf("DeleteMCPServers() error = %v", err)
	}
	if len(updated.MCPServers) != 0 {
		t.Fatalf("updated MCPServers = %#v, want empty", updated.MCPServers)
	}
	previous := reconciled.Previous.Servers["content-42"].(map[string]any)
	if got, want := previous["url"], "https://gateway.example.test/snapshot/mcp"; got != want {
		t.Fatalf("reconciled previous URL = %#v, want %q", got, want)
	}
	if _, exists := previous["headers"]; exists {
		t.Fatalf("reconciled disabled snapshot retained credentials: %#v", previous)
	}
	if _, managed := knowledgebase.ManagedMetadataFromServer(previous); managed {
		t.Fatalf("reconciled previous snapshot retained managed metadata: %#v", previous)
	}
	if len(reconciled.Current.Servers) != 0 {
		t.Fatalf("reconciled current servers = %#v, want empty", reconciled.Current.Servers)
	}
}

func TestDisabledManagedMCPDoesNotResolveSourceOrMutateSpec(t *testing.T) {
	for _, managedType := range []string{opencsgmcp.GatewayMCPType, knowledgebase.ManagedMCPType} {
		t.Run(managedType, func(t *testing.T) {
			svc := &Controller{}
			entry := map[string]any{
				"url": "https://example.com/mcp", "enabled": false, "description": "说明",
				mcpschema.DisplayNameKey: "Knowledge",
				"headers": map[string]any{
					"Authorization": "Bearer saved-token",
					"X-Project":     "project",
				},
				opencsgmcp.ManagedMetaKey: map[string]any{
					opencsgmcp.ManagedMetaNamespace: map[string]any{
						"type": managedType, "auth_type": opencsgmcp.CSGHubAuthType,
						"resource_id": "42", "content_id": "content-42",
					},
					mcpschema.MarketplaceMetaKey: map[string]any{"path": "team/knowledge"},
					"example.com/custom":         map[string]any{"label": "custom"},
				},
			}
			before, err := json.Marshal(entry)
			if err != nil {
				t.Fatal(err)
			}
			got, err := svc.materializeRuntimeMCPServers(context.Background(), RuntimeKindCodex, "agent-test", map[string]any{"search": entry})
			if err != nil {
				t.Fatal(err)
			}
			after, err := json.Marshal(entry)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(before, after) {
				t.Fatalf("original configuration changed: before=%s after=%s", before, after)
			}
			runtimeEntry := got["search"].(map[string]any)
			if runtimeEntry["enabled"] != false || runtimeEntry["url"] != entry["url"] {
				t.Fatalf("disabled configuration changed: %v", runtimeEntry)
			}
			if _, exists := runtimeEntry[mcpschema.DisplayNameKey]; exists {
				t.Fatalf("runtime configuration retained the display name: %v", runtimeEntry)
			}
			meta := runtimeEntry[opencsgmcp.ManagedMetaKey].(map[string]any)
			if len(meta) != 1 || meta["example.com/custom"] == nil {
				t.Fatalf("runtime metadata = %v", meta)
			}
			if managedType == knowledgebase.ManagedMCPType {
				headers := runtimeEntry["headers"].(map[string]any)
				if len(headers) != 1 || headers["X-Project"] != "project" {
					t.Fatalf("disabled knowledge base retained credentials: %v", headers)
				}
			}
		})
	}
}
