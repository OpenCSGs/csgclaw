package contract

import "context"

// NativeHistoryReader reads the harness's own conversation records. The
// optional native ID allows a stored run reference to outlive a model change
// that replaced the conversation's current native binding.
type NativeHistoryReader interface {
	ReadNativeHistory(ctx context.Context, runtimeID string, key ConversationKey, nativeID string) (NativeHistory, error)
}

type NativeHistory struct {
	Session string
	Turns   []NativeTurn
}

type NativeTurn struct {
	ID     string       `json:"id"`
	Input  string       `json:"input,omitempty"`
	Output string       `json:"output,omitempty"`
	Tools  []NativeTool `json:"tools,omitempty"`
}

type NativeTool struct {
	Title  string `json:"title,omitempty"`
	Input  string `json:"input,omitempty"`
	Output string `json:"output,omitempty"`
	ID     string `json:"id,omitempty"`
	Kind   string `json:"kind"`
	Name   string `json:"name,omitempty"`
	Status string `json:"status,omitempty"`
}
