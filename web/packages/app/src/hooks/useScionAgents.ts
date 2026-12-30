import { useQuery } from "@tanstack/react-query";
import { listScionAgents } from "@/api/scionRegistry";

export function useScionAgents(repository = "", enabled = true) {
  return useQuery({
    queryKey: ["scion-agents", repository],
    queryFn: ({ signal }) => listScionAgents(repository, signal),
    enabled,
    retry: false,
    staleTime: 10000,
    gcTime: 0,
    refetchInterval: enabled ? 30000 : false,
  });
}

// Keep the full registry for existing members. Only favorites can be newly invited.
export function useScionGroupAgents(repository = "", enabled = true) {
  const registry = useScionAgents("", enabled);
  const eligible = useScionAgents(repository, enabled && Boolean(repository));
  return {
    data: registry.data,
    isPending: registry.isPending,
    isSuccess: registry.isSuccess,
    isError: registry.isError || eligible.isError,
    eligible: repository && eligible.isSuccess ? eligible.data.agents : undefined,
  };
}
