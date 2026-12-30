package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/im"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/encoding/protowire"
)

type scionIssueEvent struct {
	Kind    string `json:"kind"`
	Actor   string `json:"actor,omitempty"`
	Detail  string `json:"detail,omitempty"`
	Created int64  `json:"created_at_ms,omitempty"`
}

type scionIssuePermissions struct {
	Edit  bool `json:"edit"`
	Write bool `json:"write"`
}

// Scion permits the author or a repository writer to edit the issue text and
// close or reopen it. Manual test status requires repository write access.
// This probe is for presentation; Scion also checks the actual mutation.
func (h *Handler) scionPermissionsForIssue(ctx context.Context, room apitypes.Room, issue scionIssue) *scionIssuePermissions {
	if room.Archived || !slices.Contains(room.Members, h.im.CurrentUserID()) {
		return &scionIssuePermissions{}
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	_, account, err := h.activeScionAccount(ctx)
	if err != nil {
		return nil
	}
	conn, err := newScionClient()
	if err != nil {
		return nil
	}
	defer conn.Close()
	access, _, err := exchangeScionAccount(ctx, conn, account.Token, account.Subject)
	if err != nil {
		return nil
	}
	ctx = metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+access)
	repo := issue.Repository
	if !scionRepoPath.MatchString(repo) {
		repo, err = scionIdentityRepository(ctx, conn, room.ScionRepository)
		if err != nil {
			return nil
		}
	}
	check := scionProtoString(nil, 1, repo)
	check = protowire.AppendVarint(protowire.AppendTag(check, 2, protowire.VarintType), 2) // ACTION_WRITE
	result, err := scionRPC(ctx, conn, "/scion.v1.AuthService/CheckAccess", check)
	if err != nil {
		return nil
	}
	write := scionProtoNumber(result, 1) == 1
	return &scionIssuePermissions{Edit: write || issue.Author == account.Subject, Write: write}
}

type scionIssueUpdate struct {
	State       *string `json:"state"`
	CloseReason *string `json:"close_reason"`
	Title       *string `json:"title"`
	Body        *string `json:"body"`
	TestStatus  *string `json:"test_status"`
}

func (in scionIssueUpdate) arguments(number int) (map[string]any, bool) {
	args := map[string]any{"number": number}
	if in.State != nil {
		switch *in.State {
		case "open":
			if in.CloseReason != nil {
				return nil, false
			}
		case "closed":
			if in.CloseReason == nil || (*in.CloseReason != "completed" && *in.CloseReason != "not_planned") {
				return nil, false
			}
			args["close_reason"] = *in.CloseReason
		default:
			return nil, false
		}
		args["state"] = *in.State
	} else if in.CloseReason != nil {
		return nil, false
	}
	if in.Title != nil {
		title := strings.TrimSpace(*in.Title)
		if title == "" || len(title) > 256 || strings.IndexFunc(title, unicode.IsControl) >= 0 {
			return nil, false
		}
		args["title"] = title
	}
	if in.Body != nil {
		args["body"] = *in.Body
	}
	if in.TestStatus != nil {
		switch *in.TestStatus {
		case "", "ready", "plan", "impl", "test", "review", "done", "blocked":
			args["test_status"] = *in.TestStatus
		default:
			return nil, false
		}
	}
	return args, len(args) > 1
}

func (h *Handler) handleScionIssueUpdate(w http.ResponseWriter, r *http.Request) {
	room, ok := h.scionRoomForUser(w, r)
	if !ok {
		return
	}
	defer h.scionRooms.lock(room.ID)()
	room, ok = h.im.Room(room.ID)
	if !ok || room.Archived || !slices.Contains(room.Members, h.im.CurrentUserID()) {
		http.Error(w, "active room membership required", http.StatusForbidden)
		return
	}
	number, err := strconv.Atoi(pathValue(r, "number"))
	if err != nil || number <= 0 {
		http.Error(w, "invalid issue number", http.StatusBadRequest)
		return
	}
	var input scionIssueUpdate
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, (64<<10)*6+1024))
	decoder.DisallowUnknownFields()
	invalid := func() {
		writeCodedAPIError(w, http.StatusBadRequest, "scion_issue_update_invalid", "invalid Scion issue changes")
	}
	if err := decoder.Decode(&input); err != nil || decoder.Decode(new(any)) != io.EOF {
		invalid()
		return
	}
	args, valid := input.arguments(number)
	if !valid {
		invalid()
		return
	}
	ctx := r.Context()
	c, err := h.connectScion(ctx, room)
	if err != nil {
		roomTaskError(w, err)
		return
	}
	defer c.Close()
	issue, err := scionGet(ctx, c, number)
	if err != nil {
		roomTaskError(w, err)
		return
	}
	reopening := input.State != nil && *input.State == "open"
	if reopening && issue.State != "open" {
		for _, work := range room.ScionWork {
			if stage := room.Flow.Stage(work.Stage); work.Number == number && stage != nil && !slices.Contains(room.Members, stage.Owner) {
				writeCodedAPIError(w, http.StatusConflict, "scion_flow_stage_owner_missing", "add the stage owner back to the room before reopening its issue")
				return
			}
		}
	}
	// A retry with the same state needs no second transition. Do not apply
	// a stale closure reason to an issue someone else has already closed.
	if input.State != nil && issue.State == *input.State {
		if input.CloseReason != nil && issue.Reason != *input.CloseReason {
			writeCodedAPIError(w, http.StatusConflict, "scion_issue_changed", "Scion issue state changed")
			return
		}
		delete(args, "state")
		delete(args, "close_reason")
	}
	updated := issue
	if len(args) > 1 {
		updated = scionIssue{}
		if err := c.Call(ctx, "issue_update", args, &updated); err != nil {
			roomTaskError(w, err)
			return
		}
		if updated.Number != number || updated.State == "" || input.State != nil && updated.State != *input.State {
			roomTaskError(w, errors.New("Scion did not confirm the issue update"))
			return
		}
	}
	transitioned := issue.State != updated.State
	if transitioned {
		// The upstream state change invalidates this room's native claim.
		h.scionRooms.leases.Delete(scionKey(room.ID, "issue", number))
	}
	if reopening && updated.State == "open" {
		if transitioned && usesRepositoryScionIssues(room) {
			if err := h.im.RecordScionReceipt(room.ID, number, 0, ""); err != nil {
				roomTaskError(w, err)
				return
			}
		}
		if err := h.im.ReopenFlowDelivery(room.ID, number, transitioned); err != nil {
			roomTaskError(w, err)
			return
		}
	}
	_, linked := room.ScionIssueLinks[number]
	if len(args) > 1 && room.IsScion() && (linked || slices.ContainsFunc(room.ScionWork, func(w apitypes.ScionWorkItem) bool { return w.Number == number }) || slices.ContainsFunc(room.Messages, func(m apitypes.Message) bool { return im.ScionIssueNoticeNumber(m) == number })) {
		version := strconv.FormatInt(updated.Updated, 10)
		if transitioned {
			if updated.State == "closed" {
				h.scionClosedEvent(room, h.im.CurrentUserID(), updated)
				updated.FollowUps = h.notifyScionSuccessors(ctx, c, room, h.im.CurrentUserID(), updated)
			} else {
				h.scionIssueEvent(room, h.im.CurrentUserID(), number, "reopened", version, updated.Title, "")
			}
		}
		if input.TestStatus != nil && updated.TestStatus != issue.TestStatus {
			action := updated.TestStatus
			if action == "" {
				action = "auto"
			}
			h.scionIssueEvent(room, h.im.CurrentUserID(), number, action, version, updated.Title, "")
		}
	}
	updated.addActorNames(h.scionRoomActorNames(ctx, room))
	writeJSON(w, http.StatusOK, updated)
}
