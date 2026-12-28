package api

import (
	"context"
	"errors"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/computeruse"
	"csgclaw/internal/im"
)

type permissionDriver struct {
	computerUseTestDriver
	identity string
}

func (d *permissionDriver) Execute(ctx context.Context, cmd computeruse.Command) ([]byte, error) {
	if cmd.Action == "bind_window" {
		if err := cmd.BindApplication("Editor", d.identity); err != nil {
			return nil, err
		}
		return []byte(computerUseTestSelection), nil
	}
	return d.computerUseTestDriver.Execute(ctx, cmd)
}

func TestDesktopSavedPermission(t *testing.T) {
	h := newAppTaskTestHandler(t)
	h.serverNoAuth = true
	h.configPath = t.TempDir() + "/config.toml"
	room, err := h.im.CreateRoom(im.CreateRoomRequest{Title: "Test", CreatorID: "admin", MemberIDs: []string{"dev"}})
	if err != nil {
		t.Fatal(err)
	}
	d := &permissionDriver{identity: "real-editor"}
	session := computeruse.New(d)
	defer session.Close()
	h.computerUseOnce.Do(func() { h.computerUseSession = session })
	s := &h.computerUseApprovals
	agent := "agent-dev"
	ctx := t.Context()
	turn := &desktopLease{desktopTurnKey{room.ID, agent, "one"}, func() bool { return true }}
	w, _, _, err := s.openTurnRequest(session, room.ID, agent, time.Minute, turn)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.shareWithPermission(ctx, session, room.ID, 0, w.ID, "", nil, h.saveDesktopPermissionLocked); err == nil {
		t.Fatal("remembered entire desktop")
	}
	if err := s.shareWithPermission(ctx, session, room.ID, 42, w.ID, computerUseTestSelection, nil, h.saveDesktopPermissionLocked); err != nil {
		t.Fatal(err)
	}
	share := session.State(room.ID).ShareID
	if _, err := session.Execute(ctx, room.ID, "other", computeruse.Command{Action: "screenshot", WindowID: 42}); !errors.Is(err, computeruse.ErrScope) {
		t.Fatalf("other agent: %v", err)
	}
	if err := s.stop(session, room.ID, share); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := s.openWithPermission(session, room.ID, agent, computerUseApprovalTiming(nil), turn, desktopTarget{}, func() (string, error) { t.Fatal("restored stopped turn"); return "", nil }); !errors.Is(err, errDesktopStopped) {
		t.Fatal(err)
	}
	turn = &desktopLease{desktopTurnKey{room.ID, agent, "two"}, func() bool { return true }}
	for _, test := range [][3]string{{room.ID, "other", "Editor"}, {"other", agent, "Editor"}, {room.ID, agent, "Notes"}} {
		if id, err := h.restoreDesktopLocked(ctx, test[0], test[1], test[2], "", turn); err != nil || id != "" {
			t.Fatalf("wrong scope: %v %s", err, id)
		}
	}
	s.mu.Lock()
	d.identity = "replacement"
	if id, err := h.restoreDesktopLocked(ctx, room.ID, agent, "Editor", "", turn); err != nil || id != "" {
		t.Fatal("accepted replacement")
	}
	s.mu.Unlock()
	d.identity = "real-editor"
	participant := h.agentPlatformParticipant(agent)
	h.participantWork = &scopeTestWork{work: map[string][]apitypes.ParticipantWorkUpdate{participant: {{RoomID: room.ID, LeaseID: "two"}}}}
	t.Setenv("CSGCLAW_COMPUTER_USE_SHARE_WAIT", "100ms")
	registerDesktopFixture(h, room.ID, agent)
	client := taskMCPClient(t, h, agent)
	var frame map[string]any
	callTaskTool(t, client, "computer_use", map[string]any{"action": "run", "app": "Editor", "room_id": room.ID, "steps": []any{map[string]any{"action": "observe"}, map[string]any{"action": "key", "keys": []string{"down"}}}}, &frame)
	if current := session.State(room.ID); current.ShareID == "" || current.ShareID == share || current.WindowID != 42 || frame["completed_steps"] != float64(2) || frame["window_id"] != float64(42) || frame["frame_revision"] == nil {
		t.Fatalf("restored wrong frame %v", frame)
	}
	if runtime.GOOS != "darwin" {
		return
	}
	router := h.Routes()
	endpoint := "/api/v1/agents/" + agent + "/desktop-permissions"
	send := func(method, body string) string {
		r := newDesktopOperatorRequest(method, endpoint, body)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != 200 {
			t.Fatalf("permissions %d %s", w.Code, w.Body.String())
		}
		return strings.TrimSpace(w.Body.String())
	}
	if data := send("GET", ""); !strings.Contains(data, "Editor") || strings.Contains(data, "real-editor") {
		t.Fatal(data)
	}
	if data := send("POST", `{"room":"`+room.ID+`","app":"Editor"}`); data != "[]" || session.State(room.ID).Shared {
		t.Fatalf("revoke: %s", data)
	}
	if _, _, _, err := s.openTurnRequest(session, room.ID, agent, time.Minute, turn); !errors.Is(err, errDesktopStopped) {
		t.Fatal("revoked turn can reopen")
	}
}

func TestDesktopWindowMatch(t *testing.T) {
	p := desktopPermission{App: "Editor", WindowKey: computeruse.WindowKey("Original")}
	windows := []desktopCandidate{{1, "Editor", "Original", "s1"}, {2, "Editor", "Draft", "s2"}, {3, "Other", "Draft", "s3"}}
	check := func(title string, id uint32) {
		t.Helper()
		w, key := selectDesktopWindow(windows, p, title)
		if w.ID != id || id != 0 && len(windows) > 1 && key != computeruse.WindowKey(w.Title) {
			t.Fatalf("%s: %+v", title, w)
		}
	}
	check("", 0)
	check("Draft", 0)
	p.MatchWindows = true
	check("", 1)
	check("Draft", 2)
	check("Missing", 0)
	windows = append(windows, desktopCandidate{4, "Editor", "Draft", "s4"})
	check("Draft", 0)
	windows = windows[:1]
	check("Draft", 0)
}

func TestDesktopDeniedTurnCannotRestore(t *testing.T) {
	s := new(computerUseApprovalStore)
	session := computeruse.New(&computerUseTestDriver{})
	defer session.Close()
	turn := &desktopLease{desktopTurnKey{"room", "agent", "first"}, func() bool { return true }}
	w, _, _, err := s.openTurnRequest(session, "room", "agent", time.Minute, turn)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.deny(w.ID, "room"); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err = s.openWithPermission(session, "room", "agent", computerUseApprovalTiming(nil), turn, desktopTarget{}, func() (string, error) { t.Fatal("restored denied permission"); return "", nil }); !errors.Is(err, errDesktopStopped) {
		t.Fatal(err)
	}
	next := &desktopLease{desktopTurnKey{"room", "agent", "next"}, func() bool { return true }}
	if _, created, _, err := s.openTurnRequest(session, "room", "agent", time.Minute, next); err != nil || !created {
		t.Fatalf("next turn blocked: %v", err)
	}
}

func TestDesktopFailedRoomDeletionPreservesPermission(t *testing.T) {
	h := newAppTaskTestHandler(t)
	h.configPath = t.TempDir() + "/config.toml"
	h.computerUseOnce.Do(func() {})
	p := desktopPermission{Room: "room", Agent: "agent", App: "Editor", Identity: "editor"}
	if err := h.saveDesktopPermissionLocked(&p); err != nil {
		t.Fatal(err)
	}
	failure := errors.New("delete failed")
	if err := h.deleteComputerUseRoom("room", func() error { return failure }); !errors.Is(err, failure) {
		t.Fatal(err)
	}
	if entries, err := h.desktopPermissionsLocked(); err != nil || len(entries) != 1 || entries[0] != p {
		t.Fatalf("lost permission: %v %v", entries, err)
	}
	if err := h.deleteComputerUseRoom("room", func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if entries, err := h.desktopPermissionsLocked(); err != nil || len(entries) != 0 {
		t.Fatalf("stale permission: %v %v", entries, err)
	}
}

func TestDesktopRevokeDuringRestore(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("local macOS permission management")
	}
	h := newAppTaskTestHandler(t)
	h.serverNoAuth = true
	h.configPath = t.TempDir() + "/config.toml"
	d := pendingDesktopDriver{make(chan struct{}), make(chan struct{})}
	session := computeruse.New(d)
	defer session.Close()
	h.computerUseOnce.Do(func() { h.computerUseSession = session })
	p := desktopPermission{Room: "room", Agent: "agent-dev", App: "Editor", Identity: "editor"}
	if err := h.saveDesktopPermissionLocked(&p); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		s := &h.computerUseApprovals
		s.mu.Lock()
		defer s.mu.Unlock()
		_, err := h.restoreDesktopLocked(ctx, p.Room, p.Agent, p.App, "", &desktopLease{active: func() bool { return true }})
		done <- err
	}()
	select {
	case <-d.entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	w := httptest.NewRecorder()
	h.Routes().ServeHTTP(w, newDesktopOperatorRequest("POST", "/api/v1/agents/agent-dev/desktop-permissions", `{"room":"room","app":"Editor"}`))
	if w.Code != 200 {
		t.Fatalf("revoke: %d", w.Code)
	}
	if err := <-done; !errors.Is(err, context.Canceled) || session.State(p.Room).Shared {
		t.Fatalf("restore after revoke: %v", err)
	}
}
