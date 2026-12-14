import { useState } from "react";
import { useInfiniteQuery } from "@tanstack/react-query";
import { Check, RefreshCw } from "lucide-react";
import { useLocation, useNavigate } from "react-router-dom";
import {
  Button,
  DialogRoot,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
  DialogBody,
  DialogFooter,
  TextInput,
} from "@/components/ui";
import { apiErrorCode } from "@/api/client";
import { beginScionLogin, fetchScionRepositories } from "@/api/apps";
import { useAgentApps } from "@/components/business/Apps";
import type { TranslateFn } from "@/models/conversations";
import { settingsDialogSearch } from "@/models/workspaceDialogs";
import { localizeAPIError } from "@/shared/i18n";
import { prepareOAuthNavigation } from "@/shared/platform/externalNavigation";

export type TaskScionChoice = {
  agentID: string;
  agentName?: string;
  repository?: string;
  onSelect: (repository?: string) => Promise<void>;
};

export function TaskScionIcon() {
  return <img src="icons/csgscion.svg" width={16} height={16} alt="" className="shrink-0" />;
}

export function TaskScionPicker({
  agentID,
  agentName,
  repository,
  open,
  onSelect,
  onClose,
  onCloseAutoFocus,
  onBrowseWorkspace,
  disabled,
  t,
}: TaskScionChoice & {
  open: boolean;
  onClose: () => void;
  onBrowseWorkspace?: () => void;
  onCloseAutoFocus: (event: Event) => void;
  disabled: boolean;
  t: TranslateFn;
}) {
  const controller = useAgentApps(agentID, true, { poll: open });
  const location = useLocation();
  const navigate = useNavigate();
  const [search, setSearch] = useState("");
  const [selected, setSelected] = useState(repository || "");
  const [error, setError] = useState("");
  const [saving, setSaving] = useState(false);
  const [accountRejected, setAccountRejected] = useState(false);
  const [reconnecting, setReconnecting] = useState(false);
  const [reconnectVersion, setReconnectVersion] = useState<string>();
  const [confirmedScope, setConfirmedScope] = useState("");
  const binding = controller.items.find((item) => item.app_id === "scion" && item.kind === "cli");
  const account = controller.resources.find((item) => item.app_id === "scion" && item.kind === "cli");
  const scopedRepository = binding?.scion_repository;
  const accountVersion = account?.scion_account_authorized_at ?? "";
  const awaitingAuthorization = reconnectVersion === accountVersion;
  const confirmScopeChange = Boolean(scopedRepository && confirmedScope === scopedRepository);
  const mounted = binding?.enabled && binding.authorized && binding.status === "connected" && !binding.scion_repository;
  const applying = Boolean(controller.busyID) || binding?.status === "applying";
  const ready = Boolean(mounted && account?.authorized && !accountRejected && !awaitingAuthorization);
  const resourceID = account?.installation_id ?? "";
  const repositories = useInfiniteQuery({
    queryKey: ["scion-repositories", agentID, resourceID, accountVersion],
    enabled: ready,
    initialPageParam: "",
    queryFn: ({ pageParam, signal }) => fetchScionRepositories(agentID, resourceID, pageParam, signal),
    getNextPageParam: (page) => page.next_page_token || undefined,
    staleTime: Infinity,
    gcTime: 60_000,
    retry: false,
  });
  if (!open) return null;
  const items = repositories.data?.pages.flatMap((page) => page.items) ?? [];
  const needle = search.trim().toLocaleLowerCase();
  const visible = items.filter((item) => item.name.toLocaleLowerCase().includes(needle));
  const needsReconnect =
    awaitingAuthorization || accountRejected || apiErrorCode(repositories.error) === "scion_account_required";
  const canApply =
    !repositories.isRefetching && !repositories.isRefetchError && items.some((item) => item.url === selected);
  const name = agentName || agentID;

  async function select(value?: string) {
    setSaving(true);
    setError("");
    try {
      await onSelect(value);
      onClose();
    } catch (cause) {
      setError(localizeAPIError(cause, t));
    } finally {
      setSaving(false);
    }
  }

  async function enable() {
    if (!account?.authorized) return;
    if (scopedRepository && !confirmScopeChange) {
      setConfirmedScope(scopedRepository);
      return;
    }
    setError("");
    try {
      if (binding?.authorized && !binding.enabled && !binding.scion_repository) {
        await controller.update(binding.installation_id, { enabled: true });
      } else {
        await controller.bind(account.installation_id);
      }
    } catch (cause) {
      if (apiErrorCode(cause) === "scion_account_required") {
        setAccountRejected(true);
      } else {
        setError(localizeAPIError(cause, t));
      }
    }
  }

  async function reconnect() {
    if (!account) return;
    const navigation = prepareOAuthNavigation("opencsg-auth", { newTab: true });
    setReconnecting(true);
    setError("");
    try {
      const { login_url } = await beginScionLogin(account.installation_id, window.location.href, {
        completeInNewTab: true,
      });
      if (!login_url || !(await navigation.open(login_url))) {
        navigation.close();
        setError(t("csghubLoginFailed"));
        return;
      }
      setReconnectVersion(accountVersion);
      setAccountRejected(false);
    } catch (cause) {
      navigation.close();
      setError(localizeAPIError(cause, t));
    } finally {
      setReconnecting(false);
    }
  }

  function openSettings() {
    const search = new URLSearchParams(location.search);
    search.delete("connector");
    search.delete("add_connector");
    search.delete("app_resource");
    if (account) search.set("app_resource", account.installation_id);
    onClose();
    void navigate({ search: settingsDialogSearch(search.toString(), "connectors") }, { replace: true });
  }

  return (
    <DialogRoot
      open
      onOpenChange={(open) => {
        if (!open && !saving) onClose();
      }}
    >
      <DialogContent onCloseAutoFocus={onCloseAutoFocus}>
        <DialogHeader>
          <div className="flex min-w-0 flex-col gap-2">
            <DialogTitle>
              {account?.authorized && !mounted && !needsReconnect
                ? t("taskScionEnableTitle", { agent: name })
                : t("taskScionRepository")}
            </DialogTitle>
            {account?.authorized && !mounted && !needsReconnect && (
              <DialogDescription>
                {confirmScopeChange
                  ? t("taskScionConfirmScopeHint", { agent: name, repository: scopedRepository ?? "" })
                  : t("taskScionEnableHint", { agent: name })}
              </DialogDescription>
            )}
          </div>
        </DialogHeader>
        <DialogBody>
          {onBrowseWorkspace && (
            <div className="mb-4 flex flex-col items-start gap-1">
              <Button size="sm" disabled={disabled || saving} onClick={onBrowseWorkspace}>
                {t("scionWorkspaceRepository")}
              </Button>
              <p className="text-sm text-[var(--muted)]">{t("scionWorkspaceHint")}</p>
            </div>
          )}
          {awaitingAuthorization ? (
            <p role="status">{t("taskScionAwaitingAuthorization")}</p>
          ) : needsReconnect ? (
            <p role="alert">{t("errors.scion_account_required")}</p>
          ) : controller.loading ? (
            <p role="status">{t("taskScionLoading")}</p>
          ) : ready ? (
            <div className="flex min-w-0 flex-col gap-3">
              <div className="flex items-center gap-2">
                <TextInput
                  aria-label={t("taskScionSearch")}
                  placeholder={t("taskScionSearch")}
                  value={search}
                  onChange={(event) => setSearch(event.target.value)}
                />
                <Button
                  size="sm"
                  variant="tertiaryColor"
                  className="shrink-0"
                  disabled={disabled || saving || repositories.isFetching}
                  loading={repositories.isRefetching}
                  loadingLabel={t("scionRefresh")}
                  onClick={() => void repositories.refetch()}
                >
                  <RefreshCw size={14} />
                  {t("scionRefresh")}
                </Button>
              </div>
              {repositories.isPending && <p role="status">{t("taskScionLoading")}</p>}
              {repositories.isSuccess && !visible.length && (
                <p role="status">
                  {t(
                    repositories.hasNextPage
                      ? "taskScionNoMatchLoaded"
                      : needle
                        ? "taskScionNoMatch"
                        : "taskScionEmpty",
                  )}
                </p>
              )}
              <div className="max-h-60 overflow-y-auto">
                {visible.map((item) => (
                  <Button
                    key={item.url}
                    size="sm"
                    variant="tertiaryGray"
                    className="w-full justify-start"
                    aria-pressed={selected === item.url}
                    title={item.name}
                    disabled={saving || disabled}
                    onClick={() => setSelected(item.url)}
                  >
                    <TaskScionIcon />
                    <span className="min-w-0 truncate">{item.name}</span>
                    {selected === item.url && <Check size={16} aria-hidden="true" className="ml-auto shrink-0" />}
                  </Button>
                ))}
              </div>
              {repositories.hasNextPage && (
                <Button
                  size="sm"
                  disabled={repositories.isFetching}
                  loading={repositories.isFetchingNextPage}
                  onClick={() => void repositories.fetchNextPage()}
                >
                  {t("taskScionLoadMore")}
                </Button>
              )}
            </div>
          ) : account?.authorized ? (
            <div className="flex flex-col gap-3">
              <div className="flex items-center gap-2">
                <Check size={16} aria-hidden="true" />
                {t("taskScionAccountConnected")}
              </div>
              <div className="flex items-center gap-2">
                <TaskScionIcon />
                {t("taskScionEnable")}
              </div>
            </div>
          ) : !controller.error ? (
            <p>{t("errors.scion_account_required")}</p>
          ) : null}
          {(error ||
            controller.error != null ||
            (!needsReconnect && (repositories.isError || (!mounted && binding?.status === "error")))) && (
            <p role="alert">
              {error ||
                localizeAPIError(controller.error || repositories.error || { code: binding?.last_error_code }, t)}
            </p>
          )}
        </DialogBody>
        <DialogFooter>
          {repository && (
            <Button size="sm" disabled={disabled || saving} onClick={() => void select()}>
              {t("taskScionClear")}
            </Button>
          )}
          <Button size="sm" disabled={saving} onClick={onClose}>
            {t("cancel")}
          </Button>
          {needsReconnect ? (
            <Button size="sm" variant="primary" loading={reconnecting} onClick={() => void reconnect()}>
              {t("taskScionReconnect")}
            </Button>
          ) : controller.error ? (
            <Button size="sm" onClick={() => void controller.reload()}>
              {t("driveRetry")}
            </Button>
          ) : !controller.loading && !account?.authorized ? (
            <Button size="sm" onClick={openSettings}>
              {t("scionCLIConnect")}
            </Button>
          ) : !controller.loading && !mounted ? (
            <Button size="sm" variant="primary" disabled={disabled} loading={applying} onClick={() => void enable()}>
              {t(confirmScopeChange ? "taskScionConfirmScope" : "taskScionEnable")}
            </Button>
          ) : ready ? (
            <Button
              size="sm"
              variant="primary"
              loading={saving}
              disabled={disabled || !canApply}
              onClick={() => void select(selected)}
            >
              {t("taskConfigurationApply")}
            </Button>
          ) : null}
        </DialogFooter>
      </DialogContent>
    </DialogRoot>
  );
}
