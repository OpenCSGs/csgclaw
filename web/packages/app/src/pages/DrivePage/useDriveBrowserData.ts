import { useEffect, useState } from "react";
import { hashKey, queryOptions, useQuery, useQueryClient, type UseQueryResult } from "@tanstack/react-query";
import { apiErrorCode } from "@/api/client";
import { listDriveFiles, searchDriveFiles, type DriveFile } from "@/api/driveFiles";
import { getDriveUsage, type DriveUsage, type PersonalDrive } from "@/api/driveWorkspace";
import { personalDriveFilesKey, personalDriveKey, personalDriveOptions } from "@/hooks/workspace/usePersonalDrive";
import type { AuthStatus } from "@/models/auth";
import { isHiddenPath } from "@/models/drive";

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

function isTemporaryFailure(error: unknown) {
  const status = error && typeof error === "object" && "status" in error ? error.status : undefined;
  return (
    error instanceof TypeError ||
    status === 408 ||
    status === 429 ||
    (typeof status === "number" && status >= 500 && status < 600)
  );
}

export function useDrivePageAccount(account?: AuthStatus | null) {
  const options = personalDriveOptions(account);
  const query = useQuery({
    ...options,
    refetchInterval: ({ state }) =>
      isTemporaryFailure(state.error)
        ? drivePageQueryOptions.refetchInterval
        : state.status === "success" && state.data?.mount_status
          ? 5_000
          : false,
    refetchIntervalInBackground: false,
  });
  const scope = hashKey(options.queryKey);
  const { error } = useDrivePollResult(scope, query);
  // React Query retains data even after access is denied. A later network
  // error must not restore that view before the account succeeds again.
  const [verified, setVerified] = useState<string>();
  const active = query.isSuccess || (verified === scope && isTemporaryFailure(error));
  const next = active ? scope : undefined;
  if (verified !== next) setVerified(next);
  return {
    data: active ? query.data : undefined,
    error,
    unavailable: apiErrorCode(error) === "drive_service_unavailable",
    refetch: query.refetch,
  };
}

// A retry can return "calculating" with the same snapshot as the failed scan.
// Keep the failure visible until a newer snapshot arrives or the scan finishes.
function useDriveScan<T extends Pick<DriveUsage, "status" | "calculated_at">>(
  scope: string | number,
  query: UseQueryResult<T>,
) {
  const result = useDrivePollResult(scope, query);
  const [failed, setFailed] = useState<{ scope: string | number; at?: string } | null>(null);
  const at = result.data?.calculated_at;
  const sameScan = failed?.scope === scope && failed.at === at;
  const unavailable =
    result.isError || result.data?.status === "unavailable" || (sameScan && result.data?.status === "calculating");
  if (unavailable && !sameScan) setFailed({ scope, at });
  if (!unavailable && failed) setFailed(null);
  return { ...result, unavailable };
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

export function useDriveSearch(
  drive: PersonalDrive,
  query: string,
  cursor: number,
  enabled: boolean,
  showHidden: boolean,
) {
  const search = useQuery({
    ...drivePageQueryOptions,
    queryKey: [...personalDriveKey(drive), "search", query, cursor, showHidden],
    queryFn: ({ signal }) => searchDriveFiles(drive.drive_id, query, cursor, signal, !showHidden),
    enabled,
  });
  return useDriveScan(cursor, search);
}

export function useDriveBrowserData(drive: PersonalDrive, requested: string, showHidden: boolean) {
  const client = useQueryClient();
  const driveID = drive.drive_id;
  const root = useDriveDirectory(drive, "");
  const projects = (root.data ?? []).filter((entry) => entry.is_dir && (showHidden || !isHiddenPath(entry.name)));
  const parts = requested.split("/");
  const valid = parts.every((part) => part && part !== "." && part !== ".." && !part.includes("\\"));
  const requestedProject = valid && projects.find((project) => project.name === parts[0]);
  // A refresh can reorder the root before the router finishes recording the automatic selection.
  const [selectedProject, setSelectedProject] = useState<string>();
  const project = requestedProject || projects.find((entry) => entry.name === selectedProject) || projects[0];
  if (selectedProject !== project?.name) setSelectedProject(project?.name);
  const directory = requestedProject ? requested : (project?.name ?? "");
  const folder = useDriveDirectory(drive, directory, !!directory);
  function usageOptions(refresh = false) {
    return queryOptions({
      ...drivePageQueryOptions,
      queryKey: [...personalDriveKey(drive), "usage", directory],
      queryFn: ({ signal }) => getDriveUsage(driveID, directory, signal, refresh),
    });
  }
  const usage = useDriveScan(directory, useQuery({ ...usageOptions(), enabled: !root.isPending }));

  // Desktop windows can regain focus without a visibility change.
  useEffect(() => {
    function onFocus() {
      if (document.visibilityState === "visible") {
        void client.refetchQueries({ queryKey: personalDriveKey(drive), type: "active" }, { cancelRefetch: false });
      }
    }
    window.addEventListener("focus", onFocus);
    return () => window.removeEventListener("focus", onFocus);
  }, [client, drive]);

  function refreshDirectories() {
    return client.invalidateQueries({ queryKey: personalDriveFilesKey(drive) });
  }
  function refreshAfterWrite() {
    return Promise.allSettled([refreshDirectories(), client.fetchQuery({ ...usageOptions(true), staleTime: 0 })]);
  }
  // Reconcile successful writes before navigation so a cached root cannot redirect a new project.
  function updateProject(name: string, change: "created" | "deleted") {
    client.setQueryData<DriveFile[]>([...personalDriveFilesKey(drive), ""], (entries) => {
      if (!entries) return entries;
      if (change === "deleted") return entries.filter((entry) => entry.name !== name || !entry.is_dir);
      if (entries.some((entry) => entry.name === name && entry.is_dir)) return entries;
      return [...entries, { name, path: name, is_dir: true, mime_type: "inode/directory" }];
    });
  }
  return { root, projects, directory, current: folder, usage, refreshDirectories, refreshAfterWrite, updateProject };
}
