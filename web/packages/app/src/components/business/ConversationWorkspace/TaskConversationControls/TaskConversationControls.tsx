import { conversationCompacting } from "@/models/contextCompaction";
import { useNavigate } from "react-router-dom";
import { pathForNewCloudTask } from "@/models/routing";
import { hasPendingCloudTask } from "@/models/cloudTasks";
import type { TaskConfiguration } from "@/models/taskConfiguration";
import { useOptionalWorkspaceControllerContext } from "@/hooks/workspace";
import { usePersonalDrive } from "@/hooks/workspace/usePersonalDrive";
import { SquarePen } from "lucide-react";
import { Button, Tooltip } from "@/components/ui";
import type { ConversationWorkingParticipant } from "@/components/business/ConversationPane";
import { resolveAgentChannelUserID, type AgentLike } from "@/models/agents";
import {
  isEventMessage,
  isOnDemandConversation,
  isToolCallMessage,
  usesUnreadNotifications,
  type IMConversation,
  type TranslateFn,
} from "@/models/conversations";
import styles from "./TaskConversationControls.module.css";
import { ConversationContextUsage } from "./ConversationContextUsage";
import { TaskConfigurationToolbar } from "@/components/business/TaskConfigurationToolbar";

export function TaskConversationControls({
  conversation,
  participants,
  agents,
  t,
  onNewTask,
  cloudSendDisabled = false,
  onCompactingChange,
  onCompactionAccepted,
}: {
  conversation: IMConversation;
  participants: ConversationWorkingParticipant[];
  agents: AgentLike[];
  t: TranslateFn;
  onNewTask?: (agentID?: string, configuration?: TaskConfiguration) => void;
  cloudSendDisabled?: boolean;
  onCompactingChange?: (busy: boolean) => void;
  onCompactionAccepted?: () => void;
}) {
  const controller = useOptionalWorkspaceControllerContext();
  const entry = controller?.taskEntry;
  const personalDrive = usePersonalDrive(
    conversation.configuration?.drive_id ? controller?.sidebarProps?.authStatus : undefined,
  );
  const agent = agents.find((item) => conversation.members.includes(resolveAgentChannelUserID(item)));
  const hasChatMessages = conversation.messages.some(
    (message) => !isEventMessage(message) && !isToolCallMessage(message),
  );
  const unreadRoom = usesUnreadNotifications(conversation);
  const cloudPending = hasPendingCloudTask(conversation);
  return (
    <div className={styles.controls} data-composer-controls="">
      {!conversation.cloud_agent || conversation.cloud_agent.provider === "scion" ? (
        <div className={styles.configuration}>
          <TaskConfigurationToolbar
            key={conversation.id}
            t={t}
            agent={agent}
            showModel={Boolean(agent && conversation.is_direct)}
            repository={conversation.scion_repository || conversation.cloud_agent?.repository}
            showDirectory={Boolean(
              conversation.scion_repository ||
              conversation.cloud_agent?.provider === "scion" ||
              conversation.is_direct ||
              ((isOnDemandConversation(conversation) || unreadRoom) && conversation.configuration?.workspace_dir),
            )}
            configuration={conversation.configuration}
            personalDrive={conversation.configuration?.drive_id ? personalDrive : undefined}
            directoryLocked
            disabled={
              conversationCompacting(conversation) ||
              entry?.isWorking(conversation.id) ||
              entry?.busyID === conversation.id
            }
            onChange={entry ? (value) => entry.patch(conversation.id, { configuration: value }) : undefined}
          />
          {unreadRoom && conversation.autonomous_state?.paused ? (
            <span role="status" className="shrink-0 whitespace-nowrap text-sm text-[var(--muted)]">
              {t("autonomousPaused")}
            </span>
          ) : null}
        </div>
      ) : null}
      <ConversationContextUsage
        key={`usage:${conversation.id}`}
        onCompactingChange={onCompactingChange}
        onCompactionAccepted={onCompactionAccepted}
        conversation={conversation}
        participants={participants}
        agents={agents}
        t={t}
      />
      {conversation.cloud_agent && hasChatMessages ? (
        <NewCloudTaskButton
          agentID={
            conversation.cloud_agent.provider === "scion"
              ? "scion_remote:" + conversation.cloud_agent.agent_id
              : conversation.cloud_agent.agent_id
          }
          disabled={cloudPending || cloudSendDisabled}
          t={t}
        />
      ) : null}
      {onNewTask && !conversation.cloud_agent && !unreadRoom && hasChatMessages ? (
        <NewTaskButton
          label={t("taskEntryNew")}
          onClick={() =>
            conversation.is_direct ? onNewTask(agent?.id || undefined, conversation.configuration) : onNewTask()
          }
        />
      ) : null}
    </div>
  );
}

function NewCloudTaskButton({ agentID, disabled, t }: { agentID: string; disabled: boolean; t: TranslateFn }) {
  const navigate = useNavigate();
  return (
    <NewTaskButton
      label={t("taskEntryNew")}
      disabled={disabled}
      onClick={() => navigate(pathForNewCloudTask(agentID))}
    />
  );
}

function NewTaskButton({ label, disabled, onClick }: { label: string; disabled?: boolean; onClick: () => void }) {
  return (
    <Tooltip content={label} contentProps={{ side: "top" }}>
      <Button
        aria-label={label}
        className={styles.newTask}
        variant="tertiaryGray"
        size="sm"
        disabled={disabled}
        onClick={onClick}
      >
        <SquarePen size={16} aria-hidden="true" />
        <span className={styles.label}>{label}</span>
      </Button>
    </Tooltip>
  );
}
