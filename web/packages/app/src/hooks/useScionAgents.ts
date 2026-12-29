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
