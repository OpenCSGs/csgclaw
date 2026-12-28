package apps

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"testing"
	"time"

	"csgclaw/internal/connectorcli"
	"csgclaw/internal/localstore"
)

func TestFeishuCLIStatusRefreshKeepsBotAndUserAuthorizationDistinct(t *testing.T) {
	s, fixture, id := newCLIFixture(t)
	if got := waitCLIOperation(t, s, id, startCLITest(t, s, id, "connect", "connect-status-refresh")); got.Status != "completed" {
		t.Fatalf("connect=%+v", got)
	}
	fixture.runtime.mu.Lock()
	fixture.runtime.running["worker"] = true
	fixture.runtime.mu.Unlock()
	binding, err := s.Bind(context.Background(), "worker", BindRequest{ResourceID: id})
	if err != nil {
		t.Fatal(err)
	}
	if got := waitCLIBinding(t, s, binding.InstallationID, "worker"); got.Status != "connected" {
		t.Fatalf("binding=%+v", got)
	}

	fixture.mu.Lock()
	fixture.user = true
	fixture.mu.Unlock()
	if err := s.editCLI(id, func(r *record) error { r.CheckedAt = time.Time{}; return nil }); err != nil {
		t.Fatal(err)
	}
	s.refreshCLIResourceStatuses(context.Background())
	item, err := s.Get(context.Background(), "", id)
	if err != nil {
		t.Fatal(err)
	}
	var status struct {
		Identities struct {
			Bot struct {
				Available bool `json:"available"`
			} `json:"bot"`
			User struct {
				Available bool `json:"available"`
			} `json:"user"`
		} `json:"identities"`
	}
	if err := json.Unmarshal(item.AuthStatus, &status); err != nil || !status.Identities.Bot.Available || !status.Identities.User.Available {
		t.Fatalf("fresh bot/user status=%s, err=%v", item.AuthStatus, err)
	}

	fixture.mu.Lock()
	fixture.user = false
	fixture.mu.Unlock()
	if err := s.editCLI(id, func(r *record) error { r.CheckedAt = time.Time{}; return nil }); err != nil {
		t.Fatal(err)
	}
	s.refreshCLIResourceStatuses(context.Background())
	item, err = s.Get(context.Background(), "", id)
	if err != nil || item.Status != "connected" || !item.Authorized {
		t.Fatalf("bot authorization should remain available after user expiry: %+v, err=%v", item, err)
	}
	if got := waitCLIBinding(t, s, binding.InstallationID, "worker"); got.Status != "connected" || got.AppliedRevision != item.Revision {
		t.Fatalf("worker did not receive refreshed identity status: %+v", got)
	}
	if err := json.Unmarshal(item.AuthStatus, &status); err != nil || !status.Identities.Bot.Available || status.Identities.User.Available {
		t.Fatalf("refreshed bot/user status=%s, err=%v", item.AuthStatus, err)
	}

	fixture.mu.Lock()
	fixture.botExpired = true
	fixture.mu.Unlock()
	if err := s.editCLI(id, func(r *record) error { r.CheckedAt = time.Time{}; return nil }); err != nil {
		t.Fatal(err)
	}
	s.refreshCLIResourceStatuses(context.Background())
	item, err = s.Get(context.Background(), "", id)
	if err != nil || item.Status != "needs_configuration" || item.Authorized {
		t.Fatalf("expired resource status=%+v, err=%v", item, err)
	}
	if got := waitCLIBinding(t, s, binding.InstallationID, "worker"); got.Status != "needs_configuration" || got.AppliedRevision != item.Revision {
		t.Fatalf("worker retained expired authorization projection: %+v", got)
	}
	fixture.runtime.mu.Lock()
	defer fixture.runtime.mu.Unlock()
	if fixture.runtime.configured["worker"] != nil {
		t.Fatal("worker retained the unavailable lark-cli projection")
	}
	if _, _, err := s.CLIProjection("worker", id); err != nil {
		t.Fatal(err)
	}
}

func assertCancelledCLIResource(t *testing.T, s *Service, id, status string) {
	t.Helper()
	check := func(item Installation, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		if item.Status != status || item.Authorized != (status == "connected") {
			t.Fatalf("resource status=%s authorized=%t, want %s", item.Status, item.Authorized, status)
		}
		if item.Operation == nil || item.Operation.Status != "cancelled" || item.Operation.ErrorCode != "" {
			t.Fatalf("operation=%+v", item.Operation)
		}
		if item.LastErrorCode != "" || item.LastError != "" || item.LastErrorHTTPStatus != 0 {
			t.Fatalf("cancelled resource retained error: code=%q message=%q HTTP=%d",
				item.LastErrorCode, item.LastError, item.LastErrorHTTPStatus)
		}
	}
	check(s.Get(t.Context(), "", id))
	check(s.CheckResource(t.Context(), id, true))
	items, err := s.ListResources(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].InstallationID != id {
		t.Fatalf("unexpected resources: count=%d", len(items))
	}
	check(items[0], nil)
}

func TestFeishuCLICancellationClearsResourceErrors(t *testing.T) {
	for _, stage := range []string{"app_authorization", "user_authorization"} {
		t.Run(stage, func(t *testing.T) {
			s, fixture, id := newCLIFixture(t)
			entered := make(chan struct{})
			s.options.CLI.Run = func(ctx context.Context, client connectorcli.Client, input io.Reader, args ...string) ([]byte, error) {
				cancelHere := stage == "app_authorization" && args[0] == "config" && args[1] == "init"
				cancelHere = cancelHere || (stage == "user_authorization" && args[0] == "auth" && args[1] == "login" && args[2] == "--device-code")
				if cancelHere {
					close(entered)
					<-ctx.Done()
					return nil, ctx.Err()
				}
				return fixture.run(ctx, client, input, args...)
			}
			op := startCLITest(t, s, id, "connect", "cancel-authorization")
			select {
			case <-entered:
			case <-time.After(3 * time.Second):
				t.Fatal("authorization did not reach the cancellation point")
			}
			if _, err := s.CancelCLI(t.Context(), id, op.SessionID); err != nil {
				t.Fatal(err)
			}
			if got := waitCLIOperation(t, s, id, op); got.Status != "cancelled" || got.ErrorCode != "" {
				t.Fatalf("cancelled operation=%+v", got)
			}
			status := "needs_configuration"
			if stage == "user_authorization" {
				status = "connected"
			}
			assertCancelledCLIResource(t, s, id, status)
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			restored, err := NewService(s.path, s.options)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = restored.Close() })
			assertCancelledCLIResource(t, restored, id, status)
		})
	}
}

func TestFeishuCLIRetryClearsPreviousResourceError(t *testing.T) {
	s, fixture, id := newCLIFixture(t)
	entered := make(chan struct{})
	fixture.wait = func(ctx context.Context) error {
		close(entered)
		<-ctx.Done()
		return ctx.Err()
	}
	if err := s.editCLI(id, func(r *record) error {
		r.LastError, r.LastErrorCode, r.LastErrorHTTPStatus = "previous failure", "cli_operation_failed", 500
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	op := startCLITest(t, s, id, "connect", "retry-connect")
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("retry did not start authorization")
	}
	item, err := s.Get(t.Context(), "", id)
	if err != nil || item.Status != "connecting" || item.LastErrorCode != "" || item.LastError != "" || item.LastErrorHTTPStatus != 0 {
		t.Fatalf("retry retained a previous failure: %+v, %v", item, err)
	}
	if _, err := s.CancelCLI(t.Context(), id, op.SessionID); err != nil {
		t.Fatal(err)
	}
	if got := waitCLIOperation(t, s, id, op); got.Status != "cancelled" {
		t.Fatalf("retry cancellation: %+v", got)
	}
}

func TestLoadResourcesRepairsCancelledCLIErrors(t *testing.T) {
	for _, tc := range []struct {
		name          string
		status        string
		settled       bool
		operationCode string
		resourceCode  string
		repair        bool
	}{
		{name: "cancelled", status: "cancelled", settled: true, repair: true},
		{name: "unsettled", status: "cancelled"},
		{name: "operation_error", status: "cancelled", settled: true, operationCode: "cleanup_pending"},
		{name: "resource_error", status: "cancelled", settled: true, resourceCode: "migration_failed"},
		{name: "cleanup_failed", status: "failed", operationCode: "cleanup_pending", resourceCode: "cleanup_pending"},
		{name: "authorization_expired", status: "expired", settled: true, operationCode: "authorization_expired", resourceCode: "authorization_expired"},
		{name: "authorization_denied", status: "denied", settled: true, operationCode: "authorization_denied", resourceCode: "authorization_denied"},
		{name: "running", status: "running"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _, id := newCLIFixture(t)
			if got := waitCLIOperation(t, s, id, startCLITest(t, s, id, "connect", "initial")); got.Status != "completed" {
				t.Fatalf("initial operation=%+v", got)
			}
			if err := s.editCLI(id, func(r *record) error {
				r.CLI.Operation.Status = tc.status
				r.CLI.Operation.Settled = tc.settled
				r.CLI.Operation.ErrorCode = tc.operationCode
				r.CLI.Completed[r.CLI.Operation.ID] = r.CLI.Operation.CLIOperation
				r.LastErrorCode = tc.resourceCode
				r.LastError = "CLI connector operation could not be completed; retry the operation."
				r.LastErrorHTTPStatus = 502
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			readSaved := func() record {
				t.Helper()
				var saved map[string]record
				if _, err := localstore.ReadSection(s.path, installationsSection, &saved); err != nil {
					t.Fatal(err)
				}
				return saved[id]
			}
			before := readSaved()
			// A service restart invalidates the previous process's Feishu auth
			// check time so the first status request verifies the current runtime.
			before.CheckedAt = time.Time{}
			for restart := 0; restart < 2; restart++ {
				restored, err := NewService(s.path, s.options)
				if err != nil {
					t.Fatal(err)
				}
				item, err := restored.Get(t.Context(), "", id)
				if err != nil {
					t.Fatal(err)
				}
				if tc.repair {
					assertCancelledCLIResource(t, restored, id, "connected")
				} else if item.LastError != before.LastError || item.LastErrorCode != before.LastErrorCode || item.LastErrorHTTPStatus != before.LastErrorHTTPStatus {
					t.Fatalf("unresolved error changed: code=%q message=%q HTTP=%d",
						item.LastErrorCode, item.LastError, item.LastErrorHTTPStatus)
				}
				if err := restored.Close(); err != nil {
					t.Fatal(err)
				}
				after := readSaved()
				// Status reads refresh this timestamp; compare persisted connector
				// state independently of the health-check schedule.
				after.CheckedAt = before.CheckedAt
				if tc.repair {
					if after.LastError != "" || after.LastErrorCode != "" || after.LastErrorHTTPStatus != 0 {
						t.Fatal("cancelled error repair was not saved")
					}
					after.LastError, after.LastErrorCode, after.LastErrorHTTPStatus = before.LastError, before.LastErrorCode, before.LastErrorHTTPStatus
					// Status is derived again when a resource is loaded.
					after.Status = before.Status
				}
				want, _ := json.Marshal(before)
				got, _ := json.Marshal(after)
				if !bytes.Equal(want, got) {
					var wantFields, gotFields map[string]json.RawMessage
					_ = json.Unmarshal(want, &wantFields)
					_ = json.Unmarshal(got, &gotFields)
					var changed []string
					for key := range wantFields {
						if !bytes.Equal(wantFields[key], gotFields[key]) {
							changed = append(changed, key)
						}
					}
					t.Fatalf("reload changed saved state fields %v", changed)
				}
			}
		})
	}
}
