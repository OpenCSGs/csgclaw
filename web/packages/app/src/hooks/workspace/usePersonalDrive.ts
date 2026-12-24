import { useAppQueryClient } from "@/shared/lib/queryClient";
import { queryOptions, useQuery } from "@tanstack/react-query";
import { getPersonalDrive, type PersonalDrive } from "@/api/driveWorkspace";
import { isAuthenticated, type AuthStatus } from "@/models/auth";

export function personalDriveOptions(account?: AuthStatus | null) {
  return queryOptions({
    queryKey: ["personal-drive", account?.base_url, account?.user_uuid, account?.user_id],
    queryFn: ({ signal }) => getPersonalDrive(signal),
    enabled: isAuthenticated(account),
    retry: false,
  });
}

export function usePersonalDrive(account?: AuthStatus | null) {
  const query = useQuery(personalDriveOptions(account), useAppQueryClient());
  const unavailable = query.error != null && "code" in query.error && query.error.code === "drive_service_unavailable";
  return { ...query, unavailable };
}

export function personalDriveKey(driveID: string) {
  return ["drive", driveID] as const;
}

export function personalDriveFilesKey(drive: PersonalDrive) {
  return [...personalDriveKey(drive.drive_id), "files"] as const;
}
