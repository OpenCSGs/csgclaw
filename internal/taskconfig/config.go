package taskconfig

import (
	"errors"
	"path/filepath"
	"strings"
)

// ErrWorkingDirectoryUnavailable is returned when a configured workspace does
// not exist or cannot be used as a directory.
var ErrWorkingDirectoryUnavailable = errors.New("working directory is unavailable")

// NormalizeWorkspaceDir preserves absolute paths from directory pickers,
// while accepting older manually entered paths with leading padding.
func NormalizeWorkspaceDir(path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	return strings.TrimSpace(path)
}

// Config contains session choices only; credentials always come from the catalog.
type Config struct {
	ModelProviderID string `json:"model_provider_id,omitempty"`
	ModelID         string `json:"model_id,omitempty"`
	ReasoningEffort string `json:"reasoning_effort,omitempty"`
	DriveID         string `json:"drive_id,omitempty"`
	WorkspaceDir    string `json:"workspace_dir,omitempty"`
	ScionRepository string `json:"scion_repository,omitempty"`
	ExecutionMode   string `json:"execution_mode,omitempty"`
}

func Clone(value *Config) *Config {
	if value == nil {
		return nil
	}
	copy := *value
	return &copy
}
