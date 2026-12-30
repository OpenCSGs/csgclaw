package api

import (
	"context"
	"csgclaw/internal/apitypes"
	"csgclaw/internal/im"
	"encoding/json"
	"fmt"
	"io"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

type roomFilesTestClient struct {
	*testScion
	received []byte
}

func (c *roomFilesTestClient) readRoomBinary(context.Context, string, string) ([]byte, error) {
	return c.received, nil
}
func (c *roomFilesTestClient) submitRoomFiles(ctx context.Context, branch, base string, files []scionWorkspaceBlob) (string, error) {
	if branch != "trunk" || base != c.branches["trunk"] || len(files) != 1 || files[0].path != "demo.png" {
		return "", fmt.Errorf("unexpected submission: %s %s %v", branch, base, files)
	}
	f := files[0]
	data, e := io.ReadAll(io.NewSectionReader(f.data, 0, f.size))
	c.received = data
	return strings.Repeat("b", 66), e
}
func TestScionRoomFileSubmission(t *testing.T) {
	svc, e := im.NewServiceFromPath(filepath.Join(t.TempDir(), "im", "state.json"))
	if e != nil {
		t.Fatal(e)
	}
	user := svc.CurrentUserID()
	room, e := svc.CreateRoom(im.CreateRoomRequest{Type: apitypes.RoomTypeScion, CreatorID: user, Title: "Files", ScionRepository: "acme/demo"})
	if e != nil {
		t.Fatal(e)
	}
	c := &roomFilesTestClient{testScion: &testScion{branches: map[string]string{"trunk": strings.Repeat("a", 66)}}}
	h := &Handler{im: svc}
	h.scionRooms.connect = func(context.Context, apitypes.Room) (scionClient, error) { return c, nil }
	send := func(name string) string {
		m, e := svc.CreateMessage(im.CreateMessageRequest{RoomID: room.ID, SenderID: user, Attachments: []im.MessageAttachmentUpload{{Name: name, Data: []byte("test content")}}})
		if e != nil {
			t.Fatal(e)
		}
		return m.ID
	}
	submit := func(message, branch, agent string, want int) {
		body, _ := json.Marshal(map[string]string{"message_id": message, "repository": room.ScionRepository, "branch": branch})
		req := httptest.NewRequest("POST", "/", strings.NewReader(string(body)))
		req.SetPathValue("id", room.ID)
		req.Header.Set("X-CSGClaw-Caller-Agent", agent)
		w := httptest.NewRecorder()
		h.handleScionAttachmentCommit(w, req)
		if w.Code != want {
			t.Fatalf("got %d want %d: %s", w.Code, want, w.Body.String())
		}
	}
	id := send("demo.png")
	submit(id, "trunk", "dev", 403)
	submit(id, "unrelated", "", 409)
	submit("unknown", "trunk", "", 404)
	submit(send("a.md"), "trunk", "", 409)
	if c.received != nil {
		t.Fatal("unauthorized submission")
	}
	submit(id, "trunk", "", 200)
	if string(c.received) != "test content" {
		t.Fatalf("invalid bytes %q", c.received)
	}
}
func TestScionFileReferencesForTurn(t *testing.T) {
	rev := "c1" + strings.Repeat("a", 64)
	content := fmt.Sprintf(`<scion_ref>{"repository":"acme/demo","type":"file","id":"dir/hello world.png","revision":"%s","label":"hello","url":"https://scion.opencsg.com/acme/demo/blob/%s/dir/hello%%20world.png"}</scion_ref>`, rev, rev)
	if refs := scionReferencesForTurn(content); len(refs) != 1 || refs[0]["revision"] != rev {
		t.Fatalf("lost pinned reference %v", refs)
	}
	for _, invalid := range []string{strings.Replace(content, "/blob/", "/tree/", 1), strings.ReplaceAll(content, "dir/", "../"), strings.Replace(content, rev, "main", 1)} {
		if len(scionReferencesForTurn(invalid)) != 0 {
			t.Fatal(invalid)
		}
	}
}
