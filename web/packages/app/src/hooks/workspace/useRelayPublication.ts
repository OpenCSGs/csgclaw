import { RELAY_PUBLICATIONS_CHANGED_EVENT } from "@/shared/constants/relay";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  fetchRelayPublication,
  publishRelayAgent,
  unpublishRelayAgent,
  updateRelaySettings,
  type RelayPublicationStatus,
  type AgenticHubConnectionSettings,
} from "@/api/relay";

export function useRelayPublication(agentID: string, onLogout?: () => Promise<boolean>) {
  const client = useQueryClient();
  const queryKey = ["relay-publication", agentID];
  const status = useQuery({
    queryKey,
    enabled: Boolean(agentID),
    queryFn: () => fetchRelayPublication(agentID),
    retry: false,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
  });
  // A failed response can follow a persisted registration. Keep the mutation
  // pending until the original agent's status has been reconciled.
  const reconcileOnError = () => client.invalidateQueries({ queryKey, exact: true, refetchType: "all" });
  const publish = useMutation({
    mutationKey: ["relay-publication", agentID, "publish"],
    onError: reconcileOnError,
    onMutate: () => client.cancelQueries({ queryKey, exact: true }),
    mutationFn: async (settings?: AgenticHubConnectionSettings) => {
      const id = agentID;
      return { id, data: await (settings ? publishRelayAgent(id, settings) : publishRelayAgent(id)) };
    },
    onSuccess: ({ id, data }) => {
      client.setQueryData(["relay-publication", id], data);
      window.dispatchEvent(new Event(RELAY_PUBLICATIONS_CHANGED_EVENT));
    },
  });
  const unpublish = useMutation({
    mutationKey: ["relay-publication", agentID, "unpublish"],
    onError: reconcileOnError,
    onMutate: () => client.cancelQueries({ queryKey, exact: true }),
    mutationFn: async () => {
      const id = agentID;
      return { id, data: await unpublishRelayAgent(id) };
    },
    onSuccess: ({ id, data }) => {
      client.setQueryData(["relay-publication", id], data);
      window.dispatchEvent(new Event(RELAY_PUBLICATIONS_CHANGED_EVENT));
    },
  });
  const update = useMutation({
    mutationKey: ["relay-publication", agentID, "settings"],
    onError: reconcileOnError,
    onMutate: () => client.cancelQueries({ queryKey, exact: true }),
    mutationFn: async (changes: Partial<AgenticHubConnectionSettings>) => ({
      id: agentID,
      personal: await updateRelaySettings(agentID, changes),
    }),
    onSuccess: ({ id, personal }, changes) => {
      client.setQueryData<RelayPublicationStatus>(
        ["relay-publication", id],
        (current) =>
          current && {
            ...current,
            personal,
            keep_awake_active: changes.keep_awake ?? current.keep_awake_active,
          },
      );
    },
  });
  return { agentID, onLogout, status, publish, unpublish, update };
}

export type RelayPublicationController = ReturnType<typeof useRelayPublication>;
