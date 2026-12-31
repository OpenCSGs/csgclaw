package im

import (
	"path/filepath"
	"testing"
)

func TestTransientTurnProgressIsReadableButNotPersisted(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	bootstrap := Bootstrap{CurrentUserID: "agent", Users: []User{{ID: "agent", Name: "Agent"}}, Rooms: []Room{{ID: "room", Title: "Room", Members: []string{"agent"}}}}
	if err := SaveBootstrap(path, bootstrap); err != nil {
		t.Fatal(err)
	}
	svc, err := NewServiceFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	metadata := map[string]any{"csgclaw": map[string]any{"delivery_kind": "activity", "turn_progress": map[string]any{"id": "turn", "revision": float64(1), "status": "running", "started_at": "2026-09-26T00:00:00Z", "updated_at": "2026-09-26T00:00:02Z", "items": []any{}}}}
	messageTurnProgress(Message{Metadata: metadata})["usage"] = map[string]any{"known": true, "model_id": "auto", "input_tokens": float64(100), "output_tokens": float64(20), "total_tokens": float64(120)}
	req := DeliverMessageRequest{RoomID: "room", SenderID: "agent", MessageID: "turn-final", Content: "partial", Metadata: metadata, Transient: true}
	if _, err := svc.DeliverMessage(req); err != nil {
		t.Fatal(err)
	}
	room, _ := svc.Room("room")
	if len(room.Messages) != 1 {
		t.Fatal("active snapshot not readable")
	}
	saved, err := LoadBootstrap(path)
	if err != nil || len(saved.Rooms[0].Messages) != 0 {
		t.Fatalf("transient update persisted: %v %+v", err, saved)
	}
	req.Transient = false
	if _, err := svc.DeliverMessage(req); err != nil {
		t.Fatal(err)
	}
	restarted, err := NewServiceFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	restartedRoom, _ := restarted.Room("room")
	p := messageTurnProgress(restartedRoom.Messages[0])
	if p["status"] != "interrupted" || p["ended_at"] != p["updated_at"] {
		t.Fatalf("restart keeps stale running state: %+v", p)
	}
	usage, _ := p["usage"].(map[string]any)
	if usage["total_tokens"] != float64(120) || usage["partial"] != true {
		t.Fatalf("restart lost partial consumption: %+v", usage)
	}
	persisted, err := LoadBootstrap(path)
	if err != nil {
		t.Fatal(err)
	}
	persistedProgress := messageTurnProgress(persisted.Rooms[0].Messages[0])
	if persistedProgress["status"] != "interrupted" || persistedProgress["revision"] != float64(2) {
		t.Fatalf("startup interrupt was not persisted: %+v", persistedProgress)
	}
	req.Metadata = nil
	req.Transient = true
	if _, err := svc.DeliverMessage(req); err == nil {
		t.Fatal("ordinary message accepted as transient")
	}
}

func TestInterruptTurnProgressReconcilesActiveMessage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	bootstrap := Bootstrap{CurrentUserID: "agent", Users: []User{{ID: "agent", Name: "Agent"}}, Rooms: []Room{{ID: "room", Title: "Room", Members: []string{"agent"}}}}
	if err := SaveBootstrap(path, bootstrap); err != nil {
		t.Fatal(err)
	}
	svc, err := NewServiceFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	metadata := map[string]any{
		"csgclaw": map[string]any{
			"delivery_kind": "activity",
			"request_id":    "req-1",
			"turn_progress": map[string]any{
				"id":           "turn",
				"revision":     float64(1),
				"status":       "running",
				"capabilities": []any{"turn_stop_v1"},
				"started_at":   "2026-09-26T00:00:00Z",
				"updated_at":   "2026-09-26T00:00:02Z",
				"usage":        map[string]any{"known": true, "total_tokens": float64(120)},
				"items": []any{map[string]any{
					"tool": map[string]any{"status": "running"},
				}},
			},
		},
	}
	if _, err := svc.DeliverMessage(DeliverMessageRequest{RoomID: "room", SenderID: "agent", MessageID: "turn-final", Content: "partial", Metadata: metadata, Transient: false}); err != nil {
		t.Fatal(err)
	}
	if changed, err := svc.InterruptTurnProgress("room", "other", "", "agent"); err != nil || changed {
		t.Fatalf("wrong request changed progress: changed=%v err=%v", changed, err)
	}
	if changed, err := svc.InterruptTurnProgress("room", "req-1", "", "another-user"); err != nil || changed {
		t.Fatalf("wrong sender changed progress: changed=%v err=%v", changed, err)
	}
	changed, err := svc.InterruptTurnProgress("room", "req-1", "", "agent")
	if err != nil || !changed {
		t.Fatalf("reconcile progress: changed=%v err=%v", changed, err)
	}
	if changed, err := svc.InterruptTurnProgress("room", "req-1", "", "agent"); err != nil || changed {
		t.Fatalf("second reconcile should be a no-op: changed=%v err=%v", changed, err)
	}
	room, _ := svc.Room("room")
	progress := messageTurnProgress(room.Messages[0])
	if progress["status"] != "interrupted" || progress["revision"] != float64(2) || progress["ended_at"] != "2026-09-26T00:00:02Z" {
		t.Fatalf("reconciled progress = %+v", progress)
	}
	usage, _ := progress["usage"].(map[string]any)
	if usage["partial"] != true {
		t.Fatalf("reconcile lost partial usage: %+v", usage)
	}
	items, _ := progress["items"].([]any)
	tool, _ := items[0].(map[string]any)["tool"].(map[string]any)
	if tool["status"] != "interrupted" {
		t.Fatalf("reconcile lost tool interruption: %+v", progress)
	}
	persisted, err := LoadBootstrap(path)
	if err != nil {
		t.Fatal(err)
	}
	if messageTurnProgress(persisted.Rooms[0].Messages[0])["status"] != "interrupted" {
		t.Fatalf("reconciled progress was not saved: %+v", persisted.Rooms[0].Messages)
	}
}

func TestInterruptTurnProgressRequiresMatchingThread(t *testing.T) {
	svc := NewServiceFromBootstrap(Bootstrap{
		CurrentUserID: "agent",
		Users:         []User{{ID: "agent", Name: "Agent"}},
		Rooms:         []Room{{ID: "room", Title: "Room", Members: []string{"agent"}}},
	})
	if _, err := svc.DeliverMessage(DeliverMessageRequest{RoomID: "room", SenderID: "agent", MessageID: "thread-1", Content: "root"}); err != nil {
		t.Fatal(err)
	}
	metadata := map[string]any{
		"csgclaw": map[string]any{
			"delivery_kind": "activity",
			"request_id":    "req-thread",
			"turn_progress": map[string]any{
				"id":           "turn",
				"revision":     float64(1),
				"status":       "running",
				"capabilities": []any{"turn_stop_v1"},
				"started_at":   "2026-09-26T00:00:00Z",
				"updated_at":   "2026-09-26T00:00:02Z",
				"items":        []any{},
			},
		},
	}
	if _, err := svc.DeliverMessage(DeliverMessageRequest{RoomID: "room", SenderID: "agent", MessageID: "turn-reply", Content: "partial", Metadata: metadata, ThreadRootID: "thread-1"}); err != nil {
		t.Fatal(err)
	}
	if changed, err := svc.InterruptTurnProgress("room", "req-thread", "thread-other", "agent"); err != nil || changed {
		t.Fatalf("wrong thread reconciled progress: changed=%v err=%v", changed, err)
	}
	if changed, err := svc.InterruptTurnProgress("room", "req-thread", "thread-1", "agent"); err != nil || !changed {
		t.Fatalf("thread reconcile progress: changed=%v err=%v", changed, err)
	}
}

func TestInterruptTurnProgressScopesBySenderAndReconcilesEveryMatch(t *testing.T) {
	svc := NewServiceFromBootstrap(Bootstrap{
		CurrentUserID: "user-manager",
		Users: []User{
			{ID: "user-manager", Name: "Manager"},
			{ID: "user-worker", Name: "Worker"},
		},
		Rooms: []Room{{ID: "room", Title: "Room", Members: []string{"user-manager", "user-worker"}}},
	})
	deliver := func(messageID, senderID string) {
		t.Helper()
		metadata := map[string]any{"csgclaw": map[string]any{
			"delivery_kind": "activity",
			"request_id":    "req-shared",
			"turn_progress": map[string]any{
				"id": "turn-" + messageID, "revision": float64(1), "status": "running",
				"capabilities": []any{"turn_stop_v1"},
				"started_at":   "2026-09-26T00:00:00Z", "updated_at": "2026-09-26T00:00:02Z", "items": []any{},
			},
		}}
		if _, err := svc.DeliverMessage(DeliverMessageRequest{
			RoomID: "room", SenderID: senderID, MessageID: messageID, Content: "partial", Metadata: metadata,
		}); err != nil {
			t.Fatal(err)
		}
	}
	deliver("worker-turn", "user-worker")
	deliver("manager-turn", "user-manager")
	changed, err := svc.InterruptTurnProgress("room", "req-shared", "", "user-worker")
	if err != nil || !changed {
		t.Fatalf("interrupt worker progress changed=%v err=%v", changed, err)
	}
	room, _ := svc.Room("room")
	byID := map[string]map[string]any{}
	for _, message := range room.Messages {
		byID[message.ID] = messageTurnProgress(message)
	}
	if byID["worker-turn"]["status"] != "interrupted" || byID["manager-turn"]["status"] != "running" {
		t.Fatalf("sender-scoped reconcile = worker:%+v manager:%+v", byID["worker-turn"], byID["manager-turn"])
	}
	if !svc.HasTurnProgress("room", "req-shared", "", "user-manager") || svc.HasTurnProgress("room", "req-shared", "", "user-other") {
		t.Fatal("HasTurnProgress did not scope by sender")
	}
	// A no-sender cleanup reconciles every remaining active progress snapshot,
	// not just the first message in the room.
	changed, err = svc.InterruptTurnProgress("room", "req-shared", "", "")
	if err != nil || !changed {
		t.Fatalf("interrupt all changed=%v err=%v", changed, err)
	}
	room, _ = svc.Room("room")
	for _, message := range room.Messages {
		if status := messageTurnProgress(message)["status"]; status != "interrupted" {
			t.Fatalf("%s status = %v, want interrupted", message.ID, status)
		}
	}
}

func TestReloadPreservesLiveTurnProgress(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	bootstrap := Bootstrap{CurrentUserID: "agent", Users: []User{{ID: "agent", Name: "Agent"}}, Rooms: []Room{{ID: "room", Title: "Room", Members: []string{"agent"}}}}
	if err := SaveBootstrap(path, bootstrap); err != nil {
		t.Fatal(err)
	}
	svc, err := NewServiceFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	deliver := func(revision float64, transient bool, progressID ...string) {
		t.Helper()
		id := "turn"
		if len(progressID) > 0 {
			id = progressID[0]
		}
		metadata := map[string]any{"csgclaw": map[string]any{"delivery_kind": "activity", "turn_progress": map[string]any{"id": id, "revision": revision, "status": "running", "items": []any{}}}}
		if _, err := svc.DeliverMessage(DeliverMessageRequest{RoomID: "room", SenderID: "agent", MessageID: "turn-final", Content: "latest draft", Metadata: metadata, Transient: transient}); err != nil {
			t.Fatal(err)
		}
	}
	check := func(status string, revision float64) {
		t.Helper()
		if err := svc.Reload(); err != nil {
			t.Fatal(err)
		}
		room, _ := svc.Room("room")
		if len(room.Messages) != 1 {
			t.Fatalf("lost progress: %+v", room.Messages)
		}
		p := messageTurnProgress(room.Messages[0])
		if p["status"] != status || p["revision"] != revision {
			t.Fatalf("reload changed progress: %+v", p)
		}
	}
	// An initial transient event must survive before its first checkpoint.
	deliver(1, true)
	check("running", 1)
	deliver(2, false)
	deliver(3, true)
	check("running", 3)
	check("running", 3)
	// External state updates still load, and newer terminal progress wins.
	saved, err := LoadBootstrap(path)
	if err != nil {
		t.Fatal(err)
	}
	saved.Rooms[0].Title = "Externally renamed"
	p := messageTurnProgress(saved.Rooms[0].Messages[0])
	p["status"], p["revision"] = "succeeded", float64(4)
	if err := SaveBootstrap(path, saved); err != nil {
		t.Fatal(err)
	}
	check("succeeded", 4)
	// A delayed active snapshot for the same turn id must not resurrect the
	// finished progress even if it carries a higher revision.
	deliver(99, false)
	currentRoom, _ := svc.Room("room")
	if p := messageTurnProgress(currentRoom.Messages[0]); p["status"] != "succeeded" || p["revision"] != float64(4) {
		t.Fatalf("active snapshot resurrected terminal progress: %+v", p)
	}
	room, _ := svc.Room("room")
	if room.Title != "Externally renamed" {
		t.Fatal("reload lost external room changes")
	}
	// Restart interrupts an unfinished persisted turn and keeps it interrupted
	// on subsequent reads in the new process. A new turn uses a new progress id.
	deliver(1, false, "turn-2")
	svc, err = NewServiceFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	check("interrupted", 2)
}
