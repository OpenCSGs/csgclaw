package llm

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"unicode/utf8"

	"csgclaw/internal/modelpreset"
	"csgclaw/internal/modelprovider"
)

const anthropicDescriptionMaxTokens = 4096

// CompleteDescription uses the selected Agent model without a runtime session or tools.
func (s *Service) CompleteDescription(ctx context.Context, agentID, prompt string, source json.RawMessage) (string, error) {
	profile, err := s.resolveProfile(ctx, agentID)
	if err != nil {
		return "", err
	}
	profile.RequestOptions = nil
	profile.ReasoningEffort = ""
	profile.EnableFastMode = false
	request := map[string]any{
		"messages": []map[string]string{
			{"role": "system", "content": prompt},
			{"role": "user", "content": string(source)},
		},
		"stream": false,
	}
	if profile.APIProtocol == modelpreset.AnthropicMessages {
		// Anthropic Messages requires max_tokens; without an explicit budget the
		// translator defaults to 32000 for unregistered models, which exceeds
		// lower ceilings enforced by some Anthropic-compatible endpoints.
		request["max_completion_tokens"] = anthropicDescriptionMaxTokens
	}
	payload, err := json.Marshal(request)
	if err != nil {
		return "", err
	}
	body, status, _, err := s.ChatCompletions(WithTaskProfile(ctx, profile), agentID, payload)
	if err != nil {
		return "", err
	}
	if status != http.StatusOK {
		return "", &HTTPError{Status: status, Code: modelprovider.UpstreamErrorCodeForResponse(status, body)}
	}
	var response struct {
		Choices []struct {
			FinishReason string `json:"finish_reason"`
			Message      struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(body, &response); err == nil && len(response.Choices) > 0 {
		choice := response.Choices[0]
		text := strings.TrimSpace(choice.Message.Content)
		if choice.FinishReason != "length" && choice.FinishReason != "content_filter" && choice.FinishReason != "tool_calls" && text != "" && utf8.RuneCountInString(text) <= 1000 {
			return text, nil
		}
	}
	return "", &HTTPError{Status: http.StatusBadGateway, Message: "Model returned an invalid description"}
}
