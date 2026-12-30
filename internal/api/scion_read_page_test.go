package api

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"csgclaw/internal/apitypes"

	"github.com/google/jsonschema-go/jsonschema"
)

func TestScionInspectReadPages(t *testing.T) {
	h, room, remote := repositoryTestRoom(t)
	const path = "deliveries/openai-spec.md"
	rev := remote.branches["trunk"]
	doc := "## 3. 路由\r\n" + strings.Repeat("导航\r\n", 110) + "## 4. 数据契约\n" +
		strings.Repeat("字段🟩\"<>&\\", 2400) + "\n## 6. Mock API\n## 8. 响应式\n## 12. 自检"
	remote.files = map[string]string{rev + "/" + path: doc, remote.branches["work"] + "/" + path: "new version"}
	args := scionWorkInput{Operation: "read", Path: path}
	read := func() scionReadPage {
		t.Helper()
		res, err := h.scionConversation(t.Context(), room.ID, "dev", args, true)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(res)
		var response struct {
			Revision string
			Result   scionReadPage
		}
		if err != nil || len(raw) > 11000 || json.Unmarshal(raw, &response) != nil || response.Revision != rev {
			t.Fatalf("unexpected read result: %d bytes (%v)", len(raw), err)
		}
		args.Revision = response.Revision
		return response.Result
	}
	var joined strings.Builder
	var split bool
	for n := 0; ; n++ {
		if n > 30 {
			t.Fatal("read made no progress")
		}
		p := read()
		if p.Content == nil || !utf8.ValidString(*p.Content) || p.TotalLines != 116 || p.HasMore != p.Truncated {
			t.Fatalf("unexpected page %d: %+v", n, p)
		}
		joined.WriteString(*p.Content)
		if n == 0 {
			if p.StartLine != 1 || p.EndLine != 100 || p.NextStartLine != 101 {
				t.Fatalf("first page: %+v", p)
			}
			// A concurrent update must not change the remainder of this read.
			remote.branches["trunk"] = remote.branches["work"]
		}
		if !p.HasMore {
			if p.NextStartLine != 0 || p.NextStartColumn != 0 {
				t.Fatal("end of file has a continuation")
			}
			break
		}
		args.StartLine, args.StartColumn = p.NextStartLine, p.NextStartColumn
		if p.NextStartColumn != 0 {
			split = true
		}
	}
	if !split || joined.String() != doc {
		t.Fatal("lost or duplicated file contents between pages")
	}
	original, err := scionRead(t.Context(), remote, rev, path)
	if err != nil || original != doc {
		t.Fatal("publication verification must use the complete file", err)
	}
	args.scionReadRange = scionReadRange{StartLine: 112, Limit: 1}
	if p := read(); p.Content == nil || *p.Content != "## 4. 数据契约\n" || p.NextStartLine != 113 {
		t.Fatalf("selected line: %+v", p)
	}
	args.Operation = "list"
	if _, err := h.scionConversation(t.Context(), room.ID, "dev", args, true); err == nil {
		t.Fatal("list accepted a read range")
	}
}

func TestScionReadToolSchemas(t *testing.T) {
	h, room, _ := repositoryTestRoom(t)
	tools, err := taskMCPClient(t, h, "agent-dev").ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, tool := range tools.Tools {
		if tool.Name != "room_scion_inspect" && tool.Name != "room_scion_browse" {
			continue
		}
		found++
		raw, _ := json.Marshal(tool.InputSchema)
		var shape jsonschema.Schema
		if err := json.Unmarshal(raw, &shape); err != nil {
			t.Fatal(err)
		}
		schema, err := shape.Resolve(nil)
		if err != nil {
			t.Fatal(err)
		}
		args := map[string]any{"room_id": room.ID, "path": "doc.md", "operation": "read", "start_line": 2, "start_column": 3, "limit": 100}
		if tool.Name == "room_scion_browse" {
			args["task_id"], args["attempt"] = "task", 1
		}
		if err := schema.Validate(args); err != nil {
			t.Fatal(tool.Name, err)
		}
		args["limit"] = 0
		if err := schema.Validate(args); err == nil {
			t.Fatal("accepted zero limit", tool.Name)
		}
	}
	if found != 2 {
		t.Fatalf("found %d Scion read tools", found)
	}
}

func TestScionWorkConfirmTargetSchemaIsBoolean(t *testing.T) {
	h, room, _ := repositoryTestRoom(t)
	tools, err := taskMCPClient(t, h, "agent-dev").ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range tools.Tools {
		if tool.Name != "room_scion_work" {
			continue
		}
		raw, _ := json.Marshal(tool.InputSchema)
		var shape jsonschema.Schema
		if err := json.Unmarshal(raw, &shape); err != nil {
			t.Fatal(err)
		}
		schema, err := shape.Resolve(nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := schema.Validate(map[string]any{"room_id": room.ID, "operation": "claim", "number": 516, "confirm_target": true}); err != nil {
			t.Fatalf("boolean confirmation rejected: %v", err)
		}
		if err := schema.Validate(map[string]any{"room_id": room.ID, "operation": "claim", "number": 516, "confirm_target": "true"}); err == nil {
			t.Fatal("accepted a string for confirm_target")
		}
		return
	}
	t.Fatal("room_scion_work tool was not registered")
}

func TestScionReadPageBoundaries(t *testing.T) {
	for _, s := range []string{"", "\n", "a\nb", "a\nb\n", "一\r\n\r\n", "\t\"\x00"} {
		p, err := scionTextPage(scionText{Content: &s}, scionReadRange{})
		if err != nil || p.Content == nil || *p.Content != s || p.HasMore || p.EndLine != p.TotalLines {
			t.Fatalf("%q: %+v %v", s, p, err)
		}
	}
	s := "one\ntwo\n"
	for _, r := range []scionReadRange{{StartLine: 3}, {StartColumn: 6}, {Limit: scionMaxLines + 1}, {StartLine: -1}} {
		if _, err := scionTextPage(scionText{Content: &s}, r); err == nil {
			t.Fatalf("accepted invalid range %+v", r)
		}
	}
	if _, err := scionTextPage(scionText{Content: &s, Truncated: true}, scionReadRange{}); err == nil {
		t.Fatal("upstream truncation treated as complete text")
	}
}

type scionBatchFixture struct {
	scionClient
	calls, refs atomic.Int32
	ready       chan struct{}
}

func (f *scionBatchFixture) Call(ctx context.Context, name string, args map[string]any, out any) error {
	switch name {
	case "ref_list":
		f.refs.Add(1)
	case "read_file":
		if f.calls.Add(1) == 2 {
			close(f.ready)
		}
		select {
		case <-f.ready:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return f.scionClient.Call(ctx, name, args, out)
}

func TestScionReadBatchPinsAndSharesParallelReads(t *testing.T) {
	h, room, remote := repositoryTestRoom(t)
	rev := remote.branches["trunk"]
	remote.files = map[string]string{rev + "/a": "first\nsecond\n", rev + "/b": strings.Repeat("文<>&", 4000)}
	fixture := &scionBatchFixture{scionClient: remote, ready: make(chan struct{})}
	h.scionRooms.connect = func(context.Context, apitypes.Room) (scionClient, error) { return fixture, nil }
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	var in scionWorkInput
	if err := json.Unmarshal([]byte(`{"operation":"read","requests":[{"path":"a","start_line":2},{"path":"b"},{"path":"a","limit":1},{"path":"absent"},{"path":"../escape"},{"path":"a","start_line":20}]}`), &in); err != nil {
		t.Fatal(err)
	}
	raw, err := h.scionConversation(ctx, room.ID, "dev", in, true)
	if err != nil {
		t.Fatal(err)
	}
	batch := raw.(scionReadBatch)
	pages := batch.Results
	if batch.Revision != rev || fixture.refs.Load() != 1 || fixture.calls.Load() != 3 || len(pages) != 6 {
		t.Fatalf("%+v", batch)
	}
	if pages[0].Error != "" || pages[1].Error != "" || pages[2].Error != "" || *pages[0].Content != "second\n" || *pages[2].Content != "first\n" || pages[2].NextStartLine != 2 ||
		pages[1].NextStartColumn <= 1 || !utf8.ValidString(*pages[1].Content) {
		t.Fatal(pages)
	}
	for _, bad := range pages[3:] {
		if bad.Error == "" {
			t.Fatal(bad)
		}
	}
	data, err := json.Marshal(raw)
	if err != nil || len(data) > 11000 || !strings.Contains(string(data), "next_start_column") {
		t.Fatal(err, len(data))
	}
	in.Path = "a"
	if _, err = h.scionConversation(ctx, room.ID, "dev", in, true); err == nil {
		t.Fatal("ambiguous input")
	}
	in.Path = ""
	in.Requests = make([]scionReadRequest, scionMaxExcerpts+1)
	if _, err = h.scionConversation(ctx, room.ID, "dev", in, true); err == nil {
		t.Fatal("oversized batch")
	}
}
