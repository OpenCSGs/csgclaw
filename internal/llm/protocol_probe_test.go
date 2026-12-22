package llm

import (
	"encoding/json"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
	_ "github.com/router-for-me/CLIProxyAPI/v8/sdk/translator/builtin"
)

func TestProbeTranslators(t *testing.T) {
	pairs := [][2]translator.Format{
		{translator.FormatClaude, translator.FormatOpenAI},
		{translator.FormatOpenAI, translator.FormatClaude},
		{translator.FormatClaude, translator.FormatOpenAIResponse},
		{translator.FormatClaude, translator.FormatClaude},
	}
	for _, p := range pairs {
		t.Logf("req %s->%s = %v", p[0], p[1], translator.HasRequestTransformer(p[0], p[1]))
	}
	body, _ := json.Marshal(map[string]any{
		"model":      "m",
		"max_tokens": 16,
		"stream":     true,
		"messages":   []map[string]any{{"role": "user", "content": "hi"}},
	})
	out := translator.TranslateRequest(translator.FormatClaude, translator.FormatOpenAI, "m", body, true)
	t.Logf("claude->openai request: %s", out)
	line := []byte(`data: {"id":"c1","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"content":"hello"},"finish_reason":null}]}`)
	var state any
	chunks := translator.TranslateStream(t.Context(), translator.FormatOpenAI, translator.FormatClaude, "m", body, out, line, &state)
	for _, c := range chunks {
		t.Logf("stream chunk: %s", c)
	}
}
