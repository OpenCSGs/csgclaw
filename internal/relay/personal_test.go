package relay

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"csgclaw/internal/apiclient"
	"github.com/gorilla/websocket"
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

func TestPersonalRelayPreservesPendingPublicationAfterRepublishSaveFails(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/relay/v1/agents" || r.Method != http.MethodPost {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		writeTestJSON(w, http.StatusCreated, Publication{Agent: Agent{ID: testRelayID, Visibility: "private"}})
	}))
	defer server.Close()
	source := func() (SiteCredentials, error) {
		return SiteCredentials{Site: server.URL, Token: "test-token", User: "owner"}, nil
	}
	root := t.TempDir()
	m, err := NewManager(t.Context(), root, nil, WithCommunity(HubCommunity{Credentials: source}, source))
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	original := PublishRequest{
		Name: "Original", SourceAgentID: "local", Visibility: "private",
		Personal: &PersonalSettings{ExecutionMode: ExecutionStandard},
	}
	m.manifest.Agents[testRelayID] = original
	m.manifest.Catalog[testRelayID] = CatalogEntry{Agent: Agent{ID: testRelayID, Name: original.Name}}
	m.manifest.Pending[testRelayID] = true
	if err := m.saveLocked(); err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join(root, "publications.json")
	if err := os.Rename(manifest, manifest+".pending"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(manifest, 0700); err != nil {
		t.Fatal(err)
	}
	retry := original
	retry.Name = "Retry"
	if _, err := m.PublishPersonal(t.Context(), retry, ""); err == nil {
		t.Fatal("expected manifest save to fail")
	}
	if !m.manifest.Pending[testRelayID] {
		t.Fatal("republish rollback removed the existing pending state")
	}
	if m.manifest.Agents[testRelayID].Name != original.Name || m.manifest.Catalog[testRelayID].Agent.Name != original.Name {
		t.Fatal("republish rollback did not restore the previous publication")
	}
}

func TestPersonalRelayRetriesAfterFinalManifestSaveFails(t *testing.T) {
	manifest := filepath.Join(t.TempDir(), "publications.json")
	var registrations atomic.Int32
	upgrade := websocket.Upgrader{Subprotocols: []string{Subprotocol}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/relay/v1/agents" && r.Method == http.MethodPost:
			writeTestJSON(w, 201, Publication{Agent: Agent{ID: testRelayID, Visibility: "private"}})
		case r.URL.Path == "/api/v1/agent/instances" && r.Method == http.MethodPost:
			if registrations.Add(1) == 1 {
				if err := os.Rename(manifest, manifest+".pending"); err != nil {
					t.Error(err)
					w.WriteHeader(500)
					return
				}
				if err := os.Mkdir(manifest, 0700); err != nil {
					t.Error(err)
					w.WriteHeader(500)
					return
				}
			}
			writeTestJSON(w, 200, map[string]any{"data": CommunityInstance{
				ID: 42, Type: "csgclaw", Kind: "runtime", Source: "external", ContentID: testRelayID,
				Relay: &RelayRegistration{AgentID: testRelayID},
			}})
		case r.URL.Path == "/api/v1/relay/v1/agents/"+testRelayID+"/connect":
			conn, err := upgrade.Upgrade(w, r, nil)
			if err != nil {
				return
			}
			defer conn.Close()
			var hello Frame
			if conn.ReadJSON(&hello) != nil {
				return
			}
			if conn.WriteJSON(Frame{Type: "hello.ack", HeartbeatIntervalSeconds: 1, HeartbeatTimeoutSeconds: 5}) != nil {
				return
			}
			for {
				var frame Frame
				if conn.ReadJSON(&frame) != nil {
					return
				}
			}
		case r.URL.Path == "/api/v1/agents/local":
			writeTestJSON(w, 200, map[string]any{})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	source := func() (SiteCredentials, error) {
		return SiteCredentials{Site: server.URL, Token: "test-token", User: "owner"}, nil
	}
	m, err := NewManager(t.Context(), filepath.Dir(manifest), apiclient.New(server.URL, "", server.Client()), WithCommunity(HubCommunity{Credentials: source}, source))
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	req := PublishRequest{Name: "Local", SourceAgentID: "local", Personal: &PersonalSettings{ExecutionMode: ExecutionStandard}}
	if _, err := m.PublishPersonal(t.Context(), req, ""); err == nil {
		t.Fatal("expected final manifest save to fail")
	}
	m.mu.Lock()
	active := m.running[testRelayID] != nil && m.manifest.Pending[testRelayID]
	restoreErr := os.Remove(manifest)
	if restoreErr == nil {
		restoreErr = os.Rename(manifest+".pending", manifest)
	}
	m.mu.Unlock()
	if !active {
		t.Fatal("pending publication has no recovery worker")
	}
	if restoreErr != nil {
		t.Fatal(restoreErr)
	}

	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for {
		m.mu.Lock()
		pending := m.manifest.Pending[testRelayID]
		instance := m.manifest.Instances[req.SourceAgentID]
		m.mu.Unlock()
		if !pending && instance == 42 && registrations.Load() >= 2 {
			return
		}
		select {
		case <-timer.C:
			t.Fatal("publication did not recover after manifest storage became writable")
		case <-ticker.C:
		}
	}
}

func TestPersonalRelayRecoversPendingPublicationAfterStorageOutage(t *testing.T) {
	testPersonalRelayPendingWorker(t, false)
}

func TestPersonalRelayUnpublishStopsPendingWorkerEvenIfRemoteCleanupFails(t *testing.T) {
	testPersonalRelayPendingWorker(t, true)
}

func testPersonalRelayPendingWorker(t *testing.T, disconnect bool) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX directory permissions are required")
	}
	root := t.TempDir()
	defer func() { _ = os.Chmod(root, 0o700) }()
	var registrations atomic.Int32
	upgrade := websocket.Upgrader{Subprotocols: []string{Subprotocol}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/relay/v1/agents" && r.Method == http.MethodPost:
			writeTestJSON(w, 201, Publication{Agent: Agent{ID: testRelayID, Visibility: "private"}})
		case r.URL.Path == "/api/v1/agent/instances" && r.Method == http.MethodPost:
			if registrations.Add(1) == 1 {
				if err := os.Chmod(root, 0o500); err != nil {
					t.Error(err)
					w.WriteHeader(500)
					return
				}
			} else if disconnect {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			writeTestJSON(w, 200, map[string]any{"data": CommunityInstance{
				ID: 42, Type: "csgclaw", Kind: "runtime", Source: "external", ContentID: testRelayID,
				Relay: &RelayRegistration{AgentID: testRelayID},
			}})
		case r.URL.Path == "/api/v1/relay/v1/agents/"+testRelayID+"/connect":
			conn, err := upgrade.Upgrade(w, r, nil)
			if err != nil {
				return
			}
			defer conn.Close()
			var hello Frame
			if conn.ReadJSON(&hello) != nil {
				return
			}
			_ = conn.WriteJSON(Frame{Type: "hello.ack", HeartbeatIntervalSeconds: 1, HeartbeatTimeoutSeconds: 5})
			for {
				var frame Frame
				if conn.ReadJSON(&frame) != nil {
					return
				}
			}
		case r.URL.Path == "/api/v1/agents/local":
			writeTestJSON(w, 200, map[string]any{})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/agent/instances/42":
			writeTestJSON(w, 200, map[string]any{"data": CommunityInstance{ID: 42, Type: "csgclaw", Source: "external"}})
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/agent/instances/42":
			w.WriteHeader(http.StatusServiceUnavailable)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	source := func() (SiteCredentials, error) {
		return SiteCredentials{Site: server.URL, Token: "test-token", User: "owner"}, nil
	}
	m, err := NewManager(t.Context(), root, apiclient.New(server.URL, "", server.Client()), WithCommunity(HubCommunity{Credentials: source}, source))
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	req := PublishRequest{Name: "Local", SourceAgentID: "local", Personal: &PersonalSettings{ExecutionMode: ExecutionStandard}}
	if _, err := m.PublishPersonal(t.Context(), req, ""); err == nil {
		t.Fatal("expected final manifest save to fail")
	}
	m.mu.Lock()
	originalWorker := m.running[testRelayID]
	m.mu.Unlock()
	if originalWorker == nil {
		t.Fatal("pending publication has no worker")
	}
	// Allow the executor to fail and reach a registration retry before fixing storage.
	select {
	case <-originalWorker.done:
		t.Fatal("pending worker exited while storage was unavailable")
	case <-time.After(1500 * time.Millisecond):
	}
	m.mu.Lock()
	pending := m.manifest.Pending[testRelayID]
	ownsRecovery := m.running[testRelayID] == originalWorker && !originalWorker.connected
	m.mu.Unlock()
	if !pending || !ownsRecovery {
		t.Fatal("the original worker must still own the pending publication")
	}

	if err := os.Chmod(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if disconnect {
		if err := m.Unpublish(t.Context(), req.SourceAgentID); err == nil {
			t.Fatal("expected remote cleanup failure")
		}
		select {
		case <-originalWorker.done:
		default:
			t.Fatal("unpublish returned without joining the pending worker")
		}
		m.mu.Lock()
		worker, removing := m.running[testRelayID], m.manifest.Removing[req.SourceAgentID]
		m.mu.Unlock()
		if worker != nil || !removing {
			t.Fatal("expected pending remote cleanup with no live worker")
		}
		return
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		m.mu.Lock()
		pending = m.manifest.Pending[testRelayID]
		m.mu.Unlock()
		if !pending {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if pending {
		t.Fatal("pending publication did not recover after storage became writable")
	}
	deadline = time.Now().Add(5 * time.Second)
	connected := false
	for time.Now().Before(deadline) {
		m.mu.Lock()
		connected = m.running[testRelayID] == originalWorker && originalWorker.connected
		m.mu.Unlock()
		if connected {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !connected {
		t.Fatal("original worker did not reconnect its executor")
	}
	data, err := os.ReadFile(filepath.Join(root, "publications.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest relayManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	if _, ok := manifest.Agents[testRelayID]; !ok || registrations.Load() < 2 {
		t.Fatalf("recovered publication was not persisted: agents=%v registrations=%d", manifest.Agents, registrations.Load())
	}
}

func TestUpdatePersonalSettingsInPlace(t *testing.T) {
	owner := SiteCredentials{Site: "https://example.test", User: "alice"}
	original := &PersonalSettings{ExecutionMode: ExecutionStandard, KeepAwake: true}
	done := make(chan struct{})
	run := &managedExecutor{personal: original, connected: true, wake: &wakeLock{done: done, cancel: func() { close(done) }}}
	m := &Manager{ctx: t.Context(), root: t.TempDir(), boundSite: owner.Site, boundUser: owner.User, running: map[string]*managedExecutor{testRelayID: run}}
	m.manifest.Agents = map[string]PublishRequest{testRelayID: {SourceAgentID: "local", Personal: original}}
	if _, err := m.UpdatePersonalSettings("local", SiteCredentials{Site: owner.Site, User: "other"}, ExecutionReadOnly, nil); err == nil {
		t.Fatal("accepted different account")
	}
	next, err := m.UpdatePersonalSettings("local", owner, ExecutionReadOnly, nil)
	if err != nil || !next.KeepAwake || !run.awake() || run.personal.ExecutionMode != ExecutionReadOnly || original.ExecutionMode != ExecutionStandard {
		t.Fatalf("mode update failed: %+v %v", next, err)
	}
	off := false
	root := m.root
	m.root = filepath.Join(root, "publications.json")
	if _, err = m.UpdatePersonalSettings("local", owner, "", &off); err == nil || !run.awake() || !run.personal.KeepAwake || !m.manifest.Agents[testRelayID].Personal.KeepAwake {
		t.Fatal("failed save changed policy")
	}
	m.root = root
	next, err = m.UpdatePersonalSettings("local", owner, "", &off)
	if err != nil || next.ExecutionMode != ExecutionReadOnly || next.KeepAwake || run.awake() || m.running[testRelayID] != run || !run.connected {
		t.Fatalf("wake update failed: %+v %v", next, err)
	}
	data, err := os.ReadFile(filepath.Join(root, "publications.json"))
	var persisted relayManifest
	if err != nil || json.Unmarshal(data, &persisted) != nil || *persisted.Agents[testRelayID].Personal != next {
		t.Fatal("settings not persisted")
	}
}

func TestPersonalModeChangesBetweenTurns(t *testing.T) {
	type turn struct {
		Path  string
		Relay map[string]string `json:"relay_turn"`
	}
	calls := make(chan turn, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var c turn
		if err := json.NewDecoder(r.Body).Decode(&c); err != nil {
			t.Error(err)
		}
		c.Path = r.URL.Path
		calls <- c
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"completed"}`))
	}))
	defer server.Close()
	policy := &PersonalSettings{ExecutionMode: ExecutionStandard}
	e := &LocalExecutor{Client: apiclient.New(server.URL, "", server.Client()), Scope: "scope", AgentID: "local", Personal: policy, currentPolicy: func() *PersonalSettings { return policy }}
	var previous turn
	for _, mode := range []string{ExecutionStandard, ExecutionReadOnly} {
		policy = &PersonalSettings{ExecutionMode: mode}
		result := e.Execute(t.Context(), Frame{SessionID: "same", TranscriptID: "same", ResponseID: "resp_test", Input: json.RawMessage(`"hi"`)})
		select {
		case got := <-calls:
			if got.Relay["execution_mode"] != mode || got.Path == previous.Path || got.Relay["transcript_id"] == previous.Relay["transcript_id"] {
				t.Fatalf("unexpected turn: %+v", got)
			}
			previous = got
		default:
			t.Fatalf("missing request: %+v", result.Error)
		}
	}
}

func TestPersonalStoppedExecutorRequiresReconnect(t *testing.T) {
	m := &Manager{failures: map[string]string{testRelayID: executorStoppedMessage}}
	m.manifest.Agents = map[string]PublishRequest{testRelayID: {SourceAgentID: "local"}}
	if !m.Status(t.Context(), "local").ReconnectRequired {
		t.Fatal("lost terminal failure during status lookup")
	}
	delete(m.failures, testRelayID)
	if m.Status(t.Context(), "local").ReconnectRequired {
		t.Fatal("status lookup failure should not require reconnect")
	}
}
