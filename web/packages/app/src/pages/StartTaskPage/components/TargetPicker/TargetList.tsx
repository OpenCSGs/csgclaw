import { useState, type ReactNode } from "react";
import { useHref, useLinkClickHandler } from "react-router-dom";
import { Check, ChevronDown, ChevronRight, Plus, Sparkles, Users } from "lucide-react";
import { Button, LinkButton, SegmentedControl } from "@/components/ui";
import { AgentAvatarContent } from "@/components/business/AgentAvatar";
import { EntityPinRow } from "@/components/business/EntityPinRow";
import { RoomAvatar, type RoomAvatarMember } from "@/components/business/RoomAvatar";
import { entityPinKey, partitionPinned, usePinnedEntities } from "@/hooks/workspace/usePinnedEntities";
import { agentRoleLabel } from "@/models/agents";
import { scionAgentStatus, scionChatDisabledReason } from "@/models/scion";
import { agentPlazaSearch, pathForPane, WorkspacePaneTypes } from "@/models/routing";
import { resolveTeamAvatarMembers, teamMemberIDs } from "@/models/tasks";
import { classNames } from "@/shared/lib/classNames";
import type { LocalAgent, TargetPickerProps } from "./TargetPicker";
import styles from "./TargetPicker.module.css";

type Kind = "agent" | "cloud" | "team";
export type TargetFilter = "all" | Kind;

type Props = Pick<
  TargetPickerProps,
  "agents" | "teams" | "usersById" | "currentUserID" | "value" | "onChange" | "t"
> & {
  visibleAgents: LocalAgent[];
  cloudAgents: NonNullable<TargetPickerProps["cloudAgents"]>;
  query: string;
  filter: TargetFilter;
  onFilter: (filter: TargetFilter) => void;
  soloName: string;
  soloMembers: RoomAvatarMember[];
  showShortcuts: boolean;
  onSquad: () => void;
  onClose: () => void;
  onCreate: (kind: "agent" | "team") => void;
};

type Row = {
  kind: Kind;
  id: string;
  name: string;
  icon: ReactNode;
  badge: ReactNode;
  hint?: string;
  disabled?: boolean;
};

export function TargetList({
  agents,
  visibleAgents,
  cloudAgents,
  teams,
  usersById,
  currentUserID,
  value,
  query,
  filter,
  onFilter,
  soloName,
  soloMembers,
  showShortcuts,
  onSquad,
  onClose,
  onChange,
  onCreate,
  t,
}: Props) {
  const pins = usePinnedEntities(currentUserID ?? "");
  const plaza = { pathname: pathForPane({ type: WorkspacePaneTypes.agent }), search: agentPlazaSearch() };
  const plazaHref = useHref(plaza);
  const openPlaza = useLinkClickHandler<HTMLAnchorElement>(plaza);
  const [pinnedExpanded, setPinnedExpanded] = useState(true);
  const membersLabel = (count: number) => (count === 1 ? t("iaTargetOneMember") : t("iaTargetTeamMembers", { count }));
  const rows: Row[] = [
    ...visibleAgents.map(
      ({ id, name, agent, avatar }): Row => ({
        kind: "agent",
        id,
        name,
        icon: <AgentAvatarContent avatar={avatar} fallback={name.slice(0, 1)} />,
        badge: agentRoleLabel(agent, t),
      }),
    ),
    ...cloudAgents.map(
      (item): Row => ({
        kind: "cloud",
        id: item.id,
        name: item.name,
        disabled: item.scion ? scionAgentStatus(item.scion) !== "scionAvailable" : item.status !== "online",
        hint: item.scion
          ? t(scionChatDisabledReason(item.scion) || "scionAvailable")
          : item.status !== "online"
            ? t("cloudChatOffline")
            : item.description,
        icon: <AgentAvatarContent avatar={item.avatar} fallback={item.name.slice(0, 1)} />,
        badge: (
          <>
            <span className={styles.statusDot} data-online={item.status === "online"} aria-hidden="true" />
            {item.scion && "Scion · "}
            {t(
              item.scion
                ? scionAgentStatus(item.scion)
                : item.status === "online"
                  ? "agentPlazaOnline"
                  : "agentPlazaOffline",
            )}
          </>
        ),
      }),
    ),
    ...teams.map(
      (team): Row => ({
        kind: "team",
        id: team.id,
        name: team.title,
        icon: (
          <RoomAvatar members={resolveTeamAvatarMembers(team, agents, usersById)} showCountBadge={false} size={24} />
        ),
        badge: membersLabel(teamMemberIDs(team).length),
      }),
    ),
  ];
  const groups = [
    {
      value: "agent",
      label: t("iaTargetGroupAgents"),
      count: visibleAgents.length + cloudAgents.filter((agent) => agent.scion).length,
    },
    { value: "cloud", label: t("agentPlazaCloud"), count: cloudAgents.length },
    { value: "team", label: t("iaTargetGroupTeams"), count: teams.length },
  ] as const;
  const options = [{ value: "all" as const, label: t("iaTargetFilterAll"), count: rows.length }, ...groups];
  const { pinned, rest } = partitionPinned(
    rows.filter(
      (row) =>
        filter === "all" ||
        row.kind === filter ||
        (filter === "agent" && row.kind === "cloud" && row.id.startsWith("scion_remote:")),
    ),
    pins.order,
  );
  const extras = showShortcuts && (filter === "all" || filter === "team");
  const showPlaza = !query && (filter === "cloud" || (filter === "all" && showShortcuts));

  function renderRow(row: Row, isPinned: boolean) {
    const active = value.kind === row.kind && value.id === row.id;
    return (
      <EntityPinRow
        as="li"
        key={entityPinKey(row)}
        name={row.name}
        pinned={isPinned}
        t={t}
        onToggle={() => {
          if (!isPinned) setPinnedExpanded(true);
          pins.toggle(row);
        }}
      >
        <button
          type="button"
          data-csg-control="button"
          disabled={row.disabled}
          title={row.hint || row.name}
          aria-current={active || undefined}
          className={styles.row}
          onClick={() => onChange({ kind: row.kind, id: row.id })}
        >
          {active ? <Check aria-hidden="true" className={styles.rowCheck} size={15} strokeWidth={2.4} /> : null}
          <span className={classNames("iaAvatarFrame", styles.rowIcon)} aria-hidden="true">
            {row.icon}
          </span>
          <span className={styles.rowName}>{row.name}</span> <span className={styles.rowBadge}>{row.badge}</span>
        </button>
      </EntityPinRow>
    );
  }
  return (
    <>
      <SegmentedControl<TargetFilter>
        label={t("iaTargetFilterLabel")}
        variant="underline"
        size="sm"
        className={styles.tabs}
        value={filter}
        onChange={onFilter}
        options={options.map(({ value, label, count }) => ({
          value,
          label: (
            <>
              {label} <span className={styles.tabCount}>{count}</span>
            </>
          ),
        }))}
      />
      <div className={styles.list} key={filter}>
        {!pinned.length && !rest.length && !extras && !showPlaza ? (
          <p className={styles.empty}>{t(!rows.length && !query ? "iaTargetEmptyAll" : "iaTargetEmpty")}</p>
        ) : null}
        <ul className={styles.items}>
          {pinned.length ? (
            <>
              <li className={styles.groupLabel}>
                <Button
                  variant="linkGray"
                  size="sm"
                  className={styles.pinToggle}
                  aria-expanded={pinnedExpanded}
                  onClick={() => setPinnedExpanded(!pinnedExpanded)}
                >
                  {t("iaPinned")}
                  <ChevronDown aria-hidden="true" size={12} />
                </Button>
              </li>
              {pinnedExpanded ? pinned.map((row) => renderRow(row, true)) : null}
            </>
          ) : null}
          {groups.flatMap((group) => {
            const items = rest.filter((row) => row.kind === group.value);
            const shortcuts = extras && group.value === "team";
            const plazaEntry = showPlaza && group.value === "cloud";
            if (!items.length && !shortcuts && !plazaEntry) return [];
            return [
              filter === "all" ? (
                <li key={group.value} className={styles.groupLabel}>
                  {group.label}
                </li>
              ) : null,
              plazaEntry ? (
                <li key="cloud-plaza">
                  <LinkButton
                    href={plazaHref}
                    size="lg"
                    variant="secondaryColor"
                    className={styles.cloudPlazaEntry}
                    onClick={(event) => {
                      openPlaza(event);
                      onClose();
                    }}
                    title={t("agentPlazaTitle")}
                  >
                    <Sparkles size={15} aria-hidden="true" />
                    {t("iaTargetOpenCloudPlaza")}
                    <ChevronRight size={15} aria-hidden="true" />
                  </LinkButton>
                </li>
              ) : null,
              shortcuts ? (
                <li key="squad">
                  <button
                    type="button"
                    data-csg-control="button"
                    className={classNames(styles.row, styles.shortcut)}
                    aria-current={value.kind === "squad" || undefined}
                    onClick={onSquad}
                  >
                    {value.kind === "squad" ? <Check aria-hidden="true" className={styles.rowCheck} size={15} /> : null}
                    <span className={classNames(styles.rowIcon, styles.squadEntryIcon)} aria-hidden="true">
                      <Users size={14} />
                    </span>
                    <span className={styles.rowName}>{t("iaSquadEntry")}</span>
                  </button>
                </li>
              ) : null,
              shortcuts ? (
                <li key="solo">
                  <button
                    type="button"
                    data-csg-control="button"
                    className={classNames(styles.row, styles.shortcut)}
                    title={soloName}
                    aria-current={value.kind === "solo" || undefined}
                    onClick={() => onChange({ kind: "solo" })}
                  >
                    {value.kind === "solo" ? <Check aria-hidden="true" className={styles.rowCheck} size={15} /> : null}
                    <span className={classNames("iaAvatarFrame", styles.rowIcon)} aria-hidden="true">
                      <RoomAvatar members={soloMembers} showCountBadge={false} size={24} />
                    </span>
                    <span className={styles.rowName}>{soloName}</span>{" "}
                    <span className={styles.rowBadge}>{membersLabel(1)}</span>
                  </button>
                </li>
              ) : null,
              ...items.map((row) => renderRow(row, false)),
            ];
          })}
        </ul>
      </div>
      <div className={styles.footer}>
        {(["agent", "team"] as const).map((kind) => (
          <Button
            key={kind}
            variant="tertiaryColor"
            size="sm"
            className={styles.footerButton}
            onClick={() => onCreate(kind)}
          >
            <Plus aria-hidden="true" size={15} strokeWidth={1.9} />
            {t(kind === "agent" ? "iaTargetCreateAgent" : "iaTargetCreateTeam")}
          </Button>
        ))}
      </div>
    </>
  );
}
