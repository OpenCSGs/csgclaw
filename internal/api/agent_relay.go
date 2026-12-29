package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"time"

	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/apiclient"
	"csgclaw/internal/config"
	"csgclaw/internal/participant"
	"csgclaw/internal/relay"
)

// EnableRelay ties outbound executors to the HTTP server lifetime.
func (h *Handler) EnableRelay(ctx context.Context) error {
	root, err := config.DefaultDomainDir("relay")
	if err != nil {
		return err
	}
	// The actual local listener identifies an installation slot: restart stable,
	// while two servers on different ports never share publication state or IDs.
	root = relay.InstanceRoot(root, h.internalBaseURL)
	h.relayContext, h.relayCancel = context.WithCancel(ctx)
	h.relayManager, err = relay.NewManager(h.relayContext, root, apiclient.New(h.internalBaseURL, h.serverAccessToken, nil), relay.WithCommunity(relay.HubCommunity{Credentials: relay.LoadSiteCredentials}, relay.LoadSiteCredentials))
	if err == nil {
		if templateID, derivedID, participantID := startupTemplatePublication(); derivedID != "" {
			id := derivedID
			if binding, ok := h.participant.Get(participant.ChannelCSGClaw, participantID); ok &&
				binding.Type == participant.TypeAgent && h.isStartupTemplateWorker(binding.AgentID, templateID, derivedID) {
				id = binding.AgentID
			}
			h.queueStartupTemplatePublication(id, templateID, derivedID)
		}
		if h.im != nil {
			for _, room := range h.im.Bootstrap().Rooms {
				if room.CloudAgent != nil && room.CloudAgent.Provider != "scion" {
					h.startCloudTask(room.ID)
				}
			}
		}
	}
	if err != nil {
		h.relayCancel()
	}
	return err
}
func (h *Handler) CloseRelay() {
	if h.relayCancel != nil {
		h.relayCancel()
	}
	if h.relayManager != nil {
		h.relayManager.Close()
	}
	h.scionRegistry.wg.Wait()
	h.cloudTaskWG.Wait()
}
func (h *Handler) handleAgentRelay(w http.ResponseWriter, r *http.Request) {
	if h.relayManager == nil {
		writeAgentSessionError(w, 503, "relay_unavailable", "cloud agent service is unavailable", nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	id := pathValue(r, "id")
	if r.Method == http.MethodGet {
		writeJSON(w, 200, h.relayManager.Status(ctx, id))
		return
	}
	if r.Method == http.MethodDelete {
		if err := h.relayManager.Unpublish(ctx, id); err != nil {
			writeAgentSessionError(w, 502, "relay_unpublish_failed", err.Error(), nil)
			return
		}
		writeJSON(w, 200, h.relayManager.Status(ctx, id))
		return
	}
	var body struct {
		Endpoint      string `json:"endpoint"`
		Token         string `json:"token"`
		AutoPublish   bool   `json:"auto_publish"`
		Audience      string `json:"audience"`
		ExecutionMode string `json:"execution_mode"`
		KeepAwake     *bool  `json:"keep_awake"`
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
	d.DisallowUnknownFields()
	if err := d.Decode(&body); err != nil {
		writeAgentSessionError(w, 400, "invalid_request", "invalid relay publication request", nil)
		return
	}
	if d.Decode(new(any)) != io.EOF {
		writeAgentSessionError(w, 400, "invalid_request", "expected one JSON value", nil)
		return
	}
	if body.Audience != "" && (body.Audience != "self" || body.AutoPublish || body.Endpoint != "" || body.Token != "") {
		writeAgentSessionError(w, 400, "invalid_request", "personal AgenticHub connections require the current account", nil)
		return
	}
	if body.Audience == "" && (body.ExecutionMode != "" || body.KeepAwake != nil) {
		writeAgentSessionError(w, 400, "invalid_request", "execution settings require a personal connection", nil)
		return
	}
	if r.Method == http.MethodPatch && (body.Audience != "self" || (body.ExecutionMode == "" && body.KeepAwake == nil)) {
		writeAgentSessionError(w, 400, "invalid_request", "expected personal connection settings", nil)
		return
	}
	if body.AutoPublish {
		if body.Endpoint != "" || body.Token != "" {
			writeAgentSessionError(w, 400, "invalid_request", "automatic publication uses the current community credentials", nil)
			return
		}
		if err := h.queueAgentPublication(id, false); err != nil {
			if errors.Is(err, relay.ErrLocalAgentDeleted) {
				writeAgentSessionError(w, http.StatusConflict, "agent_identity_deleted", err.Error(), nil)
				return
			}
			writeAgentSessionError(w, 409, "relay_publish_failed", err.Error(), nil)
			return
		}
		writeJSON(w, http.StatusAccepted, h.relayManager.Status(ctx, id))
		return
	}
	selected, err := h.resolveSessionAgent(id)
	if err != nil {
		writeAgentSessionError(w, 409, "agent_unavailable", err.Error(), nil)
		return
	}
	if selected.Spec.Runtime.Sandboxed || (selected.Spec.Runtime.Adapter != "codex" && selected.Spec.Runtime.Adapter != "dsh") {
		writeAgentSessionError(w, 400, "relay_runtime_unsupported", "relay requires a host codex or dsh agent", nil)
		return
	}

	if err = h.relayManager.Configure(body.Endpoint, body.Token); err != nil {
		if errors.Is(err, relay.ErrSiteLoginRequired) {
			writeAgentSessionError(w, 401, "relay_login_required", err.Error(), nil)
			return
		}
		writeAgentSessionError(w, 400, "relay_configuration_failed", err.Error(), nil)
		return
	}
	a, ok := h.svc.Agent(string(selected.ID))
	if !ok {
		writeAgentSessionError(w, 404, "agent_not_found", "agent not found", nil)
		return
	}
	publication := relay.PublishRequest{Name: a.Name, Description: a.Description, Visibility: "public", Executor: "csgclaw", SourceAgentID: string(selected.ID)}
	if body.Audience == "self" {
		owner, loginErr := relay.CurrentSiteCredentials()
		if loginErr != nil {
			writeAgentSessionError(w, 401, "relay_login_required", relay.ErrSiteLoginRequired.Error(), nil)
			return
		}
		mode := body.ExecutionMode
		if mode == "" {
			mode = relay.ExecutionStandard
		}
		if mode != relay.ExecutionStandard && (mode != relay.ExecutionReadOnly || selected.Spec.Runtime.Adapter != "codex") {
			writeAgentSessionError(w, 400, "relay_execution_mode_unsupported", "this runtime does not support the selected remote execution mode", nil)
			return
		}
		if r.Method == http.MethodPatch {
			updated, updateErr := h.relayManager.UpdatePersonalSettings(string(selected.ID), owner, body.ExecutionMode, body.KeepAwake)
			if errors.Is(updateErr, relay.ErrKeepAwakeUnavailable) {
				writeAgentSessionError(w, 409, "relay_keep_awake_unavailable", updateErr.Error(), nil)
			} else if updateErr != nil {
				writeAgentSessionError(w, 409, "relay_settings_failed", "could not update personal connection settings", nil)
			} else {
				writeJSON(w, 200, updated)
			}
			return
		}
		publication.Personal = &relay.PersonalSettings{ExecutionMode: mode, KeepAwake: body.KeepAwake != nil && *body.KeepAwake}
		_, err = h.relayManager.PublishPersonal(ctx, publication, a.Avatar)
	} else {
		_, err = h.relayManager.Publish(ctx, publication, a.Avatar)
	}
	if err != nil {
		if errors.Is(err, relay.ErrKeepAwakeUnavailable) {
			writeAgentSessionError(w, 409, "relay_keep_awake_unavailable", err.Error(), nil)
			return
		}
		if errors.Is(err, relay.ErrLocalAgentDeleted) {
			writeAgentSessionError(w, http.StatusConflict, "agent_identity_deleted", err.Error(), nil)
			return
		}
		writeAgentSessionError(w, 502, "relay_publish_failed", err.Error(), nil)
		return
	}
	writeJSON(w, 200, h.relayManager.Status(ctx, string(selected.ID)))
}

// handleRelayCatalog serves browser-safe community discovery records.
func (h *Handler) handleRelayCatalog(w http.ResponseWriter, r *http.Request) {
	if h.relayManager == nil {
		writeAgentSessionError(w, 503, "relay_unavailable", "cloud agent service is unavailable", nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	query := r.URL.Query()
	id, connectionID := query.Get("agent_id"), query.Get("connection_id")
	var entries []relay.CatalogEntry
	var err error
	if query.Has("agent_id") || query.Has("connection_id") {
		if id == "" || connectionID == "" {
			writeAgentSessionError(w, 400, "relay_chat_reference_unavailable", "agent_id and connection_id are required", nil)
			return
		}
		var entry relay.CatalogEntry
		entry, err = h.relayManager.DiscoverAgent(ctx, id, connectionID)
		if errors.Is(err, relay.ErrChatReference) {
			entries, err = []relay.CatalogEntry{}, nil
		} else if err == nil {
			entries = []relay.CatalogEntry{entry}
		}
	} else if query.Has("probe") {
		ids := query["agent_ids"]
		switch query.Get("probe") {
		case "none":
			entries, err = h.relayManager.DiscoverCatalog(ctx, nil)
		case "selected":
			if len(ids) == 0 || len(ids) > 24 {
				http.Error(w, "expected 1 to 24 agent IDs", http.StatusBadRequest)
				return
			}
			entries, err = h.relayManager.DiscoverCatalog(ctx, ids)
		default:
			http.Error(w, "invalid probe mode", http.StatusBadRequest)
			return
		}
	} else {
		entries, err = h.relayManager.Discover(ctx)
	}
	if err != nil {
		var upstream *relay.HTTPError
		if errors.Is(err, relay.ErrSiteLoginRequired) || (errors.As(err, &upstream) && upstream.Status == http.StatusUnauthorized) {
			writeAgentSessionError(w, http.StatusUnauthorized, "relay_login_required", relay.ErrSiteLoginRequired.Error(), nil)
			return
		}
		writeAgentSessionError(w, 502, "relay_catalog_failed", err.Error(), nil)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": entries})
}

func (h *Handler) handleRelayAgentTemplate(w http.ResponseWriter, r *http.Request) {
	if h.relayManager == nil {
		writeAgentSessionError(w, 503, "relay_unavailable", "cloud agent service is unavailable", nil)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	profile, err := h.relayManager.AgentTemplate(ctx, pathValue(r, "id"), r.URL.Query().Get("connection_id"))
	if errors.Is(err, relay.ErrChatReference) {
		writeAgentSessionError(w, 404, "relay_chat_reference_unavailable", err.Error(), nil)
		return
	}
	if err != nil {
		writeAgentSessionError(w, 502, "relay_catalog_failed", "unable to load the source template", nil)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": profile})
}

func startupTemplatePublication() (templateID, agentID, participantID string) {
	templateID = os.Getenv("TEMPLATE_ID")
	if os.Getenv("CSGCLAW_AGENT_AUTO_PUBLISH") != "true" {
		return "", "", ""
	}
	agentID, participantID = participant.TemplateBootstrapIDs(templateID)
	if agentID == "" {
		return "", "", ""
	}
	return templateID, agentID, participantID
}

func (h *Handler) isStartupTemplateWorker(id, templateID, derivedID string) bool {
	a, ok := h.svc.Agent(id)
	return ok && a.Role == agent.RoleWorker && a.ArchivedAt == nil &&
		(a.SourceTemplateRef == templateID || (a.SourceTemplateRef == "" && id == derivedID))
}

func (h *Handler) queueStartupTemplatePublication(id, templateID, derivedID string) {
	if !h.isStartupTemplateWorker(id, templateID, derivedID) {
		return
	}
	if err := h.queueAgentPublication(id, true); err != nil {
		slog.Warn("could not queue startup template agent publication", "agent_id", id, "error", err)
	}
}

func (h *Handler) queueAgentPublication(id string, startup bool) error {
	if h.relayManager == nil {
		return fmt.Errorf("cloud agent service is unavailable")
	}
	a, ok := h.svc.Agent(id)
	if !ok {
		return fmt.Errorf("agent not found")
	}
	runtime := a.RuntimeConfig()
	if runtime.Sandboxed || (runtime.Name != "codex" && runtime.Name != "dsh") {
		return fmt.Errorf("relay requires a host codex or dsh agent")
	}
	target, err := relay.PlatformTargetFromEnvironment()
	if err != nil {
		return err
	}
	request := relay.PublishRequest{Name: a.Name, Description: a.Description, SourceAgentID: id, Executor: "csgclaw", Visibility: "public"}
	if startup {
		return h.relayManager.QueueStartupPublication(request, target)
	}
	return h.relayManager.QueuePublication(request, target)
}

func (h *Handler) handleRelayBinding(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, map[string]bool{"bound": h.relayManager != nil && h.relayManager.HasSiteBinding()})
}
