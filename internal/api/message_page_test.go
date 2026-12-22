package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"csgclaw/internal/im"
)

func TestMessagePagesBoundHistoryAndRefresh(t *testing.T) {
	messages := make([]im.Message, 4146)
	for index := range messages {
		messages[index] = im.Message{ID: fmt.Sprintf("msg-%04d", index+1), SenderID: "u-admin", Content: "tool output"}
	}
	srv := &Handler{im: im.NewServiceFromBootstrap(im.Bootstrap{
		CurrentUserID: "u-admin",
		Users:         []im.User{{ID: "u-admin"}},
		Rooms:         []im.Room{{ID: "room-1", Members: []string{"u-admin"}, Messages: messages}},
	})}
	handler := srv.Routes()
	requestPage := func(query string, limit int) im.MessagePage {
		t.Helper()
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/messages?room_id=room-1"+query, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d; body = %s", rec.Code, rec.Body.String())
		}
		var page im.MessagePage
		if err := json.NewDecoder(rec.Body).Decode(&page); err != nil {
			t.Fatal(err)
		}
		if len(page.Messages) != limit {
			t.Fatalf("page has %d messages, want %d", len(page.Messages), limit)
		}
		return page
	}
	latest := requestPage("&limit=100", 100)
	if !latest.HasMore || latest.Messages[0].ID != "msg-4047" || latest.Messages[99].ID != "msg-4146" {
		t.Fatal("initial page did not return the latest 100 messages in order")
	}
	older := requestPage("&limit=100&before=msg-4047", 100)
	if !older.HasMore || older.Messages[0].ID != "msg-3947" || older.Messages[99].ID != "msg-4046" {
		t.Fatal("older page skipped or duplicated messages at the boundary")
	}
	if missing := requestPage("&limit=100&before=removed", 0); !missing.CursorMissing {
		t.Fatal("a removed cursor must be reported explicitly")
	}
	refreshed := requestPage("&limit=100&refresh_id=msg-0001&refresh_id=msg-0001&refresh_id=msg-4146&refresh_id=removed", 100)
	if len(refreshed.Refreshed) != 1 || refreshed.Refreshed[0].ID != "msg-0001" || !refreshed.HasMore {
		t.Fatal("refresh IDs should return out-of-window snapshots without changing the page")
	}
	scoped := requestPage("&limit=100&thread_root_id=msg-0001&refresh_id=msg-0002", 1)
	if len(scoped.Refreshed) != 0 {
		t.Fatal("refresh IDs must respect the page's message scope")
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet,
		"/api/v1/messages?room_id=room-1&limit=100"+strings.Repeat("&refresh_id=msg-0001", im.MaxMessagePageSize+1), nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("too many refresh IDs returned status %d", rec.Code)
	}
}

func TestMessagePageIncludesOutOfWindowActivitySources(t *testing.T) {
	const relation = im.RelationTypeThread
	messages := []im.Message{
		{ID: "root", SenderID: "u-admin", Content: "Start discussion"},
		{ID: "prompt", SenderID: "u-admin", Content: "Check the build", RelatesTo: &im.MessageRelation{RelType: relation, EventID: "root"}},
		{ID: "outside", SenderID: "u-admin", Content: "Unrelated message"},
		{ID: "old-turn", SenderID: "u-admin", RelatesTo: &im.MessageRelation{RelType: relation, EventID: "root"}, Metadata: map[string]any{
			"diagnostics": map[string]any{"turn_id": "old", "source_id": "outside"},
		}},
		{ID: "turn", SenderID: "u-admin", RelatesTo: &im.MessageRelation{RelType: relation, EventID: "root"}, Metadata: map[string]any{
			"csgclaw": map[string]any{"source_message_id": "prompt"},
		}},
	}
	srv := &Handler{im: im.NewServiceFromBootstrap(im.Bootstrap{
		CurrentUserID: "u-admin",
		Users:         []im.User{{ID: "u-admin"}},
		Rooms:         []im.Room{{ID: "room-1", Members: []string{"u-admin"}, Messages: messages}},
	})}
	handler := srv.Routes()
	read := func(query string) im.MessagePage {
		t.Helper()
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/messages?room_id=room-1&limit=1"+query, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d; body = %s", rec.Code, rec.Body.String())
		}
		var page im.MessagePage
		if err := json.NewDecoder(rec.Body).Decode(&page); err != nil {
			t.Fatal(err)
		}
		return page
	}
	page := read("&include_sources=true&include_thread_replies=true&refresh_id=old-turn")
	if len(page.Messages) != 1 || page.Messages[0].ID != "turn" || !page.HasMore ||
		len(page.Sources) != 2 || page.Sources[0].ID != "outside" || page.Sources[1].ID != "prompt" {
		t.Fatalf("expected the latest turn and both source snapshots, got %+v", page)
	}
	page = read("&include_sources=true&thread_root_id=root&refresh_id=old-turn")
	if len(page.Sources) != 1 || page.Sources[0].ID != "prompt" {
		t.Fatalf("expected only the source in the requested thread, got %+v", page.Sources)
	}
	page = read("&include_thread_replies=true")
	if len(page.Sources) != 0 {
		t.Fatalf("expected source snapshots to be opt-in, got %+v", page.Sources)
	}
}

func TestWorkspaceSummaryAndConditionalTranscript(t *testing.T) {
	history := make([]im.Message, 120)
	for i := range history {
		history[i] = im.Message{ID: fmt.Sprint(i), SenderID: "u-admin", Content: strings.Repeat("历史消息", 256)}
	}
	service := im.NewServiceFromBootstrap(im.Bootstrap{CurrentUserID: "u-admin", Users: []im.User{{ID: "u-admin"}}, Rooms: []im.Room{{ID: "r", Members: []string{"u-admin"}, Messages: history}}})
	routes := (&Handler{im: service}).Routes()
	get := func(path, tag string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		if tag != "" {
			req.Header.Set("If-None-Match", tag)
		}
		rec := httptest.NewRecorder()
		routes.ServeHTTP(rec, req)
		return rec
	}
	full := get("/api/v1/bootstrap", "")
	summary := get("/api/v1/bootstrap?view=summary", "")
	var boot im.Bootstrap
	if err := json.Unmarshal(summary.Body.Bytes(), &boot); err != nil {
		t.Fatal(err)
	}
	if len(boot.Rooms) != 1 || len(boot.Rooms[0].Messages) != 1 || boot.Rooms[0].Messages[0].ID != "119" || summary.Body.Len()*50 >= full.Body.Len() {
		t.Fatalf("unexpected summary size %d, full %d", summary.Body.Len(), full.Body.Len())
	}
	path := "/api/v1/messages?room_id=r&limit=50&validate=true"
	page := get(path, "")
	tag := page.Header().Get("ETag")
	if tag == "" || page.Code != 200 {
		t.Fatalf("page status %d, tag %q", page.Code, tag)
	}
	unchanged := get(path, tag)
	if unchanged.Code != 304 || unchanged.Body.Len() != 0 {
		t.Fatal("idle transcript returned a body")
	}
	if _, err := service.DeliverMessage(im.DeliverMessageRequest{RoomID: "r", SenderID: "u-admin", MessageID: "119", Content: "edited"}); err != nil {
		t.Fatal(err)
	}
	edited := get(path, tag)
	if edited.Code != 200 || edited.Header().Get("ETag") == tag || !strings.Contains(edited.Body.String(), "edited") {
		t.Fatal("in-place edit was hidden by validator")
	}
	t.Logf("synthetic transcript: bootstrap %d -> %d bytes, latest page %d bytes, idle body %d bytes", full.Body.Len(), summary.Body.Len(), page.Body.Len(), unchanged.Body.Len())
}

func TestWorkspaceSummaryPreservesOlderThreadAndPendingQuestion(t *testing.T) {
	question := `{"type":"com.opencsg.csgclaw.agent.activity","content":{"msgtype":"com.opencsg.csgclaw.agent.question","question":{"status":"pending"}}}`
	messages := []im.Message{
		{ID: "root", SenderID: "u-admin", Content: "Old topic"},
		{ID: "ask", SenderID: "worker", Content: question},
		{ID: "reply", SenderID: "worker", Content: strings.Repeat("reply", 300), RelatesTo: &im.MessageRelation{RelType: im.RelationTypeThread, EventID: "root"}},
		{ID: "latest", SenderID: "worker", Content: "Most recent"},
	}
	service := im.NewServiceFromBootstrap(im.Bootstrap{CurrentUserID: "u-admin", Rooms: []im.Room{{ID: "r", Members: []string{"u-admin", "worker"}, Messages: messages, Threads: []im.ThreadState{{RootMessageID: "root", Context: messages}}}}})
	room := service.WorkspaceBootstrap().Rooms[0]
	if len(room.Messages) != 1 || room.Messages[0].ID != "latest" || len(room.Threads) != 0 || len(room.SidebarMessages) != 2 {
		t.Fatalf("missing navigation summaries: %+v", room)
	}
	thread := room.SidebarMessages[0].Thread
	if thread == nil || thread.ReplyCount != 1 || !thread.CurrentUserParticipated || thread.LatestReply == nil || len(thread.LatestReply.Content) != 200 {
		t.Fatalf("incorrect thread preview: %+v", thread)
	}
	if room.SidebarMessages[1].ID != "ask" || room.SidebarMessages[1].Metadata["csgclaw"] == nil {
		t.Fatal("missing pending-question badge")
	}
}

func TestMessageOutlineIncludesHumanTurnsOutsideLatestPage(t *testing.T) {
	messages := []im.Message{
		{ID: "event", SenderID: "u-admin", Kind: "event", Content: "joined"},
		{ID: "first", SenderID: "u-admin", Content: strings.Repeat("问", 500)},
		{ID: "tool", SenderID: "worker", Metadata: map[string]any{"csgclaw": map[string]any{"agent_activity": map[string]any{}}}, Content: "private tool output"},
		{ID: "reply", SenderID: "worker", Content: "public reply"},
		{ID: "thread", SenderID: "u-admin", Content: "thread-only", RelatesTo: &im.MessageRelation{RelType: im.RelationTypeThread, EventID: "first"}},
	}
	for i := 0; i < 80; i++ {
		messages = append(messages, im.Message{ID: fmt.Sprint(i), SenderID: "worker", Content: strings.Repeat("payload", 300)})
	}
	messages = append(messages, im.Message{ID: "last", SenderID: "u-admin", Attachments: []im.MessageAttachment{{Name: "report.md"}}})
	routes := (&Handler{im: im.NewServiceFromBootstrap(im.Bootstrap{CurrentUserID: "u-admin", Users: []im.User{{ID: "u-admin", Role: "admin"}, {ID: "worker", Role: "worker"}}, Rooms: []im.Room{{ID: "r", Messages: messages, Members: []string{"u-admin", "worker"}}}})}).Routes()
	rec := httptest.NewRecorder()
	routes.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/messages?room_id=r&view=outline", nil))
	var entries []im.MessageOutlineEntry
	if err := json.Unmarshal(rec.Body.Bytes(), &entries); err != nil {
		t.Fatal(err)
	}
	if rec.Code != 200 || len(entries) != 2 || entries[0].ID != "first" || len([]rune(entries[0].Label)) != 320 || entries[0].Preview != "public reply" || entries[1].Attachment != "report.md" || strings.Contains(rec.Body.String(), "private tool output") {
		t.Fatalf("unexpected outline: %+v", entries)
	}
	for _, tc := range []struct{ query, want string }{{"&outline_limit=1", "last"}, {"&outline_limit=1&before=last", "first"}, {"&outline_limit=1001", ""}, {"&outline_limit=-1", ""}} {
		rec := httptest.NewRecorder()
		routes.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/messages?room_id=r&view=outline"+tc.query, nil))
		if tc.want == "" {
			if rec.Code != http.StatusBadRequest {
				t.Fatal(tc.query, rec.Code)
			}
			continue
		}
		var page []im.MessageOutlineEntry
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &page) != nil || len(page) != 1 || page[0].ID != tc.want {
			t.Fatal(tc.query, rec.Code, page)
		}
		if tc.want == "first" && page[0].Preview != "public reply" {
			t.Fatal("reply missing at cursor")
		}
	}
}
