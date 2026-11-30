import agentListStyles from "./AgentList.module.css";
import { SHOW_AGENT_LIFECYCLE_ACTIONS } from "@/shared/constants/agents";
import {
  agentProfileConfig,
  canStartAgent,
  agentAvailabilityStatusLabel,
  agentGatewayUnavailableLabel,
  agentRuntimeStatusDetailLabel,
  isAgentGatewayDegraded,
  isAgentAvailable,
  agentModelID,
  formatProviderLabel,
  isAgentIncomplete,
  isAgentLifecycleRunning,
  isAgentRestartNeeded,
  isAgentUpgradeNeeded,
  isNotificationBotAgent,
} from "@/models/agents";
import { AgentIcon, PlayIcon, StopIcon, TrashIcon, WrenchIcon } from "@/components/business/Icons";
import { IconButton, StatusBadge, InlineError, Button, Tooltip } from "@/components/ui";
import { AgentAvatarContent } from "@/components/business/AgentAvatar";
import { avatarFallbackText } from "@/shared/avatar";
import { providerNameForProviderID } from "@/models/modelProviders";
import type { AgentLike } from "@/models/agents";
import type { IMConversation, TranslateFn } from "@/models/conversations";

type VoidOrPromise = void | Promise<void>;
type AgentActionHandler = (item: AgentLike) => VoidOrPromise;

export type AgentSectionProps = {
  activeRoom?: IMConversation | null;
  busyKey?: string;
  error?: string;
  manager?: AgentLike | null;
  onCreate: () => VoidOrPromise;
  onDelete: AgentActionHandler;
  onEdit: AgentActionHandler;
  onInvite: AgentActionHandler;
  onRecreate: AgentActionHandler;
  onStart: AgentActionHandler;
  onStop: AgentActionHandler;
  onUpgrade?: AgentActionHandler;
  t: TranslateFn;
  title: string;
  workers?: AgentLike[];
};

export function AgentSection({
  title,
  manager,
  workers = [],
  t,
  activeRoom = null,
  busyKey = "",
  error = "",
  onCreate,
  onEdit,
  onStart,
  onStop,
  onRecreate,
  onUpgrade,
  onDelete,
  onInvite,
}: AgentSectionProps) {
  const items = [manager, ...workers].filter((item): item is AgentLike => Boolean(item));
  return (
    <section className={`agent-section ${agentListStyles["agent-section"]}`}>
      <div className={`agent-section-head ${agentListStyles["agent-section-head"]}`}>
        <div>
          <div className={`section-label ${agentListStyles["section-label"]}`}>
            {title} {items.length}
          </div>
        </div>
        <Tooltip content={t("createAgent")}>
          <Button
            className={`agent-add-button ${agentListStyles["agent-add-button"]}`}
            aria-label={t("createAgent")}
            onClick={onCreate}
          >
            <span aria-hidden="true">
              <AgentIcon />
            </span>
          </Button>
        </Tooltip>
      </div>
      <div className={`agent-list ${agentListStyles["agent-list"]}`}>
        {items.length ? (
          items.map((item) => (
            <AgentRow
              key={item.id}
              item={item}
              t={t}
              activeRoom={activeRoom}
              busyKey={busyKey}
              onEdit={onEdit}
              onStart={onStart}
              onStop={onStop}
              onRecreate={onRecreate}
              onUpgrade={onUpgrade}
              onDelete={onDelete}
              onInvite={onInvite}
            />
          ))
        ) : (
          <div className="agent-empty px-2.5 py-2 text-[13px] text-[var(--muted)]">{t("noAgents")}</div>
        )}
      </div>
      {error ? (
        <InlineError className="agent-error whitespace-pre-wrap break-words text-xs" role="alert">
          {error}
        </InlineError>
      ) : null}
    </section>
  );
}

export type AgentRowProps = {
  activeRoom?: IMConversation | null;
  busyKey?: string;
  item: AgentLike;
  onDelete: AgentActionHandler;
  onEdit: AgentActionHandler;
  onInvite: AgentActionHandler;
  onRecreate: AgentActionHandler;
  onStart: AgentActionHandler;
  onStop: AgentActionHandler;
  onUpgrade?: AgentActionHandler;
  t: TranslateFn;
};

export function AgentRow({
  item,
  t,
  activeRoom = null,
  busyKey = "",
  onEdit,
  onStart,
  onStop,
  onRecreate,
  onUpgrade,
  onDelete,
  onInvite,
}: AgentRowProps) {
  const isManager = item.role === "manager" || item.id === "u-manager";
  const isNotification = isNotificationBotAgent(item);
  const running = isAgentAvailable(item);
  const lifecycleRunning = isAgentLifecycleRunning(item);
  const gatewayDegraded = isAgentGatewayDegraded(item);
  const statusLabel = agentAvailabilityStatusLabel(item, t);
  const runtimeStatusDetail = agentRuntimeStatusDetailLabel(item, t);
  const incomplete = isAgentIncomplete(item);
  const restartNeeded = isAgentRestartNeeded(item);
  const upgradeNeeded = isAgentUpgradeNeeded(item);
  const profile = agentProfileConfig(item);
  const provider = item.provider || profile?.provider || providerNameForProviderID(profile?.model_provider_id || "");
  const busyPrefix = `${item.id}:`;
  return (
    <div
      className={`agent-row ${agentListStyles["agent-row"]} ${isManager ? "manager" : ""} ${incomplete ? "incomplete" : ""}`.trim()}
    >
      <div className={`agent-avatar ${agentListStyles["agent-avatar"]}`} aria-hidden="true">
        <AgentAvatarContent avatar={item.avatar} fallback={avatarFallbackText(item.avatar, item.name, item.id)} />
      </div>
      <div className={`agent-row-main ${agentListStyles["agent-row-main"]}`}>
        <div className={`agent-row-top ${agentListStyles["agent-row-top"]}`}>
          <span className={`agent-name ${agentListStyles["agent-name"]} truncate`}>
            {item.display_name || item.name}
          </span>
          <span className={`agent-row-statuses ${agentListStyles["agent-row-statuses"]}`}>
            <span className={`agent-status ${agentListStyles["agent-status"]} ${running ? "running" : ""}`}>
              {statusLabel}
            </span>
            {runtimeStatusDetail ? (
              <span className={`agent-runtime-status-detail ${agentListStyles["agent-runtime-status-detail"]}`}>
                {runtimeStatusDetail}
              </span>
            ) : null}
          </span>
        </div>
        <div className={`agent-meta ${agentListStyles["agent-meta"]} truncate`}>
          {formatProviderLabel(provider)} · {agentModelID(item)}
        </div>
        <div className={`agent-badges ${agentListStyles["agent-badges"]}`}>
          {isManager ? (
            <StatusBadge kind="compact" tone="neutral">
              {t("managerRoleBadge")}
            </StatusBadge>
          ) : null}
          <StatusBadge
            kind="compact"
            tone={incomplete ? "warning" : "positive"}
            className={`${incomplete ? "warn" : "ready"}`}
          >
            {incomplete ? t("profileIncompleteBadge") : t("profileCompleteBadge")}
          </StatusBadge>
          {gatewayDegraded ? (
            <StatusBadge kind="compact" tone="warning" className={"warn"}>
              {agentGatewayUnavailableLabel(item, t)}
            </StatusBadge>
          ) : null}
          {upgradeNeeded ? (
            <StatusBadge kind="compact" tone="warning" className={"warn"}>
              {t("profileUpgradeRequired")}
            </StatusBadge>
          ) : null}
          {restartNeeded ? (
            <StatusBadge kind="compact" tone="warning" className={"warn"}>
              {t("profileRestartRequired")}
            </StatusBadge>
          ) : null}
        </div>
      </div>
      <div className={`agent-actions ${agentListStyles["agent-actions"]}`}>
        <Tooltip content={t("editProfile")}>
          <IconButton
            icon={<WrenchIcon />}
            iconSize={16}
            size="sm"
            markClassName="icon-button-mark"
            className={agentListStyles["agent-action"]}
            label={t("editProfile")}
            onClick={() => onEdit(item)}
          />
        </Tooltip>
        {SHOW_AGENT_LIFECYCLE_ACTIONS || canStartAgent(item) ? (
          <>
            <Tooltip content={lifecycleRunning ? t("agentStop") : t("agentStart")}>
              <span>
                <IconButton
                  icon={lifecycleRunning ? <StopIcon /> : <PlayIcon />}
                  iconSize={16}
                  size="sm"
                  markClassName="icon-button-mark"
                  className={agentListStyles["agent-action"]}
                  label={lifecycleRunning ? t("agentStop") : t("agentStart")}
                  disabled={busyKey.startsWith(busyPrefix) || incomplete}
                  onClick={() => (lifecycleRunning ? onStop(item) : onStart(item))}
                />
              </span>
            </Tooltip>
          </>
        ) : null}
        {!isNotification ? (
          <>
            {onUpgrade && upgradeNeeded ? (
              <Button
                className={`agent-action-text ${agentListStyles["agent-action-text"]}`}
                disabled={busyKey.startsWith(busyPrefix) || incomplete}
                onClick={() => onUpgrade(item)}
              >
                {t("agentUpgrade")}
              </Button>
            ) : null}
            <Button
              variant="outlineDanger"
              className={`agent-action-text ${agentListStyles["agent-action-text"]} danger`}
              disabled={busyKey.startsWith(busyPrefix) || incomplete}
              onClick={() => onRecreate(item)}
            >
              {t("agentRecreate")}
            </Button>
          </>
        ) : null}
        {SHOW_AGENT_LIFECYCLE_ACTIONS && activeRoom && !isManager ? (
          <Button
            className={`agent-action-text ${agentListStyles["agent-action-text"]}`}
            disabled={busyKey.startsWith(busyPrefix)}
            onClick={() => onInvite(item)}
          >
            {t("inviteToRoom")}
          </Button>
        ) : null}
        {!isManager ? (
          <Tooltip content={t("agentDelete")}>
            <span>
              <IconButton
                icon={<TrashIcon />}
                iconSize={16}
                size="sm"
                markClassName="icon-button-mark"
                variant="outlineDanger"
                className={agentListStyles["agent-action"]}
                label={t("agentDelete")}
                disabled={busyKey.startsWith(busyPrefix)}
                onClick={() => onDelete(item)}
              />
            </span>
          </Tooltip>
        ) : null}
      </div>
    </div>
  );
}
