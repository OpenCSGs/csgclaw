import { useAppQueryClient } from "@/shared/lib/queryClient";
import { queryOptions, useQuery } from "@tanstack/react-query";
import { getPersonalDrive } from "@/api/driveWorkspace";
import { driveConnectionKey, type DriveConnection } from "@/models/drive";
import { isAuthenticated, type AuthStatus } from "@/models/auth";

export function personalDriveOptions(account?: AuthStatus | null) {
  return queryOptions({
    queryKey: ["personal-drive", account?.base_url, account?.opencsg_base_url, account?.user_uuid, account?.user_id],
    queryFn: async ({ signal }): Promise<DriveConnection> => {
      const drive = await getPersonalDrive(signal);
      const site =
        account?.base_url || account?.opencsg_base_url
          ? ([account.base_url, account.opencsg_base_url] as const)
          : undefined;
      return { ...drive, site };
    },
    enabled: isAuthenticated(account),
    retry: false,
  });
}

export function usePersonalDrive(account?: AuthStatus | null) {
  const query = useQuery(personalDriveOptions(account), useAppQueryClient());
  const unavailable = query.error != null && "code" in query.error && query.error.code === "drive_service_unavailable";
  return { ...query, unavailable };
}

export function personalDriveKey(drive: DriveConnection) {
  return ["drive", driveConnectionKey(drive)] as const;
}

export function personalDriveFilesKey(drive: DriveConnection) {
  return [...personalDriveKey(drive), "files"] as const;
}
