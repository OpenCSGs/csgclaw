package dsh

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"csgclaw/internal/agentengine/contract"
	"csgclaw/internal/apitypes"
	workerworkspace "csgclaw/internal/runtime/workspace"
)

type acpPromptBlock struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	Data     string `json:"data,omitempty"`
	MIMEType string `json:"mimeType,omitempty"`
}

func preparePromptInput(ctx context.Context, turnID contract.TurnID, workspace string, input []contract.InputPart, imagePrompts bool) ([]acpPromptBlock, func(), *contract.TurnError) {
	needsFiles := false
	for _, part := range input {
		needsFiles = needsFiles || (part.Kind == contract.InputPartFile && !canInlineImage(part.File, imagePrompts))
	}
	cleanup := func() {}
	var turnDir string
	var workspaceRoot *os.Root
	if needsFiles {
		if workspace == "" {
			return nil, cleanup, inputFileUnavailable("resolve_workspace", fmt.Errorf("DSH workspace is unavailable"))
		}
		var err error
		workspaceRoot, err = os.OpenRoot(workspace)
		if err != nil {
			return nil, cleanup, inputFileUnavailable("open_workspace", err)
		}
		inputRoot := filepath.Join(".csgclaw", "engine-inputs")
		if err := workspaceRoot.MkdirAll(inputRoot, 0o700); err != nil {
			_ = workspaceRoot.Close()
			return nil, cleanup, inputFileUnavailable("prepare_input_root", err)
		}
		turnDir, err = workerworkspace.MakeInputDir(workspaceRoot, inputRoot, turnID)
		if err != nil {
			_ = workspaceRoot.Close()
			return nil, cleanup, inputFileUnavailable("prepare_turn_directory", err)
		}
		var cleanupOnce sync.Once
		cleanup = func() {
			cleanupOnce.Do(func() {
				_ = workspaceRoot.RemoveAll(turnDir)
				_ = workspaceRoot.Close()
			})
		}
	}

	blocks := make([]acpPromptBlock, 0, len(input))
	for index, part := range input {
		switch part.Kind {
		case contract.InputPartText:
			if part.Text != "" {
				blocks = append(blocks, acpPromptBlock{Type: "text", Text: part.Text})
			}
		case contract.InputPartWorkspaceFile:
			attachmentBlocks, err := workspacePromptBlocks(ctx, workspace, part.WorkspaceFile, imagePrompts)
			if err != nil {
				cleanup()
				return nil, func() {}, inputFileUnavailable("workspace_input", err)
			}
			blocks = append(blocks, attachmentBlocks...)
		case contract.InputPartFile:
			if part.File == nil || part.File.Resolved == nil {
				cleanup()
				return nil, func() {}, inputFileUnavailable("resolve_input", fmt.Errorf("input file is unresolved"))
			}
			if canInlineImage(part.File, imagePrompts) {
				data, err := readVerifiedInput(ctx, *part.File)
				if err != nil {
					cleanup()
					return nil, func() {}, inputFileUnavailable("read_image_input", err)
				}
				blocks = append(blocks, acpPromptBlock{
					Type: "image", Data: base64.StdEncoding.EncodeToString(data), MIMEType: part.File.Resolved.MediaType,
				})
				continue
			}
			path, err := workerworkspace.CopyVerifiedInput(ctx, workspaceRoot, workspace, turnDir, index, *part.File)
			if err != nil {
				cleanup()
				return nil, func() {}, inputFileUnavailable("copy_input", err)
			}
			blocks = append(blocks, acpPromptBlock{
				Type: "text",
				Text: fmt.Sprintf("Attached file %q is available in the Runtime workspace at %s", part.File.Resolved.Name, path),
			})
		default:
			cleanup()
			return nil, func() {}, &contract.TurnError{Code: contract.ErrorInvalidRequest, Message: "unsupported DSH input part"}
		}
	}
	if len(blocks) == 0 {
		cleanup()
		return nil, func() {}, &contract.TurnError{Code: contract.ErrorInvalidRequest, Message: "DSH prompt input is required"}
	}
	return blocks, cleanup, nil
}

func workspacePromptBlocks(ctx context.Context, workspace string, ref *contract.WorkspaceFile, imagePrompts bool) ([]acpPromptBlock, error) {
	file, prompt, err := workerworkspace.OpenInput(workspace, ref)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	blocks := []acpPromptBlock{{Type: "text", Text: prompt}}
	if !imagePrompts || !supportsImageMIME(ref.MIMEType) {
		return blocks, nil
	}

	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if info.Size() > apitypes.MaxAttachmentFileBytes {
		return blocks, nil
	}
	var encoded strings.Builder
	encoder := base64.NewEncoder(base64.StdEncoding, &encoded)
	stop := context.AfterFunc(ctx, func() { _ = file.Close() })
	defer stop()
	_, err = io.CopyN(encoder, file, info.Size())
	if err := errors.Join(err, encoder.Close()); err != nil {
		return nil, err
	}
	return append(blocks, acpPromptBlock{Type: "image", Data: encoded.String(), MIMEType: ref.MIMEType}), nil
}

func canInlineImage(input *contract.InputFile, imagePrompts bool) bool {
	if !imagePrompts || input == nil || input.Resolved == nil {
		return false
	}
	return supportsImageMIME(input.Resolved.MediaType)
}

func supportsImageMIME(mediaType string) bool {
	switch strings.ToLower(strings.TrimSpace(mediaType)) {
	case "image/png", "image/jpeg", "image/webp", "image/gif":
		return true
	default:
		return false
	}
}

func readVerifiedInput(ctx context.Context, input contract.InputFile) ([]byte, error) {
	if input.Resolved == nil {
		return nil, fmt.Errorf("input file %q is unresolved", input.ID)
	}
	source, err := input.Resolved.Open(ctx)
	if err != nil {
		return nil, fmt.Errorf("open input file %q: %w", input.Resolved.Name, err)
	}
	defer source.Close()
	hash := sha256.New()
	data, err := io.ReadAll(io.TeeReader(source, hash))
	if err != nil {
		return nil, fmt.Errorf("read input file %q: %w", input.Resolved.Name, err)
	}
	actualHash := fmt.Sprintf("%x", hash.Sum(nil))
	if !strings.EqualFold(actualHash, strings.TrimSpace(input.Resolved.SHA256)) {
		return nil, fmt.Errorf("input file %q SHA-256 does not match", input.Resolved.Name)
	}
	return data, nil
}

func inputFileUnavailable(stage string, err error) *contract.TurnError {
	slog.Warn("DSH Runtime input file unavailable", "stage", stage, "error", err)
	return &contract.TurnError{Code: contract.ErrorFileUnavailable, Message: "Runtime input file is unavailable"}
}
