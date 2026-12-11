package apitypes

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Collaboration flows are optional Scion room overlays. A room without a flow
// keeps the free-form roundtable behavior unchanged.
const (
	FlowKindLinear  = "linear"
	FlowKindPyramid = "pyramid"

	FlowStatusWaiting = "waiting"
	FlowStatusReady   = "ready"
	FlowStatusActive  = "active"
	FlowStatusReview  = "review"
	FlowStatusDone    = "done"

	MaxFlowStages = 12
)

var flowStageID = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

// FlowStage is one node of the flow DAG. Approved, Status and Issue are server
// owned: clients cannot set them when creating a room.
type FlowStage struct {
	ID          string   `json:"id"`
	Title       string   `json:"title"`
	Owner       string   `json:"owner"`
	OwnerName   string   `json:"owner_name,omitempty"`
	DependsOn   []string `json:"depends_on,omitempty"`
	HumanReview bool     `json:"human_review,omitempty"`
	Approved    bool     `json:"approved,omitempty"`
	Status      string   `json:"status,omitempty"`
	Issue       int      `json:"issue,omitempty"`
	Path        string   `json:"path,omitempty"`
	Commit      string   `json:"commit,omitempty"`
}

// CollaborationFlow describes how members hand work to each other. Kind only
// selects the editing preset and is validated against the DAG shape.
type CollaborationFlow struct {
	Kind   string      `json:"kind"`
	Stages []FlowStage `json:"stages"`
}

// Stage finds a configured stage by its stable ID.
func (flow *CollaborationFlow) Stage(id string) *FlowStage {
	if flow != nil {
		for i := range flow.Stages {
			if flow.Stages[i].ID == id {
				return &flow.Stages[i]
			}
		}
	}
	return nil
}

// CloneFlow copies a flow so persisted state never aliases presented state.
func CloneFlow(flow *CollaborationFlow) *CollaborationFlow {
	if flow == nil {
		return nil
	}
	out := &CollaborationFlow{Kind: flow.Kind, Stages: slices.Clone(flow.Stages)}
	for i := range out.Stages {
		out.Stages[i].DependsOn = slices.Clone(out.Stages[i].DependsOn)
	}
	return out
}

// SameFlowDefinition compares user-provided structure, ignoring server state.
func SameFlowDefinition(a, b *CollaborationFlow) bool {
	if a == nil || b == nil {
		return a == b
	}
	if a.Kind != b.Kind || len(a.Stages) != len(b.Stages) {
		return false
	}
	for i := range a.Stages {
		x, y := a.Stages[i], b.Stages[i]
		if x.ID != y.ID || x.Title != y.Title || x.Owner != y.Owner || x.HumanReview != y.HumanReview || !slices.Equal(x.DependsOn, y.DependsOn) {
			return false
		}
	}
	return true
}

// NormalizeFlow validates a requested flow and returns a clean copy. Owners must
// be existing room members other than the creating user.
func NormalizeFlow(in *CollaborationFlow, members []string, creator string) (*CollaborationFlow, error) {
	if in == nil {
		return nil, nil
	}
	invalid := func(format string, args ...any) error {
		return fmt.Errorf("invalid collaboration flow: "+format, args...)
	}
	kind := strings.TrimSpace(in.Kind)
	if kind != FlowKindLinear && kind != FlowKindPyramid {
		return nil, invalid("unknown kind")
	}
	fewest := 2
	if kind == FlowKindPyramid {
		fewest = 3
	}
	if len(in.Stages) < fewest || len(in.Stages) > MaxFlowStages {
		return nil, invalid("%s flows need %d to %d stages", kind, fewest, MaxFlowStages)
	}
	out := &CollaborationFlow{Kind: kind, Stages: make([]FlowStage, 0, len(in.Stages))}
	index := map[string]int{}
	for i, stage := range in.Stages {
		id := strings.TrimSpace(stage.ID)
		title := strings.TrimSpace(stage.Title)
		owner := strings.TrimSpace(stage.Owner)
		if !flowStageID.MatchString(id) {
			return nil, invalid("stage %d has an invalid id", i+1)
		}
		if _, dup := index[id]; dup {
			return nil, invalid("duplicate stage %q", id)
		}
		if n := utf8.RuneCountInString(title); n == 0 || n > 60 || strings.IndexFunc(title, unicode.IsControl) >= 0 {
			return nil, invalid("stage %q needs a title of up to 60 characters", id)
		}
		if owner == "" || owner == creator || !slices.Contains(members, owner) {
			return nil, invalid("stage %q needs an Agent member as owner", id)
		}
		index[id] = i
		deps := make([]string, 0, len(stage.DependsOn))
		for _, dep := range stage.DependsOn {
			dep = strings.TrimSpace(dep)
			if dep == id || slices.Contains(deps, dep) {
				return nil, invalid("stage %q has an invalid dependency", id)
			}
			deps = append(deps, dep)
		}
		out.Stages = append(out.Stages, FlowStage{ID: id, Title: title, Owner: owner, DependsOn: deps, HumanReview: stage.HumanReview})
	}
	consumed := map[string]bool{}
	for _, stage := range out.Stages {
		for _, dep := range stage.DependsOn {
			if _, ok := index[dep]; !ok {
				return nil, invalid("stage %q depends on an unknown stage", stage.ID)
			}
			consumed[dep] = true
		}
	}
	if flowHasCycle(out.Stages, index) {
		return nil, invalid("stages must not form a cycle")
	}
	roots, sinks := 0, 0
	for i, stage := range out.Stages {
		if len(stage.DependsOn) == 0 {
			roots++
		}
		if !consumed[stage.ID] {
			sinks++
		}
		if kind == FlowKindLinear {
			want := 0
			if i > 0 {
				want = 1
			}
			if len(stage.DependsOn) != want || (i > 0 && stage.DependsOn[0] != out.Stages[i-1].ID) {
				return nil, errors.New("invalid collaboration flow: linear stages must follow one another")
			}
		}
	}
	if kind == FlowKindPyramid && (roots != 1 || sinks != 1 || len(out.Stages[0].DependsOn) != 0) {
		return nil, invalid("a pyramid flow needs one top stage first and one final stage")
	}
	return out, nil
}

func flowHasCycle(stages []FlowStage, index map[string]int) bool {
	indegree := make([]int, len(stages))
	next := make([][]int, len(stages))
	for i, stage := range stages {
		for _, dep := range stage.DependsOn {
			if j, ok := index[dep]; ok {
				indegree[i]++
				next[j] = append(next[j], i)
			}
		}
	}
	queue := []int{}
	for i, n := range indegree {
		if n == 0 {
			queue = append(queue, i)
		}
	}
	seen := 0
	for len(queue) > 0 {
		i := queue[0]
		queue = queue[1:]
		seen++
		for _, j := range next[i] {
			if indegree[j]--; indegree[j] == 0 {
				queue = append(queue, j)
			}
		}
	}
	return seen != len(stages)
}

// FlowAccepted reports whether downstream stages may rely on the stage output.
func FlowAccepted(stage FlowStage, work []ScionWorkItem) bool {
	for _, item := range work {
		if item.Stage == stage.ID {
			return item.Commit != "" && !item.PendingClose && (!stage.HumanReview || stage.Approved)
		}
	}
	return false
}

// FlowView returns the flow with derived status and issue numbers. It reads only
// room-owned state, so it works without contacting Scion.
func FlowView(room Room) *CollaborationFlow {
	flow := CloneFlow(room.Flow)
	if flow == nil {
		return nil
	}
	byID := map[string]FlowStage{}
	for _, stage := range flow.Stages {
		byID[stage.ID] = stage
	}
	accepted := make(map[string]bool, len(flow.Stages))
	var dependenciesAccepted func(FlowStage) bool
	dependenciesAccepted = func(stage FlowStage) bool {
		for _, id := range stage.DependsOn {
			if _, checked := accepted[id]; !checked {
				accepted[id] = false
				dep := byID[id]
				accepted[id] = FlowAccepted(dep, room.ScionWork) && dependenciesAccepted(dep)
			}
			if !accepted[id] {
				return false
			}
		}
		return true
	}
	for i := range flow.Stages {
		stage := &flow.Stages[i]
		var item *ScionWorkItem
		for j := range room.ScionWork {
			if room.ScionWork[j].Stage == stage.ID {
				item = &room.ScionWork[j]
				break
			}
		}
		if item != nil {
			stage.Issue, stage.Path, stage.Commit = item.Number, item.Path, item.Commit
		}
		switch {
		case !dependenciesAccepted(*stage):
			stage.Status = FlowStatusWaiting
		case item == nil:
			stage.Status = FlowStatusReady
		case item.Commit == "" || item.PendingClose:
			stage.Status, stage.Commit = FlowStatusActive, ""
		case stage.HumanReview && !stage.Approved:
			stage.Status = FlowStatusReview
		default:
			stage.Status = FlowStatusDone
		}
	}
	return flow
}
