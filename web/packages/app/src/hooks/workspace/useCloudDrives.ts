import { useQuery } from "@tanstack/react-query";
import { listCloudDrives } from "@/api/driveWorkspace";
import { isAuthenticated, type AuthStatus } from "@/models/auth";

export function useCloudDrives(account?: AuthStatus | null, enabled = true) {
  return useQuery({
    queryKey: ["cloud-drives", account?.base_url, account?.user_uuid, account?.user_id],
    queryFn: ({ signal }) => listCloudDrives(signal),
    enabled: enabled && isAuthenticated(account),
    retry: false,
  });
}
