package dsh

import (
	"runtime"

	agentruntime "csgclaw/internal/runtime"
)

const presentToolControl = "dsh_present"

func dshShellPlugin() string {
	if runtime.GOOS == "windows" {
		return "tool-pwsh"
	}
	return "tool-bash"
}

func (r *Runtime) ToolControls(handle agentruntime.Handle) []agentruntime.ToolControl {
	shell := "bash"
	if dshShellPlugin() == "tool-pwsh" {
		shell = "pwsh"
	}
	controls := []agentruntime.ToolControl{
		{ID: "shell_tool", Group: agentruntime.BuiltinTools, Tools: []string{shell}},
		{ID: "dsh_files", Group: agentruntime.BuiltinTools, Tools: []string{"read", "write", "edit", "read_image"}},
		{ID: "dsh_file_search", Group: agentruntime.BuiltinTools, Tools: []string{"glob", "grep"}},
		{ID: "dsh_todo", Group: agentruntime.BuiltinTools, Tools: []string{"todo_write"}},
	}
	if proc, err := r.process(handle.RuntimeID); err == nil && proc.presentUnavailable {
		return controls
	}
	return append(controls, agentruntime.ToolControl{
		ID: presentToolControl, Group: agentruntime.PlatformTools, Tools: []string{"present"},
	})
}

func disabledBuiltinToolPatch(options map[string]any) string {
	var patch string
	for _, entry := range []struct{ id, plugin string }{
		{"shell_tool", dshShellPlugin()},
		{"dsh_files", "tool-fs"},
		{"dsh_file_search", "tool-fs-search"},
		{"dsh_todo", "tool-todo"},
	} {
		if !agentruntime.ToolEnabled(options, entry.id) {
			patch += "\n- id: " + entry.plugin + "\n  disabled: true\n"
		}
	}
	return patch
}
