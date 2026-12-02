package cloud

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"csgclaw/cli/command"
	"csgclaw/internal/participant"
	"csgclaw/internal/relay"
)

func TestCloudRecallAndRemoveWithoutCloning(t *testing.T) {
	t.Setenv("CSGCLAW_CALLER_AGENT_ID", "agent-manager")
	var added atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-CSGClaw-Caller-Agent") != "agent-manager" {
			t.Error("missing Manager identity")
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/relay/agents":
			fmt.Fprint(w, `{"data":[
				{"connection_id":"site","agent":{"id":"public","name":"Public Agent","visibility":"public"}},
				{"connection_id":"site","owned_by_current_user":true,"agent":{"id":"owned","name":"My Agent","visibility":"private"}}
			]}`)
		case r.Method == http.MethodPut && r.URL.Path == "/api/v1/relay/favorites":
			var request struct {
				AgentID      string `json:"agent_id"`
				ConnectionID string `json:"connection_id"`
				Added        bool   `json:"added"`
			}
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Errorf("decode recall request: %v", err)
				http.Error(w, "invalid request", http.StatusBadRequest)
				return
			}
			if request.AgentID != "owned" || request.ConnectionID != "site" {
				t.Errorf("unexpected recall request: %+v", request)
				http.Error(w, "invalid request", http.StatusBadRequest)
				return
			}
			added.Store(request.Added)
			fmt.Fprintf(w, `{"items":[{"agent_id":"owned","connection_id":"site","added":%t}]}`, request.Added)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/relay/favorites":
			if !added.Load() {
				fmt.Fprint(w, `{"items":[]}`)
				return
			}
			fmt.Fprint(w, `{"items":[{"agent_id":"owned","connection_id":"site","added":true}]}`)
		default:
			t.Errorf("unexpected recall request: %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	var owned []relay.CatalogEntry
	runCloud(t, server, &owned, "list", "--scope", "mine")
	if len(owned) != 1 || owned[0].Agent.ID != "owned" {
		t.Fatalf("unexpected owned agents: %+v", owned)
	}

	var recalled any
	runCloud(t, server, &recalled, "recall", "--id", owned[0].Agent.ID, "--connection-id", owned[0].ConnectionID)
	var saved []relay.CatalogEntry
	runCloud(t, server, &saved, "list", "--scope", "added")
	if len(saved) != 1 || saved[0].Agent.ID != "owned" {
		t.Fatalf("unexpected saved agents: %+v", saved)
	}
	runCloud(t, server, &recalled, "remove", "--id", owned[0].Agent.ID, "--connection-id", owned[0].ConnectionID)
	runCloud(t, server, &saved, "list", "--scope", "added")
	if len(saved) != 0 {
		t.Fatalf("removed agent still listed: %+v", saved)
	}
}

func TestCloudProfileAndResources(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		if r.Method != http.MethodGet || query.Get("connection_id") != "site" {
			t.Errorf("unexpected cloud read: %s %s", r.Method, r.URL)
			http.NotFound(w, r)
			return
		}
		switch r.URL.Path {
		case "/api/v1/relay/agents/cloud/profile":
			fmt.Fprint(w, `{"id":"worker","name":"Cloud Worker","instructions":"Summarize","runtime":"codex","model":"test-model"}`)
		case "/api/v1/relay/agents/cloud/resources":
			if query.Get("pagination") != "cursor" || query.Get("type") != "knowledge_base" || query.Get("limit") != "5" || query.Get("search") != "project notes" {
				t.Errorf("unexpected query: %s", r.URL.RawQuery)
			}
			switch query.Get("cursor") {
			case "":
				fmt.Fprint(w, `{"items":[{"id":"project1"}],"total":2,"next_cursor":"next/page+1","has_more":true}`)
			case "next/page+1":
				fmt.Fprint(w, `{"items":[{"id":"project2"}],"total":2,"has_more":false}`)
			default:
				t.Errorf("unexpected cursor: %q", query.Get("cursor"))
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	var profile relay.CloudProfile
	runCloud(t, server, &profile, "profile", "--id", "cloud", "--connection-id", "site")
	if profile.Instructions != "Summarize" || profile.Model != "test-model" {
		t.Fatalf("unexpected profile: %+v", profile)
	}
	args := []string{"resources", "--id", "cloud", "--connection-id", "site", "--type", "knowledge_base", "--limit", "5", "--search", "project notes"}
	var first, last relay.ResourcePage
	runCloud(t, server, &first, args...)
	if len(first.Items) != 1 || first.Items[0].ID != "project1" || !first.HasMore || first.NextCursor == "" {
		t.Fatalf("unexpected first page: %+v", first)
	}
	runCloud(t, server, &last, append(args, "--cursor", first.NextCursor)...)
	if len(last.Items) != 1 || last.Items[0].ID != "project2" || last.HasMore {
		t.Fatalf("unexpected last page: %+v", last)
	}
}

func TestCloudPublicationAndConfirmation(t *testing.T) {
	t.Setenv("CSGCLAW_CALLER_AGENT_ID", "agent-manager")
	var published atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/agents/worker":
			fmt.Fprint(w, `{"id":"worker","name":"Worker"}`)
		case "/api/v1/agents/worker/relay":
			switch r.Method {
			case http.MethodPost:
				var payload map[string]any
				if json.NewDecoder(r.Body).Decode(&payload) != nil || payload == nil || len(payload) != 0 {
					t.Error("publication must use current account, with an empty JSON object")
				}
				published.Store(true)
			case http.MethodDelete:
				if r.Header.Get("X-CSGClaw-Deletion-Confirmation") != "confirmed" {
					http.Error(w, "confirmation required", http.StatusForbidden)
					return
				}
				published.Store(false)
			}
			_ = json.NewEncoder(w).Encode(relay.PublicationStatus{Configured: true, Published: published.Load()})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	var status relay.PublicationStatus
	runCloud(t, server, &status, "publication", "--agent", "worker")
	if status.Published || !status.Configured {
		t.Fatalf("unexpected initial state: %+v", status)
	}
	runCloud(t, server, &status, "publish", "--agent", "worker")
	if !status.Published {
		t.Fatal("publication did not succeed")
	}
	var stdout bytes.Buffer
	run := &command.Context{Program: "csgclaw-cli", Stdout: &stdout, Stderr: &bytes.Buffer{}, HTTPClient: server.Client()}
	globals := command.GlobalOptions{Endpoint: server.URL}
	args := []string{"unpublish", "--agent", "worker"}
	if err := NewCmd().Run(t.Context(), run, append(args, "--request-confirmation", "--confirmation-locale", "zh"), globals); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout.String(), "delete-publication:worker") || !strings.Contains(stdout.String(), "确认撤下 worker") || !published.Load() {
		t.Fatalf("unexpected confirmation request: %s", stdout.String())
	}
	if err := NewCmd().Run(t.Context(), run, args, globals); err == nil || !published.Load() {
		t.Fatalf("unconfirmed request changed publication: %v", err)
	}
	runCloud(t, server, &status, append(args, "--confirmation-id", "confirmed")...)
	if status.Published || published.Load() {
		t.Fatal("confirmed withdrawal did not succeed")
	}
}

func TestCloudTemplateChecksSourceBeforeCloning(t *testing.T) {
	for _, tc := range []struct {
		name, template, catalog, repo, want string
		hubStatus                           int
	}{
		{
			name:      "authorized template",
			template:  `{"data":{"repo_path":"owner/reviewer"}}`,
			repo:      "owner/reviewer",
			want:      "owner/reviewer",
			hubStatus: http.StatusOK,
		},
		{
			name:      "template from catalog",
			template:  `{"data":null}`,
			catalog:   `{"data":[{"template_repo_path":"owner/researcher","agent":{"id":"example"}}]}`,
			repo:      "owner/researcher",
			want:      "owner/researcher",
			hubStatus: http.StatusOK,
		},
		{
			name:      "inaccessible catalog template",
			template:  `{"data":null}`,
			catalog:   `{"data":[{"template_repo_path":"owner/private","agent":{"id":"example"}}]}`,
			repo:      "owner/private",
			hubStatus: http.StatusForbidden,
		},
		{
			name:     "source agent id without a template",
			template: `{"data":null}`,
			catalog:  `{"data":[{"agent":{"id":"example","source_agent_id":"worker"}}]}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Errorf("unexpected mutating request: %s %s", r.Method, r.URL)
					http.NotFound(w, r)
					return
				}
				switch {
				case r.URL.Path == "/api/v1/relay/agents/example/template" && r.URL.Query().Get("connection_id") == "site":
					fmt.Fprint(w, tc.template)
				case tc.catalog != "" && r.URL.Path == "/api/v1/relay/agents" && r.URL.Query().Get("agent_id") == "example" && r.URL.Query().Get("connection_id") == "site":
					fmt.Fprint(w, tc.catalog)
				case tc.repo != "" && r.URL.Path == "/api/v1/hub/templates/"+url.PathEscape(tc.repo):
					w.WriteHeader(tc.hubStatus)
					if tc.hubStatus == http.StatusOK {
						_ = json.NewEncoder(w).Encode(map[string]string{"id": tc.repo})
					}
				default:
					t.Errorf("unexpected template request: %s %s", r.Method, r.URL)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()

			var result struct {
				Available bool   `json:"available"`
				RepoPath  string `json:"repo_path"`
			}
			runCloud(t, server, &result, "template", "--id", "example", "--connection-id", "site")
			if result.Available != (tc.want != "") || result.RepoPath != tc.want {
				t.Fatalf("unexpected template result: %+v", result)
			}
			if tc.want == "" {
				run := &command.Context{Program: "csgclaw-cli", Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}, HTTPClient: server.Client()}
				err := NewCmd().Run(t.Context(), run, []string{"clone", "--id", "example", "--connection-id", "site", "--name", "Copy"}, command.GlobalOptions{Endpoint: server.URL})
				if err == nil || !strings.Contains(err.Error(), "no accessible source template") {
					t.Fatalf("expected inaccessible template error, got %v", err)
				}
			}
		})
	}
}

func TestCloudCloneUsesReadableSourceTemplate(t *testing.T) {
	var checked atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/relay/agents/cloud/template":
			fmt.Fprint(w, `{"data":{"repo_path":"owner/template"}}`)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/hub/templates/owner%2Ftemplate":
			checked.Store(true)
			fmt.Fprint(w, `{"id":"owner/template"}`)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/channels/csgclaw/participants":
			var payload participant.CreateRequest
			err := json.NewDecoder(r.Body).Decode(&payload)
			if err != nil || !checked.Load() || payload.Name != "Copy" || payload.AgentBinding.Agent == nil || payload.AgentBinding.Agent.FromTemplate != "owner/template" {
				t.Errorf("unexpected clone request: %+v (%v)", payload, err)
			}
			fmt.Fprint(w, `{"id":"local-copy","name":"Copy","agent_id":"agent-copy"}`)
		default:
			t.Errorf("unexpected clone request: %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	var items []participant.Participant
	runCloud(t, server, &items, "clone", "--id", "cloud", "--connection-id", "site", "--name", "Copy")
	if len(items) != 1 || items[0].AgentID != "agent-copy" {
		t.Fatalf("unexpected local clone: %+v", items)
	}
}

func runCloud(t *testing.T, server *httptest.Server, result any, args ...string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	run := &command.Context{Program: "csgclaw-cli", Stdout: &stdout, Stderr: &stderr, HTTPClient: server.Client()}
	if err := NewCmd().Run(t.Context(), run, args, command.GlobalOptions{Endpoint: server.URL, Output: "json"}); err != nil {
		t.Fatalf("cloud %v: %v\n%s", args, err, stderr.String())
	}
	if err := json.Unmarshal(stdout.Bytes(), result); err != nil {
		t.Fatalf("decode cloud response %q: %v", stdout.String(), err)
	}
}
