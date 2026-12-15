package modelprovider

import (
	"bufio"
	"bytes"
	"context"
	"csgclaw/internal/modelcap"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type openAIModelsResponse struct {
	HasMore bool `json:"has_more"`
	Data    []struct {
		ID              string          `json:"id"`
		ContextWindow   int64           `json:"context_window"`
		ContextLength   int64           `json:"context_length"`
		MaxOutputTokens json.RawMessage `json:"max_output_tokens"`
		Task            any             `json:"task"`
		Tasks           any             `json:"tasks"`
		Domain          string          `json:"domain"`
		APISupported    json.RawMessage `json:"api_supported"`
		SupportedAPIs   json.RawMessage `json:"supported_apis"`
		Modalities      struct {
			Input  []string `json:"input_modalities"`
			Output []string `json:"output_modalities"`
		} `json:"modalities"`
		Availability *struct {
			IsAvailable *bool `json:"is_available"`
		} `json:"availability"`
		Metadata struct {
			Tasks        any             `json:"tasks"`
			AutoRouting  json.RawMessage `json:"auto_routing"`
			Capabilities struct {
				Video modelcap.VideoGeneration `json:"video"`
			} `json:"capabilities"`
		} `json:"metadata"`
	} `json:"data"`
}

type openAIResponsesProbeResponse struct {
	Object string `json:"object"`
	ID     string `json:"id"`
	Status string `json:"status"`
}

type openAIChatCompletionsProbeResponse struct {
	Choices []struct {
		Message struct {
			Role    string `json:"role"`
			Content any    `json:"content"`
		} `json:"message"`
		FinishReason any `json:"finish_reason"`
	} `json:"choices"`
}

var ErrResponsesAPIUnsupported = errors.New("responses API unsupported")

type ResponsesAPIStatusError struct {
	Operation  string
	BaseURL    string
	Status     string
	StatusCode int
	Body       string
}

func (e *ResponsesAPIStatusError) Error() string {
	operation := strings.TrimSpace(e.Operation)
	if operation == "" {
		operation = "responses"
	}
	msg := fmt.Sprintf("request %s from %s: status %s", operation, e.BaseURL, e.Status)
	if strings.TrimSpace(e.Body) != "" {
		msg += ": " + strings.TrimSpace(e.Body)
	}
	return msg
}

func (e *ResponsesAPIStatusError) Is(target error) bool {
	return target == ErrResponsesAPIUnsupported && strings.TrimSpace(e.Operation) != "chat completions" && ResponsesEndpointUnsupported(e.StatusCode, []byte(e.Body))
}

func (e *ResponsesAPIStatusError) Code() string {
	return UpstreamErrorCodeForResponse(e.StatusCode, []byte(e.Body))
}

func (e *ResponsesAPIStatusError) UserMessage() string {
	return FriendlyUpstreamErrorMessage(e.StatusCode, e.Code())
}

func ListOpenAIModels(ctx context.Context, baseURL, apiKey string) ([]string, error) {
	return ListOpenAIModelsWithClient(ctx, &http.Client{Timeout: 2 * time.Second}, baseURL, apiKey, nil)
}

func ListOpenAIModelsWithClient(ctx context.Context, client *http.Client, baseURL, apiKey string, headers map[string]string) ([]string, error) {
	directory, err := ListOpenAIModelDirectoryWithClient(ctx, client, baseURL, apiKey, headers)
	if err != nil {
		return nil, err
	}
	if len(directory.Models) == 0 {
		return nil, &UpstreamRequestError{Operation: "decode models response", BaseURL: baseURL, Err: errors.New("no text models returned")}
	}
	return directory.Models, nil
}

// ListOpenAIModelDirectoryWithClient separates declared image generation tasks
// from chat models without probing or generating images.
func ListOpenAIModelDirectoryWithClient(ctx context.Context, client *http.Client, baseURL, apiKey string, headers map[string]string) (ModelDiscoveryResult, error) {
	return listOpenAIModelDirectoryWithClient(ctx, client, baseURL, apiKey, headers, false)
}

// ListOpenCSGModelDirectoryWithClient extends the OpenAI-compatible model
// directory with OpenCSG's plural tasks field.
func ListOpenCSGModelDirectoryWithClient(ctx context.Context, client *http.Client, baseURL, apiKey string, headers map[string]string) (ModelDiscoveryResult, error) {
	catalogHeaders, _ := openCSGCatalogHeaders(headers)
	return listOpenAIModelDirectoryWithClient(ctx, client, baseURL, apiKey, catalogHeaders, true)
}

func listOpenAIModelDirectoryWithClient(ctx context.Context, client *http.Client, baseURL, apiKey string, headers map[string]string, includePluralTasks bool) (ModelDiscoveryResult, error) {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		return ModelDiscoveryResult{}, fmt.Errorf("base URL is required")
	}
	if client == nil {
		client = &http.Client{Timeout: 2 * time.Second}
	}

	resp, err := requestOpenAIModels(ctx, client, baseURL+"/models", apiKey, headers)
	if err != nil {
		return ModelDiscoveryResult{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return ModelDiscoveryResult{}, &ResponsesAPIStatusError{
			Operation:  "models",
			BaseURL:    baseURL,
			Status:     resp.Status,
			StatusCode: resp.StatusCode,
			Body:       strings.TrimSpace(string(errBody)),
		}
	}

	var payload openAIModelsResponse
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return ModelDiscoveryResult{}, &UpstreamRequestError{Operation: "decode models response", BaseURL: baseURL, Err: err}
	}

	return openAIModelDirectoryFromResponse(payload, baseURL, includePluralTasks)
}

func openAIModelDirectoryFromResponse(payload openAIModelsResponse, baseURL string, openCSG bool) (ModelDiscoveryResult, error) {
	metadata := make(map[string]modelcap.Metadata)
	models := make([]string, 0, len(payload.Data))
	imageModels := []string{}
	imageMetadata := make(map[string]modelcap.ImageGeneration)
	videoModels := []string{}
	speechModels := []string{}
	videoMetadata := make(map[string]modelcap.VideoGeneration)
	visionModels := []string{}
	seen := make(map[string]struct{}, len(payload.Data))
	var autoRouting openCSGAutoRouting
	hasModelID := false
	for _, item := range payload.Data {
		id := strings.TrimSpace(item.ID)
		if id == "" {
			continue
		}
		hasModelID = true
		if item.Availability != nil && item.Availability.IsAvailable != nil && !*item.Availability.IsAvailable {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		m := modelcap.Metadata{ContextWindow: item.ContextWindow}
		if m.ContextWindow == 0 {
			m.ContextWindow = item.ContextLength
		}
		if m.Validate() != nil {
			m.ContextWindow = 0
		}
		var outputLimit int64
		if json.Unmarshal(item.MaxOutputTokens, &outputLimit) == nil && outputLimit > 0 {
			m.MaxOutputTokens = outputLimit
		}
		if m != (modelcap.Metadata{}) {
			metadata[id] = m
		}
		var declaredTasks any = item.Task
		if openCSG {
			declaredTasks = append(taskValues(item.Task), taskValues(item.Tasks)...)
			if id == OpenCSGAutoModel {
				var candidate openCSGAutoRouting
				if json.Unmarshal(item.Metadata.AutoRouting, &candidate) == nil {
					autoRouting = candidate
				}
			}
		}
		imageTasks := append(taskValues(item.Task), taskValues(item.Tasks)...)
		imageTasks = append(imageTasks, taskValues(item.Metadata.Tasks)...)
		capabilities, isImage := imageGenerationCapabilities(imageTasks)
		if strings.EqualFold(item.Domain, "ImageGeneration") || hasModality(item.Modalities.Output, "image") {
			isImage = true
			capabilities.TextToImage = capabilities.TextToImage || hasModality(item.Modalities.Input, "text")
			capabilities.ImageToImage = capabilities.ImageToImage || hasModality(item.Modalities.Input, "image")
		}
		legacyGPTImage := !isImage && !taskPresent(declaredTasks) && IsGPTImageModel(id)
		if !legacyGPTImage && capabilities == (modelcap.ImageGeneration{}) && (isImage || !taskPresent(declaredTasks)) {
			capabilities = KnownImageGenerationModes(id)
			isImage = isImage || capabilities != (modelcap.ImageGeneration{})
		}
		if capabilities != (modelcap.ImageGeneration{}) {
			imageMetadata[id] = capabilities
		}
		if isImage || legacyGPTImage {
			imageModels = append(imageModels, id)
		}
		if taskSupportsVideoGeneration(declaredTasks) {
			videoModels = append(videoModels, id)
			if capabilities := item.Metadata.Capabilities.Video.Normalized(); len(capabilities.Sizes) > 0 || len(capabilities.Seconds) > 0 {
				videoMetadata[id] = capabilities
			}
		}
		if taskSupportsVisionInput(declaredTasks) || hasModality(item.Modalities.Input, "image") && hasModality(item.Modalities.Output, "text") {
			visionModels = append(visionModels, id)
		}
		if isSpeechRecognitionModel(id, imageTasks) || hasModality(item.Modalities.Input, "audio") && !hasModality(item.Modalities.Input, "text") && hasModality(item.Modalities.Output, "text") {
			speechModels = append(speechModels, id)
			continue
		}
		chatTasks := declaredTasks
		if isImage {
			chatTasks = imageTasks
		}
		switch strings.ToLower(item.Domain) {
		case "embedding", "audio", "videogeneration", "3dgeneration":
			continue
		}
		if taskSupportsTextGeneration(chatTasks) || hasModality(item.Modalities.Output, "text") ||
			(!isImage && !taskPresent(chatTasks) && len(item.Modalities.Output) == 0) {
			models = append(models, id)
		}
	}
	if payload.Data == nil || (len(payload.Data) > 0 && !hasModelID) {
		return ModelDiscoveryResult{}, &UpstreamRequestError{Operation: "decode models response", BaseURL: baseURL, Err: errors.New("no models returned")}
	}
	return ModelDiscoveryResult{ResolvedBaseURL: baseURL, Models: autoRouting.addModels(models, metadata), ImageModels: imageModels, ImageMetadata: imageMetadata, VideoModels: videoModels, SpeechModels: speechModels, VisionModels: visionModels, ModelMetadata: metadata, VideoMetadata: videoMetadata}, nil
}

func hasModality(modalities []string, want string) bool {
	for _, value := range modalities {
		if strings.EqualFold(value, want) {
			return true
		}
	}
	return false
}

func taskPresent(task any) bool {
	switch value := task.(type) {
	case string:
		return strings.TrimSpace(value) != ""
	case []any:
		return len(value) > 0
	case []string:
		return len(value) > 0
	default:
		return task != nil
	}
}

func taskSupportsTextGeneration(task any) bool {
	for _, value := range taskValues(task) {
		if strings.EqualFold(strings.TrimSpace(value), "text-generation") {
			return true
		}
	}
	return false
}

func taskSupportsVisionInput(task any) bool {
	values := taskValues(task)
	for _, value := range values {
		switch strings.ToLower(strings.TrimSpace(value)) {
		case "image-text-to-text", "image-to-text", "vision":
			return true
		}
	}
	return false
}

func taskValues(task any) []string {
	var raw []string
	switch value := task.(type) {
	case string:
		raw = strings.Split(value, ",")
	case []any:
		for _, entry := range value {
			if text, ok := entry.(string); ok {
				raw = append(raw, text)
			}
		}
	case []string:
		raw = append(raw, value...)
	}
	values := make([]string, 0, len(raw))
	for _, value := range raw {
		if value = strings.TrimSpace(value); value != "" {
			values = append(values, value)
		}
	}
	return values
}

func requestOpenAIModels(ctx context.Context, client *http.Client, modelsURL, apiKey string, headers map[string]string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, modelsURL, nil)
	if err != nil {
		return nil, fmt.Errorf("build models request: %w", err)
	}
	if apiKey = strings.TrimSpace(apiKey); apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	for key, value := range headers {
		key = strings.TrimSpace(key)
		if key == "" || strings.EqualFold(key, "authorization") || strings.EqualFold(key, "content-type") {
			continue
		}
		req.Header.Set(key, value)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, &UpstreamRequestError{Operation: "request models", BaseURL: modelsURL, Err: err}
	}
	return resp, nil
}

func CheckResponsesAPI(ctx context.Context, baseURL, apiKey, modelID string, headers map[string]string) error {
	return CheckResponsesAPIWithClient(ctx, &http.Client{Timeout: modelProbeTimeout}, baseURL, apiKey, modelID, headers)
}

func CheckChatCompletionsAPI(ctx context.Context, baseURL, apiKey, modelID string, headers map[string]string) error {
	return CheckChatCompletionsAPIWithClient(ctx, &http.Client{Timeout: modelProbeTimeout}, baseURL, apiKey, modelID, headers)
}

func CheckResponsesOrChatCompletionsAPI(ctx context.Context, baseURL, apiKey, modelID string, headers map[string]string) error {
	return CheckResponsesOrChatCompletionsAPIWithClient(ctx, &http.Client{Timeout: modelProbeTimeout}, baseURL, apiKey, modelID, headers)
}

func CheckResponsesOrChatCompletionsAPIWithClient(ctx context.Context, client *http.Client, baseURL, apiKey, modelID string, headers map[string]string) error {
	err := CheckResponsesAPIWithClient(ctx, client, baseURL, apiKey, modelID, headers)
	if err == nil {
		return nil
	}
	if !errors.Is(err, ErrResponsesAPIUnsupported) {
		return err
	}
	if chatErr := CheckChatCompletionsAPIWithClient(ctx, client, baseURL, apiKey, modelID, headers); chatErr != nil {
		return fmt.Errorf("responses API is unsupported and chat completions fallback is unavailable: %w", chatErr)
	}
	return nil
}

func CheckResponsesAPIWithClient(ctx context.Context, client *http.Client, baseURL, apiKey, modelID string, headers map[string]string) error {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	modelID = strings.TrimSpace(modelID)
	if baseURL == "" {
		return fmt.Errorf("base URL is required")
	}
	if modelID == "" {
		return fmt.Errorf("model ID is required")
	}
	if client == nil {
		client = &http.Client{Timeout: modelProbeTimeout}
	}

	payload := map[string]any{
		"model":             modelID,
		"input":             "Reply with exactly: OK",
		"store":             false,
		"stream":            true,
		"max_output_tokens": 128,
		// Mirror an agent's function-enabled request: some gateways forward
		// parallel_tool_calls to Chat Completions even when tools are absent.
		// The declared tool is never executed during this connectivity probe.
		"tools": []any{map[string]any{
			"type":        "function",
			"name":        "csgclaw_probe",
			"description": "Unused connectivity probe tool.",
			"parameters": map[string]any{
				"type":       "object",
				"properties": map[string]any{},
			},
		}},
		"tool_choice":         "none",
		"parallel_tool_calls": false,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("encode responses probe request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/responses", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("build responses probe request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	if apiKey = strings.TrimSpace(apiKey); apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	for key, value := range headers {
		key = strings.TrimSpace(key)
		if key == "" || strings.EqualFold(key, "authorization") || strings.EqualFold(key, "content-type") {
			continue
		}
		req.Header.Set(key, value)
	}

	resp, err := client.Do(req)
	if err != nil {
		return &UpstreamRequestError{Operation: "request responses", BaseURL: baseURL, Err: err}
	}
	defer resp.Body.Close()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return &ResponsesAPIStatusError{
			Operation:  "responses",
			BaseURL:    baseURL,
			Status:     resp.Status,
			StatusCode: resp.StatusCode,
			Body:       strings.TrimSpace(string(errBody)),
		}
	}

	var probe openAIResponsesProbeResponse
	mediaType := strings.ToLower(strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0]))
	if mediaType == "text/event-stream" {
		if err := validateOpenAIResponsesProbeStream(resp.Body); err != nil {
			return &UpstreamRequestError{Operation: "read responses probe stream", BaseURL: baseURL, Err: err}
		}
		return nil
	} else {
		err = json.NewDecoder(resp.Body).Decode(&probe)
	}
	if err != nil {
		return &UpstreamRequestError{Operation: "decode responses probe", BaseURL: baseURL, Err: err}
	}
	if strings.TrimSpace(probe.Object) != "response" {
		return &UpstreamRequestError{Operation: "decode responses probe", BaseURL: baseURL, Err: fmt.Errorf("returned object %q, want response", probe.Object)}
	}
	if strings.TrimSpace(probe.Status) != "completed" {
		return &UpstreamRequestError{Operation: "decode responses probe", BaseURL: baseURL, Err: fmt.Errorf("returned status %q, want completed", probe.Status)}
	}
	return nil
}

func validateOpenAIResponsesProbeStream(r io.Reader) error {
	found, err := scanOpenAIProbeSSE(r, func(sseEventType string, data string) (bool, error) {
		if data == "" || data == "[DONE]" {
			return false, nil
		}
		var event struct {
			Type     string                       `json:"type"`
			Response openAIResponsesProbeResponse `json:"response"`
		}
		if err := json.Unmarshal([]byte(data), &event); err != nil {
			return false, err
		}
		eventType := strings.TrimSpace(event.Type)
		if eventType == "" {
			eventType = strings.TrimSpace(sseEventType)
		}
		switch eventType {
		case "response.failed", "response.incomplete", "error":
			code := UpstreamErrorCode([]byte(data))
			status := UpstreamStatusForErrorCode(code)
			return false, &ResponsesAPIStatusError{Operation: "responses", Status: http.StatusText(status), StatusCode: status, Body: data}
		case "response.created", "response.queued", "response.in_progress", "response.completed":
			if strings.TrimSpace(event.Response.Object) != "response" {
				return false, fmt.Errorf("%s event contains an invalid response", eventType)
			}
			return true, nil
		}
		return false, nil
	})
	if err != nil {
		return err
	}
	if found {
		return nil
	}
	return fmt.Errorf("stream ended before the first responses event")
}

func CheckChatCompletionsAPIWithClient(ctx context.Context, client *http.Client, baseURL, apiKey, modelID string, headers map[string]string) error {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	modelID = strings.TrimSpace(modelID)
	if baseURL == "" {
		return fmt.Errorf("base URL is required")
	}
	if modelID == "" {
		return fmt.Errorf("model ID is required")
	}
	if client == nil {
		client = &http.Client{Timeout: modelProbeTimeout}
	}

	payload := map[string]any{
		"model": modelID,
		"messages": []map[string]string{
			{"role": "user", "content": "ping"},
		},
		"stream":     true,
		"max_tokens": 16,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("encode chat completions probe request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("build chat completions probe request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	if apiKey = strings.TrimSpace(apiKey); apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	for key, value := range headers {
		key = strings.TrimSpace(key)
		if key == "" || strings.EqualFold(key, "authorization") || strings.EqualFold(key, "content-type") {
			continue
		}
		req.Header.Set(key, value)
	}

	resp, err := client.Do(req)
	if err != nil {
		return &UpstreamRequestError{Operation: "request chat completions", BaseURL: baseURL, Err: err}
	}
	defer resp.Body.Close()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return &ResponsesAPIStatusError{
			Operation:  "chat completions",
			BaseURL:    baseURL,
			Status:     resp.Status,
			StatusCode: resp.StatusCode,
			Body:       strings.TrimSpace(string(errBody)),
		}
	}

	var probe openAIChatCompletionsProbeResponse
	mediaType := strings.ToLower(strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0]))
	if mediaType == "text/event-stream" {
		probe, err = decodeOpenAIChatCompletionsProbeStream(resp.Body)
	} else {
		err = json.NewDecoder(resp.Body).Decode(&probe)
	}
	if err != nil {
		return &UpstreamRequestError{Operation: "decode chat completions probe", BaseURL: baseURL, Err: err}
	}
	if len(probe.Choices) == 0 {
		return &UpstreamRequestError{Operation: "decode chat completions probe", BaseURL: baseURL, Err: errors.New("returned no choices")}
	}
	return nil
}

func decodeOpenAIChatCompletionsProbeStream(r io.Reader) (openAIChatCompletionsProbeResponse, error) {
	var last openAIChatCompletionsProbeResponse
	sawChoices := false
	found, err := scanOpenAIProbeSSE(r, func(_ string, data string) (bool, error) {
		if data == "" {
			return false, nil
		}
		if data == "[DONE]" {
			if sawChoices {
				return true, nil
			}
			return false, fmt.Errorf("stream completed without chat choices")
		}
		if code, isUpstreamError := UpstreamError([]byte(data)); isUpstreamError {
			if code == "" {
				code = "upstream_unavailable"
			}
			status := UpstreamStatusForErrorCode(code)
			return false, &ResponsesAPIStatusError{Operation: "chat completions", Status: http.StatusText(status), StatusCode: status, Body: data}
		}
		var probe openAIChatCompletionsProbeResponse
		if err := json.Unmarshal([]byte(data), &probe); err != nil {
			return false, err
		}
		if len(probe.Choices) > 0 {
			last = probe
			sawChoices = true
			for _, choice := range probe.Choices {
				if choice.FinishReason != nil {
					return true, nil
				}
			}
		}
		return false, nil
	})
	if err != nil {
		return openAIChatCompletionsProbeResponse{}, err
	}
	if found {
		return last, nil
	}
	return openAIChatCompletionsProbeResponse{}, fmt.Errorf("stream ended before chat completion finished")
}

func scanOpenAIProbeSSE(r io.Reader, visit func(eventType, data string) (bool, error)) (bool, error) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	eventType := ""
	dataLines := make([]string, 0, 2)
	flush := func() (bool, error) {
		if eventType == "" && len(dataLines) == 0 {
			return false, nil
		}
		done, err := visit(eventType, strings.Join(dataLines, "\n"))
		eventType = ""
		dataLines = dataLines[:0]
		return done, err
	}
	for scanner.Scan() {
		line := scanner.Text()
		if strings.TrimSpace(line) == "" {
			if done, err := flush(); done || err != nil {
				return done, err
			}
			continue
		}
		if strings.HasPrefix(line, "event:") {
			eventType = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		}
		if strings.HasPrefix(line, "data:") {
			dataLines = append(dataLines, strings.TrimSpace(strings.TrimPrefix(line, "data:")))
		}
	}
	if err := scanner.Err(); err != nil {
		return false, err
	}
	return flush()
}

func imageGenerationCapabilities(tasks []string) (modelcap.ImageGeneration, bool) {
	var capabilities modelcap.ImageGeneration
	generic := false
	for _, value := range tasks {
		switch strings.ToLower(value) {
		case "text-to-image", "text2image":
			capabilities.TextToImage = true
		case "image-to-image", "image2image", "image-editing":
			capabilities.ImageToImage = true
		case "image-generation":
			generic = true
		}
	}
	return capabilities, generic || capabilities.TextToImage || capabilities.ImageToImage
}

func taskSupportsVideoGeneration(task any) bool {
	for _, value := range taskValues(task) {
		switch strings.ToLower(strings.TrimSpace(value)) {
		case "text-to-video", "text2video", "image-to-video", "video-generation":
			return true
		}
	}
	return false
}
