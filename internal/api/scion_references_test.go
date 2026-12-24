package api

import (
	"reflect"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestScionReferenceToolArgsMatchDiscoveredSchema(t *testing.T) {
	tool := &mcp.Tool{InputSchema: map[string]any{"properties": map[string]any{
		"search":        map[string]any{"type": "string"},
		"limit":         map[string]any{"type": "integer"},
		"state":         map[string]any{"type": "string"},
		"source_branch": map[string]any{"type": "string"},
	}}}
	want := map[string]any{"search": "router", "limit": 100, "state": "all", "source_branch": "v3-lightgbm"}
	if got := scionReferenceToolArgs(tool, "router", "v3-lightgbm"); !reflect.DeepEqual(got, want) {
		t.Fatalf("tool args = %#v, want %#v", got, want)
	}
}

func TestScionReferenceMatchesBranch(t *testing.T) {
	if !scionReferenceMatchesBranch(map[string]any{"source_branch": "feature/v3-lightgbm"}, "v3-lightgbm") {
		t.Fatal("expected branch filter to match source branch")
	}
	if scionReferenceMatchesBranch(map[string]any{"source_branch": "release"}, "v3-lightgbm") {
		t.Fatal("unexpected branch match")
	}
}

func TestScionReferenceRowsAndIDs(t *testing.T) {
	rows := scionReferenceRows(map[string]any{"pipelines": []any{
		map[string]any{"id": float64(701), "status": "failed"},
		"invalid",
	}})
	if len(rows) != 1 || scionReferenceString(rows[0], "id", "pipeline_id") != "701" || scionReferenceString(rows[0], "status") != "failed" {
		t.Fatalf("references rows = %#v", rows)
	}
}

func TestScionReferencesForTurnPreservesSelectedRevisionAndRun(t *testing.T) {
	content := `Check <scion_ref>{"repository":"demo/project","type":"review","id":"32","revision":"2","label":"review · #32 · v2","url":"https://scion.opencsg.com/demo/project/reviews/32?revision=2"}</scion_ref> and <scion_ref>{"repository":"demo/project","type":"pipeline","id":"701","label":"pipeline · #701 · failed","url":"https://scion.opencsg.com/demo/project/pipelines/701"}</scion_ref>`
	references := scionReferencesForTurn(content)
	if len(references) != 2 || references[0]["revision"] != "2" || references[1]["id"] != "701" {
		t.Fatalf("turn references = %#v", references)
	}
}

func TestScionReferencesForTurnIgnoresUntrustedURLs(t *testing.T) {
	content := `<scion_ref>{"repository":"demo/project","type":"issue","id":"32","label":"issue · #32","url":"https://example.test/demo/project/issues/32"}</scion_ref>`
	if references := scionReferencesForTurn(content); len(references) != 0 {
		t.Fatalf("turn references = %#v, want none", references)
	}
}
