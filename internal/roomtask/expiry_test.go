package roomtask

import (
	"errors"
	"strings"
	"testing"
	"time"

	"csgclaw/internal/taskcore"
)

var errDeliveryDown = errors.New("delivery is down")

func ageTask(t *testing.T, core *taskcore.Service, id string, age time.Duration) {
	t.Helper()
	if err := core.Mutate(id, func(a *taskcore.Snapshot, _ func() (string, error)) error {
		stamp := time.Now().Add(-age)
		if a.Root.ID == id {
			a.Root.UpdatedAt = stamp
			return nil
		}
		for i := range a.Children {
			if a.Children[i].ID == id {
				a.Children[i].UpdatedAt = stamp
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestExpireOverdueFailsAStalledRoomChild(t *testing.T) {
	s, core, _, _ := fixture(t)
	root := rootTask(t, s)
	if err := s.Plan("room-a", root.ID, "Build then QA", standardPlan(), true); err != nil {
		t.Fatal(err)
	}
	dev := childFor(t, s, "dev")
	if err := s.Dispatch("room-a", dev.ID, ""); err != nil {
		t.Fatal(err)
	}
	ageTask(t, core, dev.ID, 2*time.Hour)

	if got := s.ExpireOverdue("room-a", time.Now()); got != 1 {
		t.Fatalf("expired = %d, want 1", got)
	}
	task, ok := core.Get(dev.ID)
	if !ok || task.Status != taskcore.StatusFailed {
		t.Fatalf("status = %q, want failed", task.Status)
	}
	if !strings.Contains(task.Error, "task idle for") {
		t.Fatalf("error = %q, want the idle explanation", task.Error)
	}
}

func TestExpireOverdueKeepsTheParentWhileAChildRuns(t *testing.T) {
	s, core, _, _ := fixture(t)
	root := rootTask(t, s)
	if err := s.Plan("room-a", root.ID, "Build then QA", standardPlan(), true); err != nil {
		t.Fatal(err)
	}
	ageTask(t, core, root.ID, 3*time.Hour)

	if got := s.ExpireOverdue("room-a", time.Now()); got != 0 {
		t.Fatalf("expired = %d, a parent with live children must survive", got)
	}
}

func TestExpireOverdueSkipsRecoveryRequiredWork(t *testing.T) {
	s, core, _, _ := fixture(t)
	root := rootTask(t, s)
	if err := s.Plan("room-a", root.ID, "Build then QA", standardPlan(), true); err != nil {
		t.Fatal(err)
	}
	dev := childFor(t, s, "dev")
	if err := s.Dispatch("room-a", dev.ID, ""); err != nil {
		t.Fatal(err)
	}
	if err := core.Mutate(dev.ID, func(a *taskcore.Snapshot, _ func() (string, error)) error {
		a.Children[0].RecoveryRequired = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	ageTask(t, core, dev.ID, 3*time.Hour)

	if got := s.ExpireOverdue("room-a", time.Now()); got != 0 {
		t.Fatalf("expired = %d, recovery work is waiting on a human", got)
	}
}

func TestExpireOverdueUsesTheQueueWindowForUnclaimedWork(t *testing.T) {
	s, core, _, _ := fixture(t)
	root := rootTask(t, s)
	if err := s.Plan("room-a", root.ID, "Build then QA", standardPlan(), true); err != nil {
		t.Fatal(err)
	}
	dev := childFor(t, s, "dev")
	if err := s.Dispatch("room-a", dev.ID, ""); err != nil {
		t.Fatal(err)
	}
	ageTask(t, core, dev.ID, 45*time.Minute)

	if got := s.ExpireOverdue("room-a", time.Now()); got != 1 {
		t.Fatalf("expired = %d, a dispatched task idle past the queue window must end", got)
	}
}

func TestRetryDeliveryDoesNotReplayDeliveredEvents(t *testing.T) {
	s, _, _, projections := fixture(t)
	root := rootTask(t, s)
	if err := s.Plan("room-a", root.ID, "Build then QA", standardPlan(), true); err != nil {
		t.Fatal(err)
	}
	if len(*projections) == 0 {
		t.Fatal("plan delivered nothing")
	}
	delivered := len(*projections)
	if err := s.RetryDelivery("room-a"); err != nil {
		t.Fatal(err)
	}
	if len(*projections) != delivered {
		t.Fatalf("replay sent %d duplicates", len(*projections)-delivered)
	}
}

func TestRetryDeliveryStillSendsNewEvents(t *testing.T) {
	s, _, _, projections := fixture(t)
	root := rootTask(t, s)
	if err := s.Plan("room-a", root.ID, "Build then QA", standardPlan(), true); err != nil {
		t.Fatal(err)
	}
	dev := childFor(t, s, "dev")
	if err := s.RetryDelivery("room-a"); err != nil {
		t.Fatal(err)
	}
	delivered := len(*projections)
	if err := s.Dispatch("room-a", dev.ID, ""); err != nil {
		t.Fatal(err)
	}
	if len(*projections) <= delivered {
		t.Fatal("a new dispatch event was not delivered")
	}
}

func TestRetryDeliveryDoesNotAdvancePastAFailedSend(t *testing.T) {
	store, err := taskcore.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	core := taskcore.NewService(taskcore.WithStore(store))
	roster := Roster{RoomID: "room-a", ManagerID: "manager", WorkerIDs: []string{"dev", "qa"}}
	attempts := 0
	var s *Service
	s = NewService(core, func(room string) (Roster, bool) { return roster, room == roster.RoomID }, func(Projection) error {
		attempts++
		if attempts == 1 {
			return errDeliveryDown
		}
		return nil
	})
	root, err := s.Create("room-a", "source-1", "admin", "Build", "Body")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Plan("room-a", root.ID, "Plan", standardPlan(), true); err == nil {
		t.Fatal("a failing sink must surface as a delivery error")
	}
	before := attempts
	if err := s.RetryDelivery("room-a"); err != nil {
		t.Fatal(err)
	}
	if attempts <= before {
		t.Fatal("the failed event was skipped on retry")
	}
}
