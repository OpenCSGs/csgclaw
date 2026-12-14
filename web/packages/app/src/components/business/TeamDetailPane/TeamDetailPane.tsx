import { PanelEmptyState } from "@/components/business/PanelEmptyState";
import { EntityField, EntityAvatar, EntityPane } from "@/components/business/EntityDetail";
import { useEffect, useRef, useState } from "react";
import type { ReactNode } from "react";
import { AgentAvatarContent, RoomAvatar } from "@/components/business";
import { Edit3, ListChecks, MessageSquarePlus, Trash2, UserPlus, Users } from "lucide-react";
import { TaskSubtaskIndicator } from "@/components/business";
import { AgentDetailSidePanel, AgentProfileHeader } from "@/components/business/AgentDetails";
import {
  StatusBadge,
  StatusDot,
  InlineError,
  TextArea,
  Button,
  DialogBody,
  DialogCloseButton,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogRoot,
  DialogTitle,
} from "@/components/ui";
import { isAgentRunning, resolveAgentAvatarSource } from "@/models/agents";
import type { AgentLike } from "@/models/agents";
import { localIdentitiesMatch } from "@/models/conversations";
import type { IMUser, TranslateFn, UsersById } from "@/models/conversations";
import {
  displayTeam,
  formatTaskUpdatedAt,
  resolveTeamAvatarMembers,
  resolveTaskSidebarPhase,
  rootTasks,
  taskChildren,
  teamMemberIDs,
  teamStatusLabel,
} from "@/models/tasks";
import type { WorkspaceTask, WorkspaceTeam } from "@/models/tasks";
import { avatarFallbackText } from "@/shared/avatar";
import { classNames } from "@/shared/lib/classNames";
import styles from "./TeamDetailPane.module.css";
import { TeamGuideEditor } from "./TeamGuideEditor";

import type { AgentDetailSidePanelProps } from "@/hooks/workspace/types";

type UsersLookup = UsersById | Record<string, IMUser | undefined>;
type ActiveTeamTab = "members" | "records" | "guide";

export type TeamDetailPaneProps = {
  activeTab?: ActiveTeamTab;
  agents?: AgentLike[];
  onDeleteTeam?: (team: WorkspaceTeam) => void | Promise<boolean>;
  onStartCollaboration?: (team: WorkspaceTeam) => void;
  onManageMembers?: (team: WorkspaceTeam) => void;
  onUpdateGuide?: (team: WorkspaceTeam, guide: string) => Promise<boolean>;
  onUpdateDescription?: (team: WorkspaceTeam, description: string) => Promise<boolean>;
  agentDetailPanelProps?: AgentDetailSidePanelProps | null;
  onOpenAgentDetail?: (agent: AgentLike, trigger: HTMLElement) => void;
  onSelectTask?: (taskID: string) => void;
  onSelectTab?: (tab: ActiveTeamTab) => void;
  teamActionBusy?: boolean;
  teamActionError?: string;
  tasks?: WorkspaceTask[];
  team?: WorkspaceTeam | null;
  teamsLoading?: boolean;
  t?: TranslateFn;
  usersById?: UsersLookup;
};

export function TeamDetailPane({
  activeTab: selectedTab,
  t = (key) => key,
  team = null,
  teamsLoading = false,
  agents = [],
  usersById = new Map<string, IMUser>(),
  tasks = [],
  teamActionBusy = false,
  teamActionError = "",
  onStartCollaboration,
  onDeleteTeam = () => {},
  onManageMembers = () => {},
  onUpdateDescription,
  onUpdateGuide,
  agentDetailPanelProps,
  onOpenAgentDetail,
  onSelectTask = () => {},
  onSelectTab,
}: TeamDetailPaneProps) {
  const [localTab, setLocalTab] = useState<ActiveTeamTab>("members");
  const activeTab = selectedTab ?? localTab;
  const setActiveTab = onSelectTab ?? setLocalTab;
  const [guideDraft, setGuideDraft] = useState("");
  const guideTeamRef = useRef(team?.id);
  useEffect(() => {
    guideTeamRef.current = team?.id;
    setGuideDraft(team?.collaboration_guide ?? "");
  }, [team?.id, team?.collaboration_guide]);
  const [deleteDialogOpen, setDeleteDialogOpen] = useState(false);
  const [editingDescription, setEditingDescription] = useState(false);
  const [descriptionDraft, setDescriptionDraft] = useState("");
  const descriptionRef = useRef<HTMLTextAreaElement>(null);
  const cancelDescriptionRef = useRef(false);

  useEffect(() => {
    setEditingDescription(false);
    setDescriptionDraft(team?.description ?? "");
  }, [team?.id, team?.description]);
  useEffect(() => {
    if (editingDescription) descriptionRef.current?.focus();
  }, [editingDescription]);

  async function handleDeleteTeam(): Promise<void> {
    if (!team) {
      return;
    }
    const deleted = await onDeleteTeam(team);
    if (deleted !== false) {
      setDeleteDialogOpen(false);
    }
  }

  async function handleSaveGuide(guide: string): Promise<boolean> {
    if (!team || !onUpdateGuide) return false;
    const saved = await onUpdateGuide(team, guide);
    if (saved && guideTeamRef.current === team.id) {
      setGuideDraft((current) => (current === guide ? guide.trim() : current));
    }
    return saved;
  }

  if (!team) {
    return (
      <EntityPane className={classNames("team-detail-pane", styles.teamDetailPane)}>
        <PanelEmptyState
          title={teamsLoading ? t("teamsLoading") : t("teamDetailMissing")}
          description={t("teamDetailMissingHint")}
        />
      </EntityPane>
    );
  }

  const memberIDs = teamMemberIDs(team);
  const members = memberIDs.map((memberID) => memberDisplay(memberID, agents, usersById, team.lead_agent_id));
  const avatarMembers = resolveTeamAvatarMembers(team, agents, usersById instanceof Map ? usersById : null);
  const parentTasks = rootTasks(tasks);
  const locale = document.documentElement.lang || "en";

  return (
    <EntityPane className={classNames("team-detail-pane", styles.teamDetailPane)}>
      {agentDetailPanelProps ? <AgentDetailSidePanel {...agentDetailPanelProps} /> : null}
      <AgentProfileHeader
        containerClassName={styles.contentWidth}
        actionsLabel={t("teamPanelManage")}
        avatar={
          <EntityAvatar className={styles.teamDetailAvatar}>
            <RoomAvatar ariaLabel={displayTeam(team)} count={memberIDs.length} members={avatarMembers} size={48} />
          </EntityAvatar>
        }
        title={
          <>
            <h1 title={displayTeam(team)}>{displayTeam(team)}</h1>
            <StatusBadge tone="positive" className={"online"}>
              {teamStatusLabel(team.status, t)}
            </StatusBadge>
          </>
        }
        description={
          onUpdateDescription ? (
            editingDescription ? (
              <TextArea
                ref={descriptionRef}
                className={styles.descriptionInput}
                aria-label={t("teamDescriptionLabel")}
                placeholder={t("teamDescriptionPlaceholder")}
                value={descriptionDraft}
                onChange={(event) => setDescriptionDraft(event.currentTarget.value)}
                onBlur={() => {
                  setEditingDescription(false);
                  if (cancelDescriptionRef.current) {
                    cancelDescriptionRef.current = false;
                    return;
                  }
                  const next = descriptionDraft.trim();
                  if (next !== (team.description ?? "")) {
                    void onUpdateDescription(team, next).then((saved) => {
                      if (!saved) setDescriptionDraft(team.description ?? "");
                    });
                  }
                }}
                onKeyDown={(event) => {
                  if (event.key === "Escape") {
                    event.preventDefault();
                    event.stopPropagation();
                    cancelDescriptionRef.current = true;
                    setDescriptionDraft(team.description ?? "");
                    event.currentTarget.blur();
                  }
                }}
              />
            ) : (
              <button
                type="button"
                className={styles.descriptionDisplay}
                aria-label={t("editDescription")}
                title={descriptionDraft || t("teamDescriptionLabel")}
                disabled={teamActionBusy}
                onClick={() => setEditingDescription(true)}
              >
                <span className="entity-description-display-copy">{descriptionDraft || t("teamDescriptionLabel")}</span>
                <Edit3 size={16} aria-hidden="true" />
              </button>
            )
          ) : team.description?.trim() ? (
            <p className="entity-description-display-copy" title={team.description}>
              {team.description}
            </p>
          ) : null
        }
        actions={
          <>
            {onStartCollaboration ? (
              <Button variant="primary" size="md" disabled={teamActionBusy} onClick={() => onStartCollaboration(team)}>
                <MessageSquarePlus size={16} aria-hidden="true" />
                {t("teamStartCollaboration")}
              </Button>
            ) : null}
            <Button variant="secondaryGray" size="md" disabled={teamActionBusy} onClick={() => onManageMembers(team)}>
              <UserPlus size={16} aria-hidden="true" />
              {t("teamEdit")}
            </Button>
            <Button
              variant="outlineDanger"
              size="md"
              disabled={teamActionBusy}
              onClick={() => setDeleteDialogOpen(true)}
            >
              <Trash2 size={16} aria-hidden="true" />
              {t("teamDelete")}
            </Button>
          </>
        }
      />

      <DialogRoot
        open={deleteDialogOpen}
        onOpenChange={(open) => {
          if (!teamActionBusy) {
            setDeleteDialogOpen(open);
          }
        }}
      >
        <DialogContent>
          <DialogHeader>
            <div>
              <DialogTitle>{t("teamDelete")}</DialogTitle>
              <DialogDescription>{t("teamDeleteConfirm", { title: displayTeam(team) })}</DialogDescription>
            </div>
            <DialogCloseButton label={t("close")} size="sm" variant="tertiaryGray" disabled={teamActionBusy} />
          </DialogHeader>
          {teamActionError ? (
            <DialogBody>
              <InlineError role="alert">{teamActionError}</InlineError>
            </DialogBody>
          ) : null}
          <DialogFooter>
            <Button
              variant="secondaryGray"
              size="md"
              disabled={teamActionBusy}
              onClick={() => setDeleteDialogOpen(false)}
            >
              {t("cancel")}
            </Button>
            <Button
              variant="danger"
              size="md"
              loading={teamActionBusy}
              loadingLabel={t("teamSaving")}
              onClick={() => void handleDeleteTeam()}
            >
              {t("teamDelete")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </DialogRoot>

      {teamActionError ? (
        <InlineError className={classNames(styles.contentWidth, styles.teamDetailActionError)} role="alert">
          {teamActionError}
        </InlineError>
      ) : null}

      <div className={classNames(styles.contentWidth, styles.teamDetailLayout)}>
        <aside className={classNames(styles.panelSurface, styles.teamDetailSummary)}>
          <div className={styles.teamProfileBlock}>
            <div className={styles.teamProfileIcon}>
              <RoomAvatar ariaLabel={displayTeam(team)} count={memberIDs.length} members={avatarMembers} size={76} />
            </div>
            <div>
              <h2>{displayTeam(team)}</h2>
              <p>{team.id}</p>
            </div>
          </div>
          <div className={styles.teamDetailFields}>
            <DetailField label={t("teamLeadLabel")} value={memberName(team.lead_agent_id, agents, usersById)} />
            <DetailField label={t("teamMembersLabel")} value={String(members.length)} />
            <DetailField label={t("teamCreatedLabel")} value={formatTaskUpdatedAt(team.created_at, locale)} />
            <DetailField label={t("teamUpdatedLabel")} value={formatTaskUpdatedAt(team.updated_at, locale)} />
          </div>
        </aside>

        <div className={classNames(styles.panelSurface, styles.teamDetailMain)}>
          <div className={styles.teamDetailTabs} role="tablist" aria-label={t("teamDetailTabsLabel")}>
            <button
              type="button"
              className={activeTab === "members" ? styles.active : ""}
              role="tab"
              id="team-detail-tab-members"
              aria-controls="team-detail-panel-members"
              aria-selected={activeTab === "members"}
              onClick={() => setActiveTab("members")}
            >
              <Users size={15} aria-hidden="true" />
              {t("teamMembersTab")}
            </button>
            <button
              type="button"
              role="tab"
              id="team-detail-tab-guide"
              aria-controls="team-detail-panel-guide"
              className={activeTab === "guide" ? styles.active : ""}
              aria-selected={activeTab === "guide"}
              onClick={() => setActiveTab("guide")}
            >
              {t("teamGuideTab")}
            </button>
            <button
              type="button"
              className={activeTab === "records" ? styles.active : ""}
              role="tab"
              id="team-detail-tab-records"
              aria-controls="team-detail-panel-records"
              aria-selected={activeTab === "records"}
              onClick={() => setActiveTab("records")}
            >
              <ListChecks size={15} aria-hidden="true" />
              {t("teamRecordsTab")}
            </button>
          </div>
          <div className={styles.teamDetailPanels}>
            {activeTab === "guide" ? (
              <TeamGuideEditor
                key={team.id}
                value={guideDraft}
                savedValue={team.collaboration_guide ?? ""}
                members={members.map((member) => ({
                  id: member.id,
                  name: member.name,
                  avatar: member.avatar,
                  role: member.agent?.role || "",
                }))}
                saving={teamActionBusy}
                onChange={setGuideDraft}
                onSave={onUpdateGuide ? handleSaveGuide : undefined}
                t={t}
              />
            ) : null}
            {activeTab === "members" ? (
              <section
                className={classNames(styles.panelSurface, styles.teamDetailPanel)}
                role="tabpanel"
                id="team-detail-panel-members"
                aria-labelledby="team-detail-tab-members"
              >
                <div className={styles.teamDetailPanelHead}>
                  <div>
                    <h2>{t("teamMembersTab")}</h2>
                    <p>{t("teamMembersCount", { count: members.length })}</p>
                  </div>
                </div>
                <div className={classNames(styles.itemList, styles.teamMemberList)}>
                  {members.length ? (
                    members.map((member) => {
                      const memberAgent = member.agent;
                      return memberAgent && onOpenAgentDetail ? (
                        <button
                          key={member.id}
                          type="button"
                          className={classNames(styles.listRow, styles.teamMemberRow)}
                          onClick={(event) => onOpenAgentDetail(memberAgent, event.currentTarget)}
                        >
                          <MemberRowContent member={member} t={t} />
                        </button>
                      ) : (
                        <div
                          key={member.id}
                          className={classNames(styles.listRow, styles.teamMemberRow, styles.teamMemberStatic)}
                        >
                          <MemberRowContent member={member} t={t} />
                        </div>
                      );
                    })
                  ) : (
                    <div className="workspace-empty px-2.5 py-2 text-[13px] text-[var(--muted)]">
                      {t("teamNoMembers")}
                    </div>
                  )}
                </div>
              </section>
            ) : null}

            {activeTab === "records" ? (
              <section
                className={classNames(styles.panelSurface, styles.teamDetailPanel)}
                role="tabpanel"
                id="team-detail-panel-records"
                aria-labelledby="team-detail-tab-records"
              >
                <div className={styles.teamDetailPanelHead}>
                  <div>
                    <h2>{t("teamRecordsTab")}</h2>
                    <p>{t("teamTaskRecordsCount", { count: parentTasks.length })}</p>
                  </div>
                </div>
                <div className={classNames(styles.itemList, styles.teamTaskList)}>
                  {parentTasks.length ? (
                    parentTasks.map((task) => {
                      const children = taskChildren(tasks, task.id);
                      const phase = resolveTaskSidebarPhase(task, children);
                      return (
                        <button
                          key={task.id}
                          type="button"
                          className={classNames(styles.listRow, styles.teamTaskRow)}
                          onClick={() => onSelectTask?.(task.id)}
                        >
                          <span
                            className={classNames(
                              "task-sidebar-status",
                              `task-sidebar-status-${task.status}`,
                              styles.teamTaskStatus,
                            )}
                            aria-hidden="true"
                          />
                          <span className={classNames(styles.rowMain, styles.teamTaskMain)}>
                            <span className={styles.teamTaskTitleLine}>
                              <strong>{task.title}</strong>
                              <TaskSubtaskIndicator subtasks={children} phase={phase} t={t} compact />
                            </span>
                            <span>{task.id}</span>
                          </span>
                        </button>
                      );
                    })
                  ) : (
                    <div className="workspace-empty px-2.5 py-2 text-[13px] text-[var(--muted)]">
                      {t("teamNoTasks")}
                    </div>
                  )}
                </div>
              </section>
            ) : null}
          </div>
        </div>
      </div>
    </EntityPane>
  );
}

type DetailFieldProps = {
  label: string;
  value: ReactNode;
};

function DetailField({ label, value }: DetailFieldProps) {
  return (
    <EntityField
      className={styles.teamDetailField}
      label={label}
      labelClassName={classNames(styles.fieldText, styles.teamDetailLabel)}
    >
      <span className={classNames(styles.fieldText, styles.teamDetailValue)}>{value}</span>
    </EntityField>
  );
}

type TeamMemberDisplay = {
  agent: AgentLike | null;
  avatar: string;
  id: string;
  initials: string;
  leader: boolean;
  name: string;
  running: boolean;
};

function MemberRowContent({ member, t }: { member: TeamMemberDisplay; t: TranslateFn }) {
  return (
    <>
      <span className={classNames(styles.teamMemberAvatar, member.agent && styles.agent)}>
        {member.agent ? (
          <AgentAvatarContent
            avatar={member.avatar}
            fallback={avatarFallbackText(member.avatar, member.agent.name, member.agent.id)}
          />
        ) : (
          member.initials
        )}
      </span>
      <span className={classNames(styles.rowMain, styles.teamMemberMain)}>
        <span className={styles.teamMemberTitleLine}>
          <strong>{member.name}</strong>
          {member.leader ? (
            <StatusBadge kind="tag" tone="warning" className={"warn"}>
              {t("teamLeadBadge")}
            </StatusBadge>
          ) : null}
          {member.agent ? <StatusDot online={member.running} /> : null}
        </span>
        <span>{member.agent ? t("teamMemberAgent") : t("teamMemberHuman")}</span>
      </span>
    </>
  );
}

function memberDisplay(
  memberID: string,
  agents: readonly AgentLike[],
  usersById: UsersLookup,
  leadAgentID: string,
): TeamMemberDisplay {
  const agent = agents.find((item) => localIdentitiesMatch(item.id, memberID)) ?? null;
  const user = lookupUser(usersById, memberID);
  const name = agent?.name || user?.name || memberID;
  const usersMap = usersById instanceof Map ? usersById : null;
  return {
    id: memberID,
    agent,
    avatar: agent ? resolveAgentAvatarSource(agent, usersMap) || agent.avatar || "" : user?.avatar || "",
    initials: initialsForName(name),
    leader: localIdentitiesMatch(memberID, leadAgentID),
    name,
    running: agent ? isAgentRunning(agent) : false,
  };
}

function memberName(memberID: string, agents: readonly AgentLike[], usersById: UsersLookup): string {
  if (!memberID) {
    return "-";
  }
  return memberDisplay(memberID, agents, usersById, "").name;
}

function lookupUser(usersById: UsersLookup, memberID: string): IMUser | undefined {
  if (usersById instanceof Map) {
    return usersById.get(memberID);
  }
  return usersById[memberID];
}

function initialsForName(name: string): string {
  const parts = String(name || "")
    .trim()
    .split(/\s+/)
    .filter(Boolean);
  if (parts.length >= 2) {
    return `${parts[0][0] || ""}${parts[1][0] || ""}`.toUpperCase();
  }
  return (parts[0] || "?").slice(0, 2).toUpperCase();
}
