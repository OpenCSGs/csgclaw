package agents

import (
	"fmt"
	"path/filepath"
	"reflect"
	"strings"

	runtimedsh "csgclaw/internal/runtime/dsh"
	hub "csgclaw/internal/template"
)

// Empty for workers whose template has never declared a workspace.
type templateWorkspaceSource string

const (
	workspaceFromTemplate templateWorkspaceSource = "template"
	workspaceFromWorker   templateWorkspaceSource = "worker"
)

const (
	templateExecutionModeKey      = "execution_mode"
	templateExecutionModeStandard = "standard"
	templateExecutionModeReadOnly = "read_only"
	templateMemoryModeKey         = "memory_mode"
	templateMemoryModeEnabled     = "enabled"
	templateMemoryModeDisabled    = "disabled"
)

func templateWorkspaceDirectory(options map[string]any) string {
	dir, _ := options[hub.LocalWorkspaceDirOption].(string)
	return strings.TrimSpace(dir)
}

// An unchanged effective path keeps its original source. A changed path is a
// worker override, and clearing it restores the last synchronized default.
func (a Agent) updatedWorkspaceOptions(options map[string]any) (map[string]any, templateWorkspaceSource, error) {
	const key = hub.LocalWorkspaceDirOption
	if a.workspaceSource == "" || reflect.DeepEqual(a.RuntimeOptions[key], options[key]) {
		return options, a.workspaceSource, nil
	}
	if options == nil {
		options = make(map[string]any)
	}
	source, err := mergeTemplateWorkspace(options, options, a.templateWorkspaceDir, workspaceFromWorker)
	return options, source, err
}

// A saved directory on a worker created before workspace defaults is an explicit choice.
func mergeTemplateWorkspace(merged, worker map[string]any, dir string, source templateWorkspaceSource) (templateWorkspaceSource, error) {
	const key = hub.LocalWorkspaceDirOption
	saved, exists := worker[key]
	if dir == "" {
		if exists && source != workspaceFromTemplate {
			merged[key] = saved
		} else {
			delete(merged, key)
		}
		return source, nil
	}
	if saved != nil && source != workspaceFromTemplate {
		if path, ok := saved.(string); !ok || strings.TrimSpace(path) != "" {
			merged[key] = saved
			return workspaceFromWorker, nil
		}
	}
	// Interpret the default on the worker host only when the worker will use it.
	if !filepath.IsAbs(dir) {
		return "", fmt.Errorf("template runtime_options.%s must be an absolute path on this host", key)
	}
	merged[key] = dir
	return workspaceFromTemplate, nil
}

func templateSafeRuntimeOptions(item Agent) (map[string]any, error) {
	if item.ID == ManagerUserID || item.Role == RoleManager {
		return nil, nil
	}
	if strings.TrimSpace(item.RuntimeKind) == RuntimeKindDSH {
		opts, err := runtimedsh.DecodeRuntimeOptions(item.RuntimeOptions)
		if err != nil {
			return nil, fmt.Errorf("agent %q runtime_options.permission_mode is invalid: %w", item.ID, err)
		}
		return map[string]any{runtimedsh.PermissionModeOptionKey: opts.PermissionMode, templateMemoryModeKey: opts.MemoryMode}, nil
	}
	if strings.TrimSpace(item.RuntimeKind) != RuntimeKindCodex {
		return nil, nil
	}
	mode := templateExecutionModeStandard
	if raw, ok := item.RuntimeOptions[templateExecutionModeKey]; ok && raw != nil {
		value, ok := raw.(string)
		if !ok {
			return nil, fmt.Errorf("agent %q runtime_options.execution_mode must be a string", item.ID)
		}
		value = strings.ToLower(strings.TrimSpace(value))
		if value != "" {
			mode = value
		}
	}
	if mode != templateExecutionModeStandard && mode != templateExecutionModeReadOnly {
		return nil, fmt.Errorf("agent %q runtime_options.execution_mode must be %q or %q", item.ID, templateExecutionModeStandard, templateExecutionModeReadOnly)
	}
	memoryMode := templateMemoryModeEnabled
	if raw, ok := item.RuntimeOptions[templateMemoryModeKey]; ok && raw != nil {
		value, ok := raw.(string)
		if !ok {
			return nil, fmt.Errorf("agent %q runtime_options.memory_mode must be a string", item.ID)
		}
		value = strings.ToLower(strings.TrimSpace(value))
		if value != "" {
			memoryMode = value
		}
	}
	if memoryMode != templateMemoryModeEnabled && memoryMode != templateMemoryModeDisabled {
		return nil, fmt.Errorf("agent %q runtime_options.memory_mode must be %q or %q", item.ID, templateMemoryModeEnabled, templateMemoryModeDisabled)
	}
	return map[string]any{
		templateExecutionModeKey: mode,
		templateMemoryModeKey:    memoryMode,
	}, nil
}
