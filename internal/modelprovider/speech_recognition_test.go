package modelprovider

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestModelDirectorySeparatesSpeechModels(t *testing.T) {
	var payload openAIModelsResponse
	err := json.Unmarshal([]byte(`{"data":[
		{"id":"whisper-1"},
		{"id":"Qwen/Qwen3-ASR-Flash"},
		{"id":"fixture","metadata":{"tasks":["auto_speech_recognition"]}},
		{"id":"multimodal","modalities":{"input":["audio","text"],"output":["text"]}},
		{"id":"chat"},
		{"id":"tts-1","domain":"Audio"}
	]}`), &payload)
	if err != nil {
		t.Fatal(err)
	}
	got, err := openAIModelDirectoryFromResponse(payload, "https://example.test/v1", true)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"whisper-1", "Qwen/Qwen3-ASR-Flash", "fixture"}; !reflect.DeepEqual(got.SpeechModels, want) {
		t.Errorf("speech models = %v, want %v", got.SpeechModels, want)
	}
	if want := []string{"multimodal", "chat"}; !reflect.DeepEqual(got.Models, want) {
		t.Errorf("chat models = %v, want %v", got.Models, want)
	}
}

func TestQwenASRUsesChatCompletionsForRecordedAudio(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		var request struct {
			Model    string `json:"model"`
			Messages []struct {
				Role    string `json:"role"`
				Content []struct {
					Type  string `json:"type"`
					Audio struct {
						Data string `json:"data"`
					} `json:"input_audio"`
				} `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if request.Model != "Qwen/Qwen3-ASR-Flash" || len(request.Messages) != 1 || len(request.Messages[0].Content) != 1 {
			t.Errorf("unexpected model or messages: %+v", request)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		part := request.Messages[0].Content[0]
		if request.Messages[0].Role != "user" || part.Type != "input_audio" || part.Audio.Data != "data:audio/webm;base64,YXVkaW8=" {
			t.Errorf("unexpected audio content: %+v", part)
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":[{"text":"A "},{"text":"transcript."}]}}]}`)
	}))
	defer server.Close()
	text, err := TranscribeAudio(context.Background(), server.Client(), server.URL+"/v1", "fixture", nil, "Qwen/Qwen3-ASR-Flash", "recording.webm", strings.NewReader("audio"))
	if err != nil || text != "A transcript." {
		t.Fatalf("got %q, %v", text, err)
	}
}
