package agents

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	skilllocal "csgclaw/internal/skill/local"
	skill "csgclaw/internal/skill/state"
)

func (s *Controller) ConnectorSkillsRoot(id string) (string, error) {
	selected, ok := s.Agent(id)
	if !ok {
		return "", fmt.Errorf("agent %q not found", id)
	}
	return s.agentSkillsRoot(id, selected.RuntimeKind)
}
func (s *Controller) PlanConnectorSkills(id, bundle, version string, previous []skill.ManagedSkill, enabled bool) (skill.SkillPlan, error) {
	// The plan reads the live skills tree to decide ownership. While a journal
	// is pending that tree is an interrupted workspace: a matching file there
	// gets marked unmanaged, and after recovery restores the older copy the
	// apply loop skips it, reporting success with the wrong skill in place.
	// Recover before planning; callers hold the agent's lifecycle lease.
	if err := s.recoverPendingSkillsTransaction(id); err != nil {
		return skill.SkillPlan{}, err
	}
	root, err := s.ConnectorSkillsRoot(id)
	if err != nil {
		return skill.SkillPlan{}, err
	}
	plan := skill.SkillPlan{Before: previous, Bundle: bundle, Enabled: enabled}
	owned := map[string]skill.ManagedSkill{}
	for _, item := range previous {
		owned[item.Name] = item
	}
	if !enabled {
		for _, item := range previous {
			digest, err := skill.DirectoryDigest(filepath.Join(root, item.Name))
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return plan, err
			}
			if !item.Managed || digest != item.Digest {
				item.Managed = false
				item.Digest = digest
				plan.After = append(plan.After, item)
			}
		}
		return plan, nil
	}
	entries, err := os.ReadDir(bundle)
	if err != nil {
		return plan, err
	}
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() {
			continue
		}
		if _, err := skilllocal.ResolveDir(bundle, name); err != nil {
			return plan, err
		}
		digest, err := skill.DirectoryDigest(filepath.Join(bundle, name))
		if err != nil {
			return plan, err
		}
		item := skill.ManagedSkill{Name: name, Version: version, Digest: digest, Managed: true}
		actual, err := skill.DirectoryDigest(filepath.Join(root, name))
		if err == nil {
			old, known := owned[name]
			if !known || !old.Managed {
				if actual != digest {
					return plan, fmt.Errorf("%w: %s", skill.ErrSkillConflict, name)
				}
				item.Managed = false
			} else if actual != old.Digest && actual != digest {
				return plan, fmt.Errorf("%w: %s", skill.ErrSkillConflict, name)
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return plan, err
		}
		plan.After = append(plan.After, item)
	}
	sort.Slice(plan.After, func(i, j int) bool { return plan.After[i].Name < plan.After[j].Name })
	return plan, nil
}
func (s *Controller) ApplyConnectorSkills(ctx context.Context, id string, plan skill.SkillPlan) error {
	return s.WithAgentLifecycle(ctx, id, func(ctx context.Context) error {
		if err := s.recoverPendingSkillsTransaction(id); err != nil {
			return err
		}
		root, err := s.ConnectorSkillsRoot(id)
		if err != nil {
			return err
		}
		// A persisted plan may predate a recovery that changed the workspace.
		// The loop below trusts unmanaged decisions and skips those skills, so
		// re-check them against the recovered tree; a mismatch means the plan
		// is stale and the caller must replan instead of keeping the wrong copy.
		// Only After is checked: replanning rebuilds After from the live tree, so
		// a conflict there is recoverable. Before carries digests from persisted
		// state that replanning never refreshes, and a user is free to edit their
		// own skills, so checking it would reject every future apply forever.
		for _, item := range plan.After {
			if item.Managed {
				continue
			}
			actual, err := skill.DirectoryDigest(filepath.Join(root, item.Name))
			if errors.Is(err, os.ErrNotExist) {
				// An enabled connector cannot run without every skill in its
				// bundle. The plan marked this copy unmanaged because it matched
				// at planning time; if it is gone now, replan against the live
				// tree instead of skipping it and reporting a false success.
				if plan.Enabled {
					return fmt.Errorf("%w: required skill %s is missing", skill.ErrStalePlan, item.Name)
				}
				continue
			}
			if err != nil {
				return err
			}
			if actual != item.Digest {
				return fmt.Errorf("%w: %s", skill.ErrSkillConflict, item.Name)
			}
		}
		if err := os.MkdirAll(root, 0755); err != nil {
			return err
		}
		before := map[string]skill.ManagedSkill{}
		after := map[string]skill.ManagedSkill{}
		for _, item := range plan.Before {
			before[item.Name] = item
		}
		for _, item := range plan.After {
			after[item.Name] = item
		}
		names := map[string]bool{}
		for n := range before {
			names[n] = true
		}
		for n := range after {
			names[n] = true
		}
		ordered := make([]string, 0, len(names))
		for n := range names {
			ordered = append(ordered, n)
		}
		sort.Strings(ordered)
		for _, name := range ordered {
			if err := ctx.Err(); err != nil {
				return err
			}
			normalized, err := skilllocal.NormalizeName(name)
			if err != nil || normalized != name {
				return ErrAgentSkillInvalid
			}
			old, had := before[name]
			next, keep := after[name]
			if (keep && !next.Managed) || (!keep && had && !old.Managed) {
				continue
			}
			target := filepath.Join(root, name)
			backup := filepath.Join(filepath.Dir(root), ".connector-backup-"+name)
			actual, err := skill.DirectoryDigest(target)
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			if keep && err == nil && actual == next.Digest {
				if err := os.RemoveAll(backup); err != nil {
					return err
				}
				continue
			}
			if err == nil && (!had || !old.Managed || actual != old.Digest) {
				return fmt.Errorf("%w: %s", skill.ErrSkillConflict, name)
			}
			if _, err := os.Lstat(backup); err == nil {
				digest, err := skill.DirectoryDigest(backup)
				if err != nil || !had || digest != old.Digest {
					return fmt.Errorf("%w: %s", skill.ErrSkillConflict, name)
				}
			} else if !errors.Is(err, os.ErrNotExist) {
				return err
			}
			if keep {
				source := filepath.Join(plan.Bundle, name)
				digest, err := skill.DirectoryDigest(source)
				if err != nil {
					return err
				}
				if digest != next.Digest {
					return fmt.Errorf("skill source changed: %s", name)
				}
				stage, err := os.MkdirTemp(filepath.Dir(root), ".connector-stage-")
				if err != nil {
					return err
				}
				copyErr := copyWorkspaceFS(os.DirFS(plan.Bundle), name, stage, "skill", true)
				if copyErr != nil {
					_ = os.RemoveAll(stage)
					return copyErr
				}
				if actual != "" {
					if err := os.Rename(target, backup); err != nil {
						_ = os.RemoveAll(stage)
						return err
					}
				}
				if err := os.Rename(stage, target); err != nil {
					_ = os.RemoveAll(stage)
					return err
				}
			} else if actual != "" {
				if err := os.Rename(target, backup); err != nil {
					return err
				}
			}
			if err := os.RemoveAll(backup); err != nil {
				return err
			}
		}
		return nil
	})
}
