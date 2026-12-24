package agents

import (
	"cmp"
	"context"
	"csgclaw/internal/agentengine/contract"
	"csgclaw/internal/agentengine/registry"
	"csgclaw/internal/auth"
	"csgclaw/internal/driveworkspace"
	"csgclaw/internal/resourcequery"
	skilllocal "csgclaw/internal/skill/local"
	skill "csgclaw/internal/skill/state"
	"errors"
	"os"
	"sync"
)

func (s *WorkspaceService) SkillSummaries(ctx context.Context, agentID string) ([]contract.SkillSummary, error) {
	layout, err := s.AgentLayout(agentID)
	if err != nil {
		return nil, err
	}
	items, err := skilllocal.ListSummaries(ctx, layout.SkillsRoot)
	if err != nil {
		if ctx != nil && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("Agent skill metadata is unavailable")
	}
	agent, ok := s.agentSnapshot(agentID)
	if !ok {
		return nil, errors.New("agent not found")
	}
	return workspaceSkillSummaries(ctx, layout.SkillsRoot, agent, items)
}

// SkillAnomalies reports the Agent skills whose metadata cannot be read. It
// uses the lean metadata reader that skips the install manifest and
// origin/version recognition, so overview lists never pay for full skill
// summaries and never see zero-valued enabled/source/version fields.
func (s *WorkspaceService) SkillAnomalies(ctx context.Context, agentID string) ([]contract.SkillAnomaly, error) {
	layout, err := s.AgentLayout(agentID)
	if err != nil {
		return nil, err
	}
	items, err := skilllocal.ListAnomalies(ctx, layout.SkillsRoot)
	if err != nil {
		if ctx != nil && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("Agent skill metadata is unavailable")
	}
	out := make([]contract.SkillAnomaly, 0, len(items))
	for _, item := range items {
		if item.Error == "" {
			continue
		}
		out = append(out, contract.SkillAnomaly{ID: cmp.Or(item.ID, item.Name), Name: item.Name, Error: item.Error})
	}
	return out, nil
}

func (s *WorkspaceService) SkillSummariesPage(ctx context.Context, agentID string, q resourcequery.Query) ([]contract.SkillSummary, *resourcequery.Metadata, error) {
	layout, err := s.AgentLayout(agentID)
	if err != nil {
		return nil, nil, err
	}
	agent, ok := s.agentSnapshot(agentID)
	if !ok {
		return nil, nil, errors.New("agent not found")
	}
	items, meta, err := skilllocal.ListSummariesPage(ctx, layout.SkillsRoot, q, func(name string) bool { return skill.Enabled(agent.SkillStates, name) })
	if err != nil {
		return nil, nil, err
	}
	out, err := workspaceSkillSummaries(ctx, layout.SkillsRoot, agent, items)
	if err != nil {
		return nil, nil, err
	}
	return out, &meta, nil
}

// WorkspaceService owns layout lookup, read-only browsing/export and logs.
// It does not expose Agent lifecycle or conversation execution operations.
type WorkspaceService struct {
	// Agent ID to the journal directory discovered at boot. Cleared only after
	// successful recovery under the Agent lifecycle lock.
	blockedSkillRecovery sync.Map
	driveMounts          driveworkspace.Manager
	*Repository
	models     *ModelConfiguration
	registry   *registry.Registry
	agentsRoot string
}

func (s *Controller) Workspace() *WorkspaceService {
	if s == nil {
		return nil
	}
	s.bindResources()
	return &s.WorkspaceService
}

func (s *Controller) bindResources() {
	s.resourcesOnce.Do(func() {
		if s.runtimeRegistry == nil {
			s.runtimeRegistry = &registry.Registry{}
		}
		s.ModelConfiguration.Repository = &s.Repository
		s.ModelConfiguration.onMetadataChange = s.applyModelMetadataChanges
		s.WorkspaceService.Repository = &s.Repository
		s.WorkspaceService.models = &s.ModelConfiguration
		s.WorkspaceService.registry = s.runtimeRegistry
	})
}

func (s *WorkspaceService) ChangeAccount(ctx context.Context, next auth.Account, commit func() error) error {
	return s.driveMounts.ChangeAccount(ctx, next, commit)
}

func (s *WorkspaceService) StartDrivePage(ctx context.Context) {
	s.driveMounts.StartPage(ctx)
}

func (s *WorkspaceService) DriveFilesRoot(ctx context.Context, session driveworkspace.Session, resource string, requireMount bool) (*os.Root, error) {
	return s.driveMounts.FilesRoot(ctx, session, resource, requireMount)
}

func (s *WorkspaceService) RefreshDriveUpload(ctx context.Context, session driveworkspace.Session, target string) {
	s.driveMounts.RefreshUpload(ctx, session, target)
}
