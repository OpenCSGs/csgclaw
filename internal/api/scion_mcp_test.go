package api

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/apps"
	"csgclaw/internal/im"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestScionMCPNativeTools(t *testing.T) {
	for _, direct := range []bool{false, true} {
		t.Run(fmt.Sprintf("direct=%v", direct), func(t *testing.T) { testScionMCPNativeTools(t, direct) })
	}
}

func testScionMCPNativeTools(t *testing.T, direct bool) {
	h := newAppTaskTestHandler(t)
	ctx := t.Context()
	const agentID = "agent-dev"
	req := im.CreateRoomRequest{
		Type: apitypes.RoomTypeScion, CreatorID: "admin", Title: "MCP", ScionRepository: "alice/demo",
		MemberIDs: []string{"manager", "dev"}, CoordinatorID: "manager",
	}
	if direct {
		req.Type, req.IsDirect, req.TaskSession = apitypes.RoomTypeFree, true, true
		req.MemberIDs, req.CoordinatorID = []string{"dev"}, ""
	}
	room, err := h.im.CreateRoom(req)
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
	grant := func(action string) {
		t.Helper()
		if err := h.apps.SaveScionRoomIdentity(resource.InstallationID, apps.ScionRoomIdentity{
			AgentID: h.scionRoomAgentID("dev"), Owner: "alice", Repository: room.ScionRepository,
			Token: "dev-fixture", Subject: "agent:dev", MaxAction: action, ExpiresAt: time.Now().Add(time.Hour),
		}); err != nil {
			t.Fatal(err)
		}
	}
	grant("land")

	// Deliberately small pages, and tools unknown to CSGClaw.
	server := mcp.NewServer(&mcp.Implementation{Name: "scion", Version: "1"}, &mcp.ServerOptions{PageSize: 3})
	assignees := []string{}
	var ignoreWrite, failRead, denyWrite bool
	var writes, reads int
	add := func(name string, read bool) {
		server.AddTool(&mcp.Tool{Name: name, Description: "Native operation", Annotations: &mcp.ToolAnnotations{ReadOnlyHint: read},
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{"files": map[string]any{"type": "array"}}},
		}, func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			if name == "failure" {
				return platformToolFailure(fmt.Errorf("permission_denied dev-fixture")), nil
			}
			if name == "issue_comment" || name == "review_comment" {
				return &mcp.CallToolResult{StructuredContent: map[string]any{"id": 21, "body": "checked"}}, nil
			}
			if name == "issue_update" || name == "issue_get" {
				var args struct {
					Number    int64
					Assignees []string
				}
				if err := json.Unmarshal(req.Params.Arguments, &args); err != nil || args.Number != 9007199254740993 {
					t.Fatalf("lost issue number precision: %s", req.Params.Arguments)
				}
				if name == "issue_update" {
					if denyWrite {
						return platformToolFailure(fmt.Errorf("permission_denied dev-fixture")), nil
					}
					writes++
					if !ignoreWrite {
						assignees = args.Assignees
					}
				} else {
					reads++
					if failRead {
						return platformToolFailure(fmt.Errorf("dev-fixture unavailable")), nil
					}
				}
				people := slices.Clone(assignees)
				slices.Reverse(people) // Scion may return a different order.
				return &mcp.CallToolResult{StructuredContent: map[string]any{"assignees": people}}, nil
			}
			if name == "commit" {
				var args struct {
					Files []struct {
						ID      int64
						Content string
					}
				}
				if err := json.Unmarshal(req.Params.Arguments, &args); err != nil || len(args.Files) != 1 || args.Files[0].ID != 9007199254740993 || args.Files[0].Content != "首页" {
					t.Errorf("changed native arguments: %s", req.Params.Arguments)
				}
			}
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: name}}, StructuredContent: map[string]any{"tool": name}}, nil
		})
	}
	add("commit", false)
	add("failure", false)
	add("issue_update", false)
	add("issue_get", true)
	add("issue_comment", false)
	add("review_comment", false)
	for i := range 12 {
		add(fmt.Sprintf("new_read_%02d", i), true)
	}
	h.scionRooms.agentConnect = func(ctx context.Context, repo, token string) (scionClient, error) {
		if repo != room.ScionRepository || token != "dev-fixture" {
			t.Fatal("incorrect repository or fallback to user credentials")
		}
		st, ct := mcp.NewInMemoryTransports()
		if _, err := server.Connect(ctx, st, nil); err != nil {
			return nil, err
		}
		client, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, ct, nil)
		if err != nil {
			return nil, err
		}
		return scionSession{client}, nil
	}
	run := func(in scionMCPRequest) any {
		t.Helper()
		got, err := h.scionMCP(ctx, agentID, room.ID, in)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := run(scionMCPRequest{}).([]string); len(got) != 18 || !slices.IsSorted(got) {
		t.Fatal(got)
	}
	if got := run(scionMCPRequest{query: "NEW_READ"}).([]string); len(got) != 12 {
		t.Fatal(got)
	}
	if got := run(scionMCPRequest{name: "new_read_11"}).(*mcp.Tool); got.InputSchema == nil || !got.Annotations.ReadOnlyHint {
		t.Fatal(got)
	}
	commit := scionMCPRequest{name: "commit", arguments: json.RawMessage(`{"files":[{"id":9007199254740993,"content":"首页"}]}`)}
	result := run(commit).(*mcp.CallToolResult)
	if result.Content[0].(*mcp.TextContent).Text != "commit" || result.StructuredContent.(map[string]any)["tool"] != "commit" {
		t.Fatal(result)
	}
	for _, name := range []string{"issue_comment", "review_comment"} {
		run(scionMCPRequest{name: name, arguments: json.RawMessage(`{"number":7,"body":"checked"}`)})
	}
	updated, _ := h.im.Room(room.ID)
	if len(updated.Messages) != len(room.Messages)+2 {
		t.Fatal("expected a separate event for each native comment")
	}
	for i, key := range []string{im.ScionIssueCommentEventKey, im.ScionReviewCommentEventKey} {
		event := updated.Messages[len(room.Messages)+i]
		if event.Event == nil || event.Event.Key != key || event.Metadata[im.ScionCommentIDKey] != "21" || event.RoomSequence != 0 {
			t.Fatalf("unexpected native comment event: %+v", event)
		}
	}
	// Human colleagues need not be room members. Replacement, addition,
	// removal and clearing all preserve the exact list sent to Scion.
	for _, people := range [][]string{{"alice"}, {"bob"}, {"bob", "carol"}, {"carol"}, {}} {
		raw, _ := json.Marshal(map[string]any{"number": int64(9007199254740993), "assignees": people})
		run(scionMCPRequest{name: "issue_update", arguments: raw})
		if !slices.Equal(assignees, people) || reads != writes {
			t.Fatalf("unverified assignment: people=%v, reads=%d writes=%d", assignees, reads, writes)
		}
	}
	update := scionMCPRequest{name: "issue_update", arguments: json.RawMessage(`{"number":9007199254740993,"assignees":["bob"]}`)}
	for _, failedRead := range []bool{false, true} {
		ignoreWrite, failRead = !failedRead, failedRead
		before := writes
		if _, err := h.scionMCP(ctx, agentID, room.ID, update); err == nil || !strings.Contains(err.Error(), "not confirmed") || strings.Contains(err.Error(), "dev-fixture") || writes != before+1 {
			t.Fatalf("unconfirmed write was accepted or retried: %v, writes=%d", err, writes-before)
		}
	}
	ignoreWrite, failRead = false, false
	denyWrite = true
	beforeWrites, beforeReads := writes, reads
	if _, err := h.scionMCP(ctx, agentID, room.ID, update); err == nil || !strings.Contains(err.Error(), "permissions") || strings.Contains(err.Error(), "dev-fixture") || writes != beforeWrites || reads != beforeReads {
		t.Fatal("permission denial was retried, bypassed or leaked", err)
	}
	denyWrite = false
	if _, err := h.scionMCP(ctx, agentID, room.ID, scionMCPRequest{name: "failure", arguments: json.RawMessage("{}")}); err == nil || strings.Contains(err.Error(), "dev-fixture") {
		t.Fatalf("unfiltered error %v", err)
	}
	if _, err := h.scionMCP(ctx, agentID, room.ID, scionMCPRequest{name: "issue_update", arguments: json.RawMessage(`{"state":"closed"}`)}); err == nil {
		t.Fatal("bypassed room acceptance")
	}
	if _, err := h.scionMCP(ctx, "agent-outsider", room.ID, scionMCPRequest{}); err == nil {
		t.Fatal("outsider obtained catalog")
	}
	grant("read")
	if got := run(scionMCPRequest{}).([]string); len(got) != 13 || slices.Contains(got, "commit") {
		t.Fatal(got)
	}
	before := writes
	if _, err := h.scionMCP(ctx, agentID, room.ID, update); err == nil || writes != before {
		t.Fatal("read-only Agent changed assignees", err)
	}
	if _, err := h.scionMCP(ctx, agentID, room.ID, commit); err == nil {
		t.Fatal("stale write access")
	}
	run(scionMCPRequest{name: "new_read_11", arguments: json.RawMessage("{}")})
}

func TestScionMCPBoundConversationRequired(t *testing.T) {
	h := newAppTaskTestHandler(t)
	client := taskMCPClient(t, h, "agent-dev")
	for _, name := range []string{"room_scion_call", "room_scion_tools", "room_scion_people"} {
		if h.apps.PlatformTools("agent-dev")[name] == nil {
			t.Fatal("missing tool", name)
		}
		args := map[string]any{"room_id": "another", "name": "commit"}
		if name == "room_scion_call" {
			args["arguments"] = map[string]any{}
		}
		denyTaskTool(t, client, name, args)
		if err := h.scopeAppPlatformRoomConversation("agent-dev", name, "csgclaw-im:dev:room:current", "", args); err == nil {
			t.Fatal("allowed cross-room call", name)
		}
	}
}
