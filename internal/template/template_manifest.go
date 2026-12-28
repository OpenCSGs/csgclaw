package template

import (
	"fmt"
	"maps"
	"path"
	"regexp"
	"strings"
	"time"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/config"
	"csgclaw/internal/runtime"
	runtimedsh "csgclaw/internal/runtime/dsh"
)

const LocalWorkspaceDirOption = "local_workspace_dir"

const currentAgentFileSchemaVersion = "agentfile/v1"

var publishTemplateNamePattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,31}$`)

func ValidatePublishTemplateName(name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return ErrTemplateNameRequired
	}
	if !publishTemplateNamePattern.MatchString(name) {
		return ErrTemplateNameInvalid
	}
	return nil
}

type templateManifest struct {
	TemplateType   string                        `toml:"template_type,omitempty"`
	Team           *TeamTemplate                 `toml:"team,omitempty"`
	UID            string                        `toml:"template_uid,omitempty"`
	Revision       int                           `toml:"revision,omitempty"`
	SchemaVersion  string                        `toml:"schema_version,omitempty"`
	Name           string                        `toml:"name"`
	Avatar         string                        `toml:"avatar,omitempty"`
	DisplayName    string                        `toml:"display_name,omitempty"`
	Description    string                        `toml:"description,omitempty"`
	RuntimeKind    string                        `toml:"runtime_kind,omitempty"`
	Version        string                        `toml:"version,omitempty"`
	Image          templateImageSection          `toml:"image"`
	RuntimeOptions map[string]any                `toml:"runtime_options,omitempty"`
	ModelConfig    *apitypes.TemplateModelConfig `toml:"model_config,omitempty"`
	UpdatedAt      string                        `toml:"updated_at,omitempty"`
}

type templateImageSection struct {
	Ref string                 `toml:"ref"`
	Env []templateImageEnvItem `toml:"env"`
}

type templateImageEnvItem struct {
	Name     string `toml:"name"`
	Required bool   `toml:"required"`
	Secret   bool   `toml:"secret"`
	Default  string `toml:"default,omitempty"`
}

func manifestImageRef(image templateImageSection) string {
	return strings.TrimSpace(image.Ref)
}

func manifestImageEnv(image templateImageSection) []apitypes.ImageEnvContract {
	items := normalizeImageEnvContracts(image.Env)
	if len(items) == 0 {
		return nil
	}
	return items
}

func imageEnvManifestItems(items []apitypes.ImageEnvContract) []templateImageEnvItem {
	if len(items) == 0 {
		return nil
	}
	out := make([]templateImageEnvItem, 0, len(items))
	for _, item := range items {
		name := strings.TrimSpace(item.Name)
		if name == "" {
			continue
		}
		out = append(out, templateImageEnvItem{
			Name: name, Required: item.Required, Secret: item.Secret, Default: strings.TrimSpace(item.Default),
		})
	}
	return out
}

func normalizeImageEnvContracts(raw []templateImageEnvItem) []apitypes.ImageEnvContract {
	if len(raw) == 0 {
		return nil
	}
	out := make([]apitypes.ImageEnvContract, 0, len(raw))
	for _, item := range raw {
		name := strings.TrimSpace(item.Name)
		if name == "" {
			continue
		}
		contract := apitypes.ImageEnvContract{
			Name:     name,
			Required: item.Required,
			Secret:   item.Secret,
			Default:  strings.TrimSpace(item.Default),
		}
		out = append(out, contract)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func validateImageEnvContracts(items []templateImageEnvItem) error {
	seen := make(map[string]struct{}, len(items))
	for index, item := range items {
		name := strings.TrimSpace(item.Name)
		if name == "" {
			return fmt.Errorf("image.env[%d].name is required", index)
		}
		normalized := strings.ToUpper(name)
		if _, ok := seen[normalized]; ok {
			return fmt.Errorf("duplicate image.env name %q", name)
		}
		seen[normalized] = struct{}{}

		if item.Secret && strings.TrimSpace(item.Default) != "" {
			return fmt.Errorf("image.env[%d] secret entries cannot set default", index)
		}
	}
	return nil
}

func validateManifest(manifest templateManifest) error {
	manifest.Name = strings.TrimSpace(manifest.Name)
	if manifest.Name == "" {
		return ErrTemplateNameRequired
	}
	if strings.TrimSpace(manifest.TemplateType) == "" {
		manifest.TemplateType = TemplateTypeAgent
	}
	if manifest.TemplateType == TemplateTypeTeam {
		return validateTeamTemplate(manifest.Team)
	}
	if manifest.TemplateType != TemplateTypeAgent {
		return fmt.Errorf("unsupported template_type %q", manifest.TemplateType)
	}
	manifest.RuntimeKind = normalizeTemplateRuntimeKind(manifest.RuntimeKind)
	if !isSupportedTemplateRuntimeKind(manifest.RuntimeKind) {
		return fmt.Errorf("%w: %s", ErrRuntimeKindRequired, manifest.RuntimeKind)
	}
	imageRef := manifestImageRef(manifest.Image)
	if requiresTemplateImage(manifest.RuntimeKind) && imageRef == "" {
		return fmt.Errorf("image.ref is required for runtime_kind %q", manifest.RuntimeKind)
	}
	if err := validateImageEnvContracts(manifest.Image.Env); err != nil {
		return err
	}
	if _, err := normalizeTemplateRuntimeOptions(manifest.RuntimeKind, manifest.RuntimeOptions); err != nil {
		return err
	}
	if _, err := normalizeTemplateModelConfig(manifest.ModelConfig); err != nil {
		return err
	}
	if _, err := parseManifestUpdatedAt(manifest.UpdatedAt); err != nil {
		return err
	}
	return nil
}

func validateTeamTemplate(teamTemplate *TeamTemplate) error {
	if teamTemplate == nil {
		return fmt.Errorf("team template metadata is required")
	}
	teamTemplate.Title = strings.TrimSpace(teamTemplate.Title)
	teamTemplate.LeadMemberID = strings.TrimSpace(teamTemplate.LeadMemberID)
	if teamTemplate.Title == "" {
		return fmt.Errorf("team.title is required")
	}
	if teamTemplate.LeadMemberID == "" {
		return fmt.Errorf("team.lead_member_id is required")
	}
	if len(teamTemplate.Members) == 0 {
		return fmt.Errorf("team.members must not be empty")
	}
	ids := make(map[string]struct{}, len(teamTemplate.Members))
	paths := make(map[string]struct{}, len(teamTemplate.Members))
	leadFound := false
	for index, member := range teamTemplate.Members {
		member.ID = strings.TrimSpace(member.ID)
		member.Name = strings.TrimSpace(member.Name)
		member.Path = strings.TrimSpace(member.Path)
		if member.ID == "" || member.Name == "" || member.Path == "" {
			return fmt.Errorf("team.members[%d] requires id, name and path", index)
		}
		if !strings.HasPrefix(member.Path, "agents/") || path.Clean(member.Path) != member.Path || strings.ContainsAny(member.Path, "\\:\x00") {
			return fmt.Errorf("team.members[%d].path is unsafe", index)
		}
		if _, ok := ids[member.ID]; ok {
			return fmt.Errorf("duplicate team member id %q", member.ID)
		}
		pathKey := strings.ToLower(member.Path)
		if _, ok := paths[pathKey]; ok {
			return fmt.Errorf("duplicate team member path %q", member.Path)
		}
		ids[member.ID] = struct{}{}
		paths[pathKey] = struct{}{}
		leadFound = leadFound || member.ID == teamTemplate.LeadMemberID
		teamTemplate.Members[index] = member
	}
	if !leadFound {
		return fmt.Errorf("team.lead_member_id does not match a team member")
	}
	teamTemplate.Description = strings.TrimSpace(teamTemplate.Description)
	return nil
}

func isSupportedTemplateRuntimeKind(kind string) bool {
	switch normalizeTemplateRuntimeKind(kind) {
	case runtime.KindCodex, runtime.KindDSH:
		return true
	default:
		return false
	}
}

func CanPublishCommunityTemplateRuntime(kind string) bool {
	switch normalizeTemplateRuntimeKind(kind) {
	case runtime.KindCodex, runtime.KindDSH:
		return true
	default:
		return false
	}
}

func normalizeTemplateRuntimeOptions(runtimeKind string, raw map[string]any) (map[string]any, error) {
	value, present := raw[LocalWorkspaceDirOption]
	if !present {
		return normalizeTemplateModes(runtimeKind, raw)
	}
	dir, ok := value.(string)
	if !ok {
		return nil, fmt.Errorf("runtime_options.%s must be a string", LocalWorkspaceDirOption)
	}
	dir = strings.TrimSpace(dir)
	if strings.ContainsRune(dir, 0) {
		return nil, fmt.Errorf("runtime_options.%s contains NUL", LocalWorkspaceDirOption)
	}
	modes := maps.Clone(raw)
	delete(modes, LocalWorkspaceDirOption)
	options, err := normalizeTemplateModes(runtimeKind, modes)
	if err != nil || dir == "" {
		return options, err
	}
	if options == nil {
		options = make(map[string]any)
	}
	options[LocalWorkspaceDirOption] = dir
	return options, nil
}

func normalizeTemplateModes(runtimeKind string, raw map[string]any) (map[string]any, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	runtimeKind = normalizeTemplateRuntimeKind(runtimeKind)
	if runtimeKind == runtime.KindDSH {
		for key := range raw {
			if key != runtimedsh.PermissionModeOptionKey && key != runtimedsh.MemoryModeOptionKey {
				return nil, fmt.Errorf("DSH runtime_options supports only local_workspace_dir, permission_mode and memory_mode")
			}
		}
		opts, err := runtimedsh.DecodeRuntimeOptions(raw)
		if err != nil {
			return nil, fmt.Errorf("DSH runtime_options are invalid: %w", err)
		}
		return map[string]any{runtimedsh.PermissionModeOptionKey: opts.PermissionMode, runtimedsh.MemoryModeOptionKey: opts.MemoryMode}, nil
	}
	if runtimeKind != runtime.KindCodex {
		return nil, fmt.Errorf("runtime_options are supported only for Codex and DSH worker templates")
	}
	for key := range raw {
		if key != "execution_mode" && key != "memory_mode" {
			return nil, fmt.Errorf("runtime_options supports only local_workspace_dir, execution_mode and memory_mode")
		}
	}
	out := make(map[string]any, len(raw))
	if value, ok := raw["execution_mode"]; ok {
		mode, ok := value.(string)
		if !ok {
			return nil, fmt.Errorf("runtime_options.execution_mode must be a string")
		}
		mode = strings.ToLower(strings.TrimSpace(mode))
		switch mode {
		case "standard", "read_only":
			out["execution_mode"] = mode
		default:
			return nil, fmt.Errorf("runtime_options.execution_mode must be %q or %q", "standard", "read_only")
		}
	}
	if value, ok := raw["memory_mode"]; ok {
		mode, ok := value.(string)
		if !ok {
			return nil, fmt.Errorf("runtime_options.memory_mode must be a string")
		}
		mode = strings.ToLower(strings.TrimSpace(mode))
		switch mode {
		case "enabled", "disabled":
			out["memory_mode"] = mode
		default:
			return nil, fmt.Errorf("runtime_options.memory_mode must be %q or %q", "enabled", "disabled")
		}
	}
	return out, nil
}

func cloneTemplateRuntimeOptions(raw map[string]any) map[string]any {
	if len(raw) == 0 {
		return nil
	}
	out := make(map[string]any, len(raw))
	for key, value := range raw {
		out[key] = value
	}
	return out
}

func normalizeTemplateModelConfig(raw *apitypes.TemplateModelConfig) (*apitypes.TemplateModelConfig, error) {
	if raw == nil {
		return nil, nil
	}
	normalized := &apitypes.TemplateModelConfig{
		ModelID:         strings.TrimSpace(raw.ModelID),
		AutoProfile:     raw.AutoProfile,
		ReasoningEffort: config.NormalizeReasoningEffort(raw.ReasoningEffort),
	}
	if err := config.ValidateAutoRoutingProfile(normalized.ModelID, normalized.AutoProfile); err != nil {
		return nil, fmt.Errorf("model_config: %w", err)
	}
	if normalized.ModelID == "" && normalized.ReasoningEffort == "" {
		return nil, nil
	}
	if !config.UsesModelReasoningDefault(normalized.ReasoningEffort) &&
		normalized.ReasoningEffort != config.ReasoningEffortNone &&
		!config.HasExplicitReasoningEffort(normalized.ReasoningEffort) {
		return nil, fmt.Errorf("model_config.reasoning_effort is invalid: %q", raw.ReasoningEffort)
	}
	return normalized, nil
}

func requiresTemplateImage(runtimeKind string) bool {
	return runtime.RuntimeConfigForKind(runtimeKind).Sandboxed
}

func parseManifestUpdatedAt(value string) (time.Time, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}, nil
	}
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return time.Time{}, fmt.Errorf("invalid updated_at %q", value)
	}
	return parsed.UTC(), nil
}

const (
	TemplateRoleManager = "manager"
	TemplateRoleWorker  = "worker"
)

func normalizeTemplateRole(role string) string {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case TemplateRoleManager:
		return TemplateRoleManager
	case TemplateRoleWorker:
		return TemplateRoleWorker
	default:
		return strings.ToLower(strings.TrimSpace(role))
	}
}
