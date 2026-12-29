import { useState } from "react";
import { useNavigate } from "react-router-dom";
import { pathForNewCloudTask } from "@/models/routing";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Plus, MoreHorizontal } from "lucide-react";
import { AgentProfileHeader } from "@/components/business/AgentDetails";
import { EntityAvatar, EntityField, EntityPane } from "@/components/business/EntityDetail";
import { IntroductionCard, IntroductionMarkdown } from "@/components/business/IntroductionCard";
import { apiErrorCode } from "@/api/client";
import { setScionFavorite, type ScionRegistryAgent } from "@/api/scionRegistry";
import { AgentAvatarContent } from "@/components/business/AgentAvatar";
import {
  Button,
  DialogBody,
  DialogCloseButton,
  DialogContent,
  DialogHeader,
  DialogRoot,
  DialogTitle,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuRoot,
  DropdownMenuTrigger,
  InlineError,
  StatusBadge,
  StatusDot,
} from "@/components/ui";
import type { TranslateFn } from "@/models/conversations";
import { scionAgentAvatar, scionAgentName, scionAgentStatus, scionCloudAgent } from "@/models/scion";
import gridStyles from "../AgentDiscoveryGrid.module.css";
import styles from "./AgentPlaza.module.css";

function ScionFavorite({ agent, t, onRemove }: { agent: ScionRegistryAgent; t: TranslateFn; onRemove?: () => void }) {
  const client = useQueryClient();
  const navigate = useNavigate();
  const openAgent = () =>
    navigate({ pathname: "/agents", search: "?" + new URLSearchParams({ scion: agent.agent_id }) });
  const mutation = useMutation({
    mutationFn: () => setScionFavorite(agent.agent_id, !agent.favorite),
    onSuccess: async () => {
      await client.invalidateQueries({ queryKey: ["scion-agents"] });
      if (agent.favorite) onRemove?.();
      else openAgent();
    },
  });
  return (
    <>
      {mutation.isError && <InlineError>{t("scionRegistryFailed")}</InlineError>}
      {onRemove ? (
        <DropdownMenuRoot>
          <DropdownMenuTrigger asChild>
            <Button size="md" variant="secondaryGray" disabled={mutation.isPending}>
              <MoreHorizontal size={18} aria-hidden="true" />
              {t("agentMoreActions")}
            </Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent aria-label={t("agentMoreActions")}>
            <DropdownMenuItem onSelect={() => mutation.mutate()}>{t("scionFavoriteRemove")}</DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenuRoot>
      ) : (
        <Button
          size="sm"
          variant={agent.favorite ? "secondaryGray" : "primary"}
          loading={mutation.isPending}
          onClick={agent.favorite ? openAgent : () => mutation.mutate()}
        >
          {!agent.favorite && <Plus size={14} aria-hidden="true" />}
          {t(agent.favorite ? "agentPlazaOpen" : "scionInstall")}
        </Button>
      )}
    </>
  );
}

export function ScionProfile({
  agent,
  avatar,
  t,
  onRemove,
}: {
  agent: ScionRegistryAgent;
  avatar?: string;
  t: TranslateFn;
  onRemove?: () => void;
}) {
  const navigate = useNavigate();
  const scope = agent.repo_scope_policy;
  const skills = agent.version_detail.skills ?? [];
  const name = scionAgentName(agent);
  const status = scionAgentStatus(agent);
  const available = status === "scionAvailable";
  return (
    <EntityPane className="agent-detail-pane">
      <div className="agent-profile-fixed-header">
        <AgentProfileHeader
          avatar={
            <EntityAvatar>
              <AgentAvatarContent
                avatar={avatar || scionAgentAvatar(agent.agent_id, agent.avatar)}
                fallback={name.slice(0, 1)}
              />
            </EntityAvatar>
          }
          title={
            <>
              <h1 className={styles.profileTitle} title={name}>
                {name}
              </h1>
              <StatusDot online={available} className={styles.availabilityDot} />
              <StatusBadge tone={available ? "positive" : "neutral"} className={styles.badge}>
                {t(status)}
              </StatusBadge>
              <StatusBadge kind="tag" tone="primary" className={styles.badge}>
                Scion
              </StatusBadge>
            </>
          }
          description={null}
          actions={
            <>
              {agent.favorite && (
                <Button
                  size="md"
                  variant="primary"
                  disabled={!available}
                  onClick={() => navigate(pathForNewCloudTask(scionCloudAgent(agent).id))}
                >
                  {t("taskEntryNew")}
                </Button>
              )}
              <ScionFavorite agent={agent} t={t} onRemove={onRemove} />
            </>
          }
        />
        <div className="agent-profile-section-nav">
          <h2 className={`agent-profile-section-tab active ${styles.profileLabel}`}>{t("agentProfileTab")}</h2>
        </div>
      </div>
      <div className="agent-profile-scroll-region">
        <div className="profile-editor-shell agent-page-editor">
          {agent.description?.trim() && (
            <IntroductionCard title={t("agentIntroduction")}>
              <IntroductionMarkdown
                text={agent.description}
                toggleLabels={{ expand: t("introductionExpand"), collapse: t("introductionCollapse") }}
              />
            </IntroductionCard>
          )}
          <div className={styles.scionFields}>
            <EntityField label={t("scionPublisher")}>
              <strong>{agent.created_by}</strong>
            </EntityField>
            <EntityField label={t("scionAvailableSlots")}>
              <strong>{agent.capacity.schedulable_slots}</strong>
            </EntityField>
            <EntityField label={t("scionRemoteRepository")}>
              {scope.mode === "selected_repos" && scope.repos?.length ? (
                <ul className={styles.scionValues}>
                  {scope.repos.map(({ repo }) => (
                    <li key={repo}>
                      <strong>{repo}</strong>
                    </li>
                  ))}
                </ul>
              ) : (
                <strong>
                  {t(
                    scope.mode === "namespace_all"
                      ? "scionScopeAll"
                      : scope.mode === "no_repo"
                        ? "scionScopeNone"
                        : "scionScopeSelected",
                  )}
                </strong>
              )}
            </EntityField>
            <EntityField label={t("scionRegistrationName")}>
              <strong>{agent.canonical_name}</strong>
            </EntityField>
            {skills.length > 0 && (
              <EntityField className={styles.scionSkills} label={t("scionRemoteSkills")}>
                <ul className={styles.scionValues}>
                  {skills.map((skill) => (
                    <li key={skill.id}>
                      <strong>{skill.name || skill.id}</strong>
                    </li>
                  ))}
                </ul>
              </EntityField>
            )}
          </div>
        </div>
      </div>
    </EntityPane>
  );
}

export function ScionPlaza({
  agents,
  t,
  error,
  retry,
}: {
  agents: ScionRegistryAgent[];
  t: TranslateFn;
  error: unknown;
  retry: () => void;
}) {
  const [preview, setPreview] = useState("");
  const selected = agents.find((a) => a.agent_id === preview);
  if (error)
    return (
      <div className="flex items-center gap-2">
        <InlineError>
          {t(apiErrorCode(error) === "scion_account_required" ? "scionLoginHint" : "scionRegistryFailed")}
        </InlineError>
        <Button size="sm" onClick={retry}>
          {t("retry")}
        </Button>
      </div>
    );
  if (!agents.length) return null;
  return (
    <section className={styles.section} aria-label={t("scionRemote")}>
      <h2>
        {t("scionRemote")}
        <StatusBadge kind="tag">{agents.length}</StatusBadge>
      </h2>
      <div className={gridStyles.grid}>
        {agents.map((agent) => {
          const name = scionAgentName(agent);
          const status = scionAgentStatus(agent);
          const scope = agent.repo_scope_policy;
          return (
            <article key={agent.agent_id} className={styles.card}>
              <header>
                <span className={styles.avatar}>
                  <AgentAvatarContent
                    avatar={scionAgentAvatar(agent.agent_id, agent.avatar)}
                    fallback={name.slice(0, 1)}
                  />
                </span>
                <div className={styles.identity}>
                  <h2>
                    <button
                      type="button"
                      className={styles.cardPreview}
                      aria-haspopup="dialog"
                      onClick={() => setPreview(agent.agent_id)}
                    >
                      <span className={styles.cardTitle}>{name}</span>
                    </button>
                  </h2>
                  <span className={styles.cardTitle} title={agent.namespace}>
                    {agent.created_by} · {agent.namespace}
                  </span>
                </div>
                <StatusBadge tone={status === "scionAvailable" ? "positive" : "neutral"}>{t(status)}</StatusBadge>
              </header>
              <div className={styles.tags}>
                <StatusBadge kind="tag">CSGScion</StatusBadge>
                {agent.local_id && <StatusBadge kind="tag">CSGClaw</StatusBadge>}
                <StatusBadge kind="tag">
                  {scope.mode === "selected_repos"
                    ? t("scionRemoteRepoCount", { count: scope.repos?.length ?? 0 })
                    : t(scope.mode === "namespace_all" ? "scionScopeAll" : "scionScopeNone")}
                </StatusBadge>
                <StatusBadge kind="tag">{t("scionSlots", { count: agent.capacity.schedulable_slots })}</StatusBadge>
              </div>
              <p className={styles.description}>
                <span className={styles.descriptionPreview}>{agent.description}</span>
              </p>
              <footer>
                <Button size="sm" onClick={() => setPreview(agent.agent_id)}>
                  {t("scionRemoteDetails")}
                </Button>
                <ScionFavorite agent={agent} t={t} />
              </footer>
            </article>
          );
        })}
      </div>
      <DialogRoot
        open={!!selected}
        onOpenChange={(open) => {
          if (!open) setPreview("");
        }}
      >
        <DialogContent scrollBody>
          <DialogHeader>
            <DialogTitle>{t("scionRemoteProfile")}</DialogTitle>
            <DialogCloseButton label={t("close")} />
          </DialogHeader>
          <DialogBody className={styles.previewBody}>{selected && <ScionProfile agent={selected} t={t} />}</DialogBody>
        </DialogContent>
      </DialogRoot>
    </section>
  );
}
