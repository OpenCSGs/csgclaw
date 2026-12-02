package apps

import (
	"context"
	"path/filepath"
	"time"
)

// AuthorizeScionBinding gives each Agent its own CLI resource and credential
// directory while reusing the existing installation and projection lifecycle.
func (s *Service) AuthorizeScionBinding(ctx context.Context, agentID, parentID, repository, token, operationID string) (Installation, error) {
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
	binding, err := s.bindCLI(ctx, agentID, id)
	if err != nil {
		return Installation{}, err
	}
	_, err = s.StartCLI(ctx, id, CLIRequest{Action: "login", OperationID: operationID, Revision: resource.Revision, Token: token, ScionRepository: repository})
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
	Token   string `json:"token"`
	ID      string `json:"id"`
	Subject string `json:"subject"`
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
	next := e.record
	next.ScionAccount = copyJSON(credential)
	if err := s.persistLocked(id, &next); err != nil {
		return err
	}
	e.record = next
	return nil
}
