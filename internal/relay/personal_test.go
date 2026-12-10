package relay

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestPersonalRelayRegistrationStaysPrivate(t *testing.T) {
	for _, public := range []bool{false, true} {
		name := "private registration"
		if public {
			name = "community returned a public record"
		}
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/api/v1/relay/v1/agents" && r.Method == http.MethodPost:
					var body map[string]any
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["visibility"] != "private" || body["personal"] != nil {
						t.Errorf("invalid private relay request: %v (%v)", body, err)
					}
					writeTestJSON(w, 201, Publication{Agent: Agent{ID: testRelayID, Visibility: "private"}})
				case r.URL.Path == "/api/v1/agent/instances" && r.Method == http.MethodPost:
					var body map[string]any
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["public"] != false {
						t.Errorf("invalid private community request: %v (%v)", body, err)
					}
					writeTestJSON(w, 200, map[string]any{"data": CommunityInstance{
						ID: 42, Type: "csgclaw", Kind: "runtime", Source: "external", Public: public, ContentID: testRelayID,
						Relay: &RelayRegistration{AgentID: testRelayID},
					}})
				default:
					w.WriteHeader(404)
				}
			}))
			defer server.Close()
			source := func() (SiteCredentials, error) {
				return SiteCredentials{Site: server.URL, Token: "test-token", User: "owner"}, nil
			}
			m, err := NewManager(t.Context(), t.TempDir(), nil, WithCommunity(HubCommunity{Credentials: source}, source))
			if err != nil {
				t.Fatal(err)
			}
			defer m.Close()

			req := PublishRequest{Name: "Local", SourceAgentID: "local", Personal: &PersonalSettings{ExecutionMode: ExecutionReadOnly}}
			_, err = m.PublishPersonal(t.Context(), req, "")
			if (err != nil) != public {
				t.Fatalf("publication error = %v, upstream public = %v", err, public)
			}
			status := m.Status(t.Context(), "local")
			if status.Published == public || status.Personal == nil || *status.Personal != *req.Personal {
				t.Fatalf("unexpected private publication state: %+v", status)
			}
		})
	}
}
