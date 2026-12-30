package apps

import (
	"context"
	"path/filepath"
)

// The global resource owns the registry bindings. Only the revocation handle
// survives a restart. The tunnel secret is issued anew for each worker.
type ScionPublication struct {
	AgentID string   `json:"agent_id"`
	Name    string   `json:"name"`
	Scope   string   `json:"repo_scope_mode"`
	Repos   []string `json:"repos,omitempty"`
	TokenID string   `json:"token_id,omitempty"`
	Enabled bool     `json:"enabled"`
}

type ScionRegistryState struct {
	Owner        string                      `json:"owner,omitempty"`
	Publications map[string]ScionPublication `json:"publications,omitempty"`
	Favorites    map[string]bool             `json:"favorites,omitempty"`
}

func (s *Service) ScionRegistry(resource, owner string) (ScionRegistryState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, err := s.findLocked("", resource)
	if err != nil || e.record.AppID != scionAppID || e.record.ScionAgent != "" || e.record.ScionAccount == nil || e.record.ScionAccount.Subject != owner || owner == "" {
		return ScionRegistryState{}, ErrNotFound
	}
	state := copyJSON(e.record.ScionRegistry)
	if state.Owner != owner {
		state = ScionRegistryState{Owner: owner}
	}
	if state.Publications == nil {
		state.Publications = map[string]ScionPublication{}
	}
	if state.Favorites == nil {
		state.Favorites = map[string]bool{}
	}
	return state, nil
}

func (s *Service) SaveScionRegistry(resource string, state ScionRegistryState) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, err := s.findLocked("", resource)
	if err != nil || e.record.AppID != scionAppID || e.record.ScionAgent != "" || e.record.ScionAccount == nil || e.record.ScionAccount.Subject != state.Owner || state.Owner == "" {
		return ErrNotFound
	}
	next := e.record
	next.ScionRegistry = copyJSON(state)
	if err := s.persistLocked(resource, &next); err != nil {
		return err
	}
	e.record = next
	return nil
}

// Existing connector bindings pin their CLI version. Install the current
// built-in package for the worker even for upgraded installations.
func (s *Service) ScionWorkerCLI(ctx context.Context) (string, error) {
	spec := s.packages[scionAppID].CLI.Install
	pkg, err := s.installCLI(ctx, scionAppID, filepath.Join(s.dataRoot, "scion-package"), spec, nil)
	return pkg.Executable, err
}
