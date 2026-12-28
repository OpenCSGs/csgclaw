import { ChevronDown, LockKeyhole, ShieldAlert } from "lucide-react";
import { useCallback, useEffect, useRef, useState } from "react";
import { fetchAgentToolControls, updateAgentToolControls, type AgentToolControls } from "@/api/agents";
import { desktopPermissions, type DesktopPermission } from "@/api/computerUse";
import { Button, InlineError, Switch } from "@/components/ui";
import { localizeAPIError } from "@/shared/i18n";
import type { TranslateFn } from "@/models/conversations";

const labels: Record<string, Parameters<TranslateFn>[0]> = {
  browser_use: "agentToolBrowserUse",
  shell_tool: "agentToolShell",
  view_image: "agentToolImage",
  dsh_files: "agentToolFiles",
  dsh_file_search: "agentToolFileSearch",
  dsh_todo: "agentToolPlan",
  dsh_present: "agentToolPresent",
  csgclaw_publish_file: "agentToolPublish",
  drive_upload: "agentDriveUpload",
  drive_list: "agentDriveList",
  drive_search: "agentDriveSearch",
  drive_delete: "agentDriveDelete",
  csgclaw_upload_file: "agentToolUpload",
  csgclaw_generate_image: "agentToolGenerateImage",
  csgclaw_generate_video: "agentToolGenerateVideo",
  computer_use: "agentToolComputerUse",
};

function needsGrant(tool: AgentToolControls["tools"][number]) {
  return tool.requires_authorization || tool.id === "drive_delete";
}

const groups = [
  { id: "builtin", label: "agentToolsBuiltin" },
  { id: "platform", label: "agentToolsPlatform" },
  { id: "browser", label: "agentToolsBrowser" },
] as const;

type ToolChange = { states: Record<string, boolean>; singleID?: string; authorized?: boolean };
type ToolSaveError = { cause: unknown; version: string; states: Record<string, boolean> };

function toolChangeApplied(error: ToolSaveError, data: AgentToolControls) {
  return (
    data.resource_version !== error.version &&
    !data.restart_required &&
    Object.entries(error.states).every(([id, enabled]) =>
      data.tools.some((tool) => tool.id === id && tool.enabled === enabled),
    )
  );
}

export function AgentToolsPanel({
  agentID,
  agentName,
  agentRevision,
  t,
}: {
  agentID: string;
  agentName?: string;
  agentRevision?: string;
  t: TranslateFn;
}) {
  const [data, setData] = useState<AgentToolControls>();
  const [error, setError] = useState<ToolSaveError>();
  const [loadingError, setLoadingError] = useState<{ cause: unknown }>();
  const [grant, setGrant] = useState<{ id: string; version: string }>();
  const [pending, setPending] = useState<ToolChange[]>([]);
  const saving = pending.length > 0;
  const bulkSaving = saving && !pending[0].singleID;
  const [attempt, setAttempt] = useState(0);
  const queue = useRef<ToolChange[]>([]);
  const pendingRead = useRef<AbortController | null>(null);

  const applySnapshot = useCallback((result: AgentToolControls, localWrite = false) => {
    setData(result);
    setGrant((previous) => {
      if (!previous || previous.version === result.resource_version) return previous;
      if (localWrite && result.tools.some((tool) => tool.id === previous.id && !tool.enabled)) {
        return { ...previous, version: result.resource_version };
      }
      return undefined;
    });
    setLoadingError(undefined);
    setError((previous) => (previous && toolChangeApplied(previous, result) ? undefined : previous));
  }, []);

  useEffect(() => {
    function refresh() {
      if (queue.current.length || document.visibilityState === "hidden" || pendingRead.current) return;
      const controller = new AbortController();
      pendingRead.current = controller;
      void fetchAgentToolControls(agentID, controller.signal)
        .then(
          (result) => {
            if (!controller.signal.aborted) applySnapshot(result);
          },
          (cause: unknown) => {
            if (!controller.signal.aborted) setLoadingError({ cause });
          },
        )
        .finally(() => {
          if (pendingRead.current === controller) pendingRead.current = null;
        });
    }

    refresh();
    const timer = window.setInterval(refresh, 10_000);
    window.addEventListener("focus", refresh);
    document.addEventListener("visibilitychange", refresh);
    return () => {
      window.clearInterval(timer);
      window.removeEventListener("focus", refresh);
      document.removeEventListener("visibilitychange", refresh);
      pendingRead.current?.abort();
      pendingRead.current = null;
    };
  }, [agentID, agentRevision, applySnapshot, attempt]);

  async function save(states: Record<string, boolean>, singleID?: string, authorized?: boolean) {
    if (!data) return;
    const changes = queue.current;
    if (changes.length && (!singleID || changes.some((change) => !change.singleID || change.singleID === singleID)))
      return;
    setGrant(undefined);
    changes.push({ states, singleID, authorized });
    setPending([...changes]);
    if (changes.length > 1) return;

    pendingRead.current?.abort();
    pendingRead.current = null;
    setError(undefined);
    setLoadingError(undefined);
    // Every write needs the version returned by the previous one. Keep the original Drive scope.
    let current = data;
    while (changes.length) {
      const change = changes[0];
      const args = [agentID, current.resource_version, change.states, data.drive_id] as const;
      try {
        current = await (change.authorized && change.singleID
          ? updateAgentToolControls(...args, change.singleID)
          : updateAgentToolControls(...args));
        applySnapshot(current, data.drive_id === current.drive_id);
      } catch (cause) {
        // Reconcile an uncertain write before processing independent changes. Never retry it automatically.
        setError({ cause, version: current.resource_version, states: change.states });
        changes[0] = { singleID: change.singleID, states: {} };
        setPending([...changes]);
        try {
          current = await fetchAgentToolControls(agentID);
          applySnapshot(current);
        } catch {
          changes.length = 0;
          setPending([]);
          setData(undefined);
          return;
        }
      }
      changes.shift();
      setPending([...changes]);
    }
  }

  const displayedError = error ?? loadingError;
  if (data?.tools.length === 0 && !data.fixed_tools?.length && !displayedError) return null;
  const tools = data?.tools ?? [];
  const standard = tools.filter((tool) => !needsGrant(tool));
  const fixed = data?.fixed_tools ?? [];
  const disabledCount = tools.filter((tool) => !tool.enabled).length;

  return (
    <section aria-label={t("agentToolsTitle")} className="grid min-w-0 gap-2">
      <div className="flex flex-wrap items-center justify-between gap-x-3 gap-y-1">
        <div className="flex flex-wrap items-baseline gap-x-2">
          <h3 className="text-base font-semibold">{t("agentToolsTitle")}</h3>
          {tools.length > 0 && (
            <span role="status" className="grid text-xs tabular-nums text-[var(--muted)]">
              <span className={`col-start-1 row-start-1 ${saving ? "invisible" : ""}`}>
                {t("agentToolsCount", { count: tools.length, enabled: tools.length - disabledCount })}
              </span>
              <span className={`col-start-1 row-start-1 ${saving ? "" : "invisible"}`}>{t("agentToolsSaving")}</span>
            </span>
          )}
        </div>
        {tools.length > 0 && (
          <div className="flex flex-wrap gap-2">
            <Button
              variant="secondaryGray"
              size="sm"
              disabled={saving || !standard.some((tool) => !tool.enabled)}
              onClick={() => void save(Object.fromEntries(standard.map(({ id }) => [id, true])))}
            >
              {t("agentToolsEnableAll")}
            </Button>
            <Button
              variant="secondaryGray"
              size="sm"
              disabled={saving || disabledCount === tools.length}
              onClick={() => void save(Object.fromEntries(tools.map(({ id }) => [id, false])))}
            >
              {t("agentToolsDisableAll")}
            </Button>
          </div>
        )}
      </div>
      {displayedError ? (
        <InlineError role="alert">
          {localizeAPIError(displayedError.cause, t, t("agentToolsFailed"))}
          {!data ? (
            <Button
              variant="tertiaryGray"
              size="sm"
              onClick={() => {
                setError(undefined);
                setLoadingError(undefined);
                setAttempt((value) => value + 1);
              }}
            >
              {t("retry")}
            </Button>
          ) : null}
        </InlineError>
      ) : null}
      {!data && !displayedError ? <p role="status">{t("agentToolsLoading")}</p> : null}
      {data?.restart_required && tools.length > 0 ? (
        <div className="flex flex-wrap items-center gap-2">
          <p role="status">{t("agentToolsRestart")}</p>
          {data.restart_retry_available ? (
            <Button
              variant="secondaryGray"
              size="sm"
              disabled={saving}
              onClick={() => void save(Object.fromEntries(tools.map(({ id, enabled }) => [id, enabled])))}
            >
              {t("agentToolsRetryRestart")}
            </Button>
          ) : null}
        </div>
      ) : null}
      {data && (tools.length > 0 || fixed.length > 0) && (
        <div className="min-w-0 overflow-hidden rounded-lg border border-[var(--line)]">
          {groups.map((group) => {
            const rows = tools.filter((tool) => tool.group === group.id);
            if (!rows.length) return null;
            return (
              <details
                key={group.id}
                open
                className="group border-b border-[var(--line)] last:border-b-0"
                onToggle={(event) => {
                  if (!event.currentTarget.open && rows.some((row) => row.id === grant?.id)) setGrant(undefined);
                }}
              >
                <summary className="flex cursor-pointer list-none items-center gap-2 bg-[var(--panel-soft)] px-3 py-1.5 text-xs focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-[var(--primary)] [&::-webkit-details-marker]:hidden">
                  <ChevronDown
                    aria-hidden="true"
                    size={14}
                    className="shrink-0 -rotate-90 text-[var(--muted)] group-open:rotate-0"
                  />
                  <span className="font-semibold">{t(group.label)}</span>
                  <span className="text-[var(--muted)]">{rows.length}</span>
                </summary>
                <ul className="m-0 list-none pr-3 pl-[34px]">
                  {rows.map((tool) => {
                    const { id, enabled, tools } = tool;
                    const change = pending.find((item) => item.singleID === id);
                    const highRisk = needsGrant(tool);
                    const linked = (tools?.length ?? 0) > 1;
                    const confirming = grant?.id === id && grant.version === data.resource_version;

                    const name = labels[id] ? t(labels[id]) : id;
                    const nativeNames = tools?.join(", ") || id;
                    return (
                      <li key={id} className="grid min-w-0 gap-2 border-b border-[var(--line)] py-2 last:border-b-0">
                        <div className="flex min-w-0 items-center gap-3">
                          <div className="grid min-w-0 flex-1 gap-0.5">
                            <div className="flex flex-wrap items-center gap-x-2 gap-y-0.5">
                              <span className="break-words text-sm font-medium">{name}</span>
                              {highRisk && (
                                <span className="inline-flex items-center gap-1 text-xs font-medium text-[var(--danger)]">
                                  <ShieldAlert size={13} aria-hidden="true" />
                                  {t("agentToolsRisk")}
                                </span>
                              )}
                              {linked && (
                                <span className="text-xs text-[var(--muted)]">
                                  {t("agentToolsLinked", { count: tools?.length ?? 0 })}
                                </span>
                              )}
                              {name !== nativeNames && (
                                <code className="break-all text-xs text-[var(--muted)]">{nativeNames}</code>
                              )}
                            </div>
                            {labels[id] && (
                              <span id={`tool-hint-${id}`} className="text-xs leading-4 text-[var(--muted)]">
                                {t(`${labels[id]}Hint`)}
                                {id === "shell_tool" && linked ? " " + t("agentToolShellLinked") : ""}
                              </span>
                            )}
                          </div>
                          <Switch
                            size="sm"
                            aria-label={name}
                            aria-describedby={labels[id] ? `tool-hint-${id}` : undefined}
                            checked={change?.states[id] ?? enabled}
                            aria-busy={change ? true : undefined}
                            disabled={bulkSaving || !!change}
                            onCheckedChange={(checked) => {
                              if (checked && highRisk) {
                                setGrant(confirming ? undefined : { id, version: data.resource_version });
                                return;
                              }
                              void save({ [id]: checked }, id);
                            }}
                          />
                        </div>
                        {id === "computer_use" && data.can_manage_desktop_permissions === true && (
                          <SavedApps key={agentID} agent={agentID} t={t} />
                        )}
                        {confirming && (
                          <div className="grid gap-2 rounded-md border border-[var(--line)] p-3">
                            <p role="alert" className="break-words text-sm">
                              {t("agentToolsConfirm", { agent: agentName || agentID, tool: name })}
                            </p>
                            <div className="flex flex-wrap justify-end gap-2">
                              <Button size="sm" variant="secondaryGray" onClick={() => setGrant(undefined)}>
                                {t("cancel")}
                              </Button>
                              <Button size="sm" onClick={() => void save({ [id]: true }, id, true)}>
                                {t("agentToolsGrant")}
                              </Button>
                            </div>
                          </div>
                        )}
                      </li>
                    );
                  })}
                </ul>
              </details>
            );
          })}
          {fixed.length > 0 && (
            <div className="flex flex-wrap items-center gap-x-3 gap-y-1 px-3 py-2.5 text-xs text-[var(--muted)]">
              <h4 className="m-0 inline-flex items-center gap-2 font-medium">
                <LockKeyhole size={14} aria-hidden="true" />
                {t("agentToolsFixed")}
              </h4>
              {fixed.map((id) => (
                <span key={id} className="flex min-w-0 flex-wrap items-center gap-x-2">
                  {id === "request_user_input" && t("agentToolsAsk")}
                  <code className="break-all">{id}</code>
                </span>
              ))}
              <span>{t("agentToolsFixedNote")}</span>
            </div>
          )}
        </div>
      )}
    </section>
  );
}

function SavedApps({ agent, t }: { agent: string; t: TranslateFn }) {
  const [apps, setApps] = useState<DesktopPermission[]>();
  const [pending, setPending] = useState(false);
  const [error, setError] = useState("");
  async function load(remove?: DesktopPermission) {
    if (pending) return;
    setPending(true);
    setError("");
    try {
      setApps(await desktopPermissions(agent, remove));
    } catch (cause) {
      setError(localizeAPIError(cause, t, t("computerUse.permissionsFailed")));
    } finally {
      setPending(false);
    }
  }
  return (
    <div className="grid min-w-0 gap-2 text-xs">
      <div>
        <Button
          size="sm"
          variant="tertiaryGray"
          aria-expanded={!!apps}
          disabled={pending}
          onClick={() => {
            if (apps) {
              setApps(undefined);
              setError("");
            } else void load();
          }}
        >
          {t("computerUse.manageApps")}
        </Button>
      </div>
      {pending && <span role="status">{t("computerUse.updating")}</span>}
      {error && <span role="alert">{error}</span>}
      {apps && (
        <span className="text-[var(--muted)]">{t(apps.length ? "computerUse.savedHelp" : "computerUse.noApps")}</span>
      )}
      {apps?.map((p) => (
        <div
          key={JSON.stringify([p.room, p.app])}
          className="flex min-w-0 flex-wrap items-center justify-between gap-2"
        >
          <span className="min-w-0 break-all">
            {p.app} · {p.title}
            {p.match_windows ? " · " + t("computerUse.matchesTitle") : ""}
          </span>
          <Button
            variant="outlineDanger"
            size="sm"
            disabled={pending}
            aria-label={t("computerUse.revokeLabel", { app: p.app, room: p.title })}
            onClick={() => void load(p)}
          >
            {t("computerUse.revoke")}
          </Button>
        </div>
      ))}
    </div>
  );
}
