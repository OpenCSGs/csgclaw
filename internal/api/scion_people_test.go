package api

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/apps"
	"csgclaw/internal/im"
	"csgclaw/internal/roomtask"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protowire"
)

func TestScionPeopleUsesDelegatedIdentity(t *testing.T) {
	for _, direct := range []bool{false, true} {
		t.Run(fmt.Sprintf("direct=%v", direct), func(t *testing.T) {
			h := newAppTaskTestHandler(t)
			req := im.CreateRoomRequest{Title: "People", CreatorID: "admin", MemberIDs: []string{"dev"}, Type: apitypes.RoomTypeScion, ScionRepository: "alice/demo"}
			if direct {
				req.Type, req.IsDirect, req.TaskSession = apitypes.RoomTypeFree, true, true
			}
			room, err := h.im.CreateRoom(req)
			if err != nil {
				t.Fatal(err)
			}
			resource, err := h.apps.Create(t.Context(), "", apps.CreateRequest{AppID: "scion", Kind: apps.KindCLI})
			if err != nil {
				t.Fatal(err)
			}
			if err := h.apps.SaveScionAccountCredential(resource.InstallationID, &apps.ScionAccountCredential{Subject: "alice", Token: "scn_pat_human_fixture"}); err != nil {
				t.Fatal(err)
			}
			// Directory reads also work for Agents with a read-only repository grant.
			if err := h.apps.SaveScionRoomIdentity(resource.InstallationID, apps.ScionRoomIdentity{
				AgentID: h.scionRoomAgentID("dev"), Owner: "alice", Repository: room.ScionRepository,
				Token: "agent-fixture", Subject: "agent:dev", MaxAction: "read", ExpiresAt: time.Now().Add(time.Hour),
			}); err != nil {
				t.Fatal(err)
			}
			h.scionRooms.agentConnect = func(_ context.Context, repo, token string) (scionClient, error) {
				t.Fatal("directory lookup opened an unrelated MCP connection")
				return nil, fmt.Errorf("unexpected MCP connection")
			}
			var lookupErr error
			var truncated bool
			lookups := 0
			h.scionRooms.dialIdentity = func() (scionRoomRPC, error) {
				return scionRoomRPCFake{scionRPCFake{
					fail: func(method string) error {
						if strings.Contains(method, "ProfileService") {
							return lookupErr
						}
						return nil
					},
					invoke: func(ctx context.Context, method string, input []byte) []byte {
						if method == "/scion.v1.AuthService/ExchangeToken" {
							if scionProtoField(input, 1) != "agent-fixture" {
								t.Fatal("exchanged a human credential")
							}
							reply := scionProtoString(scionProtoString(nil, 1, "agent-access"), 3, "agent:dev")
							return protowire.AppendVarint(protowire.AppendTag(reply, 2, protowire.VarintType), uint64(time.Now().Add(time.Hour).UnixMilli()))
						}
						md, _ := metadata.FromOutgoingContext(ctx)
						if strings.Join(md.Get("authorization"), "") != "Bearer agent-access" {
							t.Fatal("lookup was not authenticated as the Agent")
						}
						lookups++
						profile := func(subject, name string) string {
							return string(scionProtoString(scionProtoString(scionProtoString(nil, 1, subject), 2, name), 3, "private@example.test"))
						}
						if strings.HasSuffix(method, "/GetProfile") {
							return scionProtoString(nil, 1, profile(scionProtoField(input, 1), "Colleague"))
						}
						if !strings.HasSuffix(method, "/SearchProfiles") || scionProtoNumber(input, 2) != scionPeopleLimit+1 {
							t.Fatalf("unexpected directory RPC: %s", method)
						}
						if scionProtoField(input, 1) == "Nobody" {
							return nil
						}
						// Two colleagues share a display name; never choose one here.
						reply := scionProtoString(scionProtoString(nil, 1, profile("bob", "张三")), 1, profile("carol", "张三"))
						if truncated {
							for i := 2; i <= scionPeopleLimit; i++ {
								reply = scionProtoString(reply, 1, profile(fmt.Sprint(i), "张三"))
							}
						}
						return reply
					},
				}}, nil
			}
			for _, subject := range []string{"alice", "@bob"} {
				result, err := h.scionPeople(t.Context(), "agent-dev", room.ID, "", subject)
				if err != nil || len(result.Profiles) != 1 || result.Profiles[0].Subject != strings.TrimPrefix(subject, "@") {
					t.Fatalf("exact account: %+v, %v", result, err)
				}
			}
			result, err := h.scionPeople(t.Context(), "agent-dev", room.ID, "张三", "")
			if err != nil || len(result.Profiles) != 2 || result.Profiles[0].Subject != "bob" || result.Profiles[1].Subject != "carol" || result.Truncated {
				t.Fatalf("ambiguous colleagues were lost: %+v, %v", result, err)
			}
			raw, _ := json.Marshal(result)
			if strings.Contains(string(raw), "private@example") || strings.Contains(string(raw), "fixture") {
				t.Fatal("people lookup exposed unrelated profile data or credentials")
			}
			result, err = h.scionPeople(t.Context(), "agent-dev", room.ID, "Nobody", "")
			if err != nil || len(result.Profiles) != 0 {
				t.Fatal("invented an account for an unknown colleague", result, err)
			}
			truncated = true
			result, err = h.scionPeople(t.Context(), "agent-dev", room.ID, "张", "")
			if err != nil || len(result.Profiles) != scionPeopleLimit || !result.Truncated {
				t.Fatal("directory limit was hidden", result, err)
			}
			before := lookups
			for _, args := range [][3]string{{"agent-outsider", "bob", ""}, {"agent-dev", "bob", "alice"}, {"agent-dev", "@", ""}} {
				if _, err := h.scionPeople(t.Context(), args[0], room.ID, args[1], args[2]); err == nil {
					t.Fatal("unauthorized or invalid lookup was accepted", args)
				}
			}
			if lookups != before {
				t.Fatal("invalid lookup reached the directory")
			}
			for _, code := range []codes.Code{codes.NotFound, codes.Unimplemented, codes.PermissionDenied} {
				lookupErr = status.Error(code, "agent-fixture upstream detail")
				if _, err := h.scionPeople(t.Context(), "agent-dev", room.ID, "", "bob"); err == nil || strings.Contains(err.Error(), "fixture") {
					t.Fatal("lookup failure was swallowed or leaked credentials", err)
				}
			}
			message, err := h.im.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: h.im.CurrentUserID(), Content: "Assign this to me"})
			if err != nil {
				t.Fatal(err)
			}
			var scope = map[string]any{}
			h.addSceneIdentity(scope, room, roomtask.TurnContextRequest{ParticipantID: "dev", SourceID: message.ID})
			mapping, _ := scope["scion_account"].(map[string]any)
			if mapping["participant_id"] != h.im.CurrentUserID() || mapping["subject"] != "alice" {
				t.Fatal("connected human was confused with the delegated Agent", mapping)
			}
			if direct {
				if _, err := h.scionConversation(t.Context(), room.ID, "dev", scionWorkInput{Operation: "assign", Number: 417, OwnerID: "bob"}, false); err == nil || !strings.Contains(err.Error(), "room_scion_people") || !strings.Contains(err.Error(), "issue_update") {
					t.Fatal("invalid room assignment did not explain the applicable capability", err)
				}
			}
			if err := h.apps.SaveScionAccountCredential(resource.InstallationID, nil); err != nil {
				t.Fatal(err)
			}
			h.addSceneIdentity(scope, room, roomtask.TurnContextRequest{ParticipantID: "dev"})
			if _, stale := scope["scion_account"]; stale {
				t.Fatal("disconnected human identity remained in the context")
			}
		})
	}
}
