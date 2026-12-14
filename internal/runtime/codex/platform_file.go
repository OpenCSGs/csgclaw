package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"io"

	agentruntime "csgclaw/internal/runtime"
	"csgclaw/internal/runtime/workspace"
)

// UploadTurn resolves the workspace selected for this exact native thread and turn.
func (r *Runtime) UploadTurn(agentID, threadID, turnID string) (workspace.Turn, error) {
	_, live, err := r.activeAgentSession(agentID)
	if err != nil {
		return workspace.Turn{}, err
	}
	return live.uploadTurn(threadID, turnID)
}

func (live *liveSession) uploadTurn(threadID, turnID string) (workspace.Turn, error) {
	if live.spec.ExecutionMode == ExecutionModeReadOnly {
		return workspace.Turn{}, fmt.Errorf("file upload is unavailable in read-only mode")
	}
	ctx, _, err := live.agentTurnContext(threadID, turnID)
	if err != nil {
		return workspace.Turn{}, err
	}
	return workspace.Turn{Context: ctx, Directory: roomThreadSpec(ctx, live.spec).WorkspaceDir}, nil
}

func (r *Runtime) WithPlatformFile(ctx context.Context, agentID, threadID, turnID, path string, consume func(context.Context, string, int64, io.Reader) (json.RawMessage, error)) (json.RawMessage, error) {
	if consume == nil {
		return nil, fmt.Errorf("file consumer is required")
	}
	_, live, err := r.activeAgentSession(agentID)
	if err != nil {
		return nil, err
	}
	if !agentruntime.ToolEnabled(live.spec.ToolOptions, appServerUploadFileToolName) {
		return nil, fmt.Errorf("file upload is disabled for this agent")
	}
	turn, err := live.uploadTurn(threadID, turnID)
	if err != nil {
		return nil, err
	}
	var result json.RawMessage
	err = turn.WithUpload(ctx, path, func(ctx context.Context, name string, size int64, body io.Reader) error {
		var err error
		result, err = consume(ctx, name, size, body)
		return err
	})
	return result, err
}
