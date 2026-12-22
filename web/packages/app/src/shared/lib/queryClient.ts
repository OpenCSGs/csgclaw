import { useContext } from "react";
import { QueryClient, QueryClientContext } from "@tanstack/react-query";

export const queryClient = new QueryClient({
  defaultOptions: {
    queries: {
      refetchOnWindowFocus: false,
      retry: 1,
      staleTime: 2_000,
    },
    mutations: {
      retry: 0,
    },
  },
});

export function useAppQueryClient() {
  return useContext(QueryClientContext) ?? queryClient;
}
