package worklease

import (
	"context"
	"errors"
	"testing"
	"time"

	agentruntime "csgclaw/internal/runtime"
)

type turnControllerFunc func(context.Context, agentruntime.TurnRef) error

func (f turnControllerFunc) StopTurn(ctx context.Context, ref agentruntime.TurnRef) error {
	return f(ctx, ref)
}

func TestTurnControlDispatcherUsesLatestParticipantController(t *testing.T) {
	called := ""
	fallback := turnControllerFunc(func(context.Context, agentruntime.TurnRef) error {
		called = "fallback"
		return nil
	})
	dispatcher := NewTurnControlDispatcher(fallback)
	unregisterFirst := dispatcher.RegisterTurnController("pt-worker", turnControllerFunc(func(context.Context, agentruntime.TurnRef) error {
		called = "first"
		return nil
	}))
	unregisterSecond := dispatcher.RegisterTurnController("pt-worker", turnControllerFunc(func(context.Context, agentruntime.TurnRef) error {
		called = "second"
		return nil
	}))

	unregisterFirst()
	if err := dispatcher.StopTurn(context.Background(), agentruntime.TurnRef{ParticipantID: "pt-worker"}); err != nil {
		t.Fatal(err)
	}
	if called != "second" {
		t.Fatalf("controller = %q, want second", called)
	}

	unregisterSecond()
	if err := dispatcher.StopTurn(context.Background(), agentruntime.TurnRef{ParticipantID: "pt-worker"}); err != nil {
		t.Fatal(err)
	}
	if called != "fallback" {
		t.Fatalf("controller = %q, want fallback", called)
	}
}

func TestTurnControlDispatcherFindsOverlappingMatchingTurn(t *testing.T) {
	dispatcher := NewTurnControlDispatcher(nil)
	dispatcher.RegisterTurnController("pt-worker", turnControllerFunc(func(_ context.Context, ref agentruntime.TurnRef) error {
		if ref.LeaseID == "old-lease" {
			return nil
		}
		return agentruntime.ErrTurnNotFound
	}))
	dispatcher.RegisterTurnController("pt-worker", turnControllerFunc(func(context.Context, agentruntime.TurnRef) error {
		return agentruntime.ErrTurnNotFound
	}))
	if err := dispatcher.StopTurn(context.Background(), agentruntime.TurnRef{
		ParticipantID: "pt-worker",
		LeaseID:       "old-lease",
	}); err != nil {
		t.Fatal(err)
	}
}

func TestTurnControlDispatcherFallsBackForUnmatchedLease(t *testing.T) {
	bus := NewControlBus()
	events, unsubscribe := bus.Subscribe("pt-worker")
	defer unsubscribe()
	dispatcher := NewTurnControlDispatcher(bus)
	unregister := dispatcher.RegisterTurnController("pt-worker", turnControllerFunc(func(_ context.Context, ref agentruntime.TurnRef) error {
		if ref.LeaseID == "relay-lease" {
			return nil
		}
		return agentruntime.ErrTurnNotFound
	}))
	defer unregister()

	ref := agentruntime.TurnRef{ParticipantID: "pt-worker", RoomID: "local-room", LeaseID: "local-lease", RequestID: "local-request"}
	if err := dispatcher.StopTurn(context.Background(), ref); err != nil {
		t.Fatal(err)
	}
	select {
	case event := <-events:
		if event.LeaseID != ref.LeaseID || event.RequestID != ref.RequestID {
			t.Fatalf("unexpected fallback event: %+v", event)
		}
	default:
		t.Fatal("unmatched lease did not reach the control bus")
	}
}

func TestTurnControlDispatcherRequestFallbackOmitsLeaseID(t *testing.T) {
	bus := NewControlBus()
	events, unsubscribe := bus.Subscribe("pt-worker")
	defer unsubscribe()
	dispatcher := NewTurnControlDispatcher(bus)
	accepted, err := dispatcher.StopTurnByRequest(context.Background(), "pt-worker", "room-1", "message-1", "thread-a")
	if err != nil || !accepted {
		t.Fatalf("request fallback = %v, %v; want accepted", accepted, err)
	}
	select {
	case event := <-events:
		// Request-level fallback cannot resolve a lease ID here; consumers that
		// match an active turn by LeaseID rely on the registered controller path.
		// This test locks the wire shape and the documented boundary.
		if event.ParticipantID != "pt-worker" || event.RoomID != "room-1" ||
			event.ThreadRootID != "thread-a" || event.RequestID != "message-1" || event.LeaseID != "" {
			t.Fatalf("request fallback event = %+v, want participant/room/thread/request with empty lease_id", event)
		}
	default:
		t.Fatal("request fallback did not publish a control event")
	}
}

type requestTurnController struct {
	stop    func(context.Context, agentruntime.TurnRef) error
	resolve func(roomID, requestID, threadRootID string) (agentruntime.TurnRef, bool)
}

func (c *requestTurnController) StopTurn(ctx context.Context, ref agentruntime.TurnRef) error {
	return c.stop(ctx, ref)
}

func (c *requestTurnController) TurnRefForRequest(roomID, requestID, threadRootID string) (agentruntime.TurnRef, bool) {
	return c.resolve(roomID, requestID, threadRootID)
}

func TestTurnControlDispatcherReportsUnresolvableRequestController(t *testing.T) {
	dispatcher := NewTurnControlDispatcher(nil)
	unregister := dispatcher.RegisterTurnController("pt-worker", turnControllerFunc(func(context.Context, agentruntime.TurnRef) error {
		return nil
	}))
	defer unregister()
	accepted, err := dispatcher.StopTurnByRequest(context.Background(), "pt-worker", "room-1", "message-1", "")
	if accepted || !errors.Is(err, ErrTurnControlUnresolvable) {
		t.Fatalf("stop by request = %v, %v; want false, ErrTurnControlUnresolvable", accepted, err)
	}
}

func TestTurnControlDispatcherResolvesRotatedRequestRefOnce(t *testing.T) {
	var refs []agentruntime.TurnRef
	resolutions := 0
	dispatcher := NewTurnControlDispatcher(nil)
	unregister := dispatcher.RegisterTurnController("pt-worker", &requestTurnController{
		stop: func(_ context.Context, ref agentruntime.TurnRef) error {
			refs = append(refs, ref)
			if ref.LeaseID == "lease-1" {
				return agentruntime.ErrTurnNotFound
			}
			return nil
		},
		resolve: func(roomID, requestID, _ string) (agentruntime.TurnRef, bool) {
			if roomID != "room-1" || requestID != "message-1" {
				return agentruntime.TurnRef{}, false
			}
			resolutions++
			leaseID := "lease-1"
			if resolutions > 1 {
				leaseID = "lease-2"
			}
			return agentruntime.TurnRef{ParticipantID: "pt-worker", RoomID: roomID, RequestID: requestID, LeaseID: leaseID}, true
		},
	})
	defer unregister()
	accepted, err := dispatcher.StopTurnByRequest(context.Background(), "pt-worker", "room-1", "message-1", "")
	if err != nil || !accepted {
		t.Fatalf("stop by request = %v, %v; want accepted", accepted, err)
	}
	if len(refs) != 2 || refs[0].LeaseID != "lease-1" || refs[1].LeaseID != "lease-2" {
		t.Fatalf("stop refs = %+v, want lease-1 then rotated lease-2", refs)
	}
}

func TestTurnControlDispatcherForwardsThreadRootToResolverAndStop(t *testing.T) {
	var refs []agentruntime.TurnRef
	resolvedThreads := make([]string, 0, 2)
	dispatcher := NewTurnControlDispatcher(nil)
	unregister := dispatcher.RegisterTurnController("pt-worker", &requestTurnController{
		stop: func(_ context.Context, ref agentruntime.TurnRef) error {
			refs = append(refs, ref)
			return nil
		},
		resolve: func(roomID, requestID, threadRootID string) (agentruntime.TurnRef, bool) {
			resolvedThreads = append(resolvedThreads, threadRootID)
			if roomID != "room-1" || requestID != "message-1" || threadRootID != "thread-a" {
				return agentruntime.TurnRef{}, false
			}
			return agentruntime.TurnRef{
				ParticipantID: "pt-worker", RoomID: roomID, ThreadRootID: threadRootID,
				RequestID: requestID, LeaseID: "lease-a",
			}, true
		},
	})
	defer unregister()
	accepted, err := dispatcher.StopTurnByRequest(context.Background(), "pt-worker", "room-1", "message-1", "thread-a")
	if err != nil || !accepted {
		t.Fatalf("stop thread-a = %v, %v; want accepted", accepted, err)
	}
	if len(refs) != 1 || refs[0].ThreadRootID != "thread-a" || refs[0].LeaseID != "lease-a" {
		t.Fatalf("stop refs = %+v, want thread-a lease-a", refs)
	}
	accepted, err = dispatcher.StopTurnByRequest(context.Background(), "pt-worker", "room-1", "message-1", "thread-b")
	if err != nil || accepted {
		t.Fatalf("stop thread-b = %v, %v; want false, nil", accepted, err)
	}
	if len(resolvedThreads) != 2 || resolvedThreads[1] != "thread-b" {
		t.Fatalf("resolved threads = %v, want thread-a then thread-b", resolvedThreads)
	}
	if len(refs) != 1 {
		t.Fatalf("thread-b stopped wrong turn refs = %+v", refs)
	}
	if !dispatcher.HasTurnTarget("pt-worker", "room-1", "message-1", "thread-a") ||
		dispatcher.HasTurnTarget("pt-worker", "room-1", "message-1", "thread-b") {
		t.Fatalf("HasTurnTarget did not preserve thread dimension")
	}
}

func TestTurnControlDispatcherListsRequestParticipants(t *testing.T) {
	dispatcher := NewTurnControlDispatcher(nil)
	unregisterDev := dispatcher.RegisterTurnController("pt-dev", &requestTurnController{
		stop: func(context.Context, agentruntime.TurnRef) error { return nil },
		resolve: func(roomID, requestID, threadRootID string) (agentruntime.TurnRef, bool) {
			if roomID != "room-1" || requestID != "task-event" || threadRootID != "" {
				return agentruntime.TurnRef{}, false
			}
			return agentruntime.TurnRef{
				ParticipantID: "pt-dev", RoomID: roomID, RequestID: requestID, LeaseID: "lease-dev",
			}, true
		},
	})
	defer unregisterDev()
	unregisterQA := dispatcher.RegisterTurnController("pt-qa", &requestTurnController{
		stop: func(context.Context, agentruntime.TurnRef) error { return nil },
		resolve: func(roomID, requestID, _ string) (agentruntime.TurnRef, bool) {
			if roomID != "room-1" || requestID != "task-event" {
				return agentruntime.TurnRef{}, false
			}
			// A controller can report a canonical participant ID different from
			// its registration key; callers need the resolved ID for task matching.
			return agentruntime.TurnRef{
				ParticipantID: "pt-qa", RoomID: roomID, RequestID: requestID, LeaseID: "lease-qa",
			}, true
		},
	})
	defer unregisterQA()

	got := dispatcher.TurnParticipantsByRequest("", "room-1", "task-event", "")
	if len(got) != 2 || got[0] != "pt-dev" || got[1] != "pt-qa" {
		t.Fatalf("participants for matching request = %v, want [pt-dev pt-qa]", got)
	}
	if got := dispatcher.TurnParticipantsByRequest("pt-dev", "room-1", "task-event", "thread-a"); len(got) != 0 {
		t.Fatalf("participants for mismatched thread = %v, want none", got)
	}
	if got := dispatcher.TurnParticipantsByRequest("pt-other", "room-1", "task-event", ""); len(got) != 0 {
		t.Fatalf("participants for unrelated participant = %v, want none", got)
	}
}

func TestTurnControlDispatcherUnresolvableIsParticipantScoped(t *testing.T) {
	dispatcher := NewTurnControlDispatcher(nil)
	unregister := dispatcher.RegisterTurnController("pt-other", turnControllerFunc(func(context.Context, agentruntime.TurnRef) error {
		return nil
	}))
	defer unregister()
	accepted, err := dispatcher.StopTurnByRequest(context.Background(), "pt-worker", "room-1", "message-1", "")
	if err != nil || accepted {
		t.Fatalf("stop by request for another participant = %v, %v; want false, nil", accepted, err)
	}
}

func TestControlBusStopTurnReportsDeliveryAvailability(t *testing.T) {
	bus := NewControlBus()
	requestedAt := time.Date(2026, 7, 22, 13, 0, 0, 0, time.UTC)
	ref := agentruntime.TurnRef{
		RegistryEpoch: "epoch-1",
		ParticipantID: "pt-worker",
		RoomID:        "room-1",
		LeaseID:       "lease-1",
		RequestID:     "message-1",
		RequestedAt:   requestedAt,
	}
	if err := bus.StopTurn(context.Background(), ref); !errors.Is(err, agentruntime.ErrTurnControlUnavailable) {
		t.Fatalf("stop without subscriber error = %v", err)
	}

	events, cancel := bus.Subscribe("pt-worker")
	defer cancel()
	if err := bus.StopTurn(context.Background(), ref); err != nil {
		t.Fatal(err)
	}
	select {
	case event := <-events:
		if event.RegistryEpoch != ref.RegistryEpoch || event.LeaseID != ref.LeaseID || !event.RequestedAt.Equal(requestedAt) {
			t.Fatalf("control event = %#v", event)
		}
	default:
		t.Fatal("missing delivered control event")
	}
}
