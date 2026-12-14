import { QueryClientContext } from "@tanstack/react-query";
import { workspaceQueryKeys } from "@/hooks/workspace/workspaceQueries";
import { useContext, useCallback, useEffect, useEffectEvent, useRef, useState } from "react";
import {
  connectAgentApp,
  ensureFeishuResource,
  bindAgentApp,
  fetchAppResources,
  deleteAgentApp,
  disconnectAgentApp,
  fetchAgentApps,
  fetchAppDefinitions,
  updateAgentApp,
  type AppDefinition,
  type AppInstallation,
  type AppUpdateRequest,
} from "@/api/apps";

export function useAgentApps(agentID: string, active: boolean, { poll = true } = {}) {
  const queryClient = useContext(QueryClientContext);
  const [snapshot, setSnapshot] = useState<{
    agentID: string;
    items: AppInstallation[];
    definitions: AppDefinition[];
    resources: AppInstallation[];
  }>({
    agentID: "",
    items: [],
    definitions: [],
    resources: [],
  });
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const [busyID, setBusyID] = useState("");
  const requestSequence = useRef(0);
  const currentAgent = useRef(agentID);

  useEffect(() => {
    currentAgent.current = agentID;
    setBusyID("");
    setError(null);
  }, [agentID]);

  const reload = useCallback(
    async (signal?: AbortSignal, silent = false) => {
      if (currentAgent.current !== agentID) return;
      const sequence = ++requestSequence.current;
      if (!silent) setLoading(true);
      try {
        const [definitions, apps, resources] = await Promise.all([
          fetchAppDefinitions(signal),
          fetchAgentApps(agentID, signal),
          fetchAppResources(signal),
        ]);
        if (!signal?.aborted && sequence === requestSequence.current) {
          setSnapshot({
            agentID,
            definitions,
            resources,
            items: apps.items,
          });
          setError(null);
        }
      } catch (failure) {
        if (!signal?.aborted && sequence === requestSequence.current) setError(failure);
      } finally {
        if (!signal?.aborted && sequence === requestSequence.current) setLoading(false);
      }
    },
    [agentID],
  );

  const pollApps = useEffectEvent((signal: AbortSignal) => {
    if (poll && !document.hidden) void reload(signal, true);
  });
  useEffect(() => {
    if (!active || !agentID) return;
    const controller = new AbortController();
    void reload(controller.signal);
    const interval = window.setInterval(() => pollApps(controller.signal), 2500);
    return () => {
      controller.abort();
      requestSequence.current += 1;
      window.clearInterval(interval);
    };
  }, [active, agentID, reload]);

  async function mutate<T>(id: string, operation: () => Promise<T>): Promise<T> {
    setBusyID(id);
    try {
      const result = await operation();
      await reload();
      await queryClient?.invalidateQueries({ queryKey: workspaceQueryKeys.agentMCPServers(agentID) });
      return result;
    } finally {
      if (currentAgent.current === agentID) setBusyID("");
    }
  }

  return {
    items: snapshot.agentID === agentID ? snapshot.items : [],
    definitions: snapshot.definitions,
    resources: snapshot.resources,
    loading,
    error,
    busyID,
    reload: () => reload(),
    bindFeishu: () =>
      mutate("feishu", async () => {
        const resource = await ensureFeishuResource();
        return bindAgentApp(agentID, resource.installation_id);
      }),
    bind: (resourceID: string, repository?: string) =>
      mutate(resourceID, () => bindAgentApp(agentID, resourceID, repository)),
    update: (id: string, payload: Pick<AppUpdateRequest, "enabled">) =>
      mutate(id, () => updateAgentApp(agentID, id, payload)),
    connect: (id: string) => mutate(id, () => connectAgentApp(agentID, id)),
    disconnect: (id: string) => mutate(id, () => disconnectAgentApp(agentID, id)),
    remove: (id: string) => mutate(id, () => deleteAgentApp(agentID, id)),
  };
}

export type AgentAppsController = ReturnType<typeof useAgentApps>;
