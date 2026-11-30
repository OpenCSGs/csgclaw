import {
  MODEL_PROVIDER_IDS,
  modelProviderConfigUsesOpenCSG,
  modelProviderDisplayNameExists,
  nextAvailableModelProviderDisplayName,
  modelProviderCatalogForAgentAvailability,
  modelProviderCatalogWithModels,
  modelProviderCatalogForOpenCSGState,
  modelProviderOptionsFromCatalog,
  modelProviderSelectOptionsFromCatalog,
  modelReasoningEfforts,
  normalizeModelProviderCatalog,
  parseModelProviderModelsText,
  providerStatusTone,
} from "@/models/modelProviders";

it("preserves advertised reasoning levels and offers no guesses for unknown Codex models", () => {
  const catalog = normalizeModelProviderCatalog({
    providers: [
      {
        id: "codex",
        status: "connected",
        models: ["gpt-5.6-luna", "unknown"],
        reasoning_efforts: { "gpt-5.6-luna": ["none", "low", "medium", "high", "xhigh", "max"], unknown: [] },
      },
    ],
  });
  const providers = modelProviderSelectOptionsFromCatalog(catalog);
  expect(modelReasoningEfforts(providers, "codex", "gpt-5.6-luna")).toEqual([
    "none",
    "low",
    "medium",
    "high",
    "xhigh",
    "max",
  ]);
  expect(modelReasoningEfforts(providers, "codex", "unknown")).toEqual([]);
  expect(modelReasoningEfforts(providers, "codex", "new-model")).toEqual([]);
});

describe("model provider catalog helpers", () => {
  it.each(["codex", "claude_code"])("keeps failed %s unavailable despite cached or discovered models", (id) => {
    const catalog = normalizeModelProviderCatalog({
      providers: [{ id, builtin: true, status: "failed", models: ["cached-model"], image_models: ["cached-image"] }],
    });
    const staleOptions = [
      {
        value: `${id}.discovered-model`,
        label: "discovered-model",
        providerID: id,
        providerDisplayName: id,
        providerAvatar: "",
        modelID: "discovered-model",
      },
    ];
    const refreshed = modelProviderCatalogWithModels(catalog, id, ["discovered-model"]);
    expect(modelProviderOptionsFromCatalog(refreshed)).toEqual([]);
    expect(modelProviderSelectOptionsFromCatalog(refreshed, staleOptions)).toEqual([]);
    const recovered = modelProviderCatalogWithModels(catalog, id, ["available-model"], { confirmedConnected: true });
    expect(modelProviderSelectOptionsFromCatalog(recovered)).toMatchObject([{ id, models: ["available-model"] }]);
    expect(modelProviderSelectOptionsFromCatalog(recovered)[0].disabled).not.toBe(true);
  });

  it("uses only the canonical OpenCSG model provider id for authentication guards", () => {
    expect(MODEL_PROVIDER_IDS.OpenCSG).toBe("opencsg");
    expect(modelProviderConfigUsesOpenCSG({ model_provider_id: "opencsg" })).toBe(true);
    expect(modelProviderConfigUsesOpenCSG({ model_provider_id: " opencsg " })).toBe(true);
    expect(modelProviderConfigUsesOpenCSG({ model_provider_id: "csghub" })).toBe(false);
    expect(modelProviderConfigUsesOpenCSG({ model_provider_id: "open-csg" })).toBe(false);
    expect(modelProviderConfigUsesOpenCSG(undefined)).toBe(false);
  });

  it("normalizes builtins before custom OpenAI-compatible providers", () => {
    const catalog = normalizeModelProviderCatalog({
      default_selector: "openai.gpt-4.1",
      providers: [
        {
          id: "opencsg",
          kind: "opencsg",
          builtin: true,
          display_name: "OpenCSG",
          base_url: "https://ai.space.opencsg.com/v1",
          status: "connected",
          models: ["opencsg/deepseek-v4"],
        },
        {
          id: "openai",
          kind: "openai_compatible",
          display_name: "Team OpenAI",
          api_key_set: true,
          status: "connected",
          models: ["gpt-4.1"],
        },
        {
          id: "codex",
          kind: "codex",
          builtin: true,
          display_name: "Codex",
          status: "connected",
          models: ["gpt-5.5"],
        },
        {
          id: "csghub-lite",
          kind: "csghub_lite",
          builtin: true,
          display_name: "CSGHub Lite",
          base_url: "http://127.0.0.1:11435/v1",
          status: "connected",
          models: ["qwen3"],
        },
        {
          id: "claude_code",
          kind: "claude_code",
          builtin: true,
          display_name: "Claude Code",
          status: "connected",
          models: ["claude-sonnet"],
        },
      ],
    } as Record<string, unknown>);

    expect(catalog.providers.map((provider) => provider.id)).toEqual([
      "opencsg",
      "csghub-lite",
      "codex",
      "claude_code",
      "openai",
    ]);
    expect(catalog.builtinProviders.map((provider) => provider.id)).toEqual([
      "opencsg",
      "csghub-lite",
      "codex",
      "claude_code",
    ]);
    expect(catalog.customProviders.map((provider) => provider.id)).toEqual(["openai"]);
    expect("default_selector" in catalog).toBe(false);
  });

  it("creates grouped model options from catalog providers", () => {
    const catalog = normalizeModelProviderCatalog({
      providers: [
        {
          id: "codex",
          kind: "codex",
          builtin: true,
          display_name: "Codex",
          status: "connected",
          models: ["gpt-5.5"],
        },
      ],
    });

    expect(modelProviderOptionsFromCatalog(catalog)).toEqual([
      {
        value: "codex.gpt-5.5",
        label: "Codex / gpt-5.5",
        providerID: "codex",
        providerDisplayName: "Codex",
        providerAvatar: "model-providers/codex.svg",
        modelID: "gpt-5.5",
        builtin: true,
      },
    ]);
  });

  it("filters Codex from agent provider choices when Codex CLI is unavailable", () => {
    const catalog = normalizeModelProviderCatalog({
      providers: [
        {
          id: "codex",
          kind: "codex",
          builtin: true,
          display_name: "Codex",
          status: "connected",
          models: ["gpt-5.5"],
        },
        {
          id: "opencsg",
          kind: "opencsg",
          builtin: true,
          display_name: "OpenCSG",
          status: "connected",
          models: ["deepseek-v4"],
        },
      ],
    });

    const filtered = modelProviderCatalogForAgentAvailability(catalog, { codexAvailable: false });

    expect(filtered?.providers.map((provider) => provider.id)).toEqual(["opencsg"]);
    expect(modelProviderOptionsFromCatalog(filtered).map((option) => option.providerID)).toEqual(["opencsg"]);
    expect(modelProviderSelectOptionsFromCatalog(filtered).map((option) => option.id)).toEqual(["opencsg"]);
  });

  it("uses the selected OpenCSG environment and hides cached models while signed out", () => {
    const catalog = normalizeModelProviderCatalog({
      providers: [
        {
          id: "opencsg",
          kind: "opencsg",
          builtin: true,
          display_name: "OpenCSG",
          base_url: "https://ai.space.opencsg.com/v1",
          status: "connected",
          models: ["prod-model"],
          message: "connected",
          last_checked_at: "2026-07-16T09:00:00Z",
        },
      ],
    });

    const signedOut = modelProviderCatalogForOpenCSGState(catalog, {
      aiGatewayBaseURL: "https://opencsg-stg.com/aigateway/v1/",
      authenticationRequiredMessage: "需要登录 OpenCSG",
      authenticated: false,
    });

    expect(signedOut?.providers[0]).toMatchObject({
      base_url: "https://opencsg-stg.com/aigateway/v1",
      models: [],
      status: "failed",
      message: "需要登录 OpenCSG",
    });
    expect(signedOut?.providers[0]?.last_checked_at).toBeUndefined();
    expect(signedOut?.builtinProviders[0]).toBe(signedOut?.providers[0]);
  });

  it("maps OpenCSG aliases and avatar as a built-in provider", () => {
    const catalog = normalizeModelProviderCatalog({
      providers: [
        { status: "connected", id: "open-csg", display_name: "OpenCSG", builtin: true, models: ["deepseek-v4"] },
      ],
    });

    expect(catalog.providers[0]).toMatchObject({
      id: "opencsg",
      builtin: true,
      display_name: "OpenCSG",
    });
    expect(modelProviderOptionsFromCatalog(catalog)[0]).toMatchObject({
      providerAvatar: "model-providers/opencsg.svg",
      providerID: "opencsg",
      value: "opencsg.deepseek-v4",
    });
  });

  it("keeps unicode custom provider ids visible in the catalog", () => {
    const catalog = normalizeModelProviderCatalog({
      providers: [
        {
          id: "智谱",
          display_name: "智谱",
          brand_name: "智谱 GLM",
          base_url: "https://open.bigmodel.cn/api/paas/v4",
          status: "connected",
          models: ["glm-5.2"],
        },
      ],
    });

    expect(catalog.providers).toHaveLength(1);
    expect(catalog.providers[0]).toMatchObject({
      id: "智谱",
      display_name: "智谱",
      preset: "zhipu",
      brand_name: "智谱 GLM",
    });
    expect(modelProviderSelectOptionsFromCatalog(catalog)[0].brandName).toBe("智谱 GLM");
  });

  it("infers custom provider presets from persisted metadata and base URLs", () => {
    const catalog = normalizeModelProviderCatalog({
      providers: [
        { id: "team-openai", display_name: "Team OpenAI", preset: "openai", models: [] },
        { id: "team-zhipu", display_name: "Team Zhipu", base_url: "https://open.bigmodel.cn/api/paas/v4", models: [] },
        { id: "team-custom", display_name: "Team Custom", base_url: "https://proxy.internal/v1", models: [] },
      ],
    });

    expect(catalog.providers.map((provider) => provider.preset)).toEqual(["custom", "openai", "zhipu"]);
  });

  it("maps provider statuses to sidebar dot tones", () => {
    expect(providerStatusTone("connected")).toBe("online");
    expect(providerStatusTone("failed")).toBe("warning");
    expect(providerStatusTone("unconfigured")).toBe("warning");
    expect(providerStatusTone("error")).toBe("warning");
    expect(providerStatusTone("unknown")).toBe("neutral");
    expect(providerStatusTone("unknown", { builtin: true })).toBe("online");
  });

  it("detects duplicate provider display names", () => {
    const catalog = normalizeModelProviderCatalog({
      providers: [
        { id: "codex", display_name: "Codex", builtin: true, models: [] },
        { id: "openai", display_name: "OpenAI API", models: [] },
      ],
    });

    expect(modelProviderDisplayNameExists(catalog, " openai   api ")).toBe(true);
    expect(modelProviderDisplayNameExists(catalog, "Codex")).toBe(true);
  });

  it.each([
    { names: [], expected: "Test API" },
    { names: ["test api"], expected: "Test API 2" },
    { names: [" Test  API ", "test api 2", "Test API 4"], expected: "Test API 3" },
  ])("chooses an available default display name for $names", ({ names, expected }) => {
    const catalog = normalizeModelProviderCatalog({
      providers: names.map((display_name, index) => ({ id: `provider-${index}`, display_name, models: [] })),
    });
    expect(nextAvailableModelProviderDisplayName(catalog, "Test API")).toBe(expected);
    expect(nextAvailableModelProviderDisplayName(null, " Test API ")).toBe("Test API");
  });

  it("parses model text from comma and newline separated input", () => {
    expect(parseModelProviderModelsText("gpt-4.1, gpt-4.1\n gpt-4.1-mini \n\nqwen3")).toEqual([
      "gpt-4.1",
      "gpt-4.1-mini",
      "qwen3",
    ]);
  });

  it("merges discovered model options into catalog providers that have no persisted models yet", () => {
    const catalog = normalizeModelProviderCatalog({
      providers: [{ status: "connected", id: "codex", display_name: "Codex", builtin: true, models: [] }],
    });

    const options = modelProviderSelectOptionsFromCatalog(catalog, [
      {
        value: "codex.gpt-5.5",
        label: "Codex / gpt-5.5",
        providerID: "codex",
        providerDisplayName: "Codex",
        providerAvatar: "model-providers/codex.svg",
        modelID: "gpt-5.5",
        builtin: true,
      },
    ]);

    expect(options).toMatchObject([{ id: "codex", displayName: "Codex", models: ["gpt-5.5"] }]);
  });

  it("replaces stale provider models with a successful live discovery", () => {
    const catalog = normalizeModelProviderCatalog({
      providers: [
        {
          id: "csghub-lite",
          display_name: "CSGHub Lite",
          builtin: true,
          status: "connected",
          models: ["stale-model"],
        },
        { id: "codex", display_name: "Codex", builtin: true, models: ["gpt-5.5"] },
      ],
    });

    const refreshed = modelProviderCatalogWithModels(catalog, "csghub_lite", [
      "Qwen/Qwen3-0.6B-GGUF",
      "Qwen/Qwen3-0.6B-GGUF",
    ]);

    expect(refreshed?.providers.find((provider) => provider.id === "csghub-lite")?.models).toEqual([
      "Qwen/Qwen3-0.6B-GGUF",
    ]);
    expect(refreshed?.providers.find((provider) => provider.id === "codex")?.models).toEqual(["gpt-5.5"]);
    const empty = modelProviderCatalogWithModels(catalog, "csghub_lite", []);
    expect(empty?.providers.find((provider) => provider.id === "csghub-lite")?.models).toEqual([]);
    expect(modelProviderCatalogWithModels(catalog, "csghub_lite", undefined)).toBe(catalog);
  });
});

it.each([null, normalizeModelProviderCatalog({ providers: [] })])(
  "does not infer connected services from stale fallback options: %j",
  (catalog) => {
    expect(
      modelProviderSelectOptionsFromCatalog(catalog, [
        {
          value: "missing.stale",
          label: "stale",
          providerID: "missing",
          providerDisplayName: "Missing",
          providerAvatar: "",
          modelID: "stale",
        },
      ]),
    ).toEqual([]);
  },
);

it("carries optional balance and quota data from the catalog into provider selections", () => {
  const catalog = normalizeModelProviderCatalog({
    providers: [
      { id: "cash", status: "connected", balance: { remaining: "0", currency: "CNY" } },
      { id: "plan", status: "connected", quota: { used: 80, total: 100, expires_at: "2026-12-01T08:00:00Z" } },
      { id: "partial", status: "connected", balance: { kind: "quota", remaining: 5, unit: "tokens" } },
      { id: "invalid", status: "connected", balance: { remaining: "5oops" } },
    ],
  });
  const byID = new Map(
    modelProviderSelectOptionsFromCatalog(catalog).map((provider) => [provider.id, provider.balance]),
  );
  expect(byID.get("cash")).toMatchObject({ kind: "balance", remaining: 0, currency: "CNY" });
  expect(byID.get("plan")).toMatchObject({ kind: "quota", remaining: 20, expires_at: "2026-12-01T08:00:00Z" });
  expect(byID.get("partial")).toMatchObject({ kind: "quota", remaining: 5, unit: "tokens" });
  expect(byID.get("invalid")).toBeUndefined();
});
