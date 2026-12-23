package llm

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"testing"

	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/config"
)

func TestDesktopHistory(t *testing.T) {
	var input []any
	var images [][]any
	for i := 0; i < 14; i++ {
		call := map[string]any{"call_id": strconv.Itoa(i), "type": "function_call", "name": "computer_use", "namespace": "mcp__csgclaw"}
		switch i {
		case 0:
			call["namespace"] = "other"
		case 1:
			call["name"] = "mcp__csgclaw__computer_use"
			delete(call, "namespace")
		}
		output := []any{map[string]any{"type": "input_image", "image_url": "data:image/png;base64,AAA" + string(rune('A'+i))}, map[string]any{"type": "input_text", "text": "metadata"}}
		input = append(input, call, map[string]any{"type": "function_call_output", "call_id": call["call_id"], "output": output})
		images = append(images, output)
	}
	trimDesktopHistory(input[:18])
	if images[1][0].(map[string]any)["type"] != "input_image" {
		t.Fatal("premature eviction")
	}
	trimDesktopHistory(input)
	for i, img := range images {
		if (img[0].(map[string]any)["type"] == "input_text") != (i >= 1 && i <= 8) || img[1].(map[string]any)["text"] != "metadata" {
			t.Fatalf("bad frame retention at %d", i)
		}
	}
}

func TestDesktopHistoryByteBudget(t *testing.T) {
	var input []any
	var images [][]any
	for i := 0; i < 5; i++ {
		id := strconv.Itoa(i)
		output := []any{map[string]any{"type": "input_image", "image_url": strings.Repeat("x", 2<<20)}}
		input = append(input, map[string]any{"type": "function_call", "name": "mcp__csgclaw__computer_use", "call_id": id}, map[string]any{"type": "function_call_output", "call_id": id, "output": output})
		images = append(images, output)
	}
	trimDesktopHistory(input)
	for i, img := range images {
		if (img[0].(map[string]any)["type"] == "input_image") != (i >= 2) {
			t.Fatal(i)
		}
	}
}

func TestChatDesktopHistory(t *testing.T) {
	image := func() []any {
		return []any{map[string]any{"type": "image_url", "image_url": map[string]any{"url": strings.Repeat("x", 2<<20)}}}
	}
	user := image()
	messages := []any{map[string]any{"role": "user", "content": user}}
	var images [][]any
	for i := 0; i < 6; i++ {
		id := strconv.Itoa(i)
		name := "mcp__csgclaw__computer_use"
		if i == 0 {
			name = "mcp__other__computer_use"
		}
		output := image()
		images = append(images, output)
		messages = append(messages, map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"id": id, "function": map[string]any{"name": name}}}}, map[string]any{"role": "tool", "tool_call_id": id, "content": output})
	}
	trimChatDesktopHistory(messages)
	if user[0].(map[string]any)["type"] != "image_url" {
		t.Fatal("modified user attachment")
	}
	for i, parts := range images {
		if (parts[0].(map[string]any)["type"] == "text") != (i == 1 || i == 2) {
			t.Fatalf("wrong retention %d", i)
		}
	}
}

// Match native Codex's view_image output, including detail and tool call ID.
func viewImagePair(id, url string) []any {
	return []any{
		map[string]any{"type": "function_call", "name": "view_image", "call_id": id, "arguments": `{"path":"screen.png"}`},
		map[string]any{"type": "function_call_output", "call_id": id, "output": []any{
			map[string]any{"type": "input_image", "image_url": url, "detail": "high"},
			map[string]any{"type": "input_text", "text": "metadata"},
		}},
	}
}

func TestViewImageReplay(t *testing.T) {
	const url = "data:image/png;base64,AAAA"
	input := []any{map[string]any{"role": "user", "content": []any{map[string]any{"type": "input_image", "image_url": url}}}}
	for _, id := range []string{"foreign", "unmatched", "old", "latest"} {
		pair := viewImagePair(id, url)
		switch id {
		case "foreign":
			pair[0].(map[string]any)["namespace"] = "other"
		case "unmatched":
			pair = pair[1:]
		}
		input = append(input, pair...)
	}
	original, _ := json.Marshal(map[string]any{"type": "response.create", "response": map[string]any{"input": input}})
	rewritten, stats := rewriteResponsesWebsocketClientPayload(original, agent.AgentProfile{})
	if stats.Before != 2 || stats.After != 1 || stats.Duplicates != 1 || stats.Evicted != 0 || stats.BytesAfter != len(url) {
		t.Fatalf("stats %+v", stats)
	}
	if bytes.Count(original, []byte(url)) != 5 || bytes.Count(rewritten, []byte(url)) != 4 || bytes.Count(rewritten, []byte("metadata")) != 4 {
		t.Fatal("changed user content, metadata or unrelated images")
	}
	var got struct {
		Response struct {
			Input []struct {
				Output []struct{ Type, Detail string }
			}
		}
	}
	if err := json.Unmarshal(rewritten, &got); err != nil {
		t.Fatal(err)
	}
	if got.Response.Input[5].Output[0].Type != "input_text" || got.Response.Input[7].Output[0].Detail != "high" {
		t.Fatal("did not retain newest duplicate")
	}
}

func TestChatToolImagesShareBudget(t *testing.T) {
	const url = "data:image/png;base64,AAAA"
	var messages []any
	for i, name := range []string{"view_image", "mcp__csgclaw__browser_screenshot", "mcp__csgclaw__computer_use", "view_image", "view_image"} {
		id := strconv.Itoa(i)
		image := url
		if i > 2 {
			image = "https://example.invalid/current.png"
		}
		messages = append(messages, map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"id": id, "function": map[string]any{"name": name}}}},
			map[string]any{"role": "tool", "tool_call_id": id, "content": []any{map[string]any{"type": "image_url", "image_url": map[string]any{"url": image}}}})
	}
	stats := trimChatDesktopHistory(messages)
	if stats.Before != 5 || stats.After != 3 || stats.Duplicates != 2 {
		t.Fatalf("stats %+v", stats)
	}
	for i := 0; i < 5; i++ {
		part := messages[2*i+1].(map[string]any)["content"].([]any)[0].(map[string]any)
		if (part["type"] == "text") != (i < 2) {
			t.Fatalf("unexpected replacement at %d", i)
		}
	}
}

func TestToolImageBudgetAlwaysKeepsNewest(t *testing.T) {
	big := "data:image/png;base64," + strings.Repeat("B", 6<<20)
	input := append(viewImagePair("1", "data:image/png;base64,AAAA"), viewImagePair("2", big)...)
	stats := trimDesktopHistory(input)
	if stats.Evicted != 1 || stats.After != 1 || stats.BytesAfter != len(big) {
		t.Fatalf("stats %+v", stats)
	}
}

func TestViewImageWireBudget(t *testing.T) {
	for _, tc := range []struct{ count, images, total int }{{16, 25840000, 26764746}, {23, 38890000, 40014372}} {
		t.Run(strconv.Itoa(tc.count), func(t *testing.T) {
			if testing.Short() {
				t.Skip("large replay")
			}
			var input []any
			const prefix = "data:image/png;base64,"
			n := (tc.images/tc.count - len(prefix)) / 4 * 4
			for i := 0; i < tc.count; i++ {
				url := prefix + strings.Repeat(string(rune('A'+i)), n)
				input = append(input, viewImagePair(strconv.Itoa(i), url)...)
			}
			body, err := json.Marshal(map[string]any{"input": input, "instructions": ""})
			if err != nil {
				t.Fatal(err)
			}
			body = bytes.Replace(body, []byte(`"instructions":""`), []byte(`"instructions":"`+strings.Repeat("x", tc.total-len(body))+`"`), 1)
			if len(body) != tc.total {
				t.Fatal(len(body))
			}
			var sent int64
			svc := NewService(config.ModelConfig{}, nil)
			svc.gatewayClient.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
				defer req.Body.Close()
				wire, err := io.ReadAll(req.Body)
				if err != nil {
					return nil, err
				}
				sent = int64(len(wire))
				if sent != req.ContentLength || sent > 8<<20 || bytes.Count(wire, []byte(prefix)) != 3 || bytes.Count(wire, []byte("metadata")) != tc.count {
					t.Fatalf("unexpected replay: %d", sent)
				}
				return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
			})
			ctx := WithTaskProfile(t.Context(), openCSGTestProfile("https://example.invalid"))
			resp, err := svc.Responses(ctx, "agent", body)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if sent == 0 || bytes.Count(body, []byte(prefix)) != tc.count {
				t.Fatal("missing request or modified original")
			}
			t.Logf("replay %d images: %d -> %d bytes", tc.count, len(body), sent)
		})
	}
}

func TestReopeningEvictedImageKeepsReplayPrefix(t *testing.T) {
	replay := func(count int) ([]any, imageHistoryStats) {
		var input []any
		for i := 0; i < count; i++ {
			index := i
			if i == 9 {
				index = 0
			}
			input = append(input, viewImagePair(strconv.Itoa(i), "data:image/png;base64,AAA"+string(rune('A'+index)))...)
		}
		return input, trimDesktopHistory(input)
	}
	prefix, _ := replay(9)
	for n := 10; n <= 12; n++ {
		input, stats := replay(n)
		if !reflect.DeepEqual(prefix, input[:len(prefix)]) || stats.Evicted != 4 || stats.Duplicates != 0 || stats.After != n-4 {
			t.Fatalf("prefix changed after reopening frame 0 at count %d: %+v", n, stats)
		}
	}
	if _, stats := replay(13); stats.Evicted != 8 || stats.After != 5 {
		t.Fatalf("batch boundary: %+v", stats)
	}
}

func TestChatImageHistoryEmptyOuterNamespace(t *testing.T) {
	var messages []any
	for i, ns := range []string{"other", "mcp__csgclaw", "mcp__csgclaw"} {
		id := strconv.Itoa(i)
		fn := map[string]any{"name": "browser_screenshot", "namespace": ns}
		call := map[string]any{"id": id, "namespace": "", "function": fn}
		image := map[string]any{"type": "image_url", "image_url": map[string]any{"url": "data:image/png;base64,AAAA"}}
		messages = append(messages, map[string]any{"role": "assistant", "tool_calls": []any{call}}, map[string]any{"role": "tool", "tool_call_id": id, "content": []any{image}})
	}
	stats := trimChatDesktopHistory(messages)
	if stats.Before != 2 || stats.After != 1 || stats.Duplicates != 1 {
		t.Fatalf("namespace fallback: %+v", stats)
	}
}
