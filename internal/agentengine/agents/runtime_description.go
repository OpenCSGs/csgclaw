package agents

import agentruntime "csgclaw/internal/runtime"

// RuntimeOptionsSchema exposes metadata, never the mutable Runtime object.
func (s *Controller) RuntimeOptionsSchema(kind string) []agentruntime.RuntimeOptionSchema {
	rt, err := s.runtimeForKind(kind)
	if err != nil {
		return nil
	}
	provider, ok := rt.(agentruntime.RuntimeOptionSchemaProvider)
	if !ok {
		return nil
	}
	return append([]agentruntime.RuntimeOptionSchema(nil), provider.RuntimeOptionsSchema()...)
}

// ToolControls returns the controls implemented by the selected runtime.
func (s *Controller) ToolControls(kind, runtimeID string) []agentruntime.ToolControl {
	rt, err := s.runtimeForKind(kind)
	if err != nil {
		return nil
	}
	provider, ok := rt.(agentruntime.ToolControlProvider)
	if !ok {
		return nil
	}
	return provider.ToolControls(agentruntime.Handle{RuntimeID: runtimeID})
}
