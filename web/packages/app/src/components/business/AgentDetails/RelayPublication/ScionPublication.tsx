import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ExternalLink, Link2, Unlink2, X } from "lucide-react";
import { apiErrorCode } from "@/api/client";
import { changeScionPublication, scionNamespaces, scionPublication, type ScionSettings } from "@/api/scionRegistry";
import { scionRepositories } from "@/api/scionRooms";
import {
  Button,
  Combobox,
  DialogBody,
  DialogCloseButton,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogRoot,
  DialogTitle,
  DialogTrigger,
  Field,
  InlineError,
  LinkButton,
  SegmentedControl,
  StatusBadge,
} from "@/components/ui";
import type { TranslateFn } from "@/models/conversations";
import { scionAgentStatus } from "@/models/scion";
import channel from "../AgentDetailPane/AgentChannels.module.css";
import styles from "./AgenticHubChannel.module.css";

const scionErrors: Record<string, string> = {
  scion_account_required: "scionLoginHint",
  scion_worker_credential_failed: "scionWorkerCredentialFailed",
  scion_worker_install_failed: "scionWorkerInstallFailed",
  scion_worker_start_failed: "scionWorkerStartFailed",
};

const visibilityLabels = {
  private: "scionVisibilityPrivate",
  internal: "scionVisibilityInternal",
  public: "scionVisibilityPublic",
};

const repoScopes = [
  { value: "namespace_all", label: "scionScopeAllShort", hint: "scionScopeAll" },
  { value: "selected_repos", label: "scionScopeSelected", hint: "scionScopeHint" },
  { value: "no_repo", label: "scionScopeNoneShort", hint: "scionScopeNoneHint" },
] as const;

export function ScionPublication({
  agentID,
  agentName,
  supported,
  t,
}: {
  agentID: string;
  agentName: string;
  supported: boolean;
  t: TranslateFn;
}) {
  const client = useQueryClient();
  const [open, setOpen] = useState(false);
  const [draft, setDraft] = useState<ScionSettings>();
  const [confirm, setConfirm] = useState(false);
  const queryKey = ["scion-publication", agentID];
  const status = useQuery({
    queryKey,
    queryFn: ({ signal }) => scionPublication(agentID, signal),
    enabled: supported && !!agentID,
    retry: false,
    refetchInterval: open ? 15000 : false,
  });
  const publication = status.data;
  const agent = publication?.agent;
  const personal = "user/" + publication?.owner;
  const settings = draft ?? {
    namespace: agent?.namespace ?? personal,
    repo_scope_mode: publication?.repo_scope_mode ?? "namespace_all",
    repos: publication?.repos ?? [],
  };
  const scope = repoScopes.find((item) => item.value === settings.repo_scope_mode);
  const selected = settings.repo_scope_mode === "selected_repos";
  const namespaces = useQuery({
    queryKey: ["scion-namespaces", publication?.owner],
    queryFn: ({ signal }) => scionNamespaces(signal),
    enabled: open && !!publication && !agent,
    retry: false,
  });
  const prefix = settings.namespace.replace(/^user\//, "") + "/";
  const repositories = useQuery({
    queryKey: ["scion-repositories", "publication", publication?.owner, prefix],
    queryFn: ({ signal }) => scionRepositories(signal, prefix),
    enabled: open && selected && !!publication,
    retry: false,
  });
  const mutation = useMutation({
    mutationFn: (change: ScionSettings | { enabled: boolean } | "disconnect") =>
      changeScionPublication(agentID, change),
    onSuccess: (result, change) => {
      client.setQueryData(queryKey, result);
      if (change === "disconnect") {
        setOpen(false);
        setConfirm(false);
        setDraft(undefined);
      } else if ("namespace" in change) {
        setDraft(undefined);
      }
      void client.invalidateQueries({ queryKey: ["scion-agents"] });
    },
    onError: () => void status.refetch(),
  });
  const busy = mutation.isPending;
  const update = (changes: Partial<ScionSettings>) => {
    mutation.reset();
    setDraft({ ...settings, ...changes });
  };
  const canSave =
    !!publication &&
    supported &&
    !!settings.namespace &&
    (!selected || settings.repos.length > 0) &&
    (!agent || !!draft);
  const connected = !!agent && publication?.running;
  const intake = connected ? scionAgentStatus(agent) : "scionWorkerStopped";
  const visibility = agent?.visibility ?? (!agent && settings.namespace === personal ? "private" : undefined);
  const title = agent ? "scionManage" : "scionConnect";
  const error = status.isError ? status.error : mutation.error;
  const errorLabel = t(scionErrors[apiErrorCode(error)] ?? "scionRegistryFailed");

  return (
    <DialogRoot
      open={open}
      onOpenChange={(next) => {
        if (busy) return;
        setOpen(next);
        setDraft(undefined);
        setConfirm(false);
        mutation.reset();
        if (next) void status.refetch();
      }}
    >
      <div className={channel["agent-channel-row"]}>
        <span className={channel["agent-channel-icon"]} aria-hidden="true">
          <img className={styles.logo} src="icons/csgscion.svg" alt="" />
        </span>
        <span className={channel["agent-channel-main"]}>
          <span className={channel["agent-channel-name"]}>CSGScion</span>
          {!supported || status.isError || status.isPending ? (
            <span role="status" className={channel["agent-channel-detail"]}>
              {!supported ? t("scionUnsupported") : status.isError ? errorLabel : t("loading")}
            </span>
          ) : (
            <StatusBadge
              role="status"
              className={channel["agent-channel-status"]}
              tone={connected ? "positive" : "neutral"}
            >
              {connected ? <span aria-hidden="true" className={styles.dot} /> : <Link2 size={16} aria-hidden="true" />}
              {t(agent ? intake : "scionDisconnected")}
            </StatusBadge>
          )}
          {agent && scope && (
            <span className={channel["agent-channel-detail"]}>
              {agent.namespace} · {visibility && t(visibilityLabels[visibility]) + " · "}
              {selected ? t("scionRemoteRepoCount", { count: settings.repos.length }) : t(scope.label)}
            </span>
          )}
        </span>
        <span className={channel["agent-channel-actions"]}>
          <DialogTrigger asChild>
            <Button
              size="sm"
              variant={agent || status.isError ? "secondaryGray" : "primary"}
              disabled={!supported || status.isPending}
            >
              <Link2 size={16} aria-hidden="true" />
              {t(title)}
            </Button>
          </DialogTrigger>
        </span>
      </div>
      <DialogContent className={styles.dialog} scrollBody>
        <DialogHeader className={styles.header}>
          <DialogTitle className={styles.title}>
            <img className={styles.logo} src="icons/csgscion.svg" alt="" />
            {t(title)}
          </DialogTitle>
          <DialogCloseButton label={t("close")} variant="tertiaryGray" size="sm" disabled={busy} />
        </DialogHeader>
        <DialogBody className={styles.body}>
          <div className={styles.summary}>
            <div className={styles.subject}>
              <strong>{agentName}</strong>
              {publication && (
                <StatusBadge tone={agent ? "positive" : "neutral"}>
                  {t(agent ? "scionRegistered" : "scionUnregistered")}
                </StatusBadge>
              )}
            </div>
            {agent && <span className={styles.scionHint}>{agent.canonical_name}</span>}
          </div>
          {status.isPending && <p role="status">{t("loading")}</p>}
          {confirm ? (
            <p>{t("scionUnpublishConfirm")}</p>
          ) : (
            publication && (
              <>
                {agent && (
                  <div className={styles.account}>
                    <span className={styles.optionCopy}>
                      <strong>
                        {t("scionRemoteWorker")} · {t(intake)}
                      </strong>
                      <span>{t("scionIntakeHint")}</span>
                    </span>
                    <Button size="sm" disabled={busy} onClick={() => mutation.mutate({ enabled: !connected })}>
                      {t(connected ? "scionWorkerStop" : "scionWorkerStart")}
                    </Button>
                  </div>
                )}
                <div className={styles.scionPanel}>
                  <div className={styles.scionField}>
                    <Field label={t("scionNamespace")}>
                      <Combobox
                        size="sm"
                        value={settings.namespace}
                        disabled={busy || !!agent}
                        searchPlaceholder={t("scionNamespaceSearch")}
                        emptyLabel={t("scionNamespaceEmpty")}
                        selectedLabel={
                          settings.namespace === personal ? (
                            <span className={styles.namespace}>
                              {t("scionPersonalNamespace")} <span>{personal}</span>
                            </span>
                          ) : (
                            settings.namespace
                          )
                        }
                        options={[
                          {
                            value: personal,
                            label: t("scionPersonalNamespace"),
                            description: personal,
                            textValue: t("scionPersonalNamespace") + " " + personal,
                          },
                          ...(namespaces.data?.namespaces ?? []).map((name) => ({ value: name, label: name })),
                        ]}
                        onValueChange={(namespace) => update({ namespace, repos: [] })}
                      />
                    </Field>
                    {namespaces.isError && !agent && <InlineError>{t("scionNamespaceLoadFailed")}</InlineError>}
                  </div>
                  <div className={styles.scionField}>
                    <div className={styles.account}>
                      <span className={styles.scionLabel}>{t("scionVisibility")}</span>
                      <LinkButton
                        variant="linkColor"
                        size="sm"
                        href="https://scion.opencsg.com/agents"
                        target="_blank"
                        rel="noopener noreferrer"
                      >
                        {t("scionDetailedSettings")} <ExternalLink size={14} aria-hidden="true" />
                      </LinkButton>
                    </div>
                    <span className={styles.scionValue}>
                      {t(visibility ? visibilityLabels[visibility] : "scionVisibilityManaged")}
                    </span>
                  </div>
                  <div className={styles.scionField}>
                    <span className={styles.scionLabel}>{t("scionScope")}</span>
                    <SegmentedControl
                      className={styles.scionSegmented}
                      size="sm"
                      label={t("scionScope")}
                      value={settings.repo_scope_mode}
                      onChange={(repo_scope_mode) => update({ repo_scope_mode, repos: [] })}
                      options={repoScopes.map((item) => ({ value: item.value, label: t(item.label), disabled: busy }))}
                    />
                    {selected && (
                      <>
                        <Combobox
                          value=""
                          size="sm"
                          triggerProps={{ "aria-label": t("scionRepo") }}
                          placeholder={t("scionChoose")}
                          searchPlaceholder={t("scionSearch")}
                          emptyLabel={t("scionNoRepos")}
                          loading={repositories.isFetching}
                          disabled={busy || settings.repos.length >= 32}
                          options={(repositories.data?.repos ?? [])
                            .filter((repo) => repo.startsWith(prefix) && !settings.repos.includes(repo))
                            .map((repo) => ({ label: repo, value: repo }))}
                          onValueChange={(repo) => update({ repos: [...settings.repos, repo] })}
                        />
                        {repositories.isError && <InlineError>{t("scionRepositoryLoadFailed")}</InlineError>}
                        {settings.repos.length > 0 && (
                          <div className={styles.scionRepos}>
                            {settings.repos.map((repo) => (
                              <Button
                                key={repo}
                                size="sm"
                                disabled={busy}
                                aria-label={t("remove") + " " + repo}
                                onClick={() => update({ repos: settings.repos.filter((item) => item !== repo) })}
                              >
                                <span>{repo}</span>
                                <X size={14} aria-hidden="true" />
                              </Button>
                            ))}
                          </div>
                        )}
                      </>
                    )}
                    {scope && <p className={styles.scionHint}>{t(scope.hint)}</p>}
                  </div>
                </div>
                <p className={styles.scionHint}>{t("scionPublishHint")}</p>
              </>
            )
          )}
          {error && <InlineError role="alert">{errorLabel}</InlineError>}
        </DialogBody>
        <DialogFooter className={styles.footer}>
          {agent && !confirm && (
            <Button size="sm" variant="outlineDanger" disabled={busy} onClick={() => setConfirm(true)}>
              <Unlink2 size={16} aria-hidden="true" />
              {t("scionUnpublish")}
            </Button>
          )}
          <Button size="sm" disabled={busy} onClick={() => (confirm ? setConfirm(false) : setOpen(false))}>
            {t("cancel")}
          </Button>
          {confirm ? (
            <Button size="sm" variant="danger" loading={busy} onClick={() => mutation.mutate("disconnect")}>
              {t("scionUnpublish")}
            </Button>
          ) : status.isError ? (
            <Button size="sm" onClick={() => void status.refetch()}>
              {t("retry")}
            </Button>
          ) : (
            publication && (
              <Button
                size="sm"
                variant="primary"
                disabled={!canSave}
                loading={busy}
                onClick={() => mutation.mutate(settings)}
              >
                {!agent && <Link2 size={16} aria-hidden="true" />}
                {t(agent ? "save" : "scionConnectAction")}
              </Button>
            )
          )}
        </DialogFooter>
      </DialogContent>
    </DialogRoot>
  );
}
