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
// The legacy model ID "auto" retains the connection's existing routing behavior.
func OpenCSGAutoProfileForModel(model string) string {
	for _, tier := range openCSGAutoTierModels {
		if tier.model == model {
			return tier.profile
		}
	}
	return ""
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
