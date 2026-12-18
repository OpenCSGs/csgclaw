package relay

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

var ErrDisconnectForAccountChange = errors.New("could not disconnect AgenticHub channels")

// ChangeAccount serializes publication operations with interactive credential changes.
// Existing channels are removed with the old credentials before commit replaces them.
func (m *Manager) ChangeAccount(ctx context.Context, site, user string, commit func() error) error {
	if m.credentials == nil {
		return commit()
	}

	m.opMu.Lock()
	defer m.opMu.Unlock()
	site = strings.TrimRight(site, "/")
	// Retry only after the new credentials are committed. A cleanup failure
	// must not report an already completed login as failed.
	finish := func() error {
		if err := commit(); err != nil {
			return err
		}
		if user == "" {
			return nil
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		if len(m.manifest.DeferredCleanup) == 0 {
			return nil
		}
		cred, err := m.boundCredentials()
		if err == nil && cred.Site == site && cred.User == user {
			if err := m.retryCleanupLocked(ctx, cred, ""); err != nil {
				slog.Warn("AgenticHub cleanup pending after login", "error", err)
			}
		}
		return nil
	}
	current, credentialErr := m.credentials()
	m.mu.Lock()
	bound := m.manifest.Site != ""
	sameLogin := credentialErr == nil && current.Site == site && current.User == user
	sameBinding := bound && m.manifest.Site == site && m.manifest.User == user
	firstLogin := !bound && errors.Is(credentialErr, ErrSiteLoginRequired)
	if user != "" && (firstLogin || (sameLogin && !bound) || (sameBinding && (sameLogin || credentialErr != nil))) {
		m.mu.Unlock()
		return finish()
	}

	ids := make(map[string]bool)
	for _, req := range m.manifest.Agents {
		ids[req.SourceAgentID] = true
	}
	for id := range m.manifest.Instances {
		ids[id] = true
	}
	for id := range m.manifest.AutoPublish {
		ids[id] = true
	}
	for id := range m.manifest.Removing {
		ids[id] = true
	}
	m.mu.Unlock()

	// Old versions left bindings behind when credentials were replaced. The
	// current account must never be used to delete those remote registrations.
	_, boundErr := m.boundCredentials()
	detach := errors.Is(boundErr, errBindingMismatch) || errors.Is(boundErr, ErrSiteLoginRequired)
	if bound && boundErr != nil && !detach {
		return fmt.Errorf("%w: %w", ErrDisconnectForAccountChange, boundErr)
	}
	if !detach {
		var forbidden error
		for _, id := range slices.Sorted(maps.Keys(ids)) {
			if err := m.unpublish(ctx, id); err != nil {
				var remote *HTTPError
				if errors.As(err, &remote) && remote.Status == http.StatusForbidden {
					// A denial can be specific to one registration. Keep it for retry.
					forbidden = err
					continue
				}
				if remote != nil && remote.Status == http.StatusUnauthorized {
					detach = true
					break
				}
				return fmt.Errorf("%w: %w", ErrDisconnectForAccountChange, err)
			}
		}
		if forbidden != nil {
			return fmt.Errorf("%w: %w", ErrDisconnectForAccountChange, forbidden)
		}
	}
	if detach && bound {
		slog.Warn("detaching stale AgenticHub publications without their original authorization")
	}
	if err := m.clearAccountPublications(ctx, ids, detach); err != nil {
		return fmt.Errorf("%w: %w", ErrDisconnectForAccountChange, err)
	}
	return finish()
}

// stopPublicationLocked cancels execution and temporarily releases mu so the
// executor can finish. opMu prevents another publication from starting.
func (m *Manager) stopPublicationLocked(ctx context.Context, id string) error {
	if run := m.running[id]; run != nil {
		run.cancel()
		m.mu.Unlock()
		defer m.mu.Lock()
		select {
		case <-run.done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

func (m *Manager) clearAccountPublications(ctx context.Context, ids map[string]bool, deferCleanup bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(ids) == 0 && m.manifest.Site == "" && len(m.manifest.Targets) == 0 {
		return nil
	}
	for id := range m.manifest.Agents {
		if err := m.stopPublicationLocked(ctx, id); err != nil {
			return err
		}
	}
	previous := m.manifest
	if deferCleanup && previous.Site != "" && previous.User != "" {
		for id := range ids {
			item := m.registrationLocked(id)
			if len(item.RelayIDs) > 0 || item.Instance != 0 {
				m.manifest.DeferredCleanup = append(m.manifest.DeferredCleanup, item)
			}
		}
	}
	m.manifest.Site, m.manifest.User = "", ""
	m.manifest.Agents = make(map[string]PublishRequest)
	m.manifest.Catalog = make(map[string]CatalogEntry)
	m.manifest.Instances = make(map[string]int64)
	m.manifest.Pending = make(map[string]bool)
	m.manifest.Removing = make(map[string]bool)
	m.manifest.AutoPublish = make(map[string]PublishRequest)
	m.manifest.Targets = make(map[string]CommunityTarget)
	m.manifest.StartupPublicationCancelled = make(map[string]bool)
	maps.Copy(m.manifest.StartupPublicationCancelled, previous.StartupPublicationCancelled)
	for id := range ids {
		m.manifest.StartupPublicationCancelled[id] = true
	}
	if err := m.saveLocked(); err != nil {
		m.manifest = previous
		return err
	}
	clear(m.failures)
	m.identityMu.Lock()
	m.boundSite, m.boundUser = "", ""
	m.identityMu.Unlock()
	return nil
}

// Keep only remote deletion identifiers, never credentials or publication settings.
type accountCleanup struct {
	Site          string   `json:"site"`
	User          string   `json:"user"`
	LocalID       string   `json:"local_id"`
	RelayIDs      []string `json:"relay_ids,omitempty"`
	Instance      int64    `json:"instance,omitempty"`
	KeepCommunity bool     `json:"keep_community,omitempty"`
}

func (m *Manager) registrationLocked(localID string) accountCleanup {
	item := accountCleanup{Site: m.manifest.Site, User: m.manifest.User, LocalID: localID, Instance: m.manifest.Instances[localID], KeepCommunity: m.publicationTargetLocked(localID) != nil}
	for id, req := range m.manifest.Agents {
		if req.SourceAgentID == localID {
			item.RelayIDs = append(item.RelayIDs, id)
		}
	}
	return item
}

func (m *Manager) deleteCommunityLocked(ctx context.Context, item accountCleanup) error {
	if m.community == nil || item.KeepCommunity {
		return nil
	}
	if item.Instance != 0 {
		return m.community.Delete(ctx, item.Instance)
	}
	// A remote commit may have succeeded even if its response was lost.
	for _, id := range item.RelayIDs {
		if err := m.community.DeleteExternalRegistration(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

func (m *Manager) deleteRelayLocked(ctx context.Context, id string) error {
	c, err := m.client(m.manifest.Endpoint, m.manifest.Token)
	if err != nil {
		return err
	}
	err = c.Request(ctx, http.MethodDelete, "/v1/agents/"+url.PathEscape(id), "", nil, nil)
	if isNotFound(err) {
		return nil
	}
	return err
}

// A pending deletion must finish before the same agent can reuse its remote ID.
func (m *Manager) retryCleanupLocked(ctx context.Context, cred SiteCredentials, localID string) error {
	pending := m.manifest.DeferredCleanup
	if len(pending) == 0 {
		return nil
	}
	var failures error
	kept := make([]accountCleanup, 0, len(pending))
	for _, item := range pending {
		if item.Site != cred.Site || item.User != cred.User || (localID != "" && item.LocalID != localID) {
			kept = append(kept, item)
			continue
		}
		err := m.deleteCommunityLocked(ctx, item)
		if err == nil {
			for _, id := range item.RelayIDs {
				if err = m.deleteRelayLocked(ctx, id); err != nil {
					break
				}
			}
		}
		if err != nil {
			kept = append(kept, item)
			failures = errors.Join(failures, err)
		}
	}
	if len(kept) != len(pending) {
		m.manifest.DeferredCleanup = kept
		if err := m.saveLocked(); err != nil {
			m.manifest.DeferredCleanup = pending
			return errors.Join(failures, err)
		}
	}
	return failures
}
