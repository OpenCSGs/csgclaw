package relay

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"csgclaw/internal/apiclient"
	"csgclaw/internal/apitypes"
	"csgclaw/internal/knowledgebase"
)

func TestCloudEndpointIsBoundToTrustedGatewayAndSandbox(t *testing.T) {
	for _, tc := range []struct {
		endpoint, gateway, sandbox string
		valid                      bool
	}{
		{"https://opencsg.com/aigateway/v1/sandboxes/instance", "https://ai.space.opencsg.com/v1", "instance", true},
		{"https://ai.space.opencsg.com/v1/sandboxes/instance", "https://opencsg.com/aigateway/v1/", "instance", true},
		{"https://opencsg.com/aigateway/v1/sandboxes/other", "https://ai.space.opencsg.com/v1", "instance", false},
		{"https://opencsg.com/v1/sandboxes/instance", "https://ai.space.opencsg.com/v1", "instance", false},
		{"http://opencsg.com/aigateway/v1/sandboxes/instance", "https://ai.space.opencsg.com/v1", "instance", false},
		{"https://opencsg.com.evil.test/aigateway/v1/sandboxes/instance", "https://ai.space.opencsg.com/v1", "instance", false},
		{"https://opencsg.com/aigateway/v1/sandboxes/instance", "https://gateway.test/v1", "instance", false},
		{"https://opencsg.com/aigateway/v1/sandboxes/instance?token=x", "https://ai.space.opencsg.com/v1", "instance", false},
		{"https://gateway.test/v1/sandboxes/instance", "https://gateway.test/v1", "instance", true},
		{"https://gateway.test/v1/sandboxes/allocation", "https://gateway.test/v1", "", true},
		{"https://other.test/v1/sandboxes/instance", "https://gateway.test/v1", "instance", false},
		{"https://gateway.test/v1/sandboxes/other", "https://gateway.test/v1", "instance", false},
		{"https://gateway.test/v1/sandboxes/instance/api", "https://gateway.test/v1", "instance", false},
		{"https://gateway.test/v1/sandboxes/instance?token=x", "https://gateway.test/v1", "instance", false},
		{"https://user:secret@gateway.test/v1/sandboxes/instance", "https://gateway.test/v1", "instance", false},
		{"https://gateway.test/v1/sandboxes/%2e%2e", "https://gateway.test/v1", "", false},
		{"https://gateway.test/v1/sandboxes/..", "https://gateway.test/v1", "", false},
		{"http://gateway.test/v1/sandboxes/instance", "https://gateway.test/v1", "instance", false},
	} {
		endpoint, err := validatedCloudEndpoint(tc.endpoint, tc.gateway, tc.sandbox)
		if (err == nil) != tc.valid {
			t.Errorf("endpoint %q valid=%v err=%v", tc.endpoint, tc.valid, err)
		}
		if tc.valid && endpoint != tc.endpoint {
			t.Errorf("endpoint = %q, want original URL %q", endpoint, tc.endpoint)
		}
	}
}

func TestCloudReadUsesRuntimeAndResourceChatStillUsesRelay(t *testing.T) {
	const id = "agt_123456789012345678901234"
	var server *httptest.Server
	var sourceCalls, relayCalls int
	capability := true
	status, instanceType, endpointOverride := "online", "csgclaw", ""
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture-token" {
			t.Error("missing caller authentication")
		}
		switch r.URL.Path {
		case "/api/v1/agent/instances":
			endpoint := server.URL + "/v1/sandboxes/instance"
			if endpointOverride != "" {
				endpoint = endpointOverride
				if endpointOverride == "missing" {
					endpoint = ""
				}
			}
			writeTestJSON(w, 200, map[string]any{"data": []CommunityInstance{{ID: 1, Source: "platform", Type: instanceType, Kind: "runtime", ContentID: "instance", Endpoint: endpoint, Relay: &RelayRegistration{AgentID: id}}}})
		case "/api/v1/relay/v1/agents/" + id:
			capabilities := []string{}
			if capability {
				capabilities = append(capabilities, CapabilityResourceRefs)
			}
			writeTestJSON(w, 200, Agent{ID: id, SourceAgentID: "worker", Status: status, Capabilities: capabilities})
		case "/v1/sandboxes/instance/api/v1/agents/worker":
			sourceCalls++
			if r.Method != http.MethodGet {
				t.Error("profile must be read-only")
			}
			writeTestJSON(w, 200, map[string]any{"id": "worker", "name": "runtime-name", "description": "runtime-description", "instructions": "runtime-instructions", "runtime": map[string]any{"name": "codex"}, "model_config": map[string]any{"model_id": "model", "model_provider_id": "opencsg", "api_key": "private-secret", "env": map[string]string{"TOKEN": "private-secret"}}, "mcpServers": map[string]any{"private": "private-secret"}})
		case "/v1/sandboxes/instance/api/v1/agents/worker/resources":
			sourceCalls++
			if r.Method != http.MethodGet {
				t.Error("resource discovery must be read-only")
			}
			writeTestJSON(w, 200, ResourcePage{Items: []apitypes.AgentResourceSummary{{ResourceSnapshot: apitypes.ResourceSnapshot{ResourceReference: apitypes.ResourceReference{Source: "skill", ID: "review"}, Type: "skill", Name: "runtime-review"}, Enabled: true, Available: true}}})
		case "/api/v1/relay/v1/responses":
			relayCalls++
			var body CallRequest
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if len(body.ResourceRefs) != 1 || body.ResourceRefs[0].ID != "review" || body.PreviousResponseID != "resp_previous" {
				t.Errorf("resource chat lost selection or parent: %+v", body)
			}
			writeTestJSON(w, 200, Response{ID: "resp_done", Model: id, Status: "completed"})
		default:
			t.Errorf("unexpected route %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	cred := SiteCredentials{Site: server.URL, Token: "fixture-token", User: "caller"}
	credentials := func() (SiteCredentials, error) { return cred, nil }
	m := &Manager{credentials: credentials, community: HubCommunity{Credentials: credentials}, manifest: relayManifest{ConnectionID: "connection"}, cloudConnection: func(context.Context) (knowledgebase.Connection, error) {
		return knowledgebase.Connection{CSGHubBaseURL: server.URL, CSGHubAccessToken: cred.Token, AIGatewayBaseURL: server.URL + "/v1"}, nil
	}}
	connection := m.connectionReferenceFor(cred)
	profile, err := m.CloudProfile(t.Context(), id, connection)
	if err != nil || profile.Name != "runtime-name" || profile.Model != "model" || profile.Provider != "opencsg" {
		t.Fatalf("profile=%+v err=%v", profile, err)
	}
	data, _ := json.Marshal(profile)
	if strings.Contains(string(data), "private-secret") {
		t.Fatal("read profile exposed credentials")
	}
	page, err := m.CloudResources(t.Context(), id, connection, url.Values{"type": {"skill"}, "pagination": {"cursor"}})
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("resources=%+v err=%v", page, err)
	}
	_, selection, err := m.ResolveCloudResources(t.Context(), id, connection, "", []apitypes.ResourceReference{{Source: "skill", ID: "review"}})
	if err != nil || selection.Refs[0].Name != "runtime-review" {
		t.Fatalf("selection=%+v err=%v", selection, err)
	}
	_, err = m.ChatWithResources(t.Context(), id, connection, "key", "", "resp_previous", []apitypes.ResourceReference{{Source: "skill", ID: "review"}})
	if err != nil || relayCalls != 1 || sourceCalls != 3 {
		t.Fatalf("source=%d relay=%d err=%v", sourceCalls, relayCalls, err)
	}
	capability = false
	if err = m.CheckResourceSupport(t.Context(), id, connection); !errors.Is(err, ErrResourcesUnsupported) {
		t.Fatalf("legacy executor accepted resources: %v", err)
	}
	if _, err = m.CloudProfile(t.Context(), id, "other-login"); !errors.Is(err, ErrChatReference) {
		t.Fatalf("wrong account accepted: %v", err)
	}
	for _, tc := range []struct {
		typ, endpoint string
		readable      bool
	}{
		{"csgclaw", "", true},
		{"csgclaw", "missing", false},
		{"csgclaw-workspace", "missing", false},
		{"csgclaw", "https://untrusted.invalid/v1/sandboxes/instance", false},
	} {
		instanceType, endpointOverride = tc.typ, tc.endpoint
		entries, err := m.DiscoverCatalog(t.Context(), []string{})
		if err != nil || len(entries) != 1 || entries[0].CloudReadAvailable != tc.readable {
			t.Fatalf("read capability for %+v: entries=%+v err=%v", tc, entries, err)
		}
	}
	instanceType, endpointOverride, status = "csgclaw", "", "offline"
	before := sourceCalls
	if _, err := m.CloudProfile(t.Context(), id, connection); !errors.Is(err, ErrCloudAgentOffline) {
		t.Fatalf("offline profile must not call sandbox: %v", err)
	}
	if _, err := m.CloudResources(t.Context(), id, connection, url.Values{"type": {"skill"}}); !errors.Is(err, ErrCloudAgentOffline) {
		t.Fatalf("offline resources must not call sandbox: %v", err)
	}
	if sourceCalls != before {
		t.Fatal("offline read reached the sandbox auto-resume route")
	}
}

func TestLocalExecutorPreservesOnlyAllowlistedResourceErrors(t *testing.T) {
	for _, code := range []string{"resource_not_attached", "resource_disabled", "resource_unavailable", "invalid_resource_reference", "unexpected_secret_code"} {
		t.Run(code, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				writeTestJSON(w, 400, map[string]any{"error": map[string]string{"code": code, "message": "private-upstream-diagnostic"}})
			}))
			defer server.Close()
			executor := LocalExecutor{Client: apiclient.New(server.URL, "fixture-token", server.Client()), AgentID: "worker"}
			result := executor.Execute(t.Context(), Frame{ResponseID: "resp", SessionID: "session", Input: json.RawMessage(`"inspect"`), ResourceRefs: []apitypes.ResourceReference{{Source: "mcp", ID: "search"}}})
			want := code
			if code == "unexpected_secret_code" {
				want = "execution_failed"
			}
			if result.Type != "response.failed" || result.Error == nil || result.Error.Code != want || strings.Contains(result.Error.Message, "private-upstream-diagnostic") {
				t.Fatalf("unsafe or missing error code: %+v", result)
			}
		})
	}
}

func TestLocalExecutorForwardsResourcesToSessionOnly(t *testing.T) {
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != "POST" || !strings.HasSuffix(r.URL.Path, "/responses") {
			t.Errorf("unexpected execution path %s %s", r.Method, r.URL.Path)
		}
		var body struct {
			Input string                       `json:"input"`
			Refs  []apitypes.ResourceReference `json:"resource_refs"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.Input != "" || len(body.Refs) != 1 || body.Refs[0].ID != "review" {
			t.Errorf("selection not forwarded %+v", body)
		}
		writeTestJSON(w, 200, Response{Status: "completed"})
	}))
	defer server.Close()
	executor := LocalExecutor{Client: apiclient.New(server.URL, "fixture-token", server.Client()), AgentID: "worker"}
	result := executor.Execute(t.Context(), Frame{ResponseID: "resp", SessionID: "session", Input: json.RawMessage(`""`), ResourceRefs: []apitypes.ResourceReference{{Source: "skill", ID: "review"}}})
	if calls != 1 || result.Type != "response.completed" {
		t.Fatalf("execution failed %+v", result)
	}
}

func TestPersonalExecutorReadsOnlyBoundAgentResourceSummaries(t *testing.T) {
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/agents/local-agent/resources" ||
			r.URL.Query().Get("type") != "skill" || r.URL.Query().Get("search") != "review" {
			t.Errorf("unexpected resource request %s %s", r.Method, r.URL)
		}
		writeTestJSON(w, 200, ResourcePage{Items: []apitypes.AgentResourceSummary{{
			ResourceSnapshot: apitypes.ResourceSnapshot{
				ResourceReference: apitypes.ResourceReference{Source: "skill", ID: "review"},
				Type:              apitypes.ResourceTypeSkill,
				Name:              "Review",
			},
			Description: "/private/home", UnavailableReason: "internal diagnostic",
			Enabled: true, Available: true,
		}}})
	}))
	defer server.Close()
	executor := LocalExecutor{
		Client: apiclient.New(server.URL, "fixture-token", server.Client()), AgentID: "local-agent",
		Personal: &PersonalSettings{ExecutionMode: ExecutionStandard},
	}
	query := Frame{ResponseID: "resource_test", ResourceQuery: "pagination=cursor&type=skill&search=review"}
	result := executor.readResources(t.Context(), query)
	if result.Type != "resources.result" || result.ResponseID != query.ResponseID || result.Error != nil {
		t.Fatalf("unexpected resource response: %+v", result)
	}
	if data := string(result.ResourcePage); !strings.Contains(data, `"id":"review"`) || strings.Contains(data, "/private") || strings.Contains(data, "diagnostic") {
		t.Fatalf("the returned catalog is missing the resource or includes private fields: %s", data)
	}
	query.ResourceQuery = "type=environment"
	if denied := executor.readResources(t.Context(), query); denied.Error == nil || denied.Error.Code != "invalid_resource_query" || calls != 1 {
		t.Fatalf("invalid resource query reached the local API: %+v", denied)
	}
}

func TestPrivateExternalResourceReadRequiresNewRelayAndUsesRelayEndpoint(t *testing.T) {
	const id = "agt_123456789012345678901234"
	cases := []struct {
		name, status      string
		owner, public     bool
		serverSupportsRPC bool
		wantErr           error
	}{
		{name: "eligible", status: "online", owner: true, serverSupportsRPC: true},
		{name: "old relay", status: "online", owner: true, wantErr: ErrResourcesUnsupported},
		{name: "other user", status: "online", serverSupportsRPC: true, wantErr: ErrCloudEndpointUnavailable},
		{name: "public", status: "online", owner: true, public: true, serverSupportsRPC: true, wantErr: ErrCloudEndpointUnavailable},
		{name: "offline", status: "offline", owner: true, serverSupportsRPC: true, wantErr: ErrCloudAgentOffline},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/v1/agent/instances":
					writeTestJSON(w, 200, map[string]any{"data": []CommunityInstance{{
						ID: 1, Type: "csgclaw", Kind: "runtime", Source: "external", ContentID: id,
						Editable: tc.owner, Public: tc.public, Relay: &RelayRegistration{AgentID: id},
					}}})
				case "/api/v1/relay/v1/agents/" + id:
					writeTestJSON(w, 200, Agent{ID: id, Status: tc.status, ResourceQueryAvailable: tc.serverSupportsRPC,
						Capabilities: []string{CapabilityResourceQuery, CapabilityResourceRefs}})
				case "/api/v1/relay/v1/agents/" + id + "/resources":
					if tc.wantErr != nil || r.URL.Query().Get("type") != "skill" || r.Method != http.MethodGet {
						t.Errorf("unexpected resource request: %s %s", r.Method, r.URL)
					}
					writeTestJSON(w, 200, ResourcePage{Items: []apitypes.AgentResourceSummary{{
						ResourceSnapshot: apitypes.ResourceSnapshot{
							ResourceReference: apitypes.ResourceReference{Source: "skill", ID: "review"},
							Type:              apitypes.ResourceTypeSkill, Name: "Review",
						},
						Available: true, Enabled: true,
					}}})
				default:
					t.Errorf("unexpected route %s", r.URL.Path)
					w.WriteHeader(404)
				}
			}))
			defer server.Close()
			cred := SiteCredentials{Site: server.URL, Token: "fixture-token", User: "owner"}
			credentials := func() (SiteCredentials, error) { return cred, nil }
			m := &Manager{credentials: credentials, community: HubCommunity{Credentials: credentials}}
			connection := m.connectionReferenceFor(cred)
			page, err := m.CloudResources(t.Context(), id, connection, url.Values{"type": {"skill"}})
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("resource query error = %v, want %v", err, tc.wantErr)
			}
			if tc.wantErr == nil {
				if len(page.Items) != 1 || page.Items[0].ID != "review" {
					t.Fatalf("unexpected resource page: %+v", page)
				}
				_, selection, err := m.ResolveCloudResources(t.Context(), id, connection, "", []apitypes.ResourceReference{{Source: "skill", ID: "review"}})
				if err != nil || selection == nil || len(selection.Refs) != 1 || selection.Refs[0].Name != "Review" {
					t.Fatalf("unexpected resolved resource: %+v %v", selection, err)
				}
			}
		})
	}
}

func TestPersonalExecutorAnswersOverlappingResourceQueriesOnExistingWebSocket(t *testing.T) {
	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/agents/local":
			writeTestJSON(w, 200, map[string]any{"id": "local", "status": "running", "runtime": map[string]string{"name": "codex"}})
		case "/api/v1/agents/local/resources":
			if r.URL.Query().Get("search") == "first" {
				close(firstStarted)
				select {
				case <-releaseFirst:
				case <-r.Context().Done():
					return
				}
			}
			writeTestJSON(w, 200, ResourcePage{Items: []apitypes.AgentResourceSummary{}})
		default:
			t.Errorf("unexpected local HTTP route %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer local.Close()
	executor := Executor{Handler: &LocalExecutor{
		Client: apiclient.New(local.URL, "test", local.Client()), AgentID: "local",
		Personal: &PersonalSettings{ExecutionMode: ExecutionStandard},
	}}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	received := make(chan Frame, 2)
	wsServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upgrader := websocket.Upgrader{}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		var hello Frame
		if err := conn.ReadJSON(&hello); err != nil || !slices.Contains(hello.Capabilities, CapabilityResourceQuery) {
			t.Errorf("missing query capability: %+v %v", hello, err)
			return
		}
		if err := conn.WriteJSON(Frame{Type: "hello.ack", HeartbeatIntervalSeconds: 15}); err != nil {
			t.Error(err)
			return
		}
		if err := conn.WriteJSON(Frame{Type: "resources.query", ResponseID: "resource_first", ResourceQuery: "type=skill&pagination=cursor&search=first"}); err != nil {
			t.Error(err)
			return
		}
		select {
		case <-firstStarted:
		case <-ctx.Done():
			t.Error("first query did not reach the local API")
			return
		}
		if err := conn.WriteJSON(Frame{Type: "resources.query", ResponseID: "resource_second", ResourceQuery: "type=skill&pagination=cursor&search=second"}); err != nil {
			t.Error(err)
			return
		}
		var second Frame
		err = conn.ReadJSON(&second)
		close(releaseFirst)
		if err != nil {
			t.Error(err)
			return
		}
		received <- second
		var first Frame
		if err := conn.ReadJSON(&first); err != nil {
			t.Error(err)
			return
		}
		received <- first
	}))
	defer wsServer.Close()
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(wsServer.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = executor.serve(ctx, conn, "resource-fixture-instance", false)
	for _, id := range []string{"resource_second", "resource_first"} {
		select {
		case result := <-received:
			if result.Type != "resources.result" || result.ResponseID != id || result.Error != nil || len(result.ResourcePage) == 0 {
				t.Fatalf("invalid resource query response for %s: %+v", id, result)
			}
		default:
			t.Fatalf("WebSocket did not receive response for %s", id)
		}
	}
}
