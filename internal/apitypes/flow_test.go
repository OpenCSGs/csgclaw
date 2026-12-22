package apitypes

import "testing"

func TestNormalizeFlowShapes(t *testing.T) {
	members := []string{"admin", "a", "b", "c"}
	stage := func(id, owner string, deps ...string) FlowStage {
		return FlowStage{ID: id, Title: id, Owner: owner, DependsOn: deps}
	}
	valid := map[string]*CollaborationFlow{
		"linear":  {Kind: FlowKindLinear, Stages: []FlowStage{stage("s1", "a"), stage("s2", "b", "s1"), stage("s3", "c", "s2")}},
		"pyramid": {Kind: FlowKindPyramid, Stages: []FlowStage{stage("lead", "a"), stage("w1", "b", "lead"), stage("w2", "c", "lead"), stage("sum", "a", "w1", "w2")}},
	}
	for name, flow := range valid {
		if _, err := NormalizeFlow(flow, members, "admin"); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	invalid := map[string]*CollaborationFlow{
		"unknown kind":     {Kind: "mesh", Stages: valid["linear"].Stages},
		"too few":          {Kind: FlowKindLinear, Stages: []FlowStage{stage("s1", "a")}},
		"human owner":      {Kind: FlowKindLinear, Stages: []FlowStage{stage("s1", "admin"), stage("s2", "b", "s1")}},
		"stranger owner":   {Kind: FlowKindLinear, Stages: []FlowStage{stage("s1", "a"), stage("s2", "z", "s1")}},
		"bad id":           {Kind: FlowKindLinear, Stages: []FlowStage{stage("S 1", "a"), stage("s2", "b", "S 1")}},
		"duplicate id":     {Kind: FlowKindLinear, Stages: []FlowStage{stage("s1", "a"), stage("s1", "b", "s1")}},
		"unknown dep":      {Kind: FlowKindLinear, Stages: []FlowStage{stage("s1", "a"), stage("s2", "b", "zz")}},
		"branching linear": {Kind: FlowKindLinear, Stages: []FlowStage{stage("s1", "a"), stage("s2", "b", "s1"), stage("s3", "c", "s1")}},
		"cycle":            {Kind: FlowKindPyramid, Stages: []FlowStage{stage("s1", "a", "s3"), stage("s2", "b", "s1"), stage("s3", "c", "s2")}},
		"two tops":         {Kind: FlowKindPyramid, Stages: []FlowStage{stage("t1", "a"), stage("t2", "b"), stage("sum", "c", "t1", "t2")}},
		"root not first":   {Kind: FlowKindPyramid, Stages: []FlowStage{stage("w1", "b", "top"), stage("top", "a"), stage("sum", "c", "w1")}},
		"two final stages": {Kind: FlowKindPyramid, Stages: []FlowStage{stage("top", "a"), stage("w1", "b", "top"), stage("w2", "c", "top")}},
	}
	for name, flow := range invalid {
		if _, err := NormalizeFlow(flow, members, "admin"); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestNormalizeFlowDropsServerState(t *testing.T) {
	flow := &CollaborationFlow{Kind: FlowKindLinear, Stages: []FlowStage{
		{ID: "s1", Title: " One ", Owner: "a", Approved: true, Status: FlowStatusDone, Issue: 9},
		{ID: "s2", Title: "Two", Owner: "b", DependsOn: []string{"s1"}},
	}}
	out, err := NormalizeFlow(flow, []string{"a", "b"}, "admin")
	if err != nil {
		t.Fatal(err)
	}
	if first := out.Stages[0]; first.Approved || first.Status != "" || first.Issue != 0 || first.Title != "One" {
		t.Fatalf("client-controlled state survived: %+v", first)
	}
}

func TestFlowViewWaitsForReopenedAncestor(t *testing.T) {
	room := Room{
		Flow: &CollaborationFlow{Kind: FlowKindLinear, Stages: []FlowStage{
			{ID: "draft", Owner: "dev", HumanReview: true},
			{ID: "check", Owner: "qa", DependsOn: []string{"draft"}},
			{ID: "ship", Owner: "dev", DependsOn: []string{"check"}},
		}},
		ScionWork: []ScionWorkItem{
			{Number: 1, Stage: "draft", Path: "draft.md", Commit: "revised"},
			{Number: 2, Stage: "check", Path: "check.md", Commit: "checked"},
		},
	}
	view := FlowView(room)
	if view.Stages[0].Status != FlowStatusReview || view.Stages[1].Status != FlowStatusWaiting || view.Stages[2].Status != FlowStatusWaiting || view.Stages[1].Issue != 2 {
		t.Fatalf("a descendant escaped the reopened prerequisite: %+v", view.Stages)
	}
	room.Flow.Stages[0].Approved = true
	view = FlowView(room)
	if view.Stages[1].Status != FlowStatusDone || view.Stages[2].Status != FlowStatusReady {
		t.Fatalf("reapproval did not restore the downstream stages: %+v", view.Stages)
	}
}
