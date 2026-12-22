package agents

import (
	"path/filepath"
	"sync"
	"testing"

	"csgclaw/internal/config"
	"csgclaw/internal/modelpreset"
)

// A provider created through the API lands in the state file after the
// controller captured its boot-time catalog snapshot. Create/save paths must
// pick it up so the runtime protocol gate can reject unsupported protocols
// instead of silently accepting an agent that fails on its first message.
func TestRefreshCatalogFromStateResolvesProviderProtocol(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	if err := config.SaveModels(statePath, config.LLMConfig{Providers: map[string]config.ProviderConfig{
		"fresh-responses": {
			BaseURL:     "http://127.0.0.1:19090/v1",
			APIKey:      "fixture",
			APIProtocol: modelpreset.Responses,
			Models:      []string{"mock-model"},
		},
	}}); err != nil {
		t.Fatal(err)
	}

	service := &Controller{}
	service.ModelConfiguration.Repository = &service.Repository
	service.llm = config.LLMConfig{Providers: map[string]config.ProviderConfig{}}

	stale := service.hydrateProfileFromCatalog(AgentProfile{ModelProviderID: "fresh-responses", ModelID: "mock-model"})
	if stale.APIProtocol != "" {
		t.Fatalf("boot-time catalog unexpectedly knew the provider: %q", stale.APIProtocol)
	}

	service.RefreshCatalogFromState(statePath)

	hydrated := service.hydrateProfileFromCatalog(AgentProfile{ModelProviderID: "fresh-responses", ModelID: "mock-model"})
	if hydrated.APIProtocol != modelpreset.Responses {
		t.Fatalf("api protocol = %q, want %q", hydrated.APIProtocol, modelpreset.Responses)
	}
	if hydrated.BaseURL != "http://127.0.0.1:19090/v1" {
		t.Fatalf("base url = %q", hydrated.BaseURL)
	}
}

func TestRefreshCatalogFromStateKeepsExistingProviders(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	if err := config.SaveModels(statePath, config.LLMConfig{Providers: map[string]config.ProviderConfig{
		"fresh": {BaseURL: "https://fresh.example/v1", APIProtocol: modelpreset.ChatCompletions, Models: []string{"m"}},
	}}); err != nil {
		t.Fatal(err)
	}
	service := &Controller{}
	service.ModelConfiguration.Repository = &service.Repository
	service.llm = config.LLMConfig{Providers: map[string]config.ProviderConfig{
		"existing": {BaseURL: "https://existing.example/v1", APIProtocol: modelpreset.AnthropicMessages, Models: []string{"m"}},
	}}

	service.RefreshCatalogFromState(statePath)

	for id, want := range map[string]string{"existing": modelpreset.AnthropicMessages, "fresh": modelpreset.ChatCompletions} {
		got := service.hydrateProfileFromCatalog(AgentProfile{ModelProviderID: id, ModelID: "m"})
		if got.APIProtocol != want {
			t.Fatalf("%s api protocol = %q, want %q", id, got.APIProtocol, want)
		}
	}
}

func TestResolveAPIProtocolForProfileWithoutCatalogLeavesProtocolEmpty(t *testing.T) {
	service := &Controller{}
	service.ModelConfiguration.Repository = &service.Repository
	service.llm = config.LLMConfig{Providers: map[string]config.ProviderConfig{}}

	profile := service.resolveAPIProtocolForProfile(AgentProfile{ModelProviderID: "missing", ModelID: "m"})
	if profile.APIProtocol != "" {
		t.Fatalf("api protocol = %q, want empty", profile.APIProtocol)
	}
}

// RefreshCatalogFromState publishes providers observed in the state file. Create
// and save paths resolve selectors against the same catalog from other
// goroutines, so the refresh must never mutate the maps those readers iterate.
// Run this under -race: before the catalog snapshot was introduced the refresh
// wrote into s.llm.Providers while profile resolution read it.
func TestRefreshCatalogFromStateRacesWithSelectorResolution(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	if err := config.SaveModels(statePath, config.LLMConfig{Providers: map[string]config.ProviderConfig{
		"racing": {
			BaseURL:     "http://127.0.0.1:19090/v1",
			APIKey:      "fixture",
			APIProtocol: modelpreset.Responses,
			Models:      []string{"mock-model"},
		},
	}}); err != nil {
		t.Fatal(err)
	}
	service := &Controller{}
	service.ModelConfiguration.Repository = &service.Repository
	service.llm = config.LLMConfig{Providers: map[string]config.ProviderConfig{
		"existing": {
			BaseURL:     "https://existing.example/v1",
			APIProtocol: modelpreset.ChatCompletions,
			Models:      []string{"mock-model"},
		},
	}}

	const iterations = 200
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < iterations; i++ {
			service.RefreshCatalogFromState(statePath)
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < iterations; i++ {
			profile := service.hydrateProfileFromCatalog(AgentProfile{ModelProviderID: "racing", ModelID: "mock-model"})
			_ = service.resolveAPIProtocolForProfile(profile)
			if _, ok := CatalogProviderModelConfig(service.catalog(), "racing.mock-model"); !ok && i == iterations-1 {
				t.Errorf("selector resolution never observed the refreshed provider")
			}
			_ = service.catalog().Normalized()
		}
	}()
	wg.Wait()

	hydrated := service.hydrateProfileFromCatalog(AgentProfile{ModelProviderID: "racing", ModelID: "mock-model"})
	if hydrated.APIProtocol != modelpreset.Responses {
		t.Fatalf("api protocol = %q, want %q", hydrated.APIProtocol, modelpreset.Responses)
	}
}
