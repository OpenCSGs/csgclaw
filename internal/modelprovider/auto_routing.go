package modelprovider

import (
	"slices"

	"csgclaw/internal/modelcap"
)

const OpenCSGAutoModel = "auto"

var openCSGAutoTierModels = [...]struct {
	model   string
	profile string
}{
	{"auto:economy", "economy"},
	{"auto:quality", "quality"},
}

// OpenCSGAutoProfileForModel identifies CSGClaw's selectable routing presets.
// The legacy model ID "auto" uses the gateway's default balanced profile.
func OpenCSGAutoProfileForModel(model string) string {
	for _, tier := range openCSGAutoTierModels {
		if tier.model == model {
			return tier.profile
		}
	}
	return ""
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
