package roomtask

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"csgclaw/internal/agentengine/contract"
	"csgclaw/internal/taskcore"
)

func fixture(t *testing.T) (*Service, *taskcore.Service, *Roster, *[]Projection) {
	t.Helper()
	store, err := taskcore.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	core := taskcore.NewService(taskcore.WithStore(store))
	r := &Roster{RoomID: "room-a", ManagerID: "manager", WorkerIDs: []string{"dev", "qa"}}
	projections := []Projection{}
	s := NewService(core, func(room string) (Roster, bool) { return *r, room == r.RoomID }, func(p Projection) error {
		// A synchronous sink may read task state without deadlocking.
		if _, ok := core.Get(p.TaskID); !ok {
			t.Fatal("projection before state commit")
		}
		projections = append(projections, p)
		return nil
	})
	return s, core, r, &projections
}
func rootTask(t *testing.T, s *Service) taskcore.Task {
	t.Helper()
	r, err := s.Create("room-a", "source-1", "admin", "Build and test", "Deliver page and QA results")
	if err != nil {
		t.Fatal(err)
	}
	return r
}
func standardPlan() []PlanItem {
	return []PlanItem{{IDRef: "dev", Title: "Build page", Body: "Deliver an HTML file", AssignedTo: "dev"}, {IDRef: "qa", Title: "Test page", AssignedTo: "qa", DependsOnRefs: []string{"dev"}}}
}
func childFor(t *testing.T, s *Service, actor string) taskcore.Task {
	t.Helper()
	for _, c := range s.List("room-a") {
		if c.ParentID != "" && c.AssignedTo == actor {
			return c
		}
	}
	t.Fatal("child missing")
	return taskcore.Task{}
}
func mustUpdate(t *testing.T, s *Service, id, actor, status, result, reason string) {
	t.Helper()
	if _, err := s.Update("room-a", id, actor, status, result, reason); err != nil {
		t.Fatal(err)
	}
}
func feedbackCount(core *taskcore.Service, id string) int {
	n := 0
	for _, e := range core.Events(id) {
		if e.Type == EventFeedback {
			n++
		}
	}
	return n
}

func TestWorkerReturnRequiresClaimAndNeverOverwritesAnExplicitReport(t *testing.T) {
	for _, mode := range []string{"unclaimed", "silent", "reported", "stale", "returned"} {
		t.Run(mode, func(t *testing.T) {
			s, core, _, _ := fixture(t)
			root := rootTask(t, s)
			if err := s.Plan("room-a", root.ID, "", standardPlan(), true); err != nil {
				t.Fatal(err)
			}
			dev := childFor(t, s, "dev")
			if err := s.Dispatch("room-a", dev.ID, ""); err != nil {
				t.Fatal(err)
			}
			if mode != "unclaimed" {
				mustUpdate(t, s, dev.ID, "dev", taskcore.StatusInProgress, "", "")
			}
			if mode == "reported" {
				mustUpdate(t, s, dev.ID, "dev", taskcore.StatusCompleted, "explicit", "")
			}
			if mode == "stale" {
				if err := s.WorkerSucceeded("room-a", dev.ID, "dev", 2, "stale"); err == nil {
					t.Fatal("accepted stale attempt")
				}
				if got := childFor(t, s, "dev"); got.Status != taskcore.StatusInProgress {
					t.Fatal(got)
				}
				return
			}
			text := "deliverable"
			if mode == "silent" {
				text = AutonomousSilence
			}
			for range 2 {
				if err := s.WorkerSucceeded("room-a", dev.ID, "dev", 1, text); err != nil {
					t.Fatal(err)
				}
			}
			wantStatus, wantResult := taskcore.StatusReview, "deliverable"
			if mode == "reported" {
				wantResult = "explicit"
			}
			if mode == "unclaimed" || mode == "silent" {
				wantStatus, wantResult = taskcore.StatusFailed, ""
			}
			got := childFor(t, s, "dev")
			if got.Status != wantStatus || got.Result != wantResult || feedbackCount(core, root.ID) != 1 {
				t.Fatal(got)
			}
		})
	}
}

func TestManagerReviewsEveryChildBeforeExplicitDispatch(t *testing.T) {
	s, core, _, _ := fixture(t)
	root := rootTask(t, s)
	if err := s.Plan("room-a", root.ID, "Build then QA", standardPlan(), true); err != nil {
		t.Fatal(err)
	}
	dev, qa := childFor(t, s, "dev"), childFor(t, s, "qa")
	if dev.DispatchedAt != nil || qa.DispatchedAt != nil {
		t.Fatal("plan automatically dispatched")
	}
	if err := s.Dispatch("room-a", qa.ID, ""); err == nil {
		t.Fatal("ignored predecessor")
	}
	if err := s.Dispatch("room-a", dev.ID, ""); err != nil {
		t.Fatal(err)
	}
	mustUpdate(t, s, dev.ID, "dev", taskcore.StatusInProgress, "", "")
	mustUpdate(t, s, dev.ID, "dev", taskcore.StatusCompleted, "page.html", "")
	mustUpdate(t, s, dev.ID, "dev", taskcore.StatusCompleted, "page.html", "")
	if feedbackCount(core, root.ID) != 1 {
		t.Fatal("each unique result must notify manager once")
	}
	got, _ := s.Get("room-a", dev.ID)
	if got.Status != taskcore.StatusReview {
		t.Fatal("worker self-accepted")
	}
	if err := s.Dispatch("room-a", qa.ID, ""); err == nil {
		t.Fatal("submitted is not accepted")
	}
	if err := s.Review("room-a", dev.ID, 1, true, "Page verified"); err != nil {
		t.Fatal(err)
	}
	if childFor(t, s, "qa").DispatchedAt != nil {
		t.Fatal("review automatically dispatched")
	}
	if err := s.Dispatch("room-a", qa.ID, ""); err != nil {
		t.Fatal(err)
	}
	mustUpdate(t, s, qa.ID, "qa", taskcore.StatusInProgress, "", "")
	mustUpdate(t, s, qa.ID, "qa", taskcore.StatusCompleted, "P1 issue found", "")
	if feedbackCount(core, root.ID) != 2 {
		t.Fatal("missing QA feedback")
	}
	if err := s.Review("room-a", qa.ID, 1, true, "Test report received; defect remains"); err != nil {
		t.Fatal(err)
	}
	result, err := s.Report("room-a", root.ID, "issues", "Page delivered; P1 remains")
	if err != nil || result.ReportStatus != "delivered" || result.GoalOutcome != "issues" {
		t.Fatal(result, err)
	}
}

func TestAppendIndependentReviewAfterAcceptingProducerResult(t *testing.T) {
	s, _, roster, _ := fixture(t)
	roster.WorkerIDs = []string{"review", "dev"}
	root := rootTask(t, s)
	if err := s.Plan("room-a", root.ID, "Prepare deliverable", []PlanItem{{IDRef: "produce", Title: "Prepare report", AssignedTo: "review"}}, true); err != nil {
		t.Fatal(err)
	}
	producer := childFor(t, s, "review")
	finishChild(t, s, producer, taskcore.StatusCompleted, "report.txt", "")
	parent, _ := s.Get("room-a", root.ID)
	if parent.Status != taskcore.StatusReview {
		t.Fatalf("parent status = %q, want ready for Manager decision", parent.Status)
	}
	// A missing guide-required content review can still be added after the
	// Manager has accepted the producer's submission but before final reporting.
	if err := s.AppendPlan("room-a", root.ID, "required-independent-review", "Independently check the report", []PlanItem{{
		IDRef: "verify", Title: "Verify report", Body: "Independently check accuracy and return findings", AssignedTo: "dev", DependsOnRefs: []string{producer.ID},
	}}); err != nil {
		t.Fatal(err)
	}
	reviewer := childFor(t, s, "dev")
	if len(reviewer.DependsOn) != 1 || reviewer.DependsOn[0] != producer.ID || reviewer.DispatchedAt != nil {
		t.Fatalf("reviewer did not retain an explicit dependency and dispatch boundary: %+v", reviewer)
	}
	for _, outcome := range []string{"succeeded", "issues"} {
		if _, err := s.Report("room-a", root.ID, outcome, "Only the producer has finished"); err == nil {
			t.Fatalf("closed parent with %q before the independent review", outcome)
		}
	}
	finishChild(t, s, reviewer, taskcore.StatusCompleted, "Independent review passed", "")
	accepted, _ := s.Get("room-a", reviewer.ID)
	if accepted.ReviewedBy != roster.ManagerID || accepted.AssignedTo != "dev" {
		t.Fatal("content reviewer and system acceptance authority were conflated", accepted)
	}
	result, err := s.Report("room-a", root.ID, "succeeded", "Report independently checked")
	if err != nil || result.ReportStatus != "delivered" {
		t.Fatal(result, err)
	}
}

func TestPlanValidationAndTaskBoundaries(t *testing.T) {
	for _, kind := range []string{"empty", "outsider", "manager", "duplicate", "cycle", "unknown"} {
		t.Run(kind, func(t *testing.T) {
			s, _, _, _ := fixture(t)
			root := rootTask(t, s)
			p := standardPlan()
			switch kind {
			case "empty":
				p = nil
			case "outsider":
				p[0].AssignedTo = "external"
			case "manager":
				p[0].AssignedTo = "manager"
			case "duplicate":
				p[1].IDRef = "dev"
			case "cycle":
				p[0].DependsOnRefs = []string{"qa"}
			case "unknown":
				p[1].DependsOnRefs = []string{"missing"}
			}
			if err := s.Plan("room-a", root.ID, "bad", p, true); err == nil {
				t.Fatal("accepted invalid plan")
			}
			if len(s.List("room-a")) != 1 {
				t.Fatal("partial plan persisted")
			}
		})
	}
	s, _, _, _ := fixture(t)
	root := rootTask(t, s)
	if err := s.Plan("room-a", root.ID, "plan", standardPlan(), true); err != nil {
		t.Fatal(err)
	}
	dev := childFor(t, s, "dev")
	if _, ok := s.Get("room-b", dev.ID); ok {
		t.Fatal("cross-room read")
	}
	if _, err := s.Update("room-b", dev.ID, "dev", taskcore.StatusInProgress, "", ""); err == nil {
		t.Fatal("cross-room claim")
	}
	if _, err := s.Update("room-a", dev.ID, "qa", taskcore.StatusInProgress, "", ""); err == nil {
		t.Fatal("wrong worker claimed")
	}
	if _, err := s.Update("room-a", root.ID, "manager", taskcore.StatusCompleted, "done", ""); err == nil {
		t.Fatal("manager bypassed children")
	}
	if err := s.Plan("room-a", root.ID, "replacement", standardPlan(), true); err == nil {
		t.Fatal("silently replanned")
	}
	if len(s.List("room-a")) != 3 {
		t.Fatal("duplicate children")
	}
}

func TestRootSubmissionConcurrentAndPersistent(t *testing.T) {
	store, err := taskcore.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	resolve := func(room string) (Roster, bool) {
		return Roster{RoomID: room, ManagerID: "manager", WorkerIDs: []string{"dev"}}, true
	}
	s := NewService(taskcore.NewService(taskcore.WithStore(store)), resolve, nil)
	var wg sync.WaitGroup
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := s.Create("room-a", "source", "admin", "Build", ""); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if len(s.List("room-a")) != 1 {
		t.Fatal("duplicate root")
	}
	reloaded := NewService(taskcore.NewService(taskcore.WithStore(store)), resolve, nil)
	r, err := reloaded.Create("room-a", "source", "admin", "Build", "")
	if err != nil || r.ID != s.List("room-a")[0].ID {
		t.Fatal("lost dedupe on reload", err)
	}
	if _, err := reloaded.Create("room-a", "other-source", "manager", "Other", ""); err != nil {
		t.Fatal("manager could not create independent parent", err)
	}
	if len(reloaded.List("room-a")) != 2 {
		t.Fatal("second parent missing")
	}
}

func TestFailureStopAndMembership(t *testing.T) {
	for _, status := range []string{taskcore.StatusFailed, taskcore.StatusCancelled, taskcore.StatusBlocked} {
		t.Run(status, func(t *testing.T) {
			s, core, _, _ := fixture(t)
			root := rootTask(t, s)
			if err := s.Plan("room-a", root.ID, "", standardPlan(), true); err != nil {
				t.Fatal(err)
			}
			dev := childFor(t, s, "dev")
			if err := s.Dispatch("room-a", dev.ID, ""); err != nil {
				t.Fatal(err)
			}
			mustUpdate(t, s, dev.ID, "dev", taskcore.StatusInProgress, "", "")
			if err := s.WorkerStopped("room-a", "", "dev", 0); err != nil {
				t.Fatal(err)
			}
			got, _ := s.Get("room-a", dev.ID)
			if got.Status != taskcore.StatusInProgress {
				t.Fatal("unscoped stop cancelled task")
			}
			mustUpdate(t, s, dev.ID, "dev", status, "", "blocked or failed")
			if feedbackCount(core, root.ID) != 1 {
				t.Fatal("missing exception notification")
			}
			qa := childFor(t, s, "qa")
			if qa.DispatchedAt != nil {
				t.Fatal("continued after failure")
			}
			if qa.Status != taskcore.StatusPending {
				t.Fatal("failure cancelled work without Manager decision")
			}
		})
	}
	s, core, roster, _ := fixture(t)
	root := rootTask(t, s)
	if err := s.Plan("room-a", root.ID, "", standardPlan(), true); err != nil {
		t.Fatal(err)
	}
	roster.WorkerIDs = []string{"dev"}
	if err := s.MembersChanged("room-a"); err != nil {
		t.Fatal(err)
	}
	if childFor(t, s, "qa").Status != taskcore.StatusBlocked || feedbackCount(core, root.ID) != 1 {
		t.Fatal("removed worker not blocked")
	}
	if err := s.MembersChanged("room-a"); err != nil {
		t.Fatal(err)
	}
	if feedbackCount(core, root.ID) != 1 {
		t.Fatal("duplicate member alert")
	}

	s, _, roster, _ = fixture(t)
	root = rootTask(t, s)
	if err := s.Plan("room-a", root.ID, "", standardPlan(), true); err != nil {
		t.Fatal(err)
	}
	dev := childFor(t, s, "dev")
	if err := s.Dispatch("room-a", dev.ID, ""); err != nil {
		t.Fatal(err)
	}
	mustUpdate(t, s, dev.ID, "dev", taskcore.StatusInProgress, "", "")
	mustUpdate(t, s, dev.ID, "dev", taskcore.StatusCompleted, "page.html", "")
	roster.WorkerIDs = []string{"qa"}
	if err := s.MembersChanged("room-a"); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Get("room-a", dev.ID); got.Status != taskcore.StatusReview || got.Result != "page.html" {
		t.Fatalf("submitted task changed after member removal: %+v", got)
	}
	if err := s.Review("room-a", dev.ID, 1, true, "submission remains reviewable"); err != nil {
		t.Fatal(err)
	}
}

func TestRoomDeletionRequiresTerminalTasksAndBlocksMutations(t *testing.T) {
	s, _, _, _ := fixture(t)
	root := rootTask(t, s)
	if release, err := s.BeginRoomDeletion("room-a"); err == nil {
		release()
		t.Fatal("BeginRoomDeletion() error = nil, want ErrRoomHasActiveTasks")
	} else if !errors.Is(err, ErrRoomHasActiveTasks) {
		t.Fatalf("BeginRoomDeletion() error = %v, want ErrRoomHasActiveTasks", err)
	}
	if _, err := s.Report("room-a", root.ID, "stopped", "No work was started"); err != nil {
		t.Fatal(err)
	}
	release, err := s.BeginRoomDeletion("room-a")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if _, err := s.Create("room-a", "source-2", "manager", "More work", ""); err == nil {
		t.Fatal("created task while room deletion was in progress")
	}
}

func TestProjectionAndMentionIdentity(t *testing.T) {
	s, _, _, sent := fixture(t)
	root := rootTask(t, s)
	if err := s.Plan("room-a", root.ID, "", standardPlan(), true); err != nil {
		t.Fatal(err)
	}
	dev := childFor(t, s, "dev")
	if err := s.Dispatch("room-a", dev.ID, ""); err != nil {
		t.Fatal(err)
	}
	p := (*sent)[len(*sent)-1]
	if id, ok := s.ResolveProjection("room-a", p.ID, "task_assigned", "dev"); !ok || id != dev.ID {
		t.Fatal("dispatch lost identity")
	}
	if _, ok := s.ResolveProjection("room-a", "forged", "task_assigned", "dev"); ok {
		t.Fatal("forged dispatch")
	}
	if _, ok := s.ResolveMention("room-a", dev.ID, "qa"); ok {
		t.Fatal("wrong task session")
	}
	if id, ok := s.ResolveMention("room-a", dev.ID, "dev"); !ok || id != dev.ID {
		t.Fatal("same task did not reuse identity")
	}
	if id, ok := s.ResolveMention("room-a", dev.ID, "manager"); !ok || id != dev.ID {
		t.Fatal("manager lost related child context")
	}
	if _, ok := s.ResolveMention("room-a", "", "dev"); ok {
		t.Fatal("guessed task")
	}
	mustUpdate(t, s, dev.ID, "dev", taskcore.StatusInProgress, "", "")
	if s.SourceTaskID("room-a", p.ID) != dev.ID {
		t.Fatal("stop cannot resolve claimed dispatch")
	}
}

func TestDeliveryFailureRetriesWithoutRecreatingWork(t *testing.T) {
	s, _, _, _ := fixture(t)
	root := rootTask(t, s)
	s.send = func(Projection) error { return errors.New("offline") }
	if err := s.Plan("room-a", root.ID, "", standardPlan(), true); err == nil {
		t.Fatal("lost delivery failure")
	}
	if len(s.List("room-a")) != 3 {
		t.Fatal("lost saved plan")
	}
	dev := childFor(t, s, "dev")
	ids := []string{}
	s.send = func(p Projection) error { ids = append(ids, p.ID); return nil }
	if err := s.RetryDelivery("room-a"); err != nil {
		t.Fatal(err)
	}
	first := len(ids)
	if first == 0 {
		t.Fatal("retry delivered nothing")
	}
	if err := s.RetryDelivery("room-a"); err != nil {
		t.Fatal(err)
	}
	if len(ids) != first {
		t.Fatalf("retry replayed already delivered projections: %v", ids)
	}
	seen := map[string]bool{}
	for _, id := range ids {
		if seen[id] {
			t.Fatalf("duplicate projection id %s", id)
		}
		seen[id] = true
	}
	if childFor(t, s, "dev").ID != dev.ID {
		t.Fatal("retry recreated dispatch")
	}
}

func TestCorrectionsAndReassignmentRejectOldAttempts(t *testing.T) {
	s, _, _, _ := fixture(t)
	root := rootTask(t, s)
	if err := s.Plan("room-a", root.ID, "", standardPlan(), true); err != nil {
		t.Fatal(err)
	}
	dev := childFor(t, s, "dev")
	if err := s.Dispatch("room-a", dev.ID, ""); err != nil {
		t.Fatal(err)
	}
	mustUpdate(t, s, dev.ID, "dev", taskcore.StatusInProgress, "", "")
	mustUpdate(t, s, dev.ID, "dev", taskcore.StatusCompleted, "incomplete", "")
	if err := s.Review("room-a", dev.ID, 1, false, "Missing entrypoint"); err != nil {
		t.Fatal(err)
	}
	if err := s.Dispatch("room-a", dev.ID, "qa"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateExecution("room-a", dev.ID, "dev", taskcore.StatusCompleted, "late", "", 1); err == nil {
		t.Fatal("accepted stale old assignee")
	}
	if _, err := s.UpdateExecution("room-a", dev.ID, "qa", taskcore.StatusInProgress, "", "", 1); err == nil {
		t.Fatal("accepted stale attempt")
	}
	if _, err := s.UpdateExecution("room-a", dev.ID, "qa", taskcore.StatusInProgress, "", "", 2); err != nil {
		t.Fatal(err)
	}
}

func TestIndependentParentsStartAndFinishWhileEarlierParentRuns(t *testing.T) {
	s, _, _, _ := fixture(t)
	first := rootTask(t, s)
	if err := s.Plan("room-a", first.ID, "", standardPlan(), true); err != nil {
		t.Fatal(err)
	}
	active := childFor(t, s, "dev")
	if err := s.Dispatch("room-a", active.ID, ""); err != nil {
		t.Fatal(err)
	}
	mustUpdate(t, s, active.ID, "dev", taskcore.StatusInProgress, "", "")
	for _, start := range []string{"auto", "explicit"} {
		next, err := s.Create("room-a", start, "manager", "Independent goal", "")
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Plan("room-a", next.ID, "", []PlanItem{{IDRef: "doc", Title: "Document", AssignedTo: "dev"}}, start == "auto"); err != nil {
			t.Fatal(err)
		}
		if start == "explicit" {
			if err := s.Start("room-a", next.ID); err != nil {
				t.Fatal(err)
			}
		}
		if task, _ := s.Get("room-a", next.ID); task.Status != taskcore.StatusInProgress {
			t.Fatalf("%s: later parent did not start: %+v", start, task)
		}
		for _, c := range s.List("room-a") {
			if c.ParentID != next.ID {
				continue
			}
			if err := s.Dispatch("room-a", c.ID, ""); err != nil {
				t.Fatal(err)
			}
			mustUpdate(t, s, c.ID, "dev", taskcore.StatusInProgress, "", "")
			mustUpdate(t, s, c.ID, "dev", taskcore.StatusCompleted, "guide", "")
			if err := s.Review("room-a", c.ID, 1, true, "accepted"); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := s.Report("room-a", next.ID, "succeeded", "done"); err != nil {
			t.Fatal(err)
		}
	}
	if got, _ := s.Get("room-a", active.ID); got.Status != taskcore.StatusInProgress || got.Attempt != 1 {
		t.Fatalf("finishing another parent disturbed the first task: %+v", got)
	}
}

func TestWorkerSucceededSubmitsResultForReview(t *testing.T) {
	s, core, _, _ := fixture(t)
	root := rootTask(t, s)
	if err := s.Plan("room-a", root.ID, "Build page", []PlanItem{{IDRef: "dev", Title: "Build page", AssignedTo: "dev"}}, true); err != nil {
		t.Fatal(err)
	}
	dev := childFor(t, s, "dev")
	if err := s.Dispatch("room-a", dev.ID, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateExecution("room-a", dev.ID, "dev", taskcore.StatusInProgress, "", "", 1); err != nil {
		t.Fatal(err)
	}
	if err := s.WorkerSucceeded("room-a", dev.ID, "dev", 1, "page.html"); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Get("room-a", dev.ID)
	if got.Status != taskcore.StatusReview || got.Result != "page.html" {
		t.Fatalf("task = %+v, want review with result", got)
	}
	if feedbackCount(core, root.ID) != 1 {
		t.Fatal("manager was not notified about the submitted result")
	}
}

func TestWorkerSucceededRejectsUnclaimedOrEmptyResult(t *testing.T) {
	t.Run("unclaimed", func(t *testing.T) {
		s, _, _, _ := fixture(t)
		root := rootTask(t, s)
		if err := s.Plan("room-a", root.ID, "Build page", []PlanItem{{IDRef: "dev", Title: "Build page", AssignedTo: "dev"}}, true); err != nil {
			t.Fatal(err)
		}
		dev := childFor(t, s, "dev")
		if err := s.Dispatch("room-a", dev.ID, ""); err != nil {
			t.Fatal(err)
		}
		if err := s.WorkerSucceeded("room-a", dev.ID, "dev", 1, "page.html"); err != nil {
			t.Fatal(err)
		}
		got, _ := s.Get("room-a", dev.ID)
		if got.Status != taskcore.StatusFailed {
			t.Fatalf("task = %+v, want failed without a claim", got)
		}
		if got.Result != "" {
			t.Fatalf("unclaimed attempt retained a deliverable: %+v", got)
		}
		if err := s.Review("room-a", dev.ID, 1, true, "must not accept"); err == nil {
			t.Fatal("unclaimed attempt became reviewable")
		}
	})

	t.Run("empty result", func(t *testing.T) {
		s, _, _, _ := fixture(t)
		root := rootTask(t, s)
		if err := s.Plan("room-a", root.ID, "Build page", []PlanItem{{IDRef: "dev", Title: "Build page", AssignedTo: "dev"}}, true); err != nil {
			t.Fatal(err)
		}
		dev := childFor(t, s, "dev")
		if err := s.Dispatch("room-a", dev.ID, ""); err != nil {
			t.Fatal(err)
		}
		if _, err := s.UpdateExecution("room-a", dev.ID, "dev", taskcore.StatusInProgress, "", "", 1); err != nil {
			t.Fatal(err)
		}
		if err := s.WorkerSucceeded("room-a", dev.ID, "dev", 1, " "); err != nil {
			t.Fatal(err)
		}
		got, _ := s.Get("room-a", dev.ID)
		if got.Status != taskcore.StatusFailed {
			t.Fatalf("task = %+v, want failed for an empty result", got)
		}
		if got.Result != "" {
			t.Fatalf("empty result retained text: %+v", got)
		}
	})
}

func TestWorkerQuestionKeepsAttemptActiveAndRoutesManagerReply(t *testing.T) {
	s, _, _, _ := fixture(t)
	root := rootTask(t, s)
	if err := s.Plan("room-a", root.ID, "Build page", []PlanItem{{IDRef: "dev", Title: "Build page", AssignedTo: "dev"}}, true); err != nil {
		t.Fatal(err)
	}
	dev := childFor(t, s, "dev")
	if err := s.Dispatch("room-a", dev.ID, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateExecution("room-a", dev.ID, "dev", taskcore.StatusInProgress, "", "", 1); err != nil {
		t.Fatal(err)
	}
	if marked, err := s.MarkWorkerQuestion("room-a", dev.ID, "dev", 1, "msg-q1"); err != nil || !marked {
		t.Fatalf("MarkWorkerQuestion() = %v, %v", marked, err)
	}
	if marked, err := s.MarkWorkerQuestion("room-a", dev.ID, "dev", 1, "msg-q1"); err != nil || marked {
		t.Fatalf("second MarkWorkerQuestion() = %v, %v", marked, err)
	}
	if err := s.WorkerSucceeded("room-a", dev.ID, "dev", 1, "I need the target API key"); err != nil {
		t.Fatal(err)
	}
	waiting, _ := s.Get("room-a", dev.ID)
	if waiting.Status != taskcore.StatusInProgress || !waiting.WaitingOnManager {
		t.Fatalf("question closed the attempt: %+v", waiting)
	}
	if s.WorkerDispatch(waiting).CanResume() {
		t.Fatal("automatically answered a pending question")
	}
	if err := s.WorkerFailed("room-a", dev.ID, "dev", 1, "", "runtime exited"); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.ResolveMention("room-a", dev.ID, "dev"); !ok {
		t.Fatal("Manager reply cannot route back to the waiting worker")
	}
	// The manager's reply is delivered without touching the waiting markers.
	stillWaiting, _ := s.Get("room-a", dev.ID)
	if !stillWaiting.WaitingOnManager || stillWaiting.Status != taskcore.StatusInProgress {
		t.Fatalf("manager reply cleared the waiting markers before the worker resumed: %+v", stillWaiting)
	}
	// The previous turn may end after the reply is delivered. It must not be
	// reviewed as the result; only the resumed claim closes the question.
	if err := s.WorkerSucceeded("room-a", dev.ID, "dev", 1, "I need the target API key"); err != nil {
		t.Fatal(err)
	}
	late, _ := s.Get("room-a", dev.ID)
	if late.Status != taskcore.StatusInProgress || !late.WaitingOnManager {
		t.Fatalf("late turn end was reviewed as the answer: %+v", late)
	}
	// The resumed Worker turn claims the same attempt again before working.
	if _, err := s.UpdateExecution("room-a", dev.ID, "dev", taskcore.StatusInProgress, "", "", 1); err != nil {
		t.Fatalf("resumed worker could not re-claim the active attempt: %v", err)
	}
	claimed, _ := s.Get("room-a", dev.ID)
	if claimed.WaitingOnManager || len(claimed.WaitingOnMessageIDs) != 0 {
		t.Fatalf("re-claim did not clear the question markers: %+v", claimed)
	}
	if err := s.WorkerSucceeded("room-a", dev.ID, "dev", 1, "page.html"); err != nil {
		t.Fatal(err)
	}
	done, _ := s.Get("room-a", dev.ID)
	if done.Status != taskcore.StatusReview || done.Result != "page.html" || done.WaitingOnManager {
		t.Fatalf("resumed attempt = %+v, want review with the delivered result", done)
	}
}

func TestFailedSecondQuestionKeepsFirstQuestionWaiting(t *testing.T) {
	s, _, _, _ := fixture(t)
	root := rootTask(t, s)
	if err := s.Plan("room-a", root.ID, "Build page", []PlanItem{{IDRef: "dev", Title: "Build page", AssignedTo: "dev"}}, true); err != nil {
		t.Fatal(err)
	}
	dev := childFor(t, s, "dev")
	if err := s.Dispatch("room-a", dev.ID, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateExecution("room-a", dev.ID, "dev", taskcore.StatusInProgress, "", "", 1); err != nil {
		t.Fatal(err)
	}
	if marked, err := s.MarkWorkerQuestion("room-a", dev.ID, "dev", 1, "msg-q1"); err != nil || !marked {
		t.Fatalf("first question = %v, %v", marked, err)
	}
	if marked, err := s.MarkWorkerQuestion("room-a", dev.ID, "dev", 1, "msg-q2"); err != nil || !marked {
		t.Fatalf("second question = %v, %v", marked, err)
	}
	// The second message failed to deliver: only that question is rolled back.
	if err := s.ClearWorkerQuestion("room-a", dev.ID, "dev", 1, "msg-q2"); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Get("room-a", dev.ID)
	if !got.WaitingOnManager || len(got.WaitingOnMessageIDs) != 1 || got.WaitingOnMessageIDs[0] != "msg-q1" {
		t.Fatalf("failed second question cleared the first: %+v", got)
	}
	// The first delivery retry is a no-op and must not become a rollback target.
	if marked, err := s.MarkWorkerQuestion("room-a", dev.ID, "dev", 1, "msg-q1"); err != nil || marked {
		t.Fatalf("retry of delivered question = %v, %v", marked, err)
	}
	if err := s.ClearWorkerQuestion("room-a", dev.ID, "dev", 1, "msg-q1"); err != nil {
		t.Fatal(err)
	}
	got, _ = s.Get("room-a", dev.ID)
	if got.WaitingOnManager || len(got.WaitingOnMessageIDs) != 0 {
		t.Fatalf("cleared question still waiting: %+v", got)
	}
}

func TestFailedWorkerReportWithDeliverableRemainsReviewable(t *testing.T) {
	s, _, _, _ := fixture(t)
	root := rootTask(t, s)
	if err := s.Plan("room-a", root.ID, "Test page", []PlanItem{{IDRef: "dev", Title: "Test page", AssignedTo: "dev"}}, true); err != nil {
		t.Fatal(err)
	}
	dev := childFor(t, s, "dev")
	if err := s.Dispatch("room-a", dev.ID, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateExecution("room-a", dev.ID, "dev", taskcore.StatusInProgress, "", "", 1); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateExecution("room-a", dev.ID, "dev", taskcore.StatusFailed, "three tests fail; see the report", "test command exited 1", 1); err != nil {
		t.Fatal(err)
	}
	if err := s.Review("room-a", dev.ID, 1, true, "failure report received"); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Get("room-a", dev.ID)
	if got.Status != taskcore.StatusCompleted {
		t.Fatalf("accepted failure report = %+v, want completed", got)
	}
}

func TestFailedTurnKeepsDeliverableForReview(t *testing.T) {
	s, _, _, _ := fixture(t)
	root := rootTask(t, s)
	if err := s.Plan("room-a", root.ID, "Build page", []PlanItem{{IDRef: "dev", Title: "Build page", AssignedTo: "dev"}}, true); err != nil {
		t.Fatal(err)
	}
	dev := childFor(t, s, "dev")
	if err := s.Dispatch("room-a", dev.ID, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateExecution("room-a", dev.ID, "dev", taskcore.StatusInProgress, "", "", 1); err != nil {
		t.Fatal(err)
	}
	// The model produced page.html, but the final message could not be
	// delivered. The failed turn must keep the file so the manager can review
	// and accept the work instead of losing it.
	if err := s.WorkerFailed("room-a", dev.ID, "dev", 1, "page.html", "delivery failed"); err != nil {
		t.Fatal(err)
	}
	failed, _ := s.Get("room-a", dev.ID)
	if failed.Status != taskcore.StatusFailed || failed.Result != "page.html" {
		t.Fatalf("failed turn dropped its deliverable: %+v", failed)
	}
	if err := s.Review("room-a", dev.ID, 1, true, "accepted the delivered file"); err != nil {
		t.Fatalf("failed turn with a deliverable was not reviewable: %v", err)
	}
	done, _ := s.Get("room-a", dev.ID)
	if done.Status != taskcore.StatusCompleted {
		t.Fatalf("accepted failed turn = %+v, want completed", done)
	}
}

func TestUpdateExecutionRejectsUnclaimedFailureReport(t *testing.T) {
	s, core, _, _ := fixture(t)
	root := rootTask(t, s)
	if err := s.Plan("room-a", root.ID, "Build page", []PlanItem{{IDRef: "dev", Title: "Build page", AssignedTo: "dev"}}, true); err != nil {
		t.Fatal(err)
	}
	dev := childFor(t, s, "dev")
	if err := s.Dispatch("room-a", dev.ID, ""); err != nil {
		t.Fatal(err)
	}
	if err := core.Mutate(root.ID, func(a *taskcore.Snapshot, _ func() (string, error)) error {
		for i := range a.Children {
			if a.Children[i].ID == dev.ID {
				a.Children[i].Status = taskcore.StatusInProgress
				a.Children[i].ClaimedBy = ""
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateExecution("room-a", dev.ID, "dev", taskcore.StatusFailed, "page.html", "delivery failed", 1); err == nil {
		t.Fatal("unclaimed failure report was accepted")
	}
	got, _ := s.Get("room-a", dev.ID)
	if got.Status != taskcore.StatusInProgress || got.Result != "" {
		t.Fatalf("rejected failure report mutated task: %+v", got)
	}
}

func TestUnclaimedFailedTurnDoesNotRetainDeliverable(t *testing.T) {
	s, _, _, _ := fixture(t)
	root := rootTask(t, s)
	if err := s.Plan("room-a", root.ID, "Build page", []PlanItem{{IDRef: "dev", Title: "Build page", AssignedTo: "dev"}}, true); err != nil {
		t.Fatal(err)
	}
	dev := childFor(t, s, "dev")
	if err := s.Dispatch("room-a", dev.ID, ""); err != nil {
		t.Fatal(err)
	}
	// Do not claim the attempt. A failed turn that never claimed the task must
	// not retain a deliverable that Review could accept.
	if err := s.WorkerFailed("room-a", dev.ID, "dev", 1, "page.html", "delivery failed"); err != nil {
		t.Fatal(err)
	}
	failed, _ := s.Get("room-a", dev.ID)
	if failed.Status != taskcore.StatusFailed || failed.Result != "" {
		t.Fatalf("unclaimed failed turn kept a deliverable: %+v", failed)
	}
	if err := s.Review("room-a", dev.ID, 1, true, "accepted"); err == nil {
		t.Fatal("unclaimed failed turn was reviewable")
	}
}

func TestInProgressWithoutClaimDoesNotRetainDeliverable(t *testing.T) {
	s, core, _, _ := fixture(t)
	root := rootTask(t, s)
	if err := s.Plan("room-a", root.ID, "Build page", []PlanItem{{IDRef: "dev", Title: "Build page", AssignedTo: "dev"}}, true); err != nil {
		t.Fatal(err)
	}
	dev := childFor(t, s, "dev")
	if err := s.Dispatch("room-a", dev.ID, ""); err != nil {
		t.Fatal(err)
	}
	if err := core.Mutate(root.ID, func(a *taskcore.Snapshot, _ func() (string, error)) error {
		for i := range a.Children {
			if a.Children[i].ID == dev.ID {
				a.Children[i].Status = taskcore.StatusInProgress
				a.Children[i].ClaimedBy = ""
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.WorkerFailed("room-a", dev.ID, "dev", 1, "page.html", "delivery failed"); err != nil {
		t.Fatal(err)
	}
	failed, _ := s.Get("room-a", dev.ID)
	if failed.Status != taskcore.StatusFailed || failed.Result != "" {
		t.Fatalf("in-progress task without a claim kept a deliverable: %+v", failed)
	}
}

func TestClaimedByAnotherActorDoesNotRetainDeliverable(t *testing.T) {
	s, core, _, _ := fixture(t)
	root := rootTask(t, s)
	if err := s.Plan("room-a", root.ID, "Build page", []PlanItem{{IDRef: "dev", Title: "Build page", AssignedTo: "dev"}}, true); err != nil {
		t.Fatal(err)
	}
	dev := childFor(t, s, "dev")
	if err := s.Dispatch("room-a", dev.ID, ""); err != nil {
		t.Fatal(err)
	}
	if err := core.Mutate(root.ID, func(a *taskcore.Snapshot, _ func() (string, error)) error {
		for i := range a.Children {
			if a.Children[i].ID == dev.ID {
				a.Children[i].Status = taskcore.StatusInProgress
				a.Children[i].ClaimedBy = "other"
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.WorkerFailed("room-a", dev.ID, "dev", 1, "page.html", "delivery failed"); err != nil {
		t.Fatal(err)
	}
	failed, _ := s.Get("room-a", dev.ID)
	if failed.Status != taskcore.StatusFailed || failed.Result != "" {
		t.Fatalf("task claimed by another actor kept a deliverable: %+v", failed)
	}
}

func TestReportDeliveredMutationFailureKeepsPendingGeneration(t *testing.T) {
	store, err := taskcore.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	core := taskcore.NewService(taskcore.WithStore(store))
	r := &Roster{RoomID: "room-a", ManagerID: "manager", WorkerIDs: []string{"dev"}}
	s := NewService(core, func(room string) (Roster, bool) { return *r, room == r.RoomID }, nil)
	root := rootTask(t, s)
	if err := s.Plan("room-a", root.ID, "Build page", []PlanItem{{IDRef: "dev", Title: "Build page", AssignedTo: "dev"}}, false); err != nil {
		t.Fatal(err)
	}
	dev := childFor(t, s, "dev")
	if err := s.Dispatch("room-a", dev.ID, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateExecution("room-a", dev.ID, "dev", taskcore.StatusInProgress, "", "", 1); err != nil {
		t.Fatal(err)
	}
	if err := s.WorkerSucceeded("room-a", dev.ID, "dev", 1, "page.html"); err != nil {
		t.Fatal(err)
	}
	if err := s.Review("room-a", dev.ID, 1, true, "accepted"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Report("room-a", root.ID, "succeeded", "done"); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	before := s.deliveryGeneration["room-a"]
	s.mu.Unlock()
	if err := os.Rename(store.Root(), store.Root()+"-moved"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(store.Root(), []byte("not a directory"), 0o644); err != nil {
		t.Fatal(err)
	}
	s.send = func(Projection) error { return nil }
	if err := s.RetryDelivery("room-a"); err == nil {
		t.Fatal("report status mutation should fail with the store unavailable")
	}
	s.mu.Lock()
	after := s.deliveryGeneration["room-a"]
	pending := s.pendingDelivery["room-a"]
	s.mu.Unlock()
	if after != before+1 {
		t.Fatalf("delivery generation = %d, want %d after report mutation failure", after, before+1)
	}
	if !pending {
		t.Fatal("report mutation failure cleared pending delivery")
	}
}

func TestOlderReplayDoesNotClearNewerDeliveryFailure(t *testing.T) {
	s, _, _, _ := fixture(t)
	s.send = nil
	root := rootTask(t, s)
	if err := s.Plan("room-a", root.ID, "Build page", []PlanItem{{IDRef: "dev", Title: "Build page", AssignedTo: "dev"}}, true); err != nil {
		t.Fatal(err)
	}
	dev := childFor(t, s, "dev")
	// Plan ran with a nil sink, so the plan projection is still undelivered.
	var plannedCalls atomic.Int32
	firstEntered := make(chan struct{})
	releaseFirst := make(chan struct{})
	s.send = func(p Projection) error {
		switch p.Kind {
		case "task_planned":
			if plannedCalls.Add(1) == 1 {
				close(firstEntered)
				<-releaseFirst
			}
			return nil
		case "task_assigned":
			return errors.New("newer replay failed")
		default:
			return nil
		}
	}
	olderDone := make(chan error, 1)
	go func() { olderDone <- s.RetryDelivery("room-a") }()
	<-firstEntered
	// The older replay holds only the plan event. This dispatch appends a new
	// event and its replay fails while the older replay is still sending.
	if err := s.Dispatch("room-a", dev.ID, ""); err == nil {
		t.Fatal("newer replay should report its delivery failure")
	}
	close(releaseFirst)
	if err := <-olderDone; err != nil {
		t.Fatalf("older replay error = %v", err)
	}
	s.mu.Lock()
	pending := s.pendingDelivery["room-a"]
	s.mu.Unlock()
	if !pending {
		t.Fatal("older replay cleared a newer delivery failure")
	}
	// A repeated retry must still deliver the failed dispatch projection.
	delivered := make(chan Projection, 1)
	s.send = func(p Projection) error {
		if p.Kind == "task_assigned" {
			delivered <- p
		}
		return nil
	}
	if err := s.RetryDelivery("room-a"); err != nil {
		t.Fatalf("retry after newer failure = %v", err)
	}
	select {
	case <-delivered:
	default:
		t.Fatal("retry did not redeliver the failed dispatch projection")
	}
	s.mu.Lock()
	pending = s.pendingDelivery["room-a"]
	s.mu.Unlock()
	if pending {
		t.Fatal("retry delivered the failed projection but left pendingDelivery set")
	}
}

func TestReportRetryAfterDeliveryFailureStillDelivers(t *testing.T) {
	s, _, _, projections := fixture(t)
	root := rootTask(t, s)
	if err := s.Plan("room-a", root.ID, "Build page", []PlanItem{{IDRef: "dev", Title: "Build page", AssignedTo: "dev"}}, true); err != nil {
		t.Fatal(err)
	}
	dev := childFor(t, s, "dev")
	if err := s.Dispatch("room-a", dev.ID, ""); err != nil {
		t.Fatal(err)
	}
	mustUpdate(t, s, dev.ID, "dev", taskcore.StatusInProgress, "", "")
	mustUpdate(t, s, dev.ID, "dev", taskcore.StatusCompleted, "page.html", "")
	if err := s.Review("room-a", dev.ID, 1, true, "accepted"); err != nil {
		t.Fatal(err)
	}
	s.send = func(Projection) error { return errors.New("offline") }
	if _, err := s.Report("room-a", root.ID, "succeeded", "done"); err == nil {
		t.Fatal("expected delivery failure to surface")
	}
	s.send = func(p Projection) error { *projections = append(*projections, p); return nil }
	if _, err := s.Report("room-a", root.ID, "succeeded", "done"); err != nil {
		t.Fatalf("retry report after delivery failure: %v", err)
	}
	for _, p := range *projections {
		if p.Kind == "task_reported" {
			return
		}
	}
	t.Fatal("retry after delivery failure returned success without delivering the saved report")
}

func TestNewReportDoesNotReplayDeliveredPlan(t *testing.T) {
	s, _, _, projections := fixture(t)
	root := rootTask(t, s)
	if err := s.Plan("room-a", root.ID, "Build page", []PlanItem{{IDRef: "dev", Title: "Build page", AssignedTo: "dev"}}, true); err != nil {
		t.Fatal(err)
	}
	dev := childFor(t, s, "dev")
	if err := s.Dispatch("room-a", dev.ID, ""); err != nil {
		t.Fatal(err)
	}
	mustUpdate(t, s, dev.ID, "dev", taskcore.StatusInProgress, "", "")
	mustUpdate(t, s, dev.ID, "dev", taskcore.StatusCompleted, "page.html", "")
	if err := s.Review("room-a", dev.ID, 1, true, "accepted"); err != nil {
		t.Fatal(err)
	}
	before := len(*projections)
	if _, err := s.Report("room-a", root.ID, "succeeded", "done"); err != nil {
		t.Fatal(err)
	}
	added := (*projections)[before:]
	if len(added) != 1 || added[0].Kind != "task_reported" {
		kinds := make([]string, 0, len(added))
		for _, p := range added {
			kinds = append(kinds, p.Kind)
		}
		t.Fatalf("report replayed delivered projections: %v", kinds)
	}
}

func TestRestartDuplicateReportReplaysUndeliveredProjection(t *testing.T) {
	store, err := taskcore.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	roster := func(room string) (Roster, bool) {
		return Roster{RoomID: room, ManagerID: "manager", WorkerIDs: []string{"dev"}}, true
	}
	core := taskcore.NewService(taskcore.WithStore(store))
	s := NewService(core, roster, func(Projection) error { return nil })
	root, err := s.Create("room-a", "source", "admin", "Build", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Plan("room-a", root.ID, "", []PlanItem{{IDRef: "dev", Title: "Build", AssignedTo: "dev"}}, true); err != nil {
		t.Fatal(err)
	}
	dev := childFor(t, s, "dev")
	if err := s.Dispatch("room-a", dev.ID, ""); err != nil {
		t.Fatal(err)
	}
	mustUpdate(t, s, dev.ID, "dev", taskcore.StatusInProgress, "", "")
	mustUpdate(t, s, dev.ID, "dev", taskcore.StatusCompleted, "page.html", "")
	if err := s.Review("room-a", dev.ID, 1, true, "accepted"); err != nil {
		t.Fatal(err)
	}
	s.send = func(Projection) error { return errors.New("offline") }
	if _, err := s.Report("room-a", root.ID, "succeeded", "done"); err == nil {
		t.Fatal("expected delivery failure before restart")
	}

	core = taskcore.NewService(taskcore.WithStore(store))
	delivered := []Projection{}
	s = NewService(core, roster, func(p Projection) error { delivered = append(delivered, p); return nil })
	if err := s.Recover(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Report("room-a", root.ID, "succeeded", "done"); err != nil {
		t.Fatal(err)
	}
	for _, p := range delivered {
		if p.Kind == "task_reported" {
			return
		}
	}
	t.Fatal("duplicate report after restart did not replay the undelivered report")
}

func TestDuplicateReportDoesNotReplayDelivery(t *testing.T) {
	s, _, _, projections := fixture(t)
	root := rootTask(t, s)
	if err := s.Plan("room-a", root.ID, "Build page", []PlanItem{{IDRef: "dev", Title: "Build page", AssignedTo: "dev"}}, true); err != nil {
		t.Fatal(err)
	}
	dev := childFor(t, s, "dev")
	if err := s.Dispatch("room-a", dev.ID, ""); err != nil {
		t.Fatal(err)
	}
	mustUpdate(t, s, dev.ID, "dev", taskcore.StatusInProgress, "", "")
	mustUpdate(t, s, dev.ID, "dev", taskcore.StatusCompleted, "page.html", "")
	if err := s.Review("room-a", dev.ID, 1, true, "accepted"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Report("room-a", root.ID, "succeeded", "done"); err != nil {
		t.Fatal(err)
	}
	delivered := len(*projections)
	if _, err := s.Report("room-a", root.ID, "succeeded", "done"); err != nil {
		t.Fatal(err)
	}
	if len(*projections) != delivered {
		t.Fatalf("duplicate report replayed %d deliveries, want 0", len(*projections)-delivered)
	}
}

func TestDispatchGuardAndCumulativeCheckpoint(t *testing.T) {
	s, core, _, _ := fixture(t)
	root := rootTask(t, s)
	if err := s.Plan(root.RoomID, root.ID, "build", standardPlan()[:1], true); err != nil {
		t.Fatal(err)
	}
	c := childFor(t, s, "dev")
	if err := s.Dispatch(c.RoomID, c.ID, ""); err != nil {
		t.Fatal(err)
	}
	c = childFor(t, s, "dev")
	g := s.WorkerDispatch(c)
	if !g.Current() {
		t.Fatal("new dispatch blocked")
	}
	p := contract.WorkerCheckpoint{TurnID: "turn-a", Tools: 10, Tokens: 50000, Note: "artifact ready"}
	if err := g.Checkpoint(p, false); err != nil {
		t.Fatal(err)
	}
	p.Tools = 80
	if err := g.Checkpoint(p, true); err != nil {
		t.Fatal(err)
	}
	if err := s.WorkerFailed(c.RoomID, c.ID, "dev", c.Attempt, "", "failed"); err != nil {
		t.Fatal(err)
	}
	if g.Current() {
		t.Fatal("admitted stale correction")
	}
	if err := s.Dispatch(c.RoomID, c.ID, ""); err != nil {
		t.Fatal(err)
	}
	if g.Current() {
		t.Fatal("previous dispatch revived")
	}
	c = childFor(t, s, "dev")
	if c.CheckpointNote != "artifact ready" || c.Result != "" {
		t.Fatalf("checkpoint lost or published: %+v", c)
	}
	p.TurnID = "turn-b"
	p.Note = ""
	if err := s.WorkerDispatch(c).Checkpoint(p, true); err != nil {
		t.Fatal(err)
	}
	if got := childFor(t, s, "dev"); got.CheckpointTurn != "turn-b" || got.CheckpointNote != "" || got.CheckpointAttempt != c.Attempt {
		t.Fatalf("stale checkpoint: %q for %q", got.CheckpointNote, got.CheckpointTurn)
	}
	saved, _ := core.Get(root.ID)
	if saved.WorkerTools != 160 || saved.WorkerTokens != 100000 {
		t.Fatal(saved)
	}
	if err := s.WorkerFailed(c.RoomID, c.ID, "dev", c.Attempt, "", "failed"); err != nil {
		t.Fatal(err)
	}
	if err := s.Dispatch(c.RoomID, c.ID, ""); err != nil {
		t.Fatal(err)
	}
}

func TestConcurrentWorkerUsageDoesNotBlockDispatch(t *testing.T) {
	s, core, _, _ := fixture(t)
	root := rootTask(t, s)
	plan := standardPlan()
	plan[1].DependsOnRefs = nil
	if err := s.Plan(root.RoomID, root.ID, "build", plan, true); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for _, actor := range []string{"dev", "qa"} {
		c := childFor(t, s, actor)
		if err := s.Dispatch(c.RoomID, c.ID, ""); err != nil {
			t.Fatal(err)
		}
		g := s.WorkerDispatch(childFor(t, s, actor))
		wg.Go(func() {
			p := contract.WorkerCheckpoint{TurnID: "one", Tools: 500, Tokens: 90_000_000, Completed: 500}
			for _, final := range []bool{false, true, true} {
				if e := g.Checkpoint(p, final); e != nil {
					t.Error(e)
				}
			}
		})
	}
	wg.Wait()
	after, _ := core.Get(root.ID)
	if after.WorkerTools != 1000 || after.WorkerTokens != 180_000_000 {
		t.Fatalf("wrong usage: %+v", after)
	}
	for _, actor := range []string{"dev", "qa"} {
		c := childFor(t, s, actor)
		if c.CheckpointCompleted != 500 || c.CheckpointPending != 0 {
			t.Fatal(c)
		}
		if err := s.WorkerFailed(c.RoomID, c.ID, actor, c.Attempt, "", "failed"); err != nil {
			t.Fatal(err)
		}
		if err := s.Dispatch(c.RoomID, c.ID, ""); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDispatchGuardHonorsPauseOfClaimedTask(t *testing.T) {
	s, _, _, _ := fixture(t)
	root := rootTask(t, s)
	if err := s.Plan(root.RoomID, root.ID, "build", standardPlan()[:1], true); err != nil {
		t.Fatal(err)
	}
	c := childFor(t, s, "dev")
	if err := s.Dispatch(c.RoomID, c.ID, ""); err != nil {
		t.Fatal(err)
	}
	mustUpdate(t, s, c.ID, "dev", taskcore.StatusInProgress, "", "")
	g := s.WorkerDispatch(childFor(t, s, "dev"))
	if !g.Current() {
		t.Fatal("inactive before pause")
	}
	if err := s.PauseByUser(root.RoomID, root.ID, "manager", 0); err != nil {
		t.Fatal(err)
	}
	if g.Current() {
		t.Fatal("claimed worker admitted after pause")
	}
}

func TestWorkerMissingReceiptRequiresVerification(t *testing.T) {
	s, _, _, _ := fixture(t)
	root := rootTask(t, s)
	if err := s.Plan(root.RoomID, root.ID, "build", standardPlan()[:1], true); err != nil {
		t.Fatal(err)
	}
	c := childFor(t, s, "dev")
	if err := s.Dispatch(c.RoomID, c.ID, ""); err != nil {
		t.Fatal(err)
	}
	mustUpdate(t, s, c.ID, "dev", taskcore.StatusInProgress, "", "")
	g := s.WorkerDispatch(childFor(t, s, "dev"))
	if e := g.Checkpoint(contract.WorkerCheckpoint{TurnID: "one", Tools: 10, Completed: 9, Pending: 1}, true); e != nil {
		t.Fatal(e)
	}
	if err := s.WorkerFailed(c.RoomID, c.ID, "dev", g.Attempt(), "", "crash"); err != nil {
		t.Fatal(err)
	}
	if g.CanResume() || s.Dispatch(c.RoomID, c.ID, "") == nil {
		t.Fatal("replayed unconfirmed operation")
	}
	if err := s.ResolveRecovery(c.RoomID, c.ID, g.Attempt(), "checked existing file and receipt"); err != nil {
		t.Fatal(err)
	}
	if err := s.Dispatch(c.RoomID, c.ID, ""); err != nil {
		t.Fatal(err)
	}
	if g.CanResume() {
		t.Fatal("old attempt reactivated")
	}
}

func TestWorkerLegacyExhaustedBudgetStillDispatches(t *testing.T) {
	store, err := taskcore.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	open := func() *Service {
		return NewService(taskcore.NewService(taskcore.WithStore(store)), func(room string) (Roster, bool) {
			return Roster{RoomID: room, ManagerID: "manager", WorkerIDs: []string{"dev"}}, true
		}, func(Projection) error { return nil })
	}
	s := open()
	root := rootTask(t, s)
	if err := s.Plan(root.RoomID, root.ID, "build", standardPlan()[:1], true); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(store.Root(), root.ID, "tasks.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var record struct {
		Tasks []map[string]any `json:"tasks"`
	}
	if err := json.Unmarshal(raw, &record); err != nil {
		t.Fatal(err)
	}
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(raw, &envelope); err != nil {
		t.Fatal(err)
	}
	for _, task := range record.Tasks {
		if task["id"] == root.ID {
			task["worker_tools"], task["worker_tool_limit"] = 160, 160
			task["worker_tokens"], task["worker_token_limit"] = 16_000_000, 16_000_000
		} else {
			task["checkpoint_note"] = "verified file"
		}
	}
	envelope["tasks"], err = json.Marshal(record.Tasks)
	if err != nil {
		t.Fatal(err)
	}
	raw, err = json.Marshal(envelope)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	s = open()
	c := childFor(t, s, "dev")
	if err := s.Dispatch(c.RoomID, c.ID, ""); err != nil {
		t.Fatal(err)
	}
	s = open()
	parent, ok := s.Get(root.RoomID, root.ID)
	if !ok || parent.WorkerTokens != 16_000_000 || parent.WorkerTools != 160 || childFor(t, s, "dev").CheckpointNote != "verified file" {
		t.Fatal("lost legacy progress")
	}
}

func TestWorkerRecoveryHoldsExplicitSubmission(t *testing.T) {
	s, _, _, _ := fixture(t)
	root := rootTask(t, s)
	if err := s.Plan(root.RoomID, root.ID, "build", standardPlan()[:1], true); err != nil {
		t.Fatal(err)
	}
	c := childFor(t, s, "dev")
	if err := s.Dispatch(c.RoomID, c.ID, ""); err != nil {
		t.Fatal(err)
	}
	mustUpdate(t, s, c.ID, "dev", taskcore.StatusInProgress, "", "")
	mustUpdate(t, s, c.ID, "dev", taskcore.StatusCompleted, "report.txt", "")
	c = childFor(t, s, "dev")
	if err := s.WorkerUncertain(c.RoomID, c.ID, "dev", c.Attempt, "unconfirmed write"); err != nil {
		t.Fatal(err)
	}
	if s.Review(c.RoomID, c.ID, c.Attempt, true, "accept") == nil {
		t.Fatal("accepted an unverified submission")
	}
	if err := s.ResolveRecovery(c.RoomID, c.ID, c.Attempt, "checked receipt"); err != nil {
		t.Fatal(err)
	}
	if err := s.Review(c.RoomID, c.ID, c.Attempt, true, "accept"); err != nil {
		t.Fatal(err)
	}
	if err := s.WorkerUncertain(c.RoomID, c.ID, "dev", c.Attempt, "late outcome"); err != nil {
		t.Fatal(err)
	}
	if got := childFor(t, s, "dev"); got.RecoveryRequired || got.Status != taskcore.StatusCompleted || got.Result != "report.txt" {
		t.Fatalf("lost submission: %+v", got)
	}
}
