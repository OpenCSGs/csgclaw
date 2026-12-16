package agents

import (
	"context"
	"errors"
	"testing"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/config"
	"csgclaw/internal/modelcap"
)

func TestCreateModelOnlyUsesConnectedProvider(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	service := &Controller{}
	service.ModelConfiguration.Repository = &service.Repository
	service.llm = config.LLMConfig{Providers: map[string]config.ProviderConfig{
		"opencsg": {Status: "connected", Models: []string{"auto", "qwen-test"}},
		"other":   {Status: "connected", BaseURL: "https://other.example/v1", APIKey: "fixture", Models: []string{"qwen-test"}},
		"failed":  {Status: "failed", Models: []string{"unavailable"}},
	}}
	service.profileDefaults = AgentProfile{Provider: ProviderCSGHubLite, ModelID: "stale-local-model"}
	for _, tc := range []struct {
		name, model, wantProvider string
		preferred                 *CreationModelDefaults
		wantError                 bool
	}{
		{name: "official model", model: "qwen-test", wantProvider: "opencsg"},
		{name: "auto", model: "auto", wantProvider: "opencsg"},
		{name: "explicit default provider", model: "qwen-test", wantProvider: "other", preferred: &CreationModelDefaults{Agent: &ModelDefaultRef{ProviderID: "other", ModelID: "qwen-test"}}},
		{name: "disconnected model", model: "unavailable", wantError: true},
		{name: "unknown model", model: "not-listed", wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service.creationDefaults = tc.preferred
			spec := CreateAgentSpec{Name: "worker", RuntimeKind: RuntimeKindCodex, AgentProfile: AgentProfile{ModelID: tc.model, Env: map[string]string{"WORKER_OPTION": "preserved"}}}
			got, err := service.profileForCreateRequest(context.Background(), &spec)
			if tc.wantError {
				if err == nil {
					t.Fatalf("accepted unavailable model: provider=%q model=%q", got.ModelProviderID, got.ModelID)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.ModelProviderID != tc.wantProvider || got.ModelID != tc.model {
				t.Fatalf("provider=%q model=%q; want %q/%q", got.ModelProviderID, got.ModelID, tc.wantProvider, tc.model)
			}
			if got.Env["WORKER_OPTION"] != "preserved" {
				t.Fatal("lost supplied environment")
			}
		})
	}
}

func TestCreateModelReferencePreservesExplicitProvider(t *testing.T) {
	service := &ModelConfiguration{Repository: &Repository{}}
	for _, profile := range []AgentProfile{
		{ModelProviderID: "explicit", ModelID: "private-model"},
		{Provider: ProviderAPI, BaseURL: "https://private.example/v1", APIKey: "fixture", ModelID: "private-model"},
		{ModelID: "private-model", Headers: map[string]string{"X-Provider": "explicit"}},
	} {
		got, err := service.resolveCreateModelReference(profile)
		if err != nil {
			t.Fatal(err)
		}
		if got.ModelProviderID != profile.ModelProviderID || got.Provider != profile.Provider || got.BaseURL != profile.BaseURL || got.APIKey != profile.APIKey || got.ModelID != profile.ModelID {
			t.Fatal("explicit provider was replaced")
		}
	}
}

func TestCreateWithoutModelUsesConnectedDefault(t *testing.T) {
	service := &Controller{}
	service.ModelConfiguration.Repository = &service.Repository
	service.llm = config.LLMConfig{Providers: map[string]config.ProviderConfig{"opencsg": {Status: "connected", Models: []string{"auto"}}}}
	service.profileDefaults = AgentProfile{Provider: ProviderCSGHubLite, ModelID: "stale-local-model"}
	spec := CreateAgentSpec{Name: "worker", RuntimeKind: RuntimeKindCodex}
	got, err := service.profileForCreateRequest(context.Background(), &spec)
	if err != nil {
		t.Fatal(err)
	}
	if got.ModelProviderID != "opencsg" || got.ModelID != "auto" {
		t.Fatalf("wrong default provider=%q model=%q", got.ModelProviderID, got.ModelID)
	}
}

func TestCreateWithoutModelChecksDetectedDefaultContext(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	const model = "qwen3-0.6b"
	for _, tc := range []struct {
		name    string
		window  int64
		blocked bool
	}{
		{"undersized", 8192, true},
		{"boundary", 100000, false},
		{"undeclared", 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service, err := NewControllerWithLLM(config.LLMConfig{
				Default: config.ModelSelector("remote", model),
				Providers: map[string]config.ProviderConfig{
					"remote": {
						Status: "connected", BaseURL: "https://remote.example/v1", APIKey: "fixture",
						Models:         []string{model},
						ModelMetadata:  map[string]modelcap.Metadata{model: {ContextWindow: tc.window}},
						ModelOverrides: map[string]modelcap.Metadata{model: {ContextWindow: 200000}},
					},
				},
			}, config.ServerConfig{}, "", "")
			if err != nil {
				t.Fatal(err)
			}
			defer service.Close()
			if !tc.blocked {
				// Force eligible models through detection too, instead of the catalog recommendation.
				service.creationDefaults = &CreationModelDefaults{Agent: &ModelDefaultRef{}}
			}
			if service.CreationDefaultsView().ModelID != "" {
				t.Fatal("expected no creation default before detection")
			}
			got, err := service.profileForCreateRequest(t.Context(), &CreateAgentSpec{Name: "worker", RuntimeKind: RuntimeKindCodex})
			if tc.blocked {
				var validation *config.ModelValidationError
				if !errors.As(err, &validation) || got.ModelID != "" {
					t.Fatalf("expected a validation error, got model %q and error %v", got.ModelID, err)
				}
				return
			}
			if err != nil || got.ModelID != model {
				t.Fatalf("model = %q, err = %v", got.ModelID, err)
			}
		})
	}
}

func TestCreateChecksFinalModelContext(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	service, err := NewControllerWithLLM(config.LLMConfig{
		Default: "remote.large",
		Providers: map[string]config.ProviderConfig{
			"remote": {
				Status: "connected", BaseURL: "https://remote.example/v1", APIKey: "fixture",
				Models: []string{"large", "small", "unknown"},
				ModelMetadata: map[string]modelcap.Metadata{
					"large": {ContextWindow: 128000},
					"small": {ContextWindow: 8192},
				},
				ModelOverrides: map[string]modelcap.Metadata{"small": {ContextWindow: 200000}},
			},
		},
	}, config.ServerConfig{}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	if got := service.CreationDefaultsView().ModelID; got != "large" {
		t.Fatalf("creation default = %q, want large", got)
	}

	for _, tc := range []struct {
		name, template, selector, requested, want string
	}{
		{name: "template overrides eligible default", template: "small"},
		{name: "explicit provider and model", requested: "small"},
		{name: "profile selector", selector: "remote.small"},
		{name: "eligible selection overrides template", template: "small", requested: "large", want: "large"},
		{name: "undeclared template capacity", template: "unknown", want: "unknown"},
	} {
		for _, kind := range []string{RuntimeKindCodex, RuntimeKindDSH} {
			t.Run(kind+"/"+tc.name, func(t *testing.T) {
				spec := CreateAgentSpec{Name: "worker", RuntimeKind: kind, Profile: tc.selector}
				if tc.template != "" {
					spec.TemplateModelConfig = &apitypes.TemplateModelConfig{ModelID: tc.template}
				}
				if tc.requested != "" {
					spec.AgentProfile = AgentProfile{ModelProviderID: "remote", ModelID: tc.requested}
				}
				got, err := service.profileForCreateRequest(t.Context(), &spec)
				if tc.want == "" {
					var validation *config.ModelValidationError
					if !errors.As(err, &validation) || got.ModelID != "" {
						t.Fatalf("expected context validation error, got model %q and error %v", got.ModelID, err)
					}
					return
				}
				if err != nil || got.ModelProviderID != "remote" || got.ModelID != tc.want {
					t.Fatalf("model = %q/%q, want remote/%s, err = %v", got.ModelProviderID, got.ModelID, tc.want, err)
				}
			})
		}
	}
}
