package taskconfig

import (
	"errors"
	"fmt"
	"os"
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

// ValidateWorkspaceDir applies the same workspace-directory rules to every
// task configuration entry point. It returns a cleaned absolute path, or ""
// when no working directory is configured. It validates that an explicit path
// exists and is a directory, without creating probe files to check write access.
func ValidateWorkspaceDir(path string) (string, error) {
	path = NormalizeWorkspaceDir(path)
	if path == "" {
		return "", nil
	}
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("working directory must be absolute")
	}
	info, err := os.Stat(path)
	if err != nil || !info.IsDir() {
		return "", ErrWorkingDirectoryUnavailable
	}
	return filepath.Clean(path), nil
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
