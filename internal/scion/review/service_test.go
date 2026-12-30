package review

import "testing"

func TestResolveAndGuard(t *testing.T) {
	s := Snapshot{Head: "latest", Revisions: []Revision{{2, "latest"}, {1, "prior"}}}
	if err := s.Resolve("prior"); err != nil {
		t.Fatal(err)
	}
	args := map[string]any{}
	s.Guard(args)
	if args["expected_head"] != "latest" || args["expected_revision"] != 2 {
		t.Fatal(args)
	}
	if s.Resolve("foreign") == nil {
		t.Fatal("accepted unrelated history")
	}
	s.Revision = 1
	if s.Resolve("prior") == nil {
		t.Fatal("accepted inconsistent round")
	}
	s.Revision = 0
	s.Head = "prior"
	if s.Resolve("prior") == nil {
		t.Fatal("accepted stale head")
	}
}
