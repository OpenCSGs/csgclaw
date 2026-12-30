package api

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/encoding/protowire"
)

// Only the delegated room identity may write these bytes. Use Scion Core's
// WriteService for the two operations MCP's text commit cannot express. The
// caller still lands the resulting changeset via the same Agent's MCP session.
func (h *Handler) createScionWorkspaceChangeset(ctx context.Context, c scionClient, repository string, held *conversationLease, message string, files []scionWorkspaceBlob) (string, error) {
	session, ok := c.(scionAgentSession)
	id := session.identity
	if !ok || session.readOnly || id.Token == "" || !strings.HasPrefix(id.Subject, "agent:") ||
		scionIdentityRepoKey(id.Repository) != scionIdentityRepoKey(repository) {
		return "", errors.New("binary delivery requires a writable Scion room Agent identity")
	}
	// ObjectId: algorithm 1, kind 3 (changeset), 32 bytes of digest.
	parent, err := hex.DecodeString(strings.TrimPrefix(held.base, "c1"))
	if err != nil || !strings.HasPrefix(held.base, "c1") || len(parent) != 32 {
		return "", errors.New("binary delivery requires the full Scion changeset ID")
	}
	// Leave room for a sustained 1 MiB/s transfer in addition to setup.
	var total int64
	for _, file := range files {
		total += file.size
	}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second+time.Duration(total/scionWorkspaceChunkBytes)*time.Second)
	defer cancel()
	conn, err := h.dialScionRoomIdentity()
	if err != nil {
		return "", errScionRoomIdentity
	}
	defer conn.Close()
	access, _, err := exchangeScionAccount(ctx, conn, id.Token, id.Subject)
	if err != nil {
		return "", errScionRoomIdentity
	}
	ctx = metadata.NewOutgoingContext(ctx, metadata.Pairs("authorization", "Bearer "+access))
	repo, err := scionIdentityRepository(ctx, conn, repository)
	if err != nil || scionIdentityRepoKey(repo) != scionIdentityRepoKey(repository) {
		return "", errors.New("could not verify the Scion room repository for binary delivery")
	}
	// The room lock serializes deliveries with the normal renewal loop.
	// Keep the claim alive here as well during long transfers.
	lastBeat := time.Now()
	renew := func() error {
		if time.Since(lastBeat) < 45*time.Second {
			return nil
		}
		lastBeat = time.Now()
		return c.Call(ctx, "issue_claim_heartbeat", held.lease.args(), nil)
	}
	if err := uploadScionWorkspaceBlobs(ctx, conn, repo, files, renew); err != nil {
		return "", scionCallError("UploadBlobs", nil, err)
	}

	// Pin the creation request, including the signature timestamp, so a
	// lost CreateChangeset response can be retried byte for byte.
	if held.workspaceChangeID == uuid.Nil {
		held.workspaceChangeID, err = uuid.NewV7()
		if err != nil {
			return "", errors.New("could not generate a Scion changeset ID")
		}
	}
	return createScionBlobCommit(ctx, conn, repo, strings.TrimPrefix(id.Subject, "agent:"), message, parent, held.workspaceChangeID, files)
}

func createScionBlobCommit(ctx context.Context, conn grpc.ClientConnInterface, repo, author, message string, parent []byte, changeID uuid.UUID, files []scionWorkspaceBlob) (string, error) {
	created := time.Unix(changeID.Time().UnixTime())

	signature := scionProtoString(nil, 1, author)
	signature = scionProtoString(signature, 2, author+"@scion.local")
	signature = scionProtoUint(signature, 3, uint64(created.UnixMilli()))

	// scion.v1.ChangesetSpec with a single parent and one regular-file put
	// per validated path. No checkout, directory scan, or shell is involved.
	spec := scionProtoString(nil, 1, "\x01\x03"+string(parent))
	spec = scionProtoString(spec, 2, string(signature))
	spec = scionProtoString(spec, 3, string(signature))
	spec = scionProtoString(spec, 4, message)
	spec = scionProtoString(spec, 5, string(changeID[:]))
	for _, file := range files {
		put := scionProtoUint(nil, 1, 1) // ENTRY_MODE_FILE
		put = scionProtoString(put, 2, file.wireID())
		put = scionProtoUint(put, 3, uint64(file.size))
		delta := scionProtoString(scionProtoString(nil, 1, file.path), 2, string(put))
		spec = scionProtoString(spec, 6, string(delta))
	}
	req := scionProtoString(scionProtoString(nil, 1, repo), 2, changeID.String())
	req = scionProtoString(req, 3, string(spec))
	reply, err := scionRPC(ctx, conn, "/scion.v1.WriteService/CreateChangeset", req)
	if err != nil {
		return "", scionCallError("CreateChangeset", nil, err)
	}
	commit := scionProtoField(reply, 1)
	if len(commit) != 34 || !strings.HasPrefix(commit, "\x01\x03") || commit[2:] == string(parent) {
		return "", errors.New("invalid Scion changeset response")
	}
	return fmt.Sprintf("c1%x", commit[2:]), nil
}

func scionProtoUint(data []byte, field protowire.Number, value uint64) []byte {
	return protowire.AppendVarint(protowire.AppendTag(data, field, protowire.VarintType), value)
}

func uploadScionWorkspaceBlobs(ctx context.Context, conn grpc.ClientConnInterface, repo string, files []scionWorkspaceBlob, renew func() error) error {
	stream, err := conn.NewStream(ctx, &grpc.StreamDesc{ClientStreams: true}, "/scion.v1.WriteService/UploadBlobs",
		grpc.ForceCodec(scionProtoCodec{}), grpc.MaxCallRecvMsgSize(64<<10))
	if err != nil {
		return err
	}
	buf := make([]byte, scionWorkspaceChunkBytes)
	ids := make([]string, 0, len(files))
	for _, file := range files {
		id := file.wireID()
		if slices.Contains(ids, id) {
			continue
		}
		ids = append(ids, id)
		// Scion v1 expects contiguous byte offsets and one final chunk
		// per blob, including a zero-byte final chunk for an empty file.
		for offset := int64(0); ; {
			if err := renew(); err != nil {
				return err
			}
			chunk := buf[:min(int64(len(buf)), file.size-offset)]
			if len(chunk) != 0 {
				if _, err := file.data.ReadAt(chunk, offset); err != nil {
					return err
				}
			}
			req := scionProtoString(scionProtoString(nil, 1, repo), 2, id)
			req = scionProtoUint(req, 3, uint64(offset))
			req = protowire.AppendBytes(protowire.AppendTag(req, 4, protowire.BytesType), chunk)
			offset += int64(len(chunk))
			if offset == file.size {
				req = scionProtoUint(req, 5, 1) // last
			}
			if err := stream.SendMsg(&req); err != nil {
				return err
			}
			if offset == file.size {
				break
			}
		}
	}
	if err := stream.CloseSend(); err != nil {
		return err
	}
	var reply []byte
	if err := stream.RecvMsg(&reply); err != nil {
		return err
	}
	if !slices.Equal(scionRepeatedStrings(reply, 1), ids) {
		return errors.New("Scion did not confirm the uploaded blob IDs")
	}
	return nil
}
