import { useLayoutEffect, useMemo, useRef, useState } from "react";
import { ChevronDown, Search, Users } from "lucide-react";
import type { CreateTeamPayload } from "@/api/tasks";
import { AgentAvatarContent } from "@/components/business/AgentAvatar";
import { RoomAvatar } from "@/components/business/RoomAvatar";
import { PopoverContent, PopoverRoot, PopoverTrigger, TextInput } from "@/components/ui";
import {
  agentProfileConfig,
  agentRoleLabel,
  isManagerAgent,
  resolveAgentAvatarSource,
  type AgentLike,
} from "@/models/agents";
import type { CloudAgent } from "@/models/cloudAgents";
import { resolveUserByLocalIdentity, type TranslateFn, type UsersById } from "@/models/conversations";
import { resolveTeamAvatarMembers, teamMemberIDs, type WorkspaceTeam } from "@/models/tasks";
import { classNames } from "@/shared/lib/classNames";
import { squadMembers, type TaskTarget } from "../../taskTarget";
import { SquadPicker } from "./SquadPicker";
import { TargetList, type TargetFilter } from "./TargetList";
import styles from "./TargetPicker.module.css";

export type LocalAgent = { id: string; name: string; avatar?: string | null; agent: AgentLike };

export type TargetPickerProps = {
  agents: readonly AgentLike[];
  cloudAgents?: readonly CloudAgent[];
  teams: readonly WorkspaceTeam[];
  currentUserID?: string;
  usersById?: UsersById | null;
  value: TaskTarget;
  locked?: boolean;
  repository?: string;
  openSquadRequest?: number;
  t: TranslateFn;
  onChange: (next: TaskTarget, savedTeam?: WorkspaceTeam) => void;
  onCreateWithManager: (kind: "agent" | "team") => boolean;
  onCreateTeam: (payload: CreateTeamPayload) => Promise<WorkspaceTeam | undefined>;
  teamActionBusy: boolean;
};

export function TargetPicker({
  agents,
  cloudAgents = [],
  teams,
  usersById,
  currentUserID = "",
  value,
  locked = false,
  repository,
  openSquadRequest = 0,
  t,
  onChange,
  onCreateWithManager,
  onCreateTeam,
  teamActionBusy,
}: TargetPickerProps) {
  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState("");
  const [filter, setFilter] = useState<TargetFilter>("all");
  const [mode, setMode] = useState<"targets" | "squad" | "name">("targets");
  const searchRef = useRef<HTMLInputElement>(null);
  const focusComposerOnClose = useRef(false);
  const lastRequest = useRef(openSquadRequest);
  useLayoutEffect(() => {
    if (lastRequest.current !== openSquadRequest && !locked) {
      lastRequest.current = openSquadRequest;
      setOpen(true);
      setMode("squad");
    }
  }, [openSquadRequest, locked]);

  useLayoutEffect(() => {
    if (mode !== "name") searchRef.current?.focus();
  }, [mode]);

  const local = useMemo<LocalAgent[]>(
    () =>
      agents.flatMap((agent) => {
        if (!agent.id) return [];
        const name = agent.display_name || agent.name || agent.id;
        return [
          {
            id: agent.id,
            name,
            avatar: resolveAgentAvatarSource(agent, usersById) || agent.avatar,
            agent,
          },
        ];
      }),
    [agents, usersById],
  );
  const manager = local.find((item) => isManagerAgent(item.agent));
  const selectedAgent = value.kind === "agent" ? local.find((item) => item.id === value.id) : undefined;
  const selectedCloud = value.kind === "cloud" ? cloudAgents.find((item) => item.id === value.id) : undefined;
  const selectedTeam = value.kind === "team" ? teams.find((item) => item.id === value.id) : undefined;
  const squadIDs = value.kind === "squad" ? squadMembers(value, manager?.id) : [];
  const squadLeader = value.kind === "squad" ? (value.leader ?? manager?.id) : selectedTeam?.lead_agent_id;
  const self = usersById && currentUserID ? resolveUserByLocalIdentity(currentUserID, usersById) : undefined;
  const soloMembers = [
    { id: currentUserID || "self", name: self?.name || "", avatar: self?.avatar, accent_hex: self?.accent_hex },
    ...(manager ? [manager] : []),
  ];
  const soloName = t("iaStartRoomSolo", { name: manager?.name || t("managerRoleBadge") });
  const triggerName =
    value.kind === "solo"
      ? soloName
      : value.kind === "squad"
        ? t("iaSquadChip", { count: squadIDs.length })
        : selectedCloud?.name || selectedAgent?.name || selectedTeam?.title;
  const triggerLabel = !triggerName
    ? t(local.length ? "taskEntryMissingTarget" : "iaTargetEmptyAll")
    : value.kind === "squad" || value.kind === "solo"
      ? triggerName
      : t(selectedTeam ? "iaTargetTeamChip" : "iaTargetAgentChip", { name: triggerName });

  function close() {
    setOpen(false);
    setQuery("");
    setFilter("all");
    setMode("targets");
  }

  function pick(next: TaskTarget, savedTeam?: WorkspaceTeam) {
    onChange(next, savedTeam);
    close();
  }

  function switchView(view: "targets" | "squad") {
    setQuery("");
    setMode(view);
  }

  const needle = query.trim().toLocaleLowerCase();
  const matches = (...fields: unknown[]) =>
    !needle || fields.some((field) => typeof field === "string" && field.toLocaleLowerCase().includes(needle));
  const visibleAgents = !needle
    ? local
    : local.filter(({ agent, name }) =>
        matches(
          name,
          agent.name,
          agent.description,
          agent.agent_profile?.description,
          agentProfileConfig(agent)?.description,
          agent.role,
          agentRoleLabel(agent, t),
        ),
      );
  const searchField = (
    <div className={styles.searchField}>
      <Search aria-hidden="true" size={14} strokeWidth={2} />
      <TextInput
        variant="plain"
        ref={searchRef}
        aria-label={t("iaTargetSearch")}
        className={styles.searchInput}
        placeholder={t("iaTargetSearch")}
        type="text"
        value={query}
        onChange={(event) => setQuery(event.currentTarget.value)}
      />
    </div>
  );

  return (
    <PopoverRoot
      open={open}
      onOpenChange={(next) => {
        if (!next) close();
        else if (!locked) setOpen(true);
      }}
    >
      <PopoverTrigger asChild>
        <button
          type="button"
          data-csg-control="button"
          aria-haspopup="dialog"
          aria-expanded={open}
          aria-label={`${t("iaTargetLabel")}：${triggerName || triggerLabel}`}
          className={styles.trigger}
          disabled={locked}
          title={locked ? t("iaTargetLocked") : t("iaTargetChange")}
        >
          <span className={classNames("iaAvatarFrame", styles.triggerAvatar)} aria-hidden="true">
            {value.kind === "solo" || value.kind === "squad" ? (
              <RoomAvatar
                members={
                  value.kind === "solo"
                    ? soloMembers
                    : [...local, ...cloudAgents]
                        .filter((item) => squadIDs.includes(item.id))
                        .sort((a, b) => Number(b.id === squadLeader) - Number(a.id === squadLeader))
                }
                showCountBadge={false}
                size={22}
              />
            ) : selectedTeam ? (
              <RoomAvatar
                members={resolveTeamAvatarMembers(selectedTeam, agents, usersById)}
                showCountBadge={false}
                size={22}
              />
            ) : triggerName ? (
              <AgentAvatarContent
                avatar={selectedCloud?.avatar ?? selectedAgent?.avatar}
                fallback={triggerName.slice(0, 1)}
              />
            ) : (
              <Users size={15} />
            )}
          </span>
          <span className={styles.triggerLabel}>{triggerLabel}</span>
          {selectedCloud ? (
            <span className={styles.rowBadge}>{selectedCloud.scion ? "Scion" : t("agentPlazaCloud")}</span>
          ) : null}
          <ChevronDown aria-hidden="true" className={styles.triggerChevron} size={14} strokeWidth={2.2} />
        </button>
      </PopoverTrigger>
      <PopoverContent
        align="start"
        className={styles.popover}
        data-mode={mode}
        side="bottom"
        aria-label={t(mode === "targets" ? "iaTargetLabel" : "iaSquadEntry")}
        onCloseAutoFocus={(event) => {
          if (focusComposerOnClose.current) event.preventDefault();
          focusComposerOnClose.current = false;
        }}
        onOpenAutoFocus={(event) => {
          event.preventDefault();
          searchRef.current?.focus();
        }}
        onEscapeKeyDown={(event) => {
          if (mode === "name") {
            event.preventDefault();
            if (!teamActionBusy) setMode("squad");
          }
        }}
      >
        {mode !== "targets" && manager ? (
          <SquadPicker
            key={manager.id}
            agents={local}
            visibleAgents={visibleAgents}
            initialMembers={
              value.kind === "squad"
                ? squadIDs
                : selectedTeam
                  ? teamMemberIDs(selectedTeam)
                  : selectedCloud?.scion?.favorite
                    ? [manager.id, selectedCloud.id]
                    : [manager.id]
            }
            initialLeader={squadLeader || manager.id}
            repository={repository}
            query={query}
            onBack={() => switchView("targets")}
            naming={mode === "name"}
            onNamingChange={(next) => setMode(next ? "name" : "squad")}
            onChange={pick}
            onCreateTeam={onCreateTeam}
            teamActionBusy={teamActionBusy}
            t={t}
          >
            {searchField}
          </SquadPicker>
        ) : (
          <>
            {searchField}
            <TargetList
              key={needle}
              agents={agents}
              visibleAgents={visibleAgents}
              cloudAgents={cloudAgents.filter((item) =>
                matches(item.name, item.description, item.owner, item.publisher, item.creatorName),
              )}
              teams={manager ? teams.filter((team) => matches(team.title, team.description)) : []}
              usersById={usersById}
              currentUserID={currentUserID}
              value={value}
              query={needle}
              filter={filter}
              onFilter={setFilter}
              soloName={soloName}
              soloMembers={soloMembers}
              showShortcuts={!!manager && !needle}
              onSquad={() => switchView("squad")}
              onClose={close}
              onChange={pick}
              onCreate={(kind) => {
                focusComposerOnClose.current = onCreateWithManager(kind);
                close();
              }}
              t={t}
            />
          </>
        )}
      </PopoverContent>
    </PopoverRoot>
  );
}
