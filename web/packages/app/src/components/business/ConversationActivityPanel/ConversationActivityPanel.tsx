import { ToolOutput } from "@/components/business/ToolOutput";
import {
  memo,
  useCallback,
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
  type CSSProperties,
  type PointerEvent as ReactPointerEvent,
  type ReactNode,
  type WheelEvent as ReactWheelEvent,
} from "react";
import {
  ArrowDownNarrowWide,
  ArrowUpNarrowWide,
  ChevronRight,
  Clock,
  Filter,
  RefreshCw,
  UserRound,
  X,
} from "lucide-react";
import { CollaborationActivityTurns } from "./CollaborationActivityTurns";
import { collaborationTurns } from "@/models/collaborationTurns";
import { usesCollaborationTranscript } from "@/models/collaborationTranscript";
import { errorMessage } from "@/api/client";
import { MessageContent } from "@/components/business/MessageContent";
import type { CitationSelectHandler } from "@/components/business/MessageContent/types";
import {
  Button,
  DropdownMenuCheckboxItem,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuRoot,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
  SegmentedControl,
  Tooltip,
} from "@/components/ui";
import type { AgentLike } from "@/models/agents";
import { formatProgressToolDuration, isExecutionToolKind, progressToolStatus } from "@/models/turnProgress";
import {
  isDirectConversation,
  resolveUserByLocalIdentity,
  roomType,
  RoomTypes,
  type IMConversation,
  type IMMessage,
  type LocaleCode,
  type TranslateFn,
  type UsersById,
  userIDForLocalIdentity,
  userDisplayName,
} from "@/models/conversations";
import { classNames } from "@/shared/lib/classNames";
import { CONVERSATION_ACTIVITY_PANEL_WIDTH_STORAGE_KEY } from "@/shared/storage/keys";
import {
  activityTargetMessages,
  conversationActivityAgents,
  conversationActivityDensitySegments,
  conversationActivityEntries,
  conversationActivityEntryDetails,
  conversationActivityEntrySummary,
  mergeConversationActivityMessages,
  type ConversationActivityAgent,
  type ConversationActivityEntry,
  type ConversationActivityTone,
} from "./conversationActivity";
import styles from "./ConversationActivityPanel.module.css";
import { ActivityHistoryContinuation, ActivityPagination } from "./ActivityPagination";
import { activityHistoryPageSize, useActivityHistory } from "./useActivityHistory";
import { useActivityPage } from "./useActivityPage";

type ConversationActivityPanelProps = {
  active?: boolean;
  embedded?: boolean;
  agents: readonly AgentLike[];
  conversation: IMConversation;
  initialEntryID?: string | null;
  actorSelection?: { agentID?: string; turnID?: string; requestID?: string; messageID?: string };
  locale: LocaleCode;
  onClose: () => void;
  onCitationSelect?: CitationSelectHandler;
  t: TranslateFn;
  usersById: UsersById;
};

type SortMode = "chronological" | "newest_first";

type FilterOption = {
  count: number;
  id: string;
  tone: ConversationActivityTone;
};

type ActivityActorOption = {
  filterID: string;
  hueIndex: number;
  kind: "agent" | "human";
  name: string;
};

const DEFAULT_PANEL_WIDTH = 640;
const MIN_PANEL_WIDTH = 180;
const MIN_CONVERSATION_WIDTH = 360;
const ACTOR_FILTER_DRAG_THRESHOLD = 4;

function readPanelWidth() {
  if (typeof window === "undefined") {
    return DEFAULT_PANEL_WIDTH;
  }
  try {
    const stored = Number(window.localStorage.getItem(CONVERSATION_ACTIVITY_PANEL_WIDTH_STORAGE_KEY));
    return Number.isFinite(stored) && stored > 0 ? Math.round(stored) : DEFAULT_PANEL_WIDTH;
  } catch {
    return DEFAULT_PANEL_WIDTH;
  }
}

function persistPanelWidth(width: number) {
  if (typeof window === "undefined") {
    return;
  }
  try {
    window.localStorage.setItem(CONVERSATION_ACTIVITY_PANEL_WIDTH_STORAGE_KEY, String(Math.round(width)));
  } catch {
    // Storage can be unavailable in strict privacy modes; resizing should still work.
  }
}

function ActivityPanel({
  active = true,
  embedded = false,
  agents,
  conversation,
  initialEntryID = null,
  actorSelection,
  locale,
  onClose,
  onCitationSelect,
  t,
  usersById,
}: ConversationActivityPanelProps) {
  const { turnID, requestID, messageID } = actorSelection ?? {};
  const target = useMemo(
    () =>
      messageID
        ? conversation.messages.filter((message) => message.id === messageID)
        : activityTargetMessages(conversation.messages, initialEntryID, turnID, requestID),
    [conversation.messages, initialEntryID, messageID, turnID, requestID],
  );
  const targetKey = JSON.stringify([...new Set([messageID, ...target.map((message) => message.id)].filter(Boolean))]);
  const inspected = useRef<readonly IMMessage[] | undefined>(undefined);
  const trackInspectedMessages = useCallback((messages: readonly IMMessage[] | undefined) => {
    inspected.current = messages;
  }, []);
  const history = useActivityHistory(conversation.id, active, targetKey, inspected);
  const { loading, refresh } = history;
  const earlier = history.before
    ? { cursor: history.before, load: history.loadOlder, loading: history.loadingOlder }
    : undefined;
  const loadError = history.error ? errorMessage(history.error, t("agentActivityLoadFailed")) : "";
  const messages = useMemo(() => {
    if (history.loaded) return history.messages;
    return mergeConversationActivityMessages(
      conversation.messages.slice(-activityHistoryPageSize),
      target,
      history.messages,
    );
  }, [history.loaded, history.messages, conversation.messages, target]);
  const [sortMode, setSortMode] = useState<SortMode>("newest_first");
  const [selectedTypes, setSelectedTypes] = useState<Set<string>>(() => new Set());
  const [selectedActorID, setSelectedActorID] = useState(
    actorSelection?.agentID ? `agent:${actorSelection.agentID}` : "all",
  );
  const [selectedEntryID, setSelectedEntryID] = useState<string | null>(initialEntryID);
  const [panelWidth, setPanelWidth] = useState(readPanelWidth);
  const [resizing, setResizing] = useState(false);
  const [draggingActorFilters, setDraggingActorFilters] = useState(false);
  const panelRef = useRef<HTMLElement | null>(null);
  const bodyRef = useRef<HTMLDivElement | null>(null);
  const rowRefs = useRef<Map<string, HTMLElement>>(new Map());
  const resizeRef = useRef({ pointerID: -1, startWidth: DEFAULT_PANEL_WIDTH, startX: 0 });
  const actorFilterDragRef = useRef({ dragged: false, pointerID: -1, startScrollLeft: 0, startX: 0 });
  const direct = isDirectConversation(conversation);
  const collaboration = usesCollaborationTranscript(conversation);
  const autonomous = collaboration && roomType(conversation) === RoomTypes.autonomous;
  const [showEvents, setShowEvents] = useState(false);
  const turnGroups = useMemo(
    () => (collaboration ? collaborationTurns(messages, history.sources) : null),
    [collaboration, messages, history.sources],
  );
  const showTurns = !showEvents && Boolean(turnGroups?.turns.length);
  useEffect(() => {
    if (actorSelection?.turnID || actorSelection?.requestID) setShowEvents(false);
  }, [actorSelection]);

  const { members } = conversation;
  const activityAgents = useMemo(() => conversationActivityAgents({ members }, agents), [agents, members]);
  const entries = useMemo(
    () =>
      showTurns
        ? []
        : conversationActivityEntries(messages, activityAgents, conversation.members, usersById, autonomous),
    [showTurns, activityAgents, conversation.members, messages, usersById, autonomous],
  );
  const activityActors = useMemo(
    () => conversationActivityActorOptions(activityAgents, entries, usersById, t),
    [activityAgents, entries, t, usersById],
  );
  const actorEntries = useMemo(
    () =>
      selectedActorID === "all"
        ? entries
        : entries.filter((entry) => activityActorFilterID(entry, usersById) === selectedActorID),
    [entries, selectedActorID, usersById],
  );
  const filterOptions = useMemo(() => activityFilterOptions(actorEntries), [actorEntries]);
  const filteredEntries = useMemo(
    () =>
      selectedTypes.size === 0 ? actorEntries : actorEntries.filter((entry) => selectedTypes.has(entry.eventType)),
    [actorEntries, selectedTypes],
  );
  const displayEntries = useMemo(
    () => (sortMode === "newest_first" ? [...filteredEntries].reverse() : filteredEntries),
    [filteredEntries, sortMode],
  );
  const summary = useMemo(() => activitySummary(entries, filteredEntries.length), [entries, filteredEntries.length]);
  const page = useActivityPage(
    displayEntries,
    JSON.stringify([conversation.id, selectedActorID, [...selectedTypes], sortMode, initialEntryID]),
    initialEntryID ? displayEntries.findIndex((entry) => entry.id === initialEntryID) : -1,
    sortMode === "chronological" ? (entry) => entry.id : undefined,
  );

  const scrollToEntry = useCallback((entryID: string) => {
    setSelectedEntryID(entryID);
    rowRefs.current.get(entryID)?.scrollIntoView({ behavior: "smooth", block: "center" });
  }, []);

  useEffect(() => {
    if (!initialEntryID) {
      return;
    }
    setSelectedEntryID(initialEntryID);
    const frame = window.requestAnimationFrame(() => {
      rowRefs.current.get(initialEntryID)?.scrollIntoView({ behavior: "smooth", block: "center" });
    });
    return () => window.cancelAnimationFrame(frame);
  }, [initialEntryID, page.index, history.loaded]);

  useEffect(() => {
    if (!actorSelection) return;
    setSelectedActorID(actorSelection?.agentID ? `agent:${actorSelection.agentID}` : "all");
    setSelectedTypes(new Set());
  }, [actorSelection]);

  const toggleType = useCallback((eventType: string) => {
    setSelectedTypes((current) => {
      const next = new Set(current);
      if (next.has(eventType)) {
        next.delete(eventType);
      } else {
        next.add(eventType);
      }
      return next;
    });
  }, []);

  const resizeBounds = useCallback(() => {
    const containerWidth = panelRef.current?.parentElement?.getBoundingClientRect().width || window.innerWidth;
    return {
      max: Math.max(MIN_PANEL_WIDTH, containerWidth - MIN_CONVERSATION_WIDTH),
      min: MIN_PANEL_WIDTH,
    };
  }, []);

  const clampPanelWidth = useCallback(
    (width: number) => {
      const bounds = resizeBounds();
      return Math.min(bounds.max, Math.max(bounds.min, width));
    },
    [resizeBounds],
  );

  useEffect(() => {
    setPanelWidth((current) => clampPanelWidth(current));
  }, [clampPanelWidth]);

  useEffect(() => {
    if (!resizing) {
      persistPanelWidth(panelWidth);
    }
  }, [panelWidth, resizing]);

  const handleResizeStart = useCallback(
    (event: ReactPointerEvent<HTMLDivElement>) => {
      resizeRef.current = { pointerID: event.pointerId, startWidth: panelWidth, startX: event.clientX };
      event.currentTarget.setPointerCapture(event.pointerId);
      setResizing(true);
    },
    [panelWidth],
  );

  const handleResizeMove = useCallback(
    (event: ReactPointerEvent<HTMLDivElement>) => {
      if (resizeRef.current.pointerID !== event.pointerId) {
        return;
      }
      setPanelWidth(clampPanelWidth(resizeRef.current.startWidth + resizeRef.current.startX - event.clientX));
    },
    [clampPanelWidth],
  );

  const handleResizeEnd = useCallback((event: ReactPointerEvent<HTMLDivElement>) => {
    if (resizeRef.current.pointerID !== event.pointerId) {
      return;
    }
    resizeRef.current.pointerID = -1;
    if (event.currentTarget.hasPointerCapture(event.pointerId)) {
      event.currentTarget.releasePointerCapture(event.pointerId);
    }
    setResizing(false);
  }, []);

  const handleActorFilterWheel = useCallback((event: ReactWheelEvent<HTMLDivElement>) => {
    const element = event.currentTarget;
    if (element.scrollWidth <= element.clientWidth || Math.abs(event.deltaX) >= Math.abs(event.deltaY)) {
      return;
    }
    event.preventDefault();
    element.scrollLeft += event.deltaY;
  }, []);

  const handleActorFilterDragStart = useCallback((event: ReactPointerEvent<HTMLDivElement>) => {
    if (event.button !== 0) {
      return;
    }
    actorFilterDragRef.current = {
      dragged: false,
      pointerID: event.pointerId,
      startScrollLeft: event.currentTarget.scrollLeft,
      startX: event.clientX,
    };
  }, []);

  const handleActorFilterDragMove = useCallback((event: ReactPointerEvent<HTMLDivElement>) => {
    const drag = actorFilterDragRef.current;
    if (drag.pointerID !== event.pointerId) {
      return;
    }
    const offset = event.clientX - drag.startX;
    if (!drag.dragged && Math.abs(offset) < ACTOR_FILTER_DRAG_THRESHOLD) {
      return;
    }
    if (!drag.dragged) {
      drag.dragged = true;
      event.currentTarget.setPointerCapture(event.pointerId);
      setDraggingActorFilters(true);
    }
    event.preventDefault();
    event.currentTarget.scrollLeft = drag.startScrollLeft - offset;
  }, []);

  const finishActorFilterDrag = useCallback((event: ReactPointerEvent<HTMLDivElement>, cancelled = false) => {
    const drag = actorFilterDragRef.current;
    if (drag.pointerID !== event.pointerId) {
      return;
    }
    drag.pointerID = -1;
    if (cancelled) {
      drag.dragged = false;
    }
    if (event.currentTarget.hasPointerCapture(event.pointerId)) {
      event.currentTarget.releasePointerCapture(event.pointerId);
    }
    setDraggingActorFilters(false);
  }, []);

  const panelStyle = {
    "--conversation-activity-panel-width": `${panelWidth}px`,
  } as CSSProperties;

  return (
    <aside
      ref={panelRef}
      className={classNames(
        "conversation-activity-panel",
        styles.panel,
        embedded && styles.embedded,
        showTurns && styles.turnMode,
        resizing && styles.resizing,
      )}
      aria-labelledby="conversation-activity-title"
      style={panelStyle}
    >
      {!embedded ? (
        <div
          className={styles.resizeHandle}
          role="separator"
          tabIndex={0}
          aria-label={t("conversationActivityResize")}
          aria-orientation="vertical"
          aria-valuenow={Math.round(panelWidth)}
          onKeyDown={(event) => {
            if (event.key !== "ArrowLeft" && event.key !== "ArrowRight") {
              return;
            }
            event.preventDefault();
            setPanelWidth((current) => clampPanelWidth(current + (event.key === "ArrowLeft" ? 24 : -24)));
          }}
          onPointerCancel={handleResizeEnd}
          onPointerDown={handleResizeStart}
          onPointerMove={handleResizeMove}
          onPointerUp={handleResizeEnd}
        />
      ) : null}

      <header className={classNames(styles.header, collaboration && styles.collaborationHeader)}>
        <div className={styles.titleGroup}>
          <h2 id="conversation-activity-title">{t("agentActivityTitle")}</h2>
          <p>
            {t(
              direct
                ? "conversationActivityCurrentConversation"
                : showTurns
                  ? "collaborationTurnSubtitle"
                  : "conversationActivityRoomTimeline",
              {
                name: conversation.title || conversation.id,
              },
            )}
          </p>
        </div>
        <div className={styles.headerActions}>
          {collaboration ? (
            <SegmentedControl
              size="sm"
              label={t("collaborationTurnView")}
              value={showTurns ? "turns" : "events"}
              onChange={(value) => setShowEvents(value === "events")}
              options={[
                { value: "turns", label: t("collaborationTurnViewTurns"), disabled: !turnGroups?.turns.length },
                { value: "events", label: t("collaborationTurnViewEvents") },
              ]}
            />
          ) : null}
          {(!embedded || !collaboration) && (
            <Button
              className={styles.closeButton}
              iconOnly
              size="sm"
              variant="tertiaryGray"
              aria-label={t("close")}
              title={t("close")}
              onClick={onClose}
            >
              <X aria-hidden="true" size={17} />
            </Button>
          )}
        </div>
      </header>

      {showTurns && turnGroups ? (
        <CollaborationActivityTurns
          turns={turnGroups.turns}
          autonomous={autonomous}
          unassignedCount={turnGroups.unassigned.length}
          agents={activityAgents}
          usersById={usersById}
          locale={locale}
          t={t}
          selection={actorSelection}
          initialEntryID={initialEntryID}
          loading={loading}
          loadError={loadError}
          active={active}
          onRefresh={refresh}
          onInspect={trackInspectedMessages}
          earlier={earlier}
          onShowEvents={() => setShowEvents(true)}
          onCitationSelect={onCitationSelect}
          renderEntry={(entry, expandAll, selected) => (
            <ActivityRow
              key={entry.id}
              direct
              autonomous={autonomous}
              entry={entry}
              locale={locale}
              selected={selected}
              expandAll={expandAll}
              showTime={false}
              includeToolInput
              t={t}
              usersById={usersById}
              onCitationSelect={onCitationSelect}
              rowRef={() => undefined}
            />
          )}
        />
      ) : (
        <>
          <div className={styles.toolbar}>
            <div className={styles.toolbarTop}>
              <div className={styles.summary} aria-label={t("agentActivitySummaryLabel")}>
                {summary.duration ? (
                  <MetaChip className={styles.durationMeta} icon={<Clock aria-hidden="true" size={14} />}>
                    {summary.duration}
                  </MetaChip>
                ) : null}
                <MetaChip>{t("agentActivityToolCallsCount", { count: summary.toolCount })}</MetaChip>
                <MetaChip className={styles.eventCountMeta}>
                  {selectedTypes.size || selectedActorID !== "all"
                    ? t("agentActivityFilteredEventsCount", { shown: summary.filteredCount, total: summary.eventCount })
                    : t("agentActivityEventsCount", { count: summary.eventCount })}
                </MetaChip>
              </div>
              <div className={styles.controls}>
                <SegmentedControl
                  className={styles.sortControl}
                  label={t("agentActivitySortLabel")}
                  size="sm"
                  value={sortMode}
                  onChange={setSortMode}
                  options={[
                    {
                      value: "chronological",
                      accessibleName: t("agentActivityChronological"),
                      label: (
                        <>
                          <ArrowDownNarrowWide aria-hidden="true" size={14} />
                          <span className={styles.sortLabel}>{t("agentActivityChronological")}</span>
                        </>
                      ),
                    },
                    {
                      value: "newest_first",
                      accessibleName: t("agentActivityNewestFirst"),
                      label: (
                        <>
                          <ArrowUpNarrowWide aria-hidden="true" size={14} />
                          <span className={styles.sortLabel}>{t("agentActivityNewestFirst")}</span>
                        </>
                      ),
                    },
                  ]}
                />
                <ActivityFilterMenu
                  autonomous={autonomous}
                  options={filterOptions}
                  selected={selectedTypes}
                  t={t}
                  onClear={() => setSelectedTypes(new Set())}
                  onToggle={toggleType}
                />
                <Button
                  className={styles.refreshButton}
                  iconOnly
                  size="sm"
                  variant="secondaryGray"
                  disabled={loading}
                  aria-label={t("agentActivityRefresh")}
                  title={t("agentActivityRefresh")}
                  onClick={() => void refresh()}
                >
                  <RefreshCw className={loading ? styles.spinning : undefined} aria-hidden="true" size={15} />
                </Button>
              </div>
            </div>

            {entries.length ? (
              <ActivityDensityBar
                autonomous={autonomous}
                entries={sortMode === "newest_first" ? [...page.items].reverse() : page.items}
                locale={locale}
                selectedEntryID={selectedEntryID}
                t={t}
                usersById={usersById}
                onSelect={scrollToEntry}
              />
            ) : null}

            {!direct && activityActors.length ? (
              <div
                className={classNames(styles.actorFilters, draggingActorFilters && styles.draggingActorFilters)}
                role="group"
                aria-label={t("conversationActivityActorFilter")}
                onClickCapture={(event) => {
                  if (!actorFilterDragRef.current.dragged) {
                    return;
                  }
                  event.preventDefault();
                  event.stopPropagation();
                  actorFilterDragRef.current.dragged = false;
                }}
                onPointerCancel={(event) => finishActorFilterDrag(event, true)}
                onPointerDown={handleActorFilterDragStart}
                onPointerMove={handleActorFilterDragMove}
                onPointerUp={finishActorFilterDrag}
                onWheel={handleActorFilterWheel}
              >
                <button
                  type="button"
                  className={classNames(styles.actorChip, selectedActorID === "all" && styles.selectedActor)}
                  aria-pressed={selectedActorID === "all"}
                  onClick={() => setSelectedActorID("all")}
                >
                  <span className={styles.allActorsDot} aria-hidden="true" />
                  {t("conversationActivityAllActors")}
                </button>
                {activityActors.map((actor) => (
                  <button
                    key={actor.filterID}
                    type="button"
                    className={classNames(styles.actorChip, selectedActorID === actor.filterID && styles.selectedActor)}
                    aria-pressed={selectedActorID === actor.filterID}
                    onClick={() =>
                      setSelectedActorID((current) => (current === actor.filterID ? "all" : actor.filterID))
                    }
                  >
                    {actor.kind === "human" ? (
                      <UserRound className={styles.humanActorIcon} aria-hidden="true" size={13} strokeWidth={2} />
                    ) : (
                      <span
                        className={styles.agentDot}
                        style={{ "--agent-hue": agentHue(actor.hueIndex) } as CSSProperties}
                        aria-hidden="true"
                      />
                    )}
                    {actor.name}
                  </button>
                ))}
              </div>
            ) : null}
          </div>

          <div className={styles.body} ref={bodyRef}>
            {loadError ? (
              <div role="alert" className={styles.loadError}>
                {loadError}
              </div>
            ) : null}
            {earlier && sortMode === "chronological" ? (
              <ActivityHistoryContinuation
                earlier={earlier}
                active={active}
                busy={loading}
                failed={Boolean(loadError)}
                edge="start"
                scrollRef={bodyRef}
                onBeforeLoad={page.keepFirst}
                t={t}
              />
            ) : null}
            {loading && entries.length === 0 ? <div className={styles.empty}>{t("agentActivityLoading")}</div> : null}
            {!loading && !loadError && entries.length === 0 ? (
              <div className={styles.empty}>{t("agentActivityEmpty")}</div>
            ) : null}
            {!loading && entries.length > 0 && displayEntries.length === 0 ? (
              <div className={styles.empty}>{t("agentActivityNoFilteredResults")}</div>
            ) : null}
            {displayEntries.length ? (
              <div className={styles.list} role="list">
                {page.items.map((entry) => (
                  <ActivityRow
                    key={entry.id}
                    autonomous={autonomous}
                    direct={direct}
                    entry={entry}
                    locale={locale}
                    selected={selectedEntryID === entry.id}
                    t={t}
                    usersById={usersById}
                    onCitationSelect={onCitationSelect}
                    rowRef={(node) => {
                      if (node) {
                        rowRefs.current.set(entry.id, node);
                      } else {
                        rowRefs.current.delete(entry.id);
                      }
                    }}
                  />
                ))}
              </div>
            ) : null}
            {earlier && sortMode === "newest_first" && page.index + 1 >= page.count ? (
              <ActivityHistoryContinuation
                earlier={earlier}
                active={active}
                busy={loading}
                failed={Boolean(loadError)}
                edge="end"
                scrollRef={bodyRef}
                t={t}
              />
            ) : null}
          </div>
          <ActivityPagination
            {...page}
            t={t}
            onChange={(index) => {
              if (bodyRef.current) bodyRef.current.scrollTop = 0;
              page.onChange(index);
            }}
          />
        </>
      )}
    </aside>
  );
}

// A visited tab stays mounted to preserve its selected turn and filters.
export const ConversationActivityPanel = memo(
  ActivityPanel,
  (previous, next) =>
    previous.active === false && next.active === false && previous.conversation.id === next.conversation.id,
);

function ActivityFilterMenu({
  autonomous,
  options,
  selected,
  t,
  onClear,
  onToggle,
}: {
  autonomous: boolean;
  options: readonly FilterOption[];
  selected: ReadonlySet<string>;
  t: TranslateFn;
  onClear: () => void;
  onToggle: (id: string) => void;
}) {
  return (
    <DropdownMenuRoot>
      <DropdownMenuTrigger asChild>
        <Button
          className={classNames(styles.filterButton, selected.size > 0 && styles.active)}
          size="sm"
          variant="secondaryGray"
        >
          <Filter aria-hidden="true" size={14} />
          <span>{t("agentActivityFilter")}</span>
          {selected.size ? <strong>{selected.size}</strong> : null}
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent className={styles.filterMenu} aria-label={t("agentActivityFilter")}>
        {options.map((option) => (
          <DropdownMenuCheckboxItem
            key={option.id}
            checked={selected.has(option.id)}
            onCheckedChange={() => onToggle(option.id)}
          >
            <span className={classNames(styles.filterDot, styles[option.tone])} aria-hidden="true" />
            <span className={styles.filterLabel}>{activityEventLabel(option.id, autonomous, t)}</span>
            <span className={styles.filterCount}>{option.count}</span>
          </DropdownMenuCheckboxItem>
        ))}
        {selected.size ? (
          <>
            <DropdownMenuSeparator />
            <DropdownMenuItem onSelect={onClear}>{t("agentActivityClearFilters")}</DropdownMenuItem>
          </>
        ) : null}
      </DropdownMenuContent>
    </DropdownMenuRoot>
  );
}

function ActivityDensityBar({
  autonomous,
  entries,
  locale,
  selectedEntryID,
  t,
  usersById,
  onSelect,
}: {
  autonomous: boolean;
  entries: readonly ConversationActivityEntry[];
  locale: LocaleCode;
  selectedEntryID: string | null;
  t: TranslateFn;
  usersById: UsersById;
  onSelect: (entryID: string) => void;
}) {
  const segments = conversationActivityDensitySegments(entries);
  return (
    <div className={styles.density} role="navigation" aria-label={t("agentActivityTimelineLabel")}>
      <div className={styles.densityTrack}>
        {segments.map(({ durationPercent, entry, startPercent }) => {
          const segmentStyle = {
            left: `${startPercent}%`,
            width: `max(3px, ${durationPercent}%)`,
          } as CSSProperties;
          return (
            <Tooltip
              key={entry.id}
              content={`${activityEventLabel(entry.eventType, autonomous, t)} · ${activityActorName(entry, usersById, t)} · ${formatTime(entry.createdAt, locale)}`}
            >
              <button
                type="button"
                className={classNames(
                  styles.densitySegment,
                  styles[entry.tone],
                  selectedEntryID === entry.id && styles.selectedSegment,
                )}
                style={segmentStyle}
                aria-label={`${activityEventLabel(entry.eventType, autonomous, t)} #${entry.index} ${formatTime(entry.createdAt, locale)}`}
                onClick={() => onSelect(entry.id)}
              />
            </Tooltip>
          );
        })}
      </div>
    </div>
  );
}

function activityEventLabel(eventType: string, autonomous: boolean, t: TranslateFn): string {
  if (!autonomous) return eventType;
  if (eventType === "commentary") return t("agentActivityCommentary");
  if (eventType === "message") return t("agentActivityRoomMessage");
  return eventType;
}

function ActivityRow({
  autonomous,
  direct,
  entry,
  locale,
  rowRef,
  selected,
  t,
  usersById,
  onCitationSelect,
  expandAll,
  showTime = true,
  includeToolInput = false,
}: {
  autonomous: boolean;
  expandAll?: boolean;
  showTime?: boolean;
  includeToolInput?: boolean;
  direct: boolean;
  entry: ConversationActivityEntry;
  locale: LocaleCode;
  rowRef: (node: HTMLElement | null) => void;
  selected: boolean;
  t: TranslateFn;
  usersById: UsersById;
  onCitationSelect?: CitationSelectHandler;
}) {
  const [expanded, setExpanded] = useState(false);
  const detailID = useId();
  useEffect(() => {
    if (expandAll !== undefined) setExpanded(expandAll || selected);
  }, [expandAll, selected]);
  const details = conversationActivityEntryDetails(entry, includeToolInput);
  const hasDetail = details.length > 0;
  const tool = entry.activity?.content.tool;
  const summary = conversationActivityEntrySummary(entry, t);
  const isCommand = Boolean(entry.command) || isExecutionToolKind(tool?.kind) || isExecutionToolKind(tool?.title);
  const actionKey = `progressAction_${isCommand ? "execute" : tool?.kind || "tool"}`;
  const action = t(actionKey);
  const name = details.some((detail) => detail.kind === "command") ? "" : tool?.title;
  const toolTitle =
    action === actionKey || (!isCommand && tool?.kind === "tool") ? name || t("progressAction_tool") : action;
  const statusKey = tool ? `progressToolStatus_${progressToolStatus(tool.status, tool.exit_code)}` : "";
  const status = statusKey ? t(statusKey) : "";
  const duration = formatProgressToolDuration(tool?.duration_ms, t);
  const rowSummary =
    tool || isCommand
      ? [
          toolTitle,
          summary === toolTitle ? "" : summary,
          status === statusKey ? "" : status,
          duration ? t("progressToolDuration", { duration }) : "",
        ]
          .filter(Boolean)
          .join(" · ")
      : summary;

  return (
    <article
      ref={rowRef}
      className={classNames(styles.row, styles[entry.tone], selected && styles.selectedRow)}
      role="listitem"
    >
      <div className={classNames(styles.rowMain, direct && styles.directRow)}>
        <span className={classNames(styles.typeBadge, styles[entry.tone])}>
          {activityEventLabel(entry.eventType, autonomous, t)}
        </span>
        {hasDetail ? (
          <button
            type="button"
            className={classNames(styles.rowSummary, (tool || isCommand) && styles.toolSummary)}
            aria-expanded={expanded}
            aria-controls={expanded ? detailID : undefined}
            onClick={() => setExpanded((current) => !current)}
          >
            <ChevronRight className={expanded ? styles.expanded : undefined} aria-hidden="true" size={14} />
            <span>{rowSummary || "-"}</span>
          </button>
        ) : (
          <div className={styles.rowSummaryText}>{rowSummary || "-"}</div>
        )}
        {!direct ? <span className={styles.agentName}>{activityActorName(entry, usersById, t)}</span> : null}
        <span className={styles.sequence}>#{entry.index}</span>
        {showTime ? (
          <time className={styles.time} dateTime={entry.createdAt}>
            {formatTime(entry.createdAt, locale)}
          </time>
        ) : null}
      </div>
      {hasDetail && expanded ? (
        <div className={styles.detail} id={detailID}>
          {includeToolInput && tool && (tool.exit_code != null || tool.cwd) ? (
            <div className={styles.toolFacts}>
              {tool.exit_code != null ? <span>{t("progressExitCode", { code: tool.exit_code })}</span> : null}
              {tool.cwd ? <span>{t("progressDirectory", { path: tool.cwd })}</span> : null}
            </div>
          ) : null}
          {entry.source === "user" || entry.eventType === "message" ? (
            <MessageContent
              showTurnProgress={false}
              content={entry.message.content}
              message={entry.message}
              allowLegacyToolFormat={entry.source === "agent"}
              actionBusy=""
              actionFeedback={{ key: "", message: "" }}
              onAction={() => undefined}
              onCitationSelect={onCitationSelect}
              t={t}
            />
          ) : (
            details.map((detail) => (
              <section key={`${detail.kind}:${detail.value.slice(0, 32)}`} className={styles.detailSection}>
                <strong>{detailLabel(detail.kind, t)}</strong>
                {detail.kind === "result" ? (
                  <ToolOutput label={detailLabel(detail.kind, t)} text={detail.value} />
                ) : (
                  <pre>{detail.value}</pre>
                )}
              </section>
            ))
          )}
        </div>
      ) : null}
    </article>
  );
}

function conversationActivityActorOptions(
  agents: readonly ConversationActivityAgent[],
  entries: readonly ConversationActivityEntry[],
  usersById: UsersById,
  t: TranslateFn,
): ActivityActorOption[] {
  const options: ActivityActorOption[] = agents.map((agent, index) => ({
    filterID: `agent:${agent.id}`,
    hueIndex: index,
    kind: "agent",
    name: agent.name,
  }));
  const known = new Set(options.map((option) => option.filterID));
  entries.forEach((entry) => {
    if (entry.source !== "user") {
      return;
    }
    const filterID = activityActorFilterID(entry, usersById);
    if (known.has(filterID)) {
      return;
    }
    known.add(filterID);
    options.push({
      filterID,
      hueIndex: options.length,
      kind: "human",
      name: activityActorName(entry, usersById, t),
    });
  });
  return options;
}

function activityActorFilterID(entry: ConversationActivityEntry, usersById: UsersById): string {
  if (entry.source !== "user") {
    return `agent:${entry.agentID}`;
  }
  const user = resolveUserByLocalIdentity(entry.message.sender_id, usersById);
  const identity = user?.id || userIDForLocalIdentity(entry.message.sender_id) || "unknown";
  return `user:${identity}`;
}

function activityActorName(entry: ConversationActivityEntry, usersById: UsersById, t: TranslateFn): string {
  if (entry.source !== "user") {
    return entry.agentName;
  }
  return userDisplayName(entry.message.sender_id, usersById) || t("localIdentityFallback");
}

function MetaChip({ children, className, icon }: { children: ReactNode; className?: string; icon?: ReactNode }) {
  return (
    <span className={classNames(styles.metaChip, className)}>
      {icon}
      <span>{children}</span>
    </span>
  );
}

function activityFilterOptions(entries: readonly ConversationActivityEntry[]): FilterOption[] {
  const options = new Map<string, FilterOption>();
  entries.forEach((entry) => {
    const existing = options.get(entry.eventType);
    if (existing) {
      existing.count += 1;
    } else {
      options.set(entry.eventType, { count: 1, id: entry.eventType, tone: entry.tone });
    }
  });
  return Array.from(options.values()).sort((left, right) => left.id.localeCompare(right.id));
}

function activitySummary(entries: readonly ConversationActivityEntry[], filteredCount: number) {
  const starts = entries.map((entry) => timestamp(entry.createdAt)).filter((value) => value > 0);
  const ends = entries.map((entry) => timestamp(entry.updatedAt)).filter((value) => value > 0);
  return {
    duration: starts.length && ends.length ? formatDuration(Math.min(...starts), Math.max(...ends)) : "",
    eventCount: entries.length,
    filteredCount,
    toolCount: entries.filter((entry) => entry.tone === "tool" || entry.tone === "error").length,
  };
}

function detailLabel(kind: string, t: TranslateFn): string {
  switch (kind) {
    case "command":
      return t("agentActivityCommand");
    case "input":
      return t("agentActivityInput");
    case "result":
      return t("agentActivityResult");
    default:
      return t("conversationActivityContent");
  }
}

function timestamp(value: string): number {
  const result = Date.parse(value);
  return Number.isFinite(result) ? result : 0;
}

function formatDuration(start: number, end: number): string {
  const seconds = Math.max(0, Math.floor((end - start) / 1000));
  if (seconds < 60) {
    return `${seconds}s`;
  }
  const minutes = Math.floor(seconds / 60);
  if (minutes < 60) {
    return `${minutes}m ${seconds % 60}s`;
  }
  return `${Math.floor(minutes / 60)}h ${minutes % 60}m`;
}

function formatTime(value: string, locale: LocaleCode): string {
  const valueTimestamp = timestamp(value);
  if (!valueTimestamp) {
    return "";
  }
  return new Intl.DateTimeFormat(locale.startsWith("zh") ? "zh-CN" : "en-US", {
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
  }).format(new Date(valueTimestamp));
}

function agentHue(index: number): string {
  return String([216, 156, 270, 32, 188, 338][index % 6]);
}
