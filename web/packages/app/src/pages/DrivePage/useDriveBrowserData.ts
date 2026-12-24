import { useEffect, useState } from "react";
import { queryOptions, useQuery, useQueryClient, type UseQueryResult } from "@tanstack/react-query";
import { listDriveFiles, searchDriveFiles } from "@/api/driveFiles";
import { getDriveUsage, type PersonalDrive } from "@/api/driveWorkspace";
import { personalDriveFilesKey, personalDriveKey } from "@/hooks/workspace/usePersonalDrive";

const drivePageQueryOptions = {
  refetchInterval: 3_000,
  refetchIntervalInBackground: false,
  refetchOnWindowFocus: "always",
  refetchOnMount: "always",
  retry: false,
} as const;

// With no cached data, React Query clears the error on every refetch. Keep the
// last failure visible until the same directory or search page finishes polling.
function useDrivePollResult<T>(scope: string | number, query: UseQueryResult<T>) {
  const [previous, setPrevious] = useState({ scope, error: query.error });
  const retrying = query.isPending && query.isFetched && previous.scope === scope;
  const error = retrying ? previous.error : query.error;
  if (previous.scope !== scope || previous.error !== error) setPrevious({ scope, error });
  return {
    data: query.data,
    error,
    isError: error !== null,
    isPending: query.isPending && !error,
    isSuccess: query.isSuccess,
  };
}

function useDriveDirectory(drive: PersonalDrive, path: string, enabled = true) {
  const directory = useQuery({
    ...drivePageQueryOptions,
    queryKey: [...personalDriveFilesKey(drive), path],
    queryFn: ({ signal }) => listDriveFiles(drive.drive_id, path, signal),
    enabled,
  });
  return useDrivePollResult(path, directory);
}

export function useDriveSearch(driveID: string, query: string, cursor: number, enabled: boolean) {
  const search = useQuery({
    ...drivePageQueryOptions,
    queryKey: [...personalDriveKey(driveID), "search", query, cursor],
    queryFn: ({ signal }) => searchDriveFiles(driveID, query, cursor, signal),
    enabled,
  });
  return useDrivePollResult(cursor, search);
}

export function useDriveBrowserData(drive: PersonalDrive, directory: string) {
  const client = useQueryClient();
  const driveID = drive.drive_id;
  const root = useDriveDirectory(drive, "");
  const folder = useDriveDirectory(drive, directory, !!directory);
  function usageOptions(refresh = false) {
    return queryOptions({
      ...drivePageQueryOptions,
      queryKey: [...personalDriveKey(driveID), "usage", directory],
      queryFn: ({ signal }) => getDriveUsage(driveID, directory, signal, refresh),
    });
  }
  const usage = useDrivePollResult(directory, useQuery(usageOptions()));

  // Desktop windows can regain focus without a visibility change.
  useEffect(() => {
    function onFocus() {
      if (document.visibilityState === "visible") {
        void client.refetchQueries({ queryKey: personalDriveKey(driveID), type: "active" }, { cancelRefetch: false });
      }
    }
    window.addEventListener("focus", onFocus);
    return () => window.removeEventListener("focus", onFocus);
  }, [client, driveID]);

  function refreshDirectories() {
    return client.invalidateQueries({ queryKey: personalDriveFilesKey(drive) });
  }
  function refreshAfterWrite() {
    return Promise.allSettled([refreshDirectories(), client.fetchQuery({ ...usageOptions(true), staleTime: 0 })]);
  }
  return { root, current: directory ? folder : root, usage, refreshDirectories, refreshAfterWrite };
}
