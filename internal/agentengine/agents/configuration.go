package agents

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"reflect"
	"strings"
	"time"

	"csgclaw/internal/config"
	"csgclaw/internal/identity"
	"csgclaw/internal/knowledgebase"
	"csgclaw/internal/mcpschema"
	agentruntime "csgclaw/internal/runtime"
	"csgclaw/internal/sandbox"
	"csgclaw/internal/utils"
)

func normalizeUpdateFieldMask(fieldMask []string) map[string]struct{} {
	if len(fieldMask) == 0 {
		return nil
	}
	out := make(map[string]struct{}, len(fieldMask))
	for _, field := range fieldMask {
		normalized := strings.ToLower(strings.TrimSpace(field))
		if normalized == "" {
			continue
		}
		out[normalized] = struct{}{}
	}
	return out
}

func updateIncludesRuntimeOptions(req UpdateRequest) bool {
	fieldMask := normalizeUpdateFieldMask(req.FieldMask)
	if len(fieldMask) == 0 {
		return req.RuntimeOptions != nil
	}
	_, ok := fieldMask["runtime_options"]
	return ok
}

// EffectiveAgentProfileForUpdate returns the model profile that Update will
// validate after applying its field mask, catalog selector, and inherited
// provider-reference rules.
func (s *Controller) EffectiveAgentProfileForUpdate(id string, req UpdateRequest) (AgentProfile, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return AgentProfile{}, fmt.Errorf("agent id is required")
	}
	if s == nil {
		return AgentProfile{}, fmt.Errorf("agent service is required")
	}

	s.mu.RLock()
	defer s.mu.RUnlock()
	current, _, ok := s.agentByIDLocked(id)
	if !ok {
		return AgentProfile{}, fmt.Errorf("agent %q not found", id)
	}
	profile := cloneProfile(current.AgentProfile)
	fieldMask := normalizeUpdateFieldMask(req.FieldMask)
	_, profileRequested := fieldMask["agent_profile"]
	if len(fieldMask) == 0 {
		profileRequested = req.AgentProfile != nil
	}
	if profileRequested && req.AgentProfile != nil {
		profile = cloneProfile(*req.AgentProfile)
		if strings.TrimSpace(profile.APIKey) == "" {
			profile.APIKey = current.AgentProfile.APIKey
		}
		profile = s.inheritModelProviderReference(profile, current)
		return profile, nil
	}
	if len(fieldMask) == 0 {
		selector := strings.TrimSpace(current.Profile)
		if req.Profile != nil {
			selector = strings.TrimSpace(*req.Profile)
		}
		if selected, found := CatalogProviderModelConfig(s.catalog(), selector); found {
			selected.Name = current.AgentProfile.Name
			selected.Description = current.AgentProfile.Description
			selected.AutoProfile = current.AgentProfile.AutoProfile
			selected.ReasoningEffort = current.AgentProfile.ReasoningEffort
			selected.EnableFastMode = current.AgentProfile.EnableFastMode
			selected.RequestOptions = current.AgentProfile.RequestOptions
			selected.Env = current.AgentProfile.Env
			selected.ImageGeneration = current.AgentProfile.ImageGeneration
			selected.VideoGeneration = current.AgentProfile.VideoGeneration
			selected.SpeechRecognition = current.AgentProfile.SpeechRecognition
			return selected, nil
		}
	}
	return profile, nil
}

func (s *Controller) UpdateAgentProfile(id string, profile AgentProfile) (AgentProfileView, error) {
	if err := config.ValidateAutoRoutingProfile(profile.ModelID, profile.AutoProfile); err != nil {
		return AgentProfileView{}, err
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return AgentProfileView{}, fmt.Errorf("agent id is required")
	}
	if s == nil {
		return AgentProfileView{}, fmt.Errorf("agent service is required")
	}

	s.RefreshCatalogFromState(s.state)
	s.mu.Lock()
	current, key, ok := s.agentByIDLocked(id)
	if !ok {
		s.mu.Unlock()
		return AgentProfileView{}, fmt.Errorf("agent %q not found", id)
	}
	if strings.TrimSpace(profile.APIKey) == "" {
		profile.APIKey = current.AgentProfile.APIKey
	}
	profile = s.inheritModelProviderReference(profile, current)
	previous := current
	normalized := normalizeProfileForAgentRuntime(profile, current.RuntimeOptions, current.Name, current.Description, current.RuntimeKind, nil)
	runtimePrevious := s.hydrateProfileFromCatalogLocked(previous.AgentProfile)
	runtimeNormalized := s.hydrateProfileFromCatalogLocked(normalized)
	runtimeKind := strings.TrimSpace(current.RuntimeKind)
	runtimeRunning := isRuntimeRunning(current)
	change := runtimeConfigChangeForAgent(runtimePrevious, runtimeNormalized, previous.RuntimeOptions, current.RuntimeOptions)
	s.mu.Unlock()

	if runtimeNormalized.ProfileComplete {
		if err := s.validateRuntimeConfig(context.Background(), runtimeKind, change.Current); err != nil {
			return AgentProfileView{}, err
		}
	}
	restartRequired, err := s.runtimeConfigRestartRequired(runtimeKind, change)
	if err != nil {
		return AgentProfileView{}, err
	}

	s.mu.Lock()
	current, key, ok = s.agentByIDLocked(id)
	if !ok {
		s.mu.Unlock()
		return AgentProfileView{}, fmt.Errorf("agent %q not found", id)
	}
	normalized.EnvRestartRequired = restartRequired
	current.AgentProfile = s.resolveAPIProtocolForProfileLocked(normalized)
	current.ProfileComplete = normalized.ProfileComplete
	current.Profile = profileSelector(normalized)
	current.DetectionResults = nil
	if current.ProfileComplete && strings.EqualFold(strings.TrimSpace(current.Status), "profile_incomplete") {
		current.Status = string(sandbox.StateStopped)
	}
	s.putAgentLocked(key, current)
	if err := s.saveLocked(); err != nil {
		s.mu.Unlock()
		return AgentProfileView{}, err
	}
	s.mu.Unlock()
	if err := s.reconcileRuntimeConfig(context.Background(), previous, current); err != nil {
		return AgentProfileView{}, err
	}
	if restartRequired && (runtimeRunning || previous.DesiredState == DesiredStateRunning) && isHostRuntimeKind(runtimeKind) {
		if _, err := s.restartRuntime(context.Background(), id); err != nil {
			return AgentProfileView{}, err
		}
	}
	got, ok := s.Agent(id)
	if !ok {
		return AgentProfileView{}, fmt.Errorf("agent %q not found", id)
	}
	return profileViewWithAgentRuntimeOptions(got.AgentProfile, got.RuntimeOptions, got.RuntimeKind, got.DetectionResults), nil
}

func profileRestartRequired(current Agent, next AgentProfile) bool {
	return !profilesEqualEnv(current.AgentProfile, next)
}

func profileRuntimeInputsEqual(a, b AgentProfile) bool {
	return strings.TrimSpace(a.Provider) == strings.TrimSpace(b.Provider) &&
		strings.TrimSpace(a.ModelProviderID) == strings.TrimSpace(b.ModelProviderID) &&
		strings.TrimRight(strings.TrimSpace(a.BaseURL), "/") == strings.TrimRight(strings.TrimSpace(b.BaseURL), "/") &&
		strings.TrimSpace(a.APIKey) == strings.TrimSpace(b.APIKey) &&
		strings.TrimSpace(a.ModelID) == strings.TrimSpace(b.ModelID) &&
		a.AutoProfile == b.AutoProfile &&
		strings.TrimSpace(a.ReasoningEffort) == strings.TrimSpace(b.ReasoningEffort) &&
		reflect.DeepEqual(a.Headers, b.Headers) &&
		reflect.DeepEqual(a.RequestOptions, b.RequestOptions)
}

func (s *Controller) UpdateRecord(ctx context.Context, id string, req UpdateRequest) (Agent, error) {
	if s == nil {
		return Agent{}, fmt.Errorf("agent service is required")
	}
	ctx, release, err := s.acquireAgentLifecycle(ctx, id)
	if err != nil {
		return Agent{}, err
	}
	defer release()
	return s.update(ctx, id, req)
}

func (s *Controller) update(ctx context.Context, id string, req UpdateRequest) (Agent, error) {
	return s.applyUpdate(ctx, id, req, false, "")
}

func (s *Controller) applyUpdate(ctx context.Context, id string, req UpdateRequest, allowManagerRuntimeOptions bool, templateRef string) (Agent, error) {
	if req.AgentProfile != nil {
		if err := config.ValidateAutoRoutingProfile(req.AgentProfile.ModelID, req.AgentProfile.AutoProfile); err != nil {
			return Agent{}, err
		}
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return Agent{}, fmt.Errorf("agent id is required")
	}
	if s == nil {
		return Agent{}, fmt.Errorf("agent service is required")
	}

	s.mu.Lock()
	current, key, ok := s.agentByIDLocked(id)
	if !ok {
		s.mu.Unlock()
		return Agent{}, fmt.Errorf("agent %q not found", id)
	}
	// Tool switches are consumed at runtime startup and can be saved even
	// before the agent is provisioned.
	toolOptionsOnly := req.updateToolStates && req.RuntimeOptions != nil &&
		onlyToolStatesChanged(current.RuntimeOptions, *req.RuntimeOptions)
	if isManagerAgent(current) && !allowManagerRuntimeOptions && !(toolOptionsOnly && !req.RuntimeSelectionRequested) {
		if err := validateManagerUpdateRuntimeConfig(req); err != nil {
			s.mu.Unlock()
			return Agent{}, err
		}
	}
	previous := current
	runtimeKind := strings.TrimSpace(current.RuntimeKind)
	runtimeRunning := isRuntimeRunning(current)
	restartRequired := false
	fieldMask := normalizeUpdateFieldMask(req.FieldMask)
	hasFieldMask := len(fieldMask) > 0
	updateRequested := func(field string, legacy bool) bool {
		if !hasFieldMask {
			return legacy
		}
		_, ok := fieldMask[field]
		return ok
	}
	instructionsUpdated := updateRequested("instructions", req.Instructions != nil)
	runtimeOptionsUpdated := updateRequested("runtime_options", req.RuntimeOptions != nil)
	mcpServersUpdated := updateRequested("mcpservers", req.MCPServersSet)
	runtimeCredentialsUpdated := updateRequested("runtime_credentials", req.RuntimeCredentials != nil)
	runtimeInitShellUpdated := updateRequested("runtime_init_shell", req.RuntimeInitShell != nil)
	runtimeProvisionUpdated := runtimeCredentialsUpdated || runtimeInitShellUpdated
	if mcpServersUpdated && !req.MCPServersSet {
		s.mu.Unlock()
		return Agent{}, fmt.Errorf("field_mask includes mcpServers but request is missing mcpServers")
	}
	if updateRequested("name", req.Name != nil) {
		if req.Name == nil {
			s.mu.Unlock()
			return Agent{}, fmt.Errorf("field_mask includes name but request is missing name")
		}
		name := strings.TrimSpace(*req.Name)
		if name == "" {
			s.mu.Unlock()
			return Agent{}, fmt.Errorf("name is required")
		}
		if err := identity.ValidateAgentName(name); err != nil {
			s.mu.Unlock()
			return Agent{}, err
		}
		if strings.EqualFold(name, ManagerName) && !isManagerAgent(current) {
			s.mu.Unlock()
			return Agent{}, fmt.Errorf("name %q is reserved", name)
		}
		for otherID, other := range s.agents {
			if otherID != id && strings.EqualFold(strings.TrimSpace(other.Name), name) {
				s.mu.Unlock()
				return Agent{}, fmt.Errorf("agent name %q already exists", name)
			}
		}
		if current.Name != name {
			current.NamedBy = identityActor(ctx)
		}
		current.Name = name
	}
	if updateRequested("display_name", req.DisplayName != nil) {
		if req.DisplayName == nil || current.ID != ManagerUserID {
			s.mu.Unlock()
			return Agent{}, fmt.Errorf("display_name can only be set for the default Manager")
		}
		name := strings.TrimSpace(*req.DisplayName)
		if name != "" {
			if err := identity.ValidateAgentName(name); err != nil {
				s.mu.Unlock()
				return Agent{}, err
			}
		}
		current.DisplayName = name
	}
	if updateRequested("description", req.Description != nil) {
		if req.Description == nil {
			s.mu.Unlock()
			return Agent{}, fmt.Errorf("field_mask includes description but request is missing description")
		}
		current.Description = strings.TrimSpace(*req.Description)
	}
	if instructionsUpdated {
		if req.Instructions == nil {
			s.mu.Unlock()
			return Agent{}, fmt.Errorf("field_mask includes instructions but request is missing instructions")
		}
		instructions := strings.TrimSpace(*req.Instructions)
		current.Instructions = instructions
	}
	if updateRequested("image", req.Image != nil) {
		if req.Image == nil {
			s.mu.Unlock()
			return Agent{}, fmt.Errorf("field_mask includes image but request is missing image")
		}
		current.Image = strings.TrimSpace(*req.Image)
	}
	if updateRequested("avatar", req.Avatar != nil) {
		if req.Avatar == nil {
			s.mu.Unlock()
			return Agent{}, fmt.Errorf("field_mask includes avatar but request is missing avatar")
		}
		current.Avatar = strings.TrimSpace(*req.Avatar)
	}
	if updateRequested("profile", req.Profile != nil) {
		if req.Profile == nil {
			s.mu.Unlock()
			return Agent{}, fmt.Errorf("field_mask includes profile but request is missing profile")
		}
		current.Profile = strings.TrimSpace(*req.Profile)
	}
	if runtimeCredentialsUpdated {
		if req.RuntimeCredentials == nil {
			s.mu.Unlock()
			return Agent{}, fmt.Errorf("field_mask includes runtime_credentials but request is missing credentials")
		}
		_, initShell := current.RuntimeProvision()
		current.SetRuntimeProvision(*req.RuntimeCredentials, initShell)
	}
	if runtimeInitShellUpdated {
		if req.RuntimeInitShell == nil {
			s.mu.Unlock()
			return Agent{}, fmt.Errorf("field_mask includes runtime_init_shell but request is missing initShell")
		}
		credentials, _ := current.RuntimeProvision()
		current.SetRuntimeProvision(credentials, *req.RuntimeInitShell)
	}
	agentProfileUpdated := updateRequested("agent_profile", req.AgentProfile != nil)
	if !hasFieldMask && !agentProfileUpdated && strings.TrimSpace(current.Profile) != "" {
		if selected, ok := CatalogProviderModelConfig(s.catalog(), current.Profile); ok {
			selected.Name = current.AgentProfile.Name
			selected.Description = current.AgentProfile.Description
			selected.AutoProfile = current.AgentProfile.AutoProfile
			selected.ReasoningEffort = current.AgentProfile.ReasoningEffort
			selected.EnableFastMode = current.AgentProfile.EnableFastMode
			selected.RequestOptions = current.AgentProfile.RequestOptions
			selected.Env = current.AgentProfile.Env
			selected.ImageGeneration = current.AgentProfile.ImageGeneration
			selected.VideoGeneration = current.AgentProfile.VideoGeneration
			selected.SpeechRecognition = current.AgentProfile.SpeechRecognition
			req.AgentProfile = &selected
			agentProfileUpdated = true
		}
	}
	if req.workspaceSource != "" {
		current.workspaceSource = req.workspaceSource
		current.templateWorkspaceDir = req.templateWorkspaceDir
	}
	if agentProfileUpdated || runtimeOptionsUpdated || mcpServersUpdated {
		profile := current.AgentProfile
		if agentProfileUpdated {
			if req.AgentProfile == nil {
				s.mu.Unlock()
				return Agent{}, fmt.Errorf("field_mask includes agent_profile but request is missing agent_profile")
			}
			profile = *req.AgentProfile
			if strings.TrimSpace(profile.APIKey) == "" {
				profile.APIKey = current.AgentProfile.APIKey
			}
			profile = s.inheritModelProviderReference(profile, current)
		}
		var patch map[string]any
		if runtimeOptionsUpdated {
			if req.RuntimeOptions == nil {
				empty := map[string]any{}
				req.RuntimeOptions = &empty
			}
			patch = *req.RuntimeOptions
			if err := validateWorkerRuntimeOptions(patch); err != nil {
				s.mu.Unlock()
				return Agent{}, err
			}
		}
		mergedFlat := runtimeOptionsAfterPatch(current.RuntimeKind, current.RuntimeOptions, nil)
		if runtimeOptionsUpdated {
			mergedFlat = utils.CloneAnyMap(patch)
			if !req.updateToolStates {
				mergedFlat = preserveToolStates(current.RuntimeOptions, mergedFlat)
			}
			if req.workspaceSource == "" {
				var err error
				mergedFlat, current.workspaceSource, err = current.updatedWorkspaceOptions(mergedFlat)
				if err != nil {
					s.mu.Unlock()
					return Agent{}, err
				}
			}
			current.RuntimeOptions = utils.CloneAnyMap(mergedFlat)
		} else {
			current.RuntimeOptions = nextAgentRuntimeOptions(current.RuntimeKind, current.RuntimeOptions, mergedFlat)
		}
		if mcpServersUpdated {
			if req.MCPServers == nil {
				current.MCPServers = nil
			} else {
				normalizedMCPServers, err := normalizeMCPServers(*req.MCPServers)
				if err != nil {
					s.mu.Unlock()
					return Agent{}, err
				}
				current.MCPServers = normalizedMCPServers
			}
		}
		normalized := normalizeProfileForAgentRuntime(profile, current.RuntimeOptions, current.Name, current.Description, current.RuntimeKind, mergedFlat)
		runtimePrevious := s.hydrateProfileFromCatalogLocked(previous.AgentProfile)
		runtimeNormalized := s.hydrateProfileFromCatalogLocked(normalized)
		change := runtimeConfigChangeForAgent(runtimePrevious, runtimeNormalized, previous.RuntimeOptions, current.RuntimeOptions)
		mcpChange := mcpServersChangeForAgent(previous.MCPServers, current.MCPServers)
		runtimeConfigUpdated := agentProfileUpdated || runtimeOptionsUpdated
		validateRuntimeConfig := agentProfileUpdated || runtimeOptionsUpdated && !toolOptionsOnly
		restartRequired = profileRestartRequired(previous, normalized)
		if runtimeConfigUpdated {
			controllerRestartRequired, err := s.runtimeConfigRestartRequired(runtimeKind, change)
			if err != nil {
				s.mu.Unlock()
				return Agent{}, err
			}
			restartRequired = restartRequired || controllerRestartRequired
		}
		if mcpServersUpdated {
			controllerMCPRestartRequired, err := s.mcpServersRestartRequired(runtimeKind, mcpChange)
			if err != nil {
				s.mu.Unlock()
				return Agent{}, err
			}
			restartRequired = restartRequired || controllerMCPRestartRequired
		}
		normalized.EnvRestartRequired = restartRequired
		current.AgentProfile = normalized
		current.ProfileComplete = normalized.ProfileComplete
		current.Profile = profileSelector(normalized)
		current.DetectionResults = nil
		if current.ProfileComplete && strings.EqualFold(strings.TrimSpace(current.Status), "profile_incomplete") {
			current.Status = string(sandbox.StateStopped)
		}
		validateProfile := validateRuntimeConfig && runtimeNormalized.ProfileComplete
		if validateProfile || mcpServersUpdated {
			s.mu.Unlock()
			if validateProfile {
				if err := s.validateTemplateRuntimeConfig(ctx, templateRef, runtimeKind, change.Current); err != nil {
					return Agent{}, err
				}
			}
			if mcpServersUpdated {
				if err := s.validateMCPServers(ctx, runtimeKind, mcpChange.Current); err != nil {
					return Agent{}, err
				}
			}
			s.mu.Lock()
			if _, key, ok = s.agentByIDLocked(id); !ok {
				s.mu.Unlock()
				return Agent{}, fmt.Errorf("agent %q not found", id)
			}
		}
	}
	enterPrivateProvisioning := runtimeKind == RuntimeKindCodex && previous.workspaceSource == "" && current.workspaceSource != ""
	if enterPrivateProvisioning && len(previous.runtimeCredentials) > 0 {
		migration, err := newCredentialMigration(previous)
		if err != nil {
			s.mu.Unlock()
			return Agent{}, err
		}
		current.credentialMigration = migration
	}
	if runtimeProvisionUpdated || enterPrivateProvisioning && (current.credentialMigration != nil || strings.TrimSpace(current.runtimeInitShell) != "") {
		previousCredentials, _ := previous.RuntimeProvision()
		runtimeImpl, err := s.runtimeForKind(runtimeKind)
		if err != nil {
			s.mu.Unlock()
			return Agent{}, err
		}
		s.mu.Unlock()
		if err := s.provisionRuntimeForAgentWithPrevious(ctx, runtimeImpl, current, sortedStringKeys(previousCredentials), ""); err != nil {
			return Agent{}, fmt.Errorf("provision Runtime credentials and initShell: %w", err)
		}
		s.mu.Lock()
		if _, key, ok = s.agentByIDLocked(id); !ok {
			s.mu.Unlock()
			return Agent{}, fmt.Errorf("agent %q not found", id)
		}
	}
	if req.SkillStates != nil {
		current.SkillStates = maps.Clone(*req.SkillStates)
		current.AgentProfile.EnvRestartRequired = true
	}
	current.UpdatedAt = time.Now().UTC()
	s.putAgentLocked(key, current)
	s.syncRuntimeRecordLocked(current)
	if err := s.saveLocked(); err != nil {
		s.putAgentLocked(key, previous)
		s.syncRuntimeRecordLocked(previous)
		s.mu.Unlock()
		return Agent{}, err
	}
	s.mu.Unlock()
	if err := s.finishCredentialMigration(ctx, current); err != nil {
		return Agent{}, err
	}
	current.credentialMigration = nil
	if instructionsUpdated || agentProfileUpdated || runtimeOptionsUpdated && !toolOptionsOnly {
		if err := s.reconcileRuntimeConfig(ctx, previous, current); err != nil {
			return Agent{}, err
		}
	}
	deferred, _ := ctx.Value(deferResourceRestartKey{}).(bool)
	if deferred {
		return current, nil
	}
	if mcpServersUpdated {
		if err := s.reconcileMCPServers(ctx, previous, current); err != nil {
			return Agent{}, err
		}
	}
	if restartRequired && (runtimeRunning || previous.DesiredState == DesiredStateRunning) && isHostRuntimeKind(runtimeKind) {
		if _, err := s.restartRuntime(ctx, id); err != nil {
			return Agent{}, err
		}
	}

	updated, ok := s.Agent(id)
	if !ok {
		return Agent{}, fmt.Errorf("agent %q not found", id)
	}
	if mcpServersUpdated && restartRequired && runtimeRunning && isManagerAgent(updated) && updated.AgentProfile.EnvRestartRequired {
		return s.RecreateRecord(ctx, id)
	}

	if instructionsUpdated && !restartRequired && (isRuntimeRunning(updated) || updated.DesiredState == DesiredStateRunning) {
		return s.reloadRuntimeLocked(ctx, updated)
	}
	return updated, nil
}

func (s *Controller) AddMCPServersFromHub(ctx context.Context, id string, names []string, catalogServers map[string]any) (Agent, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return Agent{}, fmt.Errorf("agent id is required")
	}
	if s == nil {
		return Agent{}, fmt.Errorf("agent service is required")
	}
	names = normalizeMCPServerNames(names)
	if len(names) == 0 {
		return Agent{}, fmt.Errorf("mcp server names are required")
	}
	serverConfigs := make(map[string]any, len(names))
	for _, name := range names {
		rawServer, ok := catalogServers[name]
		if !ok {
			return Agent{}, fmt.Errorf("mcp server %q not found", name)
		}
		serverConfig, err := runtimeMCPServerConfigFromCatalog(name, rawServer)
		if err != nil {
			return Agent{}, err
		}
		serverConfigs[name] = serverConfig
	}

	ctx, release, err := s.acquireAgentLifecycle(ctx, id)
	if err != nil {
		return Agent{}, err
	}
	defer release()

	s.mu.RLock()
	current, _, ok := s.agentByIDLocked(id)
	s.mu.RUnlock()
	if !ok {
		return Agent{}, fmt.Errorf("agent %q not found", id)
	}
	currentServers, err := s.currentMCPServersForManagement(ctx, current)
	if err != nil {
		return Agent{}, err
	}
	mergedServers := make(map[string]any, len(currentServers)+len(serverConfigs))
	for name, serverConfig := range currentServers {
		mergedServers[name] = serverConfig
	}
	for _, name := range names {
		mergedServers[name] = serverConfigs[name]
	}
	return s.update(ctx, id, UpdateRequest{
		MCPServers:    &mergedServers,
		MCPServersSet: true,
		FieldMask:     []string{"mcpServers"},
	})
}

func (s *Controller) DeleteMCPServers(ctx context.Context, id string, names []string) (Agent, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return Agent{}, fmt.Errorf("agent id is required")
	}
	if s == nil {
		return Agent{}, fmt.Errorf("agent service is required")
	}
	names = normalizeMCPServerNames(names)
	if len(names) == 0 {
		return Agent{}, fmt.Errorf("mcp server names are required")
	}

	ctx, release, err := s.acquireAgentLifecycle(ctx, id)
	if err != nil {
		return Agent{}, err
	}
	defer release()

	s.mu.RLock()
	current, _, ok := s.agentByIDLocked(id)
	s.mu.RUnlock()
	if !ok {
		return Agent{}, fmt.Errorf("agent %q not found", id)
	}
	servers, err := s.currentMCPServersForManagement(ctx, current)
	if err != nil {
		return Agent{}, err
	}
	for _, name := range names {
		if _, ok := servers[name]; !ok {
			return Agent{}, fmt.Errorf("mcp server %q not found", name)
		}
	}
	for _, name := range names {
		delete(servers, name)
	}
	return s.update(ctx, id, UpdateRequest{
		MCPServers:    &servers,
		MCPServersSet: true,
		FieldMask:     []string{"mcpServers"},
	})
}

// currentMCPServersForManagement uses persisted MCPServers once an agent has
// entered CSGClaw management. It deliberately returns that stored state
// without revalidating it: a later validation rule must not prevent an
// operator from deleting a legacy or malformed MCP entry. Update validates the
// resulting desired state before it is persisted or provisioned.
//
// For an unmanaged agent, it reads the runtime configuration once so the first
// management action can adopt every server.
func (s *Controller) currentMCPServersForManagement(ctx context.Context, current Agent) (map[string]any, error) {
	if current.MCPServers != nil {
		return cloneMCPServers(current.MCPServers), nil
	}

	runtimeKind := strings.TrimSpace(current.RuntimeKind)
	if runtimeKind == "" {
		return nil, nil
	}
	rt, err := s.runtimeForKind(runtimeKind)
	if err != nil {
		return nil, err
	}
	lister, ok := rt.(agentruntime.MCPServersListController)
	if !ok {
		return nil, nil
	}

	listed, err := lister.ListMCPServers(ctx, runtimeHandleForAgent(current), agentruntime.MCPServersSnapshot{})
	if err != nil {
		return nil, fmt.Errorf("read runtime mcpServers for agent %q: %w", current.ID, err)
	}
	servers, err := mcpschema.NormalizeMCPServers(listed.Servers)
	if err != nil {
		return nil, fmt.Errorf("normalize runtime mcpServers for agent %q: %w", current.ID, err)
	}
	return servers, nil
}

func normalizeMCPServerNames(values []string) []string {
	names := make([]string, 0, len(values))
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		name := strings.TrimSpace(value)
		if name == "" {
			continue
		}
		if _, exists := seen[name]; exists {
			continue
		}
		seen[name] = struct{}{}
		names = append(names, name)
	}
	return names
}

func runtimeMCPServerConfigFromCatalog(name string, raw any) (map[string]any, error) {
	rawConfig, ok := raw.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("mcp server %q config must be an object", name)
	}
	normalized, err := mcpschema.NormalizeMCPServers(map[string]any{name: rawConfig})
	if err != nil {
		return nil, err
	}
	serverConfig, ok := normalized[name].(map[string]any)
	if !ok {
		return nil, fmt.Errorf("mcp server %q config must be an object", name)
	}
	delete(serverConfig, "description")
	return serverConfig, nil
}

func preserveToolStates(source, options map[string]any) map[string]any {
	if states, ok := source[agentruntime.ToolStatesOption]; ok {
		if options == nil {
			options = make(map[string]any)
		}
		options[agentruntime.ToolStatesOption] = states
	} else {
		delete(options, agentruntime.ToolStatesOption)
	}
	return options
}

func onlyToolStatesChanged(previous, current map[string]any) bool {
	if reflect.DeepEqual(previous[agentruntime.ToolStatesOption], current[agentruntime.ToolStatesOption]) {
		return false
	}
	before, after := maps.Clone(previous), maps.Clone(current)
	delete(before, agentruntime.ToolStatesOption)
	delete(after, agentruntime.ToolStatesOption)
	return maps.EqualFunc(before, after, reflect.DeepEqual)
}

func validateManagerUpdateRuntimeConfig(req UpdateRequest) error {
	if updateIncludesRuntimeOptions(req) {
		return fmt.Errorf("manager runtime options are managed automatically")
	}
	if !req.RuntimeSelectionRequested {
		return nil
	}
	sandboxEnabled := false
	if req.SandboxEnabled != nil {
		sandboxEnabled = *req.SandboxEnabled
	}
	cfg, err := agentruntime.RuntimeConfigFromSelection(req.RuntimeKind, req.RuntimeName, sandboxEnabled)
	if err != nil {
		return err
	}
	if cfg.LegacyKind() == RuntimeKindCodex && cfg.Name == RuntimeNameCodex && !cfg.Sandboxed {
		return nil
	}
	return fmt.Errorf("manager runtime is fixed to codex")
}

func runtimeConfigChangeForAgent(previousProfile, currentProfile AgentProfile, previousOptions, currentOptions map[string]any) agentruntime.RuntimeConfigChange {
	return agentruntime.RuntimeConfigChange{
		Previous: runtimeConfigSnapshotForAgent(previousProfile, previousOptions),
		Current:  runtimeConfigSnapshotForAgent(currentProfile, currentOptions),
	}
}

func runtimeConfigSnapshotForAgent(profile AgentProfile, options map[string]any) agentruntime.RuntimeConfigSnapshot {
	var autoCompact *bool
	if value, ok := options["auto_compact"].(string); ok {
		enabled := value != "disabled"
		autoCompact = &enabled
	}
	profile = normalizeProfile(profile, profile.Name, profile.Description)
	return agentruntime.RuntimeConfigSnapshot{
		Profile: agentruntime.RuntimeProfileConfig{
			ModelMetadata:   profile.ModelMetadata,
			AutoCompact:     autoCompact,
			APIProtocol:     profile.APIProtocol,
			Provider:        strings.TrimSpace(profile.Provider),
			OpenCSGGateway:  profile.UsesOpenCSGAIGateway(),
			BaseURL:         profileBaseURL(profile),
			APIKey:          profileAPIKey(profile),
			ModelID:         strings.TrimSpace(profile.ModelID),
			ReasoningEffort: strings.TrimSpace(profile.ReasoningEffort),
			Headers:         normalizeStringMap(profile.Headers),
			RequestOptions:  utils.CloneAnyMap(profile.RequestOptions),
		},
		Options: utils.CloneAnyMap(options),
	}
}

func mcpServersChangeForAgent(previousConfig, currentConfig map[string]any) agentruntime.MCPServersChange {
	return agentruntime.MCPServersChange{
		Previous: mcpServersSnapshotForAgent(previousConfig),
		Current:  mcpServersSnapshotForAgent(currentConfig),
	}
}

func mcpServersSnapshotForAgent(servers map[string]any) agentruntime.MCPServersSnapshot {
	return agentruntime.MCPServersSnapshot{Servers: cloneMCPServers(servers)}
}

// Platform template bootstrap must not depend on the model service being online.
// Runtime options, dependencies and MCP configuration are still validated.
func (s *Controller) validateTemplateRuntimeConfig(ctx context.Context, templateRef, runtimeKind string, current agentruntime.RuntimeConfigSnapshot) error {
	current.SkipModelAvailabilityCheck = s.server.DeploymentMode == "csghub" && strings.TrimSpace(templateRef) != ""
	return s.validateRuntimeConfig(ctx, runtimeKind, current)
}

func (s *Controller) validateRuntimeConfig(ctx context.Context, runtimeKind string, current agentruntime.RuntimeConfigSnapshot) error {
	if s == nil {
		return fmt.Errorf("agent service is required")
	}
	if err := s.checkRuntimeAvailability(ctx, runtimeKind); err != nil {
		return err
	}
	runtimeKind = strings.TrimSpace(runtimeKind)
	if runtimeKind == "" {
		return nil
	}
	rt, err := s.runtimeForKind(runtimeKind)
	if err != nil {
		return err
	}
	controller, ok := rt.(agentruntime.RuntimeConfigController)
	if !ok {
		return nil
	}
	return controller.ValidateConfig(ctx, current)
}

func (s *Controller) validateRuntimeStartConfig(ctx context.Context, runtimeKind string, current agentruntime.RuntimeConfigSnapshot) error {
	if s == nil {
		return fmt.Errorf("agent service is required")
	}
	if err := s.checkRuntimeAvailability(ctx, runtimeKind); err != nil {
		return err
	}
	runtimeKind = strings.TrimSpace(runtimeKind)
	if runtimeKind == "" {
		return nil
	}
	rt, err := s.runtimeForKind(runtimeKind)
	if err != nil {
		return err
	}
	if validator, ok := rt.(agentruntime.RuntimeStartConfigValidator); ok {
		return validator.ValidateStartConfig(ctx, current)
	}
	controller, ok := rt.(agentruntime.RuntimeConfigController)
	if !ok {
		return nil
	}
	return controller.ValidateConfig(ctx, current)
}

func (s *Controller) runtimeConfigRestartRequired(runtimeKind string, change agentruntime.RuntimeConfigChange) (bool, error) {
	if s == nil {
		return false, fmt.Errorf("agent service is required")
	}
	runtimeKind = strings.TrimSpace(runtimeKind)
	if runtimeKind == "" {
		return false, nil
	}
	rt, err := s.runtimeForKind(runtimeKind)
	if err != nil {
		return false, err
	}
	controller, ok := rt.(agentruntime.RuntimeConfigController)
	if !ok {
		return false, nil
	}
	return controller.RestartRequired(change)
}

func (s *Controller) validateMCPServers(ctx context.Context, runtimeKind string, current agentruntime.MCPServersSnapshot) error {
	if s == nil {
		return fmt.Errorf("agent service is required")
	}
	if current.Servers == nil {
		return nil
	}
	runtimeKind = strings.TrimSpace(runtimeKind)
	if runtimeKind == "" {
		return nil
	}
	rt, err := s.runtimeForKind(runtimeKind)
	if err != nil {
		return err
	}
	controller, ok := rt.(agentruntime.MCPServersController)
	if !ok {
		return fmt.Errorf("mcpServers is not supported for runtime_kind %q", runtimeKind)
	}
	servers, err := s.materializeRuntimeMCPServers(ctx, runtimeKind, "", current.Servers)
	if err != nil {
		return err
	}
	return controller.ValidateMCPServers(ctx, agentruntime.MCPServersSnapshot{Servers: servers})
}

func (s *Controller) mcpServersRestartRequired(runtimeKind string, change agentruntime.MCPServersChange) (bool, error) {
	if s == nil {
		return false, fmt.Errorf("agent service is required")
	}
	if change.Previous.Servers == nil && change.Current.Servers == nil {
		return false, nil
	}
	runtimeKind = strings.TrimSpace(runtimeKind)
	if runtimeKind == "" {
		return false, nil
	}
	rt, err := s.runtimeForKind(runtimeKind)
	if err != nil {
		return false, err
	}
	controller, ok := rt.(agentruntime.MCPServersController)
	if !ok {
		return false, fmt.Errorf("mcpServers is not supported for runtime_kind %q", runtimeKind)
	}
	return controller.MCPServersRestartRequired(change)
}

func (s *Controller) reconcileRuntimeConfig(ctx context.Context, previous, current Agent) error {
	if s == nil {
		return fmt.Errorf("agent service is required")
	}
	runtimeKind := strings.TrimSpace(current.RuntimeKind)
	if runtimeKind == "" {
		return nil
	}
	rt, err := s.runtimeForKind(runtimeKind)
	if err != nil {
		return err
	}
	controller, ok := rt.(agentruntime.RuntimeConfigController)
	if !ok {
		return nil
	}
	previous.AgentProfile = s.hydrateProfileFromCatalog(previous.AgentProfile)
	current.AgentProfile = s.hydrateProfileFromCatalog(current.AgentProfile)
	return controller.ReconcileConfig(ctx, runtimeHandleForAgent(current), runtimeConfigChangeForAgent(previous.AgentProfile, current.AgentProfile, previous.RuntimeOptions, current.RuntimeOptions))
}

func (s *Controller) reconcileMCPServers(ctx context.Context, previous, current Agent) error {
	if s == nil {
		return fmt.Errorf("agent service is required")
	}
	runtimeKind := strings.TrimSpace(current.RuntimeKind)
	if runtimeKind == "" {
		return nil
	}
	rt, err := s.runtimeForKind(runtimeKind)
	if err != nil {
		return err
	}
	controller, ok := rt.(agentruntime.MCPServersReconciler)
	if !ok {
		return fmt.Errorf("mcpServers live reconciliation is not supported for runtime_kind %q", runtimeKind)
	}
	// 已禁用或删除的 MCP 无需访问来源服务来生成旧配置。
	previousConfig := cloneMCPServers(previous.MCPServers)
	for name, raw := range previousConfig {
		currentEntry, exists := current.MCPServers[name].(map[string]any)
		if entry, ok := raw.(map[string]any); ok && (!exists || !mcpschema.ServerEnabled(currentEntry)) {
			entry["enabled"] = false
		}
	}
	previousServers, err := s.materializeRuntimeMCPServers(ctx, runtimeKind, current.ID, previousConfig)
	if err != nil {
		return err
	}
	currentServers, err := s.materializeRuntimeMCPServers(ctx, runtimeKind, current.ID, current.MCPServers)
	if err != nil {
		return err
	}
	return controller.ReconcileMCPServers(ctx, runtimeHandleForAgent(current), mcpServersChangeForAgent(previousServers, currentServers))
}

func normalizeMCPServers(config map[string]any) (map[string]any, error) {
	if config == nil {
		return nil, nil
	}
	normalized, err := mcpschema.WithServerIdentities(config)
	if err != nil {
		return nil, err
	}
	return knowledgebase.SanitizePersistedServers(normalized)
}

func (s *Controller) RecreateRecord(ctx context.Context, id string) (Agent, error) {
	ctx, release, err := s.acquireAgentLifecycle(ctx, id)
	if err != nil {
		return Agent{}, err
	}
	defer release()
	return s.recreate(ctx, id, func(ctx context.Context, got Agent) (string, error) {
		return s.imageForRecreate(ctx, got), nil
	})
}

func (s *Controller) Upgrade(ctx context.Context, id string) (Agent, error) {
	ctx, release, err := s.acquireAgentLifecycle(ctx, id)
	if err != nil {
		return Agent{}, err
	}
	defer release()
	return s.recreate(ctx, id, func(ctx context.Context, got Agent) (string, error) {
		latest, ok := s.imageForUpgrade(ctx, got)
		if !ok || strings.TrimSpace(latest) == "" {
			return "", fmt.Errorf("agent %q has no default image to upgrade", got.ID)
		}
		return latest, nil
	})
}

func (s *Controller) recreate(ctx context.Context, id string, imageFor func(context.Context, Agent) (string, error)) (_ Agent, err error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return Agent{}, fmt.Errorf("agent id is required")
	}
	got, ok := s.Agent(id)
	if !ok {
		return Agent{}, fmt.Errorf("agent %q not found", id)
	}
	if isManagerAgent(got) {
		return s.EnsureManager(ctx, true)
	}
	got.ID = canonicalAgentID(got.ID)
	got.RuntimeID = normalizeRuntimeID(got.RuntimeID, got.ID)
	profile := normalizeProfileForAgentRuntime(got.AgentProfile, got.RuntimeOptions, got.Name, got.Description, got.RuntimeKind, nil)
	profile = s.hydrateProfileFromCatalog(profile)
	if !profile.ProfileComplete {
		return Agent{}, fmt.Errorf("agent %q profile is incomplete", id)
	}
	if err := s.validateRuntimeConfig(ctx, strings.TrimSpace(got.RuntimeKind), runtimeConfigSnapshotForAgent(profile, got.RuntimeOptions)); err != nil {
		return Agent{}, err
	}
	if err := s.validateMCPServers(ctx, strings.TrimSpace(got.RuntimeKind), mcpServersSnapshotForAgent(got.MCPServers)); err != nil {
		return Agent{}, err
	}

	runtimeImpl, err := s.runtimeForKind(strings.TrimSpace(got.RuntimeKind))
	if err != nil {
		return Agent{}, err
	}
	image, err := imageFor(ctx, got)
	if err != nil {
		return Agent{}, err
	}
	runtimeKind := strings.TrimSpace(got.RuntimeKind)
	if isGatewayRuntimeKind(runtimeKind) {
		if image == "" {
			image = s.managerImage
		}
	}
	var preservedInstructions string
	if layout, layoutErr := s.agentLayout(got.ID, runtimeKind); layoutErr != nil {
		return Agent{}, layoutErr
	} else if path := strings.TrimSpace(layout.InstructionsPath); path != "" {
		if data, readErr := os.ReadFile(path); readErr == nil {
			preservedInstructions = string(data)
		} else if !errors.Is(readErr, os.ErrNotExist) {
			return Agent{}, fmt.Errorf("preserve runtime instructions: %w", readErr)
		}
	}

	runtimeProfile := s.runtimeProfileForKind(runtimeKind, got.ID, got.Name, got.Description, profile)
	createSpec := agentruntime.Spec{
		RuntimeID: normalizeRuntimeID(got.RuntimeID, got.ID),
		AgentID:   got.ID,
		AgentName: got.Name,
		Image:     image,
		Profile:   runtimeProfile,
	}
	if err := s.finishCredentialMigration(ctx, got); err != nil {
		return Agent{}, err
	}
	runtimeCredentials, runtimeInitShell := got.RuntimeProvision()
	provision := func() error {
		return s.provisionRuntime(ctx, runtimeImpl, runtimeKind, agentruntime.ProvisionRequest{
			RuntimeID:            createSpec.RuntimeID,
			AgentID:              createSpec.AgentID,
			ParticipantID:        participantIDForAgent(createSpec.AgentName, createSpec.AgentID),
			AgentName:            createSpec.AgentName,
			Instructions:         strings.TrimSpace(got.Instructions),
			TemplateInstructions: preservedInstructions,
			Profile:              runtimeProfile,
			RuntimeOptions:       utils.CloneAnyMap(got.RuntimeOptions),
			MCPServers:           cloneMCPServers(got.MCPServers),
			Credentials:          runtimeCredentials,
			PreviousCredentials:  sortedStringKeys(runtimeCredentials),
			InitShell:            runtimeInitShell,
			PrivateCredentials:   got.workspaceSource != "",
		})
	}
	deleteHandle := runtimeHandleForAgent(got)
	var (
		skillsPreservation *workspaceSkillsPreservation
		handle             agentruntime.Handle
		replacementCreated bool
		oldRuntimeDeleted  bool
		oldRuntimeStopped  bool
		committed          bool
	)
	defer func() {
		if committed {
			return
		}

		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		if replacementCreated && skillsPreservation != nil && skillsPreservation.appliedRoot != "" {
			if _, stopErr := runtimeImpl.Stop(cleanupCtx, handle); stopErr != nil && !sandbox.IsNotFound(stopErr) && !errors.Is(stopErr, os.ErrNotExist) {
				err = errors.Join(err, fmt.Errorf("stop replacement runtime before skills recovery: %w", stopErr))
			}
		}

		skillsReverted := true
		if skillsPreservation != nil {
			if revertErr := skillsPreservation.RevertRestore(); revertErr != nil {
				skillsReverted = false
				err = errors.Join(err, fmt.Errorf("return restored runtime skills to preservation dir: %w", revertErr))
			}
		}
		if replacementCreated && skillsReverted {
			cleanupErr := runtimeImpl.Delete(cleanupCtx, handle)
			if sandbox.IsNotFound(cleanupErr) {
				cleanupErr = nil
			}
			if cleanupErr != nil {
				err = errors.Join(err, fmt.Errorf("cleanup replacement runtime: %w", cleanupErr))
			} else if stoppedErr := s.observeStoppedExtensions(cleanupCtx, id); stoppedErr != nil {
				err = errors.Join(err, fmt.Errorf("clear replacement extension observations: %w", stoppedErr))
			}
		}
		if skillsPreservation != nil {
			if rollbackErr := skillsPreservation.Rollback(); rollbackErr != nil {
				err = errors.Join(err, fmt.Errorf("recover original runtime skills: %w", rollbackErr))
			}
		}
		if oldRuntimeStopped && !oldRuntimeDeleted {
			if _, restartErr := runtimeImpl.Start(cleanupCtx, deleteHandle); restartErr != nil {
				err = errors.Join(err, fmt.Errorf("restart original runtime after recreate failure: %w", restartErr))
			}
		}
		if replacementCreated {
			if _, saveErr := s.updateRuntimeState(id, agentruntime.Info{HandleID: handle.HandleID, State: agentruntime.StateFailed}); saveErr != nil {
				err = errors.Join(err, fmt.Errorf("record failed runtime replacement: %w", saveErr))
			}
		}
	}()

	_, stopErr := runtimeImpl.Stop(ctx, deleteHandle)
	if stopErr != nil && !sandbox.IsNotFound(stopErr) && !errors.Is(stopErr, os.ErrNotExist) {
		return Agent{}, fmt.Errorf("stop existing agent runtime: %w", stopErr)
	}
	oldRuntimeStopped = stopErr == nil && strings.EqualFold(strings.TrimSpace(got.Status), string(agentruntime.StateRunning))
	if err := s.refreshGatewayTemplateSkills(got.ID, runtimeKind, recreateTemplateRole(got)); err != nil {
		return Agent{}, fmt.Errorf("refresh gateway template skills: %w", err)
	}
	if err := provision(); err != nil {
		return Agent{}, fmt.Errorf("provision agent runtime: %w", err)
	}
	skillsPreservation, err = s.prepareWorkspaceSkillsPreservation(got.ID, runtimeKind, runtimeKind, recreateTemplateRole(got))
	if err != nil {
		return Agent{}, fmt.Errorf("preserve runtime skills: %w", err)
	}
	deleteErr := runtimeImpl.Delete(ctx, deleteHandle)
	if deleteErr != nil && !sandbox.IsNotFound(deleteErr) {
		return Agent{}, fmt.Errorf("remove existing agent box: %w", deleteErr)
	}
	oldRuntimeDeleted = true
	// 删除旧运行目录之后、启动新进程之前，重新安装内建技能。
	if isHostRuntimeKind(runtimeKind) {
		if err := s.installDefaultSystemSkills(got.ID, runtimeKind); err != nil {
			return Agent{}, fmt.Errorf("install default system skills after runtime deletion: %w", err)
		}
	}
	if err := s.prepareExtensions(ctx, id); err != nil {
		return Agent{}, err
	}
	handle, err = runtimeImpl.New(ctx, createSpec)
	if err != nil {
		return Agent{}, fmt.Errorf("create agent box: %w", err)
	}
	replacementCreated = true
	if skillsPreservation != nil {
		if err := skillsPreservation.Restore(); err != nil {
			return Agent{}, fmt.Errorf("restore runtime skills: %w", err)
		}
	}
	if err := s.observeStartedExtensions(ctx, id); err != nil {
		return Agent{}, err
	}
	info, err := s.runtimeInfo(ctx, runtimeImpl, handle)
	if err != nil {
		return Agent{}, fmt.Errorf("read agent runtime info: %w", err)
	}

	recreated, err := s.persistRecreatedAgent(ctx, id, image, info)
	if err != nil {
		return Agent{}, err
	}
	if skillsPreservation != nil {
		if commitErr := skillsPreservation.Commit(); commitErr != nil {
			if skillsPreservation.phase != workspaceSkillsStateCommitted {
				return Agent{}, fmt.Errorf("commit workspace skills restoration: %w", commitErr)
			}
			slog.WarnContext(context.WithoutCancel(ctx), "failed to clean committed workspace skills transaction", "agent_id", id, "error", commitErr)
		}
	}
	committed = true
	return recreated, nil
}

func (s *Controller) persistRecreatedAgent(ctx context.Context, id, image string, info agentruntime.Info) (Agent, error) {
	s.mu.Lock()
	current, key, ok := s.agentByIDLocked(id)
	if !ok {
		s.mu.Unlock()
		return Agent{}, fmt.Errorf("agent %q not found", id)
	}
	current.ID = canonicalAgentID(current.ID)
	current.RuntimeID = normalizeRuntimeID(current.RuntimeID, current.ID)
	if image = strings.TrimSpace(image); image != "" {
		current.Image = image
	}
	current.BoxID = info.HandleID
	current.Status = string(info.State)
	current.UpdatedAt = time.Now().UTC()
	if !info.CreatedAt.IsZero() {
		current.CreatedAt = info.CreatedAt.UTC()
	} else if current.CreatedAt.IsZero() {
		current.CreatedAt = time.Now().UTC()
	}
	current.AgentProfile.EnvRestartRequired = false
	current.AgentProfile.ImageUpgradeRequired = false
	current.ProfileComplete = true
	delete(s.agents, key)
	s.putAgentLocked(current.ID, current)
	s.clearRuntimeAvailabilityLocked(current.ID)
	s.syncRuntimeRecordLocked(current)
	err := s.saveLocked()
	s.mu.Unlock()
	if err != nil {
		return Agent{}, err
	}
	recreated, ok := s.Agent(current.ID)
	if !ok {
		return Agent{}, fmt.Errorf("agent %q not found", id)
	}
	return recreated, nil
}

func (s *Controller) profileForCreateRequest(ctx context.Context, spec *CreateAgentSpec) (AgentProfile, error) {
	if spec == nil {
		return AgentProfile{}, fmt.Errorf("create spec is required")
	}

	profile := spec.AgentProfile
	if strings.TrimSpace(spec.Profile) != "" {
		if selected, ok := CatalogProviderModelConfig(s.catalog(), spec.Profile); ok {
			selected.Name = profile.Name
			selected.Description = profile.Description
			if strings.TrimSpace(selected.Name) == "" {
				selected.Name = spec.Name
			}
			if strings.TrimSpace(selected.Description) == "" {
				selected.Description = spec.Description
			}
			selected.AutoProfile = profile.AutoProfile
			if strings.TrimSpace(profile.ReasoningEffort) != "" {
				selected.ReasoningEffort = profile.ReasoningEffort
			}
			selected.ImageGeneration = profile.ImageGeneration
			selected.VideoGeneration = profile.VideoGeneration
			selected.SpeechRecognition = profile.SpeechRecognition
			selected.EnableFastMode = profile.EnableFastMode
			selected.RequestOptions = profile.RequestOptions
			selected.Env = profile.Env
			profile = selected
		}
	}
	var err error
	profile, err = s.resolveCreateModelReference(profile)
	if err != nil {
		return AgentProfile{}, err
	}
	rk := strings.TrimSpace(spec.RuntimeKind)
	if isGatewayRuntimeKind(rk) {
		if strings.TrimSpace(profile.Provider) == "" || strings.TrimSpace(profile.ModelID) == "" {
			s.mu.RLock()
			defaultProfile := cloneProfile(s.profileDefaults)
			s.mu.RUnlock()
			if strings.TrimSpace(profile.Provider) == "" {
				profile.Provider = defaultProfile.Provider
			}
			if strings.TrimSpace(profile.ModelID) == "" {
				profile.ModelID = defaultProfile.ModelID
			}
			if strings.TrimSpace(profile.BaseURL) == "" {
				profile.BaseURL = defaultProfile.BaseURL
			}
			if strings.TrimSpace(profile.APIKey) == "" {
				profile.APIKey = defaultProfile.APIKey
			}
			if len(profile.Headers) == 0 {
				profile.Headers = defaultProfile.Headers
			}
			if strings.TrimSpace(profile.ReasoningEffort) == "" {
				profile.ReasoningEffort = defaultProfile.ReasoningEffort
			}
			profile.EnableFastMode = profile.EnableFastMode || defaultProfile.EnableFastMode
			if len(profile.RequestOptions) == 0 {
				profile.RequestOptions = defaultProfile.RequestOptions
			}
			if len(profile.Env) == 0 {
				profile.Env = defaultProfile.Env
			}
		}
	}
	profile = s.withDefaultAPIKeyForMatchingProfile(profile)
	runtimeOptionsAfterPatch := runtimeOptionsAfterPatch(rk, nil, spec.RuntimeOptions)
	if err := validateWorkerRuntimeOptions(runtimeOptionsAfterPatch); err != nil {
		return AgentProfile{}, err
	}
	profile = normalizeProfileForAgentRuntime(profile, nil, spec.Name, spec.Description, spec.RuntimeKind, runtimeOptionsAfterPatch)
	profile.EnvRestartRequired = false
	profile.ImageUpgradeRequired = false
	runtimeProfile := s.hydrateProfileFromCatalog(profile)
	useDetectedDefault := !profile.ProfileComplete
	if useDetectedDefault {
		detected, _ := s.DetectDefaultProfile(ctx)
		if !detected.ProfileComplete {
			return AgentProfile{}, fmt.Errorf("agent profile is incomplete")
		}
		detected.Name = strings.TrimSpace(spec.Name)
		detected.Description = strings.TrimSpace(spec.Description)
		profile = normalizeProfileForAgentRuntime(detected, nil, spec.Name, spec.Description, spec.RuntimeKind, nil)
		profile.EnvRestartRequired = false
		profile.ImageUpgradeRequired = false
	} else if !runtimeProfile.ProfileComplete {
		return AgentProfile{}, fmt.Errorf("agent profile is incomplete")
	}
	if len(runtimeOptionsAfterPatch) > 0 {
		spec.RuntimeOptions = utils.CloneAnyMap(runtimeOptionsAfterPatch)
	}
	profile = s.applyTemplateModelDefaults(profile, *spec)
	if useDetectedDefault {
		if err := validateCreationFallback(s.catalog(), profile); err != nil {
			return AgentProfile{}, err
		}
	}
	if spec.AgentProfile.AutoProfile != "" {
		profile.AutoProfile = spec.AgentProfile.AutoProfile
	}
	if err := config.ValidateAutoRoutingProfile(profile.ModelID, profile.AutoProfile); err != nil {
		return AgentProfile{}, err
	}
	return profile, nil
}

func (s *Controller) applyTemplateModelDefaults(profile AgentProfile, spec CreateAgentSpec) AgentProfile {
	defaults := spec.TemplateModelConfig
	if defaults == nil {
		return profile
	}
	s.mu.RLock()
	if referenced, ok := CatalogReferenceProfile(s.catalog(), profile); ok {
		profile = referenced
	}
	s.mu.RUnlock()
	if strings.TrimSpace(spec.Profile) == "" {
		if model := strings.TrimSpace(spec.AgentProfile.ModelID); model != "" {
			profile.ModelID = model
		} else if defaults.ModelID != "" {
			profile.ModelID = defaults.ModelID
		}
	}
	if profile.ModelID == "auto" && defaults.ModelID == "auto" && spec.AgentProfile.AutoProfile == "" {
		profile.AutoProfile = defaults.AutoProfile
	}
	if effort := strings.TrimSpace(spec.AgentProfile.ReasoningEffort); effort != "" {
		profile.ReasoningEffort = effort
	} else if defaults.ReasoningEffort != "" {
		profile.ReasoningEffort = defaults.ReasoningEffort
	}
	return normalizeProfileForAgentRuntime(profile, nil, spec.Name, spec.Description, spec.RuntimeKind, spec.RuntimeOptions)
}

func runtimeOptionsAfterPatch(runtimeKind string, currentRuntimeOptions, patchRuntimeOptions map[string]any) map[string]any {
	if len(patchRuntimeOptions) == 0 {
		return utils.CloneAnyMap(currentRuntimeOptions)
	}
	if len(currentRuntimeOptions) == 0 {
		return utils.CloneAnyMap(patchRuntimeOptions)
	}
	return utils.OverlayAnyMap(utils.CloneAnyMap(currentRuntimeOptions), patchRuntimeOptions)
}

func validateWorkerRuntimeOptions(runtimeOptions map[string]any) error {
	if _, ok := runtimeOptions["drive_workspace"]; ok {
		return errors.New("select a Drive directory in the task workspace")
	}
	for _, key := range []string{"mcp", "mcpServers"} {
		if _, exists := runtimeOptions[key]; exists {
			return fmt.Errorf("runtime_options.%s is not supported; use mcpServers", key)
		}
	}
	return nil
}

func nextAgentRuntimeOptions(runtimeKind string, currentRuntimeOptions, mergedRuntimeOptions map[string]any) map[string]any {
	if len(mergedRuntimeOptions) == 0 {
		return currentRuntimeOptions
	}
	return utils.CloneAnyMap(mergedRuntimeOptions)
}
