package api

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"slices"
	"strings"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/config"
	"csgclaw/internal/localstore"
)

type cloudFavorite struct {
	AgentID      string `json:"agent_id"`
	ConnectionID string `json:"connection_id"`
	Added        bool   `json:"added"`
}

func (h *Handler) handleCloudFavorites(w http.ResponseWriter, r *http.Request) {
	status, err := appAuthStatus(r)
	if err != nil {
		http.Error(w, "cloud account is unavailable", http.StatusInternalServerError)
		return
	}
	account := strings.TrimSpace(status.UserUUID)
	if account == "" {
		account = strings.TrimSpace(status.UserID)
	}
	if !status.Authenticated || account == "" {
		writeCodedAPIError(w, http.StatusUnauthorized, "relay_login_required", "OpenCSG sign-in is required")
		return
	}
	// This state is scoped to the account and site, independent of login refreshes.
	scope := strings.TrimRight(status.OpenCSGBaseURL, "/") + "|" + strings.TrimRight(status.BaseURL, "/") + "|" + account
	configPath := h.configPath
	if configPath == "" {
		configPath, err = config.DefaultPath()
		if err != nil {
			http.Error(w, "cloud favorites storage is unavailable", http.StatusInternalServerError)
			return
		}
	}
	path := filepath.Join(filepath.Dir(configPath), localstore.RootStateFileName)
	const section = "cloud_agent_favorites"
	var items []cloudFavorite
	if r.Method == http.MethodGet {
		var state map[string][]cloudFavorite
		_, err = localstore.ReadSection(path, section, &state)
		items = state[scope]
	} else {
		var change struct {
			apitypes.CloudAgentReference
			Added  *bool `json:"added"`
			Legacy bool  `json:"legacy,omitempty"`
		}
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&change); err != nil || change.AgentID == "" || change.ConnectionID == "" ||
			change.UserID != "" || change.Added == nil || (change.Legacy && !*change.Added) || len(change.AgentID) > 256 || len(change.ConnectionID) > 256 {
			writeCodedAPIError(w, http.StatusBadRequest, "invalid_cloud_favorite", "agent_id, connection_id and added are required")
			return
		}
		if *change.Added {
			if h.relayManager == nil {
				http.Error(w, "cloud agent service is unavailable", http.StatusServiceUnavailable)
				return
			}
			entry, lookupErr := h.relayManager.DiscoverAgent(r.Context(), change.AgentID, change.ConnectionID)
			if lookupErr != nil || entry.Agent.ID != change.AgentID {
				writeCodedAPIError(w, http.StatusNotFound, "relay_chat_reference_unavailable", "Cloud agent is unavailable")
				return
			}
		}
		err = localstore.UpdateObjectSection(path, section, func(state map[string]json.RawMessage) error {
			if raw, ok := state[scope]; ok {
				if err := json.Unmarshal(raw, &items); err != nil {
					return err
				}
			}
			if change.Legacy && slices.ContainsFunc(items, func(item cloudFavorite) bool {
				return item.AgentID == change.AgentID && item.ConnectionID == change.ConnectionID
			}) {
				return nil
			}
			items = slices.DeleteFunc(items, func(item cloudFavorite) bool {
				return item.AgentID == change.AgentID && item.ConnectionID == change.ConnectionID
			})
			items = append(items, cloudFavorite{AgentID: change.AgentID, ConnectionID: change.ConnectionID, Added: *change.Added})
			encoded, err := json.Marshal(items)
			if err == nil {
				state[scope] = encoded
			}
			return err
		})
	}
	if err != nil {
		http.Error(w, "cloud favorites storage is unavailable", http.StatusInternalServerError)
		return
	}
	if items == nil {
		items = []cloudFavorite{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}
