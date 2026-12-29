package api

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"testing"

	"csgclaw/internal/apitypes"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type referenceSearchFixture struct {
	issueCalls   int
	missingExact bool
	reviewArgs   map[string]any
}

func (f *referenceSearchFixture) Close() error { return nil }

func (f *referenceSearchFixture) ListTools(context.Context, *mcp.ListToolsParams) (*mcp.ListToolsResult, error) {
	schema := map[string]any{"properties": map[string]any{"query": map[string]any{}, "source_branch": map[string]any{}, "limit": map[string]any{}}}
	return &mcp.ListToolsResult{Tools: []*mcp.Tool{
		{Name: "review_list", InputSchema: schema},
		{Name: "pipeline_list", InputSchema: schema},
	}}, nil
}

func (f *referenceSearchFixture) Call(_ context.Context, name string, args map[string]any, out any) error {
	var payload string
	switch name {
	case "issue_list":
		f.issueCalls++
		payload = `{"issues":[{"number":3,"title":"One","source_branch":"feature/demo","target_branch":"main"},{"number":13,"title":"Other"}]}`
		if f.missingExact {
			payload = `{"issues":[{"number":30,"title":"Prefix"}]}`
		}
	case "issue_get":
		if f.missingExact && args["number"] == 3 {
			payload = `{"number":3,"title":"Older issue","state":"closed"}`
		} else {
			return fmt.Errorf("issue not found")
		}
	case "review_list":
		f.reviewArgs = args
		payload = `{"reviews":[{"number":3,"title":"Review","source_branch":"feature/demo","target":"main"},{"number":13,"title":"Other","source_branch":"main"}]}`
		if f.missingExact {
			payload = `{"reviews":[{"number":30,"title":"Prefix"}]}`
		}
	case "review_get":
		if f.missingExact && args["number"] == 3 {
			payload = `{"number":3,"title":"Older review","revision":2,"state":"closed"}`
		} else {
			return fmt.Errorf("review not found")
		}
	case "pipeline_list":
		payload = `{"pipelines":[{"id":30,"name":"Build","branch":"feature/demo"},{"id":17,"name":"Other","branch":"main"}]}`
	default:
		return fmt.Errorf("unexpected tool %s", name)
	}
	return json.Unmarshal([]byte(payload), out)
}

func TestScionReferenceSearchFiltersNumberAndBranch(t *testing.T) {
	for _, tc := range []struct {
		name, query, branch string
		want                []string
		issueCalls          int
	}{
		{name: "number prefix", query: "3", want: []string{"issue:3", "review:3", "pipeline:30"}, issueCalls: 1},
		{name: "number no match", query: "99", want: []string{}, issueCalls: 1},
		{name: "matching branch", branch: "feature/demo", want: []string{"issue:3", "review:3", "pipeline:30"}, issueCalls: 1},
		{name: "target branch", branch: "main", want: []string{"issue:3", "review:3", "review:13", "pipeline:17"}, issueCalls: 1},
		{name: "missing branch", branch: "no-such-branch", want: []string{}, issueCalls: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &referenceSearchFixture{}
			items, err := (&Handler{}).searchScionReferences(t.Context(), client, apitypes.Room{ScionRepository: "acme/demo"}, tc.query, tc.branch)
			if err != nil {
				t.Fatal(err)
			}
			got := make([]string, 0, len(items))
			for _, item := range items {
				got = append(got, item.ObjectType+":"+item.ObjectID)
			}
			if !reflect.DeepEqual(got, tc.want) || client.issueCalls != tc.issueCalls {
				t.Fatalf("got %v, issue calls %d; want %v, %d calls", got, client.issueCalls, tc.want, tc.issueCalls)
			}
			if tc.branch != "" && (client.reviewArgs["source_branch"] != nil || client.reviewArgs["limit"] != 2000) {
				t.Fatalf("review query excluded target branches: %v", client.reviewArgs)
			}
		})
	}
}

func TestScionReferenceSearchFindsOlderExactNumbers(t *testing.T) {
	client := &referenceSearchFixture{missingExact: true}
	items, err := (&Handler{}).searchScionReferences(t.Context(), client, apitypes.Room{ScionRepository: "acme/demo"}, "3", "")
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(items))
	for _, item := range items {
		got = append(got, item.ObjectType+":"+item.ObjectID+":"+item.Revision)
	}
	want := []string{"issue:3:", "review:3:2", "issue:30:", "review:30:", "pipeline:30:"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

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

func TestScionReferenceToolArgsRespectNumericSchema(t *testing.T) {
	tool := &mcp.Tool{InputSchema: map[string]any{"properties": map[string]any{
		"number": map[string]any{"type": "integer"},
	}}}
	if got := scionReferenceToolArgs(tool, "3", ""); !reflect.DeepEqual(got, map[string]any{"number": 3}) {
		t.Fatalf("number args = %#v", got)
	}
	if got := scionReferenceToolArgs(tool, "keyword", ""); len(got) != 0 {
		t.Fatalf("keyword must not be sent as an integer: %#v", got)
	}
	tool.InputSchema = map[string]any{"properties": map[string]any{"number": map[string]any{"type": "string"}}}
	if got := scionReferenceToolArgs(tool, "修复", ""); len(got) != 0 {
		t.Fatalf("keyword must not be sent as a number: %#v", got)
	}
	row := map[string]any{"title": "修复登录", "target": "main"}
	if !scionReferenceMatchesText(row, "修复") || scionReferenceMatchesText(row, "不存在") {
		t.Fatal("local text matching returned incorrect results")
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
