package llm

import (
	"strconv"
	"strings"
	"testing"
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
		output := []any{map[string]any{"type": "input_image", "image_url": "data:image/png;base64,AA=="}, map[string]any{"type": "input_text", "text": "metadata"}}
		input = append(input, call, map[string]any{"type": "function_call_output", "call_id": call["call_id"], "output": output})
		images = append(images, output)
	}
	trimDesktopHistory(input[:24])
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
