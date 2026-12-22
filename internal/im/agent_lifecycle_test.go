package im

import (
	"csgclaw/internal/identity"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestReserveWorkerNameWithoutPrimaryParticipant(t *testing.T) {
	s := NewServiceFromBootstrap(Bootstrap{Users: []User{{ID: "user-human", Name: "Taken"}}})
	for _, name := range []string{"taken", "user-human"} {
		if _, err := s.ReserveAgentUserName("", name); !errors.Is(err, identity.ErrNameExists) {
			t.Fatalf("reserve %q: %v", name, err)
		}
	}
	release, err := s.ReserveAgentUserName("", "Available")
	if err != nil {
		t.Fatal(err)
	}
	claim := EnsureAgentUserRequest{ID: "user-other", Name: "available"}
	if _, _, err := s.EnsureAgentUser(claim); !errors.Is(err, identity.ErrNameExists) {
		t.Fatalf("competing name claim: %v", err)
	}
	release()
	if _, _, err := s.EnsureAgentUser(claim); err != nil {
		t.Fatal(err)
	}
}

func TestDeletedAgentIdentityReleasesNameButPreservesHistoryAfterRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "im", "state.json")
	const avatar = "data:image/png;base64,b2xkLWF2YXRhcg=="
	if err := SaveBootstrap(path, Bootstrap{CurrentUserID: AdminUserID, Users: []User{
		{ID: AdminUserID, Name: "admin", Role: "admin"},
		{ID: "user-old", Name: "Worker", Avatar: avatar, Role: "worker"},
	}, Rooms: []Room{{ID: "group", Members: []string{AdminUserID, "user-old"},
		Messages: []Message{{ID: "old-message", SenderID: "user-old", Content: "old result"}},
	}}}); err != nil {
		t.Fatal(err)
	}
	s, err := NewServiceFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RetireAgentUser("user-old", "agent-executor"); err != nil {
		t.Fatal(err)
	}
	old, _ := s.User("user-old")
	if old.AgentID != "agent-executor" || old.DeletedAt == nil || old.Avatar != avatar {
		t.Fatalf("incomplete tombstone: %+v", old)
	}
	for _, id := range []string{"user-old", "pt-old", "agent-old", "agent-executor"} {
		if err := s.ValidateAgentUser(EnsureAgentUserRequest{ID: id, Name: "replacement"}); !errors.Is(err, ErrAgentIdentityDeleted) {
			t.Fatalf("reused identity %s: %v", id, err)
		}
	}
	if _, _, err := s.EnsureAgentUser(EnsureAgentUserRequest{ID: "user-old", Name: "Worker"}); !errors.Is(err, ErrAgentIdentityDeleted) {
		t.Fatalf("deleted identity was reprovisioned: %v", err)
	}
	if _, _, err := s.UpdateAgentUser(UpdateAgentUserRequest{ID: "user-old", Name: "replacement"}); !errors.Is(err, ErrAgentIdentityDeleted) {
		t.Fatalf("tombstone was modified: %v", err)
	}
	newName := "replacement"
	if _, _, err := s.UpdateUser(UpdateUserRequest{ID: "user-old", Name: &newName}); !errors.Is(err, ErrAgentIdentityDeleted) {
		t.Fatalf("tombstone was edited: %v", err)
	}
	if err := s.DeleteUser("user-old"); !errors.Is(err, ErrAgentIdentityDeleted) {
		t.Fatalf("tombstone was erased: %v", err)
	}
	// Restart before recreating, then restart with both same-name identities.
	for cycle := range 2 {
		s, err = NewServiceFromPath(path)
		if err != nil {
			t.Fatal(err)
		}
		if cycle == 0 {
			if _, _, err := s.EnsureAgentUser(EnsureAgentUserRequest{ID: "user-new", Name: "worker", Avatar: "avatar/3D-5.png"}); err != nil {
				t.Fatal(err)
			}
		}
		if got := s.ResolveUserID("@worker"); got != "user-new" {
			t.Fatalf("name resolves to %q, want replacement", got)
		}
		old, _ := s.User("user-old")
		if old.Name != "Worker" || old.Avatar != avatar || old.AgentState != "deleted" || old.AgentID != "agent-executor" || old.DeletedAt == nil {
			t.Fatalf("tombstone changed: %+v", old)
		}
		group, _ := s.Room("group")
		if group.Messages[0].SenderID != "user-old" || group.Messages[0].Content != "old result" {
			t.Fatalf("history changed: %+v", group.Messages)
		}
		if _, _, err := s.EnsureAgentUser(EnsureAgentUserRequest{ID: "user-third", Name: "WORKER"}); err == nil {
			t.Fatal("active replacement did not reserve its name")
		}
	}
	if _, err := s.AddRoomMembers(AddRoomMembersRequest{RoomID: "group", InviterID: AdminUserID, UserIDs: []string{"user-new"}}); err != nil {
		t.Fatal(err)
	}
	message, err := s.CreateMessage(CreateMessageRequest{RoomID: "group", SenderID: AdminUserID, Content: "@worker run"})
	if err != nil || len(message.Mentions) != 1 || message.Mentions[0].ID != "user-new" {
		t.Fatalf("mention must target replacement: %+v, %v", message, err)
	}
}

func TestRetireAgentUserSaveFailureRetainsNameReservation(t *testing.T) {
	s := NewServiceFromBootstrap(Bootstrap{CurrentUserID: AdminUserID, Users: []User{
		{ID: AdminUserID, Name: "admin"}, {ID: "user-old", Name: "worker"},
	}})
	blocker := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(blocker, []byte("block writes"), 0600); err != nil {
		t.Fatal(err)
	}
	s.statePath = filepath.Join(blocker, "state.json")
	if err := s.RetireAgentUser("user-old"); err == nil {
		t.Fatal("retirement succeeded despite failed persistence")
	}
	user, _ := s.User("user-old")
	if user.AgentState != "" || user.DeletedAt != nil || s.byName["worker"] != "user-old" {
		t.Fatalf("failed save changed identity: %+v", user)
	}
}

func TestUpdateAgentUserSaveFailureRetainsNameReservation(t *testing.T) {
	s := NewServiceFromBootstrap(Bootstrap{Users: []User{{ID: "user-worker", Name: "Original"}}})
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, nil, 0600); err != nil {
		t.Fatal(err)
	}
	s.statePath = filepath.Join(blocker, "state.json")
	if _, _, err := s.UpdateAgentUser(UpdateAgentUserRequest{ID: "user-worker", Name: "Renamed"}); err == nil {
		t.Fatal("rename succeeded despite failed persistence")
	}
	if original, ok := s.User("Original"); !ok || original.ID != "user-worker" || original.Name != "Original" {
		t.Fatalf("original identity after failed rename: %+v", original)
	}
	if _, ok := s.User("Renamed"); ok {
		t.Fatal("failed rename reserved the new name")
	}
}

func TestAgentArchiveHidesWithoutChangingMembershipOrManualArchive(t *testing.T) {
	s := NewServiceFromBootstrap(Bootstrap{CurrentUserID: AdminUserID, Users: []User{
		{ID: AdminUserID, Name: "admin", Role: "admin"}, {ID: "user-worker", Name: "worker", Role: "worker"}, {ID: ManagerUserID, Name: "manager", Role: "manager"},
	}, Rooms: []Room{
		{ID: "direct", IsDirect: true, Archived: true, Members: []string{AdminUserID, "user-worker"}},
		{ID: "group", Members: []string{AdminUserID, ManagerUserID, "user-worker"}, Messages: []Message{{ID: "old", SenderID: "user-worker", Content: "result"}}},
	}})
	archived := true
	s.SetAgentStateLookup(func(user User) string {
		id := user.ID
		if id == "user-worker" && archived {
			return "archived"
		}
		return ""
	})
	if got := s.ListRooms(); len(got) != 1 || got[0].ID != "group" || slices.Contains(got[0].Members, "user-worker") {
		t.Fatalf("visible rooms: %#v", got)
	}
	if len(s.rooms["group"].Members) != 3 {
		t.Fatal("archive changed stored memberships")
	}
	if _, err := s.CreateMessage(CreateMessageRequest{RoomID: "direct", SenderID: AdminUserID, Content: "run"}); err == nil {
		t.Fatal("archived direct conversation accepted input")
	}
	if _, err := s.CreateMessage(CreateMessageRequest{RoomID: "group", SenderID: AdminUserID, Content: "@worker run"}); err == nil {
		t.Fatal("archived mention accepted")
	}
	archived = false
	got := s.ListRooms()
	if len(got) != 2 {
		t.Fatalf("restore rooms = %d", len(got))
	}
	direct, _ := s.Room("direct")
	if !direct.Archived {
		t.Fatal("restore erased manual conversation archive")
	}
	group, _ := s.Room("group")
	if !slices.Contains(group.Members, "user-worker") {
		t.Fatal("restore lost membership")
	}
	if err := s.RetireAgentUser("user-worker"); err != nil {
		t.Fatal(err)
	}
	group, _ = s.Room("group")
	if len(group.Messages) != 2 || group.Messages[0].Content != "result" || group.Messages[1].Event.Key != AgentDeletedEventKey {
		t.Fatal("deletion erased collaboration history")
	}
	if _, exists := s.Room("direct"); exists {
		t.Fatal("direct conversation survived deletion")
	}
	user, exists := s.User("user-worker")
	if !exists || user.AgentState != "deleted" || user.Name != "worker" {
		t.Fatalf("identity tombstone = %#v", user)
	}
}

func TestAgentLifecycleNoticesPersistOnceWithoutDispatchingAgents(t *testing.T) {
	path := filepath.Join(t.TempDir(), "im", "state.json")
	if err := SaveBootstrap(path, Bootstrap{CurrentUserID: AdminUserID, Users: []User{
		{ID: AdminUserID, Name: "admin", Role: "admin"},
		{ID: ManagerUserID, Name: "manager", Role: "manager"},
		{ID: "user-worker", Name: "Worker", Role: "worker"},
	}, Rooms: []Room{
		{ID: "group", Members: []string{AdminUserID, ManagerUserID, "user-worker"}},
		{ID: "archived-group", Archived: true, Members: []string{AdminUserID, "user-worker"}},
		{ID: "removed-group", Members: []string{AdminUserID, "user-worker"}},
		{ID: "direct", IsDirect: true, Members: []string{AdminUserID, "user-worker"}},
		{ID: "unrelated", Members: []string{AdminUserID, ManagerUserID}},
	}}); err != nil {
		t.Fatal(err)
	}
	bus := NewBus()
	s, err := NewServiceFromPathWithBus(path, bus)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteRoom("removed-group"); err != nil {
		t.Fatal(err)
	}
	s.SetAgentStateLookup(func(user User) string {
		id := user.ID
		if id == "user-worker" {
			return "archived"
		}
		return ""
	})
	events, unsubscribe := bus.Subscribe()
	defer unsubscribe()
	for _, transition := range []struct{ key, version string }{
		{AgentArchivedEventKey, "cycle-1"}, {AgentArchivedEventKey, "cycle-1"},
		{AgentRestoredEventKey, "cycle-1"}, {AgentRestoredEventKey, "cycle-1"},
		{AgentArchivedEventKey, "cycle-2"},
	} {
		if err := s.RecordAgentLifecycle("agent-worker", transition.key, transition.version); err != nil {
			t.Fatal(err)
		}
	}
	group, _ := s.Room("group")
	if len(group.Messages) != 3 || len(s.rooms["archived-group"].Messages) != 3 || len(s.rooms["direct"].Messages) != 0 || len(s.rooms["unrelated"].Messages) != 0 {
		t.Fatal("notices must appear once per transition, in related group rooms only")
	}
	if _, exists := s.Room("removed-group"); exists {
		t.Fatal("lifecycle notice recreated a deleted room")
	}
	for range 6 {
		select {
		case event := <-events:
			if event.Type != EventTypeMessageCreated || (event.RoomID != "group" && event.RoomID != "archived-group") || event.Message == nil || event.Message.Kind != MessageKindEvent || len(event.Message.Mentions) != 0 {
				t.Fatalf("notice event = %+v", event)
			}
			for _, participantID := range []string{"pt-manager", "pt-worker"} {
				if shouldNotifyParticipant(group, *event.Sender, *event.Message, participantID) {
					t.Fatal("lifecycle notice dispatched an agent")
				}
			}
		default:
			t.Fatal("missing live message event")
		}
	}
	select {
	case event := <-events:
		t.Fatalf("duplicate event: %+v", event)
	default:
	}
	if err := s.RetireAgentUser("agent-worker"); err != nil {
		t.Fatal(err)
	}
	if err := s.RetireAgentUser("agent-worker"); err != nil {
		t.Fatal(err)
	}
	reloaded, err := NewServiceFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	wantKeys := []string{AgentArchivedEventKey, AgentRestoredEventKey, AgentArchivedEventKey, AgentDeletedEventKey}
	for _, locale := range []string{"en", "zh"} {
		messages, err := reloaded.ListMessagesWithOptions("group", ListMessagesOptions{Locale: locale})
		if err != nil || len(messages) != len(wantKeys) {
			t.Fatalf("reloaded messages = %v, %v", messages, err)
		}
		for i, key := range wantKeys {
			if messages[i].Event == nil || messages[i].Event.Key != key || !strings.Contains(messages[i].Content, "Worker") {
				t.Fatalf("message %d = %+v", i, messages[i])
			}
		}
		if locale == "zh" && (messages[0].Content != "Worker 因智能体归档已被移出协作空间" || messages[1].Content != "Worker 已恢复并加入协作空间" || messages[3].Content != "Worker 因智能体删除已被移出协作空间") {
			t.Fatalf("Chinese notices = %+v", messages)
		}
		if locale == "en" && !strings.Contains(messages[1].Content, "restored and rejoined") {
			t.Fatalf("English restore notice = %s", messages[1].Content)
		}
	}
}

func TestAgentLifecycleNoticeSaveFailureDoesNotPublishOrChangeHistory(t *testing.T) {
	bus := NewBus()
	s := NewServiceFromBootstrapWithBus(Bootstrap{CurrentUserID: AdminUserID, Users: []User{
		{ID: AdminUserID, Name: "admin"}, {ID: "user-worker", Name: "Worker"},
	}, Rooms: []Room{{ID: "group", Members: []string{AdminUserID, "user-worker"}}}}, bus)
	blocker := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(blocker, []byte("block writes"), 0600); err != nil {
		t.Fatal(err)
	}
	s.statePath = filepath.Join(blocker, "state.json")
	events, unsubscribe := bus.Subscribe()
	defer unsubscribe()
	if err := s.RecordAgentLifecycle("agent-worker", AgentArchivedEventKey, "cycle-1"); err == nil {
		t.Fatal("notice persisted despite blocked storage")
	}
	group, _ := s.Room("group")
	if len(group.Messages) != 0 {
		t.Fatal("failed save changed visible history")
	}
	select {
	case event := <-events:
		t.Fatalf("failed save published event: %+v", event)
	default:
	}
	s.statePath = ""
	if err := s.RecordAgentLifecycle("agent-worker", AgentArchivedEventKey, "cycle-1"); err != nil {
		t.Fatal(err)
	}
	group, _ = s.Room("group")
	if len(group.Messages) != 1 {
		t.Fatal("retry did not record the notice")
	}
}

func TestRetireAgentUserDoesNotResolveMissingIDByName(t *testing.T) {
	s := NewServiceFromBootstrap(Bootstrap{CurrentUserID: AdminUserID, Users: []User{
		{ID: AdminUserID, Name: "admin"}, {ID: "user-other", Name: "user-missing", Role: "worker"},
	}, Rooms: []Room{{ID: "group", Members: []string{AdminUserID, "user-other"}}}})
	if err := s.RetireAgentUser("user-missing", "agent-executor"); err != nil {
		t.Fatal(err)
	}
	user, _ := s.User("user-other")
	room, _ := s.Room("group")
	if user.AgentState != "" || !slices.Contains(room.Members, "user-other") {
		t.Fatalf("retired display-name match: %+v %+v", user, room)
	}
}

func TestValidateAgentReplacementRejectsDeletedBindingsAndRuntime(t *testing.T) {
	s := NewServiceFromBootstrap(Bootstrap{Users: []User{
		{ID: "user-old", Name: "worker", AgentState: "deleted", AgentID: "agent-old"},
	}})
	for _, tc := range []struct {
		agentID string
		userIDs []string
	}{
		{"agent-new", []string{"user-old"}},
		{"agent-old", []string{"user-new"}},
	} {
		if err := s.ValidateAgentReplacement(tc.agentID, tc.userIDs, "worker"); !errors.Is(err, ErrAgentIdentityDeleted) {
			t.Fatalf("replacement %s/%v error=%v", tc.agentID, tc.userIDs, err)
		}
	}
}

func TestLifecycleRepeatedTransitionTime(t *testing.T) {
	s := NewService()
	r := Room{ID: "room-1"}
	user := User{ID: "user-worker"}
	seen := map[string]bool{}
	for _, key := range []string{AgentArchivedEventKey, AgentRestoredEventKey, AgentArchivedEventKey, AgentRestoredEventKey} {
		m, added := s.appendAgentLifecycleEventLocked(&r, user, key, "2026-12-13T10:00:00Z")
		if !added || seen[m.ID] {
			t.Fatalf("missing transition: %q", key)
		}
		seen[m.ID] = true
		if _, added := s.appendAgentLifecycleEventLocked(&r, user, key, "2026-12-13T10:00:00Z"); added {
			t.Fatal("duplicate on retry")
		}
	}
}
