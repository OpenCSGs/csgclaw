import { ScionContext } from "@/components/business/ScionContext";
import { CHAT_OVERLAY_CONTAINER_WIDTH } from "@/models/chatSidePanel";
import { useContext, useEffect, useId, useRef, useState } from "react";
import type { Dispatch, ReactNode, SetStateAction } from "react";
import { BellRing, Crown, Ellipsis, ScrollText, Trash2, UserPlus, X } from "lucide-react";
import { CloudBadge } from "@/components/business/CloudBadge";
import { AgentAvatarContent } from "@/components/business/AgentAvatar";
import {
  Button,
  Checkbox,
  DialogBody,
  DialogCloseButton,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogRoot,
  DialogTitle,
  DialogTrigger,
  EmptyState,
  Field,
  PanelHeader,
  StatusBadge,
  Tooltip,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuRoot,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
  IconButton,
  InlineError,
  SegmentedControl,
  Switch,
  TextInput,
} from "@/components/ui";
import { isActiveScionAgent } from "@/models/scion";
import { isNotificationBotAgent } from "@/models/agents";
import type { AgentLike } from "@/models/agents";
import { resolveAgentForUser } from "@/models/conversations";
import type { IMUser, TranslateFn } from "@/models/conversations";
import { avatarFallbackText } from "@/shared/avatar";
import { classNames } from "@/shared/lib/classNames";
import { toggleSelection } from "@/shared/lib/collections";
import styles from "./RoomMembersPanel.module.css";
import { RoomCollaborationGuide } from "./RoomCollaborationGuide";

export type RoomMembersPanelProps = {
  scionError?: string;
  agents?: AgentLike[];
  candidates: IMUser[];
  currentUserID: string;
  coordinator?: {
    id: string;
    repository?: string;
    onChange?: (id: string) => Promise<void>;
    instructions?: { value: string; defaultValue: string; onSave?: (value: string) => Promise<void> };
  };
  collaborationGuide?: { value: string; onSave?: (guide: string) => Promise<void> };
  inviteUserIDs: string[];
  inviteBusy?: boolean;
  members: IMUser[];
  memberActionBusyID?: string;
  memberActionError?: string;
  onRemoveMember?: (memberID: string) => void | Promise<void>;
  onExternalMembershipChange: (memberID: string, connected: boolean) => void | Promise<void>;
  onClose: () => void;
  onInvite: () => void | Promise<void>;
  onInviteUserIDsChange: Dispatch<SetStateAction<string[]>>;
  onManageExternalMessages?: () => void;
  onPreviewUser?: (user: IMUser, anchor: HTMLElement) => void;
  submitError?: string;
  t: TranslateFn;
};

export function RoomMembersPanel({
  agents = [],
  candidates,
  currentUserID,
  coordinator,
  collaborationGuide,
  inviteUserIDs,
  inviteBusy = false,
  members,
  scionError,
  memberActionBusyID = "",
  memberActionError = "",
  onRemoveMember,
  onExternalMembershipChange,
  onClose,
  onInvite,
  onInviteUserIDsChange,
  onManageExternalMessages,
  onPreviewUser,
  submitError = "",
  t,
}: RoomMembersPanelProps) {
  const compact = Boolean(useContext(ScionContext));
  const leaderHint = t(coordinator?.repository === "" ? "scionLocalLeaderHint" : "scionLeaderHint");
  const titleID = useId();
  const panelRef = useRef<HTMLElement>(null);
  const [overlay, setOverlay] = useState(false);
  const [savingLeaderID, setSavingLeaderID] = useState("");
  const [leaderChangeFailed, setLeaderChangeFailed] = useState(false);
  const [pendingLeader, setPendingLeader] = useState<IMUser | null>(null);
  const [instructionsOpen, setInstructionsOpen] = useState(false);
  const leaderMenuTrigger = useRef<HTMLButtonElement | null>(null);
  const memberMenuTriggers = useRef(new Map<string, HTMLButtonElement>());
  const [section, setSection] = useState<"members" | "guide">("members");
  const showGuide = Boolean(collaborationGuide && section === "guide");
  const closeButtonRef = useRef<HTMLButtonElement>(null);
  const onCloseRef = useRef(onClose);
  onCloseRef.current = onClose;
  const isExternal = (user: IMUser) =>
    user.participants?.some((participant) => participant.type === "notification") ||
    isNotificationBotAgent(resolveAgentForUser(agents, user));
  const regularMembers = members.filter((user) => !isExternal(user));
  const regularCandidates = candidates.filter((user) => !isExternal(user));
  const canInvite = !compact || regularCandidates.length > 0;
  const externalMembers = members.filter(isExternal);
  const externalCandidates = candidates.filter(isExternal);
  const sources = [...externalMembers, ...externalCandidates];
  if (compact) sources.sort((a, b) => memberDisplayName(a).localeCompare(memberDisplayName(b)));
  const [inviting, setInviting] = useState(false);
  const [attempted, setAttempted] = useState(false);
  const [query, setQuery] = useState("");
  const searchRef = useRef<HTMLInputElement>(null);
  const showSearch = compact || regularCandidates.length > 6;
  const terms = showSearch && query.trim() ? query.trim().toLocaleLowerCase().split(/\s+/) : [];
  const visibleCandidates = regularCandidates.filter((user) => {
    const fields = [
      memberDisplayName(user),
      user.name,
      user.id,
      user.agent_id,
      user.role,
      user.scion?.creator,
      user.scion && t("agentPlazaCloud"),
      user.scion && "CSGScion",
      memberSource(user, t),
    ];
    const searchable = fields.join(" ").toLocaleLowerCase();
    return terms.every((term) => searchable.includes(term));
  });
  const candidateIDs = visibleCandidates.map((user) => user.id);
  const selectAllLabel = t(terms.length ? "memberSearchSelectAll" : "allMembers");
  function clearSearch() {
    setQuery("");
    searchRef.current?.focus({ preventScroll: true });
  }
  const allSelected = candidateIDs.length > 0 && candidateIDs.every((id) => inviteUserIDs.includes(id));
  const selectedCount = candidateIDs.filter((id) => inviteUserIDs.includes(id)).length;
  const busy = inviteBusy || Boolean(memberActionBusyID || savingLeaderID);

  useEffect(() => {
    const parent = panelRef.current?.parentElement;
    if (!parent) return;
    const measure = () =>
      setOverlay(parent.getBoundingClientRect().width < (compact ? CHAT_OVERLAY_CONTAINER_WIDTH : 780));
    measure();
    const observer = typeof ResizeObserver === "undefined" ? null : new ResizeObserver(measure);
    observer?.observe(parent);
    window.addEventListener("resize", measure);
    return () => {
      observer?.disconnect();
      window.removeEventListener("resize", measure);
    };
  }, [compact]);

  useEffect(() => {
    if (!overlay) return;
    const panel = panelRef.current;
    const siblings = Array.from(panel?.parentElement?.children ?? []).filter(
      (node): node is HTMLElement =>
        node instanceof HTMLElement && node !== panel && !(compact && node.matches(".chat-header")),
    );
    const previous = siblings.map((node) => Boolean(node.inert));
    siblings.forEach((node) => (node.inert = true));
    return () => siblings.forEach((node, index) => (node.inert = previous[index]));
  }, [overlay, compact]);

  useEffect(() => {
    const panel = panelRef.current;
    const previous = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    closeButtonRef.current?.focus({ preventScroll: true });
    const handleEscape = (event: KeyboardEvent) => {
      if (
        event.key === "Escape" &&
        !event.defaultPrevented &&
        !event.isComposing &&
        !document.querySelector('[role="dialog"], [data-state="open"][role="menu"]') &&
        panelRef.current?.contains(event.target as Node)
      ) {
        event.preventDefault();
        onCloseRef.current();
      }
    };
    window.addEventListener("keydown", handleEscape);
    return () => {
      window.removeEventListener("keydown", handleEscape);
      if (
        previous?.isConnected &&
        (document.activeElement === document.body || panel?.contains(document.activeElement))
      ) {
        queueMicrotask(() => previous.isConnected && previous.focus({ preventScroll: true }));
      }
    };
  }, []);

  async function changeLeader() {
    if (!pendingLeader || !coordinator?.onChange || busy) return;
    const id = pendingLeader.id;
    if (id === coordinator.id) {
      setPendingLeader(null);
      return;
    }
    if (!regularMembers.some((member) => member.id === id && isActiveScionAgent(member))) {
      setLeaderChangeFailed(true);
      return;
    }
    setSavingLeaderID(id);
    setLeaderChangeFailed(false);
    try {
      await coordinator.onChange(id);
      setPendingLeader(null);
    } catch {
      setLeaderChangeFailed(true);
    } finally {
      setSavingLeaderID("");
    }
  }

  function restoreMenuFocus(event: Event) {
    const trigger = leaderMenuTrigger.current;
    leaderMenuTrigger.current = null;
    event.preventDefault();
    (trigger?.isConnected ? trigger : closeButtonRef.current)?.focus({ preventScroll: true });
  }

  function renderMember(user: IMUser) {
    const leader = user.id === coordinator?.id;
    const own = user.id === currentUserID;
    const name = memberDisplayName(user);
    const canMakeLeader = !user.scion && !own && !leader && Boolean(coordinator?.onChange) && isActiveScionAgent(user);
    const canRemove = !own && !leader && Boolean(onRemoveMember);
    const hasInstructions = leader && Boolean(coordinator?.instructions);
    return (
      <div key={user.id} className={styles.memberRow}>
        {onPreviewUser ? (
          <Button
            variant="tertiaryGray"
            size="sm"
            iconOnly
            aria-label={`${t(user.scion ? "scionRemoteProfile" : "profilePreview")} ${memberDisplayName(user)}`}
            onClick={(event) => onPreviewUser(user, event.currentTarget)}
          >
            <MemberAvatar user={user} />
          </Button>
        ) : (
          <MemberAvatar user={user} />
        )}
        <MemberCopy
          user={user}
          t={t}
          badge={
            leader ? (
              <Tooltip content={leaderHint} contentProps={{ side: "bottom" }}>
                <StatusBadge kind="compact" tone="primary" className={styles.leaderBadge} tabIndex={0}>
                  <Crown size={14} aria-hidden="true" />
                  {t("scionLeader")}
                </StatusBadge>
              </Tooltip>
            ) : compact && own ? (
              <span className={styles.status}>{t("cloudChatYou")}</span>
            ) : undefined
          }
        />
        {own && !compact && <span className={styles.status}>{t("memberOwner")}</span>}
        {(hasInstructions || canMakeLeader || canRemove) && (
          <DropdownMenuRoot>
            <DropdownMenuTrigger asChild>
              <IconButton
                ref={(button) => {
                  if (button) memberMenuTriggers.current.set(user.id, button);
                  else memberMenuTriggers.current.delete(user.id);
                }}
                icon={<Ellipsis size={16} aria-hidden="true" />}
                label={t("memberActions", { name })}
                size="sm"
                variant="tertiaryGray"
                disabled={busy}
                loading={memberActionBusyID === user.id || savingLeaderID === user.id}
              />
            </DropdownMenuTrigger>
            <DropdownMenuContent
              onCloseAutoFocus={(event) => {
                if (
                  leaderMenuTrigger.current &&
                  leaderMenuTrigger.current === memberMenuTriggers.current.get(user.id)
                ) {
                  event.preventDefault();
                }
              }}
            >
              {hasInstructions && (
                <DropdownMenuItem
                  onSelect={() => {
                    leaderMenuTrigger.current = memberMenuTriggers.current.get(user.id) ?? null;
                    setInstructionsOpen(true);
                  }}
                >
                  <ScrollText size={16} aria-hidden="true" />
                  {t("scionLeaderInstructions")}
                </DropdownMenuItem>
              )}
              {canMakeLeader && (
                <DropdownMenuItem
                  onSelect={() => {
                    leaderMenuTrigger.current = memberMenuTriggers.current.get(user.id) ?? null;
                    setLeaderChangeFailed(false);
                    setPendingLeader(user);
                  }}
                >
                  <Crown size={16} aria-hidden="true" />
                  {t("scionMakeLeader")}
                </DropdownMenuItem>
              )}
              {canMakeLeader && canRemove && <DropdownMenuSeparator />}
              {canRemove && (
                <DropdownMenuItem danger disabled={user.scion?.busy} onSelect={() => void onRemoveMember?.(user.id)}>
                  <Trash2 size={16} aria-hidden="true" />
                  {t("removeMemberTitle")}
                </DropdownMenuItem>
              )}
            </DropdownMenuContent>
          </DropdownMenuRoot>
        )}
      </div>
    );
  }

  function renderCandidate(user: IMUser) {
    return (
      <label key={user.id} className={classNames(styles.memberRow, styles.candidateRow)}>
        <Checkbox
          checked={inviteUserIDs.includes(user.id)}
          disabled={busy}
          aria-label={user.scion ? memberDisplayName(user) + " · " + t("agentPlazaCloud") : memberDisplayName(user)}
          onCheckedChange={() => onInviteUserIDsChange((current) => toggleSelection(current, user.id))}
        />
        <MemberAvatar user={user} />
        <MemberCopy user={user} t={t} />
      </label>
    );
  }

  const inviteButton = (
    <Button
      variant="primary"
      size="md"
      disabled={busy || !inviteUserIDs.length}
      loading={inviteBusy}
      onClick={() => {
        setAttempted(true);
        void onInvite();
      }}
    >
      {t(compact ? "roomInviteAction" : "inviteSelectedMembers")}
    </Button>
  );
  const picker = (!compact || inviting) && (
    <div className={styles.picker}>
      {showSearch && (
        <Field
          as="div"
          label={t("memberSearchLabel")}
          labelAction={
            <span
              role="status"
              className={styles.count}
              aria-label={t("memberSearchResultCount", {
                shown: visibleCandidates.length,
                total: regularCandidates.length,
              })}
            >
              {visibleCandidates.length}/{regularCandidates.length}
            </span>
          }
        >
          <div className={styles.search}>
            <TextInput
              ref={searchRef}
              type="search"
              size="sm"
              placeholder={t("roomMemberSearchPlaceholder")}
              value={query}
              onChange={(event) => setQuery(event.target.value)}
            />
            {query && (
              <IconButton
                icon={<X size={16} />}
                size="sm"
                variant="tertiaryGray"
                label={t("memberSearchClear")}
                onClick={clearSearch}
              />
            )}
          </div>
        </Field>
      )}
      <div className={styles.memberList}>
        {visibleCandidates.length ? (
          <>
            <label className={classNames(styles.memberRow, styles.selectAll)}>
              <Checkbox
                checked={allSelected ? true : selectedCount > 0 ? "indeterminate" : false}
                disabled={busy}
                aria-label={selectAllLabel}
                onCheckedChange={() =>
                  onInviteUserIDsChange((current) =>
                    candidateIDs.every((id) => current.includes(id))
                      ? current.filter((id) => !candidateIDs.includes(id))
                      : Array.from(new Set([...current, ...candidateIDs])),
                  )
                }
              />
              <span className={styles.memberCopy}>
                <strong>{selectAllLabel}</strong>
                {!compact && (
                  <small>
                    {selectedCount}/{candidateIDs.length}
                  </small>
                )}
              </span>
              {!compact && (
                <span className={styles.avatarGroup} aria-hidden="true">
                  {visibleCandidates.slice(0, 6).map((user) => (
                    <MemberAvatar key={user.id} user={user} />
                  ))}
                  {visibleCandidates.length > 6 ? (
                    <span className={styles.avatarMore}>+{visibleCandidates.length - 6}</span>
                  ) : null}
                </span>
              )}
            </label>
            <div className={classNames(styles.memberList, !compact && showSearch && styles.candidateScroll)}>
              {visibleCandidates.map(renderCandidate)}
            </div>
          </>
        ) : terms.length ? (
          <EmptyState
            title={t("memberSearchEmptyTitle")}
            actions={
              <Button size="sm" onClick={clearSearch}>
                {t("memberSearchClear")}
              </Button>
            }
          />
        ) : (
          <p className={styles.hint}>{t("noInviteCandidates")}</p>
        )}
      </div>
    </div>
  );

  return (
    <aside
      data-room-settings={compact || undefined}
      ref={panelRef}
      className={styles.panel}
      data-overlay={overlay || undefined}
      aria-labelledby={titleID}
    >
      <PanelHeader className={styles.header}>
        <div>
          <h2 id={titleID}>{t(collaborationGuide ? "collaborationRoomSettings" : "memberManagementTitle")}</h2>
          {!collaborationGuide && <p>{t("memberManagementSubtitle")}</p>}
        </div>
        <IconButton
          ref={closeButtonRef}
          icon={<X size={compact ? 16 : 18} />}
          className={compact ? styles.settingsClose : undefined}
          label={t("close")}
          variant="tertiaryGray"
          size="sm"
          onClick={onClose}
        />
      </PanelHeader>
      {collaborationGuide && (
        <div className={styles.settingsTabs}>
          <SegmentedControl
            size="sm"
            label={t("collaborationRoomSettings")}
            value={section}
            onChange={setSection}
            options={[
              { value: "members", label: t("memberManagement") },
              { value: "guide", label: t("teamGuideTab") },
            ]}
          />
        </div>
      )}
      {collaborationGuide && (
        <div className={styles.content} hidden={!showGuide}>
          <RoomCollaborationGuide guide={collaborationGuide.value} onSave={collaborationGuide.onSave} t={t} />
        </div>
      )}
      <div className={styles.content} hidden={showGuide}>
        <section className={styles.section} aria-label={t("currentMembers")}>
          <div className={styles.sectionHeading}>
            <h3>
              {t("currentMembers")} {compact && <span className={styles.count}>{regularMembers.length}</span>}
            </h3>
            {compact && canInvite && (
              <DialogRoot
                open={inviting}
                onOpenChange={(next) => {
                  if (inviteBusy) return;
                  setInviting(next);
                  if (!next) {
                    setQuery("");
                    setAttempted(false);
                    onInviteUserIDsChange([]);
                  }
                }}
              >
                <DialogTrigger asChild>
                  <Button size="sm" variant="secondaryGray" disabled={busy}>
                    <UserPlus size={16} aria-hidden="true" />
                    {t("addMembers")}
                  </Button>
                </DialogTrigger>
                <DialogContent
                  scrollBody
                  aria-describedby={undefined}
                  className={styles.inviteDialog}
                  onOpenAutoFocus={(event) => {
                    if (!searchRef.current) return;
                    event.preventDefault();
                    searchRef.current.focus({ preventScroll: true });
                  }}
                  onEscapeKeyDown={(event) => {
                    if (event.isComposing || inviteBusy) event.preventDefault();
                    else if (query) {
                      event.preventDefault();
                      clearSearch();
                    }
                  }}
                >
                  <DialogHeader>
                    <DialogTitle>{t("addMembers")}</DialogTitle>
                    <DialogCloseButton label={t("close")} variant="tertiaryGray" size="sm" disabled={inviteBusy} />
                  </DialogHeader>
                  <DialogBody className={styles.inviteBody}>{picker}</DialogBody>
                  {attempted && submitError && (
                    <div className={styles.inviteError}>
                      <InlineError role="alert">{submitError}</InlineError>
                    </div>
                  )}
                  <DialogFooter>
                    <span role="status" className={styles.selectionCount}>
                      {t("roomInviteCount", { count: inviteUserIDs.length })}
                    </span>
                    <DialogClose asChild>
                      <Button size="md" variant="secondaryGray" disabled={inviteBusy}>
                        {t("cancel")}
                      </Button>
                    </DialogClose>
                    {inviteButton}
                  </DialogFooter>
                </DialogContent>
              </DialogRoot>
            )}
          </div>
          {compact && scionError && <InlineError role="alert">{scionError}</InlineError>}
          {!compact && coordinator && <p className={styles.hint}>{leaderHint}</p>}
          <div className={styles.memberList}>{regularMembers.map(renderMember)}</div>
        </section>
        {!compact && (
          <section className={styles.section} aria-label={t("addMembers")}>
            <h3>{t("addMembers")}</h3>
            {scionError && <InlineError>{scionError}</InlineError>}
            {picker}
          </section>
        )}
        <section className={styles.section} aria-label={t("externalMessagesTitle")}>
          <div className={styles.sectionHeading}>
            <h3>{t("externalMessagesTitle")}</h3>
            {onManageExternalMessages && (
              <Button variant="linkColor" size="sm" onClick={onManageExternalMessages}>
                {t("externalMessagesManage")}
              </Button>
            )}
          </div>
          {(!compact || sources.length > 0) && (
            <p className={styles.hint}>{t(compact ? "roomSourceHint" : "externalMessagesHint")}</p>
          )}
          <div className={styles.memberList}>
            {sources.map((user) => {
              const connected = externalMembers.some((member) => member.id === user.id);
              const status = connected ? t("externalMessagesConnected") : t("externalMessagesDisconnected");
              return (
                <div key={user.id} className={styles.memberRow}>
                  <span className={styles.avatar}>
                    <BellRing size={16} aria-hidden="true" />
                  </span>
                  <span className={styles.memberCopy}>
                    <strong title={memberDisplayName(user)}>{memberDisplayName(user)}</strong>
                    <small>{status}</small>
                  </span>
                  <Switch
                    size={compact ? "sm" : "md"}
                    checked={connected}
                    disabled={busy}
                    aria-label={`${memberDisplayName(user)} · ${status}`}
                    onCheckedChange={(next) => void onExternalMembershipChange(user.id, next)}
                  />
                </div>
              );
            })}
            {!sources.length ? <p className={styles.hint}>{t("externalMessagesEmpty")}</p> : null}
          </div>
        </section>
        {memberActionError || (!compact && submitError) ? (
          <InlineError role="alert">{memberActionError || submitError}</InlineError>
        ) : null}
      </div>
      {!compact && !showGuide && canInvite && (
        <footer className={styles.footer}>
          <Button variant="secondaryGray" size="md" onClick={onClose}>
            {t("cancel")}
          </Button>
          {inviteButton}
        </footer>
      )}
      {coordinator?.instructions && (
        <DialogRoot open={instructionsOpen} onOpenChange={setInstructionsOpen}>
          <DialogContent
            scrollBody
            className={styles.instructionsDialog}
            onCloseAutoFocus={restoreMenuFocus}
            aria-describedby={undefined}
          >
            <DialogHeader>
              <DialogTitle>{t("scionLeaderInstructions")}</DialogTitle>
              <DialogCloseButton label={t("close")} size="sm" variant="tertiaryGray" />
            </DialogHeader>
            <DialogBody>
              <RoomCollaborationGuide
                guide={coordinator.instructions.value}
                defaultGuide={coordinator.instructions.defaultValue}
                onSave={coordinator.instructions.onSave}
                t={t}
              />
            </DialogBody>
          </DialogContent>
        </DialogRoot>
      )}
      <DialogRoot
        open={Boolean(pendingLeader)}
        onOpenChange={(open) => {
          if (!open && !savingLeaderID) setPendingLeader(null);
        }}
      >
        <DialogContent className={styles.appointmentDialog} onCloseAutoFocus={restoreMenuFocus}>
          <DialogHeader>
            <DialogTitle>
              {t("scionLeaderConfirmTitle", { name: pendingLeader ? memberDisplayName(pendingLeader) : "" })}
            </DialogTitle>
            <DialogCloseButton label={t("close")} size="sm" variant="tertiaryGray" disabled={Boolean(savingLeaderID)} />
          </DialogHeader>
          <DialogBody>
            <DialogDescription size="md">
              {t("scionLeaderConfirmDescription", { name: pendingLeader ? memberDisplayName(pendingLeader) : "" })}
            </DialogDescription>
            {leaderChangeFailed && <InlineError role="alert">{t("scionLeaderSaveFailed")}</InlineError>}
          </DialogBody>
          <DialogFooter>
            <Button
              size="sm"
              variant="secondaryGray"
              disabled={Boolean(savingLeaderID)}
              onClick={() => setPendingLeader(null)}
            >
              {t("cancel")}
            </Button>
            <Button
              variant="primary"
              size="sm"
              disabled={busy}
              loading={Boolean(savingLeaderID)}
              onClick={() => void changeLeader()}
            >
              {t("scionMakeLeader")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </DialogRoot>
    </aside>
  );
}

function memberDisplayName(user: IMUser): string {
  return (user.scion && user.name) || user.display_name || user.name || user.id;
}

function MemberAvatar({ user }: { user: IMUser }) {
  return (
    <span className={styles.avatar}>
      <AgentAvatarContent
        avatar={user.avatar}
        fallback={avatarFallbackText(user.avatar, memberDisplayName(user), user.id)}
      />
    </span>
  );
}

function memberSource(user: IMUser, t: TranslateFn) {
  if (!user.scion) return user.id;
  const owner = user.scion.owned ? t("agentPlazaOwned") : user.scion.creator;
  const status = user.scion.status && user.scion.status !== "scionAvailable" ? " · " + t(user.scion.status) : "";
  return owner + " · CSGScion" + status;
}

function MemberCopy({ user, badge, t }: { user: IMUser; badge?: ReactNode; t: TranslateFn }) {
  const compact = Boolean(useContext(ScionContext));
  const source = memberSource(user, t);
  const detail = compact && user.role === "agent" && !user.scion ? t("teamMemberAgent") + " · " + source : source;
  return (
    <span className={styles.memberCopy}>
      <span className={styles.memberName}>
        <strong title={memberDisplayName(user)}>{memberDisplayName(user)}</strong>
        {user.scion && <CloudBadge label={t("agentPlazaCloud")} />}
        {badge}
      </span>
      {user.scion?.access && (
        <StatusBadge kind="compact" className={styles.accessBadge}>
          {t(user.scion.access)}
        </StatusBadge>
      )}
      <small title={detail}>{detail}</small>
    </span>
  );
}
