package runtime

// ToolControl describes a tool or tool group the runtime can actually disable.
type ToolControl struct {
	ID    string   `json:"id"`
	Group string   `json:"group"`
	Tools []string `json:"tools,omitempty"`
}

const (
	BuiltinTools     = "builtin"
	PlatformTools    = "platform"
	ToolStatesOption = "tool_states"
)

type ToolControlProvider interface {
	ToolControls(Handle) []ToolControl
}

// ToolEnabled defaults to enabled for agents created before tool controls.
func ToolEnabled(options map[string]any, id string) bool {
	states, _ := options[ToolStatesOption].(map[string]any)
	return states[id] != false
}
