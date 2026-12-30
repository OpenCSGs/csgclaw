// Package publication verifies remote branch references independently of
// editing leases, workspace layout and the review lifecycle.
package publication

import (
	"context"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"
)

// RepositoryKey matches the CLI's canonical personal repository name to the
// shorter owner/repo path used by room bindings and web URLs.
func RepositoryKey(name string) string { return strings.TrimPrefix(name, "user/") }

type Client interface {
	Call(context.Context, string, map[string]any, any) error
}
type Refs struct {
	Default  string `json:"default_branch"`
	Branches []struct {
		Name   string `json:"name"`
		Commit string `json:"changeset"`
	} `json:"branches"`
}

func (r Refs) Tip(name string) string {
	for _, b := range r.Branches {
		if b.Name == name {
			return b.Commit
		}
	}
	return ""
}
func Read(ctx context.Context, c Client) (Refs, error) {
	var refs Refs
	err := c.Call(ctx, "ref_list", map[string]any{"kind": "branches"}, &refs)
	return refs, err
}

var Revision = regexp.MustCompile("^[0-9a-f]{40,128}$")
var Branch = regexp.MustCompile("^[a-zA-Z0-9_][a-zA-Z0-9_./-]*$")

type Version struct {
	Branch string `json:"branch"`
	Head   string `json:"revision"`
	Target string `json:"target"`
}

func (v Version) Validate(r Refs) error {
	if !Branch.MatchString(v.Branch) || strings.Contains(v.Branch, "..") || path.Clean(v.Branch) != v.Branch || strings.HasSuffix(v.Branch, ".") ||
		v.Branch == r.Default || v.Branch == v.Target || r.Default == "" || !Revision.MatchString(r.Tip(v.Target)) {
		return errors.New("choose a task branch distinct from the repository default and the review target")
	}
	return nil
}
func (v Version) Published(r Refs) error {
	if err := v.Validate(r); err != nil {
		return err
	}
	if !Revision.MatchString(v.Head) || r.Tip(v.Branch) != v.Head {
		return fmt.Errorf("verify the published head of branch %q", v.Branch)
	}
	return nil
}
func (v Version) Prepare(ctx context.Context, c Client, r Refs) error {
	if err := v.Validate(r); err != nil {
		return err
	}
	if !Revision.MatchString(v.Head) {
		return errors.New("pin a full starting revision")
	}
	if r.Tip(v.Branch) != "" {
		return v.Published(r)
	}
	var created struct{ Name, Changeset string }
	if err := c.Call(ctx, "branch_create", map[string]any{"name": v.Branch, "revision": v.Head}, &created); err != nil {
		return err
	}
	if created.Name != v.Branch || created.Changeset != v.Head {
		return errors.New("Scion did not confirm the task branch")
	}
	return nil
}
func VerifyBase(ctx context.Context, c Client, targetRevision, deliveryRevision string) error {
	if !Revision.MatchString(targetRevision) || !Revision.MatchString(deliveryRevision) {
		return errors.New("verify the full target and delivery revisions before opening a review")
	}
	var ancestry struct{ Bases []string }
	if err := c.Call(ctx, "merge_base", map[string]any{"a": targetRevision, "b": deliveryRevision}, &ancestry); err != nil {
		return err
	}
	if len(ancestry.Bases) != 1 || ancestry.Bases[0] != targetRevision {
		return fmt.Errorf("delivery revision %s does not include the latest target revision %s. Reconcile and retest before review", deliveryRevision, targetRevision)
	}
	return nil
}
