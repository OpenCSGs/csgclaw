package agents

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"

	"csgclaw/internal/apitypes"
	"csgclaw/internal/config"
	"csgclaw/internal/localstore"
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
			invalidTier bool
		}{
			{name: "auto routing", defaults: &apitypes.TemplateModelConfig{ModelID: "auto", AutoProfile: "quality"}, wantModel: "auto", wantEffort: "auto", wantProfile: "quality"},
			{name: "tier only", defaults: &apitypes.TemplateModelConfig{ModelID: "auto", AutoProfile: "quick"}, profile: AgentProfile{AutoProfile: "quality"}, wantModel: "auto", wantEffort: "auto", wantProfile: "quality"},
			{name: "tier on physical template", defaults: &apitypes.TemplateModelConfig{ModelID: "physical"}, profile: AgentProfile{AutoProfile: "quality"}, invalidTier: true},
			{name: "override to physical with tier", defaults: &apitypes.TemplateModelConfig{ModelID: "auto", AutoProfile: "quick"}, profile: AgentProfile{ModelProviderID: "remote", ModelID: "physical", AutoProfile: "quality"}, invalidTier: true},
			{name: "invalid tier on Auto", defaults: &apitypes.TemplateModelConfig{ModelID: "auto"}, profile: AgentProfile{AutoProfile: "bad tier"}, invalidTier: true},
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
				if tc.invalidTier {
					var invalid *config.ModelValidationError
					if !errors.As(err, &invalid) {
						t.Fatalf("creation error = %v, want model validation error", err)
					}
					return
				}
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
		name          string
		defaults      apitypes.TemplateModelConfig
		requested     string
		requestedTier string
		wantEffort    string
	}{
		{name: "tier only", defaults: apitypes.TemplateModelConfig{ModelID: "auto", AutoProfile: "quick"}, requestedTier: "quality", wantEffort: "medium"},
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
				AgentProfile: AgentProfile{ReasoningEffort: tc.requested, AutoProfile: tc.requestedTier},
			})
			if err != nil {
				t.Fatal(err)
			}
			if profile.ModelProviderID != "remote" || profile.ModelID != tc.defaults.ModelID || profile.AutoProfile != tc.requestedTier || profile.ReasoningEffort != tc.wantEffort {
				t.Fatalf("model = %s/%s, tier = %q, effort = %q", profile.ModelProviderID, profile.ModelID, profile.AutoProfile, profile.ReasoningEffort)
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
	spec, err := svc.applyTemplateDefaults(CreateAgentSpec{ID: "bootstrap", sourceTemplateRef: "official.worker"}, hub.Template{ModelConfig: original})
	if err != nil {
		t.Fatal(err)
	}
	if got := spec.TemplateModelConfig; got.ModelID != "auto" || got.AutoProfile != "quality" || got.ReasoningEffort != "low" {
		t.Fatalf("managed model defaults = %+v", got)
	}
	other, err := svc.applyTemplateDefaults(CreateAgentSpec{ID: "bootstrap", sourceTemplateRef: "local.other"}, hub.Template{ModelConfig: original})
	if err != nil {
		t.Fatal(err)
	}
	if other.TemplateModelConfig.ModelID != "physical" {
		t.Fatal("other template inherited sandbox selection")
	}
	peer, err := svc.applyTemplateDefaults(CreateAgentSpec{ID: "peer", sourceTemplateRef: "official.worker"}, hub.Template{ModelConfig: original})
	if err != nil {
		t.Fatal(err)
	}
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

func TestReloadRestoresDeploymentModelForBoundTemplateOnly(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", os.Getenv("HOME"))
	t.Setenv("OPENCSG_SANDBOX_TYPE", "csgclaw")
	t.Setenv("TEMPLATE_ID", "official.worker")
	t.Setenv("CSGCLAW_LLM_MODEL", "auto")
	t.Setenv(config.AutoRoutingProfileEnv, "quality")
	path, err := config.DefaultStatePath()
	if err != nil {
		t.Fatal(err)
	}
	if err := localstore.WriteSection(path, "agents", json.RawMessage(`{"items":[
        {"id":"agent-bootstrap","name":"bootstrap","role":"worker","source_template_ref":"official.worker","runtime":{"kind":"codex"},"model_config":{"model_provider_id":"remote","model_id":"physical"}},
        {"id":"agent-peer","name":"peer","role":"worker","source_template_ref":"official.worker","runtime":{"kind":"codex"},"model_config":{"model_provider_id":"remote","model_id":"physical"}}
    ]}`)); err != nil {
		t.Fatal(err)
	}
	svc, err := NewControllerWithLLM(config.LLMConfig{}, config.ServerConfig{}, "", path, WithProvisionedTemplateWorker("agent-bootstrap"))
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	if got, ok := svc.Agent("bootstrap"); !ok || got.AgentProfile.ModelID != "auto" || got.AgentProfile.AutoProfile != "quality" {
		t.Fatalf("bound model: %q/%q", got.AgentProfile.ModelID, got.AgentProfile.AutoProfile)
	}
	if got, ok := svc.Agent("peer"); !ok || got.AgentProfile.ModelID != "physical" || got.AgentProfile.AutoProfile != "" {
		t.Fatalf("unbound model: %q/%q", got.AgentProfile.ModelID, got.AgentProfile.AutoProfile)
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

func TestPublishOpenCSGAutoPreset(t *testing.T) {
	for _, tc := range []struct{ name, provider, url, model, wantModel, wantTier string }{
		{"built-in quality", "opencsg", "https://aigateway.opencsg.com/v1", "auto:quality", "auto", "quality"},
		{"catalog gateway economy", "remote", "https://aigateway.opencsg.com/v1", "auto:economy", "auto", "economy"},
		{"third party literal", "other", "https://third-party.example/v1", "auto:quality", "auto:quality", ""},
		{"unknown literal", "remote", "https://aigateway.opencsg.com/v1", "auto:custom", "auto:custom", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			svc, err := NewControllerWithLLM(config.LLMConfig{Default: tc.provider + "." + tc.model, Providers: map[string]config.ProviderConfig{
				tc.provider: {Status: "connected", BaseURL: tc.url, APIKey: "test-key", Models: []string{tc.model}},
			}}, config.ServerConfig{}, "", "", WithRuntime(fakeAgentRuntime{kind: RuntimeKindCodex}), WithSandboxProvider(fakeProvider{name: "csghub"}))
			if err != nil {
				t.Fatal(err)
			}
			defer svc.Close()
			worker, err := svc.CreateRecord(t.Context(), CreateRequest{Spec: CreateAgentSpec{ID: "worker", Name: "worker", RuntimeKind: RuntimeKindCodex, AgentProfile: AgentProfile{ModelProviderID: tc.provider, ModelID: tc.model, ReasoningEffort: "low"}}})
			if err != nil {
				t.Fatal(err)
			}
			published, err := svc.HubPublishSpec(worker.ID, false)
			if err != nil {
				t.Fatal(err)
			}
			want := apitypes.TemplateModelConfig{ModelID: tc.wantModel, AutoProfile: tc.wantTier, ReasoningEffort: "low"}
			if published.ModelConfig == nil || *published.ModelConfig != want {
				t.Fatalf("published model = %+v, want %+v", published.ModelConfig, want)
			}
		})
	}
}
