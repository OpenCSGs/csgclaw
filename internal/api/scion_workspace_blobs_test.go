package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/apps"
	"csgclaw/internal/im"
	"csgclaw/internal/taskconfig"
	"github.com/zeebo/blake3"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
)

// Exercise the actual wire messages, including the handoff from Scion Core
// (binary object IDs) to MCP (text IDs). Never use a live repository.
type workspaceWriteRPC struct {
	scionRoomRPCFake
	upload *workspaceUpload
}

func (r workspaceWriteRPC) NewStream(ctx context.Context, desc *grpc.StreamDesc, method string, _ ...grpc.CallOption) (grpc.ClientStream, error) {
	md, _ := metadata.FromOutgoingContext(ctx)
	if method != "/scion.v1.WriteService/UploadBlobs" || !desc.ClientStreams || strings.Join(md.Get("authorization"), "") != "Bearer agent-access" {
		return nil, errors.New("unexpected stream or authorization")
	}
	r.upload.reply = nil
	r.upload.partial.Reset()
	return r.upload, nil
}

type workspaceUpload struct {
	grpc.ClientStream
	data    map[string]string
	partial bytes.Buffer
	chunks  []int
	reply   []byte
	fail    bool
}

func (s *workspaceUpload) SendMsg(msg any) error {
	raw := *msg.(*[]byte)
	data, id := scionProtoField(raw, 4), scionProtoField(raw, 2)
	if scionProtoField(raw, 1) != "user/acme/demo" || len(data) > 1<<20 || scionProtoNumber(raw, 3) != uint64(s.partial.Len()) {
		return errors.New("invalid upload offset, chunk size or repository")
	}
	s.chunks = append(s.chunks, len(data))
	s.partial.WriteString(data)
	if scionProtoNumber(raw, 5) != 1 {
		return nil
	}
	hash := blake3.Sum256(s.partial.Bytes())
	if id != "\x01\x01"+string(hash[:]) {
		return errors.New("uploaded bytes differ from blob ID")
	}
	s.data[id] = s.partial.String()
	s.partial.Reset()
	s.reply = scionProtoString(s.reply, 1, id)
	return nil
}
func (s *workspaceUpload) CloseSend() error { return nil }
func (s *workspaceUpload) RecvMsg(out any) error {
	if s.fail {
		return errors.New("private upload error with agent-access")
	}
	*out.(*[]byte) = s.reply
	return nil
}

type workspaceBlobRepo struct {
	*testScion
	tip, requestID string
	lands          int
}

func (s *workspaceBlobRepo) Call(ctx context.Context, name string, args map[string]any, dest any) error {
	switch name {
	case "commit", "read_file":
		return errors.New("mixed delivery used the text channel")
	case "land":
		branch := args["branch"].(string)
		key := args["request_id"].(string)
		if !strings.HasPrefix(branch, "task/csgclaw-") || s.branches[branch] != s.branches["trunk"] ||
			args["changeset"] != s.tip || args["fast_forward_only"] != true || s.publications[s.tip] == nil ||
			key == "" || s.requestID != "" && key != s.requestID {
			return errors.New("unexpected land")
		}
		s.requestID = key
		s.lands++
		if s.landDenied {
			return errors.New("land unavailable")
		}
		s.branches[branch] = s.tip
		if s.loseCommitReply {
			return errors.New("land response lost")
		}
		*dest.(*scionWorkspaceLand) = scionWorkspaceLand{Branch: branch, Tip: s.tip}
		return nil
	case "list_dir":
		dir := args["path"].(string)
		var entries []map[string]any
		for file, data := range s.files {
			subdir, base := path.Split(file)
			if strings.TrimSuffix(subdir, "/") != dir {
				continue
			}
			id := fmt.Sprintf("b1%x", blake3.Sum256([]byte(data)))
			if s.mismatch && strings.HasSuffix(file, ".docx") {
				id = "b1" + strings.Repeat("0", 64)
			}
			entries = append(entries, map[string]any{"name": base, "kind": "file", "id": id, "size": len(data)})
		}
		raw, _ := json.Marshal(map[string]any{"revision": s.tip, "path": dir, "entries": entries})
		return json.Unmarshal(raw, dest)
	default:
		return s.testScion.Call(ctx, name, args, dest)
	}
}

func TestScionWorkspaceMixedDelivery(t *testing.T) {
	t.Run("first attempt", func(t *testing.T) { testScionWorkspaceMixedDelivery(t, false) })
	t.Run("retry", func(t *testing.T) { testScionWorkspaceMixedDelivery(t, true) })
}

func testScionWorkspaceMixedDelivery(t *testing.T, retry bool) {
	h, _, remote := repositoryTestRoom(t)
	root := t.TempDir()
	room, err := h.im.CreateRoom(im.CreateRoomRequest{
		Title: "Reports", Type: apitypes.RoomTypeScion, CreatorID: "admin",
		CoordinatorID: "manager", MemberIDs: []string{"manager", "dev"}, ScionRepository: "acme/demo",
		Configuration: &taskconfig.Config{WorkspaceDir: root},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "draft", "docs"), 0700); err != nil {
		t.Fatal(err)
	}
	const report = "docs/调研报告.docx"
	binary := "PK\x03\x04\x00\xff" + strings.Repeat("x", 2<<20)
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, "draft", name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(report, binary)
	write("docs/report.md", "正文")
	write("review.md", "comments")
	write("other", "not selected")

	repo := &workspaceBlobRepo{testScion: remote, tip: "c1" + strings.Repeat("62", 32)}
	base := "c1" + strings.Repeat("61", 32)
	repo.branches["trunk"] = base
	repo.issues[12] = scionIssue{Number: 12, State: "open", Lane: "ready"}
	h.scionRooms.agentConnect = func(context.Context, string, string) (scionClient, error) { return repo, nil }
	h.scionRooms.connect = func(ctx context.Context, room apitypes.Room) (scionClient, error) {
		return h.openScionAgentSession(ctx, room.ScionRepository, apps.ScionRoomIdentity{
			Repository: room.ScionRepository, Subject: "agent:dev", Token: "agent-fixture", MaxAction: "land",
		})
	}
	upload := &workspaceUpload{data: map[string]string{}}
	rpc := workspaceWriteRPC{upload: upload}
	var creation string
	rpc.invoke = func(ctx context.Context, method string, raw []byte) []byte {
		md, _ := metadata.FromOutgoingContext(ctx)
		if method != "/scion.v1.AuthService/ExchangeToken" && strings.Join(md.Get("authorization"), "") != "Bearer agent-access" {
			t.Fatal("missing delegated Agent authorization")
		}
		switch method {
		case "/scion.v1.AuthService/ExchangeToken":
			if scionProtoField(raw, 1) != "agent-fixture" {
				t.Fatal("wrong identity")
			}
			reply := scionProtoString(scionProtoString(nil, 1, "agent-access"), 3, "agent:dev")
			return scionProtoUint(reply, 2, uint64(time.Now().Add(time.Hour).UnixMilli()))
		case "/scion.v1.RepoService/GetRepo":
			return scionProtoString(nil, 1, string(scionProtoString(nil, 1, "user/acme/demo")))
		case "/scion.v1.WriteService/CreateChangeset":
			if retry && creation == "" {
				creation = string(raw)
				return nil // The server created the commit but its reply was lost.
			}
			if retry && string(raw) != creation {
				t.Fatal("changed the creation request after a lost response")
			}
			spec := []byte(scionProtoField(raw, 3))
			if scionProtoField(raw, 1) != "user/acme/demo" || scionProtoField(raw, 2) == "" ||
				scionProtoField(spec, 1) != "\x01\x03"+strings.Repeat("a", 32) || len(scionProtoField(spec, 5)) != 16 {
				t.Fatal("wrong repository, parent or changeset identity")
			}
			repo.files = make(map[string]string)
			for _, change := range scionRepeatedStrings(spec, 6) {
				put := []byte(scionProtoField([]byte(change), 2))
				body, ok := upload.data[scionProtoField(put, 2)]
				if !ok || scionProtoNumber(put, 1) != 1 || scionProtoNumber(put, 3) != uint64(len(body)) {
					t.Fatal("invalid file change")
				}
				repo.files[scionProtoField([]byte(change), 1)] = body
			}
			repo.commits++
			repo.publications = map[string]map[string]any{repo.tip: {"id": repo.tip, "parents": []string{base}, "message": scionProtoField(spec, 4)}}
			return scionProtoString(nil, 1, "\x01\x03"+strings.Repeat("b", 32))
		default:
			t.Fatalf("unexpected RPC %s", method)
			return nil
		}
	}
	h.scionRooms.dialIdentity = func() (scionRoomRPC, error) { return rpc, nil }
	if _, err := h.scionConversation(t.Context(), room.ID, "dev", scionWorkInput{Operation: "claim", Number: 12}, false); err != nil {
		t.Fatal(err)
	}
	in := scionWorkInput{Operation: "deliver", Number: 12, Revision: base, WorkspaceSubdir: "draft", WorkspaceFiles: []string{"review.md", report, "docs/report.md"}}
	deliver := func() (any, error) { return h.scionConversation(t.Context(), room.ID, "dev", in, false) }
	wantLands := 1
	if retry {
		wantLands = 2
		upload.fail = true
		if _, err := deliver(); err == nil || strings.Contains(err.Error(), "agent-access") || repo.commits != 0 || repo.lands != 0 {
			t.Fatalf("upload error exposed or ignored: %v", err)
		}
		upload.fail = false
		if _, err := deliver(); err == nil || creation == "" || repo.lands != 0 {
			t.Fatalf("landed an unconfirmed changeset: %v", err)
		}
		repo.landDenied = true
		if _, err := deliver(); err == nil || repo.commits != 1 || repo.lands != 1 {
			t.Fatalf("expected an unpublished changeset: %v", err)
		}
		repo.landDenied, repo.loseCommitReply = false, true
		if _, err := deliver(); err == nil || repo.lands != 2 || repo.reviews != 0 {
			t.Fatalf("expected a lost land response: %v", err)
		}
		write(report, "PK\x03\x04\x00\xfe"+binary[6:])
		if _, err := deliver(); err == nil || !strings.Contains(err.Error(), "original workspace_files") {
			t.Fatalf("changed binary snapshot accepted: %v", err)
		}
		write(report, binary)
		repo.mismatch = true
		if _, err := deliver(); err == nil || !strings.Contains(err.Error(), report) || repo.reviews != 0 || len(repo.issues[12].Progress) != 0 {
			t.Fatalf("corrupt binary not detected before review: %v", err)
		}
		repo.mismatch = false
	}
	in.WorkspaceFiles = []string{report, "docs/report.md", "review.md"}
	for range 2 {
		got, err := deliver()
		if err != nil || got.(scionIssue).WorkspaceReview != 1 || got.(scionIssue).WorkspaceCommit != repo.tip {
			t.Fatalf("delivery not confirmed: %v", err)
		}
	}
	if len(repo.files) != 3 || len(upload.data) != 3 || repo.files[report] != binary || repo.files["docs/report.md"] != "正文" || repo.files["review.md"] != "comments" ||
		repo.branches["trunk"] != base || repo.commits != 1 || repo.reviews != 1 || repo.lands != wantLands {
		t.Fatal("unexpected content, branch or retry count")
	}
}

func TestScionWorkspaceChunks(t *testing.T) {
	root := t.TempDir()
	room := apitypes.Room{Configuration: &taskconfig.Config{WorkspaceDir: root}}
	names := []string{"a", "b", "c", "d"}
	content := []string{"", strings.Repeat("x", 1<<20), strings.Repeat("y", (2<<20)+17), strings.Repeat("x", 1<<20)}
	for i, name := range names {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content[i]), 0600); err != nil {
			t.Fatal(err)
		}
	}
	files, err := readScionWorkspaceFiles(room, scionIssue{}, scionWorkInput{WorkspaceFiles: names})
	if err != nil {
		t.Fatal(err)
	}
	defer files.close()
	if len(files.blobs) != 4 || files.staging == nil {
		t.Fatal("expected four files in one staged batch")
	}
	if err := os.WriteFile(filepath.Join(root, "c"), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx := metadata.NewOutgoingContext(t.Context(), metadata.Pairs("authorization", "Bearer agent-access"))
	upload := &workspaceUpload{data: map[string]string{}}
	rpc := workspaceWriteRPC{upload: upload}
	if err := uploadScionWorkspaceBlobs(ctx, rpc, "user/acme/demo", files.blobs, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(upload.chunks, []int{0, 1 << 20, 1 << 20, 1 << 20, 17}) {
		t.Fatalf("unexpected chunks: %v", upload.chunks)
	}
	for i, file := range files.blobs {
		if data, ok := upload.data[file.wireID()]; !ok || data != content[i] {
			t.Fatalf("incorrect snapshot for %q", file.path)
		}
	}
	tmp := files.staging.Name()
	files.close()
	if _, err := os.Stat(tmp); !os.IsNotExist(err) {
		t.Fatal("temporary snapshot not removed")
	}
}
