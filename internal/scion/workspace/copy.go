package workspace

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"csgclaw/internal/scion/publication"
)

type Status struct {
	Ref        string   `json:"ref"`
	Base       string   `json:"base"`
	Pending    string   `json:"pending,omitempty"`
	Ahead      int      `json:"ahead"`
	Detached   bool     `json:"detached"`
	Added      []string `json:"added"`
	Modified   []string `json:"modified"`
	Deleted    []string `json:"deleted"`
	Conflicted []string `json:"conflicted"`
}

func (s Status) Dirty() bool {
	return len(s.Added)+len(s.Modified)+len(s.Deleted)+len(s.Conflicted) > 0
}
func (s Status) Head() string { return cmp.Or(s.Pending, s.Base) }

type Copy struct {
	CLI               CLI
	Directory, Branch string
	// Detached pins a verification copy. It may never commit or publish.
	Detached string
}
type Request struct {
	Operation, Base, Message, Expected, RequestID string
	Paths                                         []string
}
type Result struct {
	Status
	Directory string `json:"directory"`
	Diff      string `json:"diff,omitempty"`
	Published string `json:"published,omitempty"`
}

func (w Copy) inspect(ctx context.Context) (Status, error) {
	var s Status
	for _, dir := range []string{w.Directory, filepath.Join(w.Directory, ".scion")} {
		if fi, err := os.Lstat(dir); err != nil || !fi.IsDir() {
			return s, errors.New("expected an isolated Scion working copy. Preserve existing files and check the workspace path")
		}
	}
	var remote struct{ Endpoint, Repo string }
	if err := w.CLI.run(ctx, w.Directory, false, &remote, "remote", "-v"); err != nil {
		return s, err
	}
	if remote.Endpoint != w.CLI.Endpoint || publication.RepositoryKey(remote.Repo) != publication.RepositoryKey(w.CLI.Repository) {
		return s, errors.New("workspace remote changed")
	}
	if err := w.CLI.run(ctx, w.Directory, false, &s, "status"); err != nil {
		return s, err
	}
	if s.Base == "" || (s.Ahead > 0) != (s.Pending != "") {
		return s, errors.New("inconsistent Scion working copy")
	}
	return s, nil
}

func (w Copy) Run(ctx context.Context, r Request) (Result, error) {
	result := Result{Directory: w.Directory}
	_, err := os.Lstat(w.Directory)
	if errors.Is(err, os.ErrNotExist) && r.Operation == "prepare" {
		if r.Base == "" || w.Branch == "" {
			return result, errors.New("a branch and a pinned base are required")
		}
		if err := w.CLI.run(ctx, "", true, nil, "clone", w.CLI.Endpoint+"/"+w.CLI.Repository, w.Directory, "--ref", w.Branch, "--base", r.Base); err != nil {
			return result, err
		}
	}
	s, err := w.inspect(ctx)
	if err != nil {
		return result, err
	}
	run := func(args ...string) error { return w.CLI.run(ctx, w.Directory, true, nil, args...) }
	if w.Detached != "" {
		if r.Operation == "prepare" && !s.Detached && s.Ref == w.Branch && s.Base == w.Detached && !s.Dirty() && s.Ahead == 0 {
			if err := run("switch", "--detach", w.Detached); err != nil {
				return result, err
			}
			s, err = w.inspect(ctx)
			if err != nil {
				return result, err
			}
		}
		if !s.Detached || s.Base != w.Detached || r.Operation == "prepare" && s.Dirty() || s.Ahead != 0 {
			return result, errors.New("verification copy differs from the requested revision. Preserve local files and restore a clean copy before testing")
		}
		if r.Operation != "prepare" && r.Operation != "status" && r.Operation != "diff" {
			return result, errors.New("detached verification copies are read-only")
		}
	} else if s.Detached || s.Ref != w.Branch || s.Ref == "" {
		return result, errors.New("working copy branch changed. Inspect the existing directory")
	}
	result.Status = s
	if r.Operation == "prepare" && s.Base != r.Base {
		return result, errors.New("existing copy has a different base. Inspect status and sync the task branch when ready")
	}
	switch r.Operation {
	case "status", "prepare":
		return result, nil
	case "diff":
		err = w.CLI.run(ctx, w.Directory, true, &result.Diff, "diff")
		return result, err
	case "commit":
		if strings.TrimSpace(r.Message) == "" || len(r.Paths) == 0 || len(s.Conflicted) > 0 {
			return result, errors.New("specify a commit message and changed files after resolving conflicts")
		}
		for _, p := range r.Paths {
			if !fs.ValidPath(p) || p == "." || strings.Contains(p, "\\") || (!slices.Contains(s.Modified, p) && !slices.Contains(s.Added, p) && !slices.Contains(s.Deleted, p)) {
				return result, fmt.Errorf("select an exact changed path from status: %q", p)
			}
		}
		err = run(append([]string{"commit", "--author", w.CLI.Author, "-m", r.Message, "--"}, r.Paths...)...)
	case "sync":
		if s.Dirty() {
			return result, errors.New("preserve local changes before syncing")
		}
		err = run("sync")
	case "publish":
		if r.Expected == "" || r.Expected != s.Head() || r.RequestID == "" || len(s.Conflicted) > 0 {
			return result, errors.New("verify the full local head from status before publishing")
		}
		if s.Ahead > 0 {
			err = run("land", "--fast-forward-only", "--request-id", r.RequestID)
		}
	default:
		return result, errors.New("unsupported workspace operation")
	}
	if err != nil {
		return result, err
	}
	result.Status, err = w.inspect(ctx)
	if err == nil && r.Operation == "publish" && (result.Base != r.Expected || result.Ahead != 0) {
		err = errors.New("publication unconfirmed. Inspect the task branch and status")
	}
	return result, err
}
