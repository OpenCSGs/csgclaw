package api

import (
	"context"
	"testing"
	"time"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/channel"
	"csgclaw/internal/im"
	"csgclaw/internal/worklease"
)

func TestWaitTurnStoppedAcceptsNaturalIdleAfterStop(t *testing.T) {
	events := make(chan worklease.Event, 1)
	events <- worklease.Event{Work: apitypes.ParticipantWorkUpdate{
		LeaseID:   "lease-1",
		State:     apitypes.ParticipantWorkStateIdle,
		StopState: "",
	}}
	if !waitTurnStopped(context.Background(), events, "lease-1") {
		t.Fatal("natural idle completion should be accepted")
	}
}

func TestWaitTurnStoppedRejectsFailedStop(t *testing.T) {
	events := make(chan worklease.Event, 1)
	events <- worklease.Event{Work: apitypes.ParticipantWorkUpdate{
		LeaseID:   "lease-1",
		State:     apitypes.ParticipantWorkStateIdle,
		StopState: apitypes.ParticipantWorkStopStateFailed,
	}}
	if waitTurnStopped(context.Background(), events, "lease-1") {
		t.Fatal("failed stop must not be treated as stopped")
	}
}

func TestWaitTurnStoppedTimesOut(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if waitTurnStopped(ctx, make(chan worklease.Event), "lease-1") {
		t.Fatal("timeout must not be treated as stopped")
	}
}

func TestActiveLeaseForUsesRoomAndThread(t *testing.T) {
	work := []apitypes.ParticipantWorkUpdate{
		{LeaseID: "main", RoomID: "room-1", ThreadRootID: ""},
		{LeaseID: "thread", RoomID: "room-1", ThreadRootID: "root-1"},
	}
	if lease, ok := activeLeaseFor(work, "room-1", "root-1"); !ok || lease.LeaseID != "thread" {
		t.Fatalf("thread lease = %+v, %t", lease, ok)
	}
	if lease, ok := activeLeaseFor(work, "room-1", ""); !ok || lease.LeaseID != "main" {
		t.Fatalf("main lease = %+v, %t", lease, ok)
	}
	if _, ok := activeLeaseFor(work, "room-2", ""); ok {
		t.Fatal("another room must not match")
	}
}

func TestParticipantQueueItemOwnedByCurrentUser(t *testing.T) {
	svc := im.NewServiceFromBootstrap(im.Bootstrap{
		CurrentUserID: "u-admin",
		Users: []im.User{
			{ID: "u-admin", Name: "Admin", Role: "admin"},
			{ID: "u-alice", Name: "Alice", Role: "worker"},
		},
	})
	h := &Handler{im: svc}
	if !h.participantQueueItemOwnedByCurrentUser(channel.QueueItem{SenderID: "user-admin"}) {
		t.Fatal("canonical admin sender should be owned")
	}
	if h.participantQueueItemOwnedByCurrentUser(channel.QueueItem{SenderID: "user-alice"}) {
		t.Fatal("another sender must not be owned")
	}
	if !h.participantQueueItemOwnedByCurrentUser(channel.QueueItem{SenderID: ""}) {
		t.Fatal("legacy item without a sender should not be hidden")
	}
}
