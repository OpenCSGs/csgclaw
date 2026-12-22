package api

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"csgclaw/internal/agentengine"
	agent "csgclaw/internal/agentengine/agents"
	"csgclaw/internal/apitypes"
	"csgclaw/internal/config"
)

func TestAgentSpeechProfileAndTranscription(t *testing.T) {
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/audio/transcriptions" || r.Header.Get("Authorization") != "Bearer fixture-token" {
			t.Errorf("unexpected provider request: %s %s", r.Method, r.URL.Path)
		}
		audio, header, err := r.FormFile("file")
		if err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		defer audio.Close()
		data, err := io.ReadAll(audio)
		if err != nil || string(data) != "recorded bytes" || header.Filename != "recording.webm" || r.FormValue("model") != "test-asr" {
			t.Errorf("unexpected provider audio: file=%s model=%s err=%v", header.Filename, r.FormValue("model"), err)
		}
		_, _ = io.WriteString(w, `{"text":"Test transcript."}`)
	}))
	defer provider.Close()

	svc := mustNewSeededService(t, []agent.Agent{
		{ID: "u-alice", Name: "Alice", Role: agent.RoleWorker, AgentProfile: agent.AgentProfile{
			Provider: agent.ProviderCodex, ModelProviderID: "codex", ModelID: "chat-model",
		}},
	})
	svc.Models().SetLLMConfig(config.LLMConfig{Providers: map[string]config.ProviderConfig{
		"fixture": {BaseURL: provider.URL + "/v1", APIKey: "fixture-token", Status: "connected", SpeechModels: []string{"test-asr"}},
	}})
	h := &Handler{svc: svc, agentEngine: agentengine.New(svc), workspace: svc.Workspace(), agentModels: svc.Models(), agentRuntime: svc}
	routes := h.Routes()

	request := func(method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		rec := httptest.NewRecorder()
		routes.ServeHTTP(rec, httptest.NewRequest(method, "/api/v1/agents/alice"+path, strings.NewReader(body)))
		return rec
	}
	const profile = `{"model_provider_id":"codex","model_id":"chat-model","speech_recognition":`
	const transcription = "/audio/transcriptions"
	if rec := request(http.MethodPost, transcription, ""); rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "speech_model_not_configured") {
		t.Fatalf("unconfigured transcription = %d %s", rec.Code, rec.Body)
	}
	if rec := request(http.MethodPut, "/profile", profile+`{"provider_id":"fixture","model_id":"test-asr"}}`); rec.Code != http.StatusOK {
		t.Fatalf("save profile = %d %s", rec.Code, rec.Body)
	}
	rec := request(http.MethodGet, "/profile", "")
	var saved apitypes.AgentProfile
	if err := json.Unmarshal(rec.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	if saved.ModelID != "chat-model" || saved.SpeechRecognition == nil || saved.SpeechRecognition.ModelID != "test-asr" {
		t.Fatalf("unexpected saved configuration: %+v", saved)
	}

	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	file, err := form.CreateFormFile("file", "audio.webm")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(file, "recorded bytes"); err != nil {
		t.Fatal(err)
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/agents/alice"+transcription, &body)
	req.Header.Set("Content-Type", form.FormDataContentType())
	rec = httptest.NewRecorder()
	routes.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Test transcript.") {
		t.Fatalf("transcription = %d %s", rec.Code, rec.Body)
	}

	if rec := request(http.MethodPut, "/profile", profile+`null}`); rec.Code != http.StatusOK {
		t.Fatalf("clear profile = %d %s", rec.Code, rec.Body)
	}
	if rec := request(http.MethodPost, transcription, ""); rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "speech_model_not_configured") {
		t.Fatalf("cleared transcription = %d %s", rec.Code, rec.Body)
	}
}
