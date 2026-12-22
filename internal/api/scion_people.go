package api

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protowire"
)

const scionPeopleLimit = 20

type scionProfile struct {
	Subject     string `json:"subject"`
	DisplayName string `json:"display_name"`
}

type scionPeopleResult struct {
	Profiles  []scionProfile `json:"profiles"`
	Truncated bool           `json:"truncated"`
}

func (h *Handler) registerScionPeopleTool(agentID string) {
	h.addAppPlatformTool(agentID, "room_scion_people",
		"Resolve people for Scion issue assignees and mentions in the current repository context. Supply subject for an exact account, or query to search account and display-name prefixes. Returns verified subjects, including colleagues outside this room. Names can be ambiguous; ask the user to choose when needed. A directory match does not grant repository access. For 'me', use room-scope.scion_account only when its participant_id matches current-turn.sender.id; never use the Agent's own identity or assume another sender is the connected account. Use native issue_update for human assignees; room_scion_work assign is only for room Agents.",
		platformTextFields("room_id", "query", "subject"), nil, true,
		func(ctx context.Context, _ *mcp.CallToolRequest, args map[string]any) (any, error) {
			return h.scionPeople(ctx, agentID, platformText(args, "room_id"), platformText(args, "query"), platformText(args, "subject"))
		})
}

func (h *Handler) scionPeople(ctx context.Context, agentID, roomID, query, subject string) (scionPeopleResult, error) {
	out := scionPeopleResult{Profiles: []scionProfile{}}
	query, subject = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(query), "@")), strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(subject), "@"))
	if (query == "") == (subject == "") || len(query) > 256 || len(subject) > 256 {
		return out, errors.New("provide either a specific query or an exact Scion subject")
	}
	room, err := h.scionConversationRoom(roomID, h.agentPlatformParticipant(agentID), true)
	if err != nil {
		return out, err
	}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	identity, err := h.scionRoomAgentIdentity(ctx, room, h.agentPlatformParticipant(agentID))
	if err != nil {
		return out, err
	}
	conn, err := h.dialScionRoomIdentity()
	if err != nil {
		return out, errors.New("Scion people lookup unavailable")
	}
	defer conn.Close()
	// Directory access uses the same delegated Agent as repository calls.
	// Neither lookup failures nor read-only grants fall back to user credentials.
	access, _, err := exchangeScionAccount(ctx, conn, identity.Token, identity.Subject)
	if err != nil {
		return out, scionCallError("people lookup", nil, err)
	}
	ctx = metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+access)
	method := "/scion.hub.v1.ProfileService/GetProfile"
	input := scionProtoString(nil, 1, subject)
	if query != "" {
		method = "/scion.hub.v1.ProfileService/SearchProfiles"
		input = scionProtoString(nil, 1, query)
		input = protowire.AppendVarint(protowire.AppendTag(input, 2, protowire.VarintType), scionPeopleLimit+1)
	}
	data, err := scionRPC(ctx, conn, method, input)
	if err != nil {
		if status.Code(err) == codes.NotFound {
			return out, errors.New("Scion account not found; ask for the correct subject or search by name")
		}
		if status.Code(err) == codes.Unimplemented {
			return out, errors.New("this Scion server does not support people lookup; ask for the exact Scion account instead of guessing")
		}
		return out, scionCallError("people lookup", nil, err)
	}
	for _, raw := range scionRepeatedStrings(data, 1) {
		profile := scionProfile{Subject: scionProtoField([]byte(raw), 1), DisplayName: scionProtoField([]byte(raw), 2)}
		if profile.Subject == "" || subject != "" && profile.Subject != subject {
			return out, errors.New("Scion returned an invalid profile; do not infer an assignee")
		}
		out.Profiles = append(out.Profiles, profile)
	}
	if subject != "" && len(out.Profiles) != 1 {
		return out, errors.New("Scion did not confirm this account; ask for a valid subject")
	}
	if len(out.Profiles) > scionPeopleLimit {
		out.Profiles, out.Truncated = out.Profiles[:scionPeopleLimit], true
	}
	return out, nil
}
