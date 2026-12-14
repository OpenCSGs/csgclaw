import { Wrench } from "lucide-react";
import { useCallback, useEffect, useRef, useState } from "react";
import { fetchAgentToolControls, updateAgentToolControls, type AgentToolControls } from "@/api/agents";
import { Button, InlineError, Switch } from "@/components/ui";
import { localizeAPIError } from "@/shared/i18n";
import type { TranslateFn } from "@/models/conversations";

const labels: Record<string, Parameters<TranslateFn>[0]> = {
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
};

const groups = [
  { id: "builtin", label: "agentToolsBuiltin" },
  { id: "platform", label: "agentToolsPlatform" },
] as const;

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
  agentRevision,
  t,
}: {
  agentID: string;
  agentRevision?: string;
  t: TranslateFn;
}) {
  const [data, setData] = useState<AgentToolControls>();
  const [error, setError] = useState<ToolSaveError>();
  const [loadingError, setLoadingError] = useState<{ cause: unknown }>();
  const [saving, setSaving] = useState(false);
  const [attempt, setAttempt] = useState(0);
  const savingRef = useRef(false);
  const pendingRead = useRef<AbortController | null>(null);

  const applySnapshot = useCallback((result: AgentToolControls) => {
    setData(result);
    setLoadingError(undefined);
    setError((previous) => (previous && toolChangeApplied(previous, result) ? undefined : previous));
  }, []);

  useEffect(() => {
    function refresh() {
      if (savingRef.current || document.visibilityState === "hidden" || pendingRead.current) return;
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

  async function save(states: Record<string, boolean>) {
    if (!data || savingRef.current) return;
    savingRef.current = true;
    pendingRead.current?.abort();
    pendingRead.current = null;
    setSaving(true);
    setError(undefined);
    setLoadingError(undefined);
    try {
      applySnapshot(await updateAgentToolControls(agentID, data.resource_version, states, data.drive_id));
    } catch (cause) {
      setError({ cause, version: data.resource_version, states });
      // A conflict or a failed response can leave the local version stale.
      try {
        applySnapshot(await fetchAgentToolControls(agentID));
      } catch {
        setData(undefined);
      }
    } finally {
      savingRef.current = false;
      setSaving(false);
    }
  }

  const displayedError = error ?? loadingError;
  if (data?.tools.length === 0 && !displayedError) return null;
  const tools = data?.tools ?? [];
  const disabledCount = tools.filter((tool) => !tool.enabled).length;

  return (
    <section aria-label={t("agentToolsTitle")} className="grid min-w-0 gap-3">
      <div>
        <h3 className="text-base font-semibold">{t("agentToolsTitle")}</h3>
        <p className="text-sm text-[var(--muted)]">{t("agentToolsHint")}</p>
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
      {data && tools.length > 0 ? (
        <div className="grid gap-3 rounded-lg border border-[var(--line)] p-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <span className="text-sm">{t("agentToolsCount", { count: tools.length, disabled: disabledCount })}</span>
            <div className="flex flex-wrap gap-2">
              <Button
                variant="secondaryGray"
                size="sm"
                disabled={saving || disabledCount === 0}
                onClick={() => void save(Object.fromEntries(tools.map(({ id }) => [id, true])))}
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
          </div>
          {saving ? <p role="status">{t("agentToolsSaving")}</p> : null}
          {data.restart_required ? (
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
          {groups.map((group) => {
            const rows = tools.filter((tool) => tool.group === group.id);
            if (!rows.length) return null;
            return (
              <div key={group.id} className="grid gap-1">
                <h4 className="text-sm font-medium">{t(group.label)}</h4>
                <ul className="m-0 list-none overflow-hidden rounded-md border border-[var(--line)] p-0">
                  {rows.map(({ id, enabled, tools }) => {
                    const name = labels[id] ? t(labels[id]) : id;
                    const nativeNames = tools?.join(", ") || id;
                    return (
                      <li
                        key={id}
                        className="flex items-center gap-3 border-b border-[var(--line)] px-3 py-2 last:border-b-0"
                      >
                        <Wrench size={15} className="shrink-0" aria-hidden="true" />
                        <div className="flex min-w-0 flex-1 flex-wrap items-baseline gap-x-2">
                          <span className="text-sm font-medium">{name}</span>
                          {name !== nativeNames ? (
                            <code className="break-all text-xs text-[var(--muted)]">{nativeNames}</code>
                          ) : null}
                        </div>
                        <Switch
                          aria-label={name}
                          checked={enabled}
                          disabled={saving}
                          onCheckedChange={(checked) => void save({ [id]: checked })}
                        />
                      </li>
                    );
                  })}
                </ul>
              </div>
            );
          })}
        </div>
      ) : null}
    </section>
  );
}
