package api

import (
	"errors"
	"net/http"
	"path/filepath"
	"strings"

	"csgclaw/internal/agentengine"
	"csgclaw/internal/modelprovider"
)

const maxSpeechUpload = 25 << 20

func (h *Handler) transcribeAgentAudio(w http.ResponseWriter, r *http.Request) {
	if h.agentEngine == nil || h.agentModels == nil {
		writeCodedAPIError(w, http.StatusServiceUnavailable, "speech_model_unavailable", "Speech recognition is unavailable")
		return
	}
	agent, err := h.agentEngine.Agents().Get(r.Context(), pathValue(r, "id"), agentengine.AgentGetOptions{})
	if err != nil {
		writeAgentGetError(w, err)
		return
	}
	ref := agent.Spec.Model.SpeechRecognition
	if ref == nil {
		writeCodedAPIError(w, http.StatusUnprocessableEntity, "speech_model_not_configured", "Configure the Agent's speech recognition model")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxSpeechUpload+(64<<10))
	err = r.ParseMultipartForm(maxSpeechUpload)
	if r.MultipartForm != nil {
		defer r.MultipartForm.RemoveAll()
	}
	if err != nil {
		var limit *http.MaxBytesError
		if errors.As(err, &limit) {
			writeCodedAPIError(w, http.StatusRequestEntityTooLarge, "speech_audio_too_large", "Audio exceeds 25 MiB")
		} else {
			writeCodedAPIError(w, http.StatusBadRequest, "speech_audio_invalid", "Expected a multipart audio file")
		}
		return
	}
	audio, header, err := r.FormFile("file")
	if err != nil {
		writeCodedAPIError(w, http.StatusBadRequest, "speech_audio_invalid", "An audio file is required")
		return
	}
	defer audio.Close()
	if header.Size > maxSpeechUpload {
		writeCodedAPIError(w, http.StatusRequestEntityTooLarge, "speech_audio_too_large", "Audio exceeds 25 MiB")
		return
	}
	ext := strings.ToLower(filepath.Ext(header.Filename))
	switch ext {
	case ".webm", ".mp4", ".m4a", ".ogg", ".wav", ".mp3", ".flac", ".mpeg", ".mpga":
	default:
		ext = ""
	}
	if header.Size == 0 || ext == "" {
		writeCodedAPIError(w, http.StatusBadRequest, "speech_audio_invalid", "Audio is empty or uses an unsupported format")
		return
	}
	transcript, err := h.agentModels.TranscribeSpeech(r.Context(), ref, "recording"+ext, audio)
	if err != nil {
		if errors.Is(err, modelprovider.ErrSpeechAudioTooLarge) {
			writeCodedAPIError(w, http.StatusRequestEntityTooLarge, "speech_audio_too_large", "Audio exceeds the model’s upload limit")
			return
		}
		if err.Error() == "speech_model_unavailable" {
			writeCodedAPIError(w, http.StatusUnprocessableEntity, "speech_model_unavailable", "Refresh the speech model provider")
			return
		}
		writeCodedAPIError(w, http.StatusBadGateway, "speech_provider_failed", "The speech recognition provider could not transcribe the recording")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"text": transcript})
}
