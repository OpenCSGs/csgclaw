import { useCallback, useEffect, useMemo, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import type { Dispatch, SetStateAction } from "react";
import { isNotifierRuntimeDraft, modelRequestKey } from "@/models/agents";
import type { AgentDraft } from "@/models/agents";
import { defaultModelIDForProvider, type ModelProviderCatalog } from "@/models/modelProviders";
import { useWorkspaceAgentProfileModelsQuery, workspaceQueryKeys } from "./workspaceQueries";

export type UseProfileModelOptionsArgs = {
  draft: AgentDraft | null;
  catalog?: ModelProviderCatalog | null;
  enabled?: boolean;
  onDraftChange?: Dispatch<SetStateAction<AgentDraft | null>>;
};

function modelProbeReady(draft: AgentDraft | null): boolean {
  if (!draft) {
    return false;
  }
  if (String(draft.model_provider_id || "").trim() || draft.provider !== "api") {
    return true;
  }
  const hasBaseURL = String(draft.base_url || "").trim() !== "";
  const hasAPIKey = String(draft.api_key || "").trim() !== "" || Boolean(draft.api_key_set);
  return hasBaseURL && hasAPIKey;
}

export function useProfileModelOptions({ draft, catalog, enabled = true, onDraftChange }: UseProfileModelOptionsArgs) {
  const queryClient = useQueryClient();
  const [requestDraft, setRequestDraft] = useState<AgentDraft | null>(null);
  const draftRequestKey = modelRequestKey(draft);
  const requestKey = modelRequestKey(requestDraft);
  const shouldLoad = Boolean(enabled && draft?.provider && !isNotifierRuntimeDraft(draft) && modelProbeReady(draft));

  useEffect(() => {
    if (!shouldLoad || !draft) {
      setRequestDraft(null);
      return undefined;
    }
    const timer = window.setTimeout(
      () => {
        setRequestDraft(draft);
      },
      draft.provider === "api" ? 420 : 0,
    );
    return () => window.clearTimeout(timer);
  }, [draft, draftRequestKey, shouldLoad]);

  const query = useWorkspaceAgentProfileModelsQuery(requestDraft, {
    enabled: Boolean(requestDraft),
  });
  const models = useMemo(
    () => (!shouldLoad || draftRequestKey !== requestKey || query.isError ? [] : (query.data?.models ?? [])),
    [draftRequestKey, query.data, query.isError, requestKey, shouldLoad],
  );

  useEffect(() => {
    if (!models.length || !draft || draft.model_id || !onDraftChange || query.isFetching) {
      return;
    }
    if (draftRequestKey !== requestKey) {
      return;
    }
    onDraftChange((current) => {
      if (!current || modelRequestKey(current) !== requestKey || current.model_id) {
        return current;
      }
      const provider = catalog?.providers.find((item) => item.id === current.model_provider_id);
      const model = defaultModelIDForProvider(current.model_provider_id || "", models, provider);
      return model ? { ...current, model_id: model } : current;
    });
  }, [catalog, draft, draftRequestKey, models, onDraftChange, query.isFetching, requestKey]);

  const resetModels = useCallback(() => {
    const key = requestKey || draftRequestKey;
    setRequestDraft(null);
    if (key) {
      queryClient.removeQueries({
        queryKey: workspaceQueryKeys.agentProfileModels(key),
        exact: true,
      });
    }
  }, [draftRequestKey, queryClient, requestKey]);

  const retryModels = query.refetch;

  const modelsLoaded = shouldLoad && draftRequestKey === requestKey && query.isSuccess;
  return {
    models,
    modelsLoaded,
    providerConfirmedConnected: modelsLoaded && !query.isFetching && query.data?.providerStatus === "connected",
    modelBusy: Boolean(requestDraft) && query.isFetching,
    modelError: shouldLoad && draftRequestKey === requestKey ? query.error : null,
    resetModels,
    retryModels,
  };
}
