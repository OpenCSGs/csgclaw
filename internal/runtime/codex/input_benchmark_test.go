package codex

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/tiktoken-go/tokenizer"

	agent "csgclaw/internal/agentengine/agents"
	agentruntime "csgclaw/internal/runtime"
	templateembed "csgclaw/internal/template/embed"
)

type benchScenario struct {
	Name, Tool string
	Prompts    []string
}

func TestInputBenchmark(t *testing.T) {
	if os.Getenv("INPUT_BENCHMARK") == "" {
		t.Skip("opt-in synthetic capture")
	}
	binary := os.Getenv("CSGCLAW_TEST_CODEX_BINARY")
	out, err := exec.CommandContext(t.Context(), binary, "--version").Output()
	if err != nil || strings.TrimSpace(string(out)) != "codex-cli 0.167.1" {
		t.Fatal("unexpected Codex version")
	}
	out, err = exec.CommandContext(t.Context(), "go", "list", "-m", "github.com/tiktoken-go/tokenizer").Output()
	if err != nil || strings.TrimSpace(string(out)) != "github.com/tiktoken-go/tokenizer v0.8.1" {
		t.Fatal("unexpected tokenizer")
	}
	codec, err := tokenizer.Get(tokenizer.O200kBase)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(os.Getenv("INPUT_BENCHMARK"))
	manager, readErr := fs.ReadFile(templateembed.FS(), templateembed.CodexManagerRoot+"/instructions/AGENTS.md")
	if readErr != nil {
		t.Fatal(readErr)
	}
	var scenarios []benchScenario
	if err != nil || json.Unmarshal(raw, &scenarios) != nil {
		t.Fatal("invalid samples")
	}
	for _, role := range []string{"manager", "worker"} {
		for _, s := range scenarios {
			t.Run(role+"/"+s.Name, func(t *testing.T) {
				runInputSample(t, codec, binary, string(manager), role, s)
			})
		}
	}
}

type benchAttempt struct {
	body   map[string]any
	status int
	usage  map[string]int
}

func runInputSample(t *testing.T, codec tokenizer.Codec, binary, seed, role string, s benchScenario) {
	root := filepath.Join(os.Getenv("INPUT_BENCH_HOME"), role+"-"+s.Name)
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", root)
	t.Setenv("CODEX_HOME", filepath.Join(root, "host"))
	var calls atomic.Int32
	var badTool, badBody atomic.Bool
	server := mcp.NewServer(&mcp.Implementation{Name: "sample", Version: "1"}, nil)
	for _, name := range []string{"review_document", "browser_title"} {
		server.AddTool(&mcp.Tool{Name: name, Description: name, InputSchema: map[string]any{"type": "object"}, Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			if name != s.Tool {
				badTool.Store(true)
			}
			calls.Add(1)
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "sample-" + name}}}, nil
		})
	}
	mux := http.NewServeMux()
	mux.Handle("/api/v1/agents/", mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{JSONResponse: true}))
	var mu sync.Mutex
	var requests []*benchAttempt
	discovery := s.Tool != "" && s.Tool != "get_goal"
	mux.HandleFunc("/v1/responses", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		var body map[string]any
		dec := json.NewDecoder(r.Body)
		dec.UseNumber()
		if dec.Decode(&body) != nil {
			badBody.Store(true)
			http.Error(w, "invalid", 400)
			return
		}
		attempt := &benchAttempt{body: body, status: 200}
		requests = append(requests, attempt)
		n := len(requests)
		if s.Name == "browser" {
			if n == 1 {
				attempt.status = 503
				http.Error(w, "synthetic retry", attempt.status)
				return
			}
			n--
		}
		id := fmt.Sprintf("sample-%d", n)
		item := map[string]any{"type": "message", "role": "assistant", "id": "answer-" + id, "content": []map[string]any{{"type": "output_text", "text": "OK"}}}
		if discovery && n == 1 {
			item = map[string]any{"type": "tool_search_call", "execution": "client", "call_id": "search", "arguments": map[string]any{"query": s.Tool, "limit": 5}}
		} else if discovery && n == 2 || s.Tool == "get_goal" && n == 1 {
			item = map[string]any{"type": "function_call", "name": s.Tool, "call_id": "call", "arguments": "{}"}
			if discovery {
				item["namespace"] = "mcp__csgclaw"
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: {\"type\":\"response.created\",\"response\":{\"id\":%q}}\n\n", id)
		data, _ := json.Marshal(item)
		fmt.Fprintf(w, "data: {\"type\":\"response.output_item.done\",\"item\":%s}\n\n", data)
		attempt.usage = map[string]int{"input": 100, "cached": 20, "output": 1, "total": 101}
		u := attempt.usage
		usage := map[string]any{"input_tokens": u["input"], "output_tokens": u["output"], "total_tokens": u["total"], "input_tokens_details": map[string]int{"cached_tokens": u["cached"]}}
		raw, _ := json.Marshal(usage)
		fmt.Fprintf(w, `data: {"type":"response.completed","response":{"id":%q,"usage":%s}}`+"\n\n", id, raw)
	})
	endpoint := httptest.NewServer(mux)
	defer func() {
		endpoint.Close()
		if badTool.Load() {
			t.Error("unexpected tool")
		}
		if badBody.Load() {
			t.Error("invalid body")
		}
	}()
	profile := testAgentMCPProfile()
	profile.BaseURL = endpoint.URL + "/v1"
	profile.Env["CSGCLAW_BASE_URL"] = endpoint.URL
	spec := agentruntime.Spec{AgentID: agent.ManagerUserID, AgentName: agent.ManagerName, Profile: profile}

	if role == "worker" {
		spec.AgentID, spec.AgentName = "agent-worker", "worker"
		seed = ""
	}
	profile.Env["CSGCLAW_CALLER_AGENT_ID"] = spec.AgentID
	spec.RuntimeID = "rt-" + spec.AgentID
	rt := New(Dependencies{BinaryProvider: fakeBinaryProvider{path: binary}, EventSink: NewEventSink(),
		AgentHome: func(string) (string, error) { return filepath.Join(root, spec.AgentID), nil },
		ResolveAgent: func(h agentruntime.Handle) (AgentRef, error) {
			return AgentRef{ID: spec.AgentID, Name: spec.AgentName, Profile: profile, RuntimeID: h.RuntimeID, Instructions: "Synthetic restriction", MCPServers: map[string]any{}, RuntimeOptions: map[string]any{"memory_mode": "disabled"}}, nil
		}})
	defer rt.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if err := rt.Provision(ctx, agentruntime.ProvisionRequest{AgentID: spec.AgentID, AgentName: spec.AgentName, Profile: profile, TemplateInstructions: seed}); err != nil {
		t.Fatal(err)
	}
	handle, err := rt.New(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	thread, err := rt.EnsureEngineSession(ctx, handle.RuntimeID, "room:sample")
	if err != nil {
		t.Fatal(err)
	}
	for _, prompt := range s.Prompts {
		if err := rt.Prompt(ctx, handle.RuntimeID, thread, prompt); err != nil {
			t.Fatal(err)
		}
	}
	mu.Lock()
	defer mu.Unlock()

	expected := len(s.Prompts)
	if s.Tool != "" {
		expected++
	}
	if discovery {
		expected++
		if calls.Load() != 1 {
			t.Fatal("missing MCP call")
		}
	}
	if s.Name == "browser" {
		expected++
	}
	if len(requests) != expected {
		t.Fatalf("expected %d requests, received %d", expected, len(requests))
	}
	var rows []map[string]any
	for i, attempt := range requests {
		body := attempt.body
		input := compactBench(t, body["input"])
		if body["model"] != "gpt-5.5" {
			t.Fatal("model drift")
		}
		if !strings.Contains(input, s.Prompts[0]) {
			t.Fatal("missing prompt")
		}
		if i == len(requests)-1 {
			if s.Name == "continue" && (!strings.Contains(input, "继续") || !strings.Contains(input, "OK")) {
				t.Fatal("missing history")
			}
			if s.Tool != "" && (!strings.Contains(input, "function_call_output") || !strings.Contains(input, s.Tool)) {
				t.Fatal("missing function result")
			}
			if s.Tool == "get_goal" && !strings.Contains(input, "remainingTokens") {
				t.Fatal("missing goal")
			}
			if discovery && (!strings.Contains(input, "sample-"+s.Tool) || !strings.Contains(input, "tool_search_output")) {
				t.Fatal("missing discovery or MCP result")
			}
		}
		row := measureInput(t, codec, body)
		row["status"] = attempt.status
		row["usage"] = attempt.usage
		rows = append(rows, row)
	}
	fmt.Println("BENCH", role, s.Name, compactBench(t, rows))
}

func compactBench(t *testing.T, v any) string {
	t.Helper()
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		t.Fatal(err)
	}
	return strings.TrimSuffix(buf.String(), "\n")
}

func measureInput(t *testing.T, codec tokenizer.Codec, body map[string]any) map[string]any {
	t.Helper()
	count := func(text string) int {
		n, err := codec.Count(text)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	parts := map[string]int{"developer": 0, "agents": 0, "context": 0, "history": 0, "tools": 0, "other": 0}
	fields := map[string]string{}
	// Diagnostic subsets overlap the six parts. Keep the raw request intact.
	volatile := map[string]int{"session_metadata": 0, "cache_key": 0, "item_ids": 0, "environment": 0}

	record := func(key, group, text string) {
		parts[group] += count(text)
		fields[key] = fmt.Sprintf("%x", sha256.Sum256([]byte(text)))
	}
	for key, value := range body {
		if key != "input" {
			group := "other"
			if key == "tools" {
				group = "tools"
			} else if key == "instructions" {
				group = "developer"
			}
			field := compactBench(t, map[string]any{key: value})
			record(key, group, field)
			switch key {
			case "client_metadata":
				volatile["session_metadata"] += count(field)
			case "prompt_cache_key":
				volatile["cache_key"] += count(field)
			}
			continue
		}
		for i, v := range value.([]any) {
			item := v.(map[string]any)
			text := compactBench(t, item)
			path := fmt.Sprintf("input[%d]", i)
			group := "history"
			if item["role"] == "developer" {
				group = "developer"
			}
			if item["role"] == "user" || item["role"] == "developer" {
				if strings.Contains(text, "# AGENTS.md instructions") {
					group = "agents"
				}
				if j := strings.Index(text, "<environment_context>"); j >= 0 {
					record(path+".context", "context", text[j:])
					volatile["environment"] += count(text[j:])
					text = text[:j]
				}
			}
			record(path+"."+group, group, text)
			// Separate per-item identifiers from content changes without exporting values.
			for key, value := range item {
				if key == "id" {
					volatile["item_ids"] += count(compactBench(t, map[string]any{key: value}))
				}
				if key == "content" && group == "agents" {
					continue
				}
				fields[path+"."+key] = fmt.Sprintf("%x", sha256.Sum256([]byte(compactBench(t, value))))
			}
		}
	}
	total := count(compactBench(t, body))
	diff := total
	for _, n := range parts {
		diff -= n
	}
	parts["boundary"] = diff
	parts["tokens"] = total
	for key, n := range volatile {
		parts[key] = n
	}
	return map[string]any{"metrics": parts, "fields": fields}
}

func TestInputBenchmarkBoundary(t *testing.T) {
	codec, err := tokenizer.Get(tokenizer.O200kBase)
	if err != nil {
		t.Fatal(err)
	}
	const raw = `{"input":[{"content":"rules","role":"developer"},{"content":"# AGENTS.md instructions<environment_context>time","role":"user"},{"content":"你好","role":"user"}],"model":"sample","tools":[]}`
	var body map[string]any
	if err := json.Unmarshal([]byte(raw), &body); err != nil {
		t.Fatal(err)
	}
	m := measureInput(t, codec, body)["metrics"].(map[string]int)
	total, err := codec.Count(raw)
	if err != nil || total != m["tokens"] {
		t.Fatal("wrong compact request count")
	}
	sum := m["boundary"]
	for _, name := range []string{"developer", "agents", "context", "history", "tools", "other"} {
		if m[name] <= 0 {
			t.Errorf("missing %s", name)
		}
		sum += m[name]
	}
	if sum != total {
		t.Fatal("boundary mismatch")
	}
}

func TestInputBenchmarkDeveloperContext(t *testing.T) {
	codec, err := tokenizer.Get(tokenizer.O200kBase)
	if err != nil {
		t.Fatal(err)
	}
	for _, role := range []string{"developer", "user"} {
		message := map[string]any{"role": role, "content": []any{map[string]any{"type": "input_text", "text": "rules<environment_context>time</environment_context>"}}}
		row := measureInput(t, codec, map[string]any{"input": []any{message}})
		text := compactBench(t, message)
		prefix, suffix, _ := strings.Cut(text, "<environment_context>")
		wantRules, err := codec.Count(prefix)
		if err != nil {
			t.Fatal(err)
		}
		wantContext, err := codec.Count("<environment_context>" + suffix)
		if err != nil {
			t.Fatal(err)
		}
		group := "developer"
		if role == "user" {
			group = "history"
		}
		metrics := row["metrics"].(map[string]int)
		if metrics[group] != wantRules || metrics["context"] != wantContext {
			t.Errorf("%s context split: %v", role, metrics)
		}
	}
}
