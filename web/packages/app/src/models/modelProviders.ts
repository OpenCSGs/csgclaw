import { normalizeModelProviderBalance, type ModelProviderBalance } from "@/models/modelProviderBalance";
import { normalizeReasoningEfforts } from "@/models/reasoning";
import {
  normalizeModelMetadataMap,
  normalizeModelOverrides,
  type ModelMetadata,
  type ModelOverride,
} from "@/models/modelMetadata";
import type { ProviderName } from "@/models/agents";
import { normalizeModelProviderPreset, type ModelProviderPreset } from "@/models/modelProviderPresets";
import type { LocaleCode, TranslateFn } from "@/models/conversations";
import { messages } from "@/shared/i18n/messages";

export const MODEL_PROVIDER_IDS = {
  OpenCSG: "opencsg",
  CSGHubLite: "csghub-lite",
  Codex: "codex",
  ClaudeCode: "claude_code",
} as const;

export const OPENCSG_AUTO_MODEL_ID = "auto";
const openCSGAutoTiers = {
  "auto:economy": "Economy",
  "auto:balanced": "Balanced",
  [OPENCSG_AUTO_MODEL_ID]: "Balanced",
  "auto:quality": "Quality",
} as const;
const openCSGAutoModelIDs = Object.keys(openCSGAutoTiers) as (keyof typeof openCSGAutoTiers)[];

export const BUILTIN_MODEL_PROVIDER_IDS = [
  MODEL_PROVIDER_IDS.OpenCSG,
  MODEL_PROVIDER_IDS.CSGHubLite,
  MODEL_PROVIDER_IDS.Codex,
  MODEL_PROVIDER_IDS.ClaudeCode,
] as const;
const MODEL_PROVIDER_AVATARS: Record<string, string> = {
  [MODEL_PROVIDER_IDS.OpenCSG]: "model-providers/opencsg.svg",
  [MODEL_PROVIDER_IDS.CSGHubLite]: "model-providers/csghub-lite.png",
  [MODEL_PROVIDER_IDS.Codex]: "model-providers/codex.svg",
  [MODEL_PROVIDER_IDS.ClaudeCode]: "model-providers/claude-code.svg",
  openai: "model-providers/openai-api.svg",
  zhipu: "model-providers/zhipu.svg",
  deepseek: "model-providers/deepseek.svg",
  custom: "model-providers/customize.svg",
};

const builtinRank = new Map<string, number>(BUILTIN_MODEL_PROVIDER_IDS.map((id, index) => [id, index]));

export type ModelProviderStatus = "unknown" | "connected" | "failed" | string;

export type ModelProvider = {
  balance?: ModelProviderBalance;
  modelQuotas?: ReadonlyMap<string, ModelProviderBalance>;
  reasoning_efforts?: Record<string, string[]>;
  model_metadata?: Record<string, ModelMetadata>;
  model_defaults?: Record<string, ModelMetadata>;
  model_overrides?: Record<string, ModelOverride>;
  id: string;
  brand_name?: string;
  kind: string;
  display_name: string;
  preset: ModelProviderPreset;
  avatar?: string;
  service_name?: string;
  region?: string;
  api_protocol?: string;
  model_source?: string;
  builtin: boolean;
  base_url?: string;
  api_key_set?: boolean;
  api_key_preview?: string;
  headers?: Record<string, unknown>;
  models: string[];
  openCSGGateway?: boolean;
  imageModels?: string[];
  imageMetadata?: Record<string, ImageModelCapabilities>;
  videoModels?: string[];
  speechModels?: string[];
  reasoning_effort?: string;
  status: ModelProviderStatus;
  message?: string;
  last_checked_at?: string;
};

export type ModelProviderCatalog = {
  providers: ModelProvider[];
  builtinProviders: ModelProvider[];
  customProviders: ModelProvider[];
};

export type ModelProviderOption = {
  value: string;
  label: string;
  providerID: string;
  providerDisplayName: string;
  providerAvatar: string;
  modelID: string;
  builtin?: boolean;
};

type ImageModelCapabilities = { textToImage: boolean; imageToImage: boolean };

type ModelCapacity = Pick<ModelProvider, "model_defaults" | "model_metadata">;

export type ModelProviderSelectOption = ModelCapacity & {
  apiProtocol?: string;
  balance?: ModelProviderBalance;
  modelQuotas?: ReadonlyMap<string, ModelProviderBalance>;
  base_url?: string;
  reasoningEfforts?: Record<string, string[]>;
  brandName?: string;
  serviceName?: string;
  avatar: string;
  builtin?: boolean;
  disabled?: boolean;
  displayName: string;
  id: string;
  lastCheckedAt?: string;
  models: string[];
  openCSGGateway?: boolean;
  imageModels?: string[];
  imageMetadata?: Record<string, ImageModelCapabilities>;
  videoModels?: string[];
  speechModels?: string[];
  value: string;
};

export type AgentModelProviderAvailability = {
  codexAvailable?: boolean;
};

export type ModelProviderConfigLike = {
  model_provider_id?: string | null;
};

export type OpenCSGModelProviderViewState = {
  aiGatewayBaseURL: string;
  authenticationRequiredMessage?: string;
  authenticated: boolean;
};

export function mergeModelProviderModelIDs(
  models: readonly string[],
  imageModels: readonly string[] = [],
  videoModels: readonly string[] = [],
  speechModels: readonly string[] = [],
): string[] {
  const generativeModels = new Set([...imageModels, ...videoModels, ...speechModels]);
  return Array.from(new Set([...models, ...imageModels, ...videoModels, ...speechModels])).sort(
    (a, b) => Number(generativeModels.has(a)) - Number(generativeModels.has(b)),
  );
}

export function modelProviderConfigUsesOpenCSG(config: ModelProviderConfigLike | null | undefined): boolean {
  return String(config?.model_provider_id ?? "").trim() === MODEL_PROVIDER_IDS.OpenCSG;
}

function openCSGAutoTier(providerID: string, modelID: string, openCSGGateway = false) {
  if (!openCSGGateway && normalizeModelProviderID(providerID) !== MODEL_PROVIDER_IDS.OpenCSG) return undefined;
  const id = modelID.trim().toLowerCase();
  return Object.hasOwn(openCSGAutoTiers, id) ? openCSGAutoTiers[id as keyof typeof openCSGAutoTiers] : undefined;
}

export function modelPickerLabel(t: TranslateFn, providerID: string, modelID: string, openCSGGateway?: boolean) {
  const tier = openCSGAutoTier(providerID, modelID, openCSGGateway);
  return tier ? `${t("modelProviderAutoName")} · ${t(`modelProviderAutoTier${tier}`)}` : modelID;
}

export function modelPickerHint(t: TranslateFn, providerID: string, modelID: string, openCSGGateway?: boolean) {
  const tier = openCSGAutoTier(providerID, modelID, openCSGGateway);
  return tier ? t(`modelProviderAutoHint${tier}`) : undefined;
}

const minimumChatContext = 100_000;

// Only the provider can declare the deployment limit. A local override changes
// the context budget, while the unmodified metadata retains the original limit.
export function insufficientModelContext(provider: ModelCapacity | undefined, model: string) {
  const metadata = provider?.model_defaults?.[model] ?? provider?.model_metadata?.[model];
  return metadata?.context_source === "provider" &&
    metadata.context_window > 0 &&
    metadata.context_window < minimumChatContext
    ? metadata.context_window
    : undefined;
}

export function modelContextHint(t: TranslateFn, provider: ModelCapacity | undefined, model: string) {
  const capacity = insufficientModelContext(provider, model);
  return capacity ? t("modelContextTooSmall", { count: capacity.toLocaleString("en-US") }) : undefined;
}

export function chatModelOption(t: TranslateFn, provider: ModelPickerProvider & ModelCapacity, model: string) {
  const reason = modelContextHint(t, provider, model);
  return {
    disabled: Boolean(reason),
    tooltip: reason ?? modelPickerHint(t, provider.id, model, provider.openCSGGateway),
    qualifier: !reason && isRecommendedOpenCSGModel(provider, model) ? t("modelRecommended") : undefined,
  };
}

const openCSGRecommendedModels = ["qwen3.8-flash", "deepseek-v4.1-flash-1214", "glm-5.3-flash"];
const openCSGQARecommendedModels = [...openCSGRecommendedModels, "glm-5.2", "deepseek-v4.1-flash", "deepseek-v4-pro"];
type ModelPickerProvider = Pick<ModelProvider, "id" | "base_url" | "openCSGGateway">;

function recommendedOpenCSGModels(provider: ModelPickerProvider): readonly string[] {
  if (normalizeModelProviderID(provider.id) !== MODEL_PROVIDER_IDS.OpenCSG) return [];
  return /^https:\/\/qa\.opencsg\.com(?:\/|$)/i.test(provider.base_url ?? "")
    ? openCSGQARecommendedModels
    : openCSGRecommendedModels;
}

export function isRecommendedOpenCSGModel(provider: ModelPickerProvider, modelID: string): boolean {
  return (
    openCSGAutoTier(provider.id, modelID, provider.openCSGGateway) !== undefined ||
    recommendedOpenCSGModels(provider).includes(modelID.toLowerCase())
  );
}

export function modelPickerValue(
  provider: (ModelPickerProvider & { models: readonly string[] }) | undefined,
  modelID: string,
): string {
  if (
    provider &&
    modelID === OPENCSG_AUTO_MODEL_ID &&
    openCSGAutoTier(provider.id, modelID, provider.openCSGGateway) &&
    provider.models.includes("auto:balanced")
  ) {
    return "auto:balanced";
  }
  return modelID;
}

export function modelIDsForPicker(provider: ModelPickerProvider, models: readonly string[]): string[] {
  const recommendations = recommendedOpenCSGModels(provider);
  if (recommendations.length === 0 && !provider.openCSGGateway) return [...models];
  const choices = [...new Set(models.map((model) => modelPickerValue({ ...provider, models }, model)))];
  const auto = openCSGAutoModelIDs.flatMap((id) => choices.filter((model) => model.toLowerCase() === id));
  const recommended = recommendations.flatMap((id) => choices.filter((model) => model.toLowerCase() === id));
  const pinned = [...auto, ...recommended];
  return [...pinned, ...choices.filter((model) => !pinned.includes(model))];
}

export function modelIDsForProviderSelection(
  providerID: string,
  modelIDs: readonly string[],
  openCSGGateway = false,
): string[] {
  const models = [...modelIDs];
  const autoIndex = models.findIndex((modelID) => openCSGAutoTier(providerID, modelID, openCSGGateway) === "Balanced");
  if (autoIndex <= 0) {
    return models;
  }
  const [autoModel] = models.splice(autoIndex, 1);
  return [autoModel, ...models];
}

export function defaultModelIDForProvider(
  providerID: string,
  modelIDs: readonly string[],
  provider?: ModelCapacity & Pick<ModelProvider, "openCSGGateway" | "imageModels" | "videoModels" | "speechModels">,
): string {
  const openCSGGateway = provider?.openCSGGateway;
  const defaultModel =
    modelIDsForProviderSelection(providerID, modelIDs, openCSGGateway).find(
      (model) =>
        !provider?.imageModels?.includes(model) &&
        !provider?.videoModels?.includes(model) &&
        !provider?.speechModels?.includes(model) &&
        !insufficientModelContext(provider, model),
    ) || "";
  return modelPickerValue({ id: providerID, models: modelIDs, openCSGGateway }, defaultModel);
}

type RawCatalog = {
  providers?: unknown;
};

export function normalizeModelProviderCatalog(raw: RawCatalog | null | undefined): ModelProviderCatalog {
  const providers = (Array.isArray(raw?.providers) ? raw.providers : [])
    .map(normalizeModelProvider)
    .filter((provider): provider is ModelProvider => Boolean(provider.id));
  providers.sort(compareModelProviders);
  return {
    providers,
    builtinProviders: providers.filter((provider) => provider.builtin),
    customProviders: providers.filter((provider) => !provider.builtin),
  };
}

export function modelProviderCatalogForOpenCSGState(
  catalog: ModelProviderCatalog | null | undefined,
  state: OpenCSGModelProviderViewState,
): ModelProviderCatalog | null {
  if (!catalog) {
    return null;
  }
  const aiGatewayBaseURL = state.aiGatewayBaseURL.trim().replace(/\/+$/, "");
  const providers = catalog.providers.map((provider) => {
    if (provider.id !== MODEL_PROVIDER_IDS.OpenCSG) {
      return provider;
    }
    return {
      ...provider,
      ...(aiGatewayBaseURL ? { base_url: aiGatewayBaseURL } : {}),
      ...(!state.authenticated
        ? {
            last_checked_at: undefined,
            message: state.authenticationRequiredMessage,
            models: [],
            status: "failed",
          }
        : {}),
    };
  });
  return {
    providers,
    builtinProviders: providers.filter((provider) => provider.builtin),
    customProviders: providers.filter((provider) => !provider.builtin),
  };
}

export function normalizeModelProvider(raw: unknown): ModelProvider {
  const record = raw && typeof raw === "object" && !Array.isArray(raw) ? (raw as Record<string, unknown>) : {};
  const id = normalizeModelProviderID(record.id);
  const kind = String(record.kind ?? "").trim();
  const displayName = String(record.display_name ?? record.displayName ?? id).trim() || id;
  const models = normalizeModelIDs(record.models);
  const modelQuotas = new Map<string, ModelProviderBalance>();
  if (record.model_quotas && typeof record.model_quotas === "object" && !Array.isArray(record.model_quotas)) {
    for (const [model, rawQuota] of Object.entries(record.model_quotas)) {
      const quota = normalizeModelProviderBalance(rawQuota, "quota");
      if (quota?.kind === "quota") modelQuotas.set(model, quota);
    }
  }
  return {
    id,
    kind,
    balance: normalizeModelProviderBalance(record.balance) ?? normalizeModelProviderBalance(record.quota, "quota"),
    modelQuotas: modelQuotas.size ? modelQuotas : undefined,
    avatar: String(record.avatar || "") || undefined,
    brand_name: String(record.brand_name || "") || undefined,
    service_name: String(record.service_name || "") || undefined,
    region: String(record.region || "") || undefined,
    api_protocol: String(record.api_protocol || "") || undefined,
    model_source: String(record.model_source || "") || undefined,
    openCSGGateway: record.open_csg_gateway === true || undefined,
    imageModels: normalizeModelIDs(record.image_models),
    imageMetadata: normalizeImageMetadata(record.image_metadata),
    videoModels: normalizeModelIDs(record.video_models),
    speechModels: normalizeModelIDs(record.speech_models),
    model_metadata: normalizeModelMetadataMap(record.model_metadata),
    reasoning_efforts: normalizeReasoningEfforts(record.reasoning_efforts),
    model_defaults: normalizeModelMetadataMap(record.model_defaults),
    model_overrides: normalizeModelOverrides(record.model_overrides),
    display_name: displayName,
    preset: normalizeModelProviderPreset(record.preset ?? inferModelProviderPreset(id, record.base_url)),
    builtin: Boolean(record.builtin) || builtinRank.has(id),
    base_url: String(record.base_url ?? "").trim() || undefined,
    api_key_set: Boolean(record.api_key_set),
    api_key_preview: String(record.api_key_preview ?? "").trim() || undefined,
    headers:
      record.headers && typeof record.headers === "object" && !Array.isArray(record.headers)
        ? (record.headers as Record<string, unknown>)
        : undefined,
    models,
    reasoning_effort: String(record.reasoning_effort ?? "").trim() || undefined,
    status: String(record.status ?? "unknown").trim() || "unknown",
    message: String(record.message ?? "").trim() || undefined,
    last_checked_at: String(record.last_checked_at ?? "").trim() || undefined,
  };
}

export function normalizeModelProviderID(value: unknown): string {
  const raw = String(value ?? "")
    .trim()
    .toLowerCase();
  if (!raw) {
    return "";
  }
  if (raw === MODEL_PROVIDER_IDS.OpenCSG || raw === "open-csg" || raw === "csghub") {
    return MODEL_PROVIDER_IDS.OpenCSG;
  }
  if (raw === "csghub_lite" || raw === "csghublite") {
    return MODEL_PROVIDER_IDS.CSGHubLite;
  }
  if (raw === "claude-code" || raw === "claude") {
    return MODEL_PROVIDER_IDS.ClaudeCode;
  }
  const normalized = Array.from(raw)
    .map((char) => {
      if (/[\p{L}\p{N}]/u.test(char)) {
        return char;
      }
      if (char === "_" || char === "-") {
        return char;
      }
      if (/[\s./:]/u.test(char)) {
        return "-";
      }
      return "-";
    })
    .join("")
    .replace(/-{2,}/g, "-")
    .replace(/^[-_]+|[-_]+$/g, "");
  return normalized;
}

export function providerIDForProvider(provider: ProviderName | null | undefined): string {
  switch (String(provider ?? "").trim()) {
    case "csghub":
      return MODEL_PROVIDER_IDS.OpenCSG;
    case "csghub_lite":
      return MODEL_PROVIDER_IDS.CSGHubLite;
    case MODEL_PROVIDER_IDS.Codex:
      return MODEL_PROVIDER_IDS.Codex;
    case MODEL_PROVIDER_IDS.ClaudeCode:
      return MODEL_PROVIDER_IDS.ClaudeCode;
    case "api":
      return "";
    default:
      return "";
  }
}

export function providerNameForProviderID(providerID: string): ProviderName {
  switch (normalizeModelProviderID(providerID)) {
    case MODEL_PROVIDER_IDS.OpenCSG:
      return "csghub";
    case MODEL_PROVIDER_IDS.CSGHubLite:
      return "csghub_lite";
    case MODEL_PROVIDER_IDS.Codex:
      return MODEL_PROVIDER_IDS.Codex;
    case MODEL_PROVIDER_IDS.ClaudeCode:
      return MODEL_PROVIDER_IDS.ClaudeCode;
    default:
      return "api";
  }
}

export function selectorForProviderModel(providerID: string, modelID: string): string {
  const provider = normalizeModelProviderID(providerID);
  const model = String(modelID ?? "").trim();
  return provider && model ? `${provider}.${model}` : "";
}

export function splitProviderModelSelector(selector: unknown): { providerID: string; modelID: string } | null {
  const value = String(selector ?? "").trim();
  if (!value) {
    return null;
  }
  const dot = value.indexOf(".");
  const colon = value.indexOf(":");
  const splitAt = dot === -1 ? colon : colon === -1 ? dot : Math.min(dot, colon);
  if (splitAt <= 0) {
    return null;
  }
  const providerID = normalizeModelProviderID(value.slice(0, splitAt));
  const modelID = value.slice(splitAt + 1).trim();
  return providerID && modelID ? { providerID, modelID } : null;
}

export function modelProviderOptionsFromCatalog(
  catalog: ModelProviderCatalog | null | undefined,
): ModelProviderOption[] {
  const options: ModelProviderOption[] = [];
  const seen = new Set<string>();
  for (const provider of catalog?.providers ?? []) {
    if (provider.status !== "connected") continue;
    const providerAvatar = modelProviderAvatarPath(provider);
    for (const modelID of provider.models) {
      if (
        provider.imageModels?.includes(modelID) ||
        provider.videoModels?.includes(modelID) ||
        provider.speechModels?.includes(modelID)
      )
        continue;
      const value = selectorForProviderModel(provider.id, modelID);
      if (!value || seen.has(value)) {
        continue;
      }
      seen.add(value);
      options.push({
        value,
        label: `${provider.display_name} / ${modelID}`,
        providerID: provider.id,
        providerDisplayName: provider.display_name,
        providerAvatar,
        modelID,
        builtin: provider.builtin || undefined,
      });
    }
  }
  return options;
}

export function modelProviderCatalogWithModels(
  catalog: ModelProviderCatalog | null | undefined,
  providerID: string,
  models: readonly string[] | undefined,
  { confirmedConnected = false }: { confirmedConnected?: boolean } = {},
): ModelProviderCatalog | null {
  if (!catalog) {
    return null;
  }
  const normalizedProviderID = normalizeModelProviderID(providerID);
  if (!normalizedProviderID || models === undefined) {
    return catalog;
  }
  const normalizedModels = normalizeModelIDs(models);
  let matched = false;
  const providers = catalog.providers.map((provider) => {
    if (provider.id !== normalizedProviderID || (!confirmedConnected && provider.status !== "connected")) {
      return provider;
    }
    matched = true;
    return {
      ...provider,
      models: normalizedModels,
      ...(confirmedConnected ? { status: "connected" as const, message: "" } : {}),
    };
  });
  if (!matched) {
    return catalog;
  }
  return {
    providers,
    builtinProviders: providers.filter((provider) => provider.builtin),
    customProviders: providers.filter((provider) => !provider.builtin),
  };
}

export function modelProviderCatalogForAgentAvailability(
  catalog: ModelProviderCatalog | null | undefined,
  availability: AgentModelProviderAvailability = {},
): ModelProviderCatalog | null {
  if (!catalog) {
    return null;
  }
  const providers = (catalog.providers ?? []).filter((provider) =>
    modelProviderAvailableForAgent(provider.id, availability),
  );
  return {
    providers,
    builtinProviders: providers.filter((provider) => provider.builtin),
    customProviders: providers.filter((provider) => !provider.builtin),
  };
}

export function modelProviderAvailableForAgent(
  providerID: string,
  availability: AgentModelProviderAvailability = {},
): boolean {
  if (normalizeModelProviderID(providerID) === MODEL_PROVIDER_IDS.Codex && availability.codexAvailable === false) {
    return false;
  }
  return true;
}

export function modelProviderSelectOptionsFromCatalog(
  catalog: ModelProviderCatalog | null | undefined,
  modelOptions: readonly ModelProviderOption[] = [],
): ModelProviderSelectOption[] {
  const providers = new Map<string, ModelProviderSelectOption>();
  for (const provider of catalog?.providers ?? []) {
    if (provider.status !== "connected") continue;
    providers.set(provider.id, {
      avatar: modelProviderAvatarPath(provider),
      ...(provider.api_protocol ? { apiProtocol: provider.api_protocol } : {}),
      ...(provider.base_url ? { base_url: provider.base_url } : {}),
      ...(provider.last_checked_at ? { lastCheckedAt: provider.last_checked_at } : {}),
      brandName: provider.brand_name,
      model_defaults: provider.model_defaults,
      model_metadata: provider.model_metadata,
      ...(provider.balance ? { balance: provider.balance } : {}),
      ...(provider.modelQuotas ? { modelQuotas: provider.modelQuotas } : {}),
      builtin: provider.builtin || undefined,
      displayName: provider.display_name || provider.id,
      serviceName: provider.service_name,
      id: provider.id,
      models: modelIDsForProviderSelection(provider.id, provider.models, provider.openCSGGateway),
      ...(provider.openCSGGateway ? { openCSGGateway: true } : {}),
      ...(provider.reasoning_efforts ? { reasoningEfforts: provider.reasoning_efforts } : {}),
      imageModels: provider.imageModels ?? [],
      ...(provider.imageMetadata ? { imageMetadata: provider.imageMetadata } : {}),
      videoModels: provider.videoModels ?? [],
      speechModels: provider.speechModels ?? [],
      value: provider.id,
    });
  }
  for (const option of modelOptions) {
    const provider = providers.get(normalizeModelProviderID(option.providerID));
    if (provider && option.modelID && !provider.models.includes(option.modelID)) {
      provider.models.push(option.modelID);
    }
  }
  return [...providers.values()];
}

export function modelProviderDisplayNameExists(
  catalog: ModelProviderCatalog | null | undefined,
  displayName: string,
  ignoreID = "",
): boolean {
  const normalizedName = normalizeDisplayName(displayName);
  const normalizedIgnoreID = normalizeModelProviderID(ignoreID);
  if (!normalizedName) {
    return false;
  }
  return (catalog?.providers ?? []).some(
    (provider) =>
      normalizeModelProviderID(provider.id) !== normalizedIgnoreID &&
      normalizeDisplayName(provider.display_name) === normalizedName,
  );
}

export function nextAvailableModelProviderDisplayName(
  catalog: ModelProviderCatalog | null | undefined,
  baseName: string,
): string {
  const base = baseName.trim();
  let name = base;
  for (let suffix = 2; modelProviderDisplayNameExists(catalog, name); suffix++) {
    name = `${base} ${suffix}`;
  }
  return name;
}

export function parseModelProviderModelsText(value: string): string[] {
  const seen = new Set<string>();
  const models: string[] = [];
  String(value ?? "")
    .split(/\r?\n|,/)
    .map((item) => item.trim())
    .filter(Boolean)
    .forEach((item) => {
      if (!seen.has(item)) {
        seen.add(item);
        models.push(item);
      }
    });
  return models;
}

export function modelProviderAvatarPath(
  provider: (Pick<ModelProvider, "id" | "builtin" | "preset"> & { avatar?: string }) | string,
): string {
  if (typeof provider !== "string") {
    if ("avatar" in provider && typeof provider.avatar === "string" && provider.avatar) return provider.avatar;
    if (!provider.builtin && MODEL_PROVIDER_AVATARS[provider.preset]) return MODEL_PROVIDER_AVATARS[provider.preset];
  }
  const id = normalizeModelProviderID(typeof provider === "string" ? provider : provider.id);
  return MODEL_PROVIDER_AVATARS[id] || MODEL_PROVIDER_AVATARS.openai;
}

export function providerStatusTone(
  status: ModelProviderStatus | null | undefined,
  provider?: Partial<Pick<ModelProvider, "builtin" | "id">> | null,
): "online" | "warning" | "neutral" {
  switch (String(status ?? "").trim()) {
    case "connected":
      return "online";
    case "failed":
    case "error":
    case "unconfigured":
      return "warning";
    default:
      if (normalizeModelProviderID(provider?.id) === MODEL_PROVIDER_IDS.OpenCSG) {
        return "warning";
      }
      return provider?.builtin ? "online" : "neutral";
  }
}

export function modelProviderStatusLabel(
  status: ModelProviderStatus | null | undefined,
  provider: Partial<Pick<ModelProvider, "builtin" | "id">> | null | undefined,
  t: TranslateFn,
): string {
  switch (String(status ?? "").trim()) {
    case "connected":
      return t("modelProviderConnected");
    case "failed":
    case "error":
      return t("modelProviderStatusFailed");
    case "unconfigured":
      return t("modelProviderStatusUnconfigured");
    case "unknown":
    case "":
      return t("modelProviderNotChecked");
    default:
      return providerStatusTone(status, provider) === "online"
        ? t("modelProviderConnected")
        : t("modelProviderStatusUnknown");
  }
}

export function modelProviderMessageLabel(
  provider: Pick<ModelProvider, "message" | "status"> | null | undefined,
  t: TranslateFn,
  locale?: LocaleCode,
): string {
  const message = String(provider?.message ?? "").trim();
  const normalized = message.toLowerCase().replace(/\s+/g, " ");
  switch (normalized) {
    case "":
      return "";
    case "connected":
      return t("modelProviderConnected");
    case "base url is required":
      return t("modelProviderBaseURLRequired");
    case "opencsg sign-in is required":
      return t("modelProviderOpenCSGAuthenticationRequired");
    case "the model service is unavailable. check its configuration or try again later.":
      return t("errors.upstream_unavailable");
    case "claude code auth is required. run csgclaw model auth login claude-code.":
    case "claude code auth was not found in macos keychain. run csgclaw model auth login claude-code.":
      return t("modelProviderClaudeCodeAuthRequired");
    default: {
      if (provider?.status === "connected") {
        return t("modelProviderConnected");
      }
      const isChinese =
        locale === "zh" || (!locale && t("modelProviderCheckFailed") === messages.zh.modelProviderCheckFailed);
      if (provider?.status === "failed" && isChinese && /[A-Za-z]/.test(message) && !/[\u4e00-\u9fff]/.test(message)) {
        return t("modelProviderCheckFailed");
      }
      return message;
    }
  }
}

function normalizeDisplayName(value: unknown): string {
  return String(value ?? "")
    .trim()
    .replace(/\s+/g, " ")
    .toLowerCase();
}

function compareModelProviders(a: ModelProvider, b: ModelProvider): number {
  const rankA = builtinRank.get(a.id);
  const rankB = builtinRank.get(b.id);
  if (rankA !== undefined || rankB !== undefined) {
    return (rankA ?? 1000) - (rankB ?? 1000);
  }
  return a.display_name.localeCompare(b.display_name) || a.id.localeCompare(b.id);
}

function normalizeImageMetadata(raw: unknown): Record<string, ImageModelCapabilities> | undefined {
  if (!raw || typeof raw !== "object" || Array.isArray(raw)) return undefined;
  const entries: [string, ImageModelCapabilities][] = [];
  for (const [model, value] of Object.entries(raw)) {
    if (!value || typeof value !== "object" || Array.isArray(value)) continue;
    const textToImage = value.text_to_image === true;
    const imageToImage = value.image_to_image === true;
    if (textToImage || imageToImage) entries.push([model, { textToImage, imageToImage }]);
  }
  return entries.length ? Object.fromEntries(entries) : undefined;
}

function normalizeModelIDs(raw: unknown): string[] {
  if (!Array.isArray(raw)) {
    return [];
  }
  const seen = new Set<string>();
  const models: string[] = [];
  for (const item of raw) {
    const modelID = String(item ?? "").trim();
    if (!modelID || seen.has(modelID)) {
      continue;
    }
    seen.add(modelID);
    models.push(modelID);
  }
  return models;
}

function inferModelProviderPreset(id: unknown, baseURL: unknown): ModelProviderPreset {
  const normalizedID = normalizeModelProviderID(id);
  if (normalizedID === "openai") {
    return "openai";
  }
  const url = String(baseURL ?? "")
    .trim()
    .toLowerCase();
  if (url.includes("bigmodel.cn") || url.includes("zhipu")) {
    return "zhipu";
  }
  if (url.includes("deepseek.com")) {
    return "deepseek";
  }
  return "custom";
}

// An unverified Codex model must not inherit the generic manual-override list.
export function modelReasoningEfforts(
  providers: readonly ModelProviderSelectOption[],
  providerID: string,
  modelID: string,
): readonly string[] | undefined {
  return (
    providers.find((provider) => provider.id === providerID)?.reasoningEfforts?.[modelID] ??
    (providerID === MODEL_PROVIDER_IDS.Codex ? [] : undefined)
  );
}
