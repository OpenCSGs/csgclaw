package api

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"csgclaw/internal/apitypes"
	"github.com/google/uuid"
	"github.com/zeebo/blake3"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
)

// A custom Scion transport must provide its own file operations. Never fall
// through to a different repository or the user's account for these calls.
type scionRoomFileClient interface {
	readRoomBinary(context.Context, string, string) ([]byte, error)
	submitRoomFiles(context.Context, string, string, []scionWorkspaceBlob) (string, error)
}

func (h *Handler) withScionFileSession(ctx context.Context, repository string, run func(context.Context, scionRoomRPC, string, string) error) error {
	if h.scionRooms.connect != nil {
		return errScionAccountRequired
	}
	_, account, err := h.activeScionAccount(ctx)
	if err != nil {
		return err
	}
	conn, err := h.dialScionRoomIdentity()
	if err != nil {
		return err
	}
	defer conn.Close()
	access, _, err := exchangeScionAccount(ctx, conn, account.Token, account.Subject)
	if err != nil {
		return errScionAccountRequired
	}
	ctx = metadata.NewOutgoingContext(ctx, metadata.Pairs("authorization", "Bearer "+access))
	repo, err := scionIdentityRepository(ctx, conn, repository)
	if err != nil || scionIdentityRepoKey(repo) != scionIdentityRepoKey(repository) {
		return errScionAccountRequired
	}
	return run(ctx, conn, repo, account.Subject)
}

func readScionBlob(ctx context.Context, conn grpc.ClientConnInterface, repo, revision, path string) ([]byte, error) {
	stream, err := conn.NewStream(ctx, &grpc.StreamDesc{ServerStreams: true}, "/scion.v1.QueryService/ReadFile", grpc.ForceCodec(scionProtoCodec{}))
	if err != nil {
		return nil, err
	}
	req := scionProtoString(scionProtoString(scionProtoString(nil, 1, repo), 2, revision), 3, path)
	if err = stream.SendMsg(&req); err != nil {
		return nil, err
	}
	if err = stream.CloseSend(); err != nil {
		return nil, err
	}
	var data bytes.Buffer
	for {
		var msg []byte
		if err = stream.RecvMsg(&msg); err != nil {
			return nil, err
		}
		chunk := scionProtoField(msg, 3)
		if scionProtoNumber(msg, 2) != uint64(data.Len()) || len(chunk)+data.Len() > scionWorkspaceFileBytes || scionProtoNumber(msg, 5) > scionWorkspaceFileBytes {
			return nil, errors.New("invalid or oversized Scion file")
		}
		data.WriteString(chunk)
		if scionProtoNumber(msg, 4) != 0 {
			if total := scionProtoNumber(msg, 5); total != 0 && total != uint64(data.Len()) {
				return nil, io.ErrUnexpectedEOF
			}
			if err = stream.RecvMsg(&msg); err != io.EOF {
				return nil, errors.New("incomplete Scion file stream")
			}
			return data.Bytes(), nil
		}
	}
}

func (h *Handler) serveScionBinary(w http.ResponseWriter, r *http.Request, room apitypes.Room, c scionClient) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	q := r.URL.Query()
	revision, file := q.Get("revision"), q.Get("path")
	if !room.IsScion() || !slices.Contains(room.Members, h.im.CurrentUserID()) {
		http.Error(w, "room access required", 403)
		return
	}
	result, err := browseScion(ctx, c, "read", revision, file)
	if err != nil || !result.(scionText).Binary {
		http.Error(w, "binary file unavailable", 404)
		return
	}
	var data []byte
	if client, ok := c.(scionRoomFileClient); ok {
		data, err = client.readRoomBinary(ctx, revision, file)
	} else {
		err = h.withScionFileSession(ctx, room.ScionRepository, func(ctx context.Context, conn scionRoomRPC, repo, _ string) error {
			var e error
			data, e = readScionBlob(ctx, conn, repo, revision, file)
			return e
		})
	}
	if err != nil || len(data) > scionWorkspaceFileBytes {
		http.Error(w, "cannot read Scion file", 502)
		return
	}
	kind := http.DetectContentType(data)
	if !strings.HasPrefix(kind, "image/") && kind != "application/pdf" {
		kind = "application/octet-stream"
	}
	w.Header().Set("Content-Type", kind)
	w.Header().Set("Content-Disposition", "attachment")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Write(data)
}

func (h *Handler) handleScionAttachmentCommit(w http.ResponseWriter, r *http.Request) {
	room, ok := h.scionRoomForUser(w, r)
	if !ok {
		return
	}
	var in struct {
		Message    string `json:"message_id"`
		Repository string `json:"repository"`
		Branch     string `json:"branch"`
	}
	user := h.im.CurrentUserID()
	if !room.IsScion() || room.Archived || user == "" || !slices.Contains(room.Members, user) {
		writeCodedAPIError(w, 403, "scion_access", "active room membership required")
		return
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in) != nil || in.Message == "" || in.Branch == "" || in.Repository != room.ScionRepository {
		http.Error(w, "invalid attachment submission", 400)
		return
	}
	var attachments []apitypes.MessageAttachment
	for _, msg := range room.Messages {
		if msg.ID == in.Message && msg.SenderID == user {
			attachments = msg.Attachments
			break
		}
	}
	if len(attachments) == 0 || len(attachments) > scionWorkspaceFileLimit {
		http.Error(w, "message attachments unavailable", 404)
		return
	}
	files := make([]scionWorkspaceBlob, 0, len(attachments))
	names := map[string]bool{}
	var total int64
	for _, a := range attachments {
		file, err := h.im.RoomAttachmentFile(room.ID, a.ID)
		if err != nil || file.IsWorkspaceFile() {
			http.Error(w, "stored attachment required", 404)
			return
		}
		name := file.SafeName
		if name == "" || strings.HasPrefix(name, ".") || strings.ContainsAny(name, "/\\\x00\r\n") || names[name] {
			writeCodedAPIError(w, 409, "scion_conflict", "invalid or duplicate attachment name")
			return
		}
		names[name] = true
		f, err := file.Open()
		if err != nil {
			http.Error(w, "attachment unavailable", 404)
			return
		}
		defer f.Close()
		stat, err := f.Stat()
		if err != nil || !stat.Mode().IsRegular() || stat.Size() != a.SizeBytes || stat.Size() > scionWorkspaceFileBytes || total+stat.Size() > scionWorkspaceTotalBytes {
			writeCodedAPIError(w, 413, "scion_size", "invalid attachment size")
			return
		}
		total += stat.Size()
		blob := scionWorkspaceBlob{path: name, size: stat.Size(), data: f}
		digest := blake3.New()
		if _, err = io.CopyN(digest, f, blob.size); err != nil {
			http.Error(w, "attachment read failed", 500)
			return
		}
		copy(blob.hash[:], digest.Sum(nil))
		files = append(files, blob)
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	c, err := h.connectScion(ctx, room)
	if err != nil {
		writeCodedAPIError(w, 403, "scion_access", "Scion access required")
		return
	}
	defer c.Close()
	refs, err := scionBranches(ctx, c)
	if err != nil {
		writeCodedAPIError(w, 502, "scion_offline", "cannot read branches")
		return
	}
	branch := room.ScionBranch
	if branch == "" {
		branch = refs.Default
	}
	base := refs.Tip(branch)
	if branch != in.Branch || !scionRevision.MatchString(base) {
		http.Error(w, "room branch changed", 409)
		return
	}
	dir, err := browseScion(ctx, c, "list", base, "")
	if err != nil {
		writeCodedAPIError(w, 502, "scion_offline", "cannot read directory")
		return
	}
	for _, entry := range dir.(scionDirectory).Entries {
		if names[entry.Name] {
			writeCodedAPIError(w, 409, "scion_conflict", "file already exists")
			return
		}
	}
	var revision string
	if client, ok := c.(scionRoomFileClient); ok {
		revision, err = client.submitRoomFiles(ctx, branch, base, files)
	} else {
		err = h.withScionFileSession(ctx, room.ScionRepository, func(ctx context.Context, conn scionRoomRPC, repo, author string) error {
			parent, e := hex.DecodeString(strings.TrimPrefix(base, "c1"))
			if e != nil || len(parent) != 32 || !strings.HasPrefix(base, "c1") {
				return errors.New("invalid changeset")
			}
			if e = uploadScionWorkspaceBlobs(ctx, conn, repo, files, ctx.Err); e != nil {
				return e
			}
			id, e := uuid.NewV7()
			if e != nil {
				return e
			}
			revision, e = createScionBlobCommit(ctx, conn, repo, author, "Add CSGClaw message attachments", parent, id, files)
			if e != nil {
				return e
			}
			var landed scionWorkspaceLand
			if e = c.Call(ctx, "land", map[string]any{"changeset": revision, "branch": branch, "fast_forward_only": true, "request_id": id.String()}, &landed); e != nil {
				return e
			}
			if landed.Rebased || landed.Tip != revision || landed.Branch != branch {
				return errors.New("unconfirmed branch update")
			}
			return nil
		})
	}
	if errors.Is(err, errScionAccountRequired) {
		writeCodedAPIError(w, 403, "scion_access", "Scion access required")
		return
	}
	if err != nil || !scionRevision.MatchString(revision) {
		http.Error(w, "attachment submission failed", 502)
		return
	}
	writeJSON(w, 200, map[string]string{"branch": branch, "revision": revision})
}
