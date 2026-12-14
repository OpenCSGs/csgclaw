import { useQuery } from "@tanstack/react-query";
import { scionRepositories } from "@/api/scionRooms";
import { useAppQueryClient } from "@/shared/lib/queryClient";

export function useScionRepositories({
  enabled,
  subscribed = true,
  filter = "",
}: {
  enabled: boolean;
  subscribed?: boolean;
  filter?: string;
}) {
  const client = useAppQueryClient();
  return useQuery(
    {
      queryKey: ["scion-repositories", "workspace", filter],
      queryFn: ({ signal }) => scionRepositories(signal, filter),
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
