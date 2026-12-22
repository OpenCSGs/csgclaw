package api

import (
	"csgclaw/internal/apitypes"
	"csgclaw/internal/config"
	hub "csgclaw/internal/template"
	"csgclaw/internal/upgrade"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

func (h *Handler) resolveConfigPath() (string, error) {
	path := strings.TrimSpace(h.configPath)
	if path == "" {
		return config.DefaultPath()
	}
	return path, nil
}

func (h *Handler) handleServerConfig(w http.ResponseWriter, r *http.Request) {
	path, err := h.resolveConfigPath()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	switch r.Method {
	case http.MethodGet:
		cfg, _, err := h.loadBootstrapConfig()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, h.serverConfigView(r, path, cfg))
	case http.MethodPut:
		var req apitypes.UpdateConfigSettingsRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, fmt.Sprintf("decode request: %v", err), http.StatusBadRequest)
			return
		}
		h.configMu.Lock()
		defer h.configMu.Unlock()
		cfg, path, err := h.loadBootstrapConfig()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		accessToken := strings.TrimSpace(req.AccessToken)
		if accessToken == "" {
			accessToken = cfg.Server.AccessToken
		}
		cfg, err = config.ApplyUserSettings(cfg, config.UserSettings{
			ListenAddr:             req.ListenAddr,
			AdvertiseBaseURL:       req.AdvertiseBaseURL,
			AccessToken:            accessToken,
			ShowUpgrade:            req.ShowUpgrade,
			HubLocalPath:           req.HubLocalPath,
			DefaultManagerTemplate: req.DefaultManagerTemplate,
			DefaultWorkerTemplate:  req.DefaultWorkerTemplate,
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if h.hub != nil {
			_, err := hub.ResolveBootstrapDefaults(r.Context(), cfg.Bootstrap, h.hub)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if err := cfg.Save(path); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		writeJSON(w, http.StatusOK, h.serverConfigView(r, path, cfg))
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (h *Handler) serverConfigView(r *http.Request, path string, cfg config.Config) apitypes.ConfigSettingsResponse {
	settings := config.UserSettingsFromConfig(cfg)
	token := strings.TrimSpace(settings.AccessToken)
	effective := config.ResolveAdvertiseBaseURL(cfg.Server)
	return apitypes.ConfigSettingsResponse{
		Path:                      path,
		ListenAddr:                settings.ListenAddr,
		AdvertiseBaseURL:          settings.AdvertiseBaseURL,
		AdvertiseBaseURLEffective: effective,
		AccessTokenSet:            token != "",
		AccessTokenPreview:        config.AccessTokenPreview(token),
		ShowUpgrade:               settings.ShowUpgrade,
		HubLocalPath:              settings.HubLocalPath,
		HubOfficialURLEffective:   h.officialHubBaseURLForRequest(r, cfg),
		DefaultManagerTemplate:    settings.DefaultManagerTemplate,
		DefaultWorkerTemplate:     settings.DefaultWorkerTemplate,
	}
}

func (h *Handler) handleServerRestart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	configPath, err := h.resolveConfigPath()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	restart := h.serverRestartApply
	if restart == nil {
		restart = upgrade.StartRestartHelper
	}
	if err := restart(upgrade.RestartHelperOptions{ConfigPath: configPath}); err != nil {
		http.Error(w, fmt.Sprintf("start restart helper: %v", err), http.StatusInternalServerError)
		return
	}

	writeJSON(w, http.StatusAccepted, apitypes.ServerRestartResponse{
		Status:  "accepted",
		Message: "restart helper started",
	})
}

func (h *Handler) handleServerRestartStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	configPath, err := h.resolveConfigPath()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	record, err := upgrade.ConsumeRestartStatus(configPath)
	if err != nil {
		http.Error(w, fmt.Sprintf("read restart helper status: %v", err), http.StatusInternalServerError)
		return
	}

	resp := apitypes.ServerRestartStatusResponse{}
	switch record.Status {
	case upgrade.ApplyStatusManualRestartRequired:
		resp.ManualRestartRequired = true
		resp.Message = record.Message
	case upgrade.ApplyStatusFailed:
		resp.LastError = record.Message
	default:
		if record.Message != "" {
			resp.LastError = record.Message
		}
	}
	if resp.ManualRestartRequired || resp.LastError != "" || resp.Message != "" {
		writeJSON(w, http.StatusOK, resp)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) getCodexStatus(w http.ResponseWriter, r *http.Request) {
	auth := r.Header.Get("Authorization")
	if !h.validateServerAccessToken(auth) || strings.HasPrefix(auth, "Bearer agent.") || appRequestAgentID(r) != "" {
		http.Error(w, "server access required", http.StatusUnauthorized)
		return
	}
	rt := h.connectorCodexRuntime()
	if rt == nil {
		http.Error(w, "Codex runtime unavailable", http.StatusServiceUnavailable)
		return
	}
	writeJSON(w, http.StatusOK, rt.AppServerStatus())
}
