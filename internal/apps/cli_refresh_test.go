package apps

import (
	"context"
	"testing"
	"time"
)

func TestFeishuRefreshSurvivesCancelledResourceList(t *testing.T) {
	for _, source := range []string{"connected", "migrated"} {
		t.Run(source, func(t *testing.T) {
			s, f, id := newCLIFixture(t)
			if op := waitCLIOperation(t, s, id, startCLITest(t, s, id, "connect", "connect")); op.Status != "completed" {
				t.Fatal(op.Status)
			}
			const agentID = "agent-manager"
			binding, err := s.Bind(t.Context(), agentID, BindRequest{ResourceID: id})
			if err != nil {
				t.Fatal(err)
			}
			initial := waitCLIBinding(t, s, binding.InstallationID, agentID)
			if initial.Status != "connected" {
				t.Fatal(initial.Status)
			}

			entered := make(chan context.Context, 1)
			release := make(chan struct{}, 1)
			defer close(release)
			f.runtime.mu.Lock()
			f.runtime.beforeApply = func(ctx context.Context) error {
				entered <- ctx
				select {
				case <-release:
				case <-ctx.Done():
				}
				return ctx.Err()
			}
			f.runtime.mu.Unlock()
			f.mu.Lock()
			f.user, f.botExpired = false, true
			f.mu.Unlock()
			if err := s.editCLI(id, func(r *record) error {
				r.CheckedAt = time.Time{}
				if source == "migrated" {
					r.CLI.Operation = nil
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}

			request, cancel := context.WithCancel(t.Context())
			defer cancel()
			var items []Installation
			listed := make(chan error, 1)
			go func() {
				var listErr error
				items, listErr = s.ListResources(request)
				listed <- listErr
			}()
			select {
			case err := <-listed:
				if err != nil {
					t.Fatal(err)
				}
				if len(items) != 1 || items[0].Revision != initial.Revision {
					t.Fatal("expected the cached resource revision")
				}
			case <-time.After(2 * time.Second):
				t.Fatal("resource list waited for the runtime update")
			}
			select {
			case update := <-entered:
				cancel()
				if update.Err() != nil || s.CheckCLIReady(agentID) == nil {
					t.Fatal("refresh must remain active and block execution until cleanup completes")
				}
			case <-time.After(5 * time.Second):
				t.Fatal("refresh did not reach the runtime")
			}
			release <- struct{}{}
			got := waitCLIBinding(t, s, binding.InstallationID, agentID)
			if got.Status != "needs_configuration" || got.Revision <= initial.Revision || got.AppliedRevision != got.Revision || s.CheckCLIReady(agentID) != nil {
				t.Fatalf("binding status=%s applied=%d revision=%d error=%s", got.Status, got.AppliedRevision, got.Revision, got.LastErrorCode)
			}
		})
	}
}

func TestFeishuRefreshRetriesOnlyFailedBindings(t *testing.T) {
	t.Run("transient", func(t *testing.T) { testFeishuRefreshRetry(t, false) })
	t.Run("persistent", func(t *testing.T) { testFeishuRefreshRetry(t, true) })
}

func testFeishuRefreshRetry(t *testing.T, persistent bool) {
	s, f, id := newCLIFixture(t)
	if op := waitCLIOperation(t, s, id, startCLITest(t, s, id, "connect", "connect")); op.Status != "completed" {
		t.Fatal(op.Status)
	}
	bindings := map[string]string{}
	for _, agent := range []string{"manager", "peer"} {
		b, err := s.Bind(t.Context(), agent, BindRequest{ResourceID: id})
		if err != nil {
			t.Fatal(err)
		}
		if got := waitCLIBinding(t, s, b.InstallationID, agent); got.Status != "connected" {
			t.Fatal(got.Status)
		}
		bindings[agent] = b.InstallationID
	}
	f.runtime.mu.Lock()
	f.runtime.running["manager"] = true
	f.runtime.fail = "stop:manager"
	f.runtime.mu.Unlock()
	f.mu.Lock()
	f.user, f.botExpired = false, true
	f.mu.Unlock()
	if err := s.editCLI(id, func(r *record) error { r.CheckedAt = time.Time{}; return nil }); err != nil {
		t.Fatal(err)
	}
	s.refreshCLIResourceStatuses(s.ctx)
	if got := waitCLIBinding(t, s, bindings["peer"], "peer"); got.Status != "needs_configuration" || s.CheckCLIReady("peer") != nil {
		t.Fatal("successful binding did not complete")
	}
	for attempt := 0; attempt <= cliRefreshRetryLimit; attempt++ {
		got := waitCLIBinding(t, s, bindings["manager"], "manager")
		if got.LastErrorCode != "configuration_failed" || got.AppliedRevision == got.Revision || s.CheckCLIReady("manager") == nil {
			t.Fatalf("attempt %d: incomplete revocation must block execution", attempt)
		}
		f.runtime.mu.Lock()
		f.runtime.events = nil
		if !persistent || attempt == cliRefreshRetryLimit {
			f.runtime.fail = ""
		}
		f.runtime.mu.Unlock()
		s.retryCLIRefreshes()
		s.processConnectorWork(false)
		f.runtime.mu.Lock()
		events := f.runtime.events
		f.runtime.mu.Unlock()
		if !persistent {
			if len(events) != 2 || events[0] != "stop:manager" || events[1] != "start:manager" {
				t.Fatalf("unexpected recovery: %v", events)
			}
			break
		}
		if attempt < cliRefreshRetryLimit {
			if len(events) != 1 || events[0] != "stop:manager" {
				t.Fatalf("unexpected retry: %v", events)
			}
		} else if len(events) != 0 {
			t.Fatalf("retry limit exceeded: %v", events)
		}
	}
	if persistent {
		if _, err := s.SetCLIEnabled(t.Context(), "manager", bindings["manager"], true); err != nil {
			t.Fatal(err)
		}
	}
	got := waitCLIBinding(t, s, bindings["manager"], "manager")
	if got.AppliedRevision != got.Revision || got.LastErrorCode != "" || s.CheckCLIReady("manager") != nil {
		t.Fatal("retry did not recover the failed update")
	}
	f.runtime.mu.Lock()
	defer f.runtime.mu.Unlock()
	if !f.runtime.running["manager"] || f.runtime.configured["manager"] != nil {
		t.Fatal("expected manager to resume without expired credentials")
	}
}
