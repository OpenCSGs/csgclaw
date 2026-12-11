package runtime

import (
	"context"
)

type installedSkillsContextKey struct{}

// WithInstalledSkills marks a restart after worker files have already been
// applied. Runtime startup must retain the installed tree, including local edits.
func WithInstalledSkills(ctx context.Context) context.Context {
	return context.WithValue(ctx, installedSkillsContextKey{}, true)
}

func KeepInstalledSkills(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	keep, _ := ctx.Value(installedSkillsContextKey{}).(bool)
	return keep
}

// Provisioner is an optional runtime capability for host-side preparation that
// must happen before Runtime.New.
//
// Provision should own idempotent preparation steps such as workspace layout
// choice, template seeding, config generation, runtime-owned env/config
// materialization, and host directory setup. It should not return the final
// runtime handle or replace Runtime.New.
type Provisioner interface {
	Provision(ctx context.Context, req ProvisionRequest) error
}

// CredentialMigration records the original location and digests of managed files
// still awaiting cleanup after a worker switches to private provisioning.
type CredentialMigration struct {
	ID           string            `json:"id"`
	WorkspaceDir string            `json:"workspace_dir,omitempty"`
	FileDigests  map[string]string `json:"file_digests"`
}

type CredentialMigrationCleaner interface {
	CleanupMigratedCredentials(ctx context.Context, agentID string, migration CredentialMigration) (remaining map[string]string, err error)
}

// ProvisionRequest contains the narrow, preparation-oriented inputs that a
// runtime may need before Runtime.New is called.
//
// This request intentionally stays smaller than Spec: it carries agent identity
// and runtime-facing profile data for host-side setup, but not the final
// execution handle creation.
type ProvisionRequest struct {
	RuntimeID            string
	AgentID              string
	ParticipantID        string
	AgentName            string
	Instructions         string
	TemplateInstructions string
	TemplateMemory       string
	TemplateMemorySet    bool
	Profile              Profile
	RuntimeOptions       map[string]any
	MCPServers           map[string]any
	Credentials          map[string]string
	PreviousCredentials  []string
	InitShell            string
	WorkspaceOverlay     string
	// Keep managed credential files and their setup script in the agent home.
	PrivateCredentials     bool
	VerifyCredentialWrites bool
}
