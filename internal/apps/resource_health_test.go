package apps

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestResourceHealthWithoutAgentAndAcrossRestart(t *testing.T) {
	for _, appID := range []string{"gitlab", "feishu"} {
		t.Run(appID, func(t *testing.T) {
			upstream := upstreamServer(t)
			s := newTestService(t, Options{})
			resource, err := s.Create(t.Context(), "", CreateRequest{Kind: KindMCP, AppID: appID, Name: "Independent", Config: Config{URL: upstream.URL, AuthMode: "bearer"}, Credentials: Credentials{Token: "fixture"}})
			if err != nil {
				t.Fatal(err)
			}
			checked, err := s.CheckResource(t.Context(), resource.InstallationID, false)
			if err != nil || checked.Status != "connected" || len(checked.Tools) == 0 || len(checked.Bindings) != 0 {
				t.Fatalf("independent health = %+v; err=%v", checked, err)
			}
			if !checked.UpdatedAt.Equal(resource.UpdatedAt) {
				t.Fatal("health check changed configuration revision")
			}
			s.mu.Lock()
			first := s.entries[resource.InstallationID].resourceHealth
			s.mu.Unlock()
			if _, err := s.CheckResource(t.Context(), resource.InstallationID, false); err != nil {
				t.Fatal(err)
			}
			s.mu.Lock()
			cached := s.entries[resource.InstallationID].resourceHealth
			s.mu.Unlock()
			if cached != first {
				t.Fatal("fresh resource health was not cached")
			}
			restored, err := NewService(s.path, Options{})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = restored.Close() })
			items, err := restored.CheckResources(t.Context())
			if err != nil || len(items) != 1 || items[0].Status != "connected" {
				t.Fatalf("restored health = %+v; err=%v", items, err)
			}
			upstream.Close()
			checked, err = s.CheckResource(t.Context(), resource.InstallationID, true)
			if err != nil || checked.Status != "error" || checked.LastErrorCode == "" {
				t.Fatalf("failed health = %+v; err=%v", checked, err)
			}
		})
	}
}

func TestCLIResourceHealthUsesAuthorizationState(t *testing.T) {
	s, _, id := newCLIFixture(t)
	op := startCLITest(t, s, id, "connect", "health-connect")
	if got := waitCLIOperation(t, s, id, op); got.Status != "completed" {
		t.Fatalf("operation=%+v", got)
	}
	checked, err := s.CheckResource(t.Context(), id, true)
	if err != nil || checked.Status != "connected" || !checked.Authorized {
		t.Fatalf("health=%+v err=%v", checked, err)
	}
	s.mu.Lock()
	health := s.entries[id].resourceHealth
	s.mu.Unlock()
	if health != nil {
		t.Fatal("CLI resource was passed to MCP discovery")
	}
}

func TestResourceHealthAuthorizationAndStaleSaveValidation(t *testing.T) {
	upstream := upstreamServer(t)
	s := newTestService(t, Options{})
	resource, err := s.Create(t.Context(), "", CreateRequest{AppID: "gitlab", Name: "Independent", Config: Config{URL: upstream.URL, AuthMode: "bearer"}, Credentials: Credentials{Token: "fixture"}})
	if err != nil {
		t.Fatal(err)
	}
	unauthorized := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) }))
	defer unauthorized.Close()
	config := resource.Config
	config.URL = unauthorized.URL
	if _, err := s.Update(t.Context(), "", resource.InstallationID, UpdateRequest{Config: &config}); err != nil {
		t.Fatal(err)
	}
	stale, err := s.RecordResourceProbe(resource, ProbeResult{Connected: true})
	if err != nil || stale.Status == "connected" {
		t.Fatalf("stale validation accepted: %+v, %v", stale, err)
	}
	checked, err := s.CheckResource(t.Context(), resource.InstallationID, true)
	if err != nil || checked.Status != "authorization_required" || checked.LastErrorHTTPStatus != 401 {
		t.Fatalf("auth status = %+v, %v", checked, err)
	}
}

func TestSaveProbeCannotRestoreHealthAfterCredentialsChange(t *testing.T) {
	for _, invalidate := range []string{"platform", "connector"} {
		t.Run(invalidate, func(t *testing.T) {
			upstream := upstreamServer(t)
			s := newTestService(t, Options{})
			resource, err := s.Create(t.Context(), "", CreateRequest{AppID: "gitlab", Name: "Independent", Config: Config{URL: upstream.URL, AuthMode: "bearer"}, Credentials: Credentials{Token: "fixture"}})
			if err != nil {
				t.Fatal(err)
			}
			probe, err := s.Probe(t.Context(), "", ProbeRequest{AppID: "gitlab", Config: resource.Config, Credentials: Credentials{Token: "fixture"}})
			if err != nil {
				t.Fatal(err)
			}
			valid, err := s.RecordResourceProbe(resource, probe)
			if err != nil || valid.Status != "connected" {
				t.Fatalf("current probe rejected: %s %v", valid.Status, err)
			}
			// Simulate a save-time probe that finishes immediately before an account or PAT change.
			if invalidate == "platform" {
				if err := s.RefreshPlatformCredentials(t.Context()); err != nil {
					t.Fatal(err)
				}
			} else {
				s.InvalidateConnector("gitlab")
			}
			// Creation can commit after the account change while its earlier probe is pending.
			savedAfterChange, err := s.Create(t.Context(), "", CreateRequest{AppID: "gitlab", Name: "Saved after change", Config: resource.Config, Credentials: Credentials{Token: "fixture"}})
			if err != nil {
				t.Fatal(err)
			}
			stale, err := s.RecordResourceProbe(savedAfterChange, probe)
			if err != nil || stale.Status == "connected" {
				t.Fatalf("stale probe accepted: %s %v", stale.Status, err)
			}
			fresh, err := s.Probe(t.Context(), "", ProbeRequest{AppID: "gitlab", Config: resource.Config, Credentials: Credentials{Token: "fixture"}})
			if err != nil {
				t.Fatal(err)
			}
			checked, err := s.RecordResourceProbe(savedAfterChange, fresh)
			if err != nil || checked.Status != "connected" {
				t.Fatalf("fresh probe rejected: %s %v", checked.Status, err)
			}
		})
	}
}

func TestResourceHealthHonorsConfiguredTimeouts(t *testing.T) {
	for _, method := range []string{"initialize", "tools/list"} {
		t.Run(method, func(t *testing.T) {
			t.Parallel()
			upstream := upstreamServer(t)
			target, err := url.Parse(upstream.URL)
			if err != nil {
				t.Fatal(err)
			}
			proxy := httputil.NewSingleHostReverseProxy(target)
			delayed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPost {
					body, err := io.ReadAll(r.Body)
					if err != nil {
						t.Error(err)
						return
					}
					r.Body = io.NopCloser(bytes.NewReader(body))
					if bytes.Contains(body, []byte(`"method":"`+method+`"`)) {
						select {
						case <-time.After(11 * time.Second):
						case <-r.Context().Done():
							return
						}
					}
				}
				proxy.ServeHTTP(w, r)
			}))
			defer delayed.Close()
			s := newTestService(t, Options{})
			resource, err := s.Create(t.Context(), "", CreateRequest{AppID: "gitlab", Name: "Slow service", Config: Config{URL: delayed.URL, AuthMode: "bearer", StartupTimeoutSec: 30, ToolTimeoutSec: 30}, Credentials: Credentials{Token: "fixture"}})
			if err != nil {
				t.Fatal(err)
			}
			checked, err := s.CheckResource(t.Context(), resource.InstallationID, false)
			if err != nil || checked.Status != "connected" || len(checked.Tools) == 0 {
				t.Fatalf("configured timeout ignored: status=%s tools=%d err=%v", checked.Status, len(checked.Tools), err)
			}
		})
	}
}

func TestSaveProbeSurvivesOnlyItsOwnConnectorRotation(t *testing.T) {
	for _, rotation := range []string{"own", "before", "after", "other-connector"} {
		t.Run(rotation, func(t *testing.T) {
			upstream := upstreamServer(t)
			s := newTestService(t, Options{ResolveConnectorHTTP: func(context.Context, string, string, Config) (ConnectorHTTPConfig, error) {
				return ConnectorHTTPConfig{Endpoint: upstream.URL, Token: "fixture", TokenHeader: "Authorization", TokenPrefix: "Bearer "}, nil
			}})
			cfg := Config{URL: upstream.URL, AuthMode: "connector", ConnectorID: "gitlab", GitLabBaseURL: "https://gitlab.example.test"}
			resource, err := s.Create(t.Context(), "", CreateRequest{AppID: "gitlab", Name: "Managed", Config: cfg})
			if err != nil {
				t.Fatal(err)
			}
			probe, err := s.Probe(t.Context(), "", ProbeRequest{AppID: "gitlab", Config: cfg})
			if err != nil {
				t.Fatal(err)
			}
			if rotation == "before" {
				s.InvalidateConnector("gitlab")
			}
			connectorID := "gitlab"
			if rotation == "other-connector" {
				connectorID = "feishu"
			}
			if err := s.RefreshConnectorAfterProbe(t.Context(), connectorID, &probe); err != nil {
				t.Fatal(err)
			}
			if rotation == "after" {
				s.InvalidateConnector("gitlab")
			}
			checked, err := s.RecordResourceProbe(resource, probe)
			if err != nil {
				t.Fatal(err)
			}
			if (checked.Status == "connected") != (rotation == "own") {
				t.Fatalf("rotation=%s status=%s", rotation, checked.Status)
			}
		})
	}
}

func TestListResourcesDoesNotWaitForDiscovery(t *testing.T) {
	upstream := upstreamServer(t)
	target, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	proxy := httputil.NewSingleHostReverseProxy(target)
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	delayed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case started <- struct{}{}:
		default:
		}
		select {
		case <-release:
			proxy.ServeHTTP(w, r)
		case <-r.Context().Done():
		}
	}))
	defer delayed.Close()
	defer close(release)
	s := newTestService(t, Options{})
	resource, err := s.Create(t.Context(), "", CreateRequest{AppID: "gitlab", Name: "Slow discovery", Config: Config{URL: delayed.URL, AuthMode: "bearer"}, Credentials: Credentials{Token: "fixture"}})
	if err != nil {
		t.Fatal(err)
	}
	request, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		items, err := s.ListResources(request)
		if err == nil && (len(items) != 1 || items[0].InstallationID != resource.InstallationID) {
			err = fmt.Errorf("saved resource missing: %+v", items)
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("list waited for discovery")
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("background discovery did not start")
	}
	cancel() // The HTTP request is finished; the service still owns discovery.
	// Closing the service must cancel discovery without waiting for the upstream.
	closed := make(chan struct{})
	go func() { _ = s.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("service close did not cancel discovery")
	}
}

func TestResourceDiscoverySurvivesListRequest(t *testing.T) {
	upstream := upstreamServer(t)
	target, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	proxy := httputil.NewSingleHostReverseProxy(target)
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	delayed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case started <- struct{}{}:
		default:
		}
		<-release
		proxy.ServeHTTP(w, r)
	}))
	defer delayed.Close()
	s := newTestService(t, Options{})
	resource, err := s.Create(t.Context(), "", CreateRequest{AppID: "gitlab", Name: "Background discovery", Config: Config{URL: delayed.URL, AuthMode: "bearer"}, Credentials: Credentials{Token: "fixture"}})
	if err != nil {
		close(release)
		t.Fatal(err)
	}
	request, cancel := context.WithCancel(t.Context())
	if _, err := s.ListResources(request); err != nil {
		close(release)
		cancel()
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		close(release)
		cancel()
		t.Fatal("discovery did not start")
	}
	cancel()
	close(release)
	deadline := time.Now().Add(2 * time.Second)
	for {
		item, err := s.Get(t.Context(), "", resource.InstallationID)
		if err != nil {
			t.Fatal(err)
		}
		if item.Status == "connected" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("request cancellation stopped discovery: status=%s", item.Status)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestBackgroundDiscoveryChecksNewRevisionAfterOlderProbe(t *testing.T) {
	ctx := t.Context()
	upstream := upstreamServer(t)
	oldStarted := make(chan struct{}, 1)
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	oldServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case oldStarted <- struct{}{}:
		default:
		}
		select {
		case <-release:
			upstream.Config.Handler.ServeHTTP(w, r)
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(oldServer.Close)
	defer unblock()
	wakeHandled := make(chan struct{}, 1)
	witness := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case wakeHandled <- struct{}{}:
		default:
		}
		upstream.Config.Handler.ServeHTTP(w, r)
	}))
	t.Cleanup(witness.Close)
	s := newTestService(t, Options{})
	config := Config{URL: oldServer.URL, AuthMode: "bearer"}
	credentials := Credentials{Token: "fixture"}
	resource, err := s.Create(ctx, "", CreateRequest{AppID: "gitlab", Name: "Changing GitLab", Config: config, Credentials: credentials})
	if err != nil {
		t.Fatal(err)
	}
	quick := ProbeResult{Connected: true, ToolsUnchecked: true}
	if _, err := s.RecordResourceProbe(resource, quick); err != nil {
		t.Fatal(err)
	}
	select {
	case <-oldStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("old revision probe did not start")
	}

	config.URL = upstream.URL
	updated, err := s.UpdateResourceAt(ctx, resource.InstallationID, UpdateRequest{Config: &config}, resource.UpdatedAt)
	if err != nil {
		t.Fatal(err)
	}
	config.URL = witness.URL
	if _, err := s.Create(ctx, "", CreateRequest{AppID: "gitlab", Name: "Wake witness", Config: config, Credentials: credentials}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RecordResourceProbe(updated, quick); err != nil {
		t.Fatal(err)
	}
	select {
	case <-wakeHandled:
	case <-time.After(2 * time.Second):
		t.Fatal("save wake did not run while the old revision was pending")
	}
	unblock()
	// Use Get rather than ListResources so the assertion cannot wake discovery.
	deadline := time.Now().Add(2 * time.Second)
	for {
		item, err := s.Get(ctx, "", resource.InstallationID)
		if err != nil {
			t.Fatal(err)
		}
		if item.Status == "connected" && item.UpdatedAt.Equal(updated.UpdatedAt) && len(item.Tools) != 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("new revision was not checked: status=%s tools=%d", item.Status, len(item.Tools))
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestBackgroundDiscoveryChecksRotatedCredentials(t *testing.T) {
	ctx := t.Context()
	upstream := upstreamServer(t)
	oldStarted := make(chan struct{}, 1)
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	defer unblock()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "Bearer old-fixture" {
			select {
			case oldStarted <- struct{}{}:
			default:
			}
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		}
		upstream.Config.Handler.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	var rotated atomic.Bool
	s := newTestService(t, Options{ResolveConnectorHTTP: func(context.Context, string, string, Config) (ConnectorHTTPConfig, error) {
		token := "old-fixture"
		if rotated.Load() {
			token = "new-fixture"
		}
		return ConnectorHTTPConfig{Endpoint: server.URL, Token: token, TokenHeader: "Authorization", TokenPrefix: "Bearer "}, nil
	}})
	resource, err := s.Create(ctx, "", CreateRequest{AppID: "gitlab", Name: "Rotating GitLab",
		Config: Config{URL: server.URL, AuthMode: "connector", GitLabBaseURL: "https://gitlab.example"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ListResources(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-oldStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("old credential probe did not start")
	}
	rotated.Store(true)
	s.InvalidateConnector("gitlab")
	unblock()

	deadline := time.Now().Add(2 * time.Second)
	for {
		item, err := s.Get(ctx, "", resource.InstallationID)
		if err != nil {
			t.Fatal(err)
		}
		if item.Status == "connected" && len(item.Tools) > 0 && item.UpdatedAt.Equal(resource.UpdatedAt) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("probe did not retry after credentials changed: status=%s", item.Status)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
