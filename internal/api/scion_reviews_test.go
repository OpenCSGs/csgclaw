package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/im"
	"csgclaw/internal/roomtask"
)

type reviewFixture struct {
	t     *testing.T
	posts []map[string]any
}

func (*reviewFixture) Close() error { return nil }

func (f *reviewFixture) Call(_ context.Context, name string, args map[string]any, out any) error {
	var payload string
	switch name {
	case "review_list":
		if args["state"] != "all" || args["query"] != "#7" || args["limit"] != 2000 {
			f.t.Fatalf("wrong review filter: %v", args)
		}
		payload = `{"reviews":[{"number":7,"title":"Check changes","state":"open","created_at_ms":1234,"assignees":["dev"],"reviewer_requests":[{"name":"qa"}],"labels":["docs"],"milestone":2}]}`
	case "review_get":
		payload = `{"number":7,"state":"open","revision":2,"comments":[{"id":3,"body":"Please check"},{"id":4,"deleted":true,"body":"removed"}]}`
	case "review_diff":
		if args["revision"] != 2 || args["number"] != 7 {
			f.t.Fatalf("wrong review revision: %v", args)
		}
		if args["name_only"] == true {
			payload = `{"number":7,"revision":2,"files":[{"path":"a.go","status":"M"}]}`
		} else {
			payload = `{"number":7,"revision":2,"files":[{"path":"a.go","patch":"+answer"}]}`
		}
	case "review_comment":
		f.posts = append(f.posts, args)
		*out.(*scionComment) = scionComment{ID: int64(4 + len(f.posts)), Author: "reviewer", Body: args["body"].(string)}
		return nil
	default:
		f.t.Fatalf("unexpected Scion call: %s", name)
	}
	return json.Unmarshal([]byte(payload), out)
}

func TestScionReviewCommentsInDirectAndGroup(t *testing.T) {
	for _, direct := range []bool{true, false} {
		t.Run(map[bool]string{true: "direct", false: "group"}[direct], func(t *testing.T) {
			svc := im.NewService()
			for _, id := range []string{"dev", "qa", "outside"} {
				if _, _, err := svc.EnsureAgentUser(im.EnsureAgentUserRequest{ID: id, Name: id, Role: "worker"}); err != nil {
					t.Fatal(err)
				}
			}
			request := im.CreateRoomRequest{Type: apitypes.RoomTypeScion, Title: "project", CreatorID: svc.CurrentUserID(), MemberIDs: []string{"dev", "qa"}, ScionRepository: "acme/demo"}
			if direct {
				request.IsDirect, request.Type, request.MemberIDs = true, apitypes.RoomTypeFree, []string{"dev"}
			}
			room, err := svc.CreateRoom(request)
			if err != nil {
				t.Fatal(err)
			}
			remote := &reviewFixture{t: t}
			h := &Handler{im: svc, participantBridge: im.NewParticipantBridge("")}
			h.scionRooms.connect = func(_ context.Context, got apitypes.Room) (scionClient, error) {
				if got.ID != room.ID || got.ScionRepository != "acme/demo" {
					t.Fatal("wrong Scion binding")
				}
				return remote, nil
			}
			svc.SetScionReviewReplyWriter(h.postScionReviewFinal)
			routes := h.Routes()
			call := func(path, body, actor string, status int) string {
				t.Helper()
				method := http.MethodGet
				if body != "" {
					method = http.MethodPost
				}
				req := httptest.NewRequest(method, "/api/v1/rooms/"+room.ID+"/scion/reviews"+path, strings.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("X-CSGClaw-Caller-Agent", actor)
				out := httptest.NewRecorder()
				routes.ServeHTTP(out, req)
				if out.Code != status {
					t.Fatalf("%s: %d %s", path, out.Code, out.Body.String())
				}
				return out.Body.String()
			}
			list := call("?state=all&query=%237", "", "", 200)
			if !strings.Contains(list, "Check changes") || !strings.Contains(list, `"reviewer_requests":[{"name":"qa"}]`) ||
				!strings.Contains(list, `"created_at_ms":1234`) || !strings.Contains(list, `"assignees":["dev"]`) ||
				!strings.Contains(list, `"labels":["docs"]`) || !strings.Contains(list, `"milestone":2`) ||
				strings.Contains(call("/7", "", "", 200), "removed") ||
				!strings.Contains(call("/7/diff?revision=2", "", "", 200), "a.go") ||
				!strings.Contains(call("/7/diff?revision=2&path=a.go", "", "", 200), "+answer") {
				t.Fatal("unexpected review data")
			}
			call("/7", "", "dev", 403)
			call("/7/diff?revision=0", "", "", 400)
			call("/7/comments", `{"body":"@outside","mention_ids":["outside"]}`, "", 400)
			call("/7/comments", `{"body":"bad reply","reply_to_comment_id":-2}`, "", 400)
			if len(remote.posts) != 0 {
				t.Fatal("invalid comment reached Scion")
			}
			call("/7/comments", `{"body":"plain text"}`, "", 201)
			plain, _ := svc.Room(room.ID)
			event := plain.Messages[len(plain.Messages)-1]
			if len(plain.Messages) != len(room.Messages)+1 || event.Event == nil || event.Event.Key != im.ScionReviewCommentEventKey ||
				event.Metadata[im.ScionCommentIDKey] != "5" || event.RoomSequence != 0 || len(event.Mentions) != 0 {
				t.Fatalf("expected one passive review event: %+v", event)
			}
			h.PublishParticipantEvent(im.Event{Type: im.EventTypeMessageCreated, RoomID: room.ID, Message: &event, Sender: &im.User{ID: svc.CurrentUserID()}})
			if h.participantBridge.MessageDeliveryState(room.ID, event.ID, []string{"dev"}) != "no_execution" {
				t.Fatal("a plain comment woke the Agent")
			}
			result := call("/7/comments", `{"body":"@dev check this","mention_ids":["dev","dev"],"reply_to_comment_id":3}`, "", 201)
			if strings.Contains(result, "notice_failed") || remote.posts[1]["reply_to"] != int64(3) {
				t.Fatal(result)
			}
			stored, _ := svc.Room(room.ID)
			notice := stored.Messages[len(stored.Messages)-1]
			visible := 0
			for _, msg := range stored.Messages {
				if msg.Metadata[im.ScionCommentIDKey] == "6" && !im.IsAutonomousCoordinationNotice(msg) {
					visible++
				}
			}
			if visible != 1 {
				t.Fatalf("expected one visible event for a mention, got %d", visible)
			}
			if im.ScionReviewNoticeNumber(notice) != 7 || im.ScionIssueNoticeNumber(notice) != 0 ||
				len(notice.Mentions) != 1 || notice.Mentions[0].ID != svc.ResolveUserID("dev") {
				t.Fatalf("incorrect review notice: %+v", notice)
			}
			turn, err := h.roomExecutionContext(roomtask.TurnContextRequest{RoomID: room.ID, ParticipantID: "dev", SourceID: notice.ID})
			if err != nil || turn.Skip || !strings.Contains(turn.TurnJSON, `"scion_review_mentions"`) ||
				!strings.Contains(turn.TurnJSON, `"reply_to_comment_id":3`) || strings.Contains(turn.TurnJSON, "scion_issue_number") {
				t.Fatalf("wrong turn: %s %v", turn.TurnJSON, err)
			}
			if !direct {
				other, err := h.roomExecutionContext(roomtask.TurnContextRequest{RoomID: room.ID, ParticipantID: "qa", SourceID: notice.ID})
				if err != nil || !other.Skip {
					t.Fatal("unmentioned Agent was notified")
				}
			}
			reply, err := svc.DeliverMessage(im.DeliverMessageRequest{RoomID: room.ID, SenderID: "dev", ReplySourceID: notice.ID, Content: "Checked"})
			if err != nil || reply.Content == "Checked" || len(remote.posts) != 3 ||
				remote.posts[2]["number"] != 7 || remote.posts[2]["reply_to"] != int64(3) || remote.posts[2]["body"] != "Checked" {
				t.Fatalf("unexpected review reply: %+v %v %v", reply, remote.posts, err)
			}
			afterReply, _ := svc.Room(room.ID)
			if !slices.ContainsFunc(afterReply.Messages, func(m im.Message) bool {
				return im.IsScionCommentEvent(m) && m.Metadata[im.ScionCommentIDKey] == "7"
			}) {
				t.Fatal("missing Agent reply event")
			}
		})
	}
}
