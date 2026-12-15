package apiclient

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"strings"
)

type AgentResponseInput struct {
	Input           string `json:"input"`
	Extra           string `json:"extra,omitempty"`
	ExtraType       string `json:"extra_type,omitempty"`
	Model           string `json:"model,omitempty"`
	ReasoningEffort string `json:"reasoning_effort,omitempty"`
	Stream          bool   `json:"stream"`
}

type AgentResponseEvent struct {
	Type  string `json:"type"`
	Delta struct {
		Type       string `json:"type"`
		Text       string `json:"text"`
		StopReason string `json:"stop_reason"`
	} `json:"delta"`
	ContentBlock struct {
		Type string `json:"type"`
		Name string `json:"name"`
	} `json:"content_block"`
	Error struct {
		Message string `json:"message"`
	} `json:"error"`
}

func (c *Client) StreamAgentResponse(ctx context.Context, agent, session string, input AgentResponseInput, handle func(AgentResponseEvent) error) error {
	input.Stream = true
	payload, err := json.Marshal(input)
	if err != nil {
		return err
	}
	path := "/api/v1/agents/" + url.PathEscape(agent) + "/sessions/" + url.PathEscape(session) + "/responses"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint+path, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	if c.callerAgentID != "" {
		req.Header.Set("X-CSGClaw-Caller-Agent", c.callerAgentID)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ExtractAPIError(resp)
	}
	mediaType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if mediaType != "text/event-stream" {
		return fmt.Errorf("expected an Agent event stream, received %q", mediaType)
	}
	return readAgentResponseEvents(resp, handle)
}

func readAgentResponseEvents(resp *http.Response, handle func(AgentResponseEvent) error) error {
	const maxEventBytes = 8 << 20
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 8192), maxEventBytes)
	var data []byte
	var stopReason string
	for scanner.Scan() {
		line := scanner.Bytes()
		if value, ok := bytes.CutPrefix(line, []byte("data:")); ok {
			value = bytes.TrimPrefix(value, []byte(" "))
			if len(data)+len(value)+1 > maxEventBytes {
				return fmt.Errorf("Agent event exceeds %d bytes", maxEventBytes)
			}
			data = append(append(data, value...), '\n')
			continue
		}
		if len(line) != 0 || len(data) == 0 {
			continue
		}

		var event AgentResponseEvent
		if err := json.Unmarshal(data, &event); err != nil {
			return fmt.Errorf("decode Agent event: %w", err)
		}
		data = data[:0]
		switch event.Type {
		case "error":
			message := strings.TrimSpace(event.Error.Message)
			if message == "" {
				message = "Agent turn failed"
			}
			return fmt.Errorf("%s", message)
		case "message_delta":
			if event.Delta.StopReason != "" {
				stopReason = event.Delta.StopReason
			}
		case "message_stop":
			if stopReason != "end_turn" {
				return fmt.Errorf("Agent turn ended with stop reason %q", stopReason)
			}
			return nil
		}
		if err := handle(event); err != nil {
			return err
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	return fmt.Errorf("Agent stream ended before the turn completed")
}
