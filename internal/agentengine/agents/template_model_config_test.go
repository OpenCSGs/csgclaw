package agents

import (
	"context"
	"testing"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/config"
	agentruntime "csgclaw/internal/runtime"
	hub "csgclaw/internal/template"
)

func TestCreateWorkerFromTemplateModelDefaults(t *testing.T) {
	for _, runtimeKind := range []string{RuntimeKindCodex, RuntimeKindDSH} {
		for _, tc := range []struct {
			name        string
			defaults    *apitypes.TemplateModelConfig
			profile     AgentProfile
			selector    string
			wantModel   string
			wantEffort  string
			wantProfile string
		}{
			{name: "auto routing", defaults: &apitypes.TemplateModelConfig{ModelID: "auto", AutoProfile: "quality"}, wantModel: "auto", wantEffort: "auto", wantProfile: "quality"},
			{name: "physical override", defaults: &apitypes.TemplateModelConfig{ModelID: "auto", AutoProfile: "quality"}, profile: AgentProfile{ModelProviderID: "remote", ModelID: "physical"}, wantModel: "physical", wantEffort: "auto"},
			{name: "legacy", wantModel: "platform-model", wantEffort: "auto"},
			{name: "model only", defaults: &apitypes.TemplateModelConfig{ModelID: "template-model"}, wantModel: "template-model", wantEffort: "auto"},
			{name: "effort only", defaults: &apitypes.TemplateModelConfig{ReasoningEffort: "high"}, wantModel: "platform-model", wantEffort: "high"},
			{name: "both", defaults: &apitypes.TemplateModelConfig{ModelID: "template-model", ReasoningEffort: "high"}, wantModel: "template-model", wantEffort: "high"},
			{name: "request model", defaults: &apitypes.TemplateModelConfig{ModelID: "template-model", ReasoningEffort: "high"}, profile: AgentProfile{ModelProviderID: "remote", ModelID: "request-model"}, wantModel: "request-model", wantEffort: "high"},
			{name: "request effort", defaults: &apitypes.TemplateModelConfig{ModelID: "template-model", ReasoningEffort: "high"}, profile: AgentProfile{ReasoningEffort: "medium"}, wantModel: "template-model", wantEffort: "medium"},
			{name: "request auto", defaults: &apitypes.TemplateModelConfig{ModelID: "template-model", ReasoningEffort: "high"}, profile: AgentProfile{ReasoningEffort: "auto"}, wantModel: "template-model", wantEffort: "auto"},
			{name: "request selector", defaults: &apitypes.TemplateModelConfig{ModelID: "template-model", ReasoningEffort: "high"}, selector: "remote.request-model", wantModel: "request-model", wantEffort: "high"},
			{name: "selector precedence", defaults: &apitypes.TemplateModelConfig{ModelID: "template-model"}, selector: "remote.request-model", profile: AgentProfile{ModelID: "other-model"}, wantModel: "request-model", wantEffort: "auto"},
		} {
			t.Run(runtimeKind+"/"+tc.name, func(t *testing.T) {
				t.Setenv("HOME", t.TempDir())
				hubSvc := mustNewLocalTemplateHubService(t, "worker", hub.Template{
					Name: "worker", RuntimeKind: runtimeKind, ModelConfig: tc.defaults,
				})
				var runtimeProfile agentruntime.Profile
				svc, err := NewControllerWithLLM(config.LLMConfig{
					Default: "remote.platform-model",
					Providers: map[string]config.ProviderConfig{
						"remote": {Status: "connected", BaseURL: "https://gateway.example/v1", APIKey: "test-platform-key", Models: []string{"platform-model"}},
					},
				}, config.ServerConfig{}, "", "", WithHubService(hubSvc), WithSandboxProvider(fakeProvider{name: "csghub"}), WithRuntime(fakeAgentRuntime{
					kind: runtimeKind,
					new: func(_ context.Context, spec agentruntime.Spec) (agentruntime.Handle, error) {
						runtimeProfile = spec.Profile
						return agentruntime.Handle{RuntimeID: spec.RuntimeID, HandleID: "template-worker"}, nil
					},
				}))
				if err != nil {
					t.Fatal(err)
				}
				defer svc.Close()
				created, err := svc.CreateRecord(context.Background(), CreateRequest{Spec: CreateAgentSpec{
					ID: "template-worker", Name: "template-worker", FromTemplate: "local.worker", AgentProfile: tc.profile, Profile: tc.selector,
				}})
				if err != nil {
					t.Fatal(err)
				}
				if created.AgentProfile.ModelProviderID != "remote" || created.AgentProfile.ModelID != tc.wantModel || created.AgentProfile.ReasoningEffort != tc.wantEffort {
					t.Fatalf("created model = %q/%q/%q, want remote/%s/%s", created.AgentProfile.ModelProviderID, created.AgentProfile.ModelID, created.AgentProfile.ReasoningEffort, tc.wantModel, tc.wantEffort)
				}
				if runtimeProfile.ModelID != tc.wantModel || runtimeProfile.ReasoningEffort != tc.wantEffort {
					t.Fatal("runtime did not receive the selected model and reasoning effort")
				}
				providerProfile := svc.hydrateProfileFromCatalog(created.AgentProfile)
				if providerProfile.BaseURL != "https://gateway.example/v1" || providerProfile.APIKey != "test-platform-key" {
					t.Fatal("template model lost the existing provider configuration")
				}
				published, err := svc.HubPublishSpec(created.ID, false)
				if err != nil {
					t.Fatal(err)
				}
				if published.ModelConfig == nil || published.ModelConfig.AutoProfile != tc.wantProfile || published.ModelConfig.ModelID != tc.wantModel || published.ModelConfig.ReasoningEffort != tc.wantEffort {
					t.Fatalf("published model defaults = %+v", published.ModelConfig)
				}
			})
		}
	}
}

func TestTemplateModelDefaultsRetainDetectedProvider(t *testing.T) {
	for _, tc := range []struct {
		name       string
		defaults   apitypes.TemplateModelConfig
		requested  string
		wantEffort string
	}{
		{name: "model only", defaults: apitypes.TemplateModelConfig{ModelID: "template-model"}, wantEffort: "medium"},
		{name: "template auto", defaults: apitypes.TemplateModelConfig{ModelID: "template-model", ReasoningEffort: "auto"}, wantEffort: "auto"},
		{name: "request auto", defaults: apitypes.TemplateModelConfig{ModelID: "template-model", ReasoningEffort: "high"}, requested: "auto", wantEffort: "auto"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			svc, err := NewControllerWithLLM(config.LLMConfig{
				DefaultProfile: "remote",
				Profiles: map[string]config.ModelConfig{
					"remote": {Provider: config.ProviderLLMAPI, BaseURL: "https://gateway.example/v1", APIKey: "test-platform-key", ModelID: "platform-model", ReasoningEffort: "medium"},
				},
			}, config.ServerConfig{}, "", "")
			if err != nil {
				t.Fatal(err)
			}
			defer svc.Close()
			profile, err := svc.profileForCreateRequest(context.Background(), &CreateAgentSpec{
				Name: "worker", RuntimeKind: RuntimeKindCodex, TemplateModelConfig: &tc.defaults,
				AgentProfile: AgentProfile{ReasoningEffort: tc.requested},
			})
			if err != nil {
				t.Fatal(err)
			}
			if profile.ModelProviderID != "remote" || profile.ModelID != "template-model" || profile.ReasoningEffort != tc.wantEffort {
				t.Fatalf("model = %q/%q/%q, want remote/template-model/%s", profile.ModelProviderID, profile.ModelID, profile.ReasoningEffort, tc.wantEffort)
			}
			runtimeProfile := svc.hydrateProfileFromCatalog(profile)
			if runtimeProfile.BaseURL != "https://gateway.example/v1" || runtimeProfile.APIKey != "test-platform-key" {
				t.Fatal("template model lost the detected provider configuration")
			}
		})
	}
}

func TestProvisionedTemplateAutoProfileOnCreateAndReload(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("OPENCSG_SANDBOX_TYPE", "csgclaw")
	t.Setenv("TEMPLATE_ID", "official.worker")
	t.Setenv("CSGCLAW_LLM_MODEL", "auto")
	t.Setenv(config.AutoRoutingProfileEnv, "quality")
	original := &apitypes.TemplateModelConfig{ModelID: "physical", ReasoningEffort: "low"}
	svc, err := NewControllerWithLLM(config.LLMConfig{}, config.ServerConfig{}, "", "", WithProvisionedTemplateWorker("agent-bootstrap"))
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	spec := svc.applyTemplateDefaults(CreateAgentSpec{ID: "bootstrap", sourceTemplateRef: "official.worker"}, hub.Template{ModelConfig: original})
	if got := spec.TemplateModelConfig; got.ModelID != "auto" || got.AutoProfile != "quality" || got.ReasoningEffort != "low" {
		t.Fatalf("managed model defaults = %+v", got)
	}
	other := svc.applyTemplateDefaults(CreateAgentSpec{ID: "bootstrap", sourceTemplateRef: "local.other"}, hub.Template{ModelConfig: original})
	if other.TemplateModelConfig.ModelID != "physical" {
		t.Fatal("other template inherited sandbox selection")
	}
	peer := svc.applyTemplateDefaults(CreateAgentSpec{ID: "peer", sourceTemplateRef: "official.worker"}, hub.Template{ModelConfig: original})
	if *peer.TemplateModelConfig != *original || peer.TemplateModelConfig.ModelID != "physical" {
		t.Fatal("same-template peer inherited deployment defaults")
	}
	saved := Agent{ID: "bootstrap", Name: "worker", Role: RoleWorker, RuntimeKind: RuntimeKindCodex, SourceTemplateRef: "official.worker", AgentProfile: AgentProfile{ModelProviderID: "remote", ModelID: "physical"}}
	for _, profile := range []AgentProfile{{ModelProviderID: "remote", ModelID: "physical"}, {ModelProviderID: "remote", ModelID: "auto", AutoProfile: "quick"}} {
		peer := saved
		peer.ID, peer.AgentProfile = "peer", profile
		loaded, err := svc.normalizeLoadedAgent(peer)
		if err != nil || loaded.AgentProfile.ModelID != profile.ModelID || loaded.AgentProfile.AutoProfile != profile.AutoProfile {
			t.Fatalf("same-template peer reloaded as %s/%s, err=%v", loaded.AgentProfile.ModelID, loaded.AgentProfile.AutoProfile, err)
		}
	}
	restored, err := svc.normalizeLoadedAgent(saved)
	if err != nil || restored.AgentProfile.ModelID != "auto" || restored.AgentProfile.AutoProfile != "quality" {
		t.Fatalf("reloaded selection = %s/%s, err=%v", restored.AgentProfile.ModelID, restored.AgentProfile.AutoProfile, err)
	}
	t.Setenv(config.AutoRoutingProfileEnv, "")
	restored, err = svc.normalizeLoadedAgent(restored)
	if err != nil || restored.AgentProfile.ModelID != "auto" || restored.AgentProfile.AutoProfile != "" {
		t.Fatalf("cleared Auto tier = %s/%s, err=%v", restored.AgentProfile.ModelID, restored.AgentProfile.AutoProfile, err)
	}
	t.Setenv("CSGCLAW_LLM_MODEL", "physical")
	restored, err = svc.normalizeLoadedAgent(restored)
	if err != nil || restored.AgentProfile.ModelID != "physical" || restored.AgentProfile.AutoProfile != "" {
		t.Fatalf("reset selection = %s/%s, err=%v", restored.AgentProfile.ModelID, restored.AgentProfile.AutoProfile, err)
	}
}

func TestTemplateRefreshAutoProfileRespectsProvisionedWorker(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("OPENCSG_SANDBOX_TYPE", "csgclaw")
	t.Setenv("TEMPLATE_ID", "local.worker")
	t.Setenv("CSGCLAW_LLM_MODEL", "auto")
	t.Setenv(config.AutoRoutingProfileEnv, "quality")
	svc, err := NewControllerWithLLM(config.LLMConfig{}, config.ServerConfig{}, "", "", WithProvisionedTemplateWorker("bound"))
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	for _, tc := range []struct{ worker, model, tier, wantModel, wantTier string }{
		{"bound", "physical", "", "auto", "quality"},
		{"peer", "physical", "", "physical", ""},
		{"peer", "auto", "quick", "auto", "quick"},
		{"peer", "auto", "", "auto", "previous"},
	} {
		current := Agent{ID: tc.worker, AgentProfile: AgentProfile{ModelProviderID: "remote", ModelID: "auto", AutoProfile: "previous"}}
		var overlay hub.WorkerOverlay
		overlay.Model.ID = &tc.model
		if tc.tier != "" {
			overlay.Model.AutoProfile = &tc.tier
		}
		update, err := svc.templateRefreshConfig(t.Context(), current, "local.worker", overlay)
		if err != nil {
			t.Fatal(err)
		}
		effective := current.AgentProfile
		if update.AgentProfile != nil {
			effective = *update.AgentProfile
		}
		if effective.ModelID != tc.wantModel || effective.AutoProfile != tc.wantTier {
			t.Fatalf("refresh %s from %s/%s: got %s/%s", tc.worker, tc.model, tc.tier, effective.ModelID, effective.AutoProfile)
		}
	}
}
