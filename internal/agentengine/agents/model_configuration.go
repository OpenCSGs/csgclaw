package agents

import (
	context "context"
	config "csgclaw/internal/config"
	"csgclaw/internal/modelcap"
	fmt "fmt"
	"log/slog"
	"reflect"
	strings "strings"
	"time"
)

func (s *ModelConfiguration) resolveModelProfile(profile string) (string, config.ModelConfig, error) {
	if strings.TrimSpace(profile) != "" {
		name, cfg, err := s.catalog().Resolve(profile)
		if err != nil {
			return "", config.ModelConfig{}, err
		}
		return name, cfg, nil
	}

	name, cfg, err := s.catalog().Resolve("")
	if err != nil {
		return "", config.ModelConfig{}, err
	}
	return name, cfg, nil
}

func (s *ModelConfiguration) inferProfileForAgent(got Agent) string {
	if profile := strings.TrimSpace(got.Profile); profile != "" {
		if _, _, err := s.catalog().Resolve(profile); err == nil {
			return profile
		}
	}
	if strings.TrimSpace(got.AgentProfile.Provider) != "" || strings.TrimSpace(got.AgentProfile.ModelID) != "" {
		if name, _, ok := s.catalog().MatchProfile(config.ModelConfig{
			Provider:        got.AgentProfile.Provider,
			ModelID:         got.AgentProfile.ModelID,
			ReasoningEffort: got.AgentProfile.ReasoningEffort,
		}); ok {
			return name
		}
	}
	name, _, err := s.catalog().Resolve("")
	if err != nil {
		return ""
	}
	return name
}

func (s *ModelConfiguration) modelConfigForAgent(got Agent) (string, config.ModelConfig, error) {
	if selector := profileSelector(got.AgentProfile); selector != "" {
		if profile := s.hydrateProfileFromCatalog(got.AgentProfile); profile.ModelProviderID != "" && profile.ProfileComplete {
			return selector, modelConfigFromProfile(profile), nil
		}
	}
	profile := s.inferProfileForAgent(got)
	if profile == "" {
		return "", config.ModelConfig{}, fmt.Errorf("no llm profile could be resolved for agent %q", strings.TrimSpace(got.ID))
	}
	name, cfg, err := s.catalog().Resolve(profile)
	if err != nil {
		return "", config.ModelConfig{}, err
	}
	return name, cfg.Resolved(), nil
}

func (s *ModelConfiguration) ResolvedModelConfig(agentID string) (config.ModelConfig, error) {
	got, ok := s.agentSnapshot(agentID)
	if !ok {
		return config.ModelConfig{}, fmt.Errorf("agent %q not found", strings.TrimSpace(agentID))
	}
	_, cfg, err := s.modelConfigForAgent(got)
	if err != nil {
		return config.ModelConfig{}, err
	}
	return cfg, nil
}

func (s *ModelConfiguration) SetLLMConfig(llmCfg config.LLMConfig) {
	if s == nil {
		return
	}
	llmCfg = llmCfg.Normalized()
	defaultSelector, defaultModel, err := llmCfg.Resolve("")
	s.mu.Lock()
	previousDefaults := s.profileDefaults
	var changed []string
	for key, a := range s.agents {
		if a.RuntimeKind != RuntimeKindCodex && a.RuntimeKind != RuntimeKindDSH {
			continue
		}
		before, _ := ModelProviderConfigForProfile(s.catalog(), a.AgentProfile)
		after, _ := ModelProviderConfigForProfile(llmCfg, a.AgentProfile)
		id := a.AgentProfile.ModelID
		if modelcap.Resolve(a.AgentProfile.ModelProviderID, before.BaseURL, id, before.ModelMetadata[id], before.ModelOverrides[id]) != modelcap.Resolve(a.AgentProfile.ModelProviderID, after.BaseURL, id, after.ModelMetadata[id], after.ModelOverrides[id]) {
			a.AgentProfile.EnvRestartRequired = true
			a.UpdatedAt = time.Now().UTC()
			s.putAgentLocked(key, a)
			changed = append(changed, a.ID)
		}
	}
	s.catalogMu.Lock()
	s.llm = llmCfg
	s.catalogMu.Unlock()
	s.normalizeProfileReference = profileCatalogNormalizer(llmCfg)
	if err == nil {
		s.model = defaultModel
		if strings.TrimSpace(s.profileDefaults.ModelID) == "" && strings.TrimSpace(s.profileDefaults.ModelProviderID) == "" && strings.TrimSpace(s.profileDefaults.Provider) == "" {
			s.profileDefaults = profileFromConfigModel(defaultSelector, "", defaultModel)
		}
	}
	// OpenCSG credentials and its catalog follow the signed-in environment.
	// A remembered creation default must follow that catalog as well.
	if NormalizeModelProviderID(s.profileDefaults.ModelProviderID) == ModelProviderIDOpenCSG ||
		normalizeProfileProvider(s.profileDefaults.Provider) == ProviderCSGHub {
		provider := llmCfg.Providers[ModelProviderIDOpenCSG]
		if !containsModelID(provider.Models, s.profileDefaults.ModelID) {
			s.profileDefaults = stripCatalogProviderCredentials(s.profileDefaults, ModelProviderIDOpenCSG)
			s.profileDefaults.ModelID = ""
			if len(provider.Models) > 0 {
				s.profileDefaults.ModelID = prioritizeOpenCSGAutoModel(ModelProviderIDOpenCSG, provider.BaseURL, provider.Models)[0]
			}
			s.profileDefaults.ProfileComplete = profileIsComplete(s.profileDefaults)
		}
	}
	if len(changed) > 0 || !reflect.DeepEqual(previousDefaults, s.profileDefaults) {
		if err := s.saveLocked(); err != nil {
			slog.Warn("persist model settings pending state", "error", err)
		}
	}
	callback := s.onMetadataChange
	s.mu.Unlock()
	if len(changed) > 0 && callback != nil {
		callback(changed)
	}
}

func (s *ModelConfiguration) AgentProfileView(id string) (AgentProfileView, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return AgentProfileView{}, fmt.Errorf("agent id is required")
	}
	got, ok := s.agentSnapshot(id)
	if !ok {
		return AgentProfileView{}, fmt.Errorf("agent %q not found", id)
	}
	return profileViewWithAgentRuntimeOptions(s.hydrateProfileFromCatalog(got.AgentProfile), got.RuntimeOptions, got.RuntimeKind, got.DetectionResults), nil
}

// DefaultModel uses the saved selection when the provider catalog has no explicit default.
func (s *ModelConfiguration) DefaultModel() (string, config.ModelConfig, error) {
	catalog := s.catalog()
	var selector string
	if catalog.Default == "" && catalog.DefaultProfile == "" {
		saved := s.ProfileDefaultsView()
		selector = config.ModelSelector(saved.ModelProviderID, saved.ModelID)
	}
	return catalog.Resolve(selector)
}

func (s *ModelConfiguration) ProfileDefaultsView() AgentProfileView {
	if s == nil {
		return AgentProfileView{}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return profileView(s.profileDefaults, s.detectionResults)
}

func (s *ModelConfiguration) ListModelsForRequest(ctx context.Context, req ProfileModelRequest) ([]string, error) {
	profile := AgentProfile{
		Name:     "preview",
		Provider: req.Provider,
		BaseURL:  req.BaseURL,
		APIKey:   req.APIKey,
		Headers:  req.Headers,
	}
	profile = normalizeProfile(profile, profile.Name, profile.Description)
	if strings.TrimSpace(profile.APIKey) == "" {
		profile.APIKey = s.storedAPIKeyForModelRequest(req, profile)
	}
	if strings.TrimSpace(profile.APIKey) == "" {
		profile = s.withDefaultAPIKeyForMatchingProfile(profile)
	}
	if profile.Provider == ProviderCodex || profile.Provider == ProviderClaudeCode {
		result := CheckModelProvider(ctx, ModelProviderCheckInput{ID: profile.Provider})
		if result.Status != ModelProviderStatusConnected {
			return nil, fmt.Errorf("%s", result.Message)
		}
		return result.Models, nil
	}
	models, err := ListModelsForProfile(ctx, profile)
	if err != nil {
		return nil, err
	}
	return models, nil
}

// RefreshCatalogFromState merges model providers persisted in the state file
// into the in-memory catalog. The controller keeps a boot-time snapshot, and
// provider mutations performed through the API only update the state file; the
// create/save paths call this so a provider added moments earlier is visible to
// profile resolution and the runtime protocol gate.
func (s *ModelConfiguration) RefreshCatalogFromState(statePath string) {
	if s == nil || strings.TrimSpace(statePath) == "" {
		return
	}
	llmCfg, ok, err := config.LoadModels(statePath)
	if err != nil || !ok {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.catalogMu.Lock()
	defer s.catalogMu.Unlock()
	providers := make(map[string]config.ProviderConfig, len(s.llm.Providers)+len(llmCfg.Providers))
	for id, provider := range s.llm.Providers {
		providers[id] = provider
	}
	profiles := make(map[string]config.ModelConfig, len(s.llm.Profiles)+len(llmCfg.Profiles))
	for id, profile := range s.llm.Profiles {
		profiles[id] = profile
	}
	for id, provider := range llmCfg.Providers {
		if _, exists := providers[id]; exists {
			continue
		}
		providers[id] = provider
		if profile, hasProfile := llmCfg.Profiles[id]; hasProfile {
			profiles[id] = profile
		}
	}
	next := s.llm
	next.Providers = providers
	next.Profiles = profiles
	s.llm = next
}

// resolveAPIProtocolForProfile fills the wire protocol from the provider
// catalog without materializing provider credentials into the stored profile.
// It takes the catalog read lock, so callers that already hold s.mu must use
// resolveAPIProtocolForProfileLocked instead: sync.RWMutex is not reentrant
// and locking it again from the same goroutine deadlocks.
func (s *ModelConfiguration) resolveAPIProtocolForProfile(profile AgentProfile) AgentProfile {
	if s == nil {
		return profile
	}
	s.mu.RLock()
	out := s.resolveAPIProtocolForProfileLocked(profile)
	s.mu.RUnlock()
	return out
}

// resolveAPIProtocolForProfileLocked is resolveAPIProtocolForProfile for
// callers that already hold s.mu.
func (s *ModelConfiguration) resolveAPIProtocolForProfileLocked(profile AgentProfile) AgentProfile {
	if s == nil || strings.TrimSpace(profile.APIProtocol) != "" {
		return profile
	}
	if NormalizeModelProviderID(profile.ModelProviderID) == "" {
		return profile
	}
	provider, ok := ModelProviderConfigForProfile(s.catalog(), profile)
	if !ok || strings.TrimSpace(provider.APIProtocol) == "" {
		return profile
	}
	profile.APIProtocol = provider.APIProtocol
	return profile
}

func (s *ModelConfiguration) hydrateProfileFromCatalog(profile AgentProfile) AgentProfile {
	if s == nil {
		return profile
	}
	s.mu.RLock()
	out := s.hydrateProfileFromCatalogLocked(profile)
	s.mu.RUnlock()
	return out
}

func (s *ModelConfiguration) hydrateProfileFromCatalogLocked(profile AgentProfile) AgentProfile {
	if s == nil {
		return profile
	}
	out := cloneProfile(profile)
	providerID := NormalizeModelProviderID(out.ModelProviderID)
	if providerID == "" {
		out.ModelMetadata = modelcap.Resolve(out.Provider, out.BaseURL, out.ModelID, modelcap.Metadata{}, modelcap.Metadata{})
		return out
	}
	out.ModelProviderID = providerID
	out.Provider = ProfileProviderForModelProviderID(providerID)
	if provider, ok := ModelProviderConfigForProfile(s.catalog(), out); ok {
		return hydrateProfileFromProvider(out, provider)
	}
	out.ProfileComplete = profileIsComplete(out)
	return out
}

func hydrateProfileFromProvider(profile AgentProfile, provider config.ProviderConfig) AgentProfile {
	out := cloneProfile(profile)
	out.ModelMetadata = modelcap.Resolve(out.ModelProviderID, provider.BaseURL, out.ModelID, provider.ModelMetadata[out.ModelID], provider.ModelOverrides[out.ModelID])
	out.BaseURL = provider.BaseURL
	out.APIProtocol = provider.APIProtocol
	out.APIKey = provider.APIKey
	out.Headers = cloneStringMap(provider.Headers)
	if strings.TrimSpace(out.ReasoningEffort) == "" && strings.TrimSpace(provider.ReasoningEffort) != "" {
		out.ReasoningEffort = provider.ReasoningEffort
	}
	out.InputModalities = resolvedInputModalities(out.Provider, out.ModelID, containsModelID(provider.VisionModels, out.ModelID))
	out.ProfileComplete = profileIsComplete(out)
	return out
}

func containsModelID(models []string, modelID string) bool {
	modelID = strings.TrimSpace(modelID)
	for _, candidate := range models {
		if strings.EqualFold(strings.TrimSpace(candidate), modelID) {
			return true
		}
	}
	return false
}

func (s *ModelConfiguration) inheritModelProviderReference(profile AgentProfile, current Agent) AgentProfile {
	if s == nil {
		return profile
	}
	if strings.TrimSpace(profile.ModelProviderID) != "" || strings.TrimSpace(profile.ModelID) == "" {
		return profile
	}
	if strings.TrimSpace(profile.BaseURL) != "" || strings.TrimSpace(profile.APIKey) != "" || len(profile.Headers) > 0 {
		return profile
	}
	if id := NormalizeModelProviderID(current.AgentProfile.ModelProviderID); id != "" {
		profile.ModelProviderID = id
		return profile
	}
	if selector := strings.TrimSpace(current.Profile); selector != "" {
		if providerID, _, ok := splitModelProviderSelector(selector); ok {
			profile.ModelProviderID = providerID
			return profile
		}
	}
	if referenced, ok := CatalogReferenceProfile(s.catalog(), current.AgentProfile); ok {
		if id := NormalizeModelProviderID(referenced.ModelProviderID); id != "" {
			profile.ModelProviderID = id
		}
	}
	return profile
}

func (s *ModelConfiguration) storedAPIKeyForModelRequest(req ProfileModelRequest, profile AgentProfile) string {
	agentID := strings.TrimSpace(req.AgentID)
	if s == nil || agentID == "" || profile.Provider != ProviderAPI {
		return ""
	}
	got, ok := s.agentSnapshot(agentID)
	if !ok {
		return ""
	}
	stored := normalizeProfile(got.AgentProfile, got.Name, got.Description)
	if stored.Provider != ProviderAPI || strings.TrimSpace(stored.APIKey) == "" {
		return ""
	}
	if profile.BaseURL != stored.BaseURL {
		return ""
	}
	return stored.APIKey
}

func (s *ModelConfiguration) withDefaultAPIKeyForMatchingProfile(profile AgentProfile) AgentProfile {
	if s == nil || strings.TrimSpace(profile.APIKey) != "" || normalizeProfileProvider(profile.Provider) != ProviderAPI {
		return profile
	}
	s.mu.RLock()
	defaultProfile := cloneProfile(s.profileDefaults)
	s.mu.RUnlock()
	defaultProfile = normalizeProfile(defaultProfile, defaultProfile.Name, defaultProfile.Description)
	if defaultProfile.Provider != ProviderAPI || strings.TrimSpace(defaultProfile.APIKey) == "" {
		return profile
	}
	baseURL := strings.TrimRight(strings.TrimSpace(profile.BaseURL), "/")
	if baseURL == "" || baseURL != defaultProfile.BaseURL {
		return profile
	}
	profile.APIKey = defaultProfile.APIKey
	return profile
}

func (s *ModelConfiguration) ResolvedAgentProfile(agentID string) (AgentProfile, error) {
	got, ok := s.agentSnapshot(agentID)
	if !ok {
		return AgentProfile{}, fmt.Errorf("agent %q not found", strings.TrimSpace(agentID))
	}
	profile := normalizeProfileForAgentRuntime(got.AgentProfile, got.RuntimeOptions, got.Name, got.Description, got.RuntimeKind, nil)
	profile = s.hydrateProfileFromCatalog(profile)
	if !profile.ProfileComplete {
		return AgentProfile{}, fmt.Errorf("agent %q profile is incomplete", strings.TrimSpace(agentID))
	}
	return profile, nil
}
