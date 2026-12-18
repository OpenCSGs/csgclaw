package relay

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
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
	current, credentialErr := m.credentials()
	m.mu.Lock()
	bound := m.manifest.Site != ""
	sameLogin := credentialErr == nil && current.Site == site && current.User == user
	sameBinding := bound && m.manifest.Site == site && m.manifest.User == user
	firstLogin := !bound && errors.Is(credentialErr, ErrSiteLoginRequired)
	if user != "" && (firstLogin || (sameLogin && !bound) || (sameBinding && (sameLogin || credentialErr != nil))) {
		m.mu.Unlock()
		return commit()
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
		for _, id := range slices.Sorted(maps.Keys(ids)) {
			if err := m.unpublish(ctx, id); err != nil {
				var remote *HTTPError
				if errors.As(err, &remote) && (remote.Status == http.StatusUnauthorized || remote.Status == http.StatusForbidden) {
					detach = true
					break
				}
				return fmt.Errorf("%w: %w", ErrDisconnectForAccountChange, err)
			}
		}
	}
	if detach && bound {
		slog.Warn("detaching stale AgenticHub publications without their original authorization")
	}
	if err := m.clearAccountPublications(ctx, ids); err != nil {
		return fmt.Errorf("%w: %w", ErrDisconnectForAccountChange, err)
	}
	return commit()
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

func (m *Manager) clearAccountPublications(ctx context.Context, ids map[string]bool) error {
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
