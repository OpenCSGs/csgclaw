package apps

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	skill "csgclaw/internal/skill/state"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"csgclaw/internal/localstore"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func newInstallationID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
func (r record) active() bool { return r.Enabled && (r.ResourceID == "" || r.ResourceEnabled) }

// Bindings persist references and local intent only. Secret/configuration ownership
// belongs to the global row; hydrated binding values exist only in memory.
func persistedRecord(r record) any {
	if r.ResourceID == "" {
		return r
	}
	return struct {
		InstallationID   string               `json:"installation_id"`
		ResourceID       string               `json:"resource_id"`
		AgentID          string               `json:"agent_id"`
		Enabled          bool                 `json:"enabled"`
		Disconnected     bool                 `json:"disconnected"`
		ConnectRequested bool                 `json:"connect_requested"`
		Kind             string               `json:"kind"`
		AppliedRevision  uint64               `json:"applied_revision,omitempty"`
		Skills           []skill.ManagedSkill `json:"skills,omitempty"`
		CLIApply         *cliBinding          `json:"cli_apply,omitempty"`
		CreatedAt        time.Time            `json:"created_at"`
		UpdatedAt        time.Time            `json:"updated_at"`
	}{r.InstallationID, r.ResourceID, r.AgentID, r.Enabled, r.Disconnected, r.ConnectRequested, r.Kind, r.AppliedRevision, r.Skills, r.CLIApply, r.CreatedAt, r.UpdatedAt}
}
func hydrateBinding(r *record, resource record) {
	r.Kind, r.Revision, r.PackageVersion, r.SkillVersion, r.AuthStatus = resource.Kind, resource.Revision, resource.PackageVersion, resource.SkillVersion, resource.AuthStatus
	r.AppID, r.Name = resource.AppID, resource.Name
	r.Config, r.Credentials, r.Package = copyJSON(resource.Config), copyJSON(resource.Credentials), resource.Package
	r.ResourceEnabled = resource.Enabled
}
func (s *Service) persistAllLocked() error {
	return localstore.UpdateObjectSection(s.path, installationsSection, func(values map[string]json.RawMessage) error {
		clear(values)
		for id, e := range s.entries {
			r := copyJSON(e.record)
			r.Tools, r.CredentialsSet, r.Bindings = nil, nil, nil
			data, err := json.Marshal(persistedRecord(r))
			if err != nil {
				return err
			}
			values[id] = data
		}
		return nil
	})
}
func (s *Service) loadResources(stored map[string]record) error {
	converted := false
	for id, r := range stored {
		if r.Kind == "" {
			r.Kind = KindMCP
			stored[id] = r
		}
	}
	// A service restart may also restart or replace a worker's credential
	// environment. Do not trust an authorization snapshot from the previous
	// process until the installed CLI has checked it again.
	for id, r := range stored {
		if r.AgentID == "" && r.ScionAgent == "" && r.AppID == "feishu" && r.CLI != nil && r.AuthStatus != nil {
			r.CheckedAt = time.Time{}
			stored[id] = r
			converted = true
		}
	}
	ids := make([]string, 0, len(stored))
	for id := range stored {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	names := map[string]bool{}
	for _, r := range stored {
		if r.AgentID == "" {
			names[r.Name] = true
		}
	}
	// Convert existing installations once, preserving their IDs and therefore tool names.
	for _, id := range ids {
		r := stored[id]
		if r.AgentID != "" && r.ResourceID == "" {
			sum := sha256.Sum256([]byte("app-resource/" + id))
			resourceID := hex.EncodeToString(sum[:16])
			global := copyJSON(r)
			global.InstallationID, global.AgentID = resourceID, ""
			global.Enabled, global.Disconnected, global.ConnectRequested = true, false, false
			if names[global.Name] {
				global.Name = r.Name + " (" + r.AgentID + ")"
			}
			for n := 2; names[global.Name]; n++ {
				global.Name = fmt.Sprintf("%s (%s, %d)", r.Name, r.AgentID, n)
			}
			names[global.Name] = true

			stored[resourceID] = global
			r.ResourceID = resourceID
			stored[id] = r
			converted = true
		}
	}
	for id, r := range stored {
		if r.AppID == scionAppID && r.AgentID == "" && r.ScionAgent == "" && r.CLI != nil && (r.CLI.Ready || activeCLI(r.CLI.Operation)) {
			r.CLI.Ready = false
			r.CLI.Operation = nil
			r.CLI.Queued = nil
			r.AuthStatus = nil
			r.Revision++
			stored[id] = r
			converted = true
			for bindingID, binding := range stored {
				if binding.ResourceID == id {
					binding.CLIApply = &cliBinding{Pending: true}
					stored[bindingID] = binding
				}
			}
		}
	}
	// Older GitLab resource snapshots predate the bundled Skill. Preserve the
	// saved connector package and credentials while adding the new Skill files.
	gitlab := s.packages["gitlab"]
	for id, r := range stored {
		if r.AgentID == "" && r.AppID == "gitlab" && r.Kind == KindMCP &&
			len(r.Package.SkillFiles) == 0 && len(gitlab.SkillFiles) > 0 {
			r.Package.Manifest.Skills = gitlab.Manifest.Skills
			r.Package.SkillFiles = gitlab.SkillFiles
			r.SkillVersion = gitlab.Manifest.Version
			r.Revision++
			stored[id] = r
			converted = true
		}
	}
	for id, r := range stored {
		if r.AgentID != "" {
			resource, ok := stored[r.ResourceID]
			if !ok && r.Kind == KindCLI && r.CLIApply != nil && r.CLIApply.Remove {
				if err := s.persistLocked(id, nil); err != nil {
					return err
				}
				continue
			}
			if !ok || resource.AgentID != "" {
				return fmt.Errorf("App binding has no global resource")
			}
			hydrateBinding(&r, resource)
			if s.options.Runtime != nil && r.AppID == "gitlab" && r.active() && !r.Disconnected &&
				len(r.Package.SkillFiles) > 0 && len(r.Skills) == 0 {
				queueMCPSkills(&r)
				converted = true
				s.scheduleConnectorWork()
			}
		}
		r.Tools, r.CredentialsSet, r.Bindings = nil, nil, nil
		if r.Kind != KindCLI {
			r.LastError, r.LastErrorCode, r.LastErrorHTTPStatus = "", "", 0
		} else if repairCancelledCLIError(&r) {
			converted = true
		}
		r.Status = "needs_configuration"
		if r.Disconnected {
			r.Status = "disconnected"
		}
		s.entries[id] = &entry{record: r}
	}
	if converted {
		return s.persistAllLocked()
	}
	return nil
}

func (s *Service) viewLocked(e *entry) Installation {
	if e.record.Kind == KindCLI {
		return s.cliViewLocked(e)
	}
	item := view(e)
	if e.record.AgentID != "" {
		if e.record.CLIApply != nil && e.record.CLIApply.Pending {
			item.Status = "applying"
			if item.LastErrorCode != "" {
				item.Status = "error"
			}
		}
		if !e.record.ResourceEnabled {
			item.Status = "disabled"
			item.Tools = []*mcp.Tool{}
		}
		return item
	}
	item.ResourceID = e.record.InstallationID
	item.ResourceEnabled = e.record.Enabled
	item.Status = "not_connected"
	item.LastError, item.LastErrorCode, item.LastErrorHTTPStatus = "", "", 0
	if health := e.resourceHealth; health != nil && health.version.Equal(e.record.UpdatedAt) {
		item.Status = health.status.Status
		item.LastError, item.LastErrorCode, item.LastErrorHTTPStatus = health.status.LastError, health.status.LastErrorCode, health.status.LastErrorHTTPStatus
		item.Tools = copyJSON(health.tools)
	}
	if item.Config.AuthMode == "oauth2" && (e.record.Credentials.OAuth2 == nil || !e.record.Credentials.OAuth2.authorized()) && item.Status == "not_connected" {
		item.Status = "authorization_required"
	}
	if item.Config.CredentialSource == "feishu_channel" {
		item.Status = "needs_configuration"
	}
	if !item.Enabled {
		item.Status = "disabled"
	}
	item.Bindings = []BindingSummary{}
	for _, bound := range s.entries {
		if bound.record.ResourceID != e.record.InstallationID {
			continue
		}
		b := view(bound)
		if !bound.record.active() {
			b.Status = "disabled"
		}
		item.Bindings = append(item.Bindings, BindingSummary{InstallationID: b.InstallationID, AgentID: b.AgentID, Enabled: b.Enabled, Status: b.Status, ToolCount: len(b.Tools)})
	}
	sort.Slice(item.Bindings, func(i, j int) bool { return item.Bindings[i].AgentID < item.Bindings[j].AgentID })
	return item
}

func (s *Service) Bind(ctx context.Context, agentID string, in BindRequest) (Installation, error) {
	if s.isCLI("", in.ResourceID) {
		resource, err := s.Get(ctx, "", in.ResourceID)
		if err != nil {
			return Installation{}, err
		}
		if resource.AppID == scionAppID {
			return Installation{}, connectionError("scion_repository_required", "Authorize a Scion repository for this Agent", 0, false)
		}
		return s.bindCLI(ctx, agentID, in.ResourceID)
	}
	if strings.TrimSpace(agentID) == "" {
		return Installation{}, ErrInvalid
	}
	s.mu.Lock()
	resource, err := s.findLocked("", in.ResourceID)
	if err != nil {
		s.mu.Unlock()
		return Installation{}, err
	}
	for _, existing := range s.entries {
		if existing.record.AgentID == agentID && existing.record.ResourceID == in.ResourceID {
			s.mu.Unlock()
			return Installation{}, ErrConflict
		}
	}
	id, err := newInstallationID()
	if err != nil {
		s.mu.Unlock()
		return Installation{}, err
	}
	now := time.Now().UTC()
	r := record{Installation: Installation{InstallationID: id, ResourceID: in.ResourceID, AgentID: agentID, Enabled: true, Status: "needs_configuration", CreatedAt: now, UpdatedAt: now}, ConnectRequested: in.Connect}
	hydrateBinding(&r, resource.record)
	if _, err = s.prepareInstallation(r); err == nil {
		err = s.persistLocked(id, &r)
	}
	if err != nil {
		_ = s.removeInstallationData(id)
		s.mu.Unlock()
		return Installation{}, err
	}
	s.entries[id] = &entry{record: r}
	out := s.viewLocked(s.entries[id])
	s.mu.Unlock()
	if in.Connect {
		connected, err := s.Connect(ctx, agentID, id)
		if err != nil && connected.InstallationID != "" {
			return connected, nil
		}
		return connected, err
	}
	return out, nil
}

func (s *Service) updateResource(ctx context.Context, id string, in UpdateRequest, expected ...time.Time) (Installation, error) {
	if s.isCLI("", id) {
		return Installation{}, ErrInvalid
	}
	s.mu.Lock()
	resource, err := s.findLocked("", id)
	if err != nil {
		s.mu.Unlock()
		return Installation{}, err
	}
	if len(expected) > 0 && !resource.record.UpdatedAt.Equal(expected[0]) {
		s.mu.Unlock()
		return Installation{}, ErrChanged
	}
	next := copyJSON(resource.record)
	if in.Name != nil {
		next.Name = strings.TrimSpace(*in.Name)
		if err = s.uniqueNameLocked("", next.Name, id); err != nil {
			s.mu.Unlock()
			return Installation{}, err
		}
	}
	if in.Enabled != nil {
		next.Enabled = *in.Enabled
	}
	if in.Credentials != nil {
		incoming := *in.Credentials
		incoming.OAuth2 = nil
		next.Credentials = mergeCredentials(next.Credentials, incoming)
	}
	if in.Config != nil {
		next.Config = normalizeConfig(*in.Config, next.AppID, next.Credentials)
	}
	oldURL := resource.record.Config.URL
	if next.Config.AuthMode == "oauth2" {
		if !s.supportsOAuth2App(next.AppID) {
			s.mu.Unlock()
			return Installation{}, ErrUnsupportedOAuth
		}
		next.Credentials.Token, next.Credentials.AppID, next.Credentials.AppSecret, next.Credentials.Env = "", "", "", nil
		if err := validateConfig(next.Config, next.AppID); err != nil {
			s.mu.Unlock()
			return Installation{}, err
		}
		if next.Config.URL != oldURL || resource.record.Config.AuthMode != "oauth2" {
			next.Credentials.OAuth2 = nil
		}
	} else {
		next.Credentials.OAuth2 = nil
	}
	clearConnectorOwnedCredentials(next.Config, &next.Credentials)
	protect(&next.Config, &next.Credentials)
	clearReferencedPlatformCredentials(next.Config, &next.Credentials)
	next.UpdatedAt = time.Now().UTC()
	s.cancelOAuthFlow(id)
	if err = s.persistLocked(id, &next); err != nil {
		s.mu.Unlock()
		return Installation{}, err
	}
	resource.record = next
	type affected struct {
		agent, id string
		conn      *connection
		revision  uint64
		reconnect bool
	}
	changes := []affected{}
	for bindingID, e := range s.entries {
		if e.record.ResourceID != id {
			continue
		}
		old := e.connection
		revision := s.detachLocked(e)
		e.generation++
		wasActive := e.record.active()
		skillVersion := e.record.SkillVersion
		hydrateBinding(&e.record, next)
		if s.options.Runtime != nil && (wasActive != e.record.active() || skillVersion != e.record.SkillVersion) {
			queueMCPSkills(&e.record)
		}
		if e.record.CLIApply != nil && e.record.CLIApply.Pending {
			if err := s.persistLocked(bindingID, &e.record); err != nil {
				s.mu.Unlock()
				return Installation{}, err
			}
			s.scheduleConnectorWork()
		}
		e.record.LastError, e.record.LastErrorCode, e.record.LastErrorHTTPStatus = "", "", 0
		e.record.Status = "needs_configuration"
		if in.BackgroundToolDiscovery && next.AppID == "gitlab" {
			s.scheduleRecoveryLocked(e, true)
		}
		if e.record.Disconnected {
			e.record.Status = "disconnected"
		}
		changes = append(changes, affected{e.record.AgentID, bindingID, old, revision, e.record.Status != "connecting" && e.record.active() && !e.record.Disconnected && e.record.ConnectRequested})
	}
	s.mu.Unlock()
	// Revoke every binding before network reconnects. An unavailable upstream must
	// not leave another Agent with stale tools or old credentials.
	for _, c := range changes {
		c.conn.close()
		s.notify(c.agent, c.revision)
	}
	var reconnects sync.WaitGroup
	for _, c := range changes {
		if c.reconnect {
			reconnects.Go(func() { _, _ = s.connect(ctx, c.agent, c.id, false) })
		}
	}
	reconnects.Wait()

	return s.Get(ctx, "", id)
}

func (s *Service) deleteResource(ctx context.Context, id string) error {
	s.cancelOAuthFlow(id)
	s.mu.Lock()
	var skillBindings []Installation
	for _, e := range s.entries {
		if e.record.ResourceID == id && len(e.record.Package.SkillFiles) > 0 {
			skillBindings = append(skillBindings, e.record.Installation)
		}
	}
	s.mu.Unlock()
	for _, binding := range skillBindings {
		if err := s.Delete(ctx, binding.AgentID, binding.InstallationID); err != nil {
			return err
		}
	}

	s.mu.Lock()
	resource, err := s.findLocked("", id)
	if err != nil {
		s.mu.Unlock()
		return err
	}
	removed := map[string]*entry{id: resource}
	for bindingID, e := range s.entries {
		if e.record.ResourceID == id {
			removed[bindingID] = e
		}
	}
	for k := range removed {
		delete(s.entries, k)
	}
	if err = s.persistAllLocked(); err != nil {
		for k, e := range removed {
			s.entries[k] = e
		}
		s.mu.Unlock()
		return err
	}
	type affected struct {
		agent, id string
		conn      *connection
		revision  uint64
	}
	changes := []affected{}
	for bindingID, e := range removed {
		if e.record.AgentID == "" {
			continue
		}
		conn := e.connection
		rev := s.detachLocked(e)
		e.generation++
		changes = append(changes, affected{e.record.AgentID, bindingID, conn, rev})
	}
	s.mu.Unlock()
	var failures []error
	for _, c := range changes {
		c.conn.close()
		s.notify(c.agent, c.revision)
		if err := s.removeInstallationData(c.id); err != nil {
			failures = append(failures, err)
		}
	}
	if err := s.removeInstallationData(id); err != nil {
		failures = append(failures, err)
	}
	return errors.Join(failures...)

}

// ProbeResourceUpdate validates the exact merged draft without exposing saved secrets.
// UpdateResourceAt rejects concurrent changes so untested credentials cannot be saved.
func (s *Service) ProbeResourceUpdate(ctx context.Context, id string, expected time.Time, in UpdateRequest) error {
	_, err := s.ProbeResourceUpdateResult(ctx, id, expected, in)
	return err
}
func (s *Service) ProbeResourceUpdateResult(ctx context.Context, id string, expected time.Time, in UpdateRequest) (ProbeResult, error) {
	s.mu.Lock()
	e, err := s.findLocked("", id)
	if err != nil {
		s.mu.Unlock()
		return ProbeResult{}, err
	}
	if !e.record.UpdatedAt.Equal(expected) {
		s.mu.Unlock()
		return ProbeResult{}, ErrChanged
	}
	r := copyJSON(e.record)
	s.mu.Unlock()
	if in.Config != nil {
		r.Config = *in.Config
	}
	if r.Config.AuthMode == "connector" || r.Config.AuthMode == "oauth2" {
		// A draft PAT must be supplied explicitly or resolved from the credential owner.
		// Old resource-owned tokens are discarded by the save path as well.
		r.Credentials.Token = ""
	}
	if in.Credentials != nil {
		r.Credentials = mergeCredentials(r.Credentials, *in.Credentials)
	}
	return s.Probe(ctx, "", ProbeRequest{AppID: r.AppID, Config: r.Config, Credentials: r.Credentials, SkipToolDiscovery: in.BackgroundToolDiscovery, resourceID: id})
}
func (s *Service) UpdateResourceAt(ctx context.Context, id string, in UpdateRequest, expected time.Time) (Installation, error) {
	return s.updateResource(ctx, id, in, expected)
}
