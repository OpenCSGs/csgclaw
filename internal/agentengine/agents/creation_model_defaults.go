package agents

import (
	"fmt"
	"strings"

	"csgclaw/internal/config"
	"csgclaw/internal/modelcap"
	"csgclaw/internal/modelprovider"
)

// ModelDefaultRef holds a reference without provider credentials. An empty
// reference explicitly disables a category; a nil reference uses recommendations.
type ModelDefaultRef struct {
	ProviderID string `json:"provider_id"`
	ModelID    string `json:"model_id"`
}

type CreationModelDefaults struct {
	Agent  *ModelDefaultRef `json:"agent,omitempty"`
	Image  *ModelDefaultRef `json:"image,omitempty"`
	Video  *ModelDefaultRef `json:"video,omitempty"`
	Speech *ModelDefaultRef `json:"speech,omitempty"`
}

type CreationModelDefaultRequest struct {
	Kind       string `json:"kind"`
	ProviderID string `json:"provider_id"`
	ModelID    string `json:"model_id"`
}

func cloneCreationDefaults(defaults *CreationModelDefaults) *CreationModelDefaults {
	if defaults == nil {
		return nil
	}
	clone := func(ref *ModelDefaultRef) *ModelDefaultRef {
		if ref == nil {
			return nil
		}
		out := *ref
		return &out
	}
	return &CreationModelDefaults{Agent: clone(defaults.Agent), Image: clone(defaults.Image), Video: clone(defaults.Video), Speech: clone(defaults.Speech)}
}

// Keep undeclared models eligible, even when the reference catalog has a smaller
// window. Local budget overrides cannot change the deployment's capacity.
const minimumChatContext = 100_000

func insufficientChatContext(capacity modelcap.Resolved) bool {
	return capacity.ContextSource == "provider" && capacity.ContextWindow > 0 && capacity.ContextWindow < minimumChatContext
}

func validateCreationFallback(llm config.LLMConfig, profile AgentProfile) error {
	// Global defaults can carry inline credentials instead of a provider ID.
	ref, ok := CatalogReferenceProfile(llm, profile)
	if !ok {
		return nil
	}
	provider, ok := ModelProviderConfigForProfile(llm, ref)
	if !ok {
		return nil
	}
	capacity := modelcap.Resolve(ref.ModelProviderID, provider.BaseURL, ref.ModelID,
		provider.ModelMetadata[ref.ModelID], modelcap.Metadata{})
	if insufficientChatContext(capacity) {
		return &config.ModelValidationError{Message: fmt.Sprintf(
			"default model %q supports %d context tokens. Choose a model with at least %d tokens",
			ref.ModelID, capacity.ContextWindow, minimumChatContext,
		)}
	}
	return nil
}

func creationModelChoices(catalog ModelProviderCatalog) [4][]ModelDefaultRef {
	var choices [4][]ModelDefaultRef
	// Keep catalog order, with the official service first.
	for _, official := range []bool{true, false} {
		for _, provider := range catalog.Providers {
			if provider.Status != ModelProviderStatusConnected || (provider.ID == ModelProviderIDOpenCSG) != official {
				continue
			}
			for _, model := range prioritizeOpenCSGAutoModel(provider.ID, provider.BaseURL, provider.Models) {
				if containsModelID(provider.ImageModels, model) || containsModelID(provider.VideoModels, model) || containsModelID(provider.SpeechModels, model) {
					continue
				}
				if insufficientChatContext(provider.ModelDefaults[model]) {
					continue
				}
				choices[0] = append(choices[0], ModelDefaultRef{provider.ID, model})
			}
			for _, model := range provider.ImageModels {
				choices[1] = append(choices[1], ModelDefaultRef{provider.ID, model})
			}
			for _, model := range provider.VideoModels {
				choices[2] = append(choices[2], ModelDefaultRef{provider.ID, model})
			}
			for _, model := range provider.SpeechModels {
				choices[3] = append(choices[3], ModelDefaultRef{provider.ID, model})
			}
		}
	}
	return choices
}

func preferredCreationChoice(preferred *ModelDefaultRef, choices []ModelDefaultRef) ModelDefaultRef {
	if preferred != nil {
		if preferred.ProviderID == "" && preferred.ModelID == "" {
			return ModelDefaultRef{}
		}
		for _, choice := range choices {
			if choice == *preferred {
				return choice
			}
		}
	}
	if len(choices) > 0 {
		return choices[0]
	}
	return ModelDefaultRef{}
}

func resolveCreationDefaults(preferred *CreationModelDefaults, catalog ModelProviderCatalog) AgentProfile {
	choices := creationModelChoices(catalog)
	var refs [4]*ModelDefaultRef
	if preferred != nil {
		refs = [4]*ModelDefaultRef{preferred.Agent, preferred.Image, preferred.Video, preferred.Speech}
	}
	chat := preferredCreationChoice(refs[0], choices[0])
	image := preferredCreationChoice(refs[1], choices[1])
	video := preferredCreationChoice(refs[2], choices[2])
	profile := AgentProfile{ModelProviderID: chat.ProviderID, ModelID: chat.ModelID}
	if profile.ModelProviderID != "" {
		profile.Provider = ProfileProviderForModelProviderID(profile.ModelProviderID)
	}
	if image.ModelID != "" {
		profile.ImageGeneration = &modelprovider.ImageGenerationConfig{ProviderID: image.ProviderID, ModelID: image.ModelID}
	}
	if video.ModelID != "" {
		profile.VideoGeneration = &modelprovider.VideoGenerationConfig{ProviderID: video.ProviderID, ModelID: video.ModelID}
	}
	if speech := preferredCreationChoice(refs[3], choices[3]); speech.ModelID != "" {
		profile.SpeechRecognition = &modelprovider.SpeechRecognitionConfig{ProviderID: speech.ProviderID, ModelID: speech.ModelID}
	}
	return profile
}

func (s *ModelConfiguration) creationDefaultsViewLocked() AgentProfileView {
	profile := resolveCreationDefaults(s.creationDefaults, ModelProviderCatalogFromLLM(s.catalog()))
	profile.ReasoningEffort = s.profileDefaults.ReasoningEffort
	profile.EnableFastMode = s.profileDefaults.EnableFastMode
	profile.ProfileComplete = profile.ModelID != ""
	return profileView(profile, nil)
}

func (s *ModelConfiguration) CreationDefaultsView() AgentProfileView {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.creationDefaultsViewLocked()
}

// Resolve a model-only creation request before profile normalization gives an
// omitted provider the local Lite identity. CLI and MCP callers may supply just
// a model ID, while the UI already supplies the complete catalog reference.
func (s *ModelConfiguration) resolveCreateModelReference(profile AgentProfile) (AgentProfile, error) {
	if strings.TrimSpace(profile.ModelProviderID) != "" ||
		strings.TrimSpace(profile.Provider) != "" || strings.TrimSpace(profile.BaseURL) != "" ||
		strings.TrimSpace(profile.APIKey) != "" || len(profile.Headers) > 0 {
		return profile, nil
	}
	s.mu.RLock()
	catalog := ModelProviderCatalogFromLLM(s.catalog())
	preferred := resolveCreationDefaults(s.creationDefaults, catalog)
	choices := creationModelChoices(catalog)[0]
	s.mu.RUnlock()
	if strings.TrimSpace(profile.ModelID) == "" {
		if preferred.ModelProviderID != "" {
			profile.ModelProviderID = preferred.ModelProviderID
			profile.Provider = preferred.Provider
			profile.ModelID = preferred.ModelID
		}
		return profile, nil
	}
	var selected ModelDefaultRef
	for _, choice := range choices {
		if !strings.EqualFold(choice.ModelID, strings.TrimSpace(profile.ModelID)) {
			continue
		}
		if selected.ProviderID == "" || choice.ProviderID == preferred.ModelProviderID {
			selected = choice
		}
		if choice.ProviderID == preferred.ModelProviderID {
			break
		}
	}
	if selected.ProviderID == "" {
		return AgentProfile{}, &config.ModelValidationError{Message: fmt.Sprintf("model %q is not available from a connected model provider", profile.ModelID)}
	}
	profile.ModelProviderID = selected.ProviderID
	profile.Provider = ProfileProviderForModelProviderID(selected.ProviderID)
	return profile, nil
}

func (s *ModelConfiguration) SetCreationDefault(request CreationModelDefaultRequest) (AgentProfileView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var index int
	switch request.Kind {
	case "agent":
		index = 0
	case "image":
		index = 1
	case "video":
		index = 2
	case "speech":
		index = 3
	default:
		return AgentProfileView{}, &config.ModelValidationError{Message: "default model kind must be agent, image, video or speech"}
	}
	ref := ModelDefaultRef{ProviderID: NormalizeModelProviderID(request.ProviderID), ModelID: strings.TrimSpace(request.ModelID)}
	if ref.ProviderID != "" || ref.ModelID != "" {
		found := false
		for _, choice := range creationModelChoices(ModelProviderCatalogFromLLM(s.catalog()))[index] {
			if choice == ref {
				found = true
				break
			}
		}
		if !found {
			return AgentProfileView{}, &config.ModelValidationError{Message: fmt.Sprintf("default model %q from provider %q is not connected or does not support the requested capability", ref.ModelID, ref.ProviderID)}
		}
	}
	next := cloneCreationDefaults(s.creationDefaults)
	if next == nil {
		next = &CreationModelDefaults{}
	}
	switch request.Kind {
	case "agent":
		next.Agent = &ref
	case "image":
		next.Image = &ref
	case "video":
		next.Video = &ref
	case "speech":
		next.Speech = &ref
	}
	previous := s.creationDefaults
	s.creationDefaults = next
	if err := s.saveLocked(); err != nil {
		s.creationDefaults = previous
		return AgentProfileView{}, err
	}
	return s.creationDefaultsViewLocked(), nil
}
