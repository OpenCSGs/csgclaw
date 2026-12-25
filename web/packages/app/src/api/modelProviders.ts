import type { ModelServicePreset } from "@/models/modelProviderPresets";
import type { ModelOverride } from "@/models/modelMetadata";
import { del, get, post, put } from "@/api/client";
import {
  normalizeModelProvider,
  normalizeModelProviderCatalog,
  type ModelProvider,
  type ModelProviderCatalog,
} from "@/models/modelProviders";

export type ModelProviderPayload = {
  model_overrides?: Record<string, ModelOverride>;
  id?: string;
  display_name?: string;
  preset?: string;
  region?: string;
  api_protocol?: string;
  connect?: boolean;
  preserve_on_failure?: boolean;
  discovery_only?: boolean;
  base_url?: string;
  api_key?: string;
  headers?: Record<string, unknown>;
  models?: string[];
  image_models?: string[];
  reasoning_effort?: string;
};

export type ModelProviderCheckResult = {
  id: string;
  base_url?: string;
  status: string;
  message?: string;
  models: string[];
  last_checked_at?: string;
  provider?: ModelProvider;
};

export async function fetchModelProviders(signal?: AbortSignal): Promise<ModelProviderCatalog> {
  return normalizeModelProviderCatalog(await get("api/v1/model-providers", { signal }));
}

export function createModelProvider(payload: ModelProviderPayload): Promise<ModelProvider> {
  return post("api/v1/model-providers", payload);
}

export function updateModelProvider(providerID: string, payload: ModelProviderPayload): Promise<ModelProvider> {
  return put(`api/v1/model-providers/${encodeURIComponent(providerID)}`, payload);
}

export function deleteModelProvider(providerID: string): Promise<void> {
  return del(`api/v1/model-providers/${encodeURIComponent(providerID)}`);
}

export async function checkModelProvider(
  providerID: string,
  payload: ModelProviderPayload = {},
  signal?: AbortSignal,
): Promise<ModelProviderCheckResult> {
  const result = await post<Omit<ModelProviderCheckResult, "provider"> & { provider?: unknown }>(
    `api/v1/model-providers/${encodeURIComponent(providerID)}/check`,
    payload,
    signal ? { signal } : undefined,
  );
  return { ...result, provider: result.provider ? normalizeModelProvider(result.provider) : undefined };
}

export function fetchModelProviderPresets(signal?: AbortSignal): Promise<{ presets: ModelServicePreset[] }> {
  return get("api/v1/model-provider-presets", { signal });
}
