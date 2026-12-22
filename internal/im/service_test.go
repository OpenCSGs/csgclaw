package im

import (
	"bufio"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/assets"
)

func TestNewServicePreservesRunningVideoGenerationForRecovery(t *testing.T) {
	state := DefaultBootstrap()
	state.Rooms = []Room{{ID: "room-video", Messages: []Message{{
		ID:       "video-status",
		Metadata: map[string]any{"video_generation": map[string]any{"id": "call-1", "state": "generating", "upstream_id": "video-1"}},
	}}}}
	service := NewServiceFromBootstrap(state)
	rooms := service.ListRooms()
	if len(rooms) != 1 {
		t.Fatalf("rooms = %#v", rooms)
	}
	task, _ := rooms[0].Messages[0].Metadata["video_generation"].(map[string]any)
	if task["state"] != "generating" || task["error"] != nil || task["upstream_id"] != "video-1" {
		t.Fatalf("video generation metadata = %#v", task)
	}
}

func TestEnsureWorkerUserCreatesUserAndBootstrapRoom(t *testing.T) {
	svc := NewService()

	user, room, err := svc.EnsureAgentUser(EnsureAgentUserRequest{
		ID:   "u-alice",
		Name: "Alice",
		Role: "Worker",
	})
	if err != nil {
		t.Fatalf("EnsureWorkerUser() error = %v", err)
	}
	if user.ID != "user-alice" || user.Name != "Alice" {
		t.Fatalf("EnsureWorkerUser() user = %+v, want id/name set", user)
	}
	if room == nil {
		t.Fatal("EnsureWorkerUser() room = nil, want bootstrap room")
	}
	if !room.IsDirect {
		t.Fatalf("EnsureWorkerUser() room.IsDirect = %v, want true", room.IsDirect)
	}
	if len(room.Members) != 2 || !containsUserIDInRoom(*room, "admin") || !containsUserIDInRoom(*room, "u-alice") {
		t.Fatalf("EnsureWorkerUser() room members = %+v, want admin and worker", room.Members)
	}
}

func TestAgentNameMentionUsesLongestMatchingName(t *testing.T) {
	svc, err := NewServiceFromPath(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	short, _, err := svc.EnsureAgentUser(EnsureAgentUserRequest{ID: "agent-short", Name: "QA"})
	if err != nil {
		t.Fatal(err)
	}
	long, _, err := svc.EnsureAgentUser(EnsureAgentUserRequest{ID: "agent-long", Name: "QA 团队 (v2) 🚀"})
	if err != nil {
		t.Fatal(err)
	}
	room, err := svc.CreateRoom(CreateRoomRequest{Title: "QA", CreatorID: AdminUserID, MemberIDs: []string{short.ID, long.ID}})
	if err != nil {
		t.Fatal(err)
	}
	content := `@"tests/@QA/notes.txt" @qa 团队 (v2) 🚀，然后 @QA`
	msg, err := svc.CreateMessage(CreateMessageRequest{RoomID: room.ID, SenderID: AdminUserID, Content: content})
	if err != nil {
		t.Fatal(err)
	}
	want := []Mention{{ID: long.ID, Name: long.Name}, {ID: short.ID, Name: short.Name}}
	if !slices.Equal(msg.Mentions, want) {
		t.Fatalf("mentions = %+v, want %+v", msg.Mentions, want)
	}
	for _, user := range []User{short, long} {
		tagged := textForParticipantEvent(msg, canonicalIMParticipantID(user.ID))
		plain := "@" + user.Name
		if user.ID == long.ID {
			plain = "@qa 团队 (v2) 🚀"
		}
		start := strings.LastIndex(content, plain)
		want := content[:start] + fmt.Sprintf(`<at user_id="%s">%s</at>`, user.ID, user.Name) + content[start+len(plain):]
		if tagged != want {
			t.Errorf("event for %s = %q, want %q", user.ID, tagged, want)
		}
	}
}

func TestCreateMessagePersistsUserIDsAndMentionNames(t *testing.T) {
	path := filepath.Join(t.TempDir(), "im", "state.json")
	svc, err := NewServiceFromPath(path)
	if err != nil {
		t.Fatalf("NewServiceFromPath() error = %v", err)
	}
	if _, _, err := svc.EnsureAgentUser(EnsureAgentUserRequest{ID: "agent-worker", Name: "worker", Role: "worker"}); err != nil {
		t.Fatalf("EnsureAgentUser(worker) error = %v", err)
	}

	room, err := svc.CreateRoom(CreateRoomRequest{
		Title:     "Ops",
		CreatorID: "user-admin",
		MemberIDs: []string{"user-worker"},
	})
	if err != nil {
		t.Fatalf("CreateRoom() error = %v", err)
	}
	if !slices.Contains(room.Members, "user-admin") || !slices.Contains(room.Members, "user-worker") {
		t.Fatalf("room members = %+v, want user ids", room.Members)
	}
	msg, err := svc.CreateMessage(CreateMessageRequest{
		RoomID:    room.ID,
		SenderID:  "user-admin",
		MentionID: "user-worker",
		Content:   "please check",
	})
	if err != nil {
		t.Fatalf("CreateMessage() error = %v", err)
	}
	if msg.SenderID != "user-admin" {
		t.Fatalf("message sender = %q, want user-admin", msg.SenderID)
	}
	if len(msg.Mentions) != 1 || msg.Mentions[0].ID != "user-worker" || msg.Mentions[0].Name != "worker" {
		t.Fatalf("message mentions = %+v, want worker user mention", msg.Mentions)
	}
	if want := `<at user_id="user-worker">worker</at> please check`; msg.Content != want {
		t.Fatalf("message content = %q, want %q", msg.Content, want)
	}

	var persisted persistedBootstrap
	readJSONFileForTest(t, path, &persisted)
	var persistedRoom persistedRoom
	for _, candidate := range persisted.Rooms {
		if candidate.ID == room.ID {
			persistedRoom = candidate
			break
		}
	}
	if persistedRoom.ID == "" {
		t.Fatalf("persisted rooms = %+v, want room %s", persisted.Rooms, room.ID)
	}
	if got := persistedRoom.Members; !slices.Contains(got, "user-admin") || !slices.Contains(got, "user-worker") {
		t.Fatalf("persisted members = %+v, want user ids", got)
	}
	lines := readJSONLinesForTest(t, filepath.Join(filepath.Dir(path), "sessions", room.ID+".jsonl"))
	if len(lines) == 0 {
		t.Fatalf("session lines empty")
	}
	if got := stringField(lines[len(lines)-1], "sender_id"); got != "user-admin" {
		t.Fatalf("persisted sender_id = %q, want user-admin", got)
	}
	mentions := arrayOfMaps(lines[len(lines)-1]["mentions"])
	if len(mentions) != 1 || stringField(mentions[0], "id") != "user-worker" {
		t.Fatalf("persisted mentions = %+v, want user-worker", mentions)
	}
}

func TestCreateMessageOnceDeduplicatesClientMessageID(t *testing.T) {
	svc := NewService()
	room, err := svc.CreateRoom(CreateRoomRequest{
		Title:     "Idempotency",
		CreatorID: "user-admin",
	})
	if err != nil {
		t.Fatalf("CreateRoom() error = %v", err)
	}
	before, err := svc.ListMessages(room.ID)
	if err != nil {
		t.Fatalf("ListMessages(before) error = %v", err)
	}
	req := CreateMessageRequest{
		RoomID:          room.ID,
		SenderID:        "user-admin",
		Content:         "send once",
		ClientMessageID: "client-message-1",
	}
	first, created, err := svc.CreateMessageOnce(req)
	if err != nil {
		t.Fatalf("CreateMessageOnce(first) error = %v", err)
	}
	if !created {
		t.Fatal("CreateMessageOnce(first) created = false, want true")
	}
	second, created, err := svc.CreateMessageOnce(req)
	if err != nil {
		t.Fatalf("CreateMessageOnce(second) error = %v", err)
	}
	if created {
		t.Fatal("CreateMessageOnce(second) created = true, want false")
	}
	if second.ID != first.ID {
		t.Fatalf("duplicate message id = %q, want %q", second.ID, first.ID)
	}
	messages, err := svc.ListMessages(room.ID)
	if err != nil {
		t.Fatalf("ListMessages() error = %v", err)
	}
	if len(messages) != len(before)+1 {
		t.Fatalf("messages = %d, want %d after one idempotent message", len(messages), len(before)+1)
	}
}

func TestCloudMessageMetadataPersistsOnlyItsRoom(t *testing.T) {
	const cloudRoom = "cloud-room"
	const otherRoom = "other-room"
	state := DefaultBootstrap()
	state.Rooms = []Room{
		{ID: cloudRoom, CloudAgent: &apitypes.CloudAgentReference{AgentID: "agent"}, Messages: []Message{{ID: "message", SenderID: AdminUserID, Content: "continue"}}},
		{ID: otherRoom, Messages: []Message{{ID: "other", SenderID: AdminUserID, Content: "unrelated"}}},
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	if err := SaveBootstrap(path, state); err != nil {
		t.Fatal(err)
	}
	svc, err := NewServiceFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.StartThread(StartThreadRequest{RoomID: cloudRoom, RootMessageID: "message"}); err != nil {
		t.Fatal(err)
	}
	// Make the unrelated room's log unwritable without affecting the cloud room.
	otherLog := filepath.Join(dir, filepath.FromSlash(sessionRelativePath(otherRoom)))
	if err := os.Rename(otherLog, otherLog+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(otherLog, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpdateDeliveredMessageMetadata(cloudRoom, "message", AdminUserID, map[string]any{"checkpoint": "saved"}); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(otherLog); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(otherLog+".saved", otherLog); err != nil {
		t.Fatal(err)
	}
	reloaded, err := NewServiceFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	room, found := reloaded.Room(cloudRoom)
	if !found || len(room.Messages) != 1 || room.Messages[0].Metadata["checkpoint"] != "saved" {
		t.Fatal("cloud dispatch checkpoint did not survive reload")
	}
	if len(room.Threads) != 1 || len(room.Threads[0].Context) != 1 || room.Threads[0].Context[0].Metadata["checkpoint"] != "saved" {
		t.Fatal("cloud thread context did not retain updated metadata")
	}
}

func TestCreateMessageOnceRetriesAfterPersistenceFailure(t *testing.T) {
	svc := NewService()
	room, err := svc.CreateRoom(CreateRoomRequest{
		Title:     "Idempotency retry",
		CreatorID: "user-admin",
	})
	if err != nil {
		t.Fatalf("CreateRoom() error = %v", err)
	}
	before, err := svc.ListMessages(room.ID)
	if err != nil {
		t.Fatalf("ListMessages(before) error = %v", err)
	}

	dir := t.TempDir()
	blockedParent := filepath.Join(dir, "not-a-directory")
	if err := os.WriteFile(blockedParent, []byte("blocked"), 0o600); err != nil {
		t.Fatalf("WriteFile(blocked parent) error = %v", err)
	}
	svc.statePath = filepath.Join(blockedParent, "state.json")
	req := CreateMessageRequest{
		RoomID:          room.ID,
		SenderID:        "user-admin",
		Content:         "retry me",
		ClientMessageID: "client-message-retry",
	}
	if _, _, err := svc.CreateMessageOnce(req); err == nil {
		t.Fatal("CreateMessageOnce(first) error = nil, want persistence error")
	}
	afterFailure, err := svc.ListMessages(room.ID)
	if err != nil {
		t.Fatalf("ListMessages(after failure) error = %v", err)
	}
	if len(afterFailure) != len(before) {
		t.Fatalf("messages after failure = %d, want %d", len(afterFailure), len(before))
	}

	svc.statePath = filepath.Join(dir, "im", "state.json")
	createdMessage, created, err := svc.CreateMessageOnce(req)
	if err != nil {
		t.Fatalf("CreateMessageOnce(retry) error = %v", err)
	}
	if !created {
		t.Fatal("CreateMessageOnce(retry) created = false, want true")
	}
	if createdMessage.ClientMessageID != req.ClientMessageID {
		t.Fatalf("client message id = %q, want %q", createdMessage.ClientMessageID, req.ClientMessageID)
	}
	reloaded, err := NewServiceFromPath(svc.statePath)
	if err != nil {
		t.Fatalf("NewServiceFromPath() error = %v", err)
	}
	persisted, err := reloaded.ListMessages(room.ID)
	if err != nil {
		t.Fatalf("ListMessages(reloaded) error = %v", err)
	}
	if len(persisted) != len(before)+1 {
		t.Fatalf("persisted messages = %d, want %d", len(persisted), len(before)+1)
	}
}

func TestCreateMessageOnceRestoresPersistedStateAfterPartialSave(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "im", "state.json")
	svc, err := NewServiceFromPath(statePath)
	if err != nil {
		t.Fatalf("NewServiceFromPath() error = %v", err)
	}
	room, err := svc.CreateRoom(CreateRoomRequest{
		Title:     "Partial save retry",
		CreatorID: "user-admin",
	})
	if err != nil {
		t.Fatalf("CreateRoom() error = %v", err)
	}
	root, err := svc.CreateMessage(CreateMessageRequest{
		RoomID:   room.ID,
		SenderID: "user-admin",
		Content:  "thread root",
	})
	if err != nil {
		t.Fatalf("CreateMessage(root) error = %v", err)
	}
	before, err := svc.ListMessages(room.ID)
	if err != nil {
		t.Fatalf("ListMessages(before) error = %v", err)
	}

	blockedThreadDir := filepath.Join(filepath.Dir(statePath), threadsDirName, room.ID)
	if err := os.WriteFile(blockedThreadDir, []byte("blocked"), 0o600); err != nil {
		t.Fatalf("WriteFile(blocked thread dir) error = %v", err)
	}
	req := CreateMessageRequest{
		RoomID:          room.ID,
		SenderID:        "user-admin",
		Content:         "retry thread reply",
		ClientMessageID: "client-partial-save-retry",
		RelatesTo: &MessageRelation{
			RelType: RelationTypeThread,
			EventID: root.ID,
		},
	}
	if _, _, err := svc.CreateMessageOnce(req); err == nil {
		t.Fatal("CreateMessageOnce(first) error = nil, want thread persistence error")
	}

	reloaded, err := NewServiceFromPath(statePath)
	if err != nil {
		t.Fatalf("NewServiceFromPath(reload after failure) error = %v", err)
	}
	afterReload, err := reloaded.ListMessages(room.ID)
	if err != nil {
		t.Fatalf("ListMessages(after reload) error = %v", err)
	}
	if len(afterReload) != len(before) {
		t.Fatalf("messages after reload = %d, want %d", len(afterReload), len(before))
	}

	if err := os.Remove(blockedThreadDir); err != nil {
		t.Fatalf("Remove(blocked thread dir) error = %v", err)
	}
	createdMessage, created, err := svc.CreateMessageOnce(req)
	if err != nil {
		t.Fatalf("CreateMessageOnce(retry) error = %v", err)
	}
	if !created {
		t.Fatal("CreateMessageOnce(retry) created = false, want true")
	}
	if createdMessage.ClientMessageID != req.ClientMessageID {
		t.Fatalf("client message id = %q, want %q", createdMessage.ClientMessageID, req.ClientMessageID)
	}
}

func TestUpdateRoomRejectsNotifyAllForGroupRoom(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "im", "state.json")
	bus := NewBus()
	events, cancel := bus.Subscribe()
	defer cancel()
	svc, err := NewServiceFromPathWithBus(statePath, bus)
	if err != nil {
		t.Fatalf("NewServiceFromPathWithBus() error = %v", err)
	}
	if _, _, err := svc.EnsureAgentUser(EnsureAgentUserRequest{ID: "agent-worker", Name: "worker", Role: "worker"}); err != nil {
		t.Fatalf("EnsureAgentUser(worker) error = %v", err)
	}
	room, err := svc.CreateRoom(CreateRoomRequest{
		Title:     "Ops",
		CreatorID: "user-admin",
		MemberIDs: []string{"user-worker"},
	})
	if err != nil {
		t.Fatalf("CreateRoom() error = %v", err)
	}
	_ = mustReceiveEvent(t, events)

	enabled := true
	if _, err := svc.UpdateRoom(room.ID, UpdateRoomRequest{NotifyAllAgents: &enabled}); err == nil {
		t.Fatal("UpdateRoom() error = nil, want group delivery policy rejection")
	}
}

func TestCreateMessageWithAttachmentStoresObjectAndBlob(t *testing.T) {
	path := filepath.Join(t.TempDir(), "im", "state.json")
	svc, err := NewServiceFromPath(path)
	if err != nil {
		t.Fatalf("NewServiceFromPath() error = %v", err)
	}
	if _, _, err := svc.EnsureAgentUser(EnsureAgentUserRequest{ID: "agent-worker", Name: "worker", Role: "worker"}); err != nil {
		t.Fatalf("EnsureAgentUser(worker) error = %v", err)
	}
	room, err := svc.CreateRoom(CreateRoomRequest{
		Title:     "Ops",
		CreatorID: "user-admin",
		MemberIDs: []string{"user-worker"},
	})
	if err != nil {
		t.Fatalf("CreateRoom() error = %v", err)
	}

	payload, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=")
	if err != nil {
		t.Fatalf("decode PNG fixture: %v", err)
	}
	sum := sha256.Sum256(payload)
	wantSHA := hex.EncodeToString(sum[:])
	msg, err := svc.CreateMessage(CreateMessageRequest{
		RoomID:   room.ID,
		SenderID: "user-admin",
		Attachments: []MessageAttachmentUpload{{
			Name:      "diagram.png",
			MediaType: "image/png",
			Data:      payload,
		}},
	})
	if err != nil {
		t.Fatalf("CreateMessage() error = %v", err)
	}
	if msg.Content != "" {
		t.Fatalf("message content = %q, want attachment-only message", msg.Content)
	}
	if len(msg.Attachments) != 1 {
		t.Fatalf("attachments = %+v, want one attachment", msg.Attachments)
	}
	att := msg.Attachments[0]
	if att.Name != "diagram.png" || att.Kind != "image" || att.MediaType != "image/png" {
		t.Fatalf("attachment = %+v, want sanitized image metadata", att)
	}
	if att.SizeBytes != int64(len(payload)) || att.SHA256 != wantSHA {
		t.Fatalf("attachment size/sha = %d/%s, want %d/%s", att.SizeBytes, att.SHA256, len(payload), wantSHA)
	}
	if att.Width != 1 || att.Height != 1 {
		t.Fatalf("attachment dimensions = %dx%d, want 1x1", att.Width, att.Height)
	}
	if att.DownloadURL == "" || !strings.HasPrefix(att.DownloadURL, "/api/v1/attachments/") {
		t.Fatalf("download_url = %q, want API attachment URL", att.DownloadURL)
	}
	if !strings.Contains(att.DownloadURL, "?token=") {
		t.Fatalf("download_url = %q, want attachment capability token", att.DownloadURL)
	}

	objectPath := filepath.Join(filepath.Dir(path), "assets", "objects", att.ID+".json")
	var object map[string]any
	readJSONFileForTest(t, objectPath, &object)
	if stringField(object, "room_id") != room.ID || stringField(object, "message_id") != msg.ID {
		t.Fatalf("object room/message = %+v, want %s/%s", object, room.ID, msg.ID)
	}
	blobPath := filepath.Join(filepath.Dir(path), "assets", "blobs", "sha256", wantSHA[:2], wantSHA)
	if got, err := os.ReadFile(blobPath); err != nil || string(got) != string(payload) {
		t.Fatalf("blob data = %q, err=%v, want original payload", string(got), err)
	}
	if runtime.GOOS != "windows" {
		for _, privateFile := range []string{objectPath, blobPath} {
			info, err := os.Stat(privateFile)
			if err != nil {
				t.Fatalf("stat %s: %v", privateFile, err)
			}
			if got := info.Mode().Perm(); got != 0o600 {
				t.Fatalf("permissions for %s = %o, want 600", privateFile, got)
			}
		}
		assetsInfo, err := os.Stat(filepath.Join(filepath.Dir(path), "assets"))
		if err != nil {
			t.Fatalf("stat attachment assets dir: %v", err)
		}
		if got := assetsInfo.Mode().Perm(); got != 0o700 {
			t.Fatalf("attachment assets dir permissions = %o, want 700", got)
		}
	}

	workspaceRoot := t.TempDir()
	materialized, err := svc.MaterializeAttachment(
		att.ID,
		workspaceRoot,
		filepath.ToSlash(filepath.Join(".csgclaw", "attachments", room.ID, msg.ID)),
	)
	if err != nil {
		t.Fatalf("MaterializeAttachment() error = %v", err)
	}
	if materialized.WorkspacePath == "" {
		t.Fatal("MaterializeAttachment() workspace_path is empty")
	}
	materializedPath := filepath.Join(workspaceRoot, filepath.FromSlash(materialized.WorkspacePath))
	if got, err := os.ReadFile(materializedPath); err != nil || string(got) != string(payload) {
		t.Fatalf("materialized attachment = %q, err=%v, want original payload", string(got), err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(materializedPath)
		if err != nil {
			t.Fatalf("stat materialized attachment: %v", err)
		}
		if got := info.Mode().Perm(); got != 0o600 {
			t.Fatalf("materialized attachment permissions = %o, want 600", got)
		}
	}

	reloaded, err := NewServiceFromPath(path)
	if err != nil {
		t.Fatalf("NewServiceFromPath(reload) error = %v", err)
	}
	messages, err := reloaded.ListMessages(room.ID)
	if err != nil {
		t.Fatalf("ListMessages() error = %v", err)
	}
	var reloadedMsg Message
	for _, candidate := range messages {
		if candidate.ID == msg.ID {
			reloadedMsg = candidate
			break
		}
	}
	if reloadedMsg.ID == "" || len(reloadedMsg.Attachments) != 1 || reloadedMsg.Attachments[0].ID != att.ID {
		t.Fatalf("reloaded messages = %+v, want persisted attachment", messages)
	}
}

func TestCreateMessageRejectsUnsafeAttachmentName(t *testing.T) {
	path := filepath.Join(t.TempDir(), "im", "state.json")
	svc, err := NewServiceFromPath(path)
	if err != nil {
		t.Fatalf("NewServiceFromPath() error = %v", err)
	}
	room, err := svc.CreateRoom(CreateRoomRequest{Title: "Uploads", CreatorID: "user-admin"})
	if err != nil {
		t.Fatalf("CreateRoom() error = %v", err)
	}

	_, err = svc.CreateMessage(CreateMessageRequest{
		RoomID:   room.ID,
		SenderID: "user-admin",
		Attachments: []MessageAttachmentUpload{{
			Name:      "../secret.txt",
			MediaType: "text/plain",
			Data:      []byte("secret"),
		}},
	})
	if err == nil || !strings.Contains(err.Error(), "filename") || !strings.Contains(err.Error(), "unsafe") {
		t.Fatalf("CreateMessage() error = %v, want unsafe filename rejection", err)
	}
	entries, err := os.ReadDir(filepath.Join(filepath.Dir(path), "assets", "objects"))
	if err != nil {
		t.Fatalf("read attachment objects: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("attachment objects = %d, want none after rejected upload", len(entries))
	}
}

func TestClearRoomMessagesCleansAttachmentObjectsAndBlobs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "im", "state.json")
	svc, err := NewServiceFromPath(path)
	if err != nil {
		t.Fatalf("NewServiceFromPath() error = %v", err)
	}
	room, err := svc.CreateRoom(CreateRoomRequest{Title: "Uploads", CreatorID: "user-admin"})
	if err != nil {
		t.Fatalf("CreateRoom() error = %v", err)
	}
	message, err := svc.CreateMessage(CreateMessageRequest{
		RoomID:   room.ID,
		SenderID: "user-admin",
		Attachments: []MessageAttachmentUpload{{
			Name:      "note.txt",
			MediaType: "text/plain",
			Data:      []byte("cleanup me"),
		}},
	})
	if err != nil {
		t.Fatalf("CreateMessage() error = %v", err)
	}
	attachment := message.Attachments[0]
	objectPath := filepath.Join(filepath.Dir(path), "assets", "objects", attachment.ID+".json")
	blobPath := filepath.Join(filepath.Dir(path), "assets", "blobs", "sha256", attachment.SHA256[:2], attachment.SHA256)

	if _, err := svc.ClearRoomMessages(room.ID); err != nil {
		t.Fatalf("ClearRoomMessages() error = %v", err)
	}
	for _, removedPath := range []string{objectPath, blobPath} {
		if _, err := os.Stat(removedPath); !os.IsNotExist(err) {
			t.Fatalf("os.Stat(%q) error = %v, want removed attachment asset", removedPath, err)
		}
	}
}

func readJSONFileForTest(t *testing.T, path string, out any) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if err := json.Unmarshal(data, out); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
}

func readJSONLinesForTest(t *testing.T, path string) []map[string]any {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	defer file.Close()
	var out []map[string]any
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		var item map[string]any
		if err := json.Unmarshal(scanner.Bytes(), &item); err != nil {
			t.Fatalf("decode line in %s: %v", path, err)
		}
		out = append(out, item)
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scan %s: %v", path, err)
	}
	return out
}

func stringField(item map[string]any, key string) string {
	value, _ := item[key].(string)
	return strings.TrimSpace(value)
}

func arrayOfMaps(value any) []map[string]any {
	items, _ := value.([]any)
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		if mapped, ok := item.(map[string]any); ok {
			out = append(out, mapped)
		}
	}
	return out
}

func TestParticipantEventIncludesSenderDescription(t *testing.T) {
	evt := messageEventForParticipant(
		Room{ID: "room-1", Locale: "en", Members: []string{"admin", "u-dev"}},
		User{
			ID:          "admin",
			Name:        "Admin",
			Description: "Agents can @admin to ask clarifying questions.",
		},
		Message{
			ID:       "msg-1",
			SenderID: "admin",
			Content:  "please check",
		},
		"u-dev",
	)

	if evt.Sender.Description != "Agents can @admin to ask clarifying questions." {
		t.Fatalf("sender description = %q, want human prompt in participant event", evt.Sender.Description)
	}
	if evt.Locale != "en" {
		t.Fatalf("locale = %q, want en", evt.Locale)
	}
}

func TestEnsureWorkerUserRejectsDuplicateName(t *testing.T) {
	svc := NewService()
	_, _, err := svc.EnsureAgentUser(EnsureAgentUserRequest{
		ID:   "u-alice",
		Name: "Alice",
	})
	if err != nil {
		t.Fatalf("EnsureWorkerUser() first call error = %v", err)
	}

	_, _, err = svc.EnsureAgentUser(EnsureAgentUserRequest{
		ID:   "u-bob",
		Name: "alice",
	})
	if err == nil {
		t.Fatal("EnsureWorkerUser() duplicate name error = nil, want error")
	}
}

func TestListMembersReturnsRoomMembers(t *testing.T) {
	svc := NewServiceFromBootstrap(Bootstrap{
		CurrentUserID: "u-admin",
		Users: []User{
			{ID: "u-admin", Name: "Admin", Role: "admin"},
			{ID: "u-alice", Name: "Alice", Role: "worker"},
		},
		Rooms: []Room{
			{ID: "room-1", Title: "Ops", Members: []string{"u-admin", "u-alice"}},
		},
	})

	members, err := svc.ListMembers("room-1")
	if err != nil {
		t.Fatalf("ListMembers() error = %v", err)
	}
	if len(members) != 2 || members[0].ID != "user-admin" || members[1].ID != "user-alice" {
		t.Fatalf("ListMembers() = %+v, want room members in member order", members)
	}
}

func TestAddAgentToRoomSupportsRoomID(t *testing.T) {
	svc := NewService()

	_, _, err := svc.EnsureAgentUser(EnsureAgentUserRequest{
		ID:   "u-alice",
		Name: "Alice",
		Role: "Worker",
	})
	if err != nil {
		t.Fatalf("EnsureAgentUser() error = %v", err)
	}

	room, err := svc.CreateRoom(CreateRoomRequest{
		Title:     "Ops",
		CreatorID: "u-admin",
		MemberIDs: []string{"manager"},
	})
	if err != nil {
		t.Fatalf("CreateRoom() error = %v", err)
	}

	updated, err := svc.AddAgentToRoom(AddAgentToConversationRequest{
		AgentID:   "u-alice",
		RoomID:    room.ID,
		InviterID: "u-admin",
	})
	if err != nil {
		t.Fatalf("AddAgentToRoom() error = %v", err)
	}
	if !containsUserIDInRoom(updated, "u-alice") {
		t.Fatalf("AddAgentToRoom() members = %+v, want agent joined", updated.Members)
	}
	last := updated.Messages[len(updated.Messages)-1]
	if last.Event == nil || last.Event.Key != "room_members_added" || last.Event.ActorID != "user-admin" {
		t.Fatalf("AddAgentToRoom() event = %+v, want structured room_members_added by admin", last)
	}
	if len(last.Event.TargetIDs) != 1 || last.Event.TargetIDs[0] != "user-alice" {
		t.Fatalf("AddAgentToRoom() target_ids = %+v, want [user-alice]", last.Event.TargetIDs)
	}
	if last.Content != "admin invited Alice to join the room" {
		t.Fatalf("AddAgentToRoom() content = %q, want localized room_members_added content", last.Content)
	}
}

func TestCreateRoomStoresStructuredEvent(t *testing.T) {
	svc := NewService()

	room, err := svc.CreateRoom(CreateRoomRequest{
		Title:     "Ops",
		CreatorID: "u-admin",
		MemberIDs: []string{"manager"},
		Locale:    "en",
	})
	if err != nil {
		t.Fatalf("CreateRoom() error = %v", err)
	}
	if len(room.Messages) != 1 {
		t.Fatalf("CreateRoom() messages = %d, want 1", len(room.Messages))
	}
	if room.IsDirect {
		t.Fatalf("CreateRoom() room.IsDirect = %v, want false", room.IsDirect)
	}
	if room.Type != apitypes.RoomTypeFree {
		t.Fatalf("CreateRoom() room.Type = %q, want %q", room.Type, apitypes.RoomTypeFree)
	}
	if room.Locale != "en" {
		t.Fatalf("CreateRoom() locale = %q, want en", room.Locale)
	}
	got := room.Messages[0]
	if got.Kind != MessageKindEvent || got.Event == nil || got.Event.Key != "room_created" || got.Event.ActorID != "user-admin" || got.Event.Title != "Ops" {
		t.Fatalf("CreateRoom() event = %+v, want structured room_created event", got)
	}
	if got.Content != "admin created the room" {
		t.Fatalf("CreateRoom() content = %q, want localized room_created content", got.Content)
	}
}

func TestRoomMutationsPublishRoomEvents(t *testing.T) {
	bus := NewBus()
	events, cancel := bus.Subscribe()
	defer cancel()

	svc := NewServiceFromBootstrapWithBus(Bootstrap{
		CurrentUserID: "u-admin",
		Users: []User{
			{ID: "u-admin", Name: "admin"},
			{ID: "u-dev", Name: "dev"},
			{ID: "u-qa", Name: "qa"},
		},
	}, bus)

	room, err := svc.CreateRoom(CreateRoomRequest{
		Title:     "Ops",
		CreatorID: "u-admin",
		MemberIDs: []string{"u-dev"},
		Locale:    "en",
	})
	if err != nil {
		t.Fatalf("CreateRoom() error = %v", err)
	}
	created := mustReceiveEvent(t, events)
	if created.Type != EventTypeRoomCreated || created.RoomID != room.ID || created.Room == nil {
		t.Fatalf("created event = %+v, want room.created for %s", created, room.ID)
	}
	if !containsUserIDInRoom(*created.Room, "u-dev") {
		t.Fatalf("created room members = %+v, want u-dev", created.Room.Members)
	}

	updated, err := svc.AddRoomMembers(AddRoomMembersRequest{
		RoomID:    room.ID,
		InviterID: "u-admin",
		UserIDs:   []string{"u-qa"},
		Locale:    "en",
	})
	if err != nil {
		t.Fatalf("AddRoomMembers() error = %v", err)
	}
	added := mustReceiveEvent(t, events)
	if added.Type != EventTypeRoomMembersAdded || added.RoomID != room.ID || added.Room == nil {
		t.Fatalf("added event = %+v, want room.members_added for %s", added, room.ID)
	}
	if !containsUserIDInRoom(*added.Room, "u-qa") {
		t.Fatalf("added room members = %+v, want u-qa", added.Room.Members)
	}

	_, err = svc.RemoveRoomMembers(AddRoomMembersRequest{
		RoomID:    room.ID,
		InviterID: "u-admin",
		UserIDs:   []string{"u-qa"},
		Locale:    "en",
	})
	if err != nil {
		t.Fatalf("RemoveRoomMembers() error = %v", err)
	}
	removed := mustReceiveEvent(t, events)
	if removed.Type != EventTypeRoomMembersRemoved || removed.RoomID != updated.ID || removed.Room == nil {
		t.Fatalf("removed event = %+v, want room.members_removed for %s", removed, updated.ID)
	}
	if containsUserIDInRoom(*removed.Room, "u-qa") {
		t.Fatalf("removed room members = %+v, want u-qa removed", removed.Room.Members)
	}
}

func TestCreateMessagePrefixesMentionTag(t *testing.T) {
	svc := NewServiceFromBootstrap(Bootstrap{
		CurrentUserID: "u-admin",
		Users: []User{
			{ID: "u-admin", Name: "admin"},
			{ID: "u-dev", Name: "dev"},
			{ID: "manager", Name: "manager"},
		},
		Rooms: []Room{
			{ID: "room-1", Title: "Ops", Members: []string{"u-admin", "u-dev", "manager"}},
		},
	})

	message, err := svc.CreateMessage(CreateMessageRequest{
		RoomID:    "room-1",
		SenderID:  "u-admin",
		Content:   "hi",
		MentionID: "u-dev",
	})
	if err != nil {
		t.Fatalf("CreateMessage() error = %v", err)
	}
	if message.Content != `<at user_id="user-dev">dev</at> hi` {
		t.Fatalf(`CreateMessage() content = %q, want <at user_id="user-dev">dev</at> hi`, message.Content)
	}
	if len(message.Mentions) != 1 || message.Mentions[0].ID != "user-dev" || message.Mentions[0].Name != "dev" {
		t.Fatalf("CreateMessage() mentions = %+v, want [user-dev]", message.Mentions)
	}
}

func TestCreateMessageKeepsMentionAfterSlashCommandPrefix(t *testing.T) {
	svc := NewServiceFromBootstrap(Bootstrap{
		CurrentUserID: "u-admin",
		Users: []User{
			{ID: "u-admin", Name: "admin"},
			{ID: "u-dev", Name: "dev"},
		},
		Rooms: []Room{
			{ID: "room-1", Title: "Ops", Members: []string{"u-admin", "u-dev"}},
		},
	})

	message, err := svc.CreateMessage(CreateMessageRequest{
		RoomID:    "room-1",
		SenderID:  "u-admin",
		Content:   `<slash-command name="use-skill" arg="skill-creator"></slash-command> build it`,
		MentionID: "u-dev",
	})
	if err != nil {
		t.Fatalf("CreateMessage() error = %v", err)
	}
	want := `<slash-command name="use-skill" arg="skill-creator"></slash-command> <at user_id="user-dev">dev</at> build it`
	if message.Content != want {
		t.Fatalf("CreateMessage() content = %q, want %q", message.Content, want)
	}
	if len(message.Mentions) != 1 || message.Mentions[0].ID != "user-dev" || message.Mentions[0].Name != "dev" {
		t.Fatalf("CreateMessage() mentions = %+v, want [user-dev]", message.Mentions)
	}
}

func TestCreateMessageWithMissingMentionIDFails(t *testing.T) {
	svc := NewServiceFromBootstrap(Bootstrap{
		CurrentUserID: "u-admin",
		Users:         []User{{ID: "u-admin", Name: "admin"}},
		Rooms:         []Room{{ID: "room-1", Title: "Ops", Members: []string{"u-admin"}}},
	})

	message, err := svc.CreateMessage(CreateMessageRequest{
		RoomID:    "room-1",
		SenderID:  "u-admin",
		Content:   "hi",
		MentionID: "u-missing",
	})
	if err == nil {
		t.Fatalf("CreateMessage() error = nil, want mentioned user not found")
	}
	if message.Content != "" {
		t.Fatalf("CreateMessage() content = %q, want empty on error", message.Content)
	}
}

func TestDeliverMessageReplacesExistingMessageWithSameIDAndSender(t *testing.T) {
	svc := NewServiceFromBootstrap(Bootstrap{
		CurrentUserID: "u-admin",
		Users:         []User{{ID: "manager", Name: "manager"}},
		Rooms: []Room{{
			ID:      "room-1",
			Title:   "Ops",
			Members: []string{"manager"},
		}},
	})

	first, err := svc.DeliverMessage(DeliverMessageRequest{
		RoomID:    "room-1",
		SenderID:  "manager",
		MessageID: "act-1",
		Content:   "pending",
	})
	if err != nil {
		t.Fatalf("DeliverMessage(first) error = %v", err)
	}
	second, err := svc.DeliverMessage(DeliverMessageRequest{
		RoomID:    "room-1",
		SenderID:  "manager",
		MessageID: "act-1",
		Content:   "allowed",
	})
	if err != nil {
		t.Fatalf("DeliverMessage(second) error = %v", err)
	}

	if second.ID != first.ID || !second.CreatedAt.Equal(first.CreatedAt) {
		t.Fatalf("replacement metadata = %q/%s, want %q/%s", second.ID, second.CreatedAt, first.ID, first.CreatedAt)
	}
	messages, err := svc.ListMessages("room-1")
	if err != nil {
		t.Fatalf("ListMessages() error = %v", err)
	}
	if len(messages) != 1 || messages[0].Content != "allowed" {
		t.Fatalf("messages = %+v, want one replaced message", messages)
	}
}

func TestDeliverMessageRefreshCreatedAtMovesReplacementToLatestPosition(t *testing.T) {
	svc := NewServiceFromBootstrap(Bootstrap{
		CurrentUserID: "u-admin",
		Users:         []User{{ID: "manager", Name: "manager"}},
		Rooms:         []Room{{ID: "room-1", Title: "Ops", Type: apitypes.RoomTypeAutonomous, Members: []string{"manager"}}},
	})
	first, err := svc.DeliverMessage(DeliverMessageRequest{
		RoomID: "room-1", SenderID: "manager", MessageID: "act-1", Content: "pending", Transient: true,
		Metadata: map[string]any{"csgclaw": map[string]any{"delivery_kind": "activity"}},
	})
	if err != nil || first.RoomSequence != 0 {
		t.Fatalf("transient delivery sequence = %d, error = %v", first.RoomSequence, err)
	}
	intervening, err := svc.DeliverMessage(DeliverMessageRequest{RoomID: "room-1", SenderID: "manager", MessageID: "intervening", Content: "confirmed"})
	if err != nil || intervening.RoomSequence == 0 {
		t.Fatalf("intervening delivery sequence = %d, error = %v", intervening.RoomSequence, err)
	}
	final, err := svc.DeliverMessage(DeliverMessageRequest{RoomID: "room-1", SenderID: "manager", MessageID: "act-1", Content: "complete", RefreshCreatedAt: true})
	if err != nil {
		t.Fatalf("DeliverMessage(final) error = %v", err)
	}
	if final.CreatedAt.Before(intervening.CreatedAt) || final.RoomSequence <= intervening.RoomSequence {
		t.Fatalf("final delivery time %s and sequence %d must follow %s and %d", final.CreatedAt, final.RoomSequence, intervening.CreatedAt, intervening.RoomSequence)
	}
	messages, err := svc.ListMessages("room-1")
	if err != nil || len(messages) != 2 || messages[0].ID != intervening.ID || messages[1].ID != final.ID {
		t.Fatalf("unexpected transcript order: %+v, error = %v", messages, err)
	}
}

func TestListRoomsUsersAndMessages(t *testing.T) {
	earlier := time.Date(2026, 4, 1, 9, 0, 0, 0, time.UTC)
	later := time.Date(2026, 4, 1, 10, 0, 0, 0, time.UTC)
	svc := NewServiceFromBootstrap(Bootstrap{
		CurrentUserID: "u-admin",
		Users: []User{
			{ID: "u-zed", Name: "Zed", Role: "Worker"},
			{ID: "u-alice", Name: "Alice", Role: "Worker"},
		},
		Rooms: []Room{
			{
				ID:       "room-1",
				Title:    "First",
				Members:  []string{"u-admin", "u-alice"},
				Messages: []Message{{ID: "msg-1", SenderID: "u-admin", Content: "first", CreatedAt: earlier}},
			},
			{
				ID:       "room-2",
				Title:    "Second",
				Members:  []string{"u-admin", "u-zed"},
				Messages: []Message{{ID: "msg-2", SenderID: "u-zed", Content: "second", CreatedAt: later}},
			},
		},
	})

	rooms := svc.ListRooms()
	if len(rooms) != 2 {
		t.Fatalf("len(ListRooms()) = %d, want 2", len(rooms))
	}
	if rooms[0].ID != "room-2" || rooms[1].ID != "room-1" {
		t.Fatalf("ListRooms() order = [%s, %s], want room-2 then room-1", rooms[0].ID, rooms[1].ID)
	}

	users := svc.ListUsers()
	if len(users) != 4 {
		t.Fatalf("len(ListUsers()) = %d, want 4 including ensured admin/manager", len(users))
	}
	if users[0].Name != "admin" || users[1].Name != "Alice" || users[2].Name != "manager" || users[3].Name != "Zed" {
		t.Fatalf("ListUsers() order = [%s, %s, %s, %s], want admin, Alice, manager, Zed", users[0].Name, users[1].Name, users[2].Name, users[3].Name)
	}

	gotMessages, err := svc.ListMessages("room-1")
	if err != nil {
		t.Fatalf("ListMessages() error = %v", err)
	}
	if len(gotMessages) != 1 || gotMessages[0].ID != "msg-1" {
		t.Fatalf("ListMessages() = %+v, want msg-1", gotMessages)
	}

	if _, err := svc.ListMessages(""); err == nil {
		t.Fatal("ListMessages(\"\") error = nil, want error")
	}
	if _, err := svc.ListMessages("missing"); err == nil {
		t.Fatal("ListMessages(\"missing\") error = nil, want error")
	}
}

func TestDeleteRoomRemovesRoom(t *testing.T) {
	svc := NewServiceFromBootstrap(Bootstrap{
		CurrentUserID: "u-admin",
		Rooms: []Room{
			{ID: "room-1", Title: "Room One", Members: []string{"u-admin", "manager"}},
		},
	})

	if err := svc.DeleteRoom("room-1"); err != nil {
		t.Fatalf("DeleteRoom() error = %v", err)
	}
	if _, ok := svc.Room("room-1"); ok {
		t.Fatal("Room() ok = true, want false after delete")
	}
}

func TestDeleteRoomPreservesTranscriptWhenIndexCommitFails(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	const roomID = "room-1"
	state := DefaultBootstrap()
	state.Rooms = []Room{{
		ID:       roomID,
		Members:  []string{AdminUserID},
		Messages: []Message{{ID: "message-1", SenderID: AdminUserID, Content: "keep this transcript"}},
	}}
	if err := SaveBootstrap(path, state); err != nil {
		t.Fatal(err)
	}
	svc, err := NewServiceFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	backup := path + ".saved"
	if err := os.Rename(path, backup); err != nil {
		t.Fatal(err)
	}
	// A directory at the index path forces the final atomic rename to fail.
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := svc.DeleteRoom(roomID); err == nil {
		t.Fatal("DeleteRoom() succeeded with an unwritable index")
	}
	if _, ok := svc.Room(roomID); !ok {
		t.Fatal("room missing from memory after failed deletion")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(backup, path); err != nil {
		t.Fatal(err)
	}
	reopened, err := NewServiceFromPath(path)
	if err != nil {
		t.Fatal(err)
	}
	messages, err := reopened.ListMessages(roomID)
	if err != nil || len(messages) != 1 || messages[0].ID != "message-1" {
		t.Fatalf("reopened room messages = %#v, err = %v", messages, err)
	}
	if err := reopened.DeleteRoom(roomID); err != nil {
		t.Fatal(err)
	}
	transcript := filepath.Join(filepath.Dir(path), filepath.FromSlash(sessionRelativePath(roomID)))
	if _, err := os.Stat(transcript); !os.IsNotExist(err) {
		t.Fatalf("transcript stat after successful deletion = %v, want not exist", err)
	}
}

func TestClearRoomMessagesKeepsRoomAndAllowsLaterMessages(t *testing.T) {
	svc := NewServiceFromBootstrap(Bootstrap{
		CurrentUserID: "u-admin",
		Users:         []User{{ID: "u-admin", Name: "admin"}, {ID: "u-bot", Name: "bot"}},
		Rooms: []Room{{
			ID:      "room-1",
			Title:   "Room One",
			Members: []string{"u-admin", "u-bot"},
			Messages: []Message{
				{ID: "msg-1", SenderID: "u-admin", Content: "before"},
				{ID: "reply-1", SenderID: "u-bot", Content: "thread", RelatesTo: &MessageRelation{RelType: RelationTypeThread, EventID: "msg-1"}},
			},
			Threads: []ThreadState{{RootMessageID: "msg-1"}},
		}},
	})

	room, err := svc.ClearRoomMessages(" room-1 ")
	if err != nil {
		t.Fatalf("ClearRoomMessages() error = %v", err)
	}
	if room.ID != "room-1" || len(room.Members) != 2 {
		t.Fatalf("ClearRoomMessages() room = %+v, want room and members preserved", room)
	}
	if len(room.Messages) != 0 || len(room.Threads) != 0 {
		t.Fatalf("ClearRoomMessages() messages/threads = %d/%d, want 0/0", len(room.Messages), len(room.Threads))
	}

	late, err := svc.DeliverMessage(DeliverMessageRequest{
		RoomID:    "room-1",
		SenderID:  "u-bot",
		MessageID: "late-1",
		Content:   "after clear",
	})
	if err != nil {
		t.Fatalf("DeliverMessage(after clear) error = %v", err)
	}
	if late.ID != "late-1" {
		t.Fatalf("late message ID = %q, want late-1", late.ID)
	}
	messages, err := svc.ListMessages("room-1")
	if err != nil {
		t.Fatalf("ListMessages() error = %v", err)
	}
	if len(messages) != 1 || messages[0].ID != "late-1" {
		t.Fatalf("messages after late delivery = %+v, want late-1 only", messages)
	}
}

func TestClearRoomMessagesPersistsOnlyTargetRoomAndPublishesEvent(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	createdAt := time.Date(2026, 6, 4, 12, 0, 0, 0, time.UTC)
	state := Bootstrap{
		CurrentUserID: "u-admin",
		Users: []User{
			{ID: "u-admin", Name: "admin"},
			{ID: "u-bot", Name: "bot"},
		},
		Rooms: []Room{
			{
				ID:      "room-clear",
				Title:   "Clear",
				Members: []string{"u-admin", "u-bot"},
				Messages: []Message{
					{ID: "msg-clear", SenderID: "u-admin", Content: "before", CreatedAt: createdAt},
				},
				Threads: []ThreadState{{RootMessageID: "msg-clear"}},
			},
			{
				ID:      "room-keep",
				Title:   "Keep",
				Members: []string{"u-admin", "u-bot"},
				Messages: []Message{
					{ID: "msg-keep", SenderID: "u-bot", Content: "keep", CreatedAt: createdAt.Add(time.Minute)},
				},
			},
		},
	}
	if err := SaveBootstrap(statePath, state); err != nil {
		t.Fatalf("SaveBootstrap() error = %v", err)
	}

	keepPath := filepath.Join(dir, filepath.FromSlash(sessionRelativePath("room-keep")))
	keepBefore, err := os.ReadFile(keepPath)
	if err != nil {
		t.Fatalf("ReadFile(keep session) error = %v", err)
	}
	keepBefore = append(append([]byte(nil), keepBefore...), '\n', '\n')
	if err := os.WriteFile(keepPath, keepBefore, 0o600); err != nil {
		t.Fatalf("WriteFile(keep session) error = %v", err)
	}

	bus := NewBus()
	events, cancel := bus.Subscribe()
	defer cancel()
	svc, err := NewServiceFromPathWithBus(statePath, bus)
	if err != nil {
		t.Fatalf("NewServiceFromPathWithBus() error = %v", err)
	}

	room, err := svc.ClearRoomMessages("room-clear")
	if err != nil {
		t.Fatalf("ClearRoomMessages() error = %v", err)
	}
	if len(room.Messages) != 0 || len(room.Threads) != 0 {
		t.Fatalf("cleared room messages/threads = %d/%d, want 0/0", len(room.Messages), len(room.Threads))
	}

	evt := mustReceiveEvent(t, events)
	if evt.Type != EventTypeRoomMessagesCleared || evt.RoomID != "room-clear" || evt.Room == nil {
		t.Fatalf("event = %+v, want room.messages_cleared for room-clear", evt)
	}
	if len(evt.Room.Messages) != 0 || len(evt.Room.Threads) != 0 {
		t.Fatalf("event room messages/threads = %d/%d, want 0/0", len(evt.Room.Messages), len(evt.Room.Threads))
	}

	clearData, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(sessionRelativePath("room-clear"))))
	if err != nil {
		t.Fatalf("ReadFile(clear session) error = %v", err)
	}
	if len(clearData) != 0 {
		t.Fatalf("clear session bytes = %d, want 0", len(clearData))
	}
	keepAfter, err := os.ReadFile(keepPath)
	if err != nil {
		t.Fatalf("ReadFile(keep session after clear) error = %v", err)
	}
	if string(keepAfter) != string(keepBefore) {
		t.Fatalf("keep session was rewritten, want unrelated room session bytes preserved")
	}

	loaded, err := LoadBootstrap(statePath)
	if err != nil {
		t.Fatalf("LoadBootstrap() error = %v", err)
	}
	var loadedClear, loadedKeep *Room
	for i := range loaded.Rooms {
		switch loaded.Rooms[i].ID {
		case "room-clear":
			loadedClear = &loaded.Rooms[i]
		case "room-keep":
			loadedKeep = &loaded.Rooms[i]
		}
	}
	if loadedClear == nil || len(loadedClear.Messages) != 0 || len(loadedClear.Threads) != 0 {
		t.Fatalf("loaded cleared room = %+v, want empty messages and threads", loadedClear)
	}
	if loadedKeep == nil || len(loadedKeep.Messages) != 1 || loadedKeep.Messages[0].ID != "msg-keep" {
		t.Fatalf("loaded kept room = %+v, want msg-keep preserved", loadedKeep)
	}
}

func TestDeleteUserRemovesUserFromStateConversationsAndMessages(t *testing.T) {
	svc := NewServiceFromBootstrap(Bootstrap{
		CurrentUserID: "u-admin",
		Users: []User{
			{ID: "u-admin", Name: "admin"},
			{ID: "u-alice", Name: "Alice"},
			{ID: "u-bob", Name: "Bob"},
		},
		Rooms: []Room{
			{
				ID:      "room-group",
				Title:   "Group",
				Members: []string{"u-admin", "u-alice", "u-bob"},
				Messages: []Message{
					{ID: "msg-1", SenderID: "u-alice", Content: "hello"},
					{ID: "msg-2", SenderID: "u-bob", Content: "world"},
				},
			},
			{
				ID:       "room-dm",
				Title:    "Alice",
				IsDirect: true,
				Members:  []string{"u-admin", "u-alice"},
				Messages: []Message{{ID: "msg-3", SenderID: "u-alice", Content: "ping"}},
			},
		},
	})

	if err := svc.DeleteUser("u-alice"); err != nil {
		t.Fatalf("DeleteUser() error = %v", err)
	}
	if _, ok := svc.User("u-alice"); ok {
		t.Fatal("User() ok = true, want false after delete")
	}

	group, ok := svc.Room("room-group")
	if !ok {
		t.Fatal("Room(room-group) ok = false, want true")
	}
	if containsUserIDInRoom(group, "u-alice") {
		t.Fatalf("group members = %+v, want u-alice removed", group.Members)
	}
	if len(group.Messages) != 1 || group.Messages[0].SenderID != "user-bob" {
		t.Fatalf("group messages = %+v, want only user-bob message", group.Messages)
	}

	if _, ok := svc.Room("room-dm"); ok {
		t.Fatal("Room(room-dm) ok = true, want DM deleted after user delete")
	}
}

func TestPresentRoomKeepsTwoMemberGroupTitle(t *testing.T) {
	svc := NewServiceFromBootstrap(Bootstrap{
		CurrentUserID: "u-admin",
		Users: []User{
			{ID: "u-admin", Name: "admin"},
			{ID: "u-alice", Name: "alice"},
		},
		Rooms: []Room{
			{
				ID:       "room-1",
				Title:    "incident-war-room",
				IsDirect: false,
				Members:  []string{"u-admin", "u-alice"},
			},
		},
	})

	room, ok := svc.Room("room-1")
	if !ok {
		t.Fatal("Room(room-1) ok = false, want true")
	}
	if room.Title != "incident-war-room" {
		t.Fatalf("Room(room-1).Title = %q, want incident-war-room", room.Title)
	}
}

func TestPresentDirectRoomKeepsTitleWhenCurrentUserIsNotMember(t *testing.T) {
	svc := NewServiceFromBootstrap(Bootstrap{
		CurrentUserID: "user-manager",
		Users: []User{
			{ID: "user-manager", Name: "manager"},
			{ID: "user-admin", Name: "admin"},
			{ID: "user-agent-zaha7h", Name: "ux"},
		},
		Rooms: []Room{
			{
				ID:       "room-1",
				Title:    "ux",
				IsDirect: true,
				Members:  []string{"pt-admin-9f6195c9", "pt-agent-zaha7h-d59735ad"},
			},
		},
	})

	room, ok := svc.Room("room-1")
	if !ok {
		t.Fatal("Room(room-1) ok = false, want true")
	}
	if room.Title != "ux" {
		t.Fatalf("Room(room-1).Title = %q, want ux", room.Title)
	}
	if strings.Join(room.MemberNames, ",") != "admin,ux" {
		t.Fatalf("Room(room-1).MemberNames = %#v, want admin,ux", room.MemberNames)
	}
}

func TestAddRoomMembersRejectsCloudIdentity(t *testing.T) {
	svc := NewServiceFromBootstrap(Bootstrap{
		CurrentUserID: AdminUserID,
		Users: []User{
			{ID: AdminUserID, Name: "admin"},
			{ID: "user-worker", Name: "Worker", Role: "worker"},
			{ID: "user-relay-history", Name: "Cloud History", Role: "cloud"},
		},
		Rooms: []Room{{ID: "room-1", Members: []string{AdminUserID}}},
	})

	_, err := svc.AddRoomMembers(AddRoomMembersRequest{
		RoomID:    "room-1",
		InviterID: AdminUserID,
		UserIDs:   []string{"user-worker", "relay-history"},
	})
	if err == nil || err.Error() != "cannot invite a cloud agent to this room" {
		t.Fatalf("AddRoomMembers() error = %v, want cloud identity rejection", err)
	}
	room, _ := svc.Room("room-1")
	if !slices.Equal(room.Members, []string{AdminUserID}) {
		t.Fatalf("room members = %v after rejected invitation", room.Members)
	}
}

func TestAddRoomMembersRejectsLegacyNotifier(t *testing.T) {
	svc := NewServiceFromBootstrap(Bootstrap{
		CurrentUserID: AdminUserID,
		Users: []User{
			{ID: AdminUserID, Name: "admin"},
			{ID: "user-worker", Name: "Worker", Role: "worker"},
			{ID: "user-old", Name: "Legacy notifier", Role: "worker"},
			{ID: "user-old-role", Name: "Legacy notifier role", Role: "notifier"},
		},
		Rooms: []Room{{ID: "room-1", Members: []string{AdminUserID}}},
	})
	svc.SetLegacyNotifierLookup(func(user User) bool { return user.ID == "user-old" })

	for _, id := range []string{"user-old", "user-old-role"} {
		user, ok := svc.User(id)
		if !ok || !user.LegacyNotifier {
			t.Fatalf("User(%q) was not marked as a legacy notifier", id)
		}
		_, err := svc.AddRoomMembers(AddRoomMembersRequest{
			RoomID: "room-1", InviterID: AdminUserID, UserIDs: []string{"user-worker", id},
		})
		if err == nil || err.Error() != "cannot invite a legacy notifier to this room" {
			t.Fatalf("AddRoomMembers(%q) error = %v, want legacy notifier rejection", id, err)
		}
	}
	room, _ := svc.Room("room-1")
	if !slices.Equal(room.Members, []string{AdminUserID}) {
		t.Fatalf("room members = %v after rejected invitations", room.Members)
	}
}

func TestAddRoomMembersRejectsDirectRoom(t *testing.T) {
	svc := NewServiceFromBootstrap(Bootstrap{
		CurrentUserID: "u-admin",
		Users: []User{
			{ID: "u-admin", Name: "admin"},
			{ID: "u-alice", Name: "alice"},
			{ID: "u-bob", Name: "bob"},
		},
		Rooms: []Room{
			{
				ID:       "room-1",
				Title:    "alice",
				IsDirect: true,
				Members:  []string{"u-admin", "u-alice"},
			},
		},
	})

	_, err := svc.AddRoomMembers(AddRoomMembersRequest{
		RoomID:    "room-1",
		InviterID: "u-admin",
		UserIDs:   []string{"u-bob"},
	})
	if err == nil || !strings.Contains(err.Error(), "cannot add members to direct room") {
		t.Fatalf("AddRoomMembers() error = %v, want direct room error", err)
	}
}

func TestDeleteUserRejectsCurrentUser(t *testing.T) {
	svc := NewService()

	if err := svc.DeleteUser("u-admin"); err == nil {
		t.Fatal("DeleteUser(current user) error = nil, want error")
	}
}

func TestDeleteUserPublishesUserDeletedEvent(t *testing.T) {
	bus := NewBus()
	events, cancel := bus.Subscribe()
	defer cancel()

	svc := NewServiceFromBootstrapWithBus(Bootstrap{
		CurrentUserID: "u-admin",
		Users: []User{
			{ID: "u-admin", Name: "admin"},
			{ID: "u-alice", Name: "Alice"},
		},
	}, bus)

	if err := svc.DeleteUser("u-alice"); err != nil {
		t.Fatalf("DeleteUser() error = %v", err)
	}

	evt := mustReceiveEvent(t, events)
	if evt.Type != EventTypeUserDeleted || evt.User == nil || evt.User.ID != "user-alice" {
		t.Fatalf("event = %+v, want user_deleted for user-alice", evt)
	}
}

func TestSaveBootstrapSplitsRoomMessagesIntoSessionFiles(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	createdAt := time.Date(2026, 4, 9, 4, 31, 18, 753589000, time.UTC)

	state := Bootstrap{
		CurrentUserID: "u-admin",
		Users: []User{
			{ID: "u-admin", Name: "admin"},
			{ID: "manager", Name: "manager"},
		},
		Rooms: []Room{
			{
				ID:      "room-1775709078753586000",
				Title:   "0409-1231",
				Members: []string{"u-admin", "manager"},
				Messages: []Message{
					{
						ID:        "msg-1775709078753589000",
						SenderID:  "u-admin",
						Kind:      MessageKindEvent,
						Content:   "",
						Event:     &EventPayload{Key: "room_created"},
						CreatedAt: createdAt,
					},
				},
			},
		},
	}

	if err := SaveBootstrap(statePath, state); err != nil {
		t.Fatalf("SaveBootstrap() error = %v", err)
	}

	data, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatalf("ReadFile(state.json) error = %v", err)
	}

	var persisted struct {
		Rooms []struct {
			ID       string `json:"id"`
			Messages string `json:"messages"`
		} `json:"rooms"`
	}
	if err := json.Unmarshal(data, &persisted); err != nil {
		t.Fatalf("Unmarshal(state.json) error = %v", err)
	}
	if len(persisted.Rooms) != 1 {
		t.Fatalf("len(rooms) = %d, want 1", len(persisted.Rooms))
	}
	if persisted.Rooms[0].Messages != "sessions/room-1775709078753586000.jsonl" {
		t.Fatalf("room.messages = %q, want session path", persisted.Rooms[0].Messages)
	}
	if strings.Contains(string(data), "\"sender_id\"") {
		t.Fatalf("state.json = %s, want room messages stored out of line", string(data))
	}

	sessionPath := filepath.Join(dir, "sessions", "room-1775709078753586000.jsonl")
	sessionData, err := os.ReadFile(sessionPath)
	if err != nil {
		t.Fatalf("ReadFile(session) error = %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(sessionData)), "\n")
	if len(lines) != 1 {
		t.Fatalf("session lines = %d, want 1", len(lines))
	}

	var message Message
	if err := json.Unmarshal([]byte(lines[0]), &message); err != nil {
		t.Fatalf("Unmarshal(session line) error = %v", err)
	}
	if message.ID != "msg-1775709078753589000" {
		t.Fatalf("message.ID = %q, want saved message", message.ID)
	}
}

func TestLoadBootstrapSupportsExternalSessionFiles(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")

	stateJSON := `{
  "current_user_id": "u-admin",
  "users": [
    {"id": "u-admin", "name": "admin"},
    {"id": "manager", "name": "manager"}
  ],
  "rooms": [
    {
      "id": "room-1",
      "title": "alpha",
      "subtitle": "",
      "members": ["u-admin", "manager"],
      "messages": "sessions/room-1.jsonl"
    }
  ]
}`
	if err := os.WriteFile(statePath, []byte(stateJSON), 0o600); err != nil {
		t.Fatalf("WriteFile(state.json) error = %v", err)
	}

	sessionLine := `{"id":"msg-1","sender_id":"u-admin","kind":"message","content":"hello","created_at":"2026-04-09T04:31:18.753589Z","mentions":["manager"]}` + "\n"
	if err := os.MkdirAll(filepath.Join(dir, "sessions"), 0o755); err != nil {
		t.Fatalf("MkdirAll(sessions) error = %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sessions", "room-1.jsonl"), []byte(sessionLine), 0o600); err != nil {
		t.Fatalf("WriteFile(session) error = %v", err)
	}

	state, err := LoadBootstrap(statePath)
	if err != nil {
		t.Fatalf("LoadBootstrap() error = %v", err)
	}
	if len(state.Rooms) != 1 {
		t.Fatalf("len(Rooms) = %d, want 1", len(state.Rooms))
	}
	if len(state.Rooms[0].Messages) != 1 || state.Rooms[0].Messages[0].ID != "msg-1" {
		t.Fatalf("room.Messages = %+v, want msg-1 from session file", state.Rooms[0].Messages)
	}
}

func TestLoadBootstrapRejectsLegacyInlineMessages(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")

	stateJSON := `{
  "current_user_id": "u-admin",
  "users": [
    {"id": "u-admin", "name": "admin"},
    {"id": "manager", "name": "manager"}
  ],
  "rooms": [
    {
      "id": "room-1",
      "title": "alpha",
      "subtitle": "",
      "members": ["u-admin", "manager"],
      "messages": [
        {"id":"msg-1","sender_id":"u-admin","kind":"message","content":"hello","created_at":"2026-04-09T04:31:18.753589Z","mentions":null}
      ]
    }
  ]
}`
	if err := os.WriteFile(statePath, []byte(stateJSON), 0o600); err != nil {
		t.Fatalf("WriteFile(state.json) error = %v", err)
	}

	_, err := LoadBootstrap(statePath)
	if err == nil {
		t.Fatal("LoadBootstrap() error = nil, want legacy inline messages rejected")
	}
	if !strings.Contains(err.Error(), "decode im bootstrap") {
		t.Fatalf("LoadBootstrap() error = %v, want decode im bootstrap error", err)
	}
}

func TestEnsureBootstrapStateCreatesAdminManagerDMWhenOnlyGroupExists(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")

	state := Bootstrap{
		CurrentUserID: "u-admin",
		Users: []User{
			{ID: "u-admin", Name: "admin"},
			{ID: "manager", Name: "manager"},
			{ID: "u-alice", Name: "alice"},
		},
		Rooms: []Room{
			{
				ID:          "room-group",
				Title:       "ops",
				IsDirect:    false,
				Description: "group room",
				Members:     []string{"u-admin", "manager", "u-alice"},
			},
		},
	}
	if err := SaveBootstrap(statePath, state); err != nil {
		t.Fatalf("SaveBootstrap() error = %v", err)
	}

	if err := EnsureBootstrapState(statePath); err != nil {
		t.Fatalf("EnsureBootstrapState() error = %v", err)
	}

	loaded, err := LoadBootstrap(statePath)
	if err != nil {
		t.Fatalf("LoadBootstrap() error = %v", err)
	}

	if len(loaded.Rooms) != 2 {
		t.Fatalf("len(Rooms) = %d, want 2", len(loaded.Rooms))
	}

	var dm *Room
	for i := range loaded.Rooms {
		room := &loaded.Rooms[i]
		if room.IsDirect && len(room.Members) == 2 && containsUserIDInRoom(*room, "admin") && containsUserIDInRoom(*room, "manager") {
			dm = room
			break
		}
	}
	if dm == nil {
		t.Fatalf("Rooms = %+v, want admin-manager DM created in addition to existing group", loaded.Rooms)
	}
	if dm.Title != "admin & manager" {
		t.Fatalf("dm.Title = %q, want admin & manager", dm.Title)
	}
}

func TestEnsureBootstrapStateSetsDefaultManagerAvatar(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")

	state := Bootstrap{
		CurrentUserID: "u-admin",
		Users: []User{
			{ID: "u-admin", Name: "admin"},
			{ID: "manager", Name: "manager", Role: "manager"},
		},
	}
	if err := SaveBootstrap(statePath, state); err != nil {
		t.Fatalf("SaveBootstrap() error = %v", err)
	}

	if err := EnsureBootstrapState(statePath); err != nil {
		t.Fatalf("EnsureBootstrapState() error = %v", err)
	}

	loaded, err := LoadBootstrap(statePath)
	if err != nil {
		t.Fatalf("LoadBootstrap() error = %v", err)
	}
	manager := findUserByID(loaded.Users, ManagerUserID)
	if manager == nil {
		t.Fatalf("manager user %q not found in %+v", ManagerUserID, loaded.Users)
	}
	if manager.Avatar != assets.DefaultManagerAvatar {
		t.Fatalf("manager avatar = %q, want %q", manager.Avatar, assets.DefaultManagerAvatar)
	}
}

func TestEnsureBootstrapStateReplacesLegacyManagerAvatar(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")

	state := Bootstrap{
		CurrentUserID: "u-admin",
		Users: []User{
			{ID: "u-admin", Name: "admin"},
			{ID: "manager", Name: "manager", Role: "manager", Avatar: assets.LegacyManagerAvatarSymbol},
		},
	}
	if err := SaveBootstrap(statePath, state); err != nil {
		t.Fatalf("SaveBootstrap() error = %v", err)
	}

	if err := EnsureBootstrapState(statePath); err != nil {
		t.Fatalf("EnsureBootstrapState() error = %v", err)
	}

	loaded, err := LoadBootstrap(statePath)
	if err != nil {
		t.Fatalf("LoadBootstrap() error = %v", err)
	}
	manager := findUserByID(loaded.Users, ManagerUserID)
	if manager == nil {
		t.Fatalf("manager user %q not found in %+v", ManagerUserID, loaded.Users)
	}
	if manager.Avatar != assets.DefaultManagerAvatar {
		t.Fatalf("manager avatar = %q, want %q", manager.Avatar, assets.DefaultManagerAvatar)
	}
}

func TestEnsureBootstrapStatePreservesCustomManagerAvatar(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	customAvatar := "data:image/png;base64,custom"

	state := Bootstrap{
		CurrentUserID: "u-admin",
		Users: []User{
			{ID: "u-admin", Name: "admin"},
			{ID: "manager", Name: "manager", Role: "manager", Avatar: customAvatar},
		},
	}
	if err := SaveBootstrap(statePath, state); err != nil {
		t.Fatalf("SaveBootstrap() error = %v", err)
	}

	if err := EnsureBootstrapState(statePath); err != nil {
		t.Fatalf("EnsureBootstrapState() error = %v", err)
	}

	loaded, err := LoadBootstrap(statePath)
	if err != nil {
		t.Fatalf("LoadBootstrap() error = %v", err)
	}
	manager := findUserByID(loaded.Users, ManagerUserID)
	if manager == nil {
		t.Fatalf("manager user %q not found in %+v", ManagerUserID, loaded.Users)
	}
	if manager.Avatar != customAvatar {
		t.Fatalf("manager avatar = %q, want custom avatar %q", manager.Avatar, customAvatar)
	}
}

func findUserByID(users []User, id string) *User {
	for i := range users {
		if users[i].ID == id {
			return &users[i]
		}
	}
	return nil
}

func TestEnsureBootstrapStateMigratesMisspelledManagerReferences(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	legacyID := "man" + "ger"

	state := Bootstrap{
		CurrentUserID: legacyID,
		Users: []User{
			{ID: "u-admin", Name: "admin"},
			{ID: legacyID, Name: "manager", Role: "manager"},
		},
		Rooms: []Room{{
			ID:       "room-dm",
			Title:    "admin & manager",
			IsDirect: true,
			Members:  []string{"u-admin", legacyID},
			Messages: []Message{{
				ID:        "msg-1",
				SenderID:  legacyID,
				Content:   `<at user_id="` + legacyID + `">manager</at> hello`,
				CreatedAt: time.Now().UTC(),
				Mentions:  []Mention{{ID: legacyID, Name: "manager"}},
			}},
		}},
	}
	if err := SaveBootstrap(statePath, state); err != nil {
		t.Fatalf("SaveBootstrap() error = %v", err)
	}

	if err := EnsureBootstrapState(statePath); err != nil {
		t.Fatalf("EnsureBootstrapState() error = %v", err)
	}

	loaded, err := LoadBootstrap(statePath)
	if err != nil {
		t.Fatalf("LoadBootstrap() error = %v", err)
	}
	if loaded.CurrentUserID != "user-manager" {
		t.Fatalf("CurrentUserID = %q, want user-manager", loaded.CurrentUserID)
	}
	if _, ok := NewServiceFromBootstrap(loaded).User(legacyID); ok {
		t.Fatalf("legacy manager user %q still exists", legacyID)
	}
	room := loaded.Rooms[0]
	if !containsUserIDInRoom(room, "user-manager") || containsUserIDInRoom(room, legacyID) {
		t.Fatalf("room.Members = %+v, want manager only", room.Members)
	}
	got := room.Messages[0]
	if got.SenderID != "user-manager" || len(got.Mentions) != 1 || got.Mentions[0].ID != "user-manager" {
		t.Fatalf("message = %+v, want manager sender and mention", got)
	}
	if !strings.Contains(got.Content, `user_id="user-manager"`) || strings.Contains(got.Content, legacyID) {
		t.Fatalf("message.Content = %q, want manager mention tag", got.Content)
	}
}

func TestEnsureBootstrapStateMigratesLegacyAdminReferences(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")

	state := Bootstrap{
		CurrentUserID: "u-admin",
		Users: []User{
			{ID: "u-admin", Name: "admin", Role: "admin"},
			{ID: "manager", Name: "manager", Role: "manager"},
			{ID: "u-alice", Name: "Alice", Role: "worker"},
		},
		Rooms: []Room{{
			ID:      "room-1",
			Title:   "Ops",
			Members: []string{"u-admin", "manager", "u-alice"},
			Messages: []Message{{
				ID:        "msg-1",
				SenderID:  "u-admin",
				Event:     &EventPayload{Key: "room_created", ActorID: "u-admin", TargetIDs: []string{"u-admin"}},
				Content:   `<at user_id="u-admin">admin</at> hello`,
				CreatedAt: time.Now().UTC(),
				Mentions:  []Mention{{ID: "u-admin", Name: "admin"}},
			}},
		}},
	}
	if err := SaveBootstrap(statePath, state); err != nil {
		t.Fatalf("SaveBootstrap() error = %v", err)
	}

	if err := EnsureBootstrapState(statePath); err != nil {
		t.Fatalf("EnsureBootstrapState() error = %v", err)
	}

	loaded, err := LoadBootstrap(statePath)
	if err != nil {
		t.Fatalf("LoadBootstrap() error = %v", err)
	}
	if loaded.CurrentUserID != "user-admin" {
		t.Fatalf("CurrentUserID = %q, want user-admin", loaded.CurrentUserID)
	}
	if containsUserID(loaded.Users, "u-admin") {
		t.Fatal("legacy admin user u-admin still exists")
	}
	// Bootstrap may also create the Manager DM. Equal timestamps on Windows
	// do not establish an order between it and the migrated group.
	index := slices.IndexFunc(loaded.Rooms, func(room Room) bool { return room.ID == "room-1" })
	if index < 0 {
		t.Fatal("missing migrated room-1")
	}
	room := loaded.Rooms[index]
	if len(room.Messages) != 1 || room.Messages[0].ID != "msg-1" {
		t.Fatal("missing original message in migrated room")
	}
	if !containsUserIDInRoom(room, "user-admin") || slices.Contains(room.Members, "u-admin") {
		t.Fatalf("room.Members = %+v, want admin only", room.Members)
	}
	got := room.Messages[0]
	if got.SenderID != "user-admin" || got.Event == nil || got.Event.ActorID != "user-admin" || len(got.Event.TargetIDs) != 1 || got.Event.TargetIDs[0] != "user-admin" || len(got.Mentions) != 1 || got.Mentions[0].ID != "user-admin" {
		t.Fatalf("message = %+v, want admin sender and mention", got)
	}
	if !strings.Contains(got.Content, `user_id="user-admin"`) || strings.Contains(got.Content, "u-admin") {
		t.Fatalf("message.Content = %q, want admin mention tag", got.Content)
	}
}

func TestReloadRefreshesRoomsFromStateFile(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	initial := Bootstrap{
		CurrentUserID: "u-admin",
		Users: []User{
			{ID: "u-admin", Name: "admin", Role: "admin"},
			{ID: "manager", Name: "manager", Role: "manager"},
		},
	}
	if err := SaveBootstrap(statePath, initial); err != nil {
		t.Fatalf("SaveBootstrap() initial error = %v", err)
	}

	svc, err := NewServiceFromPath(statePath)
	if err != nil {
		t.Fatalf("NewServiceFromPath() error = %v", err)
	}
	if rooms := svc.ListRooms(); len(rooms) != 0 {
		t.Fatalf("initial rooms = %+v, want none", rooms)
	}

	updated := Bootstrap{
		CurrentUserID: "u-admin",
		Users:         initial.Users,
		Rooms: []Room{
			{
				ID:       "room-1",
				Title:    "admin & manager",
				IsDirect: true,
				Members:  []string{"u-admin", "manager"},
			},
		},
	}
	if err := SaveBootstrap(statePath, updated); err != nil {
		t.Fatalf("SaveBootstrap() updated error = %v", err)
	}

	if err := svc.Reload(); err != nil {
		t.Fatalf("Reload() error = %v", err)
	}

	rooms := svc.ListRooms()
	if len(rooms) != 1 || rooms[0].ID != "room-1" {
		t.Fatalf("rooms after reload = %+v, want room-1", rooms)
	}
}

func TestRoomIDsForMember(t *testing.T) {
	svc := NewServiceFromBootstrap(Bootstrap{
		CurrentUserID: "u-admin",
		Users: []User{
			{ID: "u-bot", Name: "Bot", Role: "Worker"},
		},
		Rooms: []Room{
			{ID: "room-a", Title: "A", Members: []string{"u-admin", "u-bot"}},
			{ID: "room-b", Title: "B", Members: []string{"u-admin"}},
		},
	})
	ids := svc.RoomIDsForMember("u-bot")
	if len(ids) != 1 || ids[0] != "room-a" {
		t.Fatalf("RoomIDsForMember(u-bot) = %#v, want [room-a]", ids)
	}
	if len(svc.RoomIDsForMember("unknown")) != 0 {
		t.Fatal("expected empty for unknown user")
	}
}

func TestMentionTagUserIDs(t *testing.T) {
	ids := MentionTagUserIDs(`<at user_id="u-agent-a">agent-a</at> hi <at user_id="u-agent-b">agent-b</at>`)
	if len(ids) != 2 || ids[0] != "u-agent-a" || ids[1] != "u-agent-b" {
		t.Fatalf("MentionTagUserIDs() = %#v, want [u-agent-a u-agent-b]", ids)
	}
	if len(MentionTagUserIDs("plain hi")) != 0 {
		t.Fatalf("MentionTagUserIDs(\"plain hi\") = %#v, want empty", MentionTagUserIDs("plain hi"))
	}
}

func TestHasMentionTagForUser(t *testing.T) {
	if !HasMentionTagForUser(`<at user_id="u-agent-a">agent-a</at>`, "u-agent-a") {
		t.Fatalf("HasMentionTagForUser() = false, want true")
	}
	if HasMentionTagForUser(`<at user_id="u-agent-a">agent-a</at>`, "u-agent-b") {
		t.Fatalf("HasMentionTagForUser(u-agent-b) = true, want false")
	}
}

func TestDeliverEventIdempotentReplaySkipsDiskRewrite(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	bus := NewBus()
	svc, err := NewServiceFromPathWithBus(statePath, bus)
	if err != nil {
		t.Fatalf("NewServiceFromPathWithBus() error = %v", err)
	}
	room, err := svc.CreateRoom(CreateRoomRequest{Title: "Ops", CreatorID: AdminUserID})
	if err != nil {
		t.Fatalf("CreateRoom() error = %v", err)
	}
	otherRoom, err := svc.CreateRoom(CreateRoomRequest{Title: "Other", CreatorID: AdminUserID})
	if err != nil {
		t.Fatalf("CreateRoom(other) error = %v", err)
	}
	req := DeliverEventRequest{
		RoomID:    room.ID,
		SenderID:  AdminUserID,
		MentionID: ManagerUserID,
		MessageID: "task:task-1:event:1",
		Content:   "任务状态已更新",
		Metadata:  map[string]any{"task_id": "task-1", "attempt": 1},
		Event:     &EventPayload{Key: "task_feedback", ActorID: AdminUserID, Title: "T1", TargetIDs: []string{ManagerUserID}},
	}
	if _, err := svc.DeliverEvent(req); err != nil {
		t.Fatalf("first DeliverEvent() error = %v", err)
	}
	sessionPath := filepath.Join(dir, "sessions", room.ID+".jsonl")
	otherPath := filepath.Join(dir, "sessions", otherRoom.ID+".jsonl")
	past := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := os.Chtimes(sessionPath, past, past); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(otherPath, past, past); err != nil {
		t.Fatal(err)
	}
	events, cancel := bus.Subscribe()
	defer cancel()
	if _, err := svc.DeliverEvent(req); err != nil {
		t.Fatalf("second DeliverEvent() error = %v", err)
	}
	info, err := os.Stat(sessionPath)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(past) {
		t.Fatalf("idempotent DeliverEvent rewrote session file: modtime=%v, want %v", info.ModTime(), past)
	}
	select {
	case evt := <-events:
		t.Fatalf("idempotent DeliverEvent published unexpected event: %+v", evt)
	default:
	}

	// Delivering a new event to room should not rewrite otherRoom's session file.
	req.MessageID = "task:task-1:event:2"
	if _, err := svc.DeliverEvent(req); err != nil {
		t.Fatalf("third DeliverEvent() error = %v", err)
	}
	otherInfo, err := os.Stat(otherPath)
	if err != nil {
		t.Fatal(err)
	}
	if !otherInfo.ModTime().Equal(past) {
		t.Fatalf("DeliverEvent rewrote unrelated room session file: modtime=%v, want %v", otherInfo.ModTime(), past)
	}
}

func TestReloadSkipsUnchangedDiskAndDetectsExternalModification(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	svc, err := NewServiceFromPathWithBus(statePath, nil)
	if err != nil {
		t.Fatalf("NewServiceFromPathWithBus() error = %v", err)
	}
	room, err := svc.CreateRoom(CreateRoomRequest{Title: "Initial", CreatorID: AdminUserID})
	if err != nil {
		t.Fatalf("CreateRoom() error = %v", err)
	}
	// Reload with no disk changes must succeed via fast path.
	if err := svc.Reload(); err != nil {
		t.Fatalf("fast-path Reload() error = %v", err)
	}
	// Mutate state.json externally (simulating another process / external edit).
	raw, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}
	updated := strings.Replace(string(raw), `"Initial"`, `"Externally Updated"`, 1)
	if err := os.WriteFile(statePath, []byte(updated), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := svc.Reload(); err != nil {
		t.Fatalf("external-change Reload() error = %v", err)
	}
	got, ok := svc.Room(room.ID)
	if !ok || got.Title != "Externally Updated" {
		t.Fatalf("after external Reload() room.Title = %q (ok=%v), want %q", got.Title, ok, "Externally Updated")
	}
}

func TestDeliverEventWriteFailureRestoresStateAndAllowsRetry(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	svc, err := NewServiceFromPathWithBus(statePath, nil)
	if err != nil {
		t.Fatalf("NewServiceFromPathWithBus() error = %v", err)
	}
	room, err := svc.CreateRoom(CreateRoomRequest{Title: "Ops", CreatorID: AdminUserID})
	if err != nil {
		t.Fatalf("CreateRoom() error = %v", err)
	}
	sessionPath := filepath.Join(dir, "sessions", room.ID+".jsonl")
	blockSessionWrite := func() {
		t.Helper()
		_ = os.Remove(sessionPath)
		if err := os.MkdirAll(sessionPath, 0o700); err != nil {
			t.Fatalf("create blocking dir at %s: %v", sessionPath, err)
		}
	}
	unblockSessionWrite := func() {
		t.Helper()
		if err := os.RemoveAll(sessionPath); err != nil {
			t.Fatalf("remove blocking dir %s: %v", sessionPath, err)
		}
	}

	// 1. Failed insert must roll back in-memory state so retrying persists durably.
	insertReq := DeliverEventRequest{
		RoomID:    room.ID,
		SenderID:  AdminUserID,
		MessageID: "task:task-1:event:1",
		Content:   "initial event",
		Event:     &EventPayload{Key: "task_feedback", ActorID: AdminUserID, Title: "T1"},
	}
	blockSessionWrite()
	if _, err := svc.DeliverEvent(insertReq); err == nil {
		t.Fatal("DeliverEvent(insert) unexpectedly succeeded while session path was blocked")
	}
	unblockSessionWrite()
	if _, err := svc.DeliverEvent(insertReq); err != nil {
		t.Fatalf("DeliverEvent(insert retry) error = %v", err)
	}
	reopened, err := NewServiceFromPathWithBus(statePath, nil)
	if err != nil {
		t.Fatalf("reopen after insert retry error = %v", err)
	}
	gotRoom, ok := reopened.Room(room.ID)
	if !ok || len(gotRoom.Messages) == 0 || gotRoom.Messages[len(gotRoom.Messages)-1].ID != insertReq.MessageID {
		t.Fatalf("reopened room missing retried insert event: %+v", gotRoom.Messages)
	}

	// 2. Failed update must roll back in-memory state so retrying persists the update durably.
	updateReq := insertReq
	updateReq.Content = "updated event"
	blockSessionWrite()
	if _, err := svc.DeliverEvent(updateReq); err == nil {
		t.Fatal("DeliverEvent(update) unexpectedly succeeded while session path was blocked")
	}
	unblockSessionWrite()
	if _, err := svc.DeliverEvent(updateReq); err != nil {
		t.Fatalf("DeliverEvent(update retry) error = %v", err)
	}
	reopenedAfterUpdate, err := NewServiceFromPathWithBus(statePath, nil)
	if err != nil {
		t.Fatalf("reopen after update retry error = %v", err)
	}
	gotRoom2, ok := reopenedAfterUpdate.Room(room.ID)
	if !ok || len(gotRoom2.Messages) == 0 || gotRoom2.Messages[len(gotRoom2.Messages)-1].Content != "updated event" {
		t.Fatalf("reopened room missing retried update content: %+v", gotRoom2.Messages)
	}
}

func TestDeleteMessageRemovesOwnMessageAndPublishesEvent(t *testing.T) {
	bus := NewBus()
	events, cancel := bus.Subscribe()
	defer cancel()
	svc := NewServiceFromBootstrapWithBus(Bootstrap{
		CurrentUserID: "u-admin",
		Users:         []User{{ID: "u-admin", Name: "Admin", Role: "admin"}},
		Rooms: []Room{{ID: "room-del", Title: "Ops", Members: []string{"u-admin"}, Messages: []Message{
			{ID: "m1", SenderID: "user-admin", Content: "排队中"},
			{ID: "m2", SenderID: "user-admin", Content: "留下"},
		}}},
	}, bus)

	if _, err := svc.DeleteMessage("room-del", "m1", "u-admin"); err != nil {
		t.Fatalf("DeleteMessage() error = %v", err)
	}
	messages, err := svc.ListMessages("room-del")
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 1 || messages[0].ID != "m2" {
		t.Fatalf("remaining messages = %+v", messages)
	}
	removed := false
	for len(events) > 0 {
		event := <-events
		if event.Type == EventTypeRoomMessagesCleared {
			t.Fatal("deleting one message must not publish room.messages_cleared")
		}
		if event.Type == EventTypeMessageDeleted && event.RoomID == "room-del" && event.Message != nil && event.Message.ID == "m1" {
			removed = true
		}
	}
	if !removed {
		t.Fatal("message.deleted event was not published")
	}
	if _, err := svc.DeleteMessage("room-del", "m1", "u-admin"); !errors.Is(err, ErrMessageNotFound) {
		t.Fatalf("second delete error = %v, want ErrMessageNotFound", err)
	}
}

func TestDeleteMessageRefusesAnotherSender(t *testing.T) {
	svc := NewServiceFromBootstrap(Bootstrap{
		CurrentUserID: "u-admin",
		Users: []User{
			{ID: "u-admin", Name: "Admin", Role: "admin"},
			{ID: "u-alice", Name: "Alice", Role: "worker"},
		},
		Rooms: []Room{{ID: "room-del", Title: "Ops", Members: []string{"u-admin", "u-alice"}, Messages: []Message{
			{ID: "m1", SenderID: "user-alice", Content: "别人的"},
		}}},
	})
	if _, err := svc.DeleteMessage("room-del", "m1", "u-admin"); !errors.Is(err, ErrMessageNotSender) {
		t.Fatalf("error = %v, want ErrMessageNotSender", err)
	}
}

func TestDeleteMessageRefusesThreadRootWithReplies(t *testing.T) {
	svc := NewServiceFromBootstrap(Bootstrap{
		CurrentUserID: "u-admin",
		Users:         []User{{ID: "u-admin", Name: "Admin", Role: "admin"}},
		Rooms: []Room{{ID: "room-del", Title: "Ops", Members: []string{"u-admin"}, Messages: []Message{
			{ID: "root", SenderID: "user-admin", Content: "线程根"},
			{ID: "reply", SenderID: "user-admin", Content: "回复", RelatesTo: &MessageRelation{RelType: RelationTypeThread, EventID: "root"}},
		}}},
	})
	if _, err := svc.DeleteMessage("room-del", "root", "u-admin"); !errors.Is(err, ErrMessageHasThreadReplies) {
		t.Fatalf("error = %v, want ErrMessageHasThreadReplies", err)
	}
	messages, _ := svc.ListMessagesWithOptions("room-del", ListMessagesOptions{IncludeThreadReplies: true})
	if len(messages) != 2 {
		t.Fatalf("refused delete changed messages: %+v", messages)
	}
}
