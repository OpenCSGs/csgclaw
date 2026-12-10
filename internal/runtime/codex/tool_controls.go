package codex

import agentruntime "csgclaw/internal/runtime"

func (*Runtime) ToolControls(agentruntime.Handle) []agentruntime.ToolControl {
	publish := agentruntime.ToolControl{ID: appServerPublishFileToolName, Group: agentruntime.PlatformTools}
	options, err := DecodeRuntimeOptions(nil)
	if err != nil {
		return nil
	}
	if options.ExecutionMode == ExecutionModeReadOnly {
		return []agentruntime.ToolControl{publish}
	}
	return []agentruntime.ToolControl{
		{ID: "shell_tool", Group: agentruntime.BuiltinTools, Tools: []string{"exec_command", "write_stdin"}},
		{ID: "view_image", Group: agentruntime.BuiltinTools},
		publish,
		{ID: appServerUploadFileToolName, Group: agentruntime.PlatformTools},
		{ID: "csgclaw_generate_image", Group: agentruntime.PlatformTools},
		{ID: "csgclaw_generate_video", Group: agentruntime.PlatformTools},
	}
}
