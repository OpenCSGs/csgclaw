package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/apitypes"
	"csgclaw/internal/apps"
	"csgclaw/internal/im"
	"csgclaw/internal/roomtask"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protowire"
)

type scionRoomRPCFake struct{ scionRPCFake }

func (scionRoomRPCFake) Close() error { return nil }

// The target has a Core identity, but Hub only knows its profile after
// the first authenticated read. All mutations must use the coordinator.
type scionAssigneeReader struct {
	reads, closed int
	err           error
}

func (r *scionAssigneeReader) Call(_ context.Context, name string, args map[string]any, out any) error {
	if name != "issue_list" || args["limit"] != 1 || out != nil {
		return fmt.Errorf("unexpected call as assignee: %s", name)
	}
	r.reads++
	return r.err
}

func (r *scionAssigneeReader) Close() error {
	r.closed++
	return nil
}

func TestScionCoordinatorReassignsIssueToRenewedAgentIdentity(t *testing.T) {
	h := newAppTaskTestHandler(t)
	ctx := t.Context()
	room, err := h.im.CreateRoom(im.CreateRoomRequest{
		Type: apitypes.RoomTypeScion, CreatorID: "admin", Title: "Reassignment", ScionRepository: "alice/demo",
		MemberIDs: []string{"manager", "dev"}, CoordinatorID: "manager",
	})
	if err != nil {
		t.Fatal(err)
	}
	resource, err := h.apps.Create(ctx, "", apps.CreateRequest{AppID: "scion", Kind: apps.KindCLI})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.apps.SaveScionAccountCredential(resource.InstallationID, &apps.ScionAccountCredential{Subject: "alice", Token: "scn_pat_fixture"}); err != nil {
		t.Fatal(err)
	}
	expiry := time.Now().Add(time.Hour)
	devID := h.scionRoomAgentID("dev")
	for _, identity := range []apps.ScionRoomIdentity{
		{AgentID: h.scionRoomAgentID("manager"), Repository: room.ScionRepository, Subject: "agent:coordinator", Owner: "alice", Token: "coordinator-fixture", ExpiresAt: expiry},
		{AgentID: devID, Repository: room.ScionRepository, Subject: "agent:old-subject", Owner: "alice", Token: "expired-fixture", ExpiresAt: time.Now().Add(-time.Hour)},
	} {
		if err := h.apps.SaveScionRoomIdentity(resource.InstallationID, identity); err != nil {
			t.Fatal(err)
		}
	}
	issued := 0
	h.scionRooms.dialIdentity = func() (scionRoomRPC, error) {
		return scionRoomRPCFake{scionRPCFake{invoke: func(_ context.Context, method string, input []byte) []byte {
			switch method {
			case "/scion.v1.AuthService/ExchangeToken":
				reply := scionProtoString(scionProtoString(nil, 1, "fixture-access"), 3, "alice")
				return protowire.AppendVarint(protowire.AppendTag(reply, 2, protowire.VarintType), uint64(expiry.UnixMilli()))
			case "/scion.v1.RepoService/GetRepo":
				return scionProtoString(nil, 1, string(scionProtoString(nil, 1, "user/alice/demo")))
			case "/scion.v1.AdminService/CreateAgentIdentity":
				if scionProtoField(input, 1) != devID {
					t.Fatal("renewed the wrong room Agent")
				}
				issued++
				info := scionProtoString(scionProtoString(nil, 1, "agent:new-subject"), 3, "alice")
				info = protowire.AppendVarint(protowire.AppendTag(info, 5, protowire.VarintType), uint64(expiry.UnixMilli()))
				return scionProtoString(scionProtoString(nil, 1, string(info)), 2, "renewed-fixture")
			default:
				t.Fatalf("unexpected RPC %s", method)
				return nil
			}
		}}}, nil
	}
	repo := &testScion{nativeClaims: true, branches: map[string]string{"trunk": strings.Repeat("a", 66)}, deps: map[int][]int{}, issues: map[int]scionIssue{
		14: {Number: 14, State: "open", Lane: "ready", Assignees: []string{"agent:old-subject"}},
	}}
	reader := &scionAssigneeReader{err: fmt.Errorf("Hub unavailable")}
	usedRenewedToken := false
	h.scionRooms.agentConnect = func(_ context.Context, name, token string) (scionClient, error) {
		if name != room.ScionRepository || token != "coordinator-fixture" && token != "renewed-fixture" {
			t.Fatal("used an unexpected repository credential")
		}
		if token == "renewed-fixture" {
			if reader != nil {
				return reader, nil
			}
			usedRenewedToken = true
		}
		return repo, nil
	}
	assign := scionWorkInput{Operation: "assign", Number: 14, OwnerID: "dev"}
	if _, err := h.scionConversation(ctx, room.ID, "manager", assign, false); err == nil || !strings.Contains(err.Error(), "assignee") ||
		repo.issues[14].Assignees[0] != "agent:old-subject" || reader.closed != 1 {
		t.Fatalf("failed Hub read should preserve the original assignee: %v", err)
	}
	reader.err = nil
	for range 2 {
		value, err := h.scionConversation(ctx, room.ID, "manager", assign, false)
		if err != nil {
			t.Fatal(err)
		}
		if issue := value.(scionIssue); len(issue.Assignees) != 1 || issue.Assignees[0] != "agent:new-subject" {
			t.Fatalf("the repository retained the stale assignee: %+v", issue.Assignees)
		}
	}
	if reader.reads != 2 || reader.closed != 2 {
		t.Fatal("expected one Hub read per new assignment and none for the unchanged assignee")
	}
	create := scionWorkInput{Operation: "create", Title: "Open work"}
	if _, err := h.scionConversation(ctx, room.ID, "manager", create, false); err != nil || reader.reads != 2 {
		t.Fatalf("unassigned creation should skip the assignee session: %v", err)
	}
	create.Title, create.OwnerID = "Reserved work", "dev"
	if _, err := h.scionConversation(ctx, room.ID, "manager", create, false); err != nil || reader.reads != 3 || reader.closed != 3 {
		t.Fatalf("assigned creation should check the target profile: %v", err)
	}
	reader = nil
	if _, err := h.scionConversation(ctx, room.ID, "dev", scionWorkInput{Operation: "claim", Number: 14}, false); err != nil {
		t.Fatal(err)
	}
	if issued != 1 || !usedRenewedToken || repo.claims != 1 {
		t.Fatal("the original issue was not claimed with exactly one renewed Agent identity")
	}
}

func TestScionRoomIdentityRespectsServerLimits(t *testing.T) {
	for _, test := range []struct {
		name       string
		errors     []codes.Code
		wantAction string
		wantTTL    time.Duration
	}{
		{"duration limit", []codes.Code{codes.InvalidArgument}, "land", 30 * 24 * time.Hour},
		{"permission limit", []codes.Code{codes.PermissionDenied}, "write", scionRoomIdentityTTL},
		{"read only", []codes.Code{codes.PermissionDenied, codes.PermissionDenied}, "read", scionRoomIdentityTTL},
		{"read only with duration limit", []codes.Code{codes.PermissionDenied, codes.PermissionDenied, codes.InvalidArgument}, "read", 30 * 24 * time.Hour},
		{"both limits", []codes.Code{codes.InvalidArgument, codes.PermissionDenied, codes.InvalidArgument}, "write", 30 * 24 * time.Hour},
	} {
		t.Run(test.name, func(t *testing.T) {
			attempt := 0
			expiry := time.Now().Add(test.wantTTL).Truncate(time.Millisecond)
			conn := scionRPCFake{fail: func(method string) error {
				if method != "/scion.v1.AdminService/CreateAgentIdentity" {
					t.Fatalf("unexpected method %s", method)
				}
				if attempt >= len(test.errors) {
					return nil
				}
				code := test.errors[attempt]
				attempt++
				return status.Error(code, "server limit")
			}, invoke: func(_ context.Context, _ string, input []byte) []byte {
				scope := []byte(scionProtoField(input, 2))
				if scionProtoField(scope, 1) != "user/alice/demo" || scionProtoField(scope, 2) != test.wantAction ||
					scionProtoNumber(input, 3) != uint64(test.wantTTL/time.Second) {
					t.Fatal("incorrect scope or TTL after server refusal")
				}
				info := scionProtoString(scionProtoString(nil, 1, "agent:dev"), 3, "alice")
				info = protowire.AppendVarint(protowire.AppendTag(info, 5, protowire.VarintType), uint64(expiry.UnixMilli()))
				return scionProtoString(scionProtoString(nil, 1, string(info)), 2, "fixture")
			}}
			issuer := scionRoomIssuer{conn: conn, owner: "alice", repo: "alice/demo", scopeRepo: "user/alice/demo"}
			id, err := issuer.issue(t.Context(), "dev")
			if err != nil || id.MaxAction != test.wantAction || !id.ExpiresAt.Equal(expiry) {
				t.Fatal("did not retain the issued grant", err)
			}
		})
	}
}

func TestScionRoomIdentityStopsOnFailure(t *testing.T) {
	for _, tc := range []struct {
		code codes.Code
		want int
	}{
		{codes.PermissionDenied, 3},
		{codes.Unauthenticated, 1},
		{codes.Unavailable, 1},
		{codes.DeadlineExceeded, 1},
	} {
		t.Run(tc.code.String(), func(t *testing.T) {
			calls := 0
			conn := scionRPCFake{fail: func(string) error {
				calls++
				return status.Error(tc.code, "refused")
			}}
			issuer := scionRoomIssuer{conn: conn, owner: "alice", repo: "org/demo", scopeRepo: "org/demo"}
			id, err := issuer.issue(t.Context(), "dev")
			if status.Code(err) != tc.code || id.Token != "" || calls != tc.want {
				t.Fatalf("got %v after %d calls, want %v after %d", err, calls, tc.code, tc.want)
			}
		})
	}
}

func TestScionRoomIdentityRequiresConnectedAccount(t *testing.T) {
	h := newAppTaskTestHandler(t)
	resource, err := h.apps.Create(t.Context(), "", apps.CreateRequest{AppID: "scion", Kind: apps.KindCLI})
	if err != nil {
		t.Fatal(err)
	}
	h.scionRooms.dialIdentity = func() (scionRoomRPC, error) {
		return scionRoomRPCFake{scionRPCFake{fail: func(method string) error {
			if method != "/scion.v1.AuthService/ExchangeToken" {
				t.Fatalf("unexpected method %s", method)
			}
			return status.Error(codes.Unauthenticated, "private-details")
		}}}, nil
	}
	routes := h.Routes()
	for _, account := range []*apps.ScionAccountCredential{nil, {Subject: "alice", Token: "expired-fixture"}} {
		if err := h.apps.SaveScionAccountCredential(resource.InstallationID, account); err != nil {
			t.Fatal(err)
		}
		body := `{"title":"Inspect","is_direct":true,"member_ids":["dev"],"scion_repository":"org/demo"}`
		w := httptest.NewRecorder()
		routes.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/rooms", strings.NewReader(body)))
		if w.Code != http.StatusUnauthorized || !strings.Contains(w.Body.String(), "scion_account_required") ||
			strings.Contains(w.Body.String(), "private-details") {
			t.Fatalf("expected a safe reconnect prompt, got %d %s", w.Code, w.Body.String())
		}
	}
}

func TestScionReadOnlyRoomCanInspectButNotModifyRepository(t *testing.T) {
	h := newAppTaskTestHandler(t)
	ctx := t.Context()
	resource, err := h.apps.Create(ctx, "", apps.CreateRequest{AppID: "scion", Kind: apps.KindCLI})
	if err != nil {
		t.Fatal(err)
	}
	account := apps.ScionAccountCredential{Token: "scn_pat_fixture", Subject: "alice"}
	if err := h.apps.SaveScionAccountCredential(resource.InstallationID, &account); err != nil {
		t.Fatal(err)
	}
	expiry := uint64(time.Now().Add(time.Hour).UnixMilli())
	attempts := 0
	h.scionRooms.dialIdentity = func() (scionRoomRPC, error) {
		return scionRoomRPCFake{scionRPCFake{
			fail: func(method string) error {
				if method != "/scion.v1.AdminService/CreateAgentIdentity" {
					return nil
				}
				attempts++
				if attempts <= 2 {
					return status.Error(codes.PermissionDenied, "read-only repository")
				}
				return nil
			},
			invoke: func(_ context.Context, method string, input []byte) []byte {
				switch method {
				case "/scion.v1.AuthService/ExchangeToken":
					reply := scionProtoString(scionProtoString(nil, 1, "fixture-access"), 3, "alice")
					return protowire.AppendVarint(protowire.AppendTag(reply, 2, protowire.VarintType), expiry)
				case "/scion.v1.RepoService/GetRepo":
					return scionProtoString(nil, 1, string(scionProtoString(nil, 1, "org/demo")))
				case "/scion.v1.AdminService/CreateAgentIdentity":
					scope := []byte(scionProtoField(input, 2))
					if scionProtoField(scope, 1) != "org/demo" || scionProtoField(scope, 2) != "read" {
						t.Fatal("expected a read grant scoped to the selected repository")
					}
					agentID := scionProtoField(input, 1)
					info := scionProtoString(scionProtoString(nil, 1, "agent:"+agentID), 3, "alice")
					info = protowire.AppendVarint(protowire.AppendTag(info, 5, protowire.VarintType), expiry)
					return scionProtoString(scionProtoString(nil, 1, string(info)), 2, "reader-"+agentID)
				default:
					t.Fatalf("unexpected RPC %s", method)
					return nil
				}
			},
		}}, nil
	}
	body := `{"title":"Inspect the repository","type":"scion","member_ids":["manager","dev"],"coordinator_id":"manager","scion_repository":"org/demo"}`
	w := httptest.NewRecorder()
	h.Routes().ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/rooms", strings.NewReader(body)))
	var room apitypes.Room
	if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &room) != nil || strings.Contains(w.Body.String(), "reader-") {
		t.Fatalf("create room: %d %s", w.Code, w.Body.String())
	}
	revision := strings.Repeat("a", 64)
	repo := &testScion{
		branches: map[string]string{"trunk": revision},
		files:    map[string]string{revision + "/a.md": "hello"},
		issues:   map[int]scionIssue{}, deps: map[int][]int{},
	}
	for _, actor := range []string{"manager", "dev"} {
		h.scionRooms.agentConnect = func(_ context.Context, name, token string) (scionClient, error) {
			if name != "org/demo" || token != "reader-"+h.scionRoomAgentID(actor) {
				t.Fatal("expected the member's delegated read credential")
			}
			return repo, nil
		}
		for _, input := range []scionWorkInput{{Operation: "repository"}, {Operation: "list"}, {Operation: "read", Path: "a.md"}, {Operation: "issues"}} {
			if _, err := h.scionConversation(ctx, room.ID, actor, input, true); err != nil {
				t.Fatalf("%s could not %s: %v", actor, input.Operation, err)
			}
		}
		if actor == "manager" {
			_, err := h.scionConversation(ctx, room.ID, actor, scionWorkInput{Operation: "create", Title: "Write"}, false)
			if err == nil || !strings.Contains(err.Error(), "read-only") || len(repo.issues) != 0 {
				t.Fatalf("read-only grant must block issue creation: %v", err)
			}
		}
	}
	if attempts != 4 || len(h.apps.ScionRoomIdentities(resource.InstallationID)) != 2 {
		t.Fatal("expected both members to reuse their read grants without repeating denied scopes")
	}
}

func TestScionRoomReusesDelegatedIdentitiesAfterRemovalAndReconnect(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "apps.json")
	service, err := apps.NewService(path, apps.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	resource, err := service.Create(ctx, "", apps.CreateRequest{AppID: "scion", Kind: apps.KindCLI})
	if err != nil {
		t.Fatal(err)
	}
	account := apps.ScionAccountCredential{Token: "scn_pat_human_fixture", Subject: "alice", ID: "pat"}
	if err := service.SaveScionAccountCredential(resource.InstallationID, &account); err != nil {
		t.Fatal(err)
	}
	messages := im.NewService()
	for _, id := range []string{"dev", "qa"} {
		if _, _, err := messages.EnsureAgentUser(im.EnsureAgentUserRequest{ID: id, Name: "Editable-" + id, Role: "worker"}); err != nil {
			t.Fatal(err)
		}
	}
	h := &Handler{im: messages, apps: service}
	issued := map[string]string{}
	accountRevoked := false
	expiry := uint64(time.Now().Add(time.Hour).UnixMilli())
	conn := scionRoomRPCFake{scionRPCFake{invoke: func(ctx context.Context, method string, input []byte) []byte {
		t.Helper()
		md, _ := metadata.FromOutgoingContext(ctx)
		if method != "/scion.v1.AuthService/ExchangeToken" && strings.Join(md.Get("authorization"), "") != "Bearer fixture-access" {
			t.Fatalf("%s did not use the validated grant owner", method)
		}
		switch method {
		case "/scion.v1.AuthService/ExchangeToken":
			if scionProtoField(input, 1) != account.Token {
				t.Fatal("wrong account used to authorize")
			}
			reply := scionProtoString(scionProtoString(nil, 1, "fixture-access"), 3, "alice")
			return protowire.AppendVarint(protowire.AppendTag(reply, 2, protowire.VarintType), expiry)
		case "/scion.v1.RepoService/GetRepo":
			if scionProtoField(input, 1) != "alice/demo" {
				t.Fatal("known repository aliases should reuse the existing grant")
			}
			return scionProtoString(nil, 1, string(scionProtoString(nil, 1, "user/alice/demo")))
		case "/scion.v1.AdminService/CreateAgentIdentity":
			id := scionProtoField(input, 1)
			scope := []byte(scionProtoField(input, 2))
			if issued[id] != "" || strings.Contains(id, "Editable") || id == "" ||
				scionProtoField(scope, 1) != "user/alice/demo" || scionProtoField(scope, 2) != "land" ||
				scionProtoNumber(input, 3) != uint64(scionRoomIdentityTTL/time.Second) {
				t.Fatal("wrong identity label, scope, TTL or duplicate creation")
			}
			subject := "agent:" + id
			token := "fixture-token-" + id
			issued[id] = token
			info := scionProtoString(scionProtoString(nil, 1, subject), 3, "alice")
			info = protowire.AppendVarint(protowire.AppendTag(info, 5, protowire.VarintType), expiry)
			return scionProtoString(scionProtoString(nil, 1, string(info)), 2, token)
		case "/scion.v1.AdminService/RevokeToken":
			if scionProtoField(input, 1) != account.ID {
				t.Fatal("disconnect should revoke only the account credential")
			}
			accountRevoked = true
			return nil
		default:
			t.Fatalf("unexpected RPC %s", method)
			return nil
		}
	}}}
	h.scionRooms.dialIdentity = func() (scionRoomRPC, error) { return conn, nil }
	routes := h.Routes()
	call := func(method, route, data string, want int) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, "/api/v1/rooms"+route, strings.NewReader(data))
		req.Header.Set("Content-Type", "application/json")
		routes.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %s: %d %s", method, route, w.Code, w.Body.String())
		}
		if strings.Contains(w.Body.String(), "fixture-token") {
			t.Fatal("room API exposed a credential")
		}
		return w
	}
	create := func(repository string) apitypes.Room {
		t.Helper()
		w := call(http.MethodPost, "", fmt.Sprintf(`{"title":"Collaboration","type":"scion","member_ids":["dev","qa"],"scion_repository":%q}`, repository), 201)
		var room apitypes.Room
		if err := json.Unmarshal(w.Body.Bytes(), &room); err != nil {
			t.Fatal(err)
		}
		return room
	}
	devID := h.scionRoomAgentID("dev")
	call(http.MethodPost, "", `{"title":"Direct","is_direct":true,"member_ids":["dev","qa"],"scion_repository":"alice/demo"}`, 400)
	if len(issued) != 0 {
		t.Fatal("invalid direct room must not provision identities")
	}
	w := call(http.MethodPost, "", `{"title":"Direct","is_direct":true,"member_ids":["dev"],"scion_repository":"alice/demo"}`, 201)
	var direct apitypes.Room
	if err := json.Unmarshal(w.Body.Bytes(), &direct); err != nil || !direct.IsDirect || len(issued) != 1 || issued[devID] == "" {
		t.Fatal("a direct workspace must provision the selected Agent's repository identity")
	}
	checkDirect := func(connected bool) {
		t.Helper()
		turn, err := h.roomExecutionContext(roomtask.TurnContextRequest{RoomID: direct.ID, ParticipantID: "dev"})
		if err != nil || turn.Role != roomtask.TurnRoleDirect || turn.ScionWorkspace != connected ||
			strings.Contains(turn.ScopeJSON, `"scion_repository":"alice/demo"`) != connected {
			t.Fatalf("direct workspace context does not reflect connected=%v: %v", connected, err)
		}
		if strings.Contains(turn.ScopeJSON, account.Token) || strings.Contains(turn.ScopeJSON, issued[devID]) {
			t.Fatal("credential leaked into direct context")
		}
	}
	checkDirect(true)
	call(http.MethodPost, "/"+direct.ID+"/members", fmt.Sprintf(`{"inviter_id":%q,"user_ids":["qa"]}`, messages.CurrentUserID()), 400)
	if len(issued) != 1 {
		t.Fatal("adding members to a direct chat must not provision identities")
	}
	// A conversation saved before direct chats provisioned Agents has no grant yet.
	existing, err := messages.CreateRoom(im.CreateRoomRequest{
		Title: "Existing", CreatorID: messages.CurrentUserID(), MemberIDs: []string{"qa"},
		IsDirect: true, ScionRepository: "alice/demo",
	})
	if err != nil {
		t.Fatal(err)
	}
	repo := &testScion{branches: map[string]string{"trunk": strings.Repeat("a", 64)}, issues: map[int]scionIssue{}}
	qaID := h.scionRoomAgentID("qa")
	h.scionRooms.agentConnect = func(_ context.Context, repoName, token string) (scionClient, error) {
		if repoName != existing.ScionRepository || token == "" || token != issued[qaID] {
			t.Fatal("existing direct chat did not use the newly issued Agent token")
		}
		return repo, nil
	}
	if _, err := h.scionConversation(ctx, existing.ID, "qa", scionWorkInput{Operation: "repository"}, true); err != nil || issued[qaID] == "" {
		t.Fatalf("expected the first inspection to provision an existing direct chat: %v", err)
	}
	room, other := create("alice/demo"), create("user/alice/demo")
	if len(issued) != 2 {
		t.Fatal("expected exactly one identity per Agent for the repository")
	}
	h.svc = appTaskTestRecords{records: map[string]agent.Agent{devID: {ID: devID, Name: "Renamed Dev"}}}
	issue := scionIssue{Author: "agent:" + devID}
	issue.addActorNames(h.scionRoomActorNames(ctx, other))
	h.svc = nil
	if issue.ActorNames[issue.Author] != "Renamed Dev" || issue.Author != "agent:"+devID {
		t.Fatal("expected the current local name without rewriting the Scion subject")
	}
	h.scionRooms.agentConnect = func(_ context.Context, repoName, token string) (scionClient, error) {
		if repoName != room.ScionRepository || token != issued[devID] || token == account.Token {
			t.Fatal("Agent's MCP call did not use its own token")
		}
		return repo, nil
	}
	result, err := h.scionConversation(ctx, direct.ID, "dev", scionWorkInput{Operation: "repository"}, true)
	info, ok := result.(map[string]string)
	if err != nil || !ok || info["repository"] != "alice/demo" || info["url"] != scionOrigin+"/alice/demo" || info["default_branch"] != "trunk" {
		t.Fatalf("direct repository inspection failed: %v", err)
	}
	if _, err := h.scionConversation(ctx, direct.ID, "qa", scionWorkInput{Operation: "repository"}, true); err == nil {
		t.Fatal("an identity for the same repository does not confer direct-chat membership")
	}
	if _, err := h.scionConversation(ctx, room.ID, "dev", scionWorkInput{Operation: "issues", Scope: "repository"}, true); err != nil {
		t.Fatal(err)
	}
	if _, err := h.scionConversation(ctx, room.ID, messages.CurrentUserID(), scionWorkInput{Operation: "issues"}, true); err == nil {
		t.Fatal("user was permitted to use an Agent token")
	}
	call(http.MethodDelete, "/"+other.ID, "", 204)
	call(http.MethodDelete, "/"+room.ID+"/members/"+messages.ResolveUserID("qa"), fmt.Sprintf(`{"inviter_id":%q}`, messages.CurrentUserID()), 200)
	call(http.MethodPost, "/"+room.ID+"/members", fmt.Sprintf(`{"inviter_id":%q,"user_ids":["qa"]}`, messages.CurrentUserID()), 200)
	call(http.MethodDelete, "/"+room.ID, "", 204)
	room = create("alice/demo")
	if err := h.disconnectScionCredentials(ctx, conn, resource.InstallationID, account); err != nil || !accountRevoked {
		t.Fatalf("failed to disconnect the account: %v", err)
	}
	if err := service.SaveScionAccountCredential(resource.InstallationID, nil); err != nil {
		t.Fatal(err)
	}
	checkDirect(false)
	if _, err := h.scionConversation(ctx, direct.ID, "dev", scionWorkInput{Operation: "repository"}, true); err == nil {
		t.Fatal("a disconnected direct chat retained repository access")
	}
	if _, err := h.scionConversation(ctx, room.ID, "dev", scionWorkInput{Operation: "issues"}, true); err == nil {
		t.Fatal("used a retained identity while the account was disconnected")
	}
	reopened, err := apps.NewService(path, apps.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	identities := reopened.ScionRoomIdentities(resource.InstallationID)
	if len(identities) != 2 {
		t.Fatalf("expected two retained identities, got %d", len(identities))
	}
	for _, identity := range identities {
		if identity.Token != issued[identity.AgentID] || identity.Revoked || identity.Subject != "agent:"+identity.AgentID {
			t.Fatal("room removal or disconnect did not retain the original binding")
		}
	}
	h.apps = reopened
	account.Token = "scn_pat_human_reconnected_fixture"
	if err := reopened.SaveScionAccountCredential(resource.InstallationID, &account); err != nil {
		t.Fatal(err)
	}
	checkDirect(true)
	room = create("alice/demo")
	if _, err := h.scionConversation(ctx, room.ID, "dev", scionWorkInput{Operation: "issues"}, true); err != nil {
		t.Fatal(err)
	}
	// A connected account can renew a single expired binding without reauthorizing the room.
	for _, id := range reopened.ScionRoomIdentities(resource.InstallationID) {
		if id.AgentID != devID {
			continue
		}
		id.ExpiresAt = time.Now().Add(-time.Minute)
		if err := reopened.SaveScionRoomIdentity(resource.InstallationID, id); err != nil {
			t.Fatal(err)
		}
	}
	delete(issued, devID)
	if _, err := h.scionConversation(ctx, room.ID, "dev", scionWorkInput{Operation: "issues"}, true); err != nil || issued[devID] == "" {
		t.Fatalf("expired binding was not renewed: %v", err)
	}
}
