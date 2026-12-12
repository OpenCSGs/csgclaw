package apps

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// AuthorizeScionBinding gives each Agent its own CLI resource and credential
// directory while reusing the existing installation and projection lifecycle.
func (s *Service) AuthorizeScionBinding(ctx context.Context, agentID, parentID, repository, token, operationID string, credential ScionAccountCredential) (Installation, error) {
	if agentID == "" || token == "" || s.options.Runtime == nil {
		return Installation{}, ErrInvalid
	}
	if _, err := s.options.Runtime.State(ctx, agentID, KindCLI); err != nil {
		return Installation{}, err
	}
	s.mu.Lock()
	parent, err := s.findLocked("", parentID)
	if err != nil || parent.record.AppID != scionAppID || parent.record.Kind != KindCLI || parent.record.ScionAgent != "" {
		s.mu.Unlock()
		return Installation{}, ErrNotFound
	}
	var resource Installation
	var legacyBindingID string
	for _, e := range s.entries {
		if e.record.ScionAgent == agentID {
			resource = e.record.Installation
		}
		if e.record.AgentID == agentID && e.record.ResourceID == parentID {
			legacyBindingID = e.record.InstallationID
		}
	}
	if resource.InstallationID == "" {
		id, err := newInstallationID()
		if err != nil {
			s.mu.Unlock()
			return Installation{}, err
		}
		now := time.Now().UTC()
		resource = Installation{InstallationID: id, AppID: scionAppID, Kind: KindCLI, Name: parent.record.Name, Enabled: true, ResourceEnabled: true, Revision: 1, Status: "needs_configuration", CreatedAt: now, UpdatedAt: now}
		r := record{Installation: resource, Package: parent.record.Package, ScionAgent: agentID, CLI: &cliRecord{ConfigDir: filepath.Join(s.dataRoot, id, "config")}}
		if err := s.persistLocked(id, &r); err != nil {
			s.mu.Unlock()
			return Installation{}, err
		}
		s.entries[id] = &entry{record: r}
	}
	s.mu.Unlock()
	id := resource.InstallationID
	subject := credential.Subject
	if repository != "" {
		subject = ""
	}
	binding, err := s.bindCLI(ctx, agentID, id)
	if err != nil {
		return Installation{}, err
	}
	_, err = s.StartCLI(ctx, id, CLIRequest{Action: "login", OperationID: operationID, Revision: resource.Revision, Token: token, ScionRepository: repository, ScionExpiresAt: credential.ExpiresAt, ScionAccountSubject: subject})
	if err == nil && legacyBindingID != "" {
		err = s.deleteCLIBinding(ctx, agentID, legacyBindingID)
	}
	return binding, err
}

func (s *Service) IsScionBindingResource(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.entries[id]
	return e != nil && e.record.ScionAgent != ""
}

// ScionAccountCredential is persisted only on the private global resource record.
type ScionAccountCredential struct {
	Token        string    `json:"token"`
	ID           string    `json:"id"`
	Subject      string    `json:"subject"`
	ExpiresAt    time.Time `json:"expires_at,omitempty"`
	AuthorizedAt time.Time `json:"authorized_at,omitempty"`
}

func (ScionAccountCredential) String() string { return "[redacted]" }

func (s *Service) ScionAccountCredential(id string) (ScionAccountCredential, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, err := s.findLocked("", id)
	if err != nil || e.record.AppID != scionAppID || e.record.Kind != KindCLI || e.record.ScionAgent != "" {
		return ScionAccountCredential{}, ErrNotFound
	}
	if e.record.ScionAccount == nil {
		return ScionAccountCredential{}, nil
	}
	return *e.record.ScionAccount, nil
}

func (s *Service) SaveScionAccountCredential(id string, credential *ScionAccountCredential) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, err := s.findLocked("", id)
	if err != nil || e.record.AppID != scionAppID || e.record.Kind != KindCLI || e.record.ScionAgent != "" {
		return ErrNotFound
	}
	next := copyJSON(e.record)
	migrateScionRevocations(&next)
	next.ScionAccount = copyJSON(credential)
	if next.ScionAccount != nil {
		next.ScionAccount.AuthorizedAt = time.Now().UTC()
	}
	if err := s.persistLocked(id, &next); err != nil {
		return err
	}
	e.record = next
	return nil
}

const ScionRepositoryCredentialTTL = 8 * time.Hour

func scionExpiry(r record) time.Time {
	if r.ScionRepository == "" {
		return time.Time{}
	}
	if r.ScionExpiresAt != nil {
		return *r.ScionExpiresAt
	}
	// Older installations recorded when the CLI last authorized.
	return r.CheckedAt.Add(ScionRepositoryCredentialTTL)
}

func scionExpired(r record) bool {
	expires := scionExpiry(r)
	return !expires.IsZero() && !time.Now().Before(expires)
}

func (s *Service) removeBindingRecordsLocked(bindingID, resourceID string) error {
	if resource := s.entries[resourceID]; resource != nil && resource.record.ScionAgent != "" {
		return s.removeScionResourceLocked(resourceID, bindingID)
	}
	return s.persistLocked(bindingID, nil)
}

func (s *Service) removeScionResourceLocked(id string, bindingIDs ...string) error {
	e := s.entries[id]
	if e == nil || e.record.ScionAgent == "" {
		return nil
	}
	if op := e.record.CLI.Operation; op != nil {
		delete(s.cliTokens, op.SessionID)
		if cancel := s.cliCancel[op.SessionID]; cancel != nil {
			cancel()
		}
	}
	if err := s.removeInstallationData(id); err != nil {
		return err
	}
	if err := s.persistLocked(id, nil, bindingIDs...); err != nil {
		return err
	}
	delete(s.entries, id)
	return nil
}

// RememberScionBindingCredential keeps the revocation ID even after an Agent is removed.
func (s *Service) RememberScionBindingCredential(parentID, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.entries[parentID]
	if e == nil || e.record.ScionAccount == nil {
		return ErrNotFound
	}
	next := copyJSON(e.record)
	migrateScionRevocations(&next)
	subject := next.ScionAccount.Subject
	next.ScionRevocations[subject] = append(next.ScionRevocations[subject], id)
	if err := s.persistLocked(parentID, &next); err != nil {
		return err
	}
	e.record = next
	return nil
}

func migrateScionRevocations(r *record) {
	if r.ScionRevocations == nil {
		r.ScionRevocations = make(map[string][]string)
	}
	if r.ScionAccount != nil && len(r.ScionCredentialIDs) > 0 {
		subject := r.ScionAccount.Subject
		r.ScionRevocations[subject] = append(r.ScionRevocations[subject], r.ScionCredentialIDs...)
		r.ScionCredentialIDs = nil
	}
}

func (s *Service) ScionBindingCredentialIDs(parentID, subject string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e := s.entries[parentID]; e != nil {
		next := copyJSON(e.record)
		migrateScionRevocations(&next)
		return next.ScionRevocations[subject]
	}
	return nil
}

func (s *Service) ForgetScionBindingCredential(parentID, subject, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.entries[parentID]
	if e == nil {
		return ErrNotFound
	}
	next := copyJSON(e.record)
	migrateScionRevocations(&next)
	remaining := slices.DeleteFunc(next.ScionRevocations[subject], func(pending string) bool { return pending == id })
	if len(remaining) == 0 {
		delete(next.ScionRevocations, subject)
	} else {
		next.ScionRevocations[subject] = remaining
	}
	if err := s.persistLocked(parentID, &next); err != nil {
		return err
	}
	e.record = next
	return nil
}

// RefreshScionBinding replaces credentials for an existing opt-in without changing its enabled state.
func (s *Service) RefreshScionBinding(ctx context.Context, agentID, bindingID, operationID string, credential ScionAccountCredential) error {
	s.mu.Lock()
	binding, err := s.findLocked(agentID, bindingID)
	if err != nil {
		s.mu.Unlock()
		return err
	}
	resource := s.entries[binding.record.ResourceID]
	if !binding.record.Enabled || resource == nil || resource.record.ScionAgent != agentID || resource.record.ScionRepository != "" ||
		credential.Subject == "" || resource.record.ScionAccountSubject != credential.Subject {
		s.mu.Unlock()
		return nil
	}
	id, rev := resource.record.InstallationID, resource.record.Revision
	s.mu.Unlock()
	_, err = s.StartCLI(ctx, id, CLIRequest{Action: "login", OperationID: operationID, Revision: rev, Token: credential.Token, ScionAccountSubject: credential.Subject})
	return err
}

// InvalidateScionBindings waits for any in-flight CLI login before clearing credentials.
func (s *Service) InvalidateScionBindings() error {
	return s.invalidateScionBindings(false)
}

// InvalidateScionAccountBindings clears bindings that use the rotated account credential.
func (s *Service) InvalidateScionAccountBindings() error {
	return s.invalidateScionBindings(true)
}

func (s *Service) invalidateScionBindings(accountOnly bool) error {
	s.scionWorkMu.Lock()
	defer s.scionWorkMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	defer s.scheduleConnectorWork()
	for _, e := range s.entries {
		if e.record.ScionAgent != "" && (!accountOnly || e.record.ScionRepository == "") {
			if err := s.invalidateScionLocked(e); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Service) invalidateScionLocked(e *entry) error {
	next := copyJSON(e.record)
	if err := os.RemoveAll(next.CLI.ConfigDir); err != nil {
		return err
	}
	for id, binding := range s.entries {
		if binding.record.ResourceID != next.InstallationID {
			continue
		}
		update := copyJSON(binding.record)
		if update.CLIApply == nil {
			update.CLIApply = &cliBinding{}
		}
		update.CLIApply.Pending = true
		update.LastErrorCode, update.LastError = "", ""
		if err := s.persistLocked(id, &update); err != nil {
			return err
		}
		binding.record = update
	}
	if op := next.CLI.Operation; op != nil {
		delete(s.cliTokens, op.SessionID)
	}
	next.CLI.Operation, next.CLI.Queued, next.CLI.Recovery = nil, nil, nil
	next.CLI.Ready = false
	next.AuthStatus = nil
	next.LastErrorCode, next.LastError = "", ""
	next.Revision++
	if err := s.persistLocked(next.InstallationID, &next); err != nil {
		return err
	}
	e.record = next
	return nil
}
