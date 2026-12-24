import { useQuery } from "@tanstack/react-query";
import { fetchWorkspaceDirectory } from "@/api/chatFiles";
import type { PersonalDrive } from "@/api/driveWorkspace";
import { apiErrorCode } from "@/api/client";
import { useAppQueryClient } from "@/shared/lib/queryClient";
import type { AuthStatus } from "@/models/auth";
import { isAuthenticated } from "@/models/auth";
import { matchesTaskDrive } from "@/models/taskConfiguration";

export function workspaceAccess(account?: AuthStatus | null, savedDriveID?: string, drive?: PersonalDrive) {
  return {
    accountKey: isAuthenticated(account)
      ? JSON.stringify([account?.base_url, account?.user_uuid, account?.user_id, account?.opencsg_base_url])
      : "",
    driveRoot: savedDriveID ? drive?.mount_point : undefined,
    allowed: !savedDriveID || (isAuthenticated(account) && !!drive && matchesTaskDrive(drive, savedDriveID)),
  };
}

export type WorkspaceAccess = ReturnType<typeof workspaceAccess>;

export function useWorkspaceDirectory(
  scope: { roomID?: string; workspaceDir?: string; workspaceAccess?: WorkspaceAccess } | undefined,
  agentID: string,
  directory: string,
  enabled: boolean,
) {
  const client = useAppQueryClient();
  const roomID = scope?.roomID ?? "";
  const workspaceDir = scope?.workspaceDir;
  const access = scope?.workspaceAccess;
  const allowed = access?.allowed !== false;
  const query = useQuery(
    {
      queryKey: ["chat-workspace", roomID, agentID, directory, workspaceDir, access?.accountKey],
      queryFn: ({ signal }) => fetchWorkspaceDirectory(agentID, directory, signal, roomID, workspaceDir),
      enabled: enabled && !!agentID && allowed,
      retry: false,
    },
    client,
  );
  const errorLabel = !allowed
    ? "driveWorkspaceOwnerRequired"
    : query.isError
      ? apiErrorCode(query.error) === "unauthorized"
        ? "chatWorkspaceFilesAuthenticationRequired"
        : "chatWorkspaceFilesLoadFailed"
      : undefined;
  return {
    data: allowed && !query.isError ? query.data : undefined,
    errorLabel,
    loading: query.isFetching,
    retry: allowed && query.isError ? query.refetch : undefined,
  };
}
