package relay

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestChangeAccountDisconnectsEveryPublicationBeforeCommit(t *testing.T) {
	const secondRelayID = "agt_1123456789abcdef01234567"
	var credential atomic.Value
	var denyAlpha atomic.Bool
	var remoteFailure atomic.Bool
	remoteFailure.Store(true)
	var mu sync.Mutex
	removed := map[string]bool{}
	old := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer old-token" {
			t.Errorf("cleanup used credentials other than the old account")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/agent/instances/"):
			writeTestJSON(w, 200, map[string]any{"data": CommunityInstance{Type: "csgclaw", Source: "external"}})
		case r.Method == http.MethodDelete:
			if denyAlpha.Load() && r.URL.Path == "/api/v1/agent/instances/41" {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			if remoteFailure.Load() {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			mu.Lock()
			removed[r.URL.Path] = true
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer old.Close()
	next := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer next-token" {
			t.Error("new site did not receive the new account credentials")
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/relay/v1/agents":
			writeTestJSON(w, 201, Publication{Agent: Agent{ID: testRelayID, Visibility: "private"}})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/agent/instances":
			writeTestJSON(w, 200, map[string]any{"data": CommunityInstance{ID: 99, Type: "csgclaw", Kind: "runtime", Source: "external", ContentID: testRelayID, Relay: &RelayRegistration{AgentID: testRelayID}}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer next.Close()

	credential.Store(SiteCredentials{Site: old.URL, User: "alice", Token: "old-token"})
	source := func() (SiteCredentials, error) { return credential.Load().(SiteCredentials), nil }
	root := t.TempDir()
	writeAccountTestManifest(t, root, relayManifest{
		Site: old.URL, User: "alice",
		Agents:    map[string]PublishRequest{testRelayID: {SourceAgentID: "alpha"}, secondRelayID: {SourceAgentID: "beta"}},
		Instances: map[string]int64{"alpha": 41, "beta": 42},
	})
	m, err := NewManager(t.Context(), root, nil, WithCommunity(HubCommunity{}, source))
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	commit := func() error {
		mu.Lock()
		defer mu.Unlock()
		for _, path := range []string{
			"/api/v1/agent/instances/41", "/api/v1/agent/instances/42",
			"/api/v1/relay/v1/agents/" + testRelayID, "/api/v1/relay/v1/agents/" + secondRelayID,
		} {
			if !removed[path] {
				t.Fatalf("committed credentials before deleting %s", path)
			}
		}
		credential.Store(SiteCredentials{Site: next.URL, User: "bob", Token: "next-token"})
		return nil
	}
	if err := m.ChangeAccount(t.Context(), next.URL, "bob", commit); !errors.Is(err, ErrDisconnectForAccountChange) {
		t.Fatalf("wanted retriable cleanup failure, got %v", err)
	}
	if err := m.ChangeAccount(t.Context(), old.URL+"/", "alice", func() error { return nil }); err != nil || !m.HasSiteBinding() {
		t.Fatalf("same-account reauthorization changed binding: %v", err)
	}
	remoteFailure.Store(false)
	denyAlpha.Store(true)
	if err := m.ChangeAccount(t.Context(), next.URL, "bob", commit); !errors.Is(err, ErrDisconnectForAccountChange) {
		t.Fatalf("expected retry after forbidden deletion, got %v", err)
	}
	mu.Lock()
	cleanedBeta := removed["/api/v1/relay/v1/agents/"+secondRelayID]
	mu.Unlock()
	if !cleanedBeta || !m.HasSiteBinding() {
		t.Fatal("expected beta removed and alpha retained for retry")
	}
	denyAlpha.Store(false)
	if err := m.ChangeAccount(t.Context(), next.URL, "bob", commit); err != nil {
		t.Fatal(err)
	}
	if m.HasSiteBinding() || m.Status(t.Context(), "beta").CanUnpublish {
		t.Fatal("old account still occupies the publication slots")
	}
	if _, err := m.PublishPersonal(t.Context(), PublishRequest{
		Name: "Alpha", SourceAgentID: "alpha", Personal: &PersonalSettings{ExecutionMode: ExecutionStandard},
	}, ""); err != nil {
		t.Fatalf("could not connect on the new site: %v", err)
	}
}

func TestChangeAccountDetachesLegacyForeignBindingOnLogout(t *testing.T) {
	root := t.TempDir()
	writeAccountTestManifest(t, root, relayManifest{
		Site: "https://original.test", User: "alice",
		Agents:    map[string]PublishRequest{testRelayID: {SourceAgentID: "alpha"}},
		Instances: map[string]int64{"alpha": 42},
	})
	var outbound atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		outbound.Add(1)
		http.NotFound(w, r)
	}))
	defer server.Close()
	credentials := func() (SiteCredentials, error) {
		return SiteCredentials{Site: server.URL, User: "bob", Token: "new-token"}, nil
	}
	m, err := NewManager(t.Context(), root, nil, WithCommunity(HubCommunity{}, credentials))
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if err := m.ChangeAccount(t.Context(), "", "", func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if outbound.Load() != 0 || m.HasSiteBinding() || m.Status(t.Context(), "alpha").CanUnpublish {
		t.Fatal("legacy release used current credentials remotely or kept the old binding")
	}
	data, err := os.ReadFile(filepath.Join(root, "publications.json"))
	var saved relayManifest
	if err != nil || json.Unmarshal(data, &saved) != nil || saved.Site != "" || len(saved.Agents) != 0 || !saved.StartupPublicationCancelled["alpha"] {
		t.Fatalf("legacy cleanup was not persisted: %v, %+v", err, saved)
	}
}

func writeAccountTestManifest(t *testing.T, root string, manifest relayManifest) {
	t.Helper()
	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "publications.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestUnauthorizedCleanupWaitsForOriginalLogin(t *testing.T) {
	var deletes atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Header.Get("Authorization") {
		case "Bearer expired":
			w.WriteHeader(http.StatusUnauthorized)
			return
		case "Bearer refreshed":
		default:
			t.Error("cleanup used unrelated login")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if r.Method == http.MethodGet {
			writeTestJSON(w, 200, map[string]any{"data": CommunityInstance{Type: "csgclaw", Source: "external"}})
			return
		}
		if r.Method == http.MethodDelete {
			deletes.Add(1)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	root := t.TempDir()
	writeAccountTestManifest(t, root, relayManifest{Site: server.URL, User: "alice", Instances: map[string]int64{"alpha": 42}, Agents: map[string]PublishRequest{testRelayID: {SourceAgentID: "alpha"}}, Removing: map[string]bool{"alpha": true}})
	var login atomic.Value
	login.Store(SiteCredentials{Site: server.URL, User: "alice", Token: "expired"})
	source := func() (SiteCredentials, error) {
		c := login.Load().(SiteCredentials)
		if c.User == "" {
			return c, ErrSiteLoginRequired
		}
		return c, nil
	}
	open := func() *Manager {
		m, err := NewManager(t.Context(), root, nil, WithCommunity(HubCommunity{}, source))
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	m := open()
	change := func(next SiteCredentials) {
		t.Helper()
		if err := m.ChangeAccount(t.Context(), next.Site, next.User, func() error { login.Store(next); return nil }); err != nil {
			t.Fatal(err)
		}
	}
	change(SiteCredentials{})
	m.Close()
	m = open()
	defer m.Close()
	if m.HasSiteBinding() || len(m.manifest.DeferredCleanup) != 1 {
		t.Fatal("expected only a deferred cleanup after restart")
	}
	change(SiteCredentials{Site: server.URL, User: "bob", Token: "other"})
	change(SiteCredentials{Site: "https://other.test", User: "alice", Token: "other"})
	if deletes.Load() != 0 || len(m.manifest.DeferredCleanup) != 1 {
		t.Fatal("unrelated login consumed cleanup")
	}
	change(SiteCredentials{Site: server.URL, User: "alice", Token: "refreshed"})
	if deletes.Load() != 2 || len(m.manifest.DeferredCleanup) != 0 {
		t.Fatalf("cleanup incomplete, deletes=%d", deletes.Load())
	}
}
