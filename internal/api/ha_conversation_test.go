package api

import (
	"csgclaw/internal/im"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func BenchmarkLongConversationList(b *testing.B) {
	room := im.Room{ID: "room-1", Title: "long", Members: []string{"user-admin"}}
	for i := range 10000 {
		room.Messages = append(room.Messages, im.Message{ID: fmt.Sprint("m-", i), SenderID: "user-admin", Content: "test", CreatedAt: time.Unix(int64(i+1), 0), Metadata: map[string]any{"csgclaw": map[string]any{"delivery_kind": "final"}}})
	}
	h := &Handler{im: im.NewServiceFromBootstrap(im.Bootstrap{CurrentUserID: "user-admin", Users: []im.User{{ID: "user-admin", Role: "admin"}}, Rooms: []im.Room{room}})}
	req := httptest.NewRequest("GET", "/api/v1/conversations", nil)
	b.ReportAllocs()
	for b.Loop() {
		w := httptest.NewRecorder()
		h.listTaskConversations(w, req)
		if w.Code != 200 || !strings.Contains(w.Body.String(), "m-9999") {
			b.Fatal(w.Code)
		}
	}
}
