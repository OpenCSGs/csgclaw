package worklease

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/im"
	"csgclaw/internal/participant"
	agentruntime "csgclaw/internal/runtime"
)

func TestRegistryLeaseLifecycleAndTombstone(t *testing.T) {
	now := time.Date(2026, 7, 14, 12, 0, 0, 0, time.UTC)
	registry, events := newTestRegistry(t, &now)
	lease := testLease(NewID())

	started, err := registry.StartOrRenew(context.Background(), lease)
	if err != nil {
		t.Fatal(err)
	}
	if started.Revision != 1 || started.Reason != apitypes.ParticipantWorkReasonStarted || started.State != apitypes.ParticipantWorkStateWorking {
		t.Fatalf("started update = %#v", started)
	}
	if started.ParticipantID != "pt-worker" || started.UserID != "user-worker" {
		t.Fatalf("normalized identities = %q, %q", started.ParticipantID, started.UserID)
	}
	if want := now.Add(15 * time.Second); !started.ExpiresAt.Equal(want) {
		t.Fatalf("expires_at = %s, want %s", started.ExpiresAt, want)
	}
	assertWorkEvent(t, events, apitypes.ParticipantWorkReasonStarted, 1)

	now = now.Add(5 * time.Second)
	renewed, err := registry.StartOrRenew(context.Background(), lease)
	if err != nil {
		t.Fatal(err)
	}
	if renewed.Revision != 2 || renewed.Reason != apitypes.ParticipantWorkReasonRenewed {
		t.Fatalf("renewed update = %#v", renewed)
	}
	assertWorkEvent(t, events, apitypes.ParticipantWorkReasonRenewed, 2)

	conflict := lease
	conflict.RequestID = "message-other"
	if _, err := registry.StartOrRenew(context.Background(), conflict); !errors.Is(err, ErrConflict) {
		t.Fatalf("conflicting renew error = %v, want conflict", err)
	}

	if err := registry.Stop(context.Background(), "worker", lease.LeaseID); err != nil {
		t.Fatal(err)
	}
	assertWorkEvent(t, events, apitypes.ParticipantWorkReasonReleased, 3)
	if got := registry.ActiveCount("room-1", "pt-worker"); got != 0 {
		t.Fatalf("active count = %d, want 0", got)
	}
	if err := registry.Stop(context.Background(), "pt-worker", lease.LeaseID); err != nil {
		t.Fatal(err)
	}
	assertNoWorkEvent(t, events)
	if _, err := registry.StartOrRenew(context.Background(), lease); !errors.Is(err, ErrClosed) {
		t.Fatalf("late put error = %v, want closed", err)
	}

	now = now.Add(TombstoneTTL + time.Second)
	registry.Sweep(now)
	if _, err := registry.StartOrRenew(context.Background(), lease); !errors.Is(err, ErrLeaseForgotten) {
		t.Fatalf("reused forgotten lease error = %v, want forgotten", err)
	}
	fresh := testLease(NewID())
	restarted, err := registry.StartOrRenew(context.Background(), fresh)
	if err != nil {
		t.Fatal(err)
	}
	if restarted.Revision != 1 || restarted.Reason != apitypes.ParticipantWorkReasonStarted {
		t.Fatalf("restarted update = %#v", restarted)
	}
}

func TestRegistryExpiredLeaseRenewalKeepsRevisionCapabilitiesAndStop(t *testing.T) {
	now := time.Date(2026, 7, 14, 12, 0, 0, 0, time.UTC)
	registry, events := newTestRegistry(t, &now)
	controller := &testTurnController{}
	unregister := registry.RegisterTurnController("pt-worker", controller)
	defer unregister()

	lease := testLease(NewID())
	if _, err := registry.StartOrRenew(context.Background(), lease); err != nil {
		t.Fatal(err)
	}
	status, accepted, err := registry.UpdateStatus(context.Background(), "worker", lease.LeaseID, apitypes.ParticipantWorkStatusPatchRequest{
		Capabilities: []string{
			apitypes.ParticipantWorkCapabilityTurnStopV1,
			apitypes.ParticipantWorkCapabilityStageV1,
		},
		Sequence: 1,
		Phase:    apitypes.ParticipantWorkPhaseWorking,
		Stage:    apitypes.ParticipantWorkStageRunningTool,
	})
	if err != nil || !accepted || status.Revision != 2 {
		t.Fatalf("status update: accepted=%v err=%v update=%+v", accepted, err, status)
	}
	assertWorkEvent(t, events, apitypes.ParticipantWorkReasonStarted, 1)
	assertWorkEvent(t, events, apitypes.ParticipantWorkReasonStatusUpdated, 2)

	now = now.Add(16 * time.Second)
	registry.Sweep(now)
	expired := assertWorkEvent(t, events, apitypes.ParticipantWorkReasonExpired, 3)
	if !expired.ExpiresAt.Equal(status.ExpiresAt) {
		t.Fatalf("expired event changed expires_at: %s != %s", expired.ExpiresAt, status.ExpiresAt)
	}
	if _, err := registry.RequestStop(context.Background(), "worker", apitypes.ParticipantWorkStopRequest{
		LeaseID: lease.LeaseID, RoomID: lease.RoomID, RequestID: lease.RequestID,
	}); !errors.Is(err, ErrLeaseNotFound) {
		t.Fatalf("stop while lease expired error = %v, want lease not found", err)
	}

	now = now.Add(time.Second)
	renewed, err := registry.Renew(context.Background(), lease)
	if err != nil {
		t.Fatal(err)
	}
	if renewed.Revision != 4 || renewed.Reason != apitypes.ParticipantWorkReasonRenewed || renewed.State != apitypes.ParticipantWorkStateWorking {
		t.Fatalf("renewed update = %+v, want revision 4 renewed working", renewed)
	}
	if len(renewed.Capabilities) != 2 ||
		renewed.Capabilities[0] != apitypes.ParticipantWorkCapabilityTurnStopV1 ||
		renewed.Capabilities[1] != apitypes.ParticipantWorkCapabilityStageV1 {
		t.Fatalf("renewed capabilities = %v, want turn_stop_v1 and work_stage_v1", renewed.Capabilities)
	}
	if renewed.Status == nil || renewed.Status.Sequence != 1 || renewed.Status.Stage != apitypes.ParticipantWorkStageRunningTool {
		t.Fatalf("renewed status = %+v, want preserved sequence/stage", renewed.Status)
	}
	assertWorkEvent(t, events, apitypes.ParticipantWorkReasonRenewed, 4)

	// No runtime status update follows the renewal. The preserved capability
	// snapshot alone must keep stop-by-lease control working.
	response, err := registry.RequestStop(context.Background(), "worker", apitypes.ParticipantWorkStopRequest{
		LeaseID: lease.LeaseID, RoomID: lease.RoomID, RequestID: lease.RequestID,
	})
	if err != nil || !response.Accepted || response.State != "stop_requested" {
		t.Fatalf("request stop after renewal: response=%+v err=%v", response, err)
	}
	if len(controller.refs) != 1 || controller.refs[0].LeaseID != lease.LeaseID || controller.refs[0].RequestID != lease.RequestID {
		t.Fatalf("turn controller refs = %+v, want lease %s request %s", controller.refs, lease.LeaseID, lease.RequestID)
	}
	assertWorkEvent(t, events, apitypes.ParticipantWorkReasonStopRequested, 5)

	// A second expiry/renewal cycle stays monotonic as well.
	now = now.Add(16 * time.Second)
	registry.Sweep(now)
	assertWorkEvent(t, events, apitypes.ParticipantWorkReasonExpired, 6)
	now = now.Add(time.Second)
	again, err := registry.Renew(context.Background(), lease)
	if err != nil {
		t.Fatal(err)
	}
	if again.Revision != 7 || again.Reason != apitypes.ParticipantWorkReasonRenewed {
		t.Fatalf("second renewal = %+v, want revision 7 renewed", again)
	}
	assertWorkEvent(t, events, apitypes.ParticipantWorkReasonRenewed, 7)
}

func TestRegistryExpiredLeaseRenewalConflictsWithDifferentMetadata(t *testing.T) {
	now := time.Date(2026, 7, 14, 12, 0, 0, 0, time.UTC)
	registry, _ := newTestRegistry(t, &now)
	lease := testLease(NewID())
	if _, err := registry.StartOrRenew(context.Background(), lease); err != nil {
		t.Fatal(err)
	}
	now = now.Add(16 * time.Second)
	registry.Sweep(now)
	conflict := lease
	conflict.RequestID = "message-other"
	if _, err := registry.Renew(context.Background(), conflict); !errors.Is(err, ErrConflict) {
		t.Fatalf("expired lease reuse error = %v, want conflict", err)
	}
	recovered, err := registry.Renew(context.Background(), lease)
	if err != nil || recovered.Revision != 3 || recovered.Reason != apitypes.ParticipantWorkReasonRenewed {
		t.Fatalf("original lease recovery = %+v err=%v, want revision 3 renewed", recovered, err)
	}
}

func TestRegistryFinishAfterExpiryRecordsOutcome(t *testing.T) {
	now := time.Date(2026, 7, 14, 12, 0, 0, 0, time.UTC)
	registry, events := newTestRegistry(t, &now)
	lease := testLease(NewID())
	if _, err := registry.StartOrRenew(context.Background(), lease); err != nil {
		t.Fatal(err)
	}
	assertWorkEvent(t, events, apitypes.ParticipantWorkReasonStarted, 1)
	now = now.Add(16 * time.Second)
	registry.Sweep(now)
	assertWorkEvent(t, events, apitypes.ParticipantWorkReasonExpired, 2)
	if err := registry.Finish(context.Background(), "worker", lease.LeaseID, apitypes.ParticipantWorkOutcomeStopped); !errors.Is(err, ErrConflict) {
		t.Fatalf("expired finish without stop intent error = %v, want conflict", err)
	}
	if err := registry.Finish(context.Background(), "worker", lease.LeaseID, apitypes.ParticipantWorkOutcomeReleased); err != nil {
		t.Fatal(err)
	}
	finished := assertWorkEvent(t, events, apitypes.ParticipantWorkReasonReleased, 3)
	if finished.State != apitypes.ParticipantWorkStateIdle {
		t.Fatalf("finished event state = %q, want idle", finished.State)
	}
	key := leaseKey{participantID: "pt-worker", leaseID: lease.LeaseID}
	registry.mu.Lock()
	record := registry.records[key]
	registry.mu.Unlock()
	if record == nil || record.state != leaseStateClosed {
		t.Fatalf("finished record = %+v, want closed", record)
	}
	if record.outcome != apitypes.ParticipantWorkOutcomeReleased {
		t.Fatalf("closed outcome = %q, want released", record.outcome)
	}
	if record.lease.revision != 3 {
		t.Fatalf("closed revision = %d, want 3", record.lease.revision)
	}
	if _, err := registry.StartOrRenew(context.Background(), lease); !errors.Is(err, ErrClosed) {
		t.Fatalf("renew after expired finish error = %v, want closed", err)
	}
	if _, err := registry.Renew(context.Background(), lease); !errors.Is(err, ErrClosed) {
		t.Fatalf("explicit renew after expired finish error = %v, want closed", err)
	}
}

func TestRegistryStopIntentSurvivesExpiredLeaseRenewalAndFinish(t *testing.T) {
	now := time.Date(2026, 7, 14, 12, 0, 0, 0, time.UTC)
	registry, events := newTestRegistry(t, &now)
	controller := &testTurnController{}
	unregister := registry.RegisterTurnController("pt-worker", controller)
	defer unregister()
	lease := testLease(NewID())
	lease.Capabilities = []string{apitypes.ParticipantWorkCapabilityTurnStopV1}
	if _, err := registry.StartOrRenew(context.Background(), lease); err != nil {
		t.Fatal(err)
	}
	assertWorkEvent(t, events, apitypes.ParticipantWorkReasonStarted, 1)
	now = now.Add(16 * time.Second)
	registry.Sweep(now)
	assertWorkEvent(t, events, apitypes.ParticipantWorkReasonExpired, 2)

	accepted, err := registry.StopTurnByRequest(context.Background(), "pt-worker", lease.RoomID, lease.RequestID, lease.ThreadRootID)
	if err != nil || !accepted {
		t.Fatalf("stop expired request = %v, %v; want accepted", accepted, err)
	}
	if len(controller.refs) != 1 || controller.refs[0].LeaseID != lease.LeaseID {
		t.Fatalf("controller refs = %+v, want one stop for %s", controller.refs, lease.LeaseID)
	}
	key := leaseKey{participantID: "pt-worker", leaseID: lease.LeaseID}
	registry.mu.Lock()
	stopping := registry.records[key].lease
	registry.mu.Unlock()
	if stopping.stopState != apitypes.ParticipantWorkStopStateRequested || stopping.stopRequestedAt == nil {
		t.Fatalf("expired lease stop state = %q requested_at=%v", stopping.stopState, stopping.stopRequestedAt)
	}
	assertNoWorkEvent(t, events)

	renewed, err := registry.Renew(context.Background(), lease)
	if err != nil {
		t.Fatal(err)
	}
	if renewed.State != apitypes.ParticipantWorkStateWorking || renewed.StopState != apitypes.ParticipantWorkStopStateRequested ||
		renewed.StopRequestedAt == nil {
		t.Fatalf("renewed lease = %+v, want stop request retained", renewed)
	}
	event := assertWorkEvent(t, events, apitypes.ParticipantWorkReasonRenewed, 4)
	if event.StopState != apitypes.ParticipantWorkStopStateRequested {
		t.Fatalf("renewed event stop state = %q, want stop_requested", event.StopState)
	}
	if err := registry.Finish(context.Background(), "worker", lease.LeaseID, apitypes.ParticipantWorkOutcomeStopped); err != nil {
		t.Fatalf("finish stopped after renewal: %v", err)
	}
	stopped := assertWorkEvent(t, events, apitypes.ParticipantWorkReasonStopped, 5)
	if stopped.State != apitypes.ParticipantWorkStateIdle || stopped.StopState != apitypes.ParticipantWorkStopStateStopped {
		t.Fatalf("stopped event = %+v, want idle stopped", stopped)
	}
}

func TestRegistryExpiredFinishAfterStopIntentPublishesTerminalEvent(t *testing.T) {
	now := time.Date(2026, 7, 14, 12, 0, 0, 0, time.UTC)
	registry, events := newTestRegistry(t, &now)
	controller := &testTurnController{}
	unregister := registry.RegisterTurnController("pt-worker", controller)
	defer unregister()
	lease := testLease(NewID())
	lease.Capabilities = []string{apitypes.ParticipantWorkCapabilityTurnStopV1}
	if _, err := registry.StartOrRenew(context.Background(), lease); err != nil {
		t.Fatal(err)
	}
	assertWorkEvent(t, events, apitypes.ParticipantWorkReasonStarted, 1)
	now = now.Add(16 * time.Second)
	registry.Sweep(now)
	assertWorkEvent(t, events, apitypes.ParticipantWorkReasonExpired, 2)
	accepted, err := registry.StopTurnByRequest(context.Background(), "pt-worker", lease.RoomID, lease.RequestID, lease.ThreadRootID)
	if err != nil || !accepted {
		t.Fatalf("stop expired request = %v, %v; want accepted", accepted, err)
	}
	if err := registry.Finish(context.Background(), "worker", lease.LeaseID, apitypes.ParticipantWorkOutcomeStopped); err != nil {
		t.Fatalf("finish stopped while expired: %v", err)
	}
	terminal := assertWorkEvent(t, events, apitypes.ParticipantWorkReasonStopped, 4)
	if terminal.State != apitypes.ParticipantWorkStateIdle || terminal.StopState != apitypes.ParticipantWorkStopStateStopped {
		t.Fatalf("terminal event = %+v, want idle stopped", terminal)
	}
}

func TestRegistryStopWithoutCapabilityStillReachesRegisteredController(t *testing.T) {
	now := time.Date(2026, 7, 14, 12, 0, 0, 0, time.UTC)
	registry, events := newTestRegistry(t, &now)
	controller := &testTurnController{}
	unregister := registry.RegisterTurnController("pt-worker", controller)
	defer unregister()
	lease := testLease(NewID())
	if _, err := registry.StartOrRenew(context.Background(), lease); err != nil {
		t.Fatal(err)
	}
	assertWorkEvent(t, events, apitypes.ParticipantWorkReasonStarted, 1)
	response, err := registry.RequestStop(context.Background(), "worker", apitypes.ParticipantWorkStopRequest{
		RoomID: lease.RoomID, RequestID: lease.RequestID, LeaseID: lease.LeaseID,
	})
	if err != nil || !response.Accepted || response.State != apitypes.ParticipantWorkStopStateRequested {
		t.Fatalf("stop without advertised capability response=%+v err=%v", response, err)
	}
	if len(controller.refs) != 1 || controller.refs[0].LeaseID != lease.LeaseID {
		t.Fatalf("controller refs = %+v, want one stop for %s", controller.refs, lease.LeaseID)
	}
	stopping := assertWorkEvent(t, events, apitypes.ParticipantWorkReasonStopRequested, 2)
	if stopping.StopState != apitypes.ParticipantWorkStopStateRequested {
		t.Fatalf("stop_requested event = %+v", stopping)
	}
}

func TestRegistryRetireStopsLiveControllerWithoutInterruptingProgress(t *testing.T) {
	now := time.Date(2026, 7, 14, 12, 0, 0, 0, time.UTC)
	imService := im.NewServiceFromBootstrap(im.Bootstrap{
		CurrentUserID: "user-admin",
		Users: []im.User{
			{ID: "user-admin", Name: "Admin"},
			{ID: "user-worker", Name: "Worker"},
		},
		Rooms: []im.Room{{ID: "room-1", Members: []string{"user-admin", "user-worker"}}},
	})
	participantService := participant.NewService(participant.NewMemoryStore([]apitypes.Participant{{
		ID:              "pt-worker",
		Channel:         participant.ChannelCSGClaw,
		Type:            participant.TypeAgent,
		ChannelUserRef:  "user-worker",
		LifecycleStatus: participant.LifecycleStatusActive,
	}}))
	bus := NewBus()
	events, cancel := bus.Subscribe()
	t.Cleanup(cancel)
	registry := NewRegistry(
		participantService,
		imService,
		bus,
		WithClock(func() time.Time { return now }),
		WithEpoch("epoch-test"),
		WithControlBus(NewControlBus()),
	)
	lease := testLease(NewID())
	lease.RequestID = "req-retire-stop"
	lease.Capabilities = []string{apitypes.ParticipantWorkCapabilityTurnStopV1}
	controller := &resolvingTestTurnController{ref: agentruntime.TurnRef{
		ParticipantID: "pt-worker", LeaseID: lease.LeaseID, RoomID: lease.RoomID, ThreadRootID: lease.ThreadRootID, RequestID: lease.RequestID,
	}}
	unregister := registry.RegisterTurnController("pt-worker", controller)
	defer unregister()
	if _, err := imService.DeliverMessage(im.DeliverMessageRequest{
		RoomID: "room-1", SenderID: "user-worker", MessageID: "turn-retire-stop", Content: "partial",
		Metadata: map[string]any{"csgclaw": map[string]any{
			"delivery_kind": "activity",
			"request_id":    lease.RequestID,
			"turn_progress": map[string]any{
				"id": "turn", "revision": float64(1), "status": "running",
				"capabilities": []any{"turn_stop_v1"},
				"started_at":   "2026-12-29T11:59:00Z", "updated_at": "2026-12-29T11:59:30Z", "items": []any{},
			},
		}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := registry.StartOrRenew(context.Background(), lease); err != nil {
		t.Fatal(err)
	}
	assertWorkEvent(t, events, apitypes.ParticipantWorkReasonStarted, 1)
	response, err := registry.RequestStop(context.Background(), "worker", apitypes.ParticipantWorkStopRequest{
		RoomID: lease.RoomID, RequestID: lease.RequestID, LeaseID: lease.LeaseID,
	})
	if err != nil || !response.Accepted {
		t.Fatalf("stop request response=%+v err=%v", response, err)
	}
	assertWorkEvent(t, events, apitypes.ParticipantWorkReasonStopRequested, 2)
	now = now.Add(16 * time.Second)
	registry.Sweep(now)
	assertWorkEvent(t, events, apitypes.ParticipantWorkReasonExpired, 3)
	now = now.Add(ExpiredLeaseRetention + time.Second)
	registry.Sweep(now)
	timeout := assertWorkEvent(t, events, apitypes.ParticipantWorkReasonStopTimedOut, 4)
	registry.waitRetiredStops()
	if timeout.State != apitypes.ParticipantWorkStateIdle ||
		timeout.StopState != apitypes.ParticipantWorkStopStateTimedOut || timeout.StopError == "" {
		t.Fatalf("retired timeout event = %+v, want terminal idle stop_timed_out", timeout)
	}
	key := leaseKey{participantID: "pt-worker", leaseID: lease.LeaseID}
	registry.mu.Lock()
	record := registry.records[key]
	registry.mu.Unlock()
	if record == nil || record.state != leaseStateRetired || record.outcome != apitypes.ParticipantWorkOutcomeStopTimedOut {
		t.Fatalf("retired record = %+v, want retired stop_timed_out tombstone", record)
	}
	if len(controller.refs) != 2 {
		t.Fatalf("retired stop controller refs = %+v, want initial stop plus retirement stop", controller.refs)
	}
	lastRef := controller.refs[len(controller.refs)-1]
	if lastRef.LeaseID != lease.LeaseID || lastRef.RequestID != lease.RequestID || lastRef.RoomID != lease.RoomID {
		t.Fatalf("retirement stop ref = %+v, want turn %s/%s", lastRef, lease.RoomID, lease.RequestID)
	}
	room, _ := imService.Room("room-1")
	meta, _ := room.Messages[0].Metadata["csgclaw"].(map[string]any)
	progress, _ := meta["turn_progress"].(map[string]any)
	if progress["status"] != "running" {
		t.Fatalf("persisted progress after retirement = %+v, want runtime-owned running progress", progress)
	}
	// A late runtime confirmation must be idempotent: no second terminal event
	// and no mutation of the retired record.
	if err := registry.Finish(context.Background(), "worker", lease.LeaseID, apitypes.ParticipantWorkOutcomeStopped); err != nil {
		t.Fatalf("late stopped finish after retirement: %v", err)
	}
	assertNoWorkEvent(t, events)
}

func TestRegistryRetireInterruptsProgressWhenNoControllerOwnsTurn(t *testing.T) {
	now := time.Date(2026, 7, 14, 12, 0, 0, 0, time.UTC)
	imService := im.NewServiceFromBootstrap(im.Bootstrap{
		CurrentUserID: "user-admin",
		Users: []im.User{
			{ID: "user-admin", Name: "Admin"},
			{ID: "user-worker", Name: "Worker"},
		},
		Rooms: []im.Room{{ID: "room-1", Members: []string{"user-admin", "user-worker"}}},
	})
	participantService := participant.NewService(participant.NewMemoryStore([]apitypes.Participant{{
		ID:              "pt-worker",
		Channel:         participant.ChannelCSGClaw,
		Type:            participant.TypeAgent,
		ChannelUserRef:  "user-worker",
		LifecycleStatus: participant.LifecycleStatusActive,
	}}))
	bus := NewBus()
	events, cancel := bus.Subscribe()
	t.Cleanup(cancel)
	registry := NewRegistry(
		participantService,
		imService,
		bus,
		WithClock(func() time.Time { return now }),
		WithEpoch("epoch-test"),
		WithControlBus(NewControlBus()),
	)
	lease := testLease(NewID())
	lease.RequestID = "req-retire-no-controller"
	lease.Capabilities = []string{apitypes.ParticipantWorkCapabilityTurnStopV1}
	controller := &resolvingTestTurnController{ref: agentruntime.TurnRef{
		ParticipantID: "pt-worker", LeaseID: lease.LeaseID, RoomID: lease.RoomID, ThreadRootID: lease.ThreadRootID, RequestID: lease.RequestID,
	}}
	unregister := registry.RegisterTurnController("pt-worker", controller)
	defer unregister()
	if _, err := imService.DeliverMessage(im.DeliverMessageRequest{
		RoomID: "room-1", SenderID: "user-worker", MessageID: "turn-retire-no-controller", Content: "partial",
		Metadata: map[string]any{"csgclaw": map[string]any{
			"delivery_kind": "activity",
			"request_id":    lease.RequestID,
			"turn_progress": map[string]any{
				"id": "turn", "revision": float64(1), "status": "running",
				"capabilities": []any{"turn_stop_v1"},
				"started_at":   "2026-12-29T11:59:00Z", "updated_at": "2026-12-29T11:59:30Z", "items": []any{},
			},
		}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := registry.StartOrRenew(context.Background(), lease); err != nil {
		t.Fatal(err)
	}
	assertWorkEvent(t, events, apitypes.ParticipantWorkReasonStarted, 1)
	response, err := registry.RequestStop(context.Background(), "worker", apitypes.ParticipantWorkStopRequest{
		RoomID: lease.RoomID, RequestID: lease.RequestID, LeaseID: lease.LeaseID,
	})
	if err != nil || !response.Accepted {
		t.Fatalf("stop request response=%+v err=%v", response, err)
	}
	assertWorkEvent(t, events, apitypes.ParticipantWorkReasonStopRequested, 2)
	unregister()
	now = now.Add(16 * time.Second)
	registry.Sweep(now)
	assertWorkEvent(t, events, apitypes.ParticipantWorkReasonExpired, 3)
	now = now.Add(ExpiredLeaseRetention + time.Second)
	registry.Sweep(now)
	assertWorkEvent(t, events, apitypes.ParticipantWorkReasonStopTimedOut, 4)
	registry.waitRetiredStops()
	room, _ := imService.Room("room-1")
	meta, _ := room.Messages[0].Metadata["csgclaw"].(map[string]any)
	progress, _ := meta["turn_progress"].(map[string]any)
	if progress["status"] != "interrupted" {
		t.Fatalf("persisted progress after retirement without a live controller = %+v, want interrupted", progress)
	}
}

func TestRegistryRetireLeavesProgressRunningWhenDispatcherIsUnavailable(t *testing.T) {
	now := time.Date(2026, 7, 14, 12, 0, 0, 0, time.UTC)
	imService := im.NewServiceFromBootstrap(im.Bootstrap{
		CurrentUserID: "user-admin",
		Users: []im.User{
			{ID: "user-admin", Name: "Admin"},
			{ID: "user-worker", Name: "Worker"},
		},
		Rooms: []im.Room{{ID: "room-1", Members: []string{"user-admin", "user-worker"}}},
	})
	participantService := participant.NewService(participant.NewMemoryStore([]apitypes.Participant{{
		ID:              "pt-worker",
		Channel:         participant.ChannelCSGClaw,
		Type:            participant.TypeAgent,
		ChannelUserRef:  "user-worker",
		LifecycleStatus: participant.LifecycleStatusActive,
	}}))
	bus := NewBus()
	events, cancel := bus.Subscribe()
	t.Cleanup(cancel)
	registry := NewRegistry(
		participantService,
		imService,
		bus,
		WithClock(func() time.Time { return now }),
		WithEpoch("epoch-test"),
	)
	lease := testLease(NewID())
	lease.RequestID = "req-retire-nil-dispatcher"
	lease.Capabilities = []string{apitypes.ParticipantWorkCapabilityTurnStopV1}
	if _, err := imService.DeliverMessage(im.DeliverMessageRequest{
		RoomID: "room-1", SenderID: "user-worker", MessageID: "turn-retire-nil-dispatcher", Content: "partial",
		Metadata: map[string]any{"csgclaw": map[string]any{
			"delivery_kind": "activity",
			"request_id":    lease.RequestID,
			"turn_progress": map[string]any{
				"id": "turn", "revision": float64(1), "status": "running",
				"capabilities": []any{"turn_stop_v1"},
				"started_at":   "2026-12-29T11:59:00Z", "updated_at": "2026-12-29T11:59:30Z", "items": []any{},
			},
		}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := registry.StartOrRenew(context.Background(), lease); err != nil {
		t.Fatal(err)
	}
	assertWorkEvent(t, events, apitypes.ParticipantWorkReasonStarted, 1)
	if _, err := registry.RequestStop(context.Background(), "worker", apitypes.ParticipantWorkStopRequest{
		RoomID: lease.RoomID, RequestID: lease.RequestID, LeaseID: lease.LeaseID,
	}); !errors.Is(err, ErrTurnControlFailed) {
		t.Fatalf("stop without dispatcher error = %v, want turn control failed", err)
	}
	assertWorkEvent(t, events, apitypes.ParticipantWorkReasonStopRequested, 2)
	assertWorkEvent(t, events, apitypes.ParticipantWorkReasonStopFailed, 3)
	now = now.Add(16 * time.Second)
	registry.Sweep(now)
	assertWorkEvent(t, events, apitypes.ParticipantWorkReasonExpired, 4)
	now = now.Add(ExpiredLeaseRetention + time.Second)
	registry.Sweep(now)
	assertWorkEvent(t, events, apitypes.ParticipantWorkReasonStopTimedOut, 5)
	registry.waitRetiredStops()
	room, _ := imService.Room("room-1")
	meta, _ := room.Messages[0].Metadata["csgclaw"].(map[string]any)
	progress, _ := meta["turn_progress"].(map[string]any)
	if progress["status"] != "running" {
		t.Fatalf("persisted progress after retirement with nil dispatcher = %+v, want runtime-owned running progress", progress)
	}
}

type gatedRetireTurnController struct {
	resolvingTestTurnController
	mu      sync.Mutex
	calls   int
	release chan struct{}
}

func (c *gatedRetireTurnController) StopTurn(ctx context.Context, ref agentruntime.TurnRef) error {
	c.mu.Lock()
	c.refs = append(c.refs, ref)
	c.calls++
	call := c.calls
	c.mu.Unlock()
	if call > 1 {
		select {
		case <-c.release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

func (c *gatedRetireTurnController) callCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

type panickingRetireTurnController struct {
	resolvingTestTurnController
	mu    sync.Mutex
	calls int
}

func (c *panickingRetireTurnController) StopTurn(ctx context.Context, ref agentruntime.TurnRef) error {
	c.mu.Lock()
	c.calls++
	call := c.calls
	c.mu.Unlock()
	if call > 1 {
		panic("controller stop panic")
	}
	return nil
}

func (c *panickingRetireTurnController) callCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

type countingRetireTurnController struct {
	resolvingTestTurnController
	mu    sync.Mutex
	calls int
}

func (c *countingRetireTurnController) StopTurn(ctx context.Context, ref agentruntime.TurnRef) error {
	c.mu.Lock()
	c.calls++
	c.mu.Unlock()
	return nil
}

func (c *countingRetireTurnController) callCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

func newRetiredStopTestRegistry(t *testing.T, now *time.Time) (*Registry, *im.Service) {
	t.Helper()
	imService := im.NewServiceFromBootstrap(im.Bootstrap{
		CurrentUserID: "user-admin",
		Users: []im.User{
			{ID: "user-admin", Name: "Admin"},
			{ID: "user-worker", Name: "Worker"},
		},
		Rooms: []im.Room{{ID: "room-1", Members: []string{"user-admin", "user-worker"}}},
	})
	participantService := participant.NewService(participant.NewMemoryStore([]apitypes.Participant{{
		ID:              "pt-worker",
		Channel:         participant.ChannelCSGClaw,
		Type:            participant.TypeAgent,
		ChannelUserRef:  "user-worker",
		LifecycleStatus: participant.LifecycleStatusActive,
	}}))
	registry := NewRegistry(
		participantService,
		imService,
		NewBus(),
		WithClock(func() time.Time { return *now }),
		WithEpoch("epoch-test"),
		WithControlBus(NewControlBus()),
	)
	return registry, imService
}

func retiredStopProgress(t *testing.T, imService *im.Service) map[string]any {
	t.Helper()
	room, _ := imService.Room("room-1")
	meta, _ := room.Messages[0].Metadata["csgclaw"].(map[string]any)
	progress, _ := meta["turn_progress"].(map[string]any)
	if progress == nil {
		t.Fatalf("turn_progress missing: %#v", meta)
	}
	return progress
}

func TestRegistryRetiredStopVerificationRecoversFromControllerPanic(t *testing.T) {
	now := time.Date(2026, 7, 14, 12, 0, 0, 0, time.UTC)
	registry, imService := newRetiredStopTestRegistry(t, &now)
	lease := testLease(NewID())
	lease.RequestID = "req-retire-panic"
	lease.Capabilities = []string{apitypes.ParticipantWorkCapabilityTurnStopV1}
	controller := &panickingRetireTurnController{resolvingTestTurnController: resolvingTestTurnController{ref: agentruntime.TurnRef{
		ParticipantID: "pt-worker", LeaseID: lease.LeaseID, RoomID: lease.RoomID,
		ThreadRootID: lease.ThreadRootID, RequestID: lease.RequestID,
	}}}
	unregister := registry.RegisterTurnController("pt-worker", controller)
	t.Cleanup(unregister)
	if _, err := imService.DeliverMessage(im.DeliverMessageRequest{
		RoomID: "room-1", SenderID: "user-worker", MessageID: "turn-panic", Content: "partial",
		Metadata: map[string]any{"csgclaw": map[string]any{
			"delivery_kind": "activity",
			"request_id":    lease.RequestID,
			"turn_progress": map[string]any{
				"id": "turn", "revision": float64(1), "status": "running",
				"capabilities": []any{"turn_stop_v1"},
				"started_at":   "2026-12-29T11:59:00Z", "updated_at": "2026-12-29T11:59:30Z", "items": []any{},
			},
		}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := registry.StartOrRenew(context.Background(), lease); err != nil {
		t.Fatal(err)
	}
	if _, err := registry.RequestStop(context.Background(), "worker", apitypes.ParticipantWorkStopRequest{
		RoomID: lease.RoomID, RequestID: lease.RequestID, LeaseID: lease.LeaseID,
	}); err != nil {
		t.Fatal(err)
	}
	now = now.Add(16 * time.Second)
	registry.Sweep(now)
	now = now.Add(ExpiredLeaseRetention + time.Second)
	if _, err := registry.Renew(context.Background(), lease); !errors.Is(err, ErrLeaseNotFound) {
		t.Fatalf("renew after retention error = %v, want lease not found", err)
	}
	registry.waitRetiredStops()
	if got := controller.callCount(); got != 2 {
		t.Fatalf("controller stop calls = %d, want initial stop plus panicking verification", got)
	}
	if got := retiredStopProgress(t, imService)["status"]; got != "running" {
		t.Fatalf("persisted progress after panicking verification = %v, want runtime-owned running", got)
	}
}

func TestRegistryRetiredStopVerificationSkipsWhenQueueWaitTimesOut(t *testing.T) {
	now := time.Date(2026, 7, 14, 12, 0, 0, 0, time.UTC)
	registry, imService := newRetiredStopTestRegistry(t, &now)
	lease := testLease(NewID())
	lease.RequestID = "req-retire-queue-timeout"
	lease.Capabilities = []string{apitypes.ParticipantWorkCapabilityTurnStopV1}
	controller := &countingRetireTurnController{resolvingTestTurnController: resolvingTestTurnController{ref: agentruntime.TurnRef{
		ParticipantID: "pt-worker", LeaseID: lease.LeaseID, RoomID: lease.RoomID,
		ThreadRootID: lease.ThreadRootID, RequestID: lease.RequestID,
	}}}
	unregister := registry.RegisterTurnController("pt-worker", controller)
	t.Cleanup(unregister)
	if _, err := imService.DeliverMessage(im.DeliverMessageRequest{
		RoomID: "room-1", SenderID: "user-worker", MessageID: "turn-queue-timeout", Content: "partial",
		Metadata: map[string]any{"csgclaw": map[string]any{
			"delivery_kind": "activity",
			"request_id":    lease.RequestID,
			"turn_progress": map[string]any{
				"id": "turn", "revision": float64(1), "status": "running",
				"capabilities": []any{"turn_stop_v1"},
				"started_at":   "2026-12-29T11:59:00Z", "updated_at": "2026-12-29T11:59:30Z", "items": []any{},
			},
		}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := registry.StartOrRenew(context.Background(), lease); err != nil {
		t.Fatal(err)
	}
	if _, err := registry.RequestStop(context.Background(), "worker", apitypes.ParticipantWorkStopRequest{
		RoomID: lease.RoomID, RequestID: lease.RequestID, LeaseID: lease.LeaseID,
	}); err != nil {
		t.Fatal(err)
	}
	now = now.Add(16 * time.Second)
	registry.Sweep(now)
	now = now.Add(ExpiredLeaseRetention + time.Second)
	// Saturate the verification queue and shorten its wait budget so the
	// retirement path takes the unverifiable timeout branch quickly.
	registry.retireSlots = make(chan struct{}, 1)
	registry.retireSlots <- struct{}{}
	registry.retireQueueTimeout = 25 * time.Millisecond
	start := time.Now()
	registry.Sweep(now)
	registry.waitRetiredStops()
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("retired stop queue timeout took %v", elapsed)
	}
	if got := controller.callCount(); got != 1 {
		t.Fatalf("controller stop calls = %d, want verification skipped after queue timeout", got)
	}
	if got := retiredStopProgress(t, imService)["status"]; got != "running" {
		t.Fatalf("persisted progress after queue timeout = %v, want runtime-owned running", got)
	}
}

func TestRegistryRetiredStopVerificationDoesNotBlockRenewOrSweep(t *testing.T) {
	setup := func(t *testing.T, now *time.Time) (*Registry, *gatedRetireTurnController, ParticipantWorkLease) {
		t.Helper()
		imService := im.NewServiceFromBootstrap(im.Bootstrap{
			CurrentUserID: "user-admin",
			Users: []im.User{
				{ID: "user-admin", Name: "Admin"},
				{ID: "user-worker", Name: "Worker"},
			},
			Rooms: []im.Room{{ID: "room-1", Members: []string{"user-admin", "user-worker"}}},
		})
		participantService := participant.NewService(participant.NewMemoryStore([]apitypes.Participant{{
			ID:              "pt-worker",
			Channel:         participant.ChannelCSGClaw,
			Type:            participant.TypeAgent,
			ChannelUserRef:  "user-worker",
			LifecycleStatus: participant.LifecycleStatusActive,
		}}))
		bus := NewBus()
		registry := NewRegistry(
			participantService,
			imService,
			bus,
			WithClock(func() time.Time { return *now }),
			WithEpoch("epoch-test"),
			WithControlBus(NewControlBus()),
		)
		lease := testLease(NewID())
		lease.RequestID = "req-retire-async-" + t.Name()
		lease.Capabilities = []string{apitypes.ParticipantWorkCapabilityTurnStopV1}
		controller := &gatedRetireTurnController{
			resolvingTestTurnController: resolvingTestTurnController{ref: agentruntime.TurnRef{
				ParticipantID: "pt-worker", LeaseID: lease.LeaseID, RoomID: lease.RoomID,
				ThreadRootID: lease.ThreadRootID, RequestID: lease.RequestID,
			}},
			release: make(chan struct{}),
		}
		unregister := registry.RegisterTurnController("pt-worker", controller)
		t.Cleanup(unregister)
		if _, err := imService.DeliverMessage(im.DeliverMessageRequest{
			RoomID: "room-1", SenderID: "user-worker", MessageID: "turn-retire-async-" + t.Name(), Content: "partial",
			Metadata: map[string]any{"csgclaw": map[string]any{
				"delivery_kind": "activity",
				"request_id":    lease.RequestID,
				"turn_progress": map[string]any{
					"id": "turn", "revision": float64(1), "status": "running",
					"capabilities": []any{"turn_stop_v1"},
					"started_at":   "2026-12-29T11:59:00Z", "updated_at": "2026-12-29T11:59:30Z", "items": []any{},
				},
			}},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := registry.StartOrRenew(context.Background(), lease); err != nil {
			t.Fatal(err)
		}
		if _, err := registry.RequestStop(context.Background(), "worker", apitypes.ParticipantWorkStopRequest{
			RoomID: lease.RoomID, RequestID: lease.RequestID, LeaseID: lease.LeaseID,
		}); err != nil {
			t.Fatal(err)
		}
		*now = now.Add(16 * time.Second)
		registry.Sweep(*now) // expired, retention still running
		*now = now.Add(ExpiredLeaseRetention + time.Second)
		return registry, controller, lease
	}

	t.Run("renew", func(t *testing.T) {
		now := time.Date(2026, 7, 14, 12, 0, 0, 0, time.UTC)
		registry, controller, lease := setup(t, &now)
		start := time.Now()
		if _, err := registry.Renew(context.Background(), lease); !errors.Is(err, ErrLeaseNotFound) {
			t.Fatalf("renew after retention error = %v, want lease not found", err)
		}
		if elapsed := time.Since(start); elapsed > 2*time.Second {
			t.Fatalf("renew blocked for %v waiting for retired stop verification", elapsed)
		}
		close(controller.release)
		registry.waitRetiredStops()
		if got := controller.callCount(); got != 2 {
			t.Fatalf("controller stop calls = %d, want initial stop plus background verification", got)
		}
	})

	t.Run("sweep", func(t *testing.T) {
		now := time.Date(2026, 7, 14, 12, 0, 0, 0, time.UTC)
		registry, controller, _ := setup(t, &now)
		start := time.Now()
		registry.Sweep(now)
		if elapsed := time.Since(start); elapsed > 2*time.Second {
			t.Fatalf("sweep blocked for %v waiting for retired stop verification", elapsed)
		}
		close(controller.release)
		registry.waitRetiredStops()
		if got := controller.callCount(); got != 2 {
			t.Fatalf("controller stop calls = %d, want initial stop plus background verification", got)
		}
	})
}

func TestRegistryExpiredLeaseGraceCleanupRejectsSameIDRevival(t *testing.T) {
	now := time.Date(2026, 7, 14, 12, 0, 0, 0, time.UTC)
	registry, _ := newTestRegistry(t, &now)
	controller := &testTurnController{}
	unregister := registry.RegisterTurnController("pt-worker", controller)
	defer unregister()
	lease := testLease(NewID())
	if _, err := registry.StartOrRenew(context.Background(), lease); err != nil {
		t.Fatal(err)
	}
	now = now.Add(16 * time.Second)
	registry.Sweep(now)
	now = now.Add(ExpiredLeaseRetention + time.Second)
	registry.Sweep(now)

	if _, err := registry.Renew(context.Background(), lease); !errors.Is(err, ErrLeaseNotFound) {
		t.Fatalf("renew after grace cleanup error = %v, want lease not found", err)
	}
	if _, err := registry.RequestStop(context.Background(), "worker", apitypes.ParticipantWorkStopRequest{
		LeaseID: lease.LeaseID, RoomID: lease.RoomID, RequestID: lease.RequestID,
	}); !errors.Is(err, ErrLeaseNotFound) {
		t.Fatalf("stop after grace cleanup error = %v, want lease not found", err)
	}
	fresh := lease
	fresh.LeaseID = NewID()
	fresh.Capabilities = []string{
		apitypes.ParticipantWorkCapabilityTurnStopV1,
	}
	restarted, err := registry.StartOrRenew(context.Background(), fresh)
	if err != nil {
		t.Fatal(err)
	}
	if restarted.LeaseID != fresh.LeaseID || restarted.Revision != 1 || restarted.Reason != apitypes.ParticipantWorkReasonStarted {
		t.Fatalf("fresh lease update = %+v, want new lease id revision 1 started", restarted)
	}
	if len(restarted.Capabilities) != 1 || restarted.Capabilities[0] != apitypes.ParticipantWorkCapabilityTurnStopV1 {
		t.Fatalf("fresh lease capabilities = %v, want turn_stop_v1", restarted.Capabilities)
	}
	response, err := registry.RequestStop(context.Background(), "worker", apitypes.ParticipantWorkStopRequest{
		LeaseID: fresh.LeaseID, RoomID: fresh.RoomID, RequestID: fresh.RequestID,
	})
	if err != nil || !response.Accepted || response.State != "stop_requested" {
		t.Fatalf("stop fresh lease before status patch: response=%+v err=%v", response, err)
	}
	if len(controller.refs) != 1 || controller.refs[0].LeaseID != fresh.LeaseID {
		t.Fatalf("turn controller refs = %+v, want fresh lease %s", controller.refs, fresh.LeaseID)
	}
}

func TestRegistryRenewRejectsExpiredLeaseAfterGraceWithoutSweep(t *testing.T) {
	now := time.Date(2026, 7, 14, 12, 0, 0, 0, time.UTC)
	registry, _ := newTestRegistry(t, &now)
	lease := testLease(NewID())
	if _, err := registry.StartOrRenew(context.Background(), lease); err != nil {
		t.Fatal(err)
	}
	now = now.Add(16 * time.Second)
	registry.Sweep(now)
	now = now.Add(ExpiredLeaseRetention + time.Second)

	if _, err := registry.Renew(context.Background(), lease); !errors.Is(err, ErrLeaseNotFound) {
		t.Fatalf("renew after grace without sweep error = %v, want lease not found", err)
	}
	key := leaseKey{participantID: "pt-worker", leaseID: lease.LeaseID}
	registry.mu.Lock()
	record := registry.records[key]
	registry.mu.Unlock()
	if record == nil || record.state != leaseStateRetired {
		t.Fatalf("record after grace rejection = %+v, want retired tombstone", record)
	}
	if _, err := registry.StartOrRenew(context.Background(), lease); !errors.Is(err, ErrClosed) {
		t.Fatalf("legacy start after grace rejection error = %v, want closed", err)
	}
}

func TestRegistryLegacyStartOrRenewRestoresExpiredLeaseBeforeJanitorRetiresIt(t *testing.T) {
	now := time.Date(2026, 7, 14, 12, 0, 0, 0, time.UTC)
	registry, events := newTestRegistry(t, &now)
	controller := &testTurnController{}
	unregister := registry.RegisterTurnController("pt-worker", controller)
	defer unregister()
	lease := testLease(NewID())
	lease.Capabilities = []string{apitypes.ParticipantWorkCapabilityTurnStopV1}
	if _, err := registry.StartOrRenew(context.Background(), lease); err != nil {
		t.Fatal(err)
	}
	assertWorkEvent(t, events, apitypes.ParticipantWorkReasonStarted, 1)
	now = now.Add(16 * time.Second)
	registry.Sweep(now)
	assertWorkEvent(t, events, apitypes.ParticipantWorkReasonExpired, 2)
	now = now.Add(ExpiredLeaseRetention + time.Second)

	// A legacy runtime repeats PUT without renew. Until the janitor retires
	// the record, the exact lease must recover with its revision, capabilities,
	// and stop state instead of being recreated at revision 1.
	legacy := lease
	legacy.Capabilities = nil
	renewed, err := registry.StartOrRenew(context.Background(), legacy)
	if err != nil {
		t.Fatalf("legacy renew after grace before sweep: %v", err)
	}
	if renewed.LeaseID != lease.LeaseID || renewed.Revision != 3 || renewed.Reason != apitypes.ParticipantWorkReasonRenewed {
		t.Fatalf("legacy renewed update = %+v, want same lease renewed at revision 3", renewed)
	}
	if len(renewed.Capabilities) != 1 || renewed.Capabilities[0] != apitypes.ParticipantWorkCapabilityTurnStopV1 {
		t.Fatalf("legacy renewed capabilities = %v, want turn_stop_v1 preserved", renewed.Capabilities)
	}
	assertWorkEvent(t, events, apitypes.ParticipantWorkReasonRenewed, 3)
	response, err := registry.RequestStop(context.Background(), "worker", apitypes.ParticipantWorkStopRequest{
		LeaseID: lease.LeaseID, RoomID: lease.RoomID, RequestID: lease.RequestID,
	})
	if err != nil || !response.Accepted || len(controller.refs) != 1 {
		t.Fatalf("stop after legacy renew response=%+v err=%v refs=%+v", response, err, controller.refs)
	}
}

func TestRegistryLegacyStartOrRenewDoesNotRecreateRetiredLease(t *testing.T) {
	now := time.Date(2026, 7, 14, 12, 0, 0, 0, time.UTC)
	registry, events := newTestRegistry(t, &now)
	controller := &testTurnController{}
	unregister := registry.RegisterTurnController("pt-worker", controller)
	defer unregister()
	lease := testLease(NewID())
	lease.Capabilities = []string{apitypes.ParticipantWorkCapabilityTurnStopV1}
	if _, err := registry.StartOrRenew(context.Background(), lease); err != nil {
		t.Fatal(err)
	}
	assertWorkEvent(t, events, apitypes.ParticipantWorkReasonStarted, 1)
	now = now.Add(16 * time.Second)
	registry.Sweep(now)
	assertWorkEvent(t, events, apitypes.ParticipantWorkReasonExpired, 2)
	now = now.Add(ExpiredLeaseRetention + time.Second)
	registry.Sweep(now)

	legacy := lease
	legacy.Capabilities = nil
	if _, err := registry.StartOrRenew(context.Background(), legacy); !errors.Is(err, ErrClosed) {
		t.Fatalf("legacy start after grace cleanup error = %v, want closed", err)
	}
	key := leaseKey{participantID: "pt-worker", leaseID: lease.LeaseID}
	registry.mu.Lock()
	record := registry.records[key]
	activeSubjects := len(registry.activeBySubject[lease.RoomID][key.participantID])
	registry.mu.Unlock()
	if record == nil || record.state != leaseStateRetired || len(record.lease.capabilities) != 0 {
		t.Fatalf("retired record = %+v, want payload dropped", record)
	}
	if activeSubjects != 0 {
		t.Fatalf("retired lease still active in %d subjects", activeSubjects)
	}
	assertNoWorkEvent(t, events)
	if _, err := registry.RequestStop(context.Background(), "worker", apitypes.ParticipantWorkStopRequest{
		LeaseID: lease.LeaseID, RoomID: lease.RoomID, RequestID: lease.RequestID,
	}); !errors.Is(err, ErrLeaseNotFound) {
		t.Fatalf("stop retired lease error = %v, want not found", err)
	}
	if err := registry.Finish(context.Background(), "worker", lease.LeaseID, apitypes.ParticipantWorkOutcomeReleased); err != nil {
		t.Fatalf("finish retired lease: %v", err)
	}
	registry.mu.Lock()
	record = registry.records[key]
	registry.mu.Unlock()
	if record == nil || record.state != leaseStateClosed {
		t.Fatalf("finished retired record = %+v, want closed tombstone", record)
	}
	registry.Sweep(now.Add(TombstoneTTL + time.Second))
	registry.mu.Lock()
	_, exists := registry.records[key]
	registry.mu.Unlock()
	if exists {
		t.Fatal("closed tombstone from retired lease was not pruned")
	}
	fresh := lease
	fresh.LeaseID = NewID()
	fresh.Capabilities = []string{apitypes.ParticipantWorkCapabilityTurnStopV1}
	restarted, err := registry.StartOrRenew(context.Background(), fresh)
	if err != nil || restarted.LeaseID != fresh.LeaseID || restarted.Revision != 1 {
		t.Fatalf("fresh lease after retired cleanup = %+v, %v", restarted, err)
	}
}

func TestRegistryForgottenLeaseGuardExpiresAfterRetention(t *testing.T) {
	now := time.Date(2026, 7, 14, 12, 0, 0, 0, time.UTC)
	registry, _ := newTestRegistry(t, &now)
	lease := testLease(NewID())
	if _, err := registry.StartOrRenew(context.Background(), lease); err != nil {
		t.Fatal(err)
	}
	now = now.Add(16 * time.Second)
	registry.Sweep(now)
	now = now.Add(ExpiredLeaseRetention + time.Second)
	registry.Sweep(now)
	now = now.Add(RetiredLeaseRetention + time.Second)
	registry.Sweep(now)

	if _, err := registry.StartOrRenew(context.Background(), lease); !errors.Is(err, ErrLeaseForgotten) {
		t.Fatalf("legacy start while forgotten error = %v, want forgotten", err)
	}
	registry.mu.Lock()
	forgotten := len(registry.forgotten)
	registry.mu.Unlock()
	if forgotten != 1 {
		t.Fatalf("forgotten guard entries = %d, want 1", forgotten)
	}
	now = now.Add(ForgottenLeaseRetention + forgottenSweepInterval + time.Second)
	registry.Sweep(now)
	registry.mu.Lock()
	forgotten = len(registry.forgotten)
	registry.mu.Unlock()
	if forgotten != 0 {
		t.Fatalf("forgotten guard entries after retention = %d, want 0", forgotten)
	}
	if _, err := registry.StartOrRenew(context.Background(), lease); err != nil {
		t.Fatalf("legacy start after forgotten retention: %v", err)
	}
}

func TestRegistryRetiredLeaseTombstoneExpiresWithoutFinish(t *testing.T) {
	now := time.Date(2026, 7, 14, 12, 0, 0, 0, time.UTC)
	registry, _ := newTestRegistry(t, &now)
	lease := testLease(NewID())
	lease.Capabilities = []string{apitypes.ParticipantWorkCapabilityTurnStopV1}
	if _, err := registry.StartOrRenew(context.Background(), lease); err != nil {
		t.Fatal(err)
	}
	now = now.Add(16 * time.Second)
	registry.Sweep(now)
	now = now.Add(ExpiredLeaseRetention + time.Second)
	registry.Sweep(now)
	key := leaseKey{participantID: "pt-worker", leaseID: lease.LeaseID}
	registry.mu.Lock()
	record := registry.records[key]
	registry.mu.Unlock()
	if record == nil || record.state != leaseStateRetired {
		t.Fatalf("record = %+v, want retired", record)
	}
	if err := registry.Finish(context.Background(), "worker", lease.LeaseID, apitypes.ParticipantWorkOutcomeStopped); !errors.Is(err, ErrConflict) {
		t.Fatalf("finish stopped retired lease error = %v, want conflict", err)
	}
	registry.mu.Lock()
	record = registry.records[key]
	registry.mu.Unlock()
	if record == nil || record.state != leaseStateRetired {
		t.Fatalf("record after rejected finish = %+v, want retired", record)
	}
	now = now.Add(RetiredLeaseRetention + time.Second)
	registry.Sweep(now)
	registry.mu.Lock()
	_, exists := registry.records[key]
	registry.mu.Unlock()
	if exists {
		t.Fatal("abandoned retired tombstone was not pruned")
	}
	if got := registry.ActiveCount(lease.RoomID, "pt-worker"); got != 0 {
		t.Fatalf("active count after retired cleanup = %d, want 0", got)
	}
}

func TestRegistryInitialCapabilitiesAllowStopBeforeFirstStatusPatch(t *testing.T) {
	now := time.Date(2026, 7, 14, 12, 0, 0, 0, time.UTC)
	registry, events := newTestRegistry(t, &now)
	controller := &testTurnController{}
	unregister := registry.RegisterTurnController("pt-worker", controller)
	defer unregister()

	lease := testLease(NewID())
	lease.Capabilities = []string{
		apitypes.ParticipantWorkCapabilityThinkingStatusV1,
		apitypes.ParticipantWorkCapabilityStageV1,
		apitypes.ParticipantWorkCapabilityTurnStopV1,
	}
	started, err := registry.StartOrRenew(context.Background(), lease)
	if err != nil {
		t.Fatal(err)
	}
	if started.Revision != 1 || len(started.Capabilities) != 3 {
		t.Fatalf("started update = %+v, want revision 1 with three capabilities", started)
	}
	assertWorkEvent(t, events, apitypes.ParticipantWorkReasonStarted, 1)

	response, err := registry.RequestStop(context.Background(), "worker", apitypes.ParticipantWorkStopRequest{
		LeaseID: lease.LeaseID, RoomID: lease.RoomID, RequestID: lease.RequestID,
	})
	if err != nil || !response.Accepted || response.State != "stop_requested" {
		t.Fatalf("stop before first status patch: response=%+v err=%v", response, err)
	}
	if len(controller.refs) != 1 || controller.refs[0].LeaseID != lease.LeaseID {
		t.Fatalf("turn controller refs = %+v, want lease %s", controller.refs, lease.LeaseID)
	}
	assertWorkEvent(t, events, apitypes.ParticipantWorkReasonStopRequested, 2)
}

func TestRegistryRejectsInvalidCapabilitiesOnLeaseCreation(t *testing.T) {
	now := time.Date(2026, 7, 14, 12, 0, 0, 0, time.UTC)
	registry, _ := newTestRegistry(t, &now)
	lease := testLease(NewID())
	lease.Capabilities = []string{"turn_stop_v2"}
	if _, err := registry.StartOrRenew(context.Background(), lease); !errors.Is(err, ErrInvalidStatus) {
		t.Fatalf("invalid lease capabilities error = %v, want invalid status", err)
	}
	lease.Capabilities = []string{
		apitypes.ParticipantWorkCapabilityTurnStopV1,
		apitypes.ParticipantWorkCapabilityTurnStopV1,
	}
	if _, err := registry.StartOrRenew(context.Background(), lease); !errors.Is(err, ErrInvalidStatus) {
		t.Fatalf("duplicate lease capabilities error = %v, want invalid status", err)
	}
}

type testTurnController struct {
	refs []agentruntime.TurnRef
}

func (c *testTurnController) StopTurn(_ context.Context, ref agentruntime.TurnRef) error {
	c.refs = append(c.refs, ref)
	return nil
}

type resolvingTestTurnController struct {
	testTurnController
	ref agentruntime.TurnRef
}

func (c *resolvingTestTurnController) TurnRefForRequest(roomID, requestID, threadRootID string) (agentruntime.TurnRef, bool) {
	if c.ref.RoomID == roomID && c.ref.RequestID == requestID && c.ref.ThreadRootID == threadRootID {
		return c.ref, true
	}
	return agentruntime.TurnRef{}, false
}

func TestActiveRoomsExcludeExpiredLeasesBeforeSweep(t *testing.T) {
	now := time.Date(2026, 9, 7, 12, 0, 0, 0, time.UTC)
	registry, _ := newTestRegistry(t, &now)
	lease := testLease(NewID())
	if _, err := registry.StartOrRenew(context.Background(), lease); err != nil {
		t.Fatal(err)
	}
	if got := registry.ActiveWorkSnapshot(); len(got) != 1 || got[0].LeaseID != lease.LeaseID || len(registry.ActiveWork("")) != 0 {
		t.Fatalf("invalid snapshot %+v", got)
	}
	rooms := registry.ActiveRooms("worker")
	if len(rooms) != 1 || rooms[0] != lease.RoomID {
		t.Fatalf("active rooms = %v", rooms)
	}
	now = now.Add(time.Minute)
	if got := registry.ActiveWorkSnapshot(); len(got) != 0 || got == nil {
		t.Fatalf("expired snapshot %+v", got)
	}
	if rooms := registry.ActiveRooms("worker"); len(rooms) != 0 {
		t.Fatalf("stale scope survived: %v", rooms)
	}
}

func TestRegistryUnknownDeleteAndExpiry(t *testing.T) {
	now := time.Date(2026, 7, 14, 12, 0, 0, 0, time.UTC)
	registry, events := newTestRegistry(t, &now)
	unknownID := NewID()
	if err := registry.Stop(context.Background(), "pt-worker", unknownID); err != nil {
		t.Fatal(err)
	}
	assertNoWorkEvent(t, events)
	unknown := testLease(unknownID)
	if _, err := registry.StartOrRenew(context.Background(), unknown); !errors.Is(err, ErrClosed) {
		t.Fatalf("put after unknown delete error = %v, want closed", err)
	}

	lease := testLease(NewID())
	lease.TTLSeconds = 1
	lease.TTLExplicit = true
	started, err := registry.StartOrRenew(context.Background(), lease)
	if err != nil {
		t.Fatal(err)
	}
	if want := now.Add(5 * time.Second); !started.ExpiresAt.Equal(want) {
		t.Fatalf("clamped lower expiry = %s, want %s", started.ExpiresAt, want)
	}
	assertWorkEvent(t, events, apitypes.ParticipantWorkReasonStarted, 1)
	now = started.ExpiresAt
	registry.Sweep(now)
	expired := assertWorkEvent(t, events, apitypes.ParticipantWorkReasonExpired, 2)
	if !expired.ExpiresAt.Equal(started.ExpiresAt) {
		t.Fatalf("expired event changed expires_at: %s != %s", expired.ExpiresAt, started.ExpiresAt)
	}
}

func TestRegistryKeepsConcurrentLeasesIndependent(t *testing.T) {
	now := time.Date(2026, 7, 14, 12, 0, 0, 0, time.UTC)
	registry, _ := newTestRegistry(t, &now)
	first := testLease(NewID())
	second := testLease(NewID())
	second.RequestID = "message-2"
	if _, err := registry.StartOrRenew(context.Background(), first); err != nil {
		t.Fatal(err)
	}
	if _, err := registry.StartOrRenew(context.Background(), second); err != nil {
		t.Fatal(err)
	}
	if got := registry.ActiveCount("room-1", "user-worker"); got != 2 {
		t.Fatalf("active count = %d, want 2", got)
	}
	if err := registry.Stop(context.Background(), first.ParticipantID, first.LeaseID); err != nil {
		t.Fatal(err)
	}
	if got := registry.ActiveCount("room-1", "pt-worker"); got != 1 {
		t.Fatalf("active count after first release = %d, want 1", got)
	}
}

func TestRegistryConcurrentRenewAndReleaseCannotResurrectLease(t *testing.T) {
	now := time.Date(2026, 7, 14, 12, 0, 0, 0, time.UTC)
	registry, _ := newTestRegistry(t, &now)
	lease := testLease(NewID())
	if _, err := registry.StartOrRenew(context.Background(), lease); err != nil {
		t.Fatal(err)
	}

	start := make(chan struct{})
	var workers sync.WaitGroup
	for index := 0; index < 32; index++ {
		workers.Add(1)
		go func(release bool) {
			defer workers.Done()
			<-start
			if release {
				_ = registry.Stop(context.Background(), lease.ParticipantID, lease.LeaseID)
				return
			}
			_, _ = registry.StartOrRenew(context.Background(), lease)
		}(index%2 == 0)
	}
	close(start)
	workers.Wait()

	if got := registry.ActiveCount(lease.RoomID, lease.ParticipantID); got != 0 {
		t.Fatalf("active count after concurrent release = %d, want 0", got)
	}
	if _, err := registry.StartOrRenew(context.Background(), lease); !errors.Is(err, ErrClosed) {
		t.Fatalf("renew after concurrent release error = %v, want closed", err)
	}
}

func TestRegistryConstructionUsesNewEpoch(t *testing.T) {
	first := NewRegistry(nil, nil, nil)
	second := NewRegistry(nil, nil, nil)
	if first.Epoch() == "" || second.Epoch() == "" || first.Epoch() == second.Epoch() {
		t.Fatalf("registry epochs = %q and %q", first.Epoch(), second.Epoch())
	}
}

func TestRegistryStopAndWaitRequiresTerminalReceipt(t *testing.T) {
	for _, outcome := range []string{apitypes.ParticipantWorkOutcomeStopped, apitypes.ParticipantWorkOutcomeStopTimedOut} {
		t.Run(outcome, func(t *testing.T) {
			now := time.Now()
			registry, _ := newTestRegistry(t, &now)
			controls, unsubscribe := registry.controlBus.Subscribe("pt-worker")
			defer unsubscribe()
			lease := testLease(NewID())
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			if _, err := registry.StartOrRenew(ctx, lease); err != nil {
				t.Fatal(err)
			}
			if _, _, err := registry.UpdateStatus(ctx, lease.ParticipantID, lease.LeaseID, apitypes.ParticipantWorkStatusPatchRequest{
				Capabilities: []string{apitypes.ParticipantWorkCapabilityTurnStopV1},
				Sequence:     1, Phase: apitypes.ParticipantWorkPhaseWorking,
			}); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() {
				done <- registry.StopAndWait(ctx, lease.ParticipantID, apitypes.ParticipantWorkStopRequest{
					RoomID: lease.RoomID, LeaseID: lease.LeaseID, RequestID: lease.RequestID,
				})
			}()
			select {
			case <-controls:
			case <-ctx.Done():
				t.Fatal("no stop request")
			}
			select {
			case err := <-done:
				t.Fatal("request acceptance treated as completion", err)
			default:
			}
			if err := registry.Finish(ctx, lease.ParticipantID, lease.LeaseID, outcome); err != nil {
				t.Fatal(err)
			}
			if err := <-done; (err == nil) != (outcome == apitypes.ParticipantWorkOutcomeStopped) {
				t.Fatalf("outcome %s, error %v", outcome, err)
			}
		})
	}
}

func TestRegistryStatusAndTurnStopLifecycle(t *testing.T) {
	now := time.Date(2026, 7, 20, 3, 0, 0, 0, time.UTC)
	registry, events := newTestRegistry(t, &now)
	controls, cancelControls := registry.controlBus.Subscribe("pt-worker")
	t.Cleanup(cancelControls)
	lease := testLease(NewID())

	started, err := registry.StartOrRenew(context.Background(), lease)
	if err != nil {
		t.Fatal(err)
	}
	assertWorkEvent(t, events, apitypes.ParticipantWorkReasonStarted, 1)
	statusRequest := apitypes.ParticipantWorkStatusPatchRequest{
		Capabilities: []string{
			apitypes.ParticipantWorkCapabilityThinkingStatusV1,
			apitypes.ParticipantWorkCapabilityTurnStopV1,
			apitypes.ParticipantWorkCapabilityStageV1,
		},
		Sequence: 1,
		Phase:    apitypes.ParticipantWorkPhaseThinking,
		Stage:    apitypes.ParticipantWorkStageThinking,
		Thinking: &apitypes.ParticipantThinkingStatus{
			Format: apitypes.ParticipantThinkingFormatPlainText,
			Text:   "checking configuration",
		},
	}
	status, accepted, err := registry.UpdateStatus(context.Background(), "worker", lease.LeaseID, statusRequest)
	if err != nil {
		t.Fatal(err)
	}
	if !accepted || status.Revision != 2 || !status.ExpiresAt.Equal(started.ExpiresAt) {
		t.Fatalf("status update = %#v, accepted=%v", status, accepted)
	}
	if status.Status == nil || status.Status.Stage != apitypes.ParticipantWorkStageThinking ||
		status.Status.Thinking == nil || status.Status.Thinking.Text != "checking configuration" {
		t.Fatalf("thinking status = %#v", status.Status)
	}
	assertWorkEvent(t, events, apitypes.ParticipantWorkReasonStatusUpdated, 2)

	if _, accepted, err := registry.UpdateStatus(context.Background(), "worker", lease.LeaseID, statusRequest); err != nil || accepted {
		t.Fatalf("stale status accepted=%v err=%v", accepted, err)
	}
	assertNoWorkEvent(t, events)

	now = now.Add(time.Second)
	stop, err := registry.RequestStop(context.Background(), "worker", apitypes.ParticipantWorkStopRequest{
		RoomID:    lease.RoomID,
		LeaseID:   lease.LeaseID,
		RequestID: lease.RequestID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !stop.Accepted || stop.State != "stop_requested" || !stop.RequestedAt.Equal(now) {
		t.Fatalf("stop response = %#v", stop)
	}
	stopping := assertWorkEvent(t, events, apitypes.ParticipantWorkReasonStopRequested, 3)
	if stopping.StopRequestedAt == nil || !stopping.StopRequestedAt.Equal(now) {
		t.Fatalf("stop update = %#v", stopping)
	}
	select {
	case control := <-controls:
		if control.LeaseID != lease.LeaseID || control.RequestID != lease.RequestID {
			t.Fatalf("control = %#v", control)
		}
	default:
		t.Fatal("missing stop control")
	}

	repeated, err := registry.RequestStop(context.Background(), "worker", apitypes.ParticipantWorkStopRequest{
		RoomID:    lease.RoomID,
		LeaseID:   lease.LeaseID,
		RequestID: lease.RequestID,
	})
	if err != nil || !repeated.RequestedAt.Equal(stop.RequestedAt) {
		t.Fatalf("repeated stop = %#v, err=%v", repeated, err)
	}
	assertNoWorkEvent(t, events)

	statusRequest.Sequence = 2
	statusRequest.Thinking.Text = "must remain frozen"
	frozen, accepted, err := registry.UpdateStatus(context.Background(), "worker", lease.LeaseID, statusRequest)
	if err != nil || !accepted {
		t.Fatalf("status after stop accepted=%v err=%v", accepted, err)
	}
	if frozen.Status == nil || frozen.Status.Thinking == nil || frozen.Status.Thinking.Text != "checking configuration" {
		t.Fatalf("frozen status = %#v", frozen.Status)
	}
	assertNoWorkEvent(t, events)

	if err := registry.Finish(context.Background(), "worker", lease.LeaseID, apitypes.ParticipantWorkOutcomeStopped); err != nil {
		t.Fatal(err)
	}
	stopped := assertWorkEvent(t, events, apitypes.ParticipantWorkReasonStopped, 4)
	if stopped.StopState != apitypes.ParticipantWorkStopStateStopped {
		t.Fatalf("stopped update = %#v", stopped)
	}
	if err := registry.Finish(context.Background(), "worker", lease.LeaseID, apitypes.ParticipantWorkOutcomeStopped); err != nil {
		t.Fatal(err)
	}
	assertNoWorkEvent(t, events)
	if _, _, err := registry.UpdateStatus(context.Background(), "worker", lease.LeaseID, statusRequest); !errors.Is(err, ErrClosed) {
		t.Fatalf("late status error = %v, want closed", err)
	}
	if _, err := registry.RequestStop(context.Background(), "worker", apitypes.ParticipantWorkStopRequest{
		RoomID: lease.RoomID, LeaseID: lease.LeaseID, RequestID: lease.RequestID,
	}); !errors.Is(err, ErrClosed) {
		t.Fatalf("late stop error = %v, want closed", err)
	}
}

func TestRegistryReportsTurnControlFailureAndAllowsRetry(t *testing.T) {
	now := time.Date(2026, 7, 22, 13, 0, 0, 0, time.UTC)
	registry, events := newTestRegistry(t, &now)
	lease := testLease(NewID())
	if _, err := registry.StartOrRenew(context.Background(), lease); err != nil {
		t.Fatal(err)
	}
	assertWorkEvent(t, events, apitypes.ParticipantWorkReasonStarted, 1)
	if _, _, err := registry.UpdateStatus(context.Background(), "worker", lease.LeaseID, apitypes.ParticipantWorkStatusPatchRequest{
		Capabilities: []string{apitypes.ParticipantWorkCapabilityTurnStopV1},
		Sequence:     1,
		Phase:        apitypes.ParticipantWorkPhaseWorking,
	}); err != nil {
		t.Fatal(err)
	}
	assertWorkEvent(t, events, apitypes.ParticipantWorkReasonStatusUpdated, 2)

	request := apitypes.ParticipantWorkStopRequest{RoomID: lease.RoomID, LeaseID: lease.LeaseID, RequestID: lease.RequestID}
	if _, err := registry.RequestStop(context.Background(), "worker", request); !errors.Is(err, ErrTurnControlFailed) {
		t.Fatalf("stop delivery error = %v", err)
	}
	assertWorkEvent(t, events, apitypes.ParticipantWorkReasonStopRequested, 3)
	failed := assertWorkEvent(t, events, apitypes.ParticipantWorkReasonStopFailed, 4)
	if failed.StopState != apitypes.ParticipantWorkStopStateFailed || failed.StopError == "" {
		t.Fatalf("failed stop update = %#v", failed)
	}

	delivered := false
	unregister := registry.RegisterTurnController("pt-worker", turnControllerFunc(func(context.Context, agentruntime.TurnRef) error {
		delivered = true
		return nil
	}))
	defer unregister()
	now = now.Add(time.Second)
	retried, err := registry.RequestStop(context.Background(), "worker", request)
	if err != nil {
		t.Fatal(err)
	}
	if !delivered || !retried.RequestedAt.Equal(now) {
		t.Fatalf("retry response = %#v, delivered=%v", retried, delivered)
	}
	retrying := assertWorkEvent(t, events, apitypes.ParticipantWorkReasonStopRequested, 5)
	if retrying.StopState != apitypes.ParticipantWorkStopStateRequested || retrying.StopError != "" {
		t.Fatalf("retry stop update = %#v", retrying)
	}
	if err := registry.Stop(context.Background(), "worker", lease.LeaseID); err != nil {
		t.Fatal(err)
	}
	assertWorkEvent(t, events, apitypes.ParticipantWorkReasonReleased, 6)
}

func TestRegistryReportsTurnControlTimeout(t *testing.T) {
	now := time.Date(2026, 7, 22, 13, 0, 0, 0, time.UTC)
	registry, events := newTestRegistry(t, &now)
	lease := testLease(NewID())
	if _, err := registry.StartOrRenew(context.Background(), lease); err != nil {
		t.Fatal(err)
	}
	assertWorkEvent(t, events, apitypes.ParticipantWorkReasonStarted, 1)
	if _, _, err := registry.UpdateStatus(context.Background(), "worker", lease.LeaseID, apitypes.ParticipantWorkStatusPatchRequest{
		Capabilities: []string{apitypes.ParticipantWorkCapabilityTurnStopV1},
		Sequence:     1,
		Phase:        apitypes.ParticipantWorkPhaseWorking,
	}); err != nil {
		t.Fatal(err)
	}
	assertWorkEvent(t, events, apitypes.ParticipantWorkReasonStatusUpdated, 2)
	unregister := registry.RegisterTurnController("pt-worker", turnControllerFunc(func(context.Context, agentruntime.TurnRef) error {
		return context.DeadlineExceeded
	}))
	defer unregister()

	if _, err := registry.RequestStop(context.Background(), "worker", apitypes.ParticipantWorkStopRequest{
		RoomID: lease.RoomID, LeaseID: lease.LeaseID, RequestID: lease.RequestID,
	}); !errors.Is(err, ErrTurnControlTimedOut) {
		t.Fatalf("stop timeout error = %v", err)
	}
	assertWorkEvent(t, events, apitypes.ParticipantWorkReasonStopRequested, 3)
	timedOut := assertWorkEvent(t, events, apitypes.ParticipantWorkReasonStopTimedOut, 4)
	if timedOut.StopState != apitypes.ParticipantWorkStopStateTimedOut {
		t.Fatalf("timed out stop update = %#v", timedOut)
	}
	if err := registry.Finish(context.Background(), "worker", lease.LeaseID, apitypes.ParticipantWorkOutcomeStopTimedOut); err != nil {
		t.Fatal(err)
	}
	terminal := assertWorkEvent(t, events, apitypes.ParticipantWorkReasonStopTimedOut, 5)
	if terminal.State != apitypes.ParticipantWorkStateIdle || terminal.StopState != apitypes.ParticipantWorkStopStateTimedOut {
		t.Fatalf("terminal timeout update = %#v", terminal)
	}
}

func TestRegistryRejectsInvalidStatusAndStopMetadata(t *testing.T) {
	now := time.Date(2026, 7, 20, 3, 0, 0, 0, time.UTC)
	registry, events := newTestRegistry(t, &now)
	lease := testLease(NewID())
	if _, err := registry.StartOrRenew(context.Background(), lease); err != nil {
		t.Fatal(err)
	}
	assertWorkEvent(t, events, apitypes.ParticipantWorkReasonStarted, 1)

	if _, _, err := registry.UpdateStatus(context.Background(), "worker", lease.LeaseID, apitypes.ParticipantWorkStatusPatchRequest{
		Capabilities: []string{apitypes.ParticipantWorkCapabilityThinkingStatusV1},
		Sequence:     1,
		Phase:        apitypes.ParticipantWorkPhaseThinking,
		Thinking: &apitypes.ParticipantThinkingStatus{
			Format: apitypes.ParticipantThinkingFormatPlainText,
			Text:   strings.Repeat("x", MaxThinkingBytes+1),
		},
	}); !errors.Is(err, ErrInvalidStatus) {
		t.Fatalf("oversized status error = %v", err)
	}
	if _, _, err := registry.UpdateStatus(context.Background(), "worker", lease.LeaseID, apitypes.ParticipantWorkStatusPatchRequest{
		Capabilities: []string{apitypes.ParticipantWorkCapabilityThinkingStatusV1},
		Sequence:     1,
		Phase:        apitypes.ParticipantWorkPhaseThinking,
		Stage:        apitypes.ParticipantWorkStagePreparingReply,
	}); !errors.Is(err, ErrInvalidStatus) {
		t.Fatalf("stage without capability error = %v", err)
	}
	if _, _, err := registry.UpdateStatus(context.Background(), "worker", lease.LeaseID, apitypes.ParticipantWorkStatusPatchRequest{
		Capabilities: []string{
			apitypes.ParticipantWorkCapabilityThinkingStatusV1,
			apitypes.ParticipantWorkCapabilityStageV1,
		},
		Sequence: 1,
		Phase:    apitypes.ParticipantWorkPhaseWorking,
		Stage:    apitypes.ParticipantWorkStagePreparingReply,
	}); !errors.Is(err, ErrInvalidStatus) {
		t.Fatalf("stage with incompatible phase error = %v", err)
	}
	if _, err := registry.RequestStop(context.Background(), "worker", apitypes.ParticipantWorkStopRequest{
		RoomID: lease.RoomID, LeaseID: lease.LeaseID, RequestID: lease.RequestID,
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("stop without capability error = %v", err)
	}
}

func TestRegistryDoesNotInterruptPersistedTurnProgressOnLeaseEndOrExpiry(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	imService := im.NewServiceFromBootstrap(im.Bootstrap{
		CurrentUserID: "user-admin",
		Users: []im.User{
			{ID: "user-admin", Name: "Admin"},
			{ID: "user-worker", Name: "Worker"},
		},
		Rooms: []im.Room{{ID: "room-1", Members: []string{"user-admin", "user-worker"}}},
	})
	participantService := participant.NewService(participant.NewMemoryStore([]apitypes.Participant{{
		ID:              "pt-worker",
		Channel:         participant.ChannelCSGClaw,
		Type:            participant.TypeAgent,
		ChannelUserRef:  "u-worker",
		LifecycleStatus: participant.LifecycleStatusActive,
	}}))
	registry := NewRegistry(
		participantService,
		imService,
		NewBus(),
		WithClock(func() time.Time { return now }),
		WithEpoch("epoch-test"),
		WithControlBus(NewControlBus()),
	)
	deliverRunning := func(messageID, requestID string) {
		t.Helper()
		metadata := map[string]any{"csgclaw": map[string]any{
			"delivery_kind": "activity",
			"request_id":    requestID,
			"turn_progress": map[string]any{
				"id": "turn", "revision": float64(1), "status": "running",
				"capabilities": []any{"turn_stop_v1"},
				"started_at":   "2026-12-29T11:59:00Z", "updated_at": "2026-12-29T11:59:30Z", "items": []any{},
			},
		}}
		if _, err := imService.DeliverMessage(im.DeliverMessageRequest{
			RoomID: "room-1", SenderID: "user-admin", MessageID: messageID,
			Content: "partial", Metadata: metadata,
		}); err != nil {
			t.Fatal(err)
		}
	}
	progressStatus := func(messageID string) string {
		t.Helper()
		room, _ := imService.Room("room-1")
		for _, message := range room.Messages {
			if message.ID == messageID {
				meta, _ := message.Metadata["csgclaw"].(map[string]any)
				progress, _ := meta["turn_progress"].(map[string]any)
				status, _ := progress["status"].(string)
				return status
			}
		}
		return ""
	}
	lease := testLease(NewID())
	lease.RequestID = "req-finish"
	deliverRunning("turn-finish", lease.RequestID)
	if _, err := registry.StartOrRenew(context.Background(), lease); err != nil {
		t.Fatal(err)
	}
	if err := registry.Finish(context.Background(), "worker", lease.LeaseID, apitypes.ParticipantWorkOutcomeReleased); err != nil {
		t.Fatal(err)
	}
	if status := progressStatus("turn-finish"); status != "running" {
		t.Fatalf("finish changed persisted progress to %q without an explicit stop", status)
	}

	expired := testLease(NewID())
	expired.RequestID = "req-expire"
	deliverRunning("turn-expire", expired.RequestID)
	if _, err := registry.StartOrRenew(context.Background(), expired); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Minute)
	registry.Sweep(now)
	if status := progressStatus("turn-expire"); status != "running" {
		t.Fatalf("expired lease changed persisted progress to %q without proving runtime exit", status)
	}
	now = now.Add(time.Second)
	if renewed, err := registry.StartOrRenew(context.Background(), expired); err != nil || renewed.LeaseID != expired.LeaseID {
		t.Fatalf("lease did not recover after transient expiry: update=%+v err=%v", renewed, err)
	}
	changed, err := imService.InterruptTurnProgress("room-1", expired.RequestID, "", "user-admin")
	if err != nil || !changed {
		t.Fatalf("explicit stop reconciliation changed=%v err=%v", changed, err)
	}
	if status := progressStatus("turn-expire"); status != "interrupted" {
		t.Fatalf("explicit stop left persisted progress %q, want interrupted", status)
	}
}

func newTestRegistry(t *testing.T, now *time.Time) (*Registry, <-chan Event) {
	t.Helper()
	imService := im.NewServiceFromBootstrap(im.Bootstrap{
		CurrentUserID: "user-admin",
		Users: []im.User{
			{ID: "user-admin", Name: "Admin"},
			{ID: "user-worker", Name: "Worker"},
		},
		Rooms: []im.Room{{ID: "room-1", Members: []string{"user-admin", "u-worker"}}},
	})
	participantService := participant.NewService(participant.NewMemoryStore([]apitypes.Participant{{
		ID:              "pt-worker",
		Channel:         participant.ChannelCSGClaw,
		Type:            participant.TypeAgent,
		ChannelUserRef:  "u-worker",
		LifecycleStatus: participant.LifecycleStatusActive,
	}}))
	bus := NewBus()
	controlBus := NewControlBus()
	events, cancel := bus.Subscribe()
	t.Cleanup(cancel)
	return NewRegistry(
		participantService,
		imService,
		bus,
		WithClock(func() time.Time { return *now }),
		WithEpoch("epoch-test"),
		WithControlBus(controlBus),
	), events
}

func testLease(id string) ParticipantWorkLease {
	return ParticipantWorkLease{
		ParticipantID: "worker",
		LeaseID:       id,
		RoomID:        "room-1",
		RequestID:     "message-1",
		Kind:          apitypes.ParticipantWorkKindAgentTurn,
	}
}

func assertWorkEvent(t *testing.T, events <-chan Event, reason string, revision uint64) apitypes.ParticipantWorkUpdate {
	t.Helper()
	select {
	case event := <-events:
		if event.Type != EventTypeParticipantWorkUpdated || event.Work.Reason != reason || event.Work.Revision != revision {
			t.Fatalf("event = %#v, want reason %q revision %d", event, reason, revision)
		}
		return event.Work
	default:
		t.Fatalf("missing work event reason %q revision %d", reason, revision)
		return apitypes.ParticipantWorkUpdate{}
	}
}

func assertNoWorkEvent(t *testing.T, events <-chan Event) {
	t.Helper()
	select {
	case event := <-events:
		t.Fatalf("unexpected event: %#v", event)
	default:
	}
}

// The capability list is a whitelist. A patch that carries turn_steer_v1 has to
// pass validation, or the whole status update is rejected and the lease never
// advertises guidance: the composer hides the button and every steer request
// answers 409 without any test going red.
func TestRegistryAcceptsTheSteerCapabilityInAStatusPatch(t *testing.T) {
	now := time.Date(2026, 7, 20, 3, 0, 0, 0, time.UTC)
	registry, _ := newTestRegistry(t, &now)
	lease := testLease(NewID())
	if _, err := registry.StartOrRenew(context.Background(), lease); err != nil {
		t.Fatal(err)
	}

	status, accepted, err := registry.UpdateStatus(context.Background(), "worker", lease.LeaseID, apitypes.ParticipantWorkStatusPatchRequest{
		Capabilities: []string{
			apitypes.ParticipantWorkCapabilityTurnStopV1,
			apitypes.ParticipantWorkCapabilitySteerV1,
		},
		Sequence: 1,
		Phase:    apitypes.ParticipantWorkPhaseWorking,
	})
	if err != nil || !accepted {
		t.Fatalf("steer capability rejected: accepted=%v err=%v", accepted, err)
	}
	advertised := false
	for _, capability := range status.Capabilities {
		if capability == apitypes.ParticipantWorkCapabilitySteerV1 {
			advertised = true
		}
	}
	if !advertised {
		t.Fatalf("lease does not advertise steer: %#v", status.Capabilities)
	}
	// The other half of the contract: a capability outside the whitelist rejects
	// the whole patch instead of being stored, which is what makes `turn_steer_v1`
	// an explicit value rather than a free-form string.
	if _, _, err := registry.UpdateStatus(context.Background(), "worker", lease.LeaseID, apitypes.ParticipantWorkStatusPatchRequest{
		Capabilities: []string{"turn_steer_v2"},
		Sequence:     2,
		Phase:        apitypes.ParticipantWorkPhaseWorking,
	}); !errors.Is(err, ErrInvalidStatus) {
		t.Fatalf("unknown capability: err=%v, want ErrInvalidStatus", err)
	}
}
