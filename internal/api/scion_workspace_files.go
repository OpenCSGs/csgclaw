package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/roomtask"
	"csgclaw/internal/taskcore"
	"csgclaw/internal/utils/filebrowse"
	"golang.org/x/sync/errgroup"
)

const (
	scionWorkspaceFileLimit = 128
	// read_file truncates at 256 KiB. Reserve space in the 4 MiB MCP
	// request for the envelope and commit metadata after JSON escaping.
	scionWorkspaceReadLimit = 256 << 10
	scionWorkspaceByteLimit = (4 << 20) - (4 << 10)
)

// Only the named files are submitted. Never run Git in an Agent-controlled
// checkout, walk a shared directory, or pass a room credential to a shell.
func readScionWorkspaceFiles(room apitypes.Room, issue scionIssue, in scionWorkInput) ([]map[string]string, error) {
	root := roomWorkspaceDir(room)
	if root == "" || len(in.WorkspaceFiles) == 0 || len(in.WorkspaceFiles) > scionWorkspaceFileLimit {
		return nil, fmt.Errorf("provide 1 to %d files in the room workspace", scionWorkspaceFileLimit)
	}
	if dir := in.WorkspaceSubdir; dir != "" && (dir != strings.TrimSpace(dir) || checkScionPlan([]roomtask.PlanItem{{ScionPath: dir}}, "") != nil) {
		return nil, errors.New("workspace_subdir must be a visible relative directory inside workspace_dir")
	}
	paths := slices.Clone(in.WorkspaceFiles)
	slices.Sort(paths)
	files := make([]map[string]string, 0, len(paths))
	remaining := int64(scionWorkspaceByteLimit)
	for i, name := range paths {
		if name == "" || name != strings.TrimSpace(name) || (i > 0 && paths[i-1] == name) {
			return nil, errors.New("provide distinct repository-relative paths in workspace_files")
		}
		if _, err := repositoryScionDeliveryPath(issue, name); err != nil {
			return nil, err
		}
		f, err := filebrowse.OpenFile(root, path.Join(in.WorkspaceSubdir, name))
		if err != nil {
			return nil, fmt.Errorf("cannot open %q as a regular workspace file without symlinks", name)
		}
		limit := min(remaining, int64(scionWorkspaceReadLimit))
		data, err := io.ReadAll(io.LimitReader(f, limit+1))
		f.Close()
		if err != nil || int64(len(data)) > limit || !utf8.Valid(data) || slices.Contains(data, byte(0)) {
			return nil, fmt.Errorf("cannot include %q: workspace_files requires UTF-8 text, at most 256 KiB per file and under 4 MiB total", name)
		}
		remaining -= int64(len(data))
		files = append(files, map[string]string{"path": name, "content": string(data)})
	}
	return files, nil
}

func scionWorkspaceDigest(files []map[string]string) (string, error) {
	raw, err := json.Marshal(files)
	if err != nil {
		return "", err
	}
	if len(raw) > scionWorkspaceByteLimit {
		return "", errors.New("encoded workspace_files exceed the Scion commit request limit")
	}
	return scionContentDigest(string(raw)), nil
}

func scionWorkspaceTrailer(digest string) string { return "CSGClaw-Files: " + digest }

// Pin one immutable snapshot to this claim, including across a lost commit
// response. A concurrent change on main must never be silently overwritten.
func publishScionWorkspaceFiles(ctx context.Context, c scionClient, room apitypes.Room, issue scionIssue, held *conversationLease, refs scionRefs, in scionWorkInput) error {
	files, err := readScionWorkspaceFiles(room, issue, in)
	if err != nil {
		return err
	}
	digest, err := scionWorkspaceDigest(files)
	if err != nil {
		return err
	}
	lease := &held.lease
	key := scionKey(room.ScionRepository+"/"+lease.Run, "files/"+digest, issue.Number)
	branch := "task/" + key[:28]
	if held.workspaceDigest == "" {
		if held.path != "" || lease.commit != "" || held.branch != "" {
			return errors.New("retry this delivery with its original inputs")
		}
		if refs.Default == "" || refs.tip(refs.Default) != in.Revision {
			return errors.New("inspect the latest default branch, reconcile changes and retest before delivering workspace_files with its full revision")
		}
	} else if held.workspaceDigest != digest || held.base != in.Revision {
		return errors.New("retry this publication with the original workspace_files contents and base revision")
	}
	if err := c.Call(ctx, "issue_claim_heartbeat", lease.args(), nil); err != nil {
		return err
	}
	if tip := refs.tip(branch); held.workspaceDigest != "" && lease.commit == "" && tip != "" && tip != in.Revision {
		if err := verifyScionPublication(ctx, c, tip, in.Revision, branch, scionPublicationTrailer(key)); err != nil {
			return err
		}
		lease.commit = tip
	}
	task := taskcore.Task{ScionBranch: branch, ScionBase: in.Revision, ScionCommit: lease.commit}
	if err := ensureScionBranch(ctx, c, task); err != nil {
		return err
	}
	held.workspaceDigest, held.base, held.branch = digest, in.Revision, branch
	if lease.commit == "" {
		message := fmt.Sprintf("Deliver Scion #%d\n\nRefs #%d\n\n%s\n%s", issue.Number, issue.Number, scionPublicationTrailer(key), scionWorkspaceTrailer(digest))
		args := map[string]any{
			"base": in.Revision, "branch": branch, "land": true, "fast_forward_only": true,
			"request_id": key, "files": files, "message": message,
		}
		var reply struct {
			Landed struct {
				Tip, Branch string
				Rebased     bool
			}
		}
		if err := c.Call(ctx, "commit", args, &reply); err != nil {
			return fmt.Errorf("inspect branch %s and retry with the original workspace_files: %w", branch, err)
		}
		if reply.Landed.Branch != branch || !scionRevision.MatchString(reply.Landed.Tip) || reply.Landed.Rebased || reply.Landed.Tip == in.Revision {
			return errors.New("Scion did not confirm the workspace commit")
		}
		lease.commit = reply.Landed.Tip
	}
	if lease.checkpointed {
		return nil
	}
	return verifyScionWorkspaceFiles(ctx, c, lease.commit, files)
}

func verifyScionWorkspaceFiles(ctx context.Context, c scionClient, revision string, files []map[string]string) error {
	group, readCtx := errgroup.WithContext(ctx)
	group.SetLimit(6)
	for _, file := range files {
		if readCtx.Err() != nil {
			break
		}
		group.Go(func() error {
			actual, err := scionRead(readCtx, c, revision, file["path"])
			if err != nil {
				return err
			}
			if actual != file["content"] {
				return fmt.Errorf("published Scion file %q differs from the submitted text", file["path"])
			}
			return nil
		})
	}
	if err := group.Wait(); err != nil {
		return err
	}
	return ctx.Err()
}
