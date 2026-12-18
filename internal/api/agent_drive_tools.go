package api

import (
	"context"
	"fmt"
	"io"
	"path"
	"strings"

	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/driveworkspace"
	agentruntime "csgclaw/internal/runtime"
	runtimedsh "csgclaw/internal/runtime/dsh"
	"csgclaw/internal/runtime/workspace"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	driveUpload = "drive_upload"
	driveSearch = "drive_search"
	driveList   = "drive_list"
	driveDelete = "drive_delete"
)

type driveTool struct {
	name, description string
	required          []string
	properties        map[string]any
	readOnly          bool
}

var driveTools = []driveTool{
	{
		name:        driveUpload,
		description: "Upload a regular file from the current turn's workspace to a directory in personal Drive. Use an empty directory for the root. Missing directories are created. An existing filename is a conflict.",
		required:    []string{"source_path", "directory"},
		properties:  platformTextFields("source_path", "directory"),
	},
	{
		name:        driveList,
		description: "List the immediate entries of a personal Drive directory. Use an empty directory for the root.",
		required:    []string{"directory"},
		properties:  platformTextFields("directory"),
		readOnly:    true,
	},
	{
		name:        driveSearch,
		description: "Search personal Drive by file or directory name. Continue with next_cursor when present. A calculating status means the remote index is refreshing.",
		required:    []string{"query"},
		properties: map[string]any{
			"query":  map[string]any{"type": "string"},
			"cursor": map[string]any{"type": "integer", "minimum": 0, "maximum": 2147483647},
		},
		readOnly: true,
	},
	{
		name:        driveDelete,
		description: "Delete a file or recursively delete a directory and all of its contents in personal Drive.",
		required:    []string{"path", "is_dir"},
		properties: map[string]any{
			"path":   map[string]any{"type": "string"},
			"is_dir": map[string]any{"type": "boolean", "description": "True for a directory, false for a file."},
		},
	},
}

func isDriveTool(name string) bool {
	for _, tool := range driveTools {
		if tool.name == name {
			return true
		}
	}
	return false
}

// Unset tools use the signed-in Drive. A saved false disables the tool,
// and an explicit grant remains scoped to the selected Drive.
func checkDriveToolAccess(options map[string]any, name, driveID string) error {
	if driveID == "" {
		return driveworkspace.ErrDriveDenied
	}
	raw, saved := options[agentruntime.ToolStatesOption]
	states, ok := raw.(map[string]any)
	if saved && !ok {
		return driveworkspace.ErrDriveDenied
	}
	value, configured := states[name]
	if !configured {
		return nil
	}
	grant, _ := value.(string)
	if grant == "" {
		return driveworkspace.ErrDriveDenied
	}
	if grant != driveID {
		return driveworkspace.ErrAccountChanged
	}
	return nil
}

func currentPersonalDriveID() string {
	s, err := driveworkspace.CurrentSession()
	if err != nil {
		return ""
	}
	return s.DriveID()
}

func enabledDriveTools(a agent.Agent, readOnly bool) []driveTool {
	if a.RuntimeKind != agent.RuntimeKindCodex && a.RuntimeKind != agent.RuntimeKindDSH {
		return nil
	}
	driveID := currentPersonalDriveID()
	var enabled []driveTool
	for _, tool := range driveTools {
		if readOnly && !tool.readOnly {
			continue
		}
		if checkDriveToolAccess(a.RuntimeOptions, tool.name, driveID) == nil {
			enabled = append(enabled, tool)
		}
	}
	return enabled
}

func (h *Handler) agentDriveFiles(ctx context.Context, agentID, tool string) (driveFileOperations, error) {
	a, ok := h.svc.Agent(agentID)
	if !ok {
		return nil, driveworkspace.ErrDriveDenied
	}
	session, err := driveworkspace.CurrentSession()
	if err != nil {
		return nil, err
	}
	driveID := session.DriveID()
	if err := checkDriveToolAccess(a.RuntimeOptions, tool, driveID); err != nil {
		return nil, err
	}
	return h.openDriveFiles(ctx, &session, driveID, false)
}

func (h *Handler) registerDriveTool(agentID string, tool driveTool) {
	h.addAppPlatformTool(agentID, tool.name, tool.description, tool.properties, tool.required, tool.readOnly, func(ctx context.Context, req *mcp.CallToolRequest, args map[string]any) (any, error) {
		files, err := h.agentDriveFiles(ctx, agentID, tool.name)
		if err != nil {
			return nil, err
		}
		switch tool.name {
		case driveList:
			return listDriveDirectory(ctx, files, args["directory"].(string))
		case driveSearch:
			query := strings.TrimSpace(args["query"].(string))
			if query == "" {
				return nil, fmt.Errorf("query must contain a search term")
			}
			cursor, _ := args["cursor"].(float64)
			return files.Search(ctx, &h.driveUsage, query, int(cursor))
		case driveDelete:
			target := driveworkspace.EntryRef{Path: args["path"].(string), IsDir: args["is_dir"].(bool)}
			err := deleteDriveEntry(ctx, files, target)
			return target, err
		case driveUpload:
			turn, err := h.driveUploadTurn(agentID, req)
			if err != nil {
				return nil, err
			}
			return uploadDriveFile(ctx, turn, files, args["source_path"].(string), args["directory"].(string))
		default:
			return nil, fmt.Errorf("unknown Drive tool %q", tool.name)
		}
	})
}

func uploadDriveFile(ctx context.Context, turn workspace.Turn, files driveFileOperations, sourcePath, directory string) (driveworkspace.EntryRef, error) {
	var target driveworkspace.EntryRef
	if directory != "" && !driveworkspace.ValidFilePath(directory) {
		return target, driveworkspace.ErrFilePath
	}
	err := turn.WithUpload(ctx, sourcePath, func(ctx context.Context, filename string, size int64, body io.Reader) error {
		target.Path = path.Join(directory, filename)
		return driveworkspace.UploadReader(ctx, files, target.Path, body, size)
	})
	return target, err
}

func (h *Handler) driveUploadTurn(agentID string, req *mcp.CallToolRequest) (workspace.Turn, error) {
	a, ok := h.svc.Agent(agentID)
	if ok && a.RuntimeKind == agent.RuntimeKindDSH {
		if rt := h.dshRuntime(); rt != nil && req.Extra != nil {
			turn, _, active := rt.AgentAppMCPTurnContext(agentID, req.Extra.Header.Get(runtimedsh.AppMCPSessionHeader))
			if active {
				return turn, nil
			}
		}
		return workspace.Turn{}, fmt.Errorf("active DSH session required for Drive upload")
	}
	thread, turn, err := appNativeTurnIDs(req)
	if err != nil {
		return workspace.Turn{}, err
	}
	rt := h.connectorCodexRuntime()
	if rt == nil {
		return workspace.Turn{}, fmt.Errorf("Codex runtime unavailable")
	}
	return rt.UploadTurn(agentID, thread, turn)
}
