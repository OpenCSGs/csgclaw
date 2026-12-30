// Package review describes a Scion review independently of the room and transport.
package review

import (
	"errors"
	"fmt"
)

type Revision struct {
	Revision int    `json:"revision"`
	Head     string `json:"head"`
}

type Snapshot struct {
	SourceBranch         string         `json:"source_branch,omitempty"`
	SourceRepo           string         `json:"source_repo,omitempty"`
	Revisions            []Revision     `json:"revisions,omitempty"`
	Number               int            `json:"number"`
	State                string         `json:"state"`
	Revision             int            `json:"revision,omitempty"`
	Head                 string         `json:"head"`
	Target               string         `json:"target"`
	Landed               string         `json:"landed,omitempty"`
	URL                  string         `json:"url"`
	Checks               string         `json:"checks_state,omitempty"`
	Readiness            map[string]any `json:"readiness,omitempty"`
	Queued               bool           `json:"queued,omitempty"`
	UpdateState          string         `json:"update_state,omitempty"`
	Draft                bool           `json:"draft,omitempty"`
	Approved             bool           `json:"approved,omitempty"`
	RequiresVerification bool           `json:"requires_verification,omitempty"`
}

// Resolve the current revision even on older servers which omit the top-level
// number. A rewritten history still needs a traceable earlier delivery.
func (s *Snapshot) Resolve(original string) error {
	first, last := 0, 0
	for _, r := range s.Revisions {
		if r.Head == original && r.Revision > first {
			first = r.Revision
		}
		if r.Revision > last {
			last = r.Revision
		}
	}
	if last == 0 {
		if original != s.Head {
			return errors.New("missing review history for the delivered commit")
		}
		return nil
	}
	if s.Revision != 0 && s.Revision != last {
		return errors.New("inconsistent review revision")
	}
	for _, r := range s.Revisions {
		if r.Revision == last && r.Head != s.Head {
			return errors.New("review history does not end at the current head")
		}
	}
	if original != s.Head && (first == 0 || first >= last) {
		return errors.New("the original delivery is missing from the review history")
	}
	s.Revision = last
	return nil
}

func (s Snapshot) Guard(args map[string]any) {
	args["expected_head"] = s.Head
	if s.Revision > 0 {
		args["expected_revision"] = s.Revision
	}
}

func (s Snapshot) CheckVerified() error {
	if s.RequiresVerification {
		return fmt.Errorf("review #%d revision %d changed history. Recheck the diff and tests, then ask the coordinator to confirm_revision with review_revision=%d and revision=%s", s.Number, s.Revision, s.Revision, s.Head)
	}
	return nil
}
