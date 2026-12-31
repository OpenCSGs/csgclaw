package codex

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"csgclaw/internal/agentengine/contract"
	agentruntime "csgclaw/internal/runtime"
)

// A remote task gets its own app-server and Codex home. In particular it
// must never resume a local thread or inherit its MCP servers or credentials.
func (r *Runtime) runScionConversation(ctx context.Context, h agentruntime.Handle, request contract.TurnRequest, sink contract.EventSink) contract.TurnResult {
	room := request.RoomConfiguration
	ref, err := r.deps.ResolveAgent(h)
	if err != nil {
		return resultFromContext(ctx, err)
	}
	options, err := conversationRuntimeOptions(ref.RuntimeOptions)
	if err != nil || options.ExecutionMode == ExecutionModeReadOnly {
		return resultFromContext(ctx, errors.New("Scion requires a writable Codex agent"))
	}
	// The relay transcript has no persisted task configuration. Use the
	// selected agent's own model route, with the task directory scoped below.
	profile := ref.Profile.Normalized()
	profile.Env = nil
	config := buildScionConfig(profile, room.Configuration.ExecutionMode)
	if config == "" {
		return resultFromContext(ctx, errors.New("Scion requires a configured model"))
	}
	binary, err := r.ensureBinary(ctx)
	if err != nil {
		return resultFromContext(ctx, err)
	}
	workspace := room.Configuration.WorkspaceDir
	if !filepath.IsAbs(workspace) {
		return resultFromContext(ctx, errors.New("invalid Scion workspace"))
	}
	dir, err := os.MkdirTemp(filepath.Dir(workspace), "scion-runtime-")
	if err != nil {
		return resultFromContext(ctx, err)
	}
	defer os.RemoveAll(dir)
	spec := SessionSpec{
		RuntimeID: filepath.Base(dir), AgentID: ref.ID, AgentName: ref.Name,
		BinaryPath: binary, RuntimeDir: dir, CodexHomeDir: filepath.Join(dir, "codex"),
		HomeDir: filepath.Join(dir, "home"), StderrPath: filepath.Join(dir, "stderr.log"),
		WorkspaceDir: workspace, Profile: profile, ToolOptions: ref.RuntimeOptions,
		ExecutionMode:          room.Configuration.ExecutionMode,
		UseProfileModelContext: true, ScionWorkspace: true, ScionInstructions: ref.Instructions,
	}
	for _, name := range []string{spec.CodexHomeDir, spec.HomeDir} {
		if err := os.Mkdir(name, 0700); err != nil {
			return resultFromContext(ctx, err)
		}
	}
	if err := r.writeModelCatalog(spec.CodexHomeDir, profile); err != nil {
		return resultFromContext(ctx, err)
	}
	if err := os.WriteFile(filepath.Join(spec.CodexHomeDir, "config.toml"), []byte(config), 0600); err != nil {
		return resultFromContext(ctx, err)
	}
	events := NewEventSink()
	manager := newAppServerManager(managerDeps{EventSink: events, OpenFile: os.OpenFile, ReadFile: os.ReadFile, WriteFile: os.WriteFile})
	defer manager.Close()
	if _, err := manager.Start(ctx, spec); err != nil {
		result := resultFromContext(ctx, err)
		if result.Error != nil && result.Error.Code == contract.ErrorRuntimeFailed {
			result.Error.Code = contract.ErrorRuntimeAdapterUnavailable
		}
		return result
	}
	local := New(Dependencies{Manager: manager, EventSink: events})
	return NewConversationAdapter(spec.RuntimeID, local).Run(ctx, request, sink)
}

func buildScionConfig(profile agentruntime.Profile, mode string) string {
	provider := buildProviderConfigBlock(profile)
	if provider == "" {
		return ""
	}
	// TOML keeps subsequent keys in the provider table until the next header.
	return buildPermissionsConfigBlock(mode) + provider
}
