package modelusage

import (
	"encoding/json"
	"testing"
)

func TestProviderUsage(t *testing.T) {
	for _, tc := range []struct {
		name, raw                        string
		input, output, cached, reasoning int64
	}{
		{"opencsg-chat", `{"completion_tokens":144,"completion_tokens_details":{"reasoning_tokens":140,"text_tokens":144},"prompt_tokens":14,"prompt_tokens_details":{"cached_tokens":0,"text_tokens":14},"total_tokens":158}`, 14, 144, 0, 140},
		{"opencsg-responses", `{"input_tokens":50,"input_tokens_details":{"cached_tokens":0},"output_tokens":139,"output_tokens_details":{"reasoning_tokens":135},"total_tokens":189,"x_details":[{"input_tokens":50,"output_tokens":139,"total_tokens":189}]}`, 50, 139, 0, 135},
		{"opencsg-messages-final", `{"input_tokens":14,"output_tokens":164}`, 14, 164, 0, 0},
		{"anthropic-cache", `{"input_tokens":10,"output_tokens":20,"cache_read_input_tokens":100,"cache_creation_input_tokens":50}`, 160, 20, 100, 0},
		{"codex", `{"inputTokens":1000,"outputTokens":220,"totalTokens":1220,"cachedInputTokens":400,"reasoningOutputTokens":100}`, 1000, 220, 400, 100},
		{"dsh", `{"inputTokens":10,"outputTokens":20,"totalTokens":180,"cacheReadTokens":100,"cacheWriteTokens":50}`, 160, 20, 100, 0},
		{"dsh-no-total", `{"inputTokens":10,"outputTokens":20,"cacheReadTokens":100,"cacheWriteTokens":50}`, 160, 20, 100, 0},
		{"zero", `{"prompt_tokens":0,"completion_tokens":0,"total_tokens":0}`, 0, 0, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var raw map[string]any
			if err := json.Unmarshal([]byte(tc.raw), &raw); err != nil {
				t.Fatal(err)
			}
			u := Parse(raw, "auto")
			if u == nil || !u.Known || u.Input != tc.input || u.Output != tc.output || u.Total != tc.input+tc.output || u.Cached != tc.cached || u.Reasoning != tc.reasoning {
				t.Fatalf("usage=%+v", u)
			}
		})
	}
	for _, raw := range []string{`{}`, `{"input_tokens":-1,"output_tokens":1}`, `{"input_tokens":1.5,"output_tokens":1}`, `{"input_tokens":5,"output_tokens":3,"total_tokens":7}`, `{"input_tokens":0,"output_tokens":0,"output_tokens_details":{"reasoning_tokens":4}}`} {
		var v map[string]any
		_ = json.Unmarshal([]byte(raw), &v)
		if Parse(v, "") != nil {
			t.Fatalf("accepted %s", raw)
		}
	}
}

func TestReportedUsagePresence(t *testing.T) {
	var r Reported
	r.Observe(map[string]any{"prompt_tokens": 1000, "completion_tokens": 0}, "usage.")
	if r.Cached != nil || r.CacheRatio() != nil || r.Output == nil || r.Output.Value != 0 || r.Output.Source != "usage.completion_tokens" {
		t.Fatalf("missing vs zero: %+v", r)
	}
	for _, n := range []int{0, 800} {
		r.Observe(map[string]any{"prompt_tokens_details": map[string]any{"cached_tokens": n}}, "usage.")
		if r.Cached == nil || r.Cached.Source != "usage.prompt_tokens_details.cached_tokens" || *r.InputTotal() != 1000 || r.CacheRatio() == nil || *r.CacheRatio() != float64(n)/1000 {
			t.Fatalf("cached=%d: %+v", n, r)
		}
	}
	r.Observe(map[string]any{"cache_read_input_tokens": 800, "total_tokens": 1000}, "usage.")
	if r.InputTotal() != nil || r.CacheRatio() != nil || r.Cached != nil {
		t.Fatal("mixed cache families across snapshots")
	}
	var partial Reported
	partial.Observe(map[string]any{"input_tokens": -1, "cache_read_input_tokens": 10, "total_tokens": 20}, "usage.")
	if partial.InputTotal() != nil || partial.CacheRatio() != nil || partial.Output != nil || partial.Cached == nil {
		t.Fatalf("partial: %+v", partial)
	}
}

func TestReportedUsageCacheFamilies(t *testing.T) {
	for _, output := range []any{5, nil} {
		var r Reported
		r.Observe(map[string]any{"input_tokens": 200, "output_tokens": output, "cache_read_input_tokens": 800, "total_tokens": 205}, "message.usage.")
		if r.InputTotal() == nil || *r.InputTotal() != 1000 || r.CacheRatio() == nil || *r.CacheRatio() != 0.8 || r.Total.Value != 205 {
			t.Fatal(r)
		}
		r.Observe(map[string]any{"cache_creation_input_tokens": 100}, "usage.")
		if *r.InputTotal() != 1100 {
			t.Fatal(r)
		}
	}
	var mixed Reported
	mixed.Observe(map[string]any{"input_tokens": 1000, "cache_read_input_tokens": 800, "input_tokens_details": map[string]any{"cached_tokens": 800}}, "usage.")
	mixed.Observe(map[string]any{"cache_read_input_tokens": 1}, "usage.")
	if mixed.InputTotal() != nil || mixed.CacheRatio() != nil || mixed.Cached != nil {
		t.Fatal(mixed)
	}
}

func TestReportedUsageCacheWrites(t *testing.T) {
	var subset Reported
	subset.Observe(map[string]any{"input_tokens": 1000, "cache_creation_input_tokens": 100}, "usage.")
	subset.Observe(map[string]any{"input_tokens_details": map[string]any{"cached_tokens": 800}}, "usage.")
	if subset.CacheWrite == nil || subset.CacheWrite.Value != 100 || subset.CacheWrite.Source != "usage.cache_creation_input_tokens" || subset.InputTotal() == nil || *subset.InputTotal() != 1000 || subset.CacheRatio() == nil || *subset.CacheRatio() != 0.8 {
		t.Fatal(subset)
	}
	var separate Reported
	separate.Observe(map[string]any{"inputTokens": 100, "cacheReadInputTokens": 800, "cacheWriteInputTokens": 100}, "usage.")
	if separate.Cached == nil || separate.Cached.Source != "usage.cacheReadInputTokens" || separate.CacheWrite == nil || separate.CacheWrite.Source != "usage.cacheWriteInputTokens" || *separate.InputTotal() != 1000 || *separate.CacheRatio() != 0.8 {
		t.Fatal(separate)
	}
}

func TestReportedUsageAmbiguousPromptCache(t *testing.T) {
	for _, key := range []string{"cache_read_input_tokens", "cacheWriteTokens"} {
		var r Reported
		r.Observe(map[string]any{"prompt_tokens": 1000, key: 800}, "usage.")
		counter := r.Cached
		if key == "cacheWriteTokens" {
			counter = r.CacheWrite
		}
		if counter == nil || counter.Source != "usage."+key || counter.Value != 800 || r.Input.Value != 1000 || r.Input.Source != "usage.prompt_tokens" || r.InputTotal() != nil || r.CacheRatio() != nil {
			t.Fatal(r)
		}
	}
	var r Reported
	r.Observe(map[string]any{"inputTokens": 200, "cacheReadTokens": 800}, "usage.")
	r.Observe(map[string]any{"prompt_tokens": 1000}, "usage.")
	if r.InputTotal() != nil || r.CacheRatio() != nil {
		t.Fatal(r)
	}
}

func TestResponsesDoesNotResolveAmbiguousCacheInput(t *testing.T) {
	raw := map[string]any{"prompt_tokens": 100, "completion_tokens": 10, "cache_read_input_tokens": 50}
	converted := Responses(raw)
	if converted == nil || converted["input_tokens_details"] != nil {
		t.Fatal("ambiguous cache converted to a subset")
	}
}
