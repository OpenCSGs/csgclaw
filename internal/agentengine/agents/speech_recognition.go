package agents

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"csgclaw/internal/auth"
	"csgclaw/internal/modelprovider"
)

func (s *ModelConfiguration) TranscribeSpeech(ctx context.Context, ref *modelprovider.SpeechRecognitionConfig, filename string, audio io.Reader) (string, error) {
	if ref == nil || ref.ProviderID == "" || ref.ModelID == "" {
		return "", errors.New("speech_model_not_configured")
	}
	id := NormalizeModelProviderID(ref.ProviderID)
	s.mu.RLock()
	provider, ok := s.catalog().Providers[id]
	profile := s.hydrateProfileFromCatalogLocked(AgentProfile{ModelProviderID: id, ModelID: ref.ModelID})
	s.mu.RUnlock()
	if !ok || !containsModelID(provider.SpeechModels, ref.ModelID) {
		return "", errors.New("speech_model_unavailable")
	}

	baseURL, key := profileBaseURL(profile), profileAPIKey(profile)
	if id == ModelProviderIDOpenCSG {
		var available bool
		var err error
		baseURL, key, available, err = defaultCSGHubCredentials(ctx, &http.Client{Timeout: 15 * time.Second})
		if err != nil || !available {
			return "", errors.New("speech_model_unavailable")
		}
	}
	if strings.TrimSpace(baseURL) == "" {
		return "", errors.New("speech_model_unavailable")
	}
	client := &http.Client{
		Timeout: 2 * time.Minute,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	if id == ModelProviderIDOpenCSG {
		client = auth.AIGatewayClient(client, baseURL)
	}
	return modelprovider.TranscribeAudio(ctx, client, baseURL, key, profile.Headers, ref.ModelID, filename, audio)
}
