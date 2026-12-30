package api

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/apps"
	"csgclaw/internal/scion/publication"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protowire"
)

const scionRoomIdentityTTL = 90 * 24 * time.Hour

type scionRoomRPC interface {
	grpc.ClientConnInterface
	Close() error
}

func (h *Handler) dialScionRoomIdentity() (scionRoomRPC, error) {
	if h.scionRooms.dialIdentity != nil {
		return h.scionRooms.dialIdentity()
	}
	return newScionClient()
}

func usesScionAgentIdentity(room apitypes.Room) bool {
	return room.ScionRepository != "" && (room.IsDirect || room.IsScion() || room.IsOnDemand())
}

func scionIdentityRepoKey(repo string) string {
	return publication.RepositoryKey(repo)
}

func (h *Handler) scionRoomAgentID(member string) string {
	target := h.participantBridgeTargetForRoomMember(member)
	if id := h.runtimeAgentIDForBridgeID(target.bridgeID); id != "" {
		return id
	}
	return h.im.ResolveUserID(member)
}

var errScionAccountRequired = errors.New("connect CSGScion in Settings first")

func (h *Handler) activeScionAccount(ctx context.Context) (string, apps.ScionAccountCredential, error) {
	if h.apps != nil {
		resources, err := h.apps.List(ctx, "")
		if err != nil {
			return "", apps.ScionAccountCredential{}, err
		}
		for _, resource := range resources {
			if resource.AppID == "scion" && resource.Enabled {
				if account := h.scionAccountFor(resource.InstallationID); account.Token != "" {
					return resource.InstallationID, account, nil
				}
			}
		}
	}
	return "", apps.ScionAccountCredential{}, errScionAccountRequired
}

// Resolve the exact Core repository name before creating a scoped identity.
// The room can store a public URL alias without the personal namespace prefix.
func scionIdentityRepository(ctx context.Context, conn grpc.ClientConnInterface, repository string) (string, error) {
	const method = "/scion.v1.RepoService/GetRepo"
	reply, err := scionRPC(ctx, conn, method, scionProtoString(nil, 1, repository))
	if status.Code(err) == codes.NotFound && strings.Count(repository, "/") == 1 {
		reply, err = scionRPC(ctx, conn, method, scionProtoString(nil, 1, "user/"+repository))
	}
	if err != nil {
		return "", err
	}
	name := scionProtoField([]byte(scionProtoField(reply, 1)), 1)
	if !scionRepoPath.MatchString(name) {
		return "", errors.New("Scion did not return the repository name")
	}
	return name, nil
}

// All members in a single authorization request share the owner and repository.
// Remember the permitted scope for this batch so a read-only team doesn't
// repeat two rejected RPCs per member. Each Agent still gets its own token.
type scionRoomIssuer struct {
	conn                   grpc.ClientConnInterface
	owner, repo, scopeRepo string
	action                 string
}

func (s *scionRoomIssuer) issue(ctx context.Context, agentID string) (apps.ScionRoomIdentity, error) {
	create := func(ttl time.Duration) ([]byte, error) {
		scope := scionProtoString(scionProtoString(nil, 1, s.scopeRepo), 2, s.action)
		req := scionProtoString(nil, 1, agentID)
		req = protowire.AppendBytes(protowire.AppendTag(req, 2, protowire.BytesType), scope)
		req = protowire.AppendVarint(protowire.AppendTag(req, 3, protowire.VarintType), uint64(ttl/time.Second))
		return scionRPC(ctx, s.conn, "/scion.v1.AdminService/CreateAgentIdentity", req)
	}
	if s.action == "" {
		s.action = "land"
	}
	var reply []byte
	var err error
	for {
		reply, err = create(scionRoomIdentityTTL)
		if status.Code(err) == codes.InvalidArgument {
			// Older Scion servers cap delegated identities at 30 days.
			reply, err = create(30 * 24 * time.Hour)
		}
		if err == nil {
			break
		}
		if status.Code(err) != codes.PermissionDenied || s.action == "read" {
			return apps.ScionRoomIdentity{}, err
		}
		if s.action == "land" {
			s.action = "write"
		} else {
			s.action = "read"
		}
	}
	// The local Agent ID is only a label. Scion issues the subject and token.
	info := []byte(scionProtoField(reply, 1))
	id := apps.ScionRoomIdentity{
		Subject: scionProtoField(info, 1), Owner: scionProtoField(info, 3),
		Token: scionProtoField(reply, 2), ExpiresAt: time.UnixMilli(int64(scionProtoNumber(info, 5))),
		AgentID: agentID, Repository: s.repo, MaxAction: s.action,
	}
	if !strings.HasPrefix(id.Subject, "agent:") || id.Subject == "agent:" || id.Owner != s.owner ||
		id.Token == "" || !id.ExpiresAt.After(time.Now()) || scionProtoNumber(info, 6) != 0 {
		return apps.ScionRoomIdentity{}, errors.New("Scion did not return an active delegated Agent identity")
	}
	return id, nil
}

func revokeScionRoomIdentity(ctx context.Context, conn grpc.ClientConnInterface, subject string) error {
	_, err := scionRPC(ctx, conn, "/scion.v1.AdminService/RevokeAgentIdentity", scionProtoString(nil, 1, subject))
	if status.Code(err) == codes.NotFound {
		return nil
	}
	return err
}

// Caller holds scionCredentialMu while provisioning and committing membership
// changes, so concurrent room requests reuse the same repository credential.
func (h *Handler) ensureScionRoomIdentities(ctx context.Context, repo string, agentIDs []string) (map[string]apps.ScionRoomIdentity, error) {
	if len(agentIDs) == 0 {
		return nil, nil
	}
	resourceID, account, err := h.activeScionAccount(ctx)
	if err != nil {
		return nil, err
	}
	active := make(map[string]apps.ScionRoomIdentity)
	for _, identity := range h.apps.ScionRoomIdentities(resourceID) {
		if scionIdentityRepoKey(identity.Repository) != scionIdentityRepoKey(repo) ||
			identity.Owner != account.Subject || identity.Revoked || identity.Token == "" {
			continue
		}
		if identity.ExpiresAt.After(time.Now()) {
			active[identity.AgentID] = identity
		} else {
			identity.Token = ""
			if err := h.apps.SaveScionRoomIdentity(resourceID, identity); err != nil {
				return nil, errScionRoomIdentity
			}
		}
	}
	var missing []string
	for _, id := range agentIDs {
		if _, exists := active[id]; !exists {
			missing = append(missing, id)
		}
	}
	if len(missing) == 0 {
		return active, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	conn, err := h.dialScionRoomIdentity()
	if err != nil {
		return nil, errScionRoomIdentity
	}
	defer conn.Close()
	access, _, err := exchangeScionAccount(ctx, conn, account.Token, account.Subject)
	if err != nil {
		return nil, scionRoomAuthorizationError(err)
	}
	ctx = metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+access)
	scopeRepo, err := scionIdentityRepository(ctx, conn, repo)
	if err != nil {
		return nil, scionRoomAuthorizationError(err)
	}
	issuer := scionRoomIssuer{conn: conn, owner: account.Subject, repo: repo, scopeRepo: scopeRepo}
	for _, agentID := range missing {
		id, err := issuer.issue(ctx, agentID)
		if err != nil {
			return nil, scionRoomAuthorizationError(err)
		}
		if err := h.apps.SaveScionRoomIdentity(resourceID, id); err != nil {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			_ = revokeScionRoomIdentity(cleanup, conn, id.Subject)
			cancel()
			return nil, errScionRoomIdentity
		}
		active[agentID] = id
	}
	return active, nil
}

var errScionRoomIdentity = errors.New("Could not authorize the selected Agent. Check your Scion connection and repository access, then try again")

// Keep upstream diagnostics private while preserving the reconnect action.
func scionRoomAuthorizationError(err error) error {
	if status.Code(err) == codes.Unauthenticated {
		return errScionAccountRequired
	}
	return errScionRoomIdentity
}

func (h *Handler) prepareScionRoomMembers(ctx context.Context, repo string, members []string) error {
	if h.scionRooms.connect != nil {
		return nil
	}
	var ids []string
	seen := map[string]bool{}
	for _, member := range members {
		if !h.im.IsScionAgent(member) {
			continue
		}
		id := h.scionRoomAgentID(member)
		if id != "" && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	_, err := h.ensureScionRoomIdentities(ctx, repo, ids)
	return err
}

type scionAgentSession struct {
	scionClient
	identity apps.ScionRoomIdentity
	readOnly bool
}

func (s scionAgentSession) Call(ctx context.Context, name string, args map[string]any, out any) error {
	if s.readOnly {
		switch name {
		case "ref_list", "list_dir", "read_file", "log", "diff", "merge_base", "issue_list", "issue_graph", "issue_get", "review_get":
		default:
			return errors.New("this Agent has read-only access to the Scion repository. Use room_scion_inspect for queries")
		}
	}
	return s.scionClient.Call(ctx, name, args, out)
}

func (h *Handler) connectScionAsAgent(ctx context.Context, room apitypes.Room, member string) (scionClient, error) {
	if !usesScionAgentIdentity(room) || h.scionRooms.connect != nil {
		return h.connectScion(ctx, room)
	}
	identity, err := h.scionRoomAgentIdentity(ctx, room, member)
	if err != nil {
		return nil, err
	}
	return h.openScionAgentSession(ctx, room.ScionRepository, identity)
}

// Reuse the room's delegated identity for MCP and bounded Hub RPCs without
// opening an unrelated MCP connection just to look up a person.
func (h *Handler) scionRoomAgentIdentity(ctx context.Context, room apitypes.Room, member string) (apps.ScionRoomIdentity, error) {
	if !usesScionAgentIdentity(room) {
		return apps.ScionRoomIdentity{}, errScionRoomIdentity
	}
	h.scionCredentialMu.Lock()
	defer h.scionCredentialMu.Unlock()
	if !h.im.IsScionAgentMember(room.ID, h.resolveCSGClawParticipantUserID(member)) {
		return apps.ScionRoomIdentity{}, errors.New("active Scion room Agent required")
	}
	id := h.scionRoomAgentID(member)
	if id == "" {
		return apps.ScionRoomIdentity{}, errScionRoomIdentity
	}
	identities, err := h.ensureScionRoomIdentities(ctx, room.ScionRepository, []string{id})
	if err != nil {
		return apps.ScionRoomIdentity{}, err
	}
	return identities[id], nil
}

func (h *Handler) openScionAgentSession(ctx context.Context, repo string, identity apps.ScionRoomIdentity) (scionClient, error) {
	open := h.scionRooms.agentConnect
	if open == nil {
		open = openScionSession
	}
	client, err := open(ctx, repo, identity.Token)
	if err != nil {
		return nil, err
	}
	return scionAgentSession{scionClient: client, identity: identity, readOnly: identity.MaxAction == "read"}, nil
}

func scionRoomIdentityError(w http.ResponseWriter, err error) {
	if errors.Is(err, errScionAccountRequired) {
		writeScionRepositoryError(w, err)
		return
	}
	writeCodedAPIError(w, http.StatusConflict, "scion_room_identity_unavailable", errScionRoomIdentity.Error())
}

func (h *Handler) scionRoomActorNames(ctx context.Context, room apitypes.Room) map[string]string {
	names := map[string]string{}
	for _, member := range room.ScionRemoteMembers {
		names[member.ID] = member.Name
	}
	if h.apps == nil || !usesScionAgentIdentity(room) {
		return names
	}
	resources, err := h.apps.List(ctx, "")
	if err != nil {
		return names
	}
	for _, resource := range resources {
		if resource.AppID != "scion" {
			continue
		}
		for _, identity := range h.apps.ScionRoomIdentities(resource.InstallationID) {
			if scionIdentityRepoKey(identity.Repository) != scionIdentityRepoKey(room.ScionRepository) {
				continue
			}
			name := names[identity.AgentID]
			if name == "" {
				name = identity.AgentID
				if h.svc != nil {
					if current, found := h.svc.AgentDisplayName(identity.AgentID); found && current != "" {
						name = current
					}
				}
				names[identity.AgentID] = name
			}
			names[identity.Subject] = name
		}
	}
	return names
}

func (issue *scionIssue) addActorNames(names map[string]string) {
	ids := []string{issue.Author, issue.ClosedBy}
	ids = append(ids, issue.Assignees...)
	if issue.Claim != nil {
		ids = append(ids, issue.Claim.Agent, issue.Claim.AgentID)
	}
	for _, comment := range issue.Comments {
		ids = append(ids, comment.Author)
	}
	for _, item := range issue.Progress {
		ids = append(ids, item.Agent, item.AgentID)
	}
	for _, event := range issue.Timeline {
		ids = append(ids, event.Actor)
	}
	for _, id := range ids {
		if name := names[id]; name != "" {
			if issue.ActorNames == nil {
				issue.ActorNames = make(map[string]string)
			}
			issue.ActorNames[id] = name
		}
	}
}

// Upgrade only the original unfiltered write grant issued by this client.
// An owner may have restricted the identity separately in Scion since then.
func (h *Handler) upgradeLegacyScionGrant(ctx context.Context, room apitypes.Room, member string) error {
	h.scionCredentialMu.Lock()
	defer h.scionCredentialMu.Unlock()
	resource, account, err := h.activeScionAccount(ctx)
	if err != nil {
		return err
	}
	identities, err := h.ensureScionRoomIdentities(ctx, room.ScionRepository, []string{h.scionRoomAgentID(member)})
	if err != nil {
		return err
	}
	id := identities[h.scionRoomAgentID(member)]
	if id.MaxAction != "" {
		return nil
	}
	conn, err := h.dialScionRoomIdentity()
	if err != nil {
		return err
	}
	defer conn.Close()
	access, _, err := exchangeScionAccount(ctx, conn, account.Token, account.Subject)
	if err != nil {
		return err
	}
	auth := metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+access)
	repo, err := scionIdentityRepository(auth, conn, room.ScionRepository)
	if err != nil {
		return err
	}
	original := string(scionProtoString(scionProtoString(nil, 1, repo), 2, "write"))
	var cursor string
	for {
		page, err := scionRPC(auth, conn, "/scion.v1.AdminService/ListAgentIdentities", scionProtoString(nil, 2, cursor))
		if err != nil {
			return err
		}
		for _, raw := range scionRepeatedStrings(page, 1) {
			info := []byte(raw)
			if scionProtoField(info, 1) != id.Subject {
				continue
			}
			if scionProtoField(info, 3) != account.Subject || scionProtoNumber(info, 6) != 0 ||
				!slices.Equal(scionRepeatedStrings(info, 7), []string{original}) {
				return nil
			}
			client, err := openScionSession(ctx, "", account.Token)
			if err != nil {
				return err
			}
			defer client.Close()
			if err = client.Call(ctx, "agent_update", map[string]any{"subject": id.Subject, "scope": []map[string]any{{"repos": []string{repo}, "action": "land"}}}, nil); err != nil {
				return err
			}
			id.MaxAction = "land"
			return h.apps.SaveScionRoomIdentity(resource, id)
		}
		next := scionProtoField(page, 2)
		if next == "" || next == cursor {
			return errors.New("Scion delegated identity unavailable")
		}
		cursor = next
	}
}

func scionRepeatedStrings(data []byte, field protowire.Number) []string {
	var values []string
	for len(data) > 0 {
		number, kind, n := protowire.ConsumeField(data)
		if n < 0 {
			return nil
		}
		if number == field && kind == protowire.BytesType {
			value, _ := protowire.ConsumeString(data[protowire.SizeTag(number):n])
			values = append(values, value)
		}
		data = data[n:]
	}
	return values
}
