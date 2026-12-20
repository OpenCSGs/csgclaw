package agents

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"

	"csgclaw/internal/auth"
	"csgclaw/internal/cliproxy"
	"csgclaw/internal/config"
	"csgclaw/internal/modelcap"
	"csgclaw/internal/modelprovider"
	agentruntime "csgclaw/internal/runtime"
)

const (
	ProviderAPI        = "api"
	ProviderCSGHubLite = "csghub_lite"
	ProviderOpenCSG    = "opencsg"
	ProviderCSGHub     = "csghub"
	ProviderCodex      = "codex"
	ProviderClaudeCode = "claude_code"

	DefaultReasoningEffort = config.ReasoningEffortAuto
)

var (
	defaultCSGHubLiteBaseURL = modelprovider.CSGHubLiteDefaultBaseURL
	defaultCSGHubLiteAPIKey  = modelprovider.CSGHubLiteDefaultAPIKey
	defaultCSGHubCredentials = func(ctx context.Context, client *http.Client) (string, string, bool, error) {
		store, err := auth.DefaultStore()
		if err != nil {
			return "", "", false, err
		}
		return store.EnsureAIGatewayCredentials(ctx, client)
	}
	defaultOpenCSGAIGatewayBaseURL = func() string {
		store, err := auth.DefaultStore()
		if err != nil {
			return auth.AIGatewayBaseURL("")
		}
		baseURL, _, _, err := store.AIGatewayCredentials()
		if err != nil || strings.TrimSpace(baseURL) == "" {
			return auth.AIGatewayBaseURL("")
		}
		return baseURL
	}
	listCLIProxyModels = func(ctx context.Context, provider string) ([]string, error) {
		return cliproxy.Default().ListModels(ctx, provider)
	}
	cliProxyAuthStatus = func(ctx context.Context, provider string) (cliproxy.AuthStatus, error) {
		return cliproxy.Default().AuthStatus(ctx, provider)
	}
	listCLIProxyModelChoices = func(ctx context.Context, provider string) ([]string, error) {
		return cliproxy.Default().ListModelChoices(ctx, provider)
	}
)

type AgentProfile struct {
	APIProtocol          string                                 `json:"api_protocol,omitempty"`
	ModelMetadata        modelcap.Resolved                      `json:"-"`
	ImageGeneration      *modelprovider.ImageGenerationConfig   `json:"image_generation,omitempty"`
	VideoGeneration      *modelprovider.VideoGenerationConfig   `json:"video_generation,omitempty"`
	SpeechRecognition    *modelprovider.SpeechRecognitionConfig `json:"speech_recognition,omitempty"`
	Name                 string                                 `json:"name,omitempty"`
	Description          string                                 `json:"description,omitempty"`
	Provider             string                                 `json:"provider,omitempty"`
	ModelProviderID      string                                 `json:"model_provider_id,omitempty"`
	BaseURL              string                                 `json:"base_url,omitempty"`
	APIKey               string                                 `json:"api_key,omitempty"`
	Headers              map[string]string                      `json:"headers,omitempty"`
	ModelID              string                                 `json:"model_id,omitempty"`
	InputModalities      []string                               `json:"-"`
	AutoProfile          string                                 `json:"auto_profile,omitempty"`
	ReasoningEffort      string                                 `json:"reasoning_effort,omitempty"`
	EnableFastMode       bool                                   `json:"enable_fast_mode,omitempty"`
	RequestOptions       map[string]any                         `json:"request_options,omitempty"`
	Env                  map[string]string                      `json:"env,omitempty"`
	ProfileComplete      bool                                   `json:"profile_complete,omitempty"`
	EnvRestartRequired   bool                                   `json:"env_restart_required,omitempty"`
	ImageUpgradeRequired bool                                   `json:"image_upgrade_required,omitempty"`
}

type AgentProfileView struct {
	APIProtocol          string                                 `json:"api_protocol,omitempty"`
	ImageGeneration      *modelprovider.ImageGenerationConfig   `json:"image_generation,omitempty"`
	VideoGeneration      *modelprovider.VideoGenerationConfig   `json:"video_generation,omitempty"`
	SpeechRecognition    *modelprovider.SpeechRecognitionConfig `json:"speech_recognition,omitempty"`
	Name                 string                                 `json:"name,omitempty"`
	Description          string                                 `json:"description,omitempty"`
	Provider             string                                 `json:"provider,omitempty"`
	ModelProviderID      string                                 `json:"model_provider_id,omitempty"`
	BaseURL              string                                 `json:"base_url,omitempty"`
	APIKeySet            bool                                   `json:"api_key_set,omitempty"`
	APIKeyPreview        string                                 `json:"api_key_preview,omitempty"`
	Headers              map[string]string                      `json:"headers,omitempty"`
	ModelID              string                                 `json:"model_id,omitempty"`
	AutoProfile          string                                 `json:"auto_profile,omitempty"`
	ReasoningEffort      string                                 `json:"reasoning_effort,omitempty"`
	EnableFastMode       bool                                   `json:"enable_fast_mode"`
	RequestOptions       map[string]any                         `json:"request_options,omitempty"`
	Env                  map[string]string                      `json:"env,omitempty"`
	ProfileComplete      bool                                   `json:"profile_complete"`
	EnvRestartRequired   bool                                   `json:"env_restart_required,omitempty"`
	ImageUpgradeRequired bool                                   `json:"image_upgrade_required,omitempty"`
	DetectionResults     []ProfileDetectionResult               `json:"detection_results,omitempty"`
}

type ProfileDetectionResult struct {
	Provider string `json:"provider"`
	Status   string `json:"status"`
	ModelID  string `json:"model_id,omitempty"`
	Error    string `json:"error,omitempty"`
}

// profileDefaultsSnapshot keeps lifecycle signals out of model defaults. These
// flags describe whether one existing runtime has applied its profile; carrying
// them into a newly-created runtime incorrectly makes that runtime look stale.
func profileDefaultsSnapshot(profile AgentProfile) AgentProfile {
	out := cloneProfile(profile)
	out.EnvRestartRequired = false
	out.ImageUpgradeRequired = false
	return out
}

type ProfileModelRequest struct {
	AgentID  string            `json:"agent_id,omitempty"`
	Provider string            `json:"provider"`
	BaseURL  string            `json:"base_url,omitempty"`
	APIKey   string            `json:"api_key,omitempty"`
	Headers  map[string]string `json:"headers,omitempty"`
}

type ProfileModelsResponse struct {
	Provider string   `json:"provider"`
	Models   []string `json:"models"`
}

func normalizeProfile(profile AgentProfile, fallbackName, fallbackDescription string) AgentProfile {
	out := profile
	out.Name = strings.TrimSpace(out.Name)
	if out.Name == "" {
		out.Name = strings.TrimSpace(fallbackName)
	}
	out.Description = strings.TrimSpace(out.Description)
	if out.Description == "" {
		out.Description = strings.TrimSpace(fallbackDescription)
	}
	out.ModelProviderID = NormalizeModelProviderID(out.ModelProviderID)
	out.Provider = normalizeProfileProvider(out.Provider)
	if out.ModelProviderID != "" {
		out.Provider = ProfileProviderForModelProviderID(out.ModelProviderID)
	}
	out.BaseURL = strings.TrimRight(strings.TrimSpace(out.BaseURL), "/")
	out.APIKey = strings.TrimSpace(out.APIKey)
	out.ModelID = strings.TrimSpace(out.ModelID)
	if out.ModelID != "auto" {
		out.AutoProfile = ""
	}
	out.InputModalities = resolvedInputModalities(out.Provider, out.ModelID, modelSupportsVision(out.InputModalities))
	out.ReasoningEffort = config.NormalizeReasoningEffort(out.ReasoningEffort)
	if out.ReasoningEffort == "" {
		out.ReasoningEffort = DefaultReasoningEffort
	}
	out.Headers = normalizeStringMap(out.Headers)
	out.Env = normalizeStringMap(out.Env)
	out.RequestOptions = normalizeRequestOptions(out.RequestOptions)
	out.ProfileComplete = profileIsComplete(out)
	return out
}

// normalizeProfileForAgentRuntime applies profile normalization; ProfileComplete is decided by the runtime_kind policy.
func normalizeProfileForAgentRuntime(profile AgentProfile, runtimeOptions map[string]any, fallbackName, fallbackDescription, runtimeKind string, runtimeOptionsAfterPatch map[string]any) AgentProfile {
	out := normalizeProfile(profile, fallbackName, fallbackDescription)
	rk := runtimeKind
	pol := agentruntime.RuntimeOptionsPolicyForKind(rk)
	out.ProfileComplete = pol.IsComplete(profileIsComplete(out), runtimeOptions, runtimeOptionsAfterPatch)
	out.BaseURL, out.ModelID = pol.StripProfileLLMFields(rk, out.BaseURL, out.ModelID)
	return out
}

func normalizeProfileProvider(provider string) string {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "", ProviderCSGHubLite, "csghub-lite":
		return ProviderCSGHubLite
	case ProviderOpenCSG, "open-csg", ProviderCSGHub:
		return ProviderCSGHub
	case ProviderAPI, "llm-api", "openai", "openai_compatible":
		return ProviderAPI
	case ProviderCodex:
		return ProviderCodex
	case ProviderClaudeCode, "claude-code":
		return ProviderClaudeCode
	default:
		return strings.ToLower(strings.TrimSpace(provider))
	}
}

func profileIsComplete(profile AgentProfile) bool {
	if strings.TrimSpace(profile.Name) == "" {
		return false
	}
	if strings.TrimSpace(profile.ModelProviderID) != "" {
		return strings.TrimSpace(profile.ModelID) != ""
	}
	switch normalizeProfileProvider(profile.Provider) {
	case ProviderAPI:
		return strings.TrimSpace(profile.BaseURL) != "" && strings.TrimSpace(profile.APIKey) != "" && strings.TrimSpace(profile.ModelID) != ""
	case ProviderCSGHubLite, ProviderCSGHub, ProviderCodex, ProviderClaudeCode:
		return strings.TrimSpace(profile.ModelID) != ""
	default:
		return false
	}
}

func normalizeStringMap(values map[string]string) map[string]string {
	if len(values) == 0 {
		return nil
	}
	out := make(map[string]string, len(values))
	for key, value := range values {
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		out[key] = value
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func normalizeRequestOptions(values map[string]any) map[string]any {
	if len(values) == 0 {
		return nil
	}
	out := make(map[string]any, len(values))
	for key, value := range values {
		key = strings.TrimSpace(key)
		if key == "" || strings.EqualFold(key, "model") {
			continue
		}
		out[key] = value
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func cloneProfile(profile AgentProfile) AgentProfile {
	out := profile
	out.InputModalities = append([]string(nil), profile.InputModalities...)
	out.ImageGeneration = modelprovider.CloneImageGeneration(profile.ImageGeneration)
	out.VideoGeneration = modelprovider.CloneVideoGeneration(profile.VideoGeneration)
	out.SpeechRecognition = modelprovider.CloneSpeechRecognition(profile.SpeechRecognition)
	if len(profile.Headers) > 0 {
		out.Headers = make(map[string]string, len(profile.Headers))
		for key, value := range profile.Headers {
			out.Headers[key] = value
		}
	}
	if len(profile.Env) > 0 {
		out.Env = make(map[string]string, len(profile.Env))
		for key, value := range profile.Env {
			out.Env[key] = value
		}
	}
	if len(profile.RequestOptions) > 0 {
		out.RequestOptions = make(map[string]any, len(profile.RequestOptions))
		for key, value := range profile.RequestOptions {
			out.RequestOptions[key] = value
		}
	}
	return out
}

func resolvedInputModalities(provider, model string, supportsVision bool) []string {
	if supportsVision {
		return []string{"text", "image"}
	}
	return append([]string(nil), modelcap.ForProviderModel(provider, model).InputModalities...)
}

func modelSupportsVision(modalities []string) bool {
	for _, modality := range modalities {
		if strings.EqualFold(strings.TrimSpace(modality), "image") {
			return true
		}
	}
	return false
}

func profileViewWithAgentRuntimeOptions(profile AgentProfile, _ map[string]any, _ string, detection []ProfileDetectionResult) AgentProfileView {
	profile = cloneProfile(profile)
	v := AgentProfileView{
		Name:                 profile.Name,
		ImageGeneration:      modelprovider.CloneImageGeneration(profile.ImageGeneration),
		VideoGeneration:      modelprovider.CloneVideoGeneration(profile.VideoGeneration),
		SpeechRecognition:    modelprovider.CloneSpeechRecognition(profile.SpeechRecognition),
		Description:          profile.Description,
		Provider:             profile.Provider,
		ModelProviderID:      profile.ModelProviderID,
		APIProtocol:          profile.APIProtocol,
		BaseURL:              profile.BaseURL,
		APIKeySet:            strings.TrimSpace(profile.APIKey) != "",
		APIKeyPreview:        apiKeyPreview(profile.APIKey),
		Headers:              profile.Headers,
		ModelID:              profile.ModelID,
		AutoProfile:          profile.AutoProfile,
		ReasoningEffort:      profile.ReasoningEffort,
		EnableFastMode:       profile.EnableFastMode,
		RequestOptions:       profile.RequestOptions,
		Env:                  profile.Env,
		ProfileComplete:      profile.ProfileComplete,
		EnvRestartRequired:   profile.EnvRestartRequired,
		ImageUpgradeRequired: profile.ImageUpgradeRequired,
		DetectionResults:     append([]ProfileDetectionResult(nil), detection...),
	}
	return v
}

func profileView(profile AgentProfile, detection []ProfileDetectionResult) AgentProfileView {
	return profileViewWithAgentRuntimeOptions(profile, nil, "", detection)
}

func RedactedProfileViewForAgent(a Agent) AgentProfileView {
	return profileViewWithAgentRuntimeOptions(a.AgentProfile, a.RuntimeOptions, a.RuntimeKind, a.DetectionResults)
}

func apiKeyPreview(apiKey string) string {
	const (
		minPreviewRunes = 9
		prefixRunes     = 4
	)

	apiKey = strings.TrimSpace(apiKey)
	if apiKey == "" {
		return ""
	}
	runes := []rune(apiKey)
	if len(runes) < minPreviewRunes {
		return ""
	}
	return string(runes[:prefixRunes]) + "..."
}

func RedactedProfileView(profile AgentProfile, detection []ProfileDetectionResult) AgentProfileView {
	return profileView(profile, detection)
}

func profileSelector(profile AgentProfile) string {
	provider := NormalizeModelProviderID(profile.ModelProviderID)
	if provider == "" {
		provider = normalizeProfileProvider(profile.Provider)
	}
	modelID := strings.TrimSpace(profile.ModelID)
	if provider == "" || modelID == "" {
		return ""
	}
	return provider + "." + modelID
}

func profileFromLegacy(name, description, provider, modelID, reasoning string) AgentProfile {
	return normalizeProfile(AgentProfile{
		Name:            name,
		Description:     description,
		Provider:        provider,
		ModelID:         modelID,
		ReasoningEffort: reasoning,
	}, name, description)
}

func profileFromConfigModel(name, description string, model config.ModelConfig) AgentProfile {
	model = model.Resolved()
	modelProviderID := ""
	if providerID, modelID, ok := splitModelProviderSelector(name); ok && modelID == model.ModelID {
		modelProviderID = providerID
	}
	profile := normalizeProfile(AgentProfile{
		Name:            name,
		Description:     description,
		Provider:        model.Provider,
		APIProtocol:     model.APIProtocol,
		ModelProviderID: modelProviderID,
		BaseURL:         model.BaseURL,
		APIKey:          model.APIKey,
		ModelID:         model.ModelID,
		ReasoningEffort: model.ReasoningEffort,
	}, name, description)
	if modelProviderID != "" {
		profile.Provider = ProfileProviderForModelProviderID(modelProviderID)
		profile.BaseURL = ""
		profile.APIKey = ""
		profile.Headers = nil
		profile.ProfileComplete = profileIsComplete(profile)
	}
	return profile
}

func modelConfigFromProfile(profile AgentProfile) config.ModelConfig {
	profile = normalizeProfile(profile, profile.Name, profile.Description)
	return config.ModelConfig{
		Provider:        profile.Provider,
		APIProtocol:     profile.APIProtocol,
		BaseURL:         profileBaseURL(profile),
		APIKey:          profileAPIKey(profile),
		ModelID:         profile.ModelID,
		ReasoningEffort: profile.ReasoningEffort,
	}.Resolved()
}

func profileBaseURL(profile AgentProfile) string {
	switch normalizeProfileProvider(profile.Provider) {
	case ProviderAPI:
		return strings.TrimRight(strings.TrimSpace(profile.BaseURL), "/")
	case ProviderCSGHubLite:
		if NormalizeModelProviderID(profile.ModelProviderID) == ModelProviderIDCSGHubLite {
			if baseURL := strings.TrimRight(strings.TrimSpace(profile.BaseURL), "/"); baseURL != "" {
				return baseURL
			}
		}
		if baseURL := strings.TrimRight(strings.TrimSpace(profile.BaseURL), "/"); baseURL != "" && strings.EqualFold(strings.TrimSpace(profile.Provider), ModelProviderIDCSGHubLite) {
			return baseURL
		}
		return defaultCSGHubLiteBaseURL
	case ProviderCSGHub:
		return ""
	case ProviderCodex, ProviderClaudeCode:
		return ""
	default:
		return strings.TrimRight(strings.TrimSpace(profile.BaseURL), "/")
	}
}

func ProfileBaseURL(profile AgentProfile) string {
	return profileBaseURL(profile)
}

// provisionedTemplateModel applies the sandbox selection only to its bootstrapped worker.
func (s *Repository) provisionedTemplateModel(agentID, templateRef string) (model, autoProfile string, ok bool) {
	if s.provisionedWorkerID == "" || CanonicalID(agentID) != s.provisionedWorkerID || templateRef == "" || os.Getenv("OPENCSG_SANDBOX_TYPE") != "csgclaw" || os.Getenv("TEMPLATE_ID") != templateRef {
		return "", "", false
	}
	autoProfile, ok = os.LookupEnv(config.AutoRoutingProfileEnv)
	model = strings.TrimSpace(os.Getenv("CSGCLAW_LLM_MODEL"))
	return model, autoProfile, ok && model != ""
}

// UsesOpenCSGAIGateway reports whether the resolved profile uses the built-in
// OpenCSG connection or a custom provider pointed at a configured or public OpenCSG gateway.
func (profile AgentProfile) UsesOpenCSGAIGateway() bool {
	if profile.Provider == ProviderCSGHub {
		return true
	}
	if profile.Provider != ProviderAPI {
		return false
	}
	return isOpenCSGAIGatewayURL(profileBaseURL(profile)) || profile.usesManagedGateway()
}

// Managed instances register their gateway as an API provider named remote.
func (profile AgentProfile) usesManagedGateway() bool {
	if profile.ModelProviderID != "remote" || os.Getenv("OPENCSG_SANDBOX_TYPE") != "csgclaw" {
		return false
	}
	managed := normalizedGatewayEndpoint(os.Getenv("CSGCLAW_LLM_BASE_URL"))
	return managed != "" && normalizedGatewayEndpoint(profileBaseURL(profile)) == managed
}

func profileAPIKey(profile AgentProfile) string {
	switch normalizeProfileProvider(profile.Provider) {
	case ProviderAPI:
		if auth.UsesSandboxEgress() && profile.usesManagedGateway() {
			return strings.TrimSpace(os.Getenv("CSGCLAW_LLM_API_KEY"))
		}
		return strings.TrimSpace(profile.APIKey)
	case ProviderCSGHubLite:
		if NormalizeModelProviderID(profile.ModelProviderID) == ModelProviderIDCSGHubLite {
			if apiKey := strings.TrimSpace(profile.APIKey); apiKey != "" {
				return apiKey
			}
		}
		if apiKey := strings.TrimSpace(profile.APIKey); apiKey != "" && strings.EqualFold(strings.TrimSpace(profile.Provider), ModelProviderIDCSGHubLite) {
			return apiKey
		}
		return defaultCSGHubLiteAPIKey
	case ProviderCSGHub:
		return ""
	default:
		return strings.TrimSpace(profile.APIKey)
	}
}

func ProfileAPIKey(profile AgentProfile) string {
	return profileAPIKey(profile)
}

func (s *Controller) DetectDefaultProfile(ctx context.Context) (AgentProfile, []ProfileDetectionResult) {
	if s != nil {
		s.mu.RLock()
		defaultProfile := cloneProfile(s.profileDefaults)
		s.mu.RUnlock()
		defaultProfile = normalizeProfile(defaultProfile, ManagerName, "")
		if defaultProfile.ProfileComplete {
			if strings.TrimSpace(defaultProfile.ModelID) != "" {
				// Trust explicit config (e.g. tests, headless bootstrap) without probing /v1/models.
				return defaultProfile, []ProfileDetectionResult{{
					Provider: defaultProfile.Provider,
					Status:   "ok",
					ModelID:  defaultProfile.ModelID,
				}}
			}
			if models, err := ListModelsForProfile(ctx, defaultProfile); err == nil && len(models) > 0 {
				defaultProfile.ModelID = models[0]
				defaultProfile.ProfileComplete = true
				return defaultProfile, []ProfileDetectionResult{{
					Provider: defaultProfile.Provider,
					Status:   "ok",
					ModelID:  defaultProfile.ModelID,
				}}
			}
		}
	}

	probes := []AgentProfile{
		{Name: ManagerName, Provider: ProviderCSGHubLite},
		{Name: ManagerName, Provider: ProviderCodex},
		{Name: ManagerName, Provider: ProviderClaudeCode},
	}
	results := make([]ProfileDetectionResult, 0, len(probes))
	for _, probe := range probes {
		probe = normalizeProfile(probe, ManagerName, "")
		models, err := ListModelsForProfile(ctx, probe)
		if err != nil {
			results = append(results, ProfileDetectionResult{
				Provider: probe.Provider,
				Status:   "failed",
				Error:    err.Error(),
			})
			continue
		}
		if len(models) == 0 {
			results = append(results, ProfileDetectionResult{
				Provider: probe.Provider,
				Status:   "failed",
				Error:    "no models returned",
			})
			continue
		}
		probe.ModelID = models[0]
		probe.ProfileComplete = true
		results = append(results, ProfileDetectionResult{
			Provider: probe.Provider,
			Status:   "ok",
			ModelID:  probe.ModelID,
		})
		return probe, results
	}
	return normalizeProfile(AgentProfile{Name: ManagerName, Provider: ProviderCSGHubLite}, ManagerName, ""), results
}

func ListModelsForProfile(ctx context.Context, profile AgentProfile) ([]string, error) {
	profile = normalizeProfile(profile, profile.Name, profile.Description)
	switch profile.Provider {
	case ProviderCodex, ProviderClaudeCode:
		models, err := listCLIProxyModels(ctx, profile.Provider)
		if err != nil {
			return nil, err
		}
		return sortModelIDs(models), nil
	case ProviderCSGHub:
		client := &http.Client{Timeout: 3 * time.Second}
		baseURL, apiKey, ok, err := defaultCSGHubCredentials(ctx, client)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, fmt.Errorf("csghub login is required")
		}
		return listOpenCSGProfileModels(ctx, auth.AIGatewayClient(client, baseURL), ModelProviderIDOpenCSG, baseURL, apiKey, profile.Headers)
	}
	baseURL := profileBaseURL(profile)
	if strings.TrimSpace(baseURL) == "" {
		return nil, fmt.Errorf("base_url is required")
	}
	client := &http.Client{Timeout: 3 * time.Second}
	if profile.Provider == ProviderCSGHubLite {
		discovery, err := modelprovider.ListCSGHubLiteModelsWithClient(
			ctx,
			client,
			baseURL,
			profileAPIKey(profile),
			profile.Headers,
		)
		if err != nil {
			return nil, err
		}
		return sortModelIDs(discovery.Models), nil
	}
	if profile.UsesOpenCSGAIGateway() {
		return listOpenCSGProfileModels(ctx, client, profile.ModelProviderID, baseURL, profileAPIKey(profile), profile.Headers)
	}
	models, err := modelprovider.ListOpenAIModelsWithClient(ctx, client, baseURL, profileAPIKey(profile), profile.Headers)
	if err != nil {
		return nil, err
	}
	return prioritizeOpenCSGAutoModel(profile.ModelProviderID, baseURL, sortModelIDs(models)), nil
}

func listOpenCSGProfileModels(ctx context.Context, client *http.Client, providerID, baseURL, key string, headers map[string]string) ([]string, error) {
	directory, err := modelprovider.ListOpenCSGModelDirectoryWithClient(ctx, client, baseURL, key, headers)
	if err != nil {
		return nil, err
	}
	if len(directory.Models) == 0 {
		return nil, fmt.Errorf("no text models returned")
	}
	return prioritizeOpenCSGAutoModel(providerID, baseURL, sortModelIDs(directory.Models)), nil
}

func sortModelIDs(models []string) []string {
	out := make([]string, 0, len(models))
	seen := make(map[string]struct{}, len(models))
	for _, model := range models {
		model = strings.TrimSpace(model)
		if model == "" {
			continue
		}
		key := strings.ToLower(model)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, model)
	}
	sort.SliceStable(out, func(i, j int) bool {
		return modelLess(out[i], out[j])
	})
	return out
}

func modelLess(left, right string) bool {
	leftFamily, leftNumbers, leftVariant := modelSortParts(left)
	rightFamily, rightNumbers, rightVariant := modelSortParts(right)
	if leftFamily != rightFamily {
		return leftFamily < rightFamily
	}
	maxLen := len(leftNumbers)
	if len(rightNumbers) > maxLen {
		maxLen = len(rightNumbers)
	}
	for idx := 0; idx < maxLen; idx++ {
		leftNum, rightNum := 0, 0
		if idx < len(leftNumbers) {
			leftNum = leftNumbers[idx]
		}
		if idx < len(rightNumbers) {
			rightNum = rightNumbers[idx]
		}
		if leftNum != rightNum {
			return leftNum > rightNum
		}
	}
	if leftVariant != rightVariant {
		return leftVariant > rightVariant
	}
	return strings.ToLower(left) < strings.ToLower(right)
}

func modelSortParts(model string) (int, []int, int) {
	name := strings.ToLower(strings.TrimSpace(model))
	if idx := strings.LastIndexAny(name, "/:"); idx >= 0 && idx < len(name)-1 {
		name = name[idx+1:]
	}
	family := 90
	switch {
	case strings.HasPrefix(name, "gpt-"):
		family = 0
	case strings.HasPrefix(name, "o") && len(name) > 1 && name[1] >= '0' && name[1] <= '9':
		family = 1
	case strings.HasPrefix(name, "claude-"):
		family = 2
	case strings.HasPrefix(name, "qwen"):
		family = 3
	}
	return family, numericParts(name), modelVariantRank(name)
}

func numericParts(value string) []int {
	parts := make([]int, 0, 3)
	for idx := 0; idx < len(value); {
		if value[idx] < '0' || value[idx] > '9' {
			idx++
			continue
		}
		next := idx
		num := 0
		for next < len(value) && value[next] >= '0' && value[next] <= '9' {
			num = num*10 + int(value[next]-'0')
			next++
		}
		parts = append(parts, num)
		idx = next
	}
	return parts
}

func modelVariantRank(name string) int {
	switch {
	case strings.Contains(name, "pro"), strings.Contains(name, "max"):
		return 70
	case strings.Contains(name, "mini"):
		return 40
	case strings.Contains(name, "nano"), strings.Contains(name, "small"):
		return 30
	default:
		return 50
	}
}

func profilesEqualEnv(a, b AgentProfile) bool {
	if len(a.Env) != len(b.Env) {
		return false
	}
	for key, value := range a.Env {
		if b.Env[key] != value {
			return false
		}
	}
	return true
}
