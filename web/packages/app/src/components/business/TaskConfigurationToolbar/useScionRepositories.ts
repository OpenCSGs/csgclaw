import { useQuery } from "@tanstack/react-query";
import { scionRepositories } from "@/api/scionRooms";
import { useAppQueryClient } from "@/shared/lib/queryClient";

export function useScionRepositories({
  enabled,
  subscribed = true,
  filter = "",
  agentID,
}: {
  enabled: boolean;
  subscribed?: boolean;
  filter?: string;
  agentID?: string;
}) {
  const client = useAppQueryClient();
  return useQuery(
    {
      queryKey: ["scion-repositories", "workspace", filter, agentID],
      queryFn: ({ signal }) => scionRepositories(signal, filter, agentID),
      subscribed,
      enabled: subscribed && enabled,
      // The directory menu and the picker share one request, including its failure.
      staleTime: Infinity,
      gcTime: 0,
      retry: false,
      retryOnMount: false,
      refetchOnWindowFocus: false,
    },
    client,
  );
}
