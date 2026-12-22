package files

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"

	"csgclaw/internal/agentengine"
	"csgclaw/internal/channel"
	"csgclaw/internal/im"
)

// LocalResolver imports only room-authorized attachments. It never uses a
// workspace path supplied by a message or writes a second IM workspace copy.
type LocalResolver struct {
	im     *im.Service
	engine agentengine.Interface
}

func NewLocalResolver(imService *im.Service, engine agentengine.Interface) (*LocalResolver, error) {
	if imService == nil {
		return nil, fmt.Errorf("IM service is required")
	}
	if engine == nil {
		return nil, fmt.Errorf("agent engine is required")
	}
	return &LocalResolver{im: imService, engine: engine}, nil
}

func (r *LocalResolver) Resolve(
	ctx context.Context,
	binding channel.Binding,
	event channel.Event,
	attachment channel.MessageAttachment,
) (agentengine.InputFile, func(), error) {
	if err := contextError(ctx); err != nil {
		return agentengine.InputFile{}, nil, err
	}
	attachmentID := strings.TrimSpace(attachment.ID)
	if attachmentID == "" || !eventContainsAttachment(event, attachmentID) {
		return agentengine.InputFile{}, nil, fmt.Errorf("attachment is not part of the routed source event")
	}
	stored, err := r.im.RoomAttachmentFile(event.RoomID, attachmentID)
	if err != nil {
		return agentengine.InputFile{}, nil, fmt.Errorf("resolve room attachment: %w", err)
	}
	conversation := r.engine.Conversations(strings.TrimSpace(binding.AgentID))
	if conversation == nil || conversation.Files() == nil {
		return agentengine.InputFile{}, nil, fmt.Errorf("agent file store is unavailable")
	}
	files := conversation.Files()
	source, err := stored.Open()
	if err != nil {
		return agentengine.InputFile{}, nil, fmt.Errorf("open room attachment: %w", err)
	}
	resolved := stored.Attachment
	created, createErr := files.Create(ctx, agentengine.FileCreateRequest{Name: resolved.Name, MIMEType: resolved.MediaType, SizeBytes: resolved.SizeBytes, SHA256: resolved.SHA256}, source)
	closeErr := source.Close()
	release := sync.OnceFunc(func() {
		if created.ID != "" {
			if err := files.Delete(context.Background(), created.ID); err != nil && agentengine.ErrorCodeOf(err) != agentengine.ErrorFileNotFound {
				slog.Warn("delete staged IM attachment from Agent Engine failed", "agent_file_id", created.ID, "error", err)
			}
		}
	})
	if err := errors.Join(createErr, closeErr); err != nil {
		release()
		return agentengine.InputFile{}, nil, fmt.Errorf("store room attachment: %w", err)
	}
	if strings.TrimSpace(created.ID) == "" {
		return agentengine.InputFile{}, nil, fmt.Errorf("stored attachment file id is empty")
	}
	return agentengine.InputFile{ID: created.ID, AttachmentID: attachmentID}, release, nil
}

func eventContainsAttachment(event channel.Event, attachmentID string) bool {
	for _, candidate := range EventAttachments(event) {
		if strings.TrimSpace(candidate.ID) == attachmentID {
			return true
		}
	}
	return false
}

func contextError(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
		return nil
	}
}
