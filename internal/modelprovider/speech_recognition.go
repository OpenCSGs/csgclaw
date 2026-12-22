package modelprovider

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"path/filepath"
	"strings"
)

type SpeechRecognitionConfig struct {
	ProviderID string `json:"provider_id"`
	ModelID    string `json:"model_id"`
}

func CloneSpeechRecognition(ref *SpeechRecognitionConfig) *SpeechRecognitionConfig {
	if ref == nil {
		return nil
	}
	out := *ref
	return &out
}

func isSpeechRecognitionModel(id string, tasks []string) bool {
	for _, task := range tasks {
		switch strings.ReplaceAll(strings.ToLower(strings.TrimSpace(task)), "_", "-") {
		case "asr", "speech-recognition", "auto-speech-recognition", "automatic-speech-recognition", "speech-to-text", "audio-to-text", "audio-transcription", "transcription":
			return true
		}
	}
	id = strings.ToLower(id)
	return strings.Contains(id, "whisper") || strings.Contains(id, "sensevoice") ||
		strings.Contains(id, "-asr") || strings.Contains(id, "_asr") ||
		strings.Contains(id, "-transcribe") || strings.HasSuffix(id, "/asr")
}

var (
	ErrSpeechAudioTooLarge = errors.New("speech_audio_too_large")
	errSpeechProvider      = errors.New("speech_provider_failed")
)

// TranscribeAudio uses the selected recognition model's audio API. Qwen3-ASR-Flash
// accepts input_audio on chat completions, including through the OpenCSG gateway.
func TranscribeAudio(ctx context.Context, client *http.Client, baseURL, key string, headers map[string]string, model, filename string, audio io.Reader) (string, error) {
	ext := strings.ToLower(filepath.Ext(filename))
	audioType := "application/octet-stream"
	switch ext {
	case ".webm":
		audioType = "audio/webm"
	case ".ogg":
		audioType = "audio/ogg"
	case ".wav":
		audioType = "audio/wav"
	case ".m4a", ".mp4":
		audioType = "audio/mp4"
	case ".mp3", ".mpga", ".mpeg":
		audioType = "audio/mpeg"
	case ".flac":
		audioType = "audio/flac"
	}
	if strings.EqualFold(filepath.Base(model), "qwen3-asr-flash") {
		return transcribeQwenAudio(ctx, client, baseURL, key, headers, model, audioType, audio)
	}

	var payload bytes.Buffer
	writer := multipart.NewWriter(&payload)
	if err := writer.WriteField("model", model); err != nil {
		return "", err
	}
	partHeader := make(textproto.MIMEHeader)
	partHeader.Set("Content-Disposition", mime.FormatMediaType("form-data", map[string]string{"name": "file", "filename": filename}))
	partHeader.Set("Content-Type", audioType)
	file, err := writer.CreatePart(partHeader)
	if err != nil {
		return "", err
	}
	if _, err := io.Copy(file, audio); err != nil {
		return "", err
	}
	if err := writer.Close(); err != nil {
		return "", err
	}
	var result struct {
		Text *string `json:"text"`
	}
	if err := requestSpeechJSON(ctx, client, baseURL, "/audio/transcriptions", key, headers, writer.FormDataContentType(), &payload, &result); err != nil {
		return "", err
	}
	if result.Text == nil {
		return "", errSpeechProvider
	}
	return strings.TrimSpace(*result.Text), nil
}

func transcribeQwenAudio(ctx context.Context, client *http.Client, baseURL, key string, headers map[string]string, model, audioType string, audio io.Reader) (string, error) {
	const qwenDataURLLimit = 10_000_000
	prefix := "data:" + audioType + ";base64,"
	rawLimit := int64((qwenDataURLLimit - len(prefix)) / 4 * 3)
	data, err := io.ReadAll(io.LimitReader(audio, rawLimit+1))
	if err != nil {
		return "", err
	}
	if int64(len(data)) > rawLimit {
		return "", ErrSpeechAudioTooLarge
	}
	request := map[string]any{
		"model":  model,
		"stream": false,
		"messages": []any{map[string]any{
			"role": "user",
			"content": []any{map[string]any{
				"type":        "input_audio",
				"input_audio": map[string]string{"data": prefix + base64.StdEncoding.EncodeToString(data)},
			}},
		}},
	}
	payload, err := json.Marshal(request)
	if err != nil {
		return "", err
	}
	var result struct {
		Choices []struct {
			Message struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := requestSpeechJSON(ctx, client, baseURL, "/chat/completions", key, headers, "application/json", bytes.NewReader(payload), &result); err != nil {
		return "", err
	}
	if len(result.Choices) == 0 {
		return "", errSpeechProvider
	}
	content := result.Choices[0].Message.Content
	var text *string
	if json.Unmarshal(content, &text) == nil && text != nil {
		return strings.TrimSpace(*text), nil
	}
	var parts []struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(content, &parts) != nil || parts == nil {
		return "", errSpeechProvider
	}
	var transcript strings.Builder
	for _, part := range parts {
		transcript.WriteString(part.Text)
	}
	return strings.TrimSpace(transcript.String()), nil
}

func requestSpeechJSON(ctx context.Context, client *http.Client, baseURL, path, key string, headers map[string]string, contentType string, body io.Reader, result any) error {
	endpoint := strings.TrimRight(strings.TrimSpace(baseURL), "/") + path
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, body)
	if err != nil {
		return errSpeechProvider
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return errSpeechProvider
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(result) != nil {
		return errSpeechProvider
	}
	return nil
}
