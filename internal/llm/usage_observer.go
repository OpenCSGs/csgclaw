package llm

import (
	"bytes"
	"csgclaw/internal/modelusage"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	maxUsageEventBytes     = maxResponsesSSEEventBytes
	maxDiagnosticJSONBytes = 1 << 20
	maxErrorUsageBytes     = 16 << 10
)

// Observe the upstream wire format before translation can synthesize zero
// counters. Observation never changes response bytes or delays streaming.
func observeResponseUsage(resp *http.Response, requestedStream bool, observer func(*modelusage.Usage)) {
	observeAttemptUsage(resp, requestedStream, observer, nil)
}

func observeAttemptUsage(resp *http.Response, requestedStream bool, observer func(*modelusage.Usage), attempt *usageAttempt) {
	if resp == nil {
		return
	}
	rejected := resp.StatusCode < 200 || resp.StatusCode >= 300
	if rejected {
		observer = nil
		requestedStream = false
		if attempt != nil {
			attempt.Status = "failed"
		}
	}
	if observer == nil && attempt == nil {
		return
	}
	contentType := strings.TrimSpace(resp.Header.Get("Content-Type"))
	stream := strings.HasPrefix(strings.ToLower(contentType), "text/event-stream")
	if contentType == "" {
		stream = requestedStream
	}
	limit := maxUsageEventBytes
	if rejected {
		stream, limit = false, maxErrorUsageBytes
	} else if !stream && observer == nil {
		limit = maxDiagnosticJSONBytes
	}
	resp.Body = &usageObservedBody{ReadCloser: resp.Body, stream: stream, observer: observer, attempt: attempt, limit: limit}
}

type usageObservedBody struct {
	io.ReadCloser
	mu               sync.Mutex
	settled          bool
	attempt          *usageAttempt
	chatFinished     bool
	stream           bool
	data             []byte
	lineStart, limit int
	droppedLine      bool
	skipping         bool
	oversized        bool
	usage            *modelusage.Usage
	messageUsage     map[string]any
	messageDelta     bool
	observer         func(*modelusage.Usage)
}

func (b *usageObservedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.mu.Lock()
	if n > 0 && !b.settled {
		b.inspect(p[:n])
	}
	if err != nil && !b.settled {
		if b.stream {
			b.consumeLine()
			b.consumeEvent()
		} else if !b.skipping && !b.parseJSON() && b.attempt != nil && b.attempt.Status == "" {
			b.attempt.Status = "interrupted"
		}
		status := "completed"
		if err == io.EOF && b.oversized && !b.chatFinished {
			status = "unmeasured"
		} else if err != io.EOF || (b.stream && !b.chatFinished) {
			status = "interrupted"
		}
		b.report(status, err == io.EOF && b.usage != nil)
	}
	b.mu.Unlock()
	return n, err
}

func (b *usageObservedBody) Close() error {
	err := b.ReadCloser.Close()
	b.mu.Lock()
	// A decoder can finish a complete object without requesting EOF.
	// The legacy callback still requires EOF for ordinary JSON.
	status := "interrupted"
	if !b.settled && !b.stream && b.attempt != nil && !b.skipping && b.parseJSON() {
		status = "completed"
	}
	b.report(status, false)
	b.mu.Unlock()
	return err
}

func (b *usageObservedBody) parseJSON() bool {
	var event map[string]any
	if json.Unmarshal(b.data, &event) != nil || event == nil {
		return false
	}
	b.observe(event)
	if b.observer != nil {
		b.usage = reportedUsage(event)
	}
	return true
}

// Read and Close hold mu. The first terminal signal freezes both records.
func (b *usageObservedBody) report(status string, complete bool) {
	if b.settled {
		return
	}
	b.settled = true
	b.data, b.messageUsage = nil, nil
	if b.attempt != nil {
		b.attempt.finish(status)
	}
	if b.observer != nil {
		if complete {
			b.observer(b.usage)
		} else {
			b.observer(nil)
		}
	}
}

func (b *usageObservedBody) observe(event map[string]any) {
	if b.attempt == nil {
		return
	}
	b.attempt.observe(event, "")
	for _, key := range []string{"response", "message"} {
		if nested, ok := event[key].(map[string]any); ok {
			b.attempt.observe(nested, key+".")
		}
	}
}

func (b *usageObservedBody) inspect(chunk []byte) {
	if !b.stream {
		if !b.skipping && len(chunk) <= b.limit-len(b.data) {
			b.data = append(b.data, chunk...)
		} else {
			b.data = nil
			b.skipping, b.oversized = true, true
		}
		return
	}
	// Compact data lines in place so a large event needs only one buffer.
	for len(chunk) > 0 && !b.settled {
		line, rest, newline := bytes.Cut(chunk, []byte{'\n'})
		if b.skipping {
			b.droppedLine = b.droppedLine || len(bytes.TrimSpace(line)) > 0
		} else if len(line) > b.limit-len(b.data) {
			b.data, b.lineStart = nil, 0
			b.skipping, b.oversized, b.droppedLine = true, true, true
		} else {
			b.data = append(b.data, line...)
		}
		if !newline {
			break
		}
		b.consumeLine()
		chunk = rest
	}
}

func (b *usageObservedBody) consumeLine() {
	if b.settled {
		return
	}
	line := bytes.TrimSpace(b.data[b.lineStart:])
	b.data = b.data[:b.lineStart]
	if len(line) == 0 && !b.droppedLine {
		b.consumeEvent()
	} else if !b.skipping && bytes.HasPrefix(line, []byte("data:")) {
		payload := bytes.TrimSpace(line[5:])
		if len(b.data) > 0 {
			b.data = append(b.data, '\n')
		}
		b.data = append(b.data, payload...)
	}
	b.lineStart, b.droppedLine = len(b.data), false
}

// Count model output, not SSE keepalives, metadata or role-only chunks.
func hasModelDelta(event map[string]any) bool {
	kind, _ := event["type"].(string)
	if strings.HasPrefix(kind, "response.") && strings.HasSuffix(kind, ".delta") {
		text, _ := event["delta"].(string)
		return text != ""
	}
	if kind == "content_block_delta" {
		delta, _ := event["delta"].(map[string]any)
		for _, key := range []string{"text", "thinking", "partial_json"} {
			if v, _ := delta[key].(string); v != "" {
				return true
			}
		}
	}
	choices, _ := event["choices"].([]any)
	for _, item := range choices {
		choice, _ := item.(map[string]any)
		delta, _ := choice["delta"].(map[string]any)
		for _, key := range []string{"content", "reasoning_content", "reasoning"} {
			if v, _ := delta[key].(string); v != "" {
				return true
			}
		}
		if calls, _ := delta["tool_calls"].([]any); len(calls) > 0 {
			return true
		}
	}
	return false
}

func (b *usageObservedBody) consumeEvent() {
	defer func() { b.data = b.data[:0]; b.skipping = false }()
	if b.settled || b.skipping {
		return
	}
	if bytes.Equal(b.data, []byte("[DONE]")) {
		b.report("completed", b.usage != nil)
		return
	}
	var event map[string]any
	if json.Unmarshal(b.data, &event) != nil {
		return
	}
	if a := b.attempt; a != nil && !a.started.IsZero() && a.FirstDeltaMS == nil && hasModelDelta(event) {
		ms := time.Since(a.started).Milliseconds()
		a.FirstDeltaMS = &ms
	}
	b.observe(event)
	if choices, ok := event["choices"].([]any); ok {
		for _, item := range choices {
			choice, _ := item.(map[string]any)
			if reason, _ := choice["finish_reason"].(string); reason != "" {
				b.chatFinished = true
			}
		}
	}
	kind, _ := event["type"].(string)
	switch kind {
	case "message_start":
		if b.observer == nil {
			return
		}
		message, _ := event["message"].(map[string]any)
		b.messageUsage, _ = message["usage"].(map[string]any)
	case "message_delta":
		if b.observer == nil {
			return
		}
		if usage, ok := event["usage"].(map[string]any); ok {
			if b.messageUsage == nil {
				b.messageUsage = make(map[string]any)
			}
			for k, v := range usage {
				b.messageUsage[k] = v
			}
			_, b.messageDelta = modelusage.Number(usage["output_tokens"])
		}
	case "message_stop":
		b.usage = modelusage.Parse(b.messageUsage, "")
		if !b.messageDelta {
			b.usage = nil
		}
		b.report("completed", b.usage != nil)
	case "response.completed", "response.incomplete":
		b.usage = reportedUsage(event)
		b.report(strings.TrimPrefix(kind, "response."), b.usage != nil)
	case "error", "response.failed":
		b.report("failed", false)
	default:
		if usage, ok := event["usage"].(map[string]any); ok {
			b.usage = modelusage.Parse(usage, "")
		}
	}
}

func reportedUsage(response map[string]any) *modelusage.Usage {
	if nested, ok := response["response"].(map[string]any); ok {
		response = nested
	}
	usage, _ := response["usage"].(map[string]any)
	return modelusage.Parse(usage, "")
}
