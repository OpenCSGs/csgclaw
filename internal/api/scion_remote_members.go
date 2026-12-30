package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"

	"csgclaw/internal/apitypes"
)

func remoteMember(room apitypes.Room, id string) apitypes.ScionRemoteMember {
	for _, m := range room.ScionRemoteMembers {
		if m.ID == id {
			return m
		}
	}
	return apitypes.ScionRemoteMember{}
}

func (h *Handler) scionMemberEligible(ctx context.Context, repo, id string) (bool, error) {
	c, err := h.connectScion(ctx, apitypes.Room{ScionRepository: repo})
	if err != nil {
		return false, err
	}
	defer c.Close()
	agents, err := registryAgents(ctx, c, repo)
	return slices.ContainsFunc(agents, func(a registryAgent) bool { return a.ID == id }), err
}

// Only agents added to My agents can join a room. Repository access is
// checked separately for each invocation and issue assignment.
func (h *Handler) resolveScionRemoteMembers(ctx context.Context, requested []apitypes.ScionRemoteMember) ([]apitypes.ScionRemoteMember, error) {
	_, state, err := h.scionRegistryState(ctx)
	if err != nil {
		return nil, err
	}
	for _, member := range requested {
		if !state.Favorites[member.AgentID] {
			return nil, errors.New("add the Scion agent to My agents before inviting it")
		}
	}
	c, err := h.connectScion(ctx, apitypes.Room{})
	if err != nil {
		return nil, err
	}
	defer c.Close()
	agents, err := registryAgents(ctx, c, "")
	if err != nil {
		return nil, err
	}
	members := make([]apitypes.ScionRemoteMember, 0, len(requested))
	seen := map[string]bool{}
	for _, input := range requested {
		i := slices.IndexFunc(agents, func(a registryAgent) bool { return input.AgentID == a.ID })
		if i < 0 || seen[input.AgentID] {
			return nil, errors.New("select distinct visible Scion agents")
		}
		a := agents[i]
		seen[a.ID] = true
		name := a.DisplayName
		if name == "" {
			name = a.Name
		}
		members = append(members, apitypes.ScionRemoteMember{ID: "scion_remote:" + a.ID, AgentID: a.ID, Name: name, Creator: a.Creator})
	}
	return members, nil
}

func (h *Handler) acceptsScionRemoteMembers(room apitypes.Room) bool {
	return room.IsScion() && room.Flow == nil && !room.Archived &&
		slices.Contains(room.Members, h.im.ResolveUserID(h.im.CurrentUserID())) && h.im.IsScionAgentMember(room.ID, room.CoordinatorID)
}

func (h *Handler) scionRemoteRoom(w http.ResponseWriter, r *http.Request) (apitypes.Room, bool) {
	if h.im == nil {
		http.Error(w, "room unavailable", 404)
		return apitypes.Room{}, false
	}
	if !scionRegistryUser(w, r) {
		return apitypes.Room{}, false
	}
	room, ok := h.im.Room(pathValue(r, "id"))
	if !ok || !h.acceptsScionRemoteMembers(room) {
		http.Error(w, "active Scion room membership required", 403)
		return room, false
	}
	setNoStoreHeaders(w)
	return room, true
}

func (h *Handler) handleScionRemoteMembers(w http.ResponseWriter, r *http.Request) {
	defer h.scionRooms.lock(pathValue(r, "id"))()
	room, ok := h.scionRemoteRoom(w, r)
	if !ok {
		return
	}
	var input struct {
		AgentID string `json:"agent_id"`
		Remove  bool   `json:"remove"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&input) != nil || input.AgentID == "" {
		http.Error(w, "agent_id required", 400)
		return
	}
	h.cloudTaskMu.Lock()
	defer h.cloudTaskMu.Unlock()
	// A message could have arrived while the membership request was waiting.
	room, ok = h.im.Room(room.ID)
	if !ok || room.Archived {
		http.Error(w, "room unavailable", 409)
		return
	}
	members := room.ScionRemoteMembers
	index := slices.IndexFunc(members, func(m apitypes.ScionRemoteMember) bool { return m.AgentID == input.AgentID })
	if input.Remove && index >= 0 {
		if scionChatPendingFor(room, input.AgentID) {
			http.Error(w, "wait for the remote agent to finish responding", 409)
			return
		}
		members = slices.Delete(members, index, index+1)
	}
	if !input.Remove && index < 0 {
		found, err := h.resolveScionRemoteMembers(r.Context(), []apitypes.ScionRemoteMember{{AgentID: input.AgentID}})
		if err != nil {
			scionRegistryError(w, err)
			return
		}
		members = append(members, found...)
	}
	result, err := h.im.SetScionRemoteMembers(room.ID, members)
	if err != nil {
		scionRegistryError(w, err)
		return
	}
	writeJSON(w, 200, relayViewerFor(r).room(result))
}

// Remote members have no IM bridge or local runtime. Their room-scoped
// identity is used only by the server to claim and publish verified work.
func (h *Handler) connectScionExecutor(ctx context.Context, room apitypes.Room, member string) (scionClient, error) {
	if remoteMember(room, member).ID == "" {
		return h.connectScionAsAgent(ctx, room, member)
	}
	if h.scionRooms.connect != nil {
		return h.connectScion(ctx, room)
	}
	h.scionCredentialMu.Lock()
	defer h.scionCredentialMu.Unlock()
	live, ok := h.im.Room(room.ID)
	if !ok || live.Archived || remoteMember(live, member).ID == "" || !h.im.IsScionAgentMember(live.ID, live.CoordinatorID) {
		return nil, errors.New("remote membership expired")
	}
	identities, err := h.ensureScionRoomIdentities(ctx, room.ScionRepository, []string{member})
	if err != nil {
		return nil, err
	}
	return h.openScionAgentSession(ctx, room.ScionRepository, identities[member])
}
