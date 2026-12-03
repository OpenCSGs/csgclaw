package modelprovider

import (
	"maps"
	"slices"
	"strings"

	"csgclaw/internal/modelcap"
)

const (
	OpenCSGAutoModel         = "auto"
	OpenCSGAutoProfileHeader = "CSG-Router-Auto-Profile"
)

var openCSGAutoTierModels = [...]struct {
	model   string
	profile string
}{
	{"auto:economy", "economy"},
	{"auto:balanced", "balanced"},
	{"auto:quality", "quality"},
}

// OpenCSGAutoProfileForModel identifies CSGClaw's selectable routing presets.
// The legacy model ID "auto" is also the gateway wire model.
func OpenCSGAutoProfileForModel(model string) string {
	for _, tier := range openCSGAutoTierModels {
		if tier.model == model {
			return tier.profile
		}
	}
	return ""
}

// OpenCSGAutoProfileHeaders returns a copy of base that selects profileID.
func OpenCSGAutoProfileHeaders(base map[string]string, profileID string) map[string]string {
	headers := make(map[string]string, len(base)+1)
	for key, value := range base {
		if !strings.EqualFold(strings.TrimSpace(key), OpenCSGAutoProfileHeader) {
			headers[key] = value
		}
	}
	headers[OpenCSGAutoProfileHeader] = profileID
	return headers
}

// OpenCSGAutoWireRequest maps a selectable Auto tier to the gateway wire model
// and its routing header. Other models are returned unchanged.
func OpenCSGAutoWireRequest(model string, headers map[string]string) (string, map[string]string) {
	tier := OpenCSGAutoProfileForModel(model)
	if tier == "" {
		return model, headers
	}
	return OpenCSGAutoModel, OpenCSGAutoProfileHeaders(headers, tier)
}

// The gateway accepts routing profile headers only on inference requests.
func openCSGCatalogHeaders(headers map[string]string) (map[string]string, bool) {
	catalogHeaders := headers
	hasProfile := false
	for name := range headers {
		if !strings.EqualFold(strings.TrimSpace(name), OpenCSGAutoProfileHeader) {
			continue
		}
		if !hasProfile {
			catalogHeaders = maps.Clone(headers)
			hasProfile = true
		}
		delete(catalogHeaders, name)
	}
	return catalogHeaders, hasProfile
}

type openCSGAutoRouting struct {
	DefaultProfile string             `json:"default_profile"`
	Profiles       []openCSGProfileID `json:"profiles"`
}

type openCSGProfileID struct {
	ID string `json:"id"`
}

func (routing openCSGAutoRouting) addModels(models []string, metadata map[string]modelcap.Metadata) []string {
	if routing.DefaultProfile != "balanced" || !slices.Contains(models, OpenCSGAutoModel) {
		return models
	}
	for _, tier := range openCSGAutoTierModels {
		if !slices.ContainsFunc(routing.Profiles, func(profile openCSGProfileID) bool {
			return profile.ID == tier.profile
		}) || slices.Contains(models, tier.model) {
			continue
		}
		models = append(models, tier.model)
		if auto, ok := metadata[OpenCSGAutoModel]; ok {
			metadata[tier.model] = auto
		}
	}
	return models
}
