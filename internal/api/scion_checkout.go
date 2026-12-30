package api

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/scion/publication"
	"csgclaw/internal/scion/review"
	"csgclaw/internal/scion/workspace"
)

// Independent clones and tests must not block room claims or their heartbeats.
// Copy operations always take the filesystem lock, including linked work.
func independentScionCopy(in scionWorkInput) bool {
	switch in.Operation {
	case "prepare", "status", "diff", "commit", "sync", "publish":
		return in.Number == 0 || in.Detached
	}
	return false
}

func checkoutDirectory(root, repository, actor, branch, detached string) (string, error) {
	if !filepath.IsAbs(root) {
		return "", errors.New("configure a local workspace directory before preparing a copy")
	}
	dir := filepath.Join(root, "scion-workspaces")
	if err := os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
		return "", err
	}
	if fi, err := os.Lstat(dir); err != nil || !fi.IsDir() {
		return "", errors.New("use a real workspace directory without symlinks")
	}
	key := branch
	if detached != "" {
		key = "verification:" + detached
	}
	return filepath.Join(dir, scionKey(repository, actor+"\x00"+key, 0)), nil
}

func (h *Handler) scionCheckout(ctx context.Context, c scionClient, room apitypes.Room, actor string, in scionWorkInput, held *conversationLease) (any, error) {
	grant, ok := c.(scionAgentSession)
	if !ok || h.apps == nil || grant.identity.Token == "" || grant.identity.Revoked ||
		scionIdentityRepoKey(grant.identity.Repository) != scionIdentityRepoKey(room.ScionRepository) ||
		(grant.readOnly && !in.Detached) {
		return nil, errors.New("a delegated Scion identity for this repository is required")
	}
	if in.Number > 0 && !in.Detached && held == nil {
		return nil, errors.New("select your active issue claim or omit number for independent work")
	}
	refs, err := scionBranches(ctx, c)
	if err != nil {
		return nil, err
	}
	branch, target, base, detached := in.Branch, cmp.Or(in.Target, refs.Default), "", ""
	if in.Detached {
		if !scionRevision.MatchString(in.Revision) {
			return nil, errors.New("use the full review head for a detached copy")
		}
		if in.ReviewNumber > 0 {
			current, err := review.Get(ctx, c, room.ScionRepository, in.ReviewNumber)
			if err != nil {
				return nil, err
			}
			if current.Head != in.Revision || in.ReviewRevision > 0 && in.ReviewRevision != current.Revision {
				return nil, errors.New("the review advanced before checkout")
			}
		}
		branch, base, detached = refs.Default, in.Revision, in.Revision
	} else {
		if held != nil {
			target, base = held.target, held.targetRevision
			pinned := cmp.Or(held.branch, held.checkoutBranch)
			if branch != "" && pinned != "" && branch != pinned {
				return nil, errors.New("use the task branch of the current claim")
			}
			branch = cmp.Or(pinned, branch, "task/"+scionKey(room.ID, actor, in.Number)[:28])
			if held.branch != "" {
				base = cmp.Or(held.lease.commit, held.base, base)
			}
		}
		version := publication.Version{Branch: branch, Target: target}
		if err := version.Validate(refs); err != nil {
			return nil, err
		}
		if tip := refs.Tip(branch); tip != "" {
			base = tip
		} else if held == nil {
			base = refs.Tip(target)
		}
		if in.Operation == "prepare" && in.Revision != "" && base != in.Revision {
			return nil, errors.New("the requested starting revision moved. Inspect the branch")
		}
		if in.Operation == "prepare" && held != nil && held.review > 0 && base != held.base && base != held.lease.commit && base != held.published {
			return nil, errors.New("review branch changed. Inspect its current head")
		}
	}
	dir, err := checkoutDirectory(roomWorkspaceDir(room), room.ScionRepository, actor, branch, detached)
	if err != nil {
		return nil, err
	}
	lock := &h.scionRooms.copies[sha256.Sum256([]byte(dir))[0]]
	lock.Lock()
	defer lock.Unlock()
	exe, err := h.apps.ScionWorkerCLI(ctx)
	if err != nil {
		return nil, errors.New("managed Scion CLI unavailable. Preserve local changes or use workspace_files for an issue")
	}
	if in.Operation == "commit" {
		for _, name := range in.Paths {
			if p, err := repositoryScionDeliveryPath(scionIssue{}, name); err != nil || p != name {
				return nil, errors.New("commit exact visible file paths from status")
			}
		}
	}
	if held != nil && (in.Operation == "prepare" || in.Operation == "publish") {
		if err := c.Call(ctx, "issue_claim_heartbeat", held.lease.args(), nil); err != nil {
			return nil, err
		}
	}
	if in.Operation == "prepare" && !in.Detached {
		v := publication.Version{Branch: branch, Target: target, Head: base}
		if err := v.Prepare(ctx, c, refs); err != nil {
			return nil, err
		}
		if held != nil {
			held.checkoutBranch = branch
		}
	}
	if in.Operation == "publish" && (!scionRevision.MatchString(in.Revision) || refs.Tip(branch) == "") {
		return nil, errors.New("verify the task branch and local pending revision before publishing")
	}
	author := strings.NewReplacer("\n", " ", "\r", " ", "<", "", ">", "").Replace(grant.identity.AgentID)
	copy := workspace.Copy{Directory: dir, Branch: branch, Detached: detached, CLI: workspace.CLI{
		Executable: exe, Endpoint: scionOrigin, Repository: room.ScionRepository, Token: grant.identity.Token, Author: author + " <agent@csgclaw.local>",
	}}
	result, err := copy.Run(ctx, workspace.Request{Operation: in.Operation, Base: base, Expected: in.Revision, Message: in.Title, Paths: in.Paths,
		RequestID: scionKey(room.ScionRepository, branch+"/"+in.Revision, 0)})
	if err != nil {
		return nil, err
	}
	if in.Operation == "publish" {
		current, err := scionBranches(ctx, c)
		if err != nil {
			return nil, fmt.Errorf("publication needs remote confirmation: %w", err)
		}
		v := publication.Version{Branch: branch, Target: target, Head: in.Revision}
		if err := v.Published(current); err != nil {
			return nil, err
		}
		result.Published = v.Head
		if held != nil {
			held.published = v.Head
		}
	}
	return result, nil
}
