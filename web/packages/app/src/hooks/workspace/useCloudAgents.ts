import { useEffect, useMemo, useRef, useState } from "react";
import { fetchCloudFavorites, updateCloudFavorite } from "@/api/cloudFavorites";
import type { RelayCatalogTarget } from "@/api/relay";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import type { AuthStatus } from "@/models/auth";
import { useCloudAgentCatalog } from "./useCloudAgentCatalog";
import { parseCloudAgents, sameCloudAgentReference, type CloudAgent } from "@/models/cloudAgents";
import { CLOUD_AGENTS_STORAGE_KEY } from "@/shared/storage/keys";

const MEMBERSHIP_CHANGED_EVENT = "csgclaw-cloud-membership-changed";

export function useCloudAgents(auth?: AuthStatus, enabled = true, target?: RelayCatalogTarget, metadataOnly = false) {
  const query = useCloudAgentCatalog(auth, enabled, target, metadataOnly);
  const client = useQueryClient();
  const account = auth?.user_uuid || auth?.user_id;
  const favoritesKey = useMemo(
    () => ["cloud-agent-favorites", auth?.base_url, account, auth?.logged_in_at],
    [auth?.base_url, account, auth?.logged_in_at],
  );
  const shared = Boolean(auth?.authenticated && account);
  const favorites = useQuery({
    queryKey: favoritesKey,
    queryFn: fetchCloudFavorites,
    enabled: enabled && shared && !target,
    refetchInterval: 5000,
  });
  const [savedAgents, setSavedAgents] = useState<CloudAgent[]>(() => {
    try {
      return parseCloudAgents(localStorage.getItem(CLOUD_AGENTS_STORAGE_KEY));
    } catch {
      return [];
    }
  });
  const catalog = query.isError ? [] : (query.data ?? []);
  const [storageError, setStorageError] = useState(false);
  useEffect(() => {
    const sync = () => {
      try {
        setSavedAgents(parseCloudAgents(localStorage.getItem(CLOUD_AGENTS_STORAGE_KEY)));
      } catch {
        setSavedAgents([]);
      }
    };
    const onStorage = (event: StorageEvent) => {
      if (event.key === null || event.key === CLOUD_AGENTS_STORAGE_KEY) sync();
    };
    // Retire the prototype cache, which could contain mock relay registrations.
    try {
      localStorage.removeItem("csgclaw.agents.cloud.v2");
    } catch {
      // Storage can be unavailable; the old cache is never read.
    }
    sync();
    window.addEventListener(MEMBERSHIP_CHANGED_EVENT, sync);
    window.addEventListener("storage", onStorage);
    return () => {
      window.removeEventListener(MEMBERSHIP_CHANGED_EVENT, sync);
      window.removeEventListener("storage", onStorage);
    };
  }, []);
  // Import selections from older clients once. An explicit server-side removal
  // takes precedence over an old browser selection.
  const attemptedImports = useRef(new Set<string>());
  const currentCatalog = query.data;
  useEffect(() => {
    if (!enabled || !shared || target || !favorites.data || !currentCatalog) return;
    for (const saved of savedAgents) {
      if (!currentCatalog.some((agent) => sameCloudAgentReference(agent, saved))) continue;
      const reference = { agent_id: saved.id, connection_id: saved.connectionID };
      const key = JSON.stringify([favoritesKey, reference]);
      if (
        attemptedImports.current.has(key) ||
        favorites.data.some(
          (item) => item.agent_id === reference.agent_id && item.connection_id === reference.connection_id,
        )
      )
        continue;
      attemptedImports.current.add(key);
      void updateCloudFavorite({ ...reference, added: true, legacy: true }).then(
        () => client.invalidateQueries({ queryKey: favoritesKey }),
        () => attemptedImports.current.delete(key),
      );
    }
  }, [client, currentCatalog, enabled, favorites.data, favoritesKey, savedAgents, shared, target]);
  function save(update: (agents: CloudAgent[]) => CloudAgent[]) {
    try {
      const agents = update(parseCloudAgents(localStorage.getItem(CLOUD_AGENTS_STORAGE_KEY)));
      localStorage.setItem(CLOUD_AGENTS_STORAGE_KEY, JSON.stringify(agents));
      setSavedAgents(agents);
      setStorageError(false);
      window.dispatchEvent(new Event(MEMBERSHIP_CHANGED_EVENT));
      return true;
    } catch {
      setStorageError(true);
      return false;
    }
  }
  function isAdded(agent: CloudAgent) {
    const item = favorites.data?.find(
      (entry) => entry.agent_id === agent.id && entry.connection_id === agent.connectionID,
    );
    return item?.added ?? savedAgents.some((saved) => sameCloudAgentReference(saved, agent));
  }
  async function update(id: string, added: boolean) {
    const agent = catalog.find((item) => item.id === id);
    if (!agent) return false;
    if (!shared) {
      return save((saved) => [
        ...saved.filter((item) => !sameCloudAgentReference(item, agent)),
        ...(added ? [agent] : []),
      ]);
    }
    try {
      await updateCloudFavorite({ agent_id: agent.id, connection_id: agent.connectionID, added });
      save((saved) => [...saved.filter((item) => !sameCloudAgentReference(item, agent)), ...(added ? [agent] : [])]);
      await client.invalidateQueries({ queryKey: favoritesKey });
      setStorageError(false);
      return true;
    } catch {
      setStorageError(true);
      return false;
    }
  }
  return {
    catalog,
    loading: query.isPending,
    error: query.error,
    refresh: () => void query.refetch({ cancelRefetch: false }),
    addedIDs: catalog.filter(isAdded).map((agent) => agent.id),
    agents: catalog.filter(isAdded),
    storageError,
    add: (id: string) => update(id, true),
    remove: (id: string) => update(id, false),
  };
}
