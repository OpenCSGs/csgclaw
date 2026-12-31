import { useNavigate } from "react-router-dom";
import { pathForNewCloudTask } from "@/models/routing";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Plus, MoreHorizontal } from "lucide-react";
import { AgentProfileHeader } from "@/components/business/AgentDetails";
import { EntityAvatar, EntityField, EntityPane } from "@/components/business/EntityDetail";
import { IntroductionCard, IntroductionMarkdown } from "@/components/business/IntroductionCard";
import { apiErrorCode } from "@/api/client";
import { useScionAgents } from "@/hooks/useScionAgents";
import type { ReactNode } from "react";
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
import styles from "./ScionProfile.module.css";

export function ScionFavorite({
  agent,
  t,
  onRemove,
  compact,
}: {
  agent: ScionRegistryAgent;
  t: TranslateFn;
  onRemove?: () => void;
  compact?: boolean;
}) {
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
      {mutation.isError && <InlineError role="alert">{t("scionRegistryFailed")}</InlineError>}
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
          {t(agent.favorite ? "agentPlazaOpen" : compact ? "agentPlazaAdd" : "scionInstall")}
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
  readOnly = false,
}: {
  agent: ScionRegistryAgent;
  avatar?: string;
  t: TranslateFn;
  onRemove?: () => void;
  readOnly?: boolean;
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
            readOnly ? null : (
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
            )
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

export function ScionProfileDialog({
  open,
  onClose,
  trigger,
  children,
  t,
}: {
  open: boolean;
  onClose: () => void;
  trigger?: HTMLElement;
  children: ReactNode;
  t: TranslateFn;
}) {
  return (
    <DialogRoot
      open={open}
      onOpenChange={(next) => {
        if (!next) onClose();
      }}
    >
      <DialogContent
        scrollBody
        onCloseAutoFocus={(event) => {
          if (trigger?.isConnected) {
            event.preventDefault();
            trigger.focus();
          }
        }}
      >
        <DialogHeader>
          <DialogTitle>{t("scionRemoteProfile")}</DialogTitle>
          <DialogCloseButton label={t("close")} />
        </DialogHeader>
        <DialogBody className={styles.previewBody}>{children}</DialogBody>
      </DialogContent>
    </DialogRoot>
  );
}

export function ScionMemberProfile({
  agentID,
  repository,
  trigger,
  onClose,
  t,
}: {
  agentID: string;
  repository?: string;
  trigger: HTMLElement;
  onClose: () => void;
  t: TranslateFn;
}) {
  const registry = useScionAgents(repository);
  const agent = registry.data?.agents.find((item) => item.agent_id === agentID);
  return (
    <ScionProfileDialog open onClose={onClose} trigger={trigger} t={t}>
      {registry.isPending ? (
        <div role="status">{t("loading")}</div>
      ) : registry.isError ? (
        <div className="flex items-center gap-2">
          <InlineError>
            {t(apiErrorCode(registry.error) === "scion_account_required" ? "scionLoginHint" : "scionRegistryFailed")}
          </InlineError>
          <Button size="sm" onClick={() => void registry.refetch()}>
            {t("retry")}
          </Button>
        </div>
      ) : agent ? (
        <ScionProfile agent={agent} t={t} readOnly />
      ) : (
        <InlineError>{t("scionProfileUnavailable")}</InlineError>
      )}
    </ScionProfileDialog>
  );
}
