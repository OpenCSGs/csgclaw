import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { apiErrorCode } from "@/api/client";
import { changeScionPublication, scionPublication, type ScionSettings } from "@/api/scionRegistry";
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
  Select,
  StatusBadge,
  TextInput,
} from "@/components/ui";
import type { TranslateFn } from "@/models/conversations";
import { scionAgentStatus } from "@/models/scion";
import styles from "./AgenticHubChannel.module.css";

const scionErrors: Record<string, string> = {
  scion_account_required: "scionLoginHint",
  scion_worker_credential_failed: "scionWorkerCredentialFailed",
  scion_worker_install_failed: "scionWorkerInstallFailed",
  scion_worker_start_failed: "scionWorkerStartFailed",
};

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
    enabled: open,
    retry: false,
    refetchInterval: open ? 15000 : false,
  });
  const publication = status.data;
  const agent = publication?.agent;
  const settings = draft ?? {
    namespace: agent?.namespace ?? "user/" + publication?.owner,
    repo_scope_mode: publication?.repo_scope_mode ?? "selected_repos",
    repos: publication?.repos ?? [],
  };
  const selected = settings.repo_scope_mode === "selected_repos";
  const repositories = useQuery({
    queryKey: ["scion-repositories", "publication", publication?.owner],
    queryFn: ({ signal }) => scionRepositories(signal),
    enabled: open && selected && !!publication,
    retry: false,
  });
  const mutation = useMutation({
    mutationFn: (change: ScionSettings | { enabled: boolean } | "disconnect") =>
      changeScionPublication(agentID, change),
    onSuccess: (result) => {
      client.setQueryData(queryKey, result);
      setDraft(undefined);
      setConfirm(false);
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
    settings.namespace.trim() &&
    (!selected || settings.repos.length > 0) &&
    (!agent || draft);
  return (
    <DialogRoot
      open={open}
      onOpenChange={(next) => {
        if (busy) return;
        setOpen(next);
        setDraft(undefined);
        setConfirm(false);
        mutation.reset();
      }}
    >
      <DialogTrigger asChild>
        <Button size="sm" variant="secondaryGray">
          <img src="icons/csgscion.svg" alt="" width={16} height={16} />
          {t("scionManage")}
        </Button>
      </DialogTrigger>
      <DialogContent className={styles.dialog} scrollBody>
        <DialogHeader className={styles.header}>
          <DialogTitle>{t("scionManage")}</DialogTitle>
          <DialogCloseButton label={t("close")} disabled={busy} />
        </DialogHeader>
        <DialogBody className={styles.body}>
          <div className={styles.summary}>
            <div className={styles.subject}>
              <strong>{agentName}</strong>
              {publication && <StatusBadge>{t(agent ? "scionRegistered" : "scionUnregistered")}</StatusBadge>}
            </div>
            {agent && (
              <>
                <span>{agent.canonical_name}</span>
                <span>
                  {t("scionRemoteWorker")} · {t(publication?.running ? scionAgentStatus(agent) : "scionWorkerStopped")}
                </span>
              </>
            )}
          </div>
          {status.isPending && <p role="status">{t("loading")}</p>}
          {status.isError && (
            <InlineError>{t(scionErrors[apiErrorCode(status.error)] ?? "scionRegistryFailed")}</InlineError>
          )}
          {!supported && <InlineError>{t("scionUnsupported")}</InlineError>}
          {confirm ? (
            <p>{t("scionUnpublishConfirm")}</p>
          ) : (
            publication &&
            supported && (
              <>
                <Field label={t("scionNamespace")} required>
                  <TextInput
                    value={settings.namespace}
                    disabled={busy || !!agent}
                    onChange={(event) => update({ namespace: event.target.value })}
                  />
                </Field>
                <p>{t("scionNamespaceHint")}</p>
                <Field label={t("scionScope")}>
                  <Select
                    value={settings.repo_scope_mode}
                    disabled={busy}
                    onValueChange={(value) =>
                      update({ repo_scope_mode: value as ScionSettings["repo_scope_mode"], repos: [] })
                    }
                    options={[
                      { value: "selected_repos", label: t("scionScopeSelected") },
                      { value: "namespace_all", label: t("scionScopeAll") },
                      { value: "no_repo", label: t("scionScopeNone") },
                    ]}
                  />
                </Field>
                {selected && (
                  <>
                    <Combobox
                      value=""
                      triggerProps={{ "aria-label": t("scionRepo") }}
                      placeholder={t("scionChoose")}
                      searchPlaceholder={t("scionSearch")}
                      emptyLabel={t("scionNoRepos")}
                      loading={repositories.isFetching}
                      disabled={busy || settings.repos.length >= 32}
                      options={(repositories.data?.repos ?? [])
                        .filter((repo) => !settings.repos.includes(repo))
                        .map((repo) => ({ label: repo, value: repo }))}
                      onValueChange={(repo) => update({ repos: [...settings.repos, repo] })}
                    />
                    {repositories.isError && <InlineError>{t("scionRepositoryLoadFailed")}</InlineError>}
                    <div className="flex flex-wrap gap-2">
                      {settings.repos.map((repo) => (
                        <Button
                          key={repo}
                          size="sm"
                          disabled={busy}
                          aria-label={t("remove") + " " + repo}
                          onClick={() => update({ repos: settings.repos.filter((item) => item !== repo) })}
                        >
                          {repo} ×
                        </Button>
                      ))}
                    </div>
                    <p>{t("scionScopeHint")}</p>
                  </>
                )}
                <p>{t("scionPublishHint")}</p>
                {agent && <p>{t("scionIntakeHint")}</p>}
              </>
            )
          )}
          {mutation.isError && (
            <InlineError>{t(scionErrors[apiErrorCode(mutation.error)] ?? "scionRegistryFailed")}</InlineError>
          )}
        </DialogBody>
        <DialogFooter className={styles.footer}>
          {confirm ? (
            <>
              <Button disabled={busy} onClick={() => setConfirm(false)}>
                {t("cancel")}
              </Button>
              <Button variant="danger" loading={busy} onClick={() => mutation.mutate("disconnect")}>
                {t("scionUnpublish")}
              </Button>
            </>
          ) : (
            <>
              {agent && (
                <Button variant="outlineDanger" disabled={busy} onClick={() => setConfirm(true)}>
                  {t("scionUnpublish")}
                </Button>
              )}
              {agent && (
                <Button disabled={busy} onClick={() => mutation.mutate({ enabled: !publication?.running })}>
                  {t(publication?.running ? "scionWorkerStop" : "scionWorkerStart")}
                </Button>
              )}
              {status.isError && <Button onClick={() => void status.refetch()}>{t("retry")}</Button>}
              {publication && supported && (
                <Button
                  variant="primary"
                  disabled={!canSave}
                  loading={busy}
                  onClick={() => mutation.mutate({ ...settings, namespace: settings.namespace.trim() })}
                >
                  {t(agent ? "save" : "scionPublish")}
                </Button>
              )}
            </>
          )}
        </DialogFooter>
      </DialogContent>
    </DialogRoot>
  );
}
