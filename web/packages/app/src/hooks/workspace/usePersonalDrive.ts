import { useAppQueryClient } from "@/shared/lib/queryClient";
import { useQuery } from "@tanstack/react-query";
import { getPersonalDrive, type PersonalDrive } from "@/api/driveWorkspace";
import { listDriveFiles } from "@/api/driveFiles";
import { isAuthenticated, type AuthStatus } from "@/models/auth";

export function usePersonalDrive(account?: AuthStatus | null) {
  const client = useAppQueryClient();
  const query = useQuery(
    {
      queryKey: ["personal-drive", account?.base_url, account?.user_uuid, account?.user_id],
      queryFn: ({ signal }) => getPersonalDrive(signal),
      enabled: isAuthenticated(account),
      retry: false,
    },
    client,
  );
  const unavailable = query.error != null && "code" in query.error && query.error.code === "drive_service_unavailable";
  return { ...query, unavailable };
}

export function personalDriveFilesKey(drive: PersonalDrive) {
  return ["drive-files", drive.drive_id];
}

export function usePersonalDriveDirectory(drive: PersonalDrive, path: string, enabled = true) {
  return useQuery({
    queryKey: [...personalDriveFilesKey(drive), path],
    queryFn: ({ signal }) => listDriveFiles(drive.drive_id, path, signal),
    enabled,
    retry: false,
  });
}
