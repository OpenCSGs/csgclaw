package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/roomtask"
	"csgclaw/internal/taskcore"
	"csgclaw/internal/utils/filebrowse"
	"github.com/zeebo/blake3"
	"golang.org/x/sync/errgroup"
)

const (
	scionWorkspaceFileLimit  = 128
	scionWorkspaceFileBytes  = 100 << 20
	scionWorkspaceTotalBytes = 256 << 20
	scionWorkspaceChunkBytes = 1 << 20

	// MCP read_file truncates at 256 KiB. Reserve space for the envelope
	// and commit metadata in its 4 MiB JSON request.
	scionTextFileBytes    = 256 << 10
	scionTextRequestBytes = (4 << 20) - (4 << 10)
)

type scionWorkspaceSnapshot struct {
	digest  string
	text    []map[string]string
	blobs   []scionWorkspaceBlob
	staging *os.File
}

func (s *scionWorkspaceSnapshot) close() {
	if s.staging != nil {
		s.staging.Close()
		os.Remove(s.staging.Name())
		s.staging = nil
	}
}

type scionWorkspaceBlob struct {
	path string
	data io.ReaderAt
	size int64
	hash [32]byte
}

// Scion v1 ObjectId uses algorithm 1 (BLAKE3) and kind 1 (blob).
func (b scionWorkspaceBlob) wireID() string { return "\x01\x01" + string(b.hash[:]) }
func (b scionWorkspaceBlob) textID() string { return fmt.Sprintf("b1%x", b.hash) }

// Only the named files are submitted. Never run Git in an Agent-controlled
// checkout, walk a shared directory, or pass a room credential to a shell.
func readScionWorkspaceFiles(room apitypes.Room, issue scionIssue, in scionWorkInput) (*scionWorkspaceSnapshot, error) {
	root := roomWorkspaceDir(room)
	if root == "" || len(in.WorkspaceFiles) == 0 || len(in.WorkspaceFiles) > scionWorkspaceFileLimit {
		return nil, fmt.Errorf("provide 1 to %d files in the room workspace", scionWorkspaceFileLimit)
	}
	if dir := in.WorkspaceSubdir; dir != "" && (dir != strings.TrimSpace(dir) || checkScionPlan([]roomtask.PlanItem{{ScionPath: dir}}, "") != nil) {
		return nil, errors.New("workspace_subdir must be a visible relative directory inside workspace_dir")
	}
	paths := slices.Clone(in.WorkspaceFiles)
	slices.Sort(paths)
	snapshot := &scionWorkspaceSnapshot{}
	if err := snapshot.capture(root, in.WorkspaceSubdir, paths, issue); err != nil {
		snapshot.close()
		return nil, err
	}
	return snapshot, nil
}

func (s *scionWorkspaceSnapshot) capture(root, subdir string, paths []string, issue scionIssue) error {
	var total int64
	text := make([]map[string]string, 0, len(paths))
	for i, name := range paths {
		if name == "" || !utf8.ValidString(name) || name != strings.TrimSpace(name) || (i > 0 && paths[i-1] == name) {
			return errors.New("provide distinct repository-relative paths in workspace_files")
		}
		if _, err := repositoryScionDeliveryPath(issue, name); err != nil {
			return err
		}
		f, err := filebrowse.OpenFile(root, path.Join(subdir, name))
		if err != nil {
			return fmt.Errorf("cannot open %q as a regular workspace file without symlinks", name)
		}
		blob, small, err := s.captureFile(f, name, total)
		f.Close()
		if err != nil {
			return err
		}
		total += blob.size
		s.blobs = append(s.blobs, blob)
		if text != nil && small != nil && utf8.Valid(small) && !bytes.ContainsRune(small, 0) {
			text = append(text, map[string]string{"path": name, "content": string(small)})
		} else {
			text = nil
		}
	}

	// Preserve the original text digest for retries. If JSON escaping
	// exceeds the MCP limit, send the entire batch as one native changeset.
	if text != nil {
		raw, err := json.Marshal(text)
		if err != nil {
			return err
		}
		if len(raw) <= scionTextRequestBytes {
			s.text, s.blobs, s.digest = text, nil, scionContentDigest(string(raw))
			return nil
		}
	}
	manifest := make([]map[string]string, len(s.blobs))
	for i, file := range s.blobs {
		manifest[i] = map[string]string{"path": file.path, "blob": file.textID()}
	}
	raw, err := json.Marshal(manifest)
	if err != nil {
		return err
	}
	s.digest = scionContentDigest(string(raw))
	return nil
}

// Keep at most one small MCP payload in memory. Spill large files into a
// private snapshot so later workspace edits cannot change the bytes sent.
func (s *scionWorkspaceSnapshot) captureFile(f *os.File, name string, total int64) (scionWorkspaceBlob, []byte, error) {
	blob := scionWorkspaceBlob{path: name}
	readErr := fmt.Errorf("cannot read a stable copy of workspace file %q", name)
	info, err := f.Stat()
	if err != nil || info.Size() < 0 {
		return blob, nil, readErr
	}
	blob.size = info.Size()
	if blob.size > scionWorkspaceFileBytes {
		return blob, nil, fmt.Errorf("cannot include %q: workspace_files allows at most 100 MiB per file", name)
	}
	if total+blob.size > scionWorkspaceTotalBytes {
		return blob, nil, fmt.Errorf("cannot include %q: workspace_files allows at most 256 MiB total", name)
	}
	src := io.LimitReader(f, blob.size+1)
	if blob.size <= scionTextFileBytes && total+blob.size <= scionTextRequestBytes {
		data, err := io.ReadAll(src)
		if err != nil || int64(len(data)) != blob.size {
			return blob, nil, readErr
		}
		blob.hash, blob.data = blake3.Sum256(data), bytes.NewReader(data)
		return blob, data, nil
	}
	if s.staging == nil {
		s.staging, err = os.CreateTemp("", "csgclaw-scion-*")
		if err != nil {
			return blob, nil, errors.New("cannot create a temporary Scion snapshot")
		}
	}
	offset, err := s.staging.Seek(0, io.SeekCurrent)
	if err != nil {
		return blob, nil, readErr
	}
	hash := blake3.New()
	n, err := io.Copy(io.MultiWriter(s.staging, hash), src)
	if err != nil || n != blob.size {
		return blob, nil, readErr
	}
	hash.Sum(blob.hash[:0])
	blob.data = io.NewSectionReader(s.staging, offset, n)
	return blob, nil, nil
}

func scionWorkspaceTrailer(digest string) string { return "CSGClaw-Files: " + digest }

// Pin one immutable snapshot to this claim, including across a lost commit
// response. A concurrent change on main must never be silently overwritten.
func (h *Handler) publishScionWorkspaceFiles(ctx context.Context, c scionClient, room apitypes.Room, issue scionIssue, held *conversationLease, refs scionRefs, in scionWorkInput) error {
	files, err := readScionWorkspaceFiles(room, issue, in)
	if err != nil {
		return err
	}
	defer files.close()
	digest := files.digest
	lease := &held.lease
	key := scionKey(room.ScionRepository+"/"+lease.Run, "files/"+digest, issue.Number)
	branch := "task/" + key[:28]
	if held.review > 0 && held.branch != "" {
		branch = held.branch
	}
	if held.workspaceDigest == "" {
		if held.path != "" || lease.commit != "" || held.branch != "" && held.review == 0 {
			return errors.New("retry this delivery with its original inputs")
		}
		if held.target == "" || held.targetRevision == "" || refs.tip(held.target) != held.targetRevision {
			return fmt.Errorf("target branch %q changed since claim. Inspect its latest full revision, reconcile changes and retest before delivering workspace_files", held.target)
		}
		if held.review > 0 {
			if held.base == "" || in.Revision != held.base {
				return fmt.Errorf("resumed review branch %q moved. Use its full source_revision returned by claim", branch)
			}
			if err := verifyResumedScionBranch(refs, branch, held.target, held.base, lease.commit); err != nil {
				return err
			}
		} else if in.Revision != held.targetRevision {
			return fmt.Errorf("workspace_files base does not match target_revision %s returned by claim", held.targetRevision)
		}
	} else if held.workspaceDigest != digest || held.base != in.Revision {
		return errors.New("retry this publication with the original workspace_files contents and base revision")
	}
	if err := c.Call(ctx, "issue_claim_heartbeat", lease.args(), nil); err != nil {
		return err
	}
	if tip := refs.tip(branch); held.workspaceDigest != "" && lease.commit == "" && tip != "" && tip != in.Revision {
		if len(files.blobs) > 0 && tip != held.workspaceChangeset {
			return errors.New("unexpected Scion changeset on the task branch")
		}
		if err := verifyScionPublication(ctx, c, tip, in.Revision, branch, scionPublicationTrailer(key)); err != nil {
			return err
		}
		lease.commit = tip
	}
	task := taskcore.Task{ScionBranch: branch, ScionBase: in.Revision, ScionCommit: lease.commit}
	if held.review > 0 {
		if err := verifyResumedScionBranch(refs, branch, held.target, held.base, lease.commit); err != nil {
			return err
		}
	} else if err := ensureScionBranch(ctx, c, task); err != nil {
		return err
	}
	held.workspaceDigest, held.base, held.branch = digest, in.Revision, branch
	if lease.commit == "" {
		latest, err := scionBranches(ctx, c)
		if err != nil {
			return err
		}
		if latest.tip(held.target) != held.targetRevision {
			return fmt.Errorf("target branch %q advanced before publication. Reconcile its latest revision and retest", held.target)
		}
		if held.review > 0 {
			if err := verifyResumedScionBranch(latest, branch, held.target, held.base, lease.commit); err != nil {
				return err
			}
		}
		message := fmt.Sprintf("Deliver Scion #%d\n\nRefs #%d\n\n%s\n%s", issue.Number, issue.Number, scionPublicationTrailer(key), scionWorkspaceTrailer(digest))
		lease.commit, err = h.commitScionWorkspace(ctx, c, room.ScionRepository, held, key, message, files)
		if err != nil {
			return err
		}
	}
	if lease.checkpointed {
		return nil
	}
	return verifyScionWorkspaceFiles(ctx, c, lease.commit, files)
}

type scionWorkspaceLand struct {
	Tip, Branch string
	Rebased     bool
}

func (h *Handler) commitScionWorkspace(ctx context.Context, c scionClient, repo string, held *conversationLease, key, message string, files *scionWorkspaceSnapshot) (string, error) {
	branch := held.branch
	var err error
	var landed scionWorkspaceLand
	if len(files.blobs) > 0 {
		// A changeset is immutable but unpublished. Retry an uncertain land
		// with exactly the same changeset, branch and idempotency key.
		if held.workspaceChangeset == "" {
			held.workspaceChangeset, err = h.createScionWorkspaceChangeset(ctx, c, repo, held, message, files.blobs)
			if err != nil {
				return "", err
			}
		}
		err = c.Call(ctx, "land", map[string]any{
			"changeset": held.workspaceChangeset, "branch": branch, "fast_forward_only": true, "request_id": key,
		}, &landed)
	} else {
		var reply struct{ Landed scionWorkspaceLand }
		err = c.Call(ctx, "commit", map[string]any{
			"base": held.base, "branch": branch, "land": true, "fast_forward_only": true,
			"request_id": key, "files": files.text, "message": message,
		}, &reply)
		landed = reply.Landed
	}
	if err != nil {
		return "", fmt.Errorf("inspect branch %s and retry with the original workspace_files: %w", branch, err)
	}
	if landed.Branch != branch || !scionRevision.MatchString(landed.Tip) || landed.Rebased || landed.Tip == held.base ||
		held.workspaceChangeset != "" && landed.Tip != held.workspaceChangeset {
		return "", errors.New("Scion did not confirm the workspace commit")
	}
	return landed.Tip, nil
}

func verifyScionWorkspaceFiles(ctx context.Context, c scionClient, revision string, files *scionWorkspaceSnapshot) error {
	group, readCtx := errgroup.WithContext(ctx)
	group.SetLimit(6)
	// read_file is lossy for binary content. Check every entry in the mixed
	// batch against its immutable object ID, with one request per directory.
	dirs := make(map[string][]scionWorkspaceBlob)
	for _, file := range files.blobs {
		dir, _ := path.Split(file.path)
		dir = strings.TrimSuffix(dir, "/")
		dirs[dir] = append(dirs[dir], file)
	}
	for dir, blobs := range dirs {
		if readCtx.Err() != nil {
			break
		}
		group.Go(func() error {
			return verifyScionWorkspaceDirectory(readCtx, c, revision, dir, blobs)
		})
	}
	for _, file := range files.text {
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

func verifyScionWorkspaceDirectory(ctx context.Context, c scionClient, revision, dir string, blobs []scionWorkspaceBlob) error {
	type entry struct {
		Name, Kind, ID string
		Size           *int64
	}
	var listing struct {
		Revision, Path string
		Entries        []entry
	}
	if err := c.Call(ctx, "list_dir", map[string]any{"revision": revision, "path": dir}, &listing); err != nil {
		return err
	}
	if listing.Revision != revision || listing.Path != dir {
		return errors.New("unexpected Scion directory or revision")
	}
	byName := make(map[string]entry, len(listing.Entries))
	for _, e := range listing.Entries {
		byName[e.Name] = e
	}
	for _, file := range blobs {
		e := byName[path.Base(file.path)]
		if e.Kind != "file" || e.Size == nil || *e.Size != file.size || e.ID != file.textID() {
			return fmt.Errorf("published Scion file %q is missing or differs from the submitted bytes", file.path)
		}
	}
	return nil
}
