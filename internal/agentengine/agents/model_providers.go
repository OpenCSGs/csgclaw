package agents

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"

	"csgclaw/internal/auth"
	"csgclaw/internal/config"
	"csgclaw/internal/modelcap"
	"csgclaw/internal/modelpreset"
	"csgclaw/internal/modelprovider"
)

const (
	ModelProviderIDOpenCSG    = "opencsg"
	ModelProviderIDCSGHubLite = "csghub-lite"
	ModelProviderIDCodex      = ProviderCodex
	ModelProviderIDClaude     = ProviderClaudeCode

	ModelProviderKindOpenCSG          = ProviderOpenCSG
	ModelProviderKindCSGHubLite       = ProviderCSGHubLite
	ModelProviderKindCodex            = ProviderCodex
	ModelProviderKindClaudeCode       = ProviderClaudeCode
	ModelProviderKindOpenAICompatible = "openai_compatible"

	ModelProviderStatusUnknown   = "unknown"
	ModelProviderStatusConnected = "connected"
	ModelProviderStatusFailed    = "failed"

	ModelProviderPresetOpenAI   = "openai"
	ModelProviderPresetZhipu    = "zhipu"
	ModelProviderPresetDeepSeek = "deepseek"
	ModelProviderPresetCustom   = "custom"
)

var builtinModelProviderIDs = []string{
	ModelProviderIDOpenCSG,
	ModelProviderIDCSGHubLite,
	ModelProviderIDCodex,
	ModelProviderIDClaude,
}

type ModelProviderCatalog struct {
	Providers []ModelProviderSummary `json:"providers"`
}

type ModelProviderSummary struct {
	ModelQuotas map[string]*modelprovider.AccountUsage `json:"model_quotas,omitempty"`

	Balance          *modelprovider.AccountUsage         `json:"balance,omitempty"`
	Quota            *modelprovider.AccountUsage         `json:"quota,omitempty"`
	ReasoningEfforts map[string][]string                 `json:"reasoning_efforts,omitempty"`
	BrandName        string                              `json:"brand_name,omitempty"`
	ServiceName      string                              `json:"service_name,omitempty"`
	Region           string                              `json:"region,omitempty"`
	APIProtocol      string                              `json:"api_protocol,omitempty"`
	Avatar           string                              `json:"avatar,omitempty"`
	ModelSource      string                              `json:"model_source,omitempty"`
	ModelDefaults    map[string]modelcap.Resolved        `json:"model_defaults"`
	ModelMetadata    map[string]modelcap.Resolved        `json:"model_metadata"`
	ModelOverrides   map[string]modelcap.Metadata        `json:"model_overrides"`
	ImageModels      []string                            `json:"image_models"`
	ImageMetadata    map[string]modelcap.ImageGeneration `json:"image_metadata,omitempty"`
	VideoModels      []string                            `json:"video_models"`
	SpeechModels     []string                            `json:"speech_models"`
	VideoMetadata    map[string]modelcap.VideoGeneration `json:"video_metadata,omitempty"`
	VisionModels     []string                            `json:"vision_models"`
	ID               string                              `json:"id"`
	Kind             string                              `json:"kind"`
	DisplayName      string                              `json:"display_name"`
	Preset           string                              `json:"preset,omitempty"`
	Builtin          bool                                `json:"builtin"`
	OpenCSGGateway   bool                                `json:"open_csg_gateway,omitempty"`
	BaseURL          string                              `json:"base_url,omitempty"`
	APIKey           string                              `json:"api_key,omitempty"`
	APIKeySet        bool                                `json:"api_key_set"`
	APIKeyPreview    string                              `json:"api_key_preview,omitempty"`
	Headers          map[string]string                   `json:"headers,omitempty"`
	Models           []string                            `json:"models"`
	ReasoningEffort  string                              `json:"reasoning_effort,omitempty"`
	Status           string                              `json:"status"`
	Message          string                              `json:"message,omitempty"`
	LastCheckedAt    string                              `json:"last_checked_at,omitempty"`
}

type ModelProviderCheckResult struct {
	ModelSource     string                              `json:"model_source,omitempty"`
	ErrorCode       string                              `json:"error_code,omitempty"`
	ModelMetadata   map[string]modelcap.Metadata        `json:"model_metadata,omitempty"`
	VideoMetadata   map[string]modelcap.VideoGeneration `json:"video_metadata,omitempty"`
	ImageModels     []string                            `json:"image_models"`
	ImageMetadata   map[string]modelcap.ImageGeneration `json:"image_metadata,omitempty"`
	VideoModels     []string                            `json:"video_models"`
	SpeechModels    []string                            `json:"speech_models"`
	VisionModels    []string                            `json:"vision_models"`
	ID              string                              `json:"id"`
	ResolvedBaseURL string                              `json:"base_url,omitempty"`
	Status          string                              `json:"status"`
	Message         string                              `json:"message,omitempty"`
	Models          []string                            `json:"models"`
	LastCheckedAt   string                              `json:"last_checked_at"`
}

type ModelProviderCheckInput struct {
	Preset        string
	Region        string
	APIProtocol   string
	Verify        bool
	DiscoveryOnly bool
	ID            string
	BaseURL       string
	APIKey        string
	Headers       map[string]string
	Models        []string
	ImageModels   []string
}

type ModelProviderCheckFunc func(context.Context, ModelProviderCheckInput) ModelProviderCheckResult

func IsBuiltinModelProviderID(id string) bool {
	switch NormalizeModelProviderID(id) {
	case ModelProviderIDOpenCSG, ModelProviderIDCSGHubLite, ModelProviderIDCodex, ModelProviderIDClaude:
		return true
	default:
		return false
	}
}

func NormalizeModelProviderID(id string) string {
	id = strings.TrimSpace(strings.ToLower(id))
	switch id {
	case "", "legacy-inline":
		return ""
	case ProviderOpenCSG, "open-csg", ProviderCSGHub:
		return ModelProviderIDOpenCSG
	case "csghub_lite", "csghublite", modelprovider.CSGHubLiteProviderName:
		return ModelProviderIDCSGHubLite
	case "claude-code", "claude":
		return ModelProviderIDClaude
	case ProviderCodex:
		return ModelProviderIDCodex
	case ProviderClaudeCode:
		return ModelProviderIDClaude
	}

	var b strings.Builder
	lastDash := false
	for _, r := range id {
		switch {
		case unicode.IsLetter(r), unicode.IsDigit(r):
			b.WriteRune(r)
			lastDash = false
		case r == '_' || r == '-':
			if !lastDash && b.Len() > 0 {
				b.WriteRune(r)
				lastDash = r == '-'
			}
		case unicode.IsSpace(r), r == '.', r == '/', r == ':':
			if !lastDash && b.Len() > 0 {
				b.WriteByte('-')
				lastDash = true
			}
		default:
			if !lastDash && b.Len() > 0 {
				b.WriteByte('-')
				lastDash = true
			}
		}
	}
	out := strings.Trim(b.String(), "-_")
	switch out {
	case "opencsg", "open-csg", "csghub":
		return ModelProviderIDOpenCSG
	case "csghub-lite":
		return ModelProviderIDCSGHubLite
	case "claude-code", "claude_code":
		return ModelProviderIDClaude
	default:
		return out
	}
}

func ProfileProviderForModelProviderID(id string) string {
	switch NormalizeModelProviderID(id) {
	case ModelProviderIDOpenCSG:
		return ProviderCSGHub
	case ModelProviderIDCSGHubLite:
		return ProviderCSGHubLite
	case ModelProviderIDCodex:
		return ProviderCodex
	case ModelProviderIDClaude:
		return ProviderClaudeCode
	default:
		return ProviderAPI
	}
}

func splitModelProviderSelector(selector string) (string, string, bool) {
	selector = strings.TrimSpace(selector)
	if selector == "" {
		return "", "", false
	}
	provider, modelID, ok := strings.Cut(selector, ".")
	if !ok {
		provider, modelID, ok = strings.Cut(selector, ":")
	}
	provider = NormalizeModelProviderID(provider)
	modelID = strings.TrimSpace(modelID)
	return provider, modelID, ok && provider != "" && modelID != ""
}

func SelectorUsesModelProvider(selector, id string) bool {
	providerID, _, ok := splitModelProviderSelector(selector)
	return ok && NormalizeModelProviderID(providerID) == NormalizeModelProviderID(id)
}

func ModelProviderCatalogFromLLM(llm config.LLMConfig) ModelProviderCatalog {
	cfg := llm.Normalized()
	providers := make([]ModelProviderSummary, 0, len(cfg.Providers)+len(builtinModelProviderIDs))
	seen := make(map[string]struct{}, len(cfg.Providers)+len(builtinModelProviderIDs))
	for _, id := range builtinModelProviderIDs {
		providers = append(providers, builtinModelProviderSummary(id, cfg.Providers[id]))
		seen[id] = struct{}{}
	}
	customIDs := make([]string, 0, len(cfg.Providers))
	for id := range cfg.Providers {
		normalizedID := NormalizeModelProviderID(id)
		if normalizedID == "" {
			continue
		}
		if _, ok := seen[normalizedID]; ok || IsBuiltinModelProviderID(normalizedID) {
			continue
		}
		customIDs = append(customIDs, normalizedID)
	}
	sort.Strings(customIDs)
	for _, id := range customIDs {
		providers = append(providers, customProviderSummary(id, cfg.Providers[id]))
	}
	return ModelProviderCatalog{
		Providers: providers,
	}
}

func builtinModelProviderSummary(id string, provider config.ProviderConfig) ModelProviderSummary {
	provider = provider.Resolved()
	summary := ModelProviderSummary{
		ID:             id,
		Preset:         id,
		Builtin:        true,
		OpenCSGGateway: id == ModelProviderIDOpenCSG,
		Models:         prioritizeOpenCSGAutoModel(id, provider.BaseURL, provider.Models),
		ImageModels:    imageModels(id, provider.Models, provider.ImageModels),
		ImageMetadata:  maps.Clone(provider.ImageMetadata),
		VideoModels:    videoModels(id, provider.Models, provider.VideoModels),
		SpeechModels:   sortModelIDs(provider.SpeechModels),
		VideoMetadata:  modelcap.CloneVideoGeneration(provider.VideoMetadata),
		VisionModels:   append([]string(nil), provider.VisionModels...),
		Status:         ModelProviderStatusUnknown,
		APIKeySet:      true,
		APIKeyPreview:  apiKeyPreview(defaultCSGHubLiteAPIKey),
	}
	switch id {
	case ModelProviderIDOpenCSG:
		summary.Kind = ModelProviderKindOpenCSG
		summary.DisplayName = "OpenCSG"
		summary.BaseURL = defaultOpenCSGAIGatewayBaseURL()
		summary.APIKeySet = false
		summary.APIKeyPreview = ""
	case ModelProviderIDCSGHubLite:
		summary.Kind = ModelProviderKindCSGHubLite
		summary.DisplayName = "CSGHub Lite"
		summary.BaseURL = strings.TrimRight(strings.TrimSpace(provider.BaseURL), "/")
		if summary.BaseURL == "" {
			summary.BaseURL = defaultCSGHubLiteBaseURL
		}
	case ModelProviderIDCodex:
		summary.Kind = ModelProviderKindCodex
		summary.DisplayName = "Codex"
		summary.BaseURL = ""
		summary.APIKeySet = false
		summary.APIKeyPreview = ""
	case ModelProviderIDClaude:
		summary.Kind = ModelProviderKindClaudeCode
		summary.DisplayName = "Claude Code"
		summary.BaseURL = ""
		summary.APIKeySet = false
		summary.APIKeyPreview = ""
	default:
		summary.Kind = ModelProviderKindOpenAICompatible
		summary.DisplayName = id
	}
	if provider.DisplayName != "" && !IsBuiltinModelProviderID(id) {
		summary.DisplayName = provider.DisplayName
	}
	summary.BrandName = summary.DisplayName
	if provider.APIKey != "" {
		summary.APIKeySet = true
		summary.APIKeyPreview = apiKeyPreview(provider.APIKey)
	}
	summary.ModelMetadata = resolvedProviderMetadata(id, provider)
	summary.ReasoningEfforts = providerReasoningEfforts(id, provider)
	summary.ModelDefaults = automaticProviderMetadata(id, provider)
	summary.ModelOverrides = modelcap.Clone(provider.ModelOverrides)
	summary.Headers = cloneStringMap(provider.Headers)
	summary.ReasoningEffort = provider.ReasoningEffort
	applyProviderCheckMetadata(&summary, provider)
	return summary
}

func customProviderSummary(id string, provider config.ProviderConfig) ModelProviderSummary {
	provider = provider.Resolved()
	displayName := provider.DisplayName
	if displayName == "" {
		displayName = id
	}
	return ModelProviderSummary{
		ID:               id,
		Kind:             ModelProviderKindOpenAICompatible,
		ModelMetadata:    resolvedProviderMetadata(id, provider),
		ReasoningEfforts: providerReasoningEfforts(id, provider),
		ModelDefaults:    automaticProviderMetadata(id, provider),
		ModelOverrides:   modelcap.Clone(provider.ModelOverrides),
		DisplayName:      displayName,
		BrandName:        modelProviderBrandName(effectiveModelProviderPreset(id, provider)),
		Preset:           effectiveModelProviderPreset(id, provider),
		Region:           provider.Region,
		APIProtocol:      provider.APIProtocol,
		Avatar:           modelProviderAvatar(provider),
		ServiceName:      modelProviderServiceName(provider),
		ModelSource:      provider.ModelSource,
		Builtin:          false,
		OpenCSGGateway:   isOpenCSGAIGatewayURL(provider.BaseURL),
		BaseURL:          provider.BaseURL,
		APIKeySet:        strings.TrimSpace(provider.APIKey) != "",
		APIKeyPreview:    apiKeyPreview(provider.APIKey),
		Headers:          cloneStringMap(provider.Headers),
		Models:           prioritizeOpenCSGAutoModel(id, provider.BaseURL, provider.Models),
		ImageModels:      imageModels(id, provider.Models, provider.ImageModels),
		ImageMetadata:    maps.Clone(provider.ImageMetadata),
		VideoModels:      videoModels(id, provider.Models, provider.VideoModels),
		SpeechModels:     sortModelIDs(provider.SpeechModels),
		VideoMetadata:    modelcap.CloneVideoGeneration(provider.VideoMetadata),
		VisionModels:     append([]string(nil), provider.VisionModels...),
		ReasoningEffort:  provider.ReasoningEffort,
		Status:           providerStatusOrUnknown(provider.Status),
		Message:          provider.Message,
		LastCheckedAt:    provider.LastCheckedAt,
	}
}

func effectiveModelProviderPreset(id string, provider config.ProviderConfig) string {
	if preset := strings.ToLower(strings.TrimSpace(provider.Preset)); preset != "" {
		return preset
	}
	switch NormalizeModelProviderID(id) {
	case "openai":
		return ModelProviderPresetOpenAI
	}
	baseURL := strings.ToLower(strings.TrimSpace(provider.BaseURL))
	switch {
	case strings.Contains(baseURL, "bigmodel.cn"), strings.Contains(baseURL, "zhipu"):
		return ModelProviderPresetZhipu
	case strings.Contains(baseURL, "deepseek.com"):
		return ModelProviderPresetDeepSeek
	default:
		return ModelProviderPresetCustom
	}
}

func CheckModelProvider(ctx context.Context, input ModelProviderCheckInput) ModelProviderCheckResult {
	id := NormalizeModelProviderID(input.ID)
	result := ModelProviderCheckResult{
		ID:            id,
		Status:        ModelProviderStatusFailed,
		LastCheckedAt: time.Now().UTC().Format(time.RFC3339Nano),
	}
	var (
		models  []string
		images  []string
		videos  []string
		speech  []string
		visions []string
		err     error
	)
	switch id {
	case ModelProviderIDOpenCSG:
		client := &http.Client{Timeout: 3 * time.Second}
		baseURL, apiKey, ok, credentialErr := defaultCSGHubCredentials(ctx, client)
		if credentialErr != nil {
			result.Message = conciseProviderError(credentialErr)
			return result
		}
		if !ok {
			result.Message = "OpenCSG sign-in is required"
			return result
		}
		var directory modelprovider.ModelDiscoveryResult
		directory, err = modelprovider.ListOpenCSGModelDirectoryWithClient(ctx, auth.AIGatewayClient(client, baseURL), baseURL, apiKey, input.Headers)
		models, images, videos, speech, visions = directory.Models, directory.ImageModels, directory.VideoModels, directory.SpeechModels, directory.VisionModels
		result.ModelMetadata = directory.ModelMetadata
		result.ImageMetadata = directory.ImageMetadata
		result.VideoMetadata = directory.VideoMetadata
		result.ResolvedBaseURL = baseURL
	case ModelProviderIDCodex, ModelProviderIDClaude:
		status, authErr := cliProxyAuthStatus(ctx, id)
		if authErr != nil {
			result.Message = conciseProviderError(authErr)
			return result
		}
		if !status.Authenticated {
			result.Message = strings.TrimSpace(status.Message)
			if result.Message == "" {
				result.Message = fmt.Sprintf("%s auth is required. Connect this provider in the CSGClaw UI.", id)
			}
			return result
		}
		// A fallback catalog is useful for configuration, but cannot prove connectivity.
		models, err = listCLIProxyModels(ctx, id)
	case ModelProviderIDCSGHubLite:
		discovery, discoveryErr := modelprovider.ListCSGHubLiteModels(
			ctx,
			input.BaseURL,
			input.APIKey,
			input.Headers,
		)
		models = discovery.Models
		images = discovery.ImageModels
		videos = discovery.VideoModels
		speech = discovery.SpeechModels
		visions = discovery.VisionModels
		result.ModelMetadata = discovery.ModelMetadata
		result.ImageMetadata = discovery.ImageMetadata
		result.VideoMetadata = discovery.VideoMetadata
		result.ResolvedBaseURL = discovery.ResolvedBaseURL
		err = discoveryErr
	default:
		baseURL := strings.TrimRight(strings.TrimSpace(input.BaseURL), "/")
		apiKey := strings.TrimSpace(input.APIKey)
		openCSGGateway := isOpenCSGAIGatewayURL(baseURL)
		if input.Preset != "" || input.APIProtocol != "" {
			checked, checkErr := modelprovider.CheckService(ctx, modelprovider.ServiceConnection{
				BaseURL: baseURL, APIKey: apiKey, Protocol: input.APIProtocol, Preset: input.Preset,
				Headers: input.Headers, Models: input.Models, ImageModels: input.ImageModels, OpenCSGGateway: openCSGGateway,
				DiscoveryOnly: input.DiscoveryOnly,
			}, input.Verify)
			result.ResolvedBaseURL = baseURL
			result.Models = prioritizeOpenCSGAutoModel(id, baseURL, checked.Models)
			result.ImageModels = checked.ImageModels
			result.VideoModels = checked.VideoModels
			result.SpeechModels = checked.SpeechModels
			result.VisionModels = checked.VisionModels
			result.ModelMetadata = checked.ModelMetadata
			result.ImageMetadata = checked.ImageMetadata
			result.VideoMetadata = checked.VideoMetadata
			result.ModelSource = checked.Source
			if checkErr != nil {
				result.Message = checkErr.Error()
				result.ErrorCode = modelprovider.ConnectionErrorCode(checkErr)
				return result
			}
			result.Status = ModelProviderStatusConnected
			result.Message = "connected"
			return result
		}
		var directory modelprovider.ModelDiscoveryResult
		listDirectory := modelprovider.ListOpenAIModelDirectoryWithClient
		if openCSGGateway {
			listDirectory = modelprovider.ListOpenCSGModelDirectoryWithClient
		}
		directory, err = listDirectory(ctx, &http.Client{Timeout: 3 * time.Second}, baseURL, apiKey, input.Headers)
		models, images, videos, speech, visions = directory.Models, directory.ImageModels, directory.VideoModels, directory.SpeechModels, directory.VisionModels
		result.ModelMetadata = directory.ModelMetadata
		result.ImageMetadata = directory.ImageMetadata
		result.VideoMetadata = directory.VideoMetadata
		result.ResolvedBaseURL = baseURL
	}
	if err != nil {
		result.Message = conciseProviderError(err)
		return result
	}
	result.Status = ModelProviderStatusConnected
	result.Models = prioritizeOpenCSGAutoModel(id, result.ResolvedBaseURL, sortModelIDs(models))
	result.ImageModels = imageModels(id, models, images)
	result.VideoModels = videoModels(id, models, videos)
	result.SpeechModels = sortModelIDs(speech)
	result.VisionModels = sortModelIDs(visions)
	result.Message = "connected"
	return result
}

func RefreshModelProviderCatalog(ctx context.Context, llm config.LLMConfig, check ModelProviderCheckFunc) (config.LLMConfig, []ModelProviderCheckResult, bool) {
	if check == nil {
		check = CheckModelProvider
	}
	cfg := llm.Normalized()
	catalog := ModelProviderCatalogFromLLM(cfg)
	results := make([]ModelProviderCheckResult, 0, len(catalog.Providers))
	changed := false
	for _, provider := range catalog.Providers {
		id := NormalizeModelProviderID(provider.ID)
		if id == "" {
			continue
		}
		existing := cfg.Providers[id].Resolved()
		result := check(ctx, ModelProviderCheckInput{
			ID:          id,
			Preset:      existing.Preset,
			Region:      existing.Region,
			APIProtocol: existing.APIProtocol,
			BaseURL:     existing.BaseURL,
			APIKey:      existing.APIKey,
			Headers:     existing.Headers,
			Models:      existing.Models,
			ImageModels: existing.ImageModels,
		})
		if result.ID == "" {
			result.ID = id
		}
		results = append(results, result)
		var didChange bool
		cfg, didChange = ApplyModelProviderCheckResult(cfg, id, result)
		if didChange {
			changed = true
		}
	}
	return cfg, results, changed
}

func ApplyModelProviderCheckResult(llm config.LLMConfig, id string, result ModelProviderCheckResult) (config.LLMConfig, bool) {
	id = NormalizeModelProviderID(id)
	if id == "" {
		return llm, false
	}
	cfg := llm.Normalized()
	if cfg.Providers == nil {
		cfg.Providers = make(map[string]config.ProviderConfig)
	}
	_, exists := cfg.Providers[id]
	if !exists && !IsBuiltinModelProviderID(id) {
		return llm, false
	}
	existing := cfg.Providers[id].Resolved()
	updated := providerConfigWithCheckResult(id, existing, result)
	changed := !providerConfigsEqual(existing, updated)
	modelsChanged := !sameStringSlice(existing.Models, updated.Models)
	if modelsChanged {
		delete(cfg.Profiles, id)
	}
	if changed {
		cfg.Providers[id] = updated
	}
	return cfg, changed
}

func ClearModelProviderCachedState(llm config.LLMConfig, id string) (config.LLMConfig, bool) {
	id = NormalizeModelProviderID(id)
	if id == "" {
		return llm, false
	}
	cfg := llm.Normalized()
	existing, exists := cfg.Providers[id]
	if !exists {
		return llm, false
	}
	_, profileExists := cfg.Profiles[id]
	if len(existing.Models) == 0 && len(existing.ImageModels) == 0 && len(existing.VideoModels) == 0 && len(existing.SpeechModels) == 0 && len(existing.VisionModels) == 0 && existing.Status == "" && existing.Message == "" && existing.LastCheckedAt == "" && !profileExists {
		return llm, false
	}
	existing.ModelMetadata = nil
	existing.Models = nil
	existing.ImageModels = nil
	existing.ImageMetadata = nil
	existing.VideoModels = nil
	existing.SpeechModels = nil
	existing.VideoMetadata = nil
	existing.VisionModels = nil
	existing.Status = ""
	existing.Message = ""
	existing.LastCheckedAt = ""
	cfg.Providers[id] = existing.Resolved()
	delete(cfg.Profiles, id)
	return cfg, true
}

func providerConfigWithCheckResult(id string, existing config.ProviderConfig, result ModelProviderCheckResult) config.ProviderConfig {
	out := existing.Resolved()
	out.Status = providerStatusOrUnknown(result.Status)
	out.ModelSource = result.ModelSource
	out.Message = strings.TrimSpace(result.Message)
	out.LastCheckedAt = strings.TrimSpace(result.LastCheckedAt)
	// An empty filtered catalog is authoritative even when verification fails.
	// A missing inference route also reports unsupported_protocol, but with candidates.
	noCompatibleModels := result.ModelSource == "upstream" && result.ErrorCode == "unsupported_protocol" && len(result.Models) == 0
	if result.Status == ModelProviderStatusConnected || noCompatibleModels {
		if result.ResolvedBaseURL == "" || out.BaseURL == "" || strings.TrimRight(result.ResolvedBaseURL, "/") == out.BaseURL || IsBuiltinModelProviderID(id) {
			out.ModelMetadata = modelcap.Clone(result.ModelMetadata)
		}
		out.Models = append([]string(nil), result.Models...)
		out.ImageModels = append([]string(nil), result.ImageModels...)
		out.VideoModels = append([]string(nil), result.VideoModels...)
		out.SpeechModels = append([]string(nil), result.SpeechModels...)
		out.ImageMetadata = maps.Clone(result.ImageMetadata)
		out.VideoMetadata = modelcap.CloneVideoGeneration(result.VideoMetadata)
		out.VisionModels = append([]string(nil), result.VisionModels...)
	} else if id == ModelProviderIDCodex || id == ModelProviderIDClaude {
		out.ModelMetadata = nil
		out.Models = nil
		out.ImageModels = nil
		out.ImageMetadata = nil
		out.VisionModels = nil
	}
	if result.Status == ModelProviderStatusConnected && NormalizeModelProviderID(id) == ModelProviderIDCSGHubLite {
		if baseURL := strings.TrimRight(strings.TrimSpace(result.ResolvedBaseURL), "/"); baseURL != "" {
			out.BaseURL = baseURL
		} else if strings.TrimSpace(out.BaseURL) == "" {
			out.BaseURL = defaultCSGHubLiteBaseURL
		}
		if strings.TrimSpace(out.APIKey) == "" {
			out.APIKey = defaultCSGHubLiteAPIKey
		}
	}
	return out.Resolved()
}

func providerConfigsEqual(left, right config.ProviderConfig) bool {
	left = left.Resolved()
	right = right.Resolved()
	if left.APIProtocol != right.APIProtocol || left.Region != right.Region || left.ModelSource != right.ModelSource || !reflect.DeepEqual(left.ModelMetadata, right.ModelMetadata) || !maps.Equal(left.ImageMetadata, right.ImageMetadata) || !reflect.DeepEqual(left.VideoMetadata, right.VideoMetadata) || !reflect.DeepEqual(left.ModelOverrides, right.ModelOverrides) || left.DisplayName != right.DisplayName ||
		left.BaseURL != right.BaseURL ||
		left.APIKey != right.APIKey ||
		left.ReasoningEffort != right.ReasoningEffort ||
		left.Status != right.Status ||
		left.Message != right.Message ||
		left.LastCheckedAt != right.LastCheckedAt ||
		!stringMapsEqual(left.Headers, right.Headers) ||
		len(left.Models) != len(right.Models) || !sameStringSlice(left.ImageModels, right.ImageModels) || !sameStringSlice(left.VideoModels, right.VideoModels) || !sameStringSlice(left.SpeechModels, right.SpeechModels) ||
		!sameStringSlice(left.VisionModels, right.VisionModels) {
		return false
	}
	for i := range left.Models {
		if left.Models[i] != right.Models[i] {
			return false
		}
	}
	return true
}

func applyProviderCheckMetadata(summary *ModelProviderSummary, provider config.ProviderConfig) {
	status := providerStatusOrUnknown(provider.Status)
	if status != ModelProviderStatusUnknown {
		summary.Status = status
	}
	if provider.Message != "" {
		summary.Message = provider.Message
	}
	if provider.LastCheckedAt != "" {
		summary.LastCheckedAt = provider.LastCheckedAt
	}
}

func providerStatusOrUnknown(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case ModelProviderStatusConnected:
		return ModelProviderStatusConnected
	case ModelProviderStatusFailed:
		return ModelProviderStatusFailed
	default:
		return ModelProviderStatusUnknown
	}
}

func sameStringSlice(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if left[i] != right[i] {
			return false
		}
	}
	return true
}

func conciseProviderError(err error) string {
	if err == nil {
		return ""
	}
	if _, _, message, ok := modelprovider.UserFacingUpstreamError(err); ok {
		return message
	}
	msg := strings.TrimSpace(err.Error())
	if msg == "" {
		return "check failed"
	}
	if len(msg) > 240 {
		return msg[:240]
	}
	return msg
}

func cloneStringMap(values map[string]string) map[string]string {
	if len(values) == 0 {
		return nil
	}
	out := make(map[string]string, len(values))
	for key, value := range values {
		out[key] = value
	}
	return out
}

func ModelProviderConfigForProfile(llm config.LLMConfig, profile AgentProfile) (config.ProviderConfig, bool) {
	id := NormalizeModelProviderID(profile.ModelProviderID)
	if id == "" {
		return config.ProviderConfig{}, false
	}
	cfg := llm.Normalized()
	provider, ok := cfg.Providers[id]
	if ok {
		return provider.Resolved(), true
	}
	switch id {
	case ModelProviderIDOpenCSG:
		return config.ProviderConfig{
			BaseURL: defaultOpenCSGAIGatewayBaseURL(),
		}.Resolved(), true
	case ModelProviderIDCSGHubLite:
		return config.ProviderConfig{
			BaseURL: defaultCSGHubLiteBaseURL,
			APIKey:  defaultCSGHubLiteAPIKey,
		}.Resolved(), true
	case ModelProviderIDCodex, ModelProviderIDClaude:
		return config.ProviderConfig{}.Resolved(), true
	default:
		return config.ProviderConfig{}, false
	}
}

func isOpenCSGAIGatewayURL(baseURL string) bool {
	endpoint := normalizedGatewayEndpoint(baseURL)
	switch endpoint {
	case "":
		return false
	case auth.DefaultAIGatewayBaseURL, auth.DefaultOpenCSGBaseURL + "/aigateway/v1",
		auth.StageAIGatewayBaseURL, "https://aigateway.opencsg.com/v1", "https://aigateway.opencsg-stg.com/v1":
		return true
	default:
		return endpoint == normalizedGatewayEndpoint(defaultOpenCSGAIGatewayBaseURL())
	}
}

func normalizedGatewayEndpoint(raw string) string {
	endpoint, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || endpoint.Hostname() == "" || endpoint.User != nil ||
		endpoint.RawQuery != "" || endpoint.ForceQuery || endpoint.Fragment != "" {
		return ""
	}
	host := strings.ToLower(endpoint.Host)
	switch endpoint.Scheme {
	case "https":
		host = strings.TrimSuffix(host, ":443")
	case "http":
		host = strings.TrimSuffix(host, ":80")
	default:
		return ""
	}
	return endpoint.Scheme + "://" + host + strings.TrimRight(endpoint.EscapedPath(), "/")
}

// OpenCSG's auto route chooses the concrete model. Keep it first so callers
// that need an initial selection use the gateway default, regardless of the
// catalog order or the name of a custom staging/production provider.
func prioritizeOpenCSGAutoModel(providerID, baseURL string, models []string) []string {
	out := append([]string(nil), models...)
	if i := slices.Index(out, "auto"); i > 0 &&
		(NormalizeModelProviderID(providerID) == ModelProviderIDOpenCSG || isOpenCSGAIGatewayURL(baseURL)) {
		copy(out[1:i+1], out[:i])
		out[0] = "auto"
	}
	return out
}

func CatalogProviderModelConfig(llm config.LLMConfig, selector string) (AgentProfile, bool) {
	providerID, modelID, ok := splitModelProviderSelector(selector)
	if !ok {
		return AgentProfile{}, false
	}
	profile := AgentProfile{
		Provider:        ProfileProviderForModelProviderID(providerID),
		ModelProviderID: providerID,
		ModelID:         modelID,
	}
	if provider, found := ModelProviderConfigForProfile(llm, profile); found {
		profile.ReasoningEffort = provider.ReasoningEffort
	}
	profile.ProfileComplete = profileIsComplete(profile)
	return profile, true
}

func CatalogReferenceProfile(llm config.LLMConfig, profile AgentProfile) (AgentProfile, bool) {
	profile = normalizeProfile(profile, profile.Name, profile.Description)
	if strings.TrimSpace(profile.ModelID) == "" {
		return profile, false
	}
	if id := NormalizeModelProviderID(profile.ModelProviderID); id != "" {
		return stripCatalogProviderCredentials(profile, id), true
	}
	id, ok := catalogProviderIDForProfile(llm, profile)
	if !ok {
		return profile, false
	}
	return stripCatalogProviderCredentials(profile, id), true
}

func catalogProviderIDForProfile(llm config.LLMConfig, profile AgentProfile) (string, bool) {
	switch normalizeProfileProvider(profile.Provider) {
	case ProviderCSGHub:
		return catalogBuiltinProviderIDForProfile(llm, ModelProviderIDOpenCSG, profile)
	case ProviderCSGHubLite:
		return catalogBuiltinProviderIDForProfile(llm, ModelProviderIDCSGHubLite, profile)
	case ProviderCodex:
		return ModelProviderIDCodex, strings.TrimSpace(profile.ModelID) != ""
	case ProviderClaudeCode:
		return ModelProviderIDClaude, strings.TrimSpace(profile.ModelID) != ""
	case ProviderAPI:
		return catalogAPIProviderIDForProfile(llm, profile)
	default:
		return "", false
	}
}

func catalogBuiltinProviderIDForProfile(llm config.LLMConfig, id string, profile AgentProfile) (string, bool) {
	if strings.TrimSpace(profile.ModelID) == "" {
		return "", false
	}
	provider, found := ModelProviderConfigForProfile(llm, AgentProfile{ModelProviderID: id})
	if !found {
		return "", false
	}
	profileBaseURL := strings.TrimRight(strings.TrimSpace(profile.BaseURL), "/")
	profileAPIKey := strings.TrimSpace(profile.APIKey)
	if profileBaseURL != "" && profileBaseURL != strings.TrimRight(strings.TrimSpace(provider.BaseURL), "/") {
		return "", false
	}
	if profileAPIKey != "" && profileAPIKey != strings.TrimSpace(provider.APIKey) {
		return "", false
	}
	if len(profile.Headers) > 0 && !stringMapsEqual(profile.Headers, provider.Headers) {
		return "", false
	}
	return id, true
}

func catalogAPIProviderIDForProfile(llm config.LLMConfig, profile AgentProfile) (string, bool) {
	cfg := llm.Normalized()
	profileBaseURL := strings.TrimRight(strings.TrimSpace(profile.BaseURL), "/")
	if profileBaseURL == "" {
		return "", false
	}
	for _, id := range sortedProviderIDs(cfg.Providers) {
		normalizedID := NormalizeModelProviderID(id)
		if normalizedID == "" || IsBuiltinModelProviderID(normalizedID) {
			continue
		}
		provider := cfg.Providers[id].Resolved()
		if !providerMatchesInlineAPIProfile(provider, profile) {
			continue
		}
		return normalizedID, true
	}
	return "", false
}

func providerMatchesInlineAPIProfile(provider config.ProviderConfig, profile AgentProfile) bool {
	provider = provider.Resolved()
	if !stringSliceContains(provider.Models, strings.TrimSpace(profile.ModelID)) {
		return false
	}
	if strings.TrimRight(strings.TrimSpace(provider.BaseURL), "/") != strings.TrimRight(strings.TrimSpace(profile.BaseURL), "/") {
		return false
	}
	if apiKey := strings.TrimSpace(profile.APIKey); apiKey != "" && strings.TrimSpace(provider.APIKey) != apiKey {
		return false
	}
	if len(profile.Headers) > 0 && !stringMapsEqual(profile.Headers, provider.Headers) {
		return false
	}
	return true
}

func stripCatalogProviderCredentials(profile AgentProfile, providerID string) AgentProfile {
	out := cloneProfile(profile)
	out.ModelProviderID = NormalizeModelProviderID(providerID)
	out.Provider = ProfileProviderForModelProviderID(out.ModelProviderID)
	out.BaseURL = ""
	out.APIKey = ""
	out.Headers = nil
	out.ProfileComplete = profileIsComplete(out)
	return out
}

func sortedProviderIDs(providers map[string]config.ProviderConfig) []string {
	ids := make([]string, 0, len(providers))
	for id := range providers {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func stringMapsEqual(left, right map[string]string) bool {
	left = normalizeStringMap(left)
	right = normalizeStringMap(right)
	if len(left) != len(right) {
		return false
	}
	for key, value := range left {
		if right[key] != value {
			return false
		}
	}
	return true
}

func stringSliceContains(values []string, want string) bool {
	want = strings.TrimSpace(want)
	if want == "" {
		return false
	}
	for _, value := range values {
		if strings.TrimSpace(value) == want {
			return true
		}
	}
	return false
}

func EnsureUniqueCustomModelProviderID(llm config.LLMConfig, requested, displayName string) (string, error) {
	base := NormalizeModelProviderID(requested)
	if base == "" {
		base = NormalizeModelProviderID(displayName)
	}
	if base == "" {
		base = "openai"
	}
	if IsBuiltinModelProviderID(base) {
		return "", fmt.Errorf("provider id %q is reserved", base)
	}
	normalized := llm.Normalized()
	if _, exists := normalized.Providers[base]; !exists {
		return base, nil
	}
	for i := 2; i < 1000; i++ {
		next := fmt.Sprintf("%s-%d", base, i)
		if _, exists := normalized.Providers[next]; !exists {
			return next, nil
		}
	}
	return "", fmt.Errorf("no available provider id for %q", base)
}

func ValidateUniqueModelProviderDisplayName(llm config.LLMConfig, providerID, displayName string) error {
	providerID = NormalizeModelProviderID(providerID)
	displayName = strings.TrimSpace(displayName)
	if displayName == "" {
		return fmt.Errorf("display name is required")
	}
	want := strings.ToLower(displayName)
	for _, provider := range ModelProviderCatalogFromLLM(llm).Providers {
		if NormalizeModelProviderID(provider.ID) == providerID {
			continue
		}
		if strings.ToLower(strings.TrimSpace(provider.DisplayName)) == want {
			return fmt.Errorf("display name %q is already used", displayName)
		}
	}
	return nil
}

func imageModels(providerID string, models, declared []string) []string {
	result := append([]string{}, declared...)
	if providerID == ModelProviderIDClaude {
		return []string{}
	}
	for _, model := range models {
		if modelprovider.IsImageGenerationModel(model) {
			result = append(result, model)
		}
	}
	return sortModelIDs(result)
}

func videoModels(providerID string, models, declared []string) []string {
	if providerID == ModelProviderIDClaude || providerID == ModelProviderIDCodex {
		return nil
	}
	return sortModelIDs(declared)
}

func isMediaGenerationModel(provider config.ProviderConfig, model string) bool {
	return modelprovider.IsImageGenerationModel(model) || containsModelID(provider.ImageModels, model) || containsModelID(provider.VideoModels, model) || containsModelID(provider.SpeechModels, model)
}

func resolvedProviderMetadata(id string, provider config.ProviderConfig) map[string]modelcap.Resolved {
	out := make(map[string]modelcap.Resolved, len(provider.Models))
	for _, model := range provider.Models {
		if isMediaGenerationModel(provider, model) {
			continue
		}
		out[model] = modelcap.Resolve(id, provider.BaseURL, model, provider.ModelMetadata[model], provider.ModelOverrides[model])
	}
	return out
}

func providerReasoningEfforts(id string, provider config.ProviderConfig) map[string][]string {
	var result map[string][]string
	for _, model := range provider.Models {
		caps := modelcap.ForProviderModel(ProfileProviderForModelProviderID(id), model)
		if len(caps.SupportedReasoningEfforts) == 0 && ProfileProviderForModelProviderID(id) != ProviderCodex {
			continue
		}
		if result == nil {
			result = make(map[string][]string)
		}
		result[model] = slices.Clone(caps.SupportedReasoningEfforts)
	}
	return result
}

func automaticProviderMetadata(id string, provider config.ProviderConfig) map[string]modelcap.Resolved {
	provider.ModelOverrides = nil
	return resolvedProviderMetadata(id, provider)
}

func modelProviderAvatar(p config.ProviderConfig) string {
	if preset, ok := modelpreset.Find(p.Preset); ok {
		return preset.Avatar
	}
	return "model-providers/customize.svg"
}

func modelProviderServiceName(p config.ProviderConfig) string {
	if preset, ok := modelpreset.Find(p.Preset); ok {
		return preset.Name
	}
	return ""
}

func modelProviderBrandName(presetID string) string {
	if preset, ok := modelpreset.Find(presetID); ok && preset.ID != ModelProviderPresetCustom {
		return preset.BrandName
	}
	return ""
}
