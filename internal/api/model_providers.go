package api

import (
	"context"
	"csgclaw/internal/modelcap"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"csgclaw/internal/agentengine"
	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/auth"
	"csgclaw/internal/cliproxy"
	"csgclaw/internal/config"
	"csgclaw/internal/modelpreset"
	"csgclaw/internal/modelprovider"
	"github.com/go-chi/chi/v5"
)

var appCheckModelProvider = agent.CheckModelProvider

type modelProviderRequest struct {
	Region            string                       `json:"region,omitempty"`
	APIProtocol       string                       `json:"api_protocol,omitempty"`
	Connect           bool                         `json:"connect,omitempty"`
	PreserveOnFailure bool                         `json:"preserve_on_failure,omitempty"`
	DiscoveryOnly     bool                         `json:"discovery_only,omitempty"`
	ModelOverrides    map[string]modelcap.Metadata `json:"model_overrides,omitempty"`
	ID                string                       `json:"id,omitempty"`
	DisplayName       string                       `json:"display_name,omitempty"`
	Preset            string                       `json:"preset,omitempty"`
	BaseURL           string                       `json:"base_url,omitempty"`
	APIKey            string                       `json:"api_key,omitempty"`
	Headers           map[string]string            `json:"headers,omitempty"`
	Models            []string                     `json:"models,omitempty"`
	ImageModels       []string                     `json:"image_models,omitempty"`
	ReasoningEffort   string                       `json:"reasoning_effort,omitempty"`
}

type modelProviderCheckResponse struct {
	agent.ModelProviderCheckResult
	Provider *agent.ModelProviderSummary `json:"provider,omitempty"`
}

func (h *Handler) handleModelProviders(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		h.listModelProviders(w, r)
	case http.MethodPost:
		h.createModelProvider(w, r)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (h *Handler) handleModelProviderByID(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPut:
		h.updateModelProvider(w, r)
	case http.MethodDelete:
		h.deleteModelProvider(w, r)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (h *Handler) listModelProviders(w http.ResponseWriter, r *http.Request) {
	if h.runtimeDistribution == "electron" && h.configPath != "" {
		// Keep provider discovery off the window-open path, but finish it before
		// the renderer receives its first catalog.
		h.desktopOpenCSGCatalogOnce.Do(func() {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 3*time.Second)
			defer cancel()
			if err := h.refreshDesktopOpenCSGCatalog(ctx); err != nil {
				slog.Warn("refresh desktop OpenCSG model catalog failed", "error", err)
			}
		})
	}
	cfg, _, err := h.loadBootstrapConfig()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	catalog := agent.ModelProviderCatalogFromLLM(cfg.Models)
	configured := cfg.Models.Normalized().Providers
	var lookups sync.WaitGroup
	for i := range catalog.Providers {
		summary := &catalog.Providers[i]
		provider := configured[summary.ID]
		if !summary.Builtin && (summary.Status != agent.ModelProviderStatusConnected || provider.APIKey == "") {
			continue
		}
		lookups.Go(func() {
			h.addModelProviderUsage(r.Context(), summary, provider, false)
		})
	}
	lookups.Wait()
	writeJSON(w, http.StatusOK, catalog)
}

func (h *Handler) refreshDesktopOpenCSGCatalog(ctx context.Context) error {
	store, err := auth.DefaultStore()
	if err != nil {
		return err
	}
	login, found, err := store.ValidRecord(ctx, nil, "")
	if err != nil || !found || !login.Status().Authenticated {
		return err
	}
	cfg, _, err := h.loadBootstrapConfig()
	if err != nil {
		return err
	}
	const id = agent.ModelProviderIDOpenCSG
	existing := cfg.Models.Providers[id]
	result := appCheckModelProvider(ctx, providerCheckInput(id, existing, false))
	if result.Status != agent.ModelProviderStatusConnected || len(result.Models) == 0 {
		return nil
	}
	h.configMu.Lock()
	defer h.configMu.Unlock()
	// Sign-out and sign-in also change the catalog under configMu. An older
	// discovery must not undo those changes after the network call completes.
	current, found, err := store.Load()
	if err != nil || !found || !current.Status().Authenticated {
		return err
	}
	if !login.SameLogin(current) {
		return nil
	}
	_, err = h.persistModelProviderCheckLocked(ctx, id, existing, result, false)
	return err
}

func (h *Handler) addModelProviderUsage(ctx context.Context, summary *agent.ModelProviderSummary, provider config.ProviderConfig, wait bool) {
	var usage *modelprovider.AccountUsage
	switch summary.ID {
	case agent.ModelProviderIDOpenCSG:
		record, found, err := auth.Default().Store.ValidRecord(ctx, nil, "")
		if err != nil || !found {
			return
		}
		status := record.Status()
		if !status.Authenticated {
			return
		}
		site := status.BaseURL
		if site == "" {
			site = auth.EnvironmentFromStatus(status).CSGHubBaseURL
		}
		summary.Balance, summary.ModelQuotas = h.modelProviderUsage.LookupOpenCSG(ctx, site, status.UserUUID, record.Tokens.AccessToken, wait)
		return
	case agent.ModelProviderIDCSGHubLite:
		usage = h.modelProviderUsage.LookupCSGHubLite(ctx, summary.BaseURL, wait)
	case agent.ModelProviderIDCodex, agent.ModelProviderIDClaude:
		usage = cliproxy.Default().AccountQuota(ctx, summary.ID, wait)
	default:
		if summary.Status != agent.ModelProviderStatusConnected {
			return
		}
		usage = h.modelProviderUsage.Lookup(ctx, summary.Preset, provider.BaseURL, provider.APIKey, wait)
	}
	if usage == nil {
		return
	}
	if usage.Kind == "quota" {
		summary.Quota = usage
	} else {
		summary.Balance = usage
	}
}

func (h *Handler) createModelProvider(w http.ResponseWriter, r *http.Request) {
	var req modelProviderRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, fmt.Sprintf("decode request: %v", err), http.StatusBadRequest)
		return
	}
	if err := resolveModelProviderRequest(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := validateModelOverrides(req.ModelOverrides); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]string{"code": "invalid_request_error", "message": err.Error()}})
		return
	}
	h.configMu.Lock()
	defer h.configMu.Unlock()
	cfg, path, err := h.loadBootstrapConfig()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if strings.TrimSpace(req.DisplayName) == "" {
		req.DisplayName = defaultModelProviderDisplayName(req.Preset)
		baseName := req.DisplayName
		for n := 2; agent.ValidateUniqueModelProviderDisplayName(cfg.Models, "", req.DisplayName) != nil; n++ {
			req.DisplayName = fmt.Sprintf("%s %d", baseName, n)
		}
	}
	if err := agent.ValidateUniqueModelProviderDisplayName(cfg.Models, "", req.DisplayName); err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	id, err := agent.EnsureUniqueCustomModelProviderID(cfg.Models, req.ID, req.DisplayName)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	cfg.Models = cfg.Models.Normalized()
	if cfg.Models.Providers == nil {
		cfg.Models.Providers = make(map[string]config.ProviderConfig)
	}
	provider := providerConfigFromRequest(config.ProviderConfig{}, req, false).Resolved()
	if req.Connect {
		checked := appCheckModelProvider(r.Context(), providerCheckInput(id, provider, true))
		if checked.Status != agent.ModelProviderStatusConnected {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]string{"code": checked.ErrorCode, "message": checked.Message}})
			return
		}
		provider.Status = checked.Status
		provider.Message = checked.Message
		provider.LastCheckedAt = checked.LastCheckedAt
		provider.Models = checked.Models
		provider.ModelMetadata = checked.ModelMetadata
		provider.ImageModels = checked.ImageModels
		provider.ImageMetadata = checked.ImageMetadata
		provider.VideoModels = checked.VideoModels
		provider.SpeechModels = checked.SpeechModels
		provider.VisionModels = checked.VisionModels
		provider.ModelSource = checked.ModelSource
	}
	cfg.Models.Providers[id] = provider
	delete(cfg.Models.Profiles, id)
	if err := h.saveModelProvidersConfig(r.Context(), path, cfg); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	summary := agent.ModelProviderCatalogFromLLM(cfg.Models)
	writeJSON(w, http.StatusCreated, findProviderSummary(summary, id))
}

func (h *Handler) updateModelProvider(w http.ResponseWriter, r *http.Request) {
	id := agent.NormalizeModelProviderID(chi.URLParam(r, "id"))
	if id == "" {
		http.NotFound(w, r)
		return
	}
	var req modelProviderRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, fmt.Sprintf("decode request: %v", err), http.StatusBadRequest)
		return
	}
	if err := validateModelOverrides(req.ModelOverrides); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]string{"code": "invalid_request_error", "message": err.Error()}})
		return
	}
	h.configMu.Lock()
	defer h.configMu.Unlock()
	cfg, path, err := h.loadBootstrapConfig()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	cfg.Models = cfg.Models.Normalized()
	if cfg.Models.Providers == nil {
		cfg.Models.Providers = make(map[string]config.ProviderConfig)
	}
	existing, exists := cfg.Models.Providers[id]
	if !exists && !agent.IsBuiltinModelProviderID(id) {
		http.Error(w, fmt.Sprintf("model provider %q not found", id), http.StatusNotFound)
		return
	}
	if err := resolveSavedModelProviderRequest(&req, existing); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if agent.IsBuiltinModelProviderID(id) {
		req.DisplayName = ""
	} else if strings.TrimSpace(req.DisplayName) != "" {
		if err := agent.ValidateUniqueModelProviderDisplayName(cfg.Models, id, req.DisplayName); err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
	}
	updatedProvider := providerConfigFromRequest(existing, req, true).Resolved()
	providerInUse := h.modelProviderInUse(cfg.Models, id)
	if providerInUse && modelProviderTransportChanged(existing, updatedProvider) {
		result := appCheckModelProvider(r.Context(), providerCheckInput(id, updatedProvider, true))
		if result.Status != agent.ModelProviderStatusConnected {
			message := strings.TrimSpace(result.Message)
			if message == "" {
				message = "connection check failed"
			}
			http.Error(w, "model provider is in use and the updated connection is unavailable: "+message, http.StatusBadRequest)
			return
		}
		cfg.Models.Providers[id] = updatedProvider
		if checked, changed := agent.ApplyModelProviderCheckResult(cfg.Models, id, result); changed {
			cfg.Models = checked
		}
	} else {
		cfg.Models.Providers[id] = updatedProvider
	}
	delete(cfg.Models.Profiles, id)
	if err := h.saveModelProvidersConfig(r.Context(), path, cfg); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	summary := agent.ModelProviderCatalogFromLLM(cfg.Models)
	writeJSON(w, http.StatusOK, findProviderSummary(summary, id))
}

func modelProviderTransportChanged(existing, updated config.ProviderConfig) bool {
	existing = existing.Resolved()
	updated = updated.Resolved()
	return existing.APIProtocol != updated.APIProtocol || existing.Region != updated.Region || existing.BaseURL != updated.BaseURL ||
		existing.APIKey != updated.APIKey ||
		!maps.Equal(existing.Headers, updated.Headers)
}

func (h *Handler) deleteModelProvider(w http.ResponseWriter, r *http.Request) {
	id := agent.NormalizeModelProviderID(chi.URLParam(r, "id"))
	if id == "" {
		http.NotFound(w, r)
		return
	}
	if agent.IsBuiltinModelProviderID(id) {
		http.Error(w, "builtin model providers cannot be deleted", http.StatusBadRequest)
		return
	}
	h.configMu.Lock()
	defer h.configMu.Unlock()
	cfg, path, err := h.loadBootstrapConfig()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	cfg.Models = cfg.Models.Normalized()
	if _, ok := cfg.Models.Providers[id]; !ok {
		http.NotFound(w, r)
		return
	}
	if h.modelProviderInUse(cfg.Models, id) {
		http.Error(w, "model provider is in use", http.StatusConflict)
		return
	}
	delete(cfg.Models.Providers, id)
	delete(cfg.Models.Profiles, id)
	if err := h.saveModelProvidersConfig(r.Context(), path, cfg); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) checkModelProvider(w http.ResponseWriter, r *http.Request) {
	id := agent.NormalizeModelProviderID(chi.URLParam(r, "id"))
	if id == "" {
		http.NotFound(w, r)
		return
	}
	var req modelProviderRequest
	if r.Body != nil {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, fmt.Sprintf("decode request: %v", err), http.StatusBadRequest)
			return
		}
	}
	h.configMu.Lock()
	cfg, _, err := h.loadBootstrapConfig()
	h.configMu.Unlock()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	cfg.Models = cfg.Models.Normalized()
	existing := cfg.Models.Providers[id]
	checkConfig := existing
	// Built-in OpenCSG checks use the gateway from the signed-in account.
	if id != agent.ModelProviderIDOpenCSG {
		if err := resolveSavedModelProviderRequest(&req, existing); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		checkConfig = providerConfigFromRequest(existing, req, true).Resolved()
	}
	if r.Context().Err() != nil {
		return
	}
	checkInput := providerCheckInput(id, checkConfig, req.Connect && !req.DiscoveryOnly)
	checkInput.DiscoveryOnly = req.DiscoveryOnly
	response := modelProviderCheckResponse{
		ModelProviderCheckResult: appCheckModelProvider(r.Context(), checkInput),
	}
	if r.Context().Err() != nil {
		return
	}
	if req.PreserveOnFailure && response.Status != agent.ModelProviderStatusConnected {
		writeJSON(w, http.StatusOK, response)
		return
	}
	if sameModelProviderCheckConnection(existing, checkConfig) {
		h.configMu.Lock()
		if r.Context().Err() != nil {
			h.configMu.Unlock()
			return
		}
		response.Provider, err = h.persistModelProviderCheckLocked(r.Context(), id, existing, response.ModelProviderCheckResult, true)
		h.configMu.Unlock()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if response.Provider != nil {
			h.addModelProviderUsage(r.Context(), response.Provider, existing, true)
		}
	}
	if r.Context().Err() != nil {
		return
	}
	writeJSON(w, http.StatusOK, response)
}

func sameModelProviderCheckConnection(a, b config.ProviderConfig) bool {
	return !modelProviderTransportChanged(a, b) && a.Preset == b.Preset && slices.Equal(a.ImageModels, b.ImageModels)
}

func (h *Handler) persistModelProviderCheckLocked(ctx context.Context, id string, checked config.ProviderConfig, result agent.ModelProviderCheckResult, startManager bool) (*agent.ModelProviderSummary, error) {
	// Discovery runs outside the lock. Re-read the catalog so a slow check
	// cannot overwrite updates made while it was querying the upstream service,
	// including manual model-list edits.
	cfg, path, err := h.loadBootstrapConfig()
	if err != nil {
		return nil, err
	}
	current, exists := cfg.Models.Providers[id]
	if (!exists && !agent.IsBuiltinModelProviderID(id)) || !sameModelProviderCheckConnection(current, checked) || !slices.Equal(current.Models, checked.Models) {
		return nil, nil
	}
	lastCheck, _ := time.Parse(time.RFC3339Nano, current.LastCheckedAt)
	thisCheck, _ := time.Parse(time.RFC3339Nano, result.LastCheckedAt)
	if current.LastCheckedAt == checked.LastCheckedAt || !lastCheck.After(thisCheck) {
		if updated, changed := agent.ApplyModelProviderCheckResult(cfg.Models, id, result); changed {
			cfg.Models = updated
			if err := h.saveModelProviderCatalog(path, cfg); err != nil {
				return nil, err
			}
			if startManager {
				h.startManagerAfterModelProviderUpdate(ctx)
			}
		}
	}
	provider := findProviderSummary(agent.ModelProviderCatalogFromLLM(cfg.Models), id)
	return &provider, nil
}

func (h *Handler) refreshOpenCSGModelProvider(ctx context.Context) error {
	if h == nil || strings.TrimSpace(h.configPath) == "" {
		return nil
	}
	h.configMu.Lock()
	cfg, _, err := h.loadBootstrapConfig()
	h.configMu.Unlock()
	if err != nil {
		return err
	}
	cfg.Models = cfg.Models.Normalized()
	existing := cfg.Models.Providers[agent.ModelProviderIDOpenCSG].Resolved()
	result := appCheckModelProvider(ctx, agent.ModelProviderCheckInput{
		ID:      agent.ModelProviderIDOpenCSG,
		BaseURL: existing.BaseURL,
		APIKey:  existing.APIKey,
		Headers: existing.Headers,
		Models:  existing.Models,
	})
	h.configMu.Lock()
	defer h.configMu.Unlock()
	cfg, path, err := h.loadBootstrapConfig()
	if err != nil {
		return err
	}
	models, cleared := agent.ClearModelProviderCachedState(cfg.Models, agent.ModelProviderIDOpenCSG)
	models, applied := agent.ApplyModelProviderCheckResult(models, agent.ModelProviderIDOpenCSG, result)
	if !cleared && !applied {
		return nil
	}
	cfg.Models = models
	return h.saveModelProvidersConfig(ctx, path, cfg)
}

func providerConfigFromRequest(existing config.ProviderConfig, req modelProviderRequest, preserveSecret bool) config.ProviderConfig {
	out := existing.Resolved()
	if req.Region != "" {
		out.Region = req.Region
	}
	if req.APIProtocol != "" {
		out.APIProtocol = req.APIProtocol
	}
	if req.ModelOverrides != nil {
		out.ModelOverrides = modelcap.Clone(req.ModelOverrides)
	}
	if req.BaseURL != "" && strings.TrimRight(strings.TrimSpace(req.BaseURL), "/") != out.BaseURL {
		out.ModelMetadata = nil
	}
	if strings.TrimSpace(req.DisplayName) != "" {
		out.DisplayName = strings.TrimSpace(req.DisplayName)
	}
	if strings.TrimSpace(req.Preset) != "" {
		out.Preset = strings.ToLower(strings.TrimSpace(req.Preset))
	}
	if strings.TrimSpace(req.BaseURL) != "" {
		out.BaseURL = strings.TrimRight(strings.TrimSpace(req.BaseURL), "/")
	}
	if strings.TrimSpace(req.APIKey) != "" || !preserveSecret {
		out.APIKey = strings.TrimSpace(req.APIKey)
	}
	if req.Headers != nil {
		out.Headers = req.Headers
	}
	if req.Models != nil {
		out.Models = append([]string(nil), req.Models...)
	}
	if req.ImageModels != nil {
		out.ImageModels = append([]string(nil), req.ImageModels...)
	}
	if strings.TrimSpace(req.ReasoningEffort) != "" {
		out.ReasoningEffort = strings.TrimSpace(req.ReasoningEffort)
	}
	return out
}

func defaultModelProviderDisplayName(preset string) string {
	if p, ok := modelpreset.Find(preset); ok {
		return p.Name
	}
	switch strings.ToLower(strings.TrimSpace(preset)) {
	case "zhipu":
		return "Zhipu API"
	case "deepseek":
		return "DeepSeek API"
	case "custom":
		return "Custom API"
	default:
		return "OpenAI API"
	}
}

func (h *Handler) saveModelProvidersConfig(ctx context.Context, path string, cfg config.Config) error {
	if err := h.saveModelProviderCatalog(path, cfg); err != nil {
		return err
	}
	h.startManagerAfterModelProviderUpdate(ctx)
	return nil
}

func (h *Handler) saveModelProviderCatalog(path string, cfg config.Config) error {
	if err := cfg.Save(path); err != nil {
		return err
	}
	if h != nil && h.svc != nil {
		h.agentModels.SetLLMConfig(cfg.Models)
	}
	return nil
}

func (h *Handler) startManagerAfterModelProviderUpdate(ctx context.Context) {
	if h != nil && h.svc != nil {
		baseCtx := ctx
		if baseCtx == nil {
			baseCtx = context.Background()
		}
		startCtx, cancel := context.WithTimeout(context.WithoutCancel(baseCtx), 3*time.Second)
		defer cancel()
		if err := h.startUnconfiguredManager(startCtx); err != nil {
			slog.Warn("start manager after model provider update failed", "error", err)
		}
	}
}

// Connecting the first model provider completes initial manager setup. Use the
// Engine's versioned update so concurrent manual configuration wins.
func (h *Handler) startUnconfiguredManager(ctx context.Context) error {
	if h.agentEngine == nil || h.agentModels == nil {
		return nil
	}
	defaults := h.agentModels.CreationDefaultsView()
	if defaults.ModelProviderID == "" || defaults.ModelID == "" {
		return nil
	}
	if _, exists := h.svc.Agent(agent.ManagerUserID); !exists {
		return nil
	}
	manager, err := h.agentEngine.Agents().Get(ctx, agent.ManagerUserID, agentengine.AgentGetOptions{})
	if err != nil {
		return err
	}
	if manager.ArchivedAt != nil || manager.Spec.DesiredState != agentengine.AgentDesiredStateRunning ||
		manager.Spec.Model.ModelID != "" || manager.Status.Model.ProfileComplete {
		return nil
	}
	model := manager.Spec.Model
	model.ProviderID = defaults.ModelProviderID
	model.Provider = agent.ProfileProviderForModelProviderID(defaults.ModelProviderID)
	model.ModelID = defaults.ModelID
	model.Selector = config.ModelSelector(defaults.ModelProviderID, defaults.ModelID)
	_, err = h.agentEngine.Agents().Update(ctx, manager.ID, agentengine.AgentUpdateRequest{
		Spec:      agentengine.AgentSpec{Model: model, DesiredState: manager.Spec.DesiredState},
		FieldMask: []string{"model", "desired_state"}, ResourceVersion: manager.ResourceVersion,
	})
	return err
}

func findProviderSummary(catalog agent.ModelProviderCatalog, id string) agent.ModelProviderSummary {
	id = agent.NormalizeModelProviderID(id)
	for _, provider := range catalog.Providers {
		if agent.NormalizeModelProviderID(provider.ID) == id {
			return provider
		}
	}
	return agent.ModelProviderSummary{ID: id, Status: agent.ModelProviderStatusUnknown}
}

func (h *Handler) modelProviderInUse(llm config.LLMConfig, id string) bool {
	id = agent.NormalizeModelProviderID(id)
	if id == "" {
		return false
	}
	cfg := llm.Normalized()
	if agent.SelectorUsesModelProvider(cfg.Default, id) ||
		agent.SelectorUsesModelProvider(cfg.DefaultProfile, id) ||
		agent.SelectorUsesModelProvider(cfg.DefaultSelector(), id) {
		return true
	}
	if h == nil || h.agentEngine == nil {
		return false
	}
	items, err := h.agentEngine.Agents().List(context.Background(), agentengine.AgentListOptions{})
	if err != nil {
		return false
	}
	for _, item := range items {
		if ref := item.Spec.Model.ImageGeneration; ref != nil && agent.NormalizeModelProviderID(ref.ProviderID) == id {
			return true
		}
		if ref := item.Spec.Model.VideoGeneration; ref != nil && agent.NormalizeModelProviderID(ref.ProviderID) == id {
			return true
		}
		if ref := item.Spec.Model.SpeechRecognition; ref != nil && agent.NormalizeModelProviderID(ref.ProviderID) == id {
			return true
		}
		if agent.NormalizeModelProviderID(item.Spec.Model.ProviderID) == id {
			return true
		}
		if agent.SelectorUsesModelProvider(item.Spec.Model.Selector, id) {
			return true
		}
	}
	return false
}

func validateModelOverrides(values map[string]modelcap.Metadata) error {
	for id, m := range values {
		if strings.TrimSpace(id) == "" {
			return fmt.Errorf("model ID is required")
		}
		if err := m.Validate(); err != nil {
			return fmt.Errorf("model %q: %w", id, err)
		}
	}
	return nil
}

func (h *Handler) listModelProviderPresets(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"presets": modelpreset.Catalog()})
}

func resolveModelProviderRequest(req *modelProviderRequest) error {
	if !modelpreset.ValidProtocol(req.APIProtocol) {
		return fmt.Errorf("invalid api_protocol")
	}
	if err := validateArkImageEndpoints(req.Preset, req.ImageModels); err != nil {
		return err
	}
	if req.Preset == "" {
		return nil
	}
	p, ok := modelpreset.Find(req.Preset)
	if !ok {
		return fmt.Errorf("unknown model provider preset %q", req.Preset)
	}
	region, ok := p.Region(req.Region)
	if !ok {
		return fmt.Errorf("region %q is unavailable for %s", req.Region, p.Name)
	}
	req.Region = region.ID
	usesPresetURL := strings.TrimSpace(req.BaseURL) == "" || region.MatchesBaseURL(req.BaseURL)
	if req.APIProtocol == "" {
		req.APIProtocol = p.Protocol
		if usesPresetURL {
			req.APIProtocol = region.DefaultProtocol
		}
	}
	if usesPresetURL {
		if p.ID == "custom" {
			return nil
		}
		baseURL, ok := region.ProtocolURLs[req.APIProtocol]
		if !ok {
			return fmt.Errorf("protocol %q is unavailable for %s in %s", req.APIProtocol, p.Name, region.Name)
		}
		req.BaseURL = baseURL
	}
	return nil
}

func resolveSavedModelProviderRequest(req *modelProviderRequest, existing config.ProviderConfig) error {
	if req.Preset != "" {
		return resolveModelProviderRequest(req)
	}
	if req.APIProtocol == "" {
		return validateArkImageEndpoints(existing.Preset, req.ImageModels)
	}
	if existing.Preset != "" {
		req.Preset = existing.Preset
		if req.Region == "" {
			req.Region = existing.Region
		}
		if req.BaseURL == "" {
			req.BaseURL = existing.BaseURL
		}
	}
	return resolveModelProviderRequest(req)
}

func validateArkImageEndpoints(preset string, models []string) error {
	if len(models) == 0 {
		return nil
	}
	if preset != "volcengine" {
		return fmt.Errorf("manual image endpoints require the Volcano Ark API preset")
	}
	for _, id := range models {
		if !modelprovider.IsArkEndpointID(strings.TrimSpace(id)) {
			return fmt.Errorf("image endpoint IDs must start with ep-")
		}
	}
	return nil
}

func providerCheckInput(id string, p config.ProviderConfig, verify bool) agent.ModelProviderCheckInput {
	return agent.ModelProviderCheckInput{
		ID: id, BaseURL: p.BaseURL, APIKey: p.APIKey, Headers: p.Headers, Models: p.Models, ImageModels: p.ImageModels,
		Preset: p.Preset, Region: p.Region, APIProtocol: p.APIProtocol, Verify: verify,
	}
}
