import { resolveTeamAvatarMembers, teamMemberIDs, teamStatusLabel } from "@/models/tasks";
import { lazy, Suspense, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { useLocation, useNavigate } from "react-router-dom";
import { Cloud, List, LogIn, Plus, Search } from "lucide-react";
import { apiErrorCode } from "@/api/client";
import {
  Button,
  DialogBody,
  DialogCloseButton,
  DialogContent,
  DialogHeader,
  DialogRoot,
  DialogTitle,
  PanelHeader,
  EmptyState,
  TextInput,
  StatusBadge,
} from "@/components/ui";
import { AgentAvatarContent } from "@/components/business/AgentAvatar";
import { EntityPinHeading, EntityPinRow } from "@/components/business/EntityPinRow";
import { entityPinKey, partitionPinned, usePinnedEntities, type Pinnable } from "@/hooks/workspace/usePinnedEntities";
import { RoomAvatar } from "@/components/business/RoomAvatar";
import { useWorkspaceControllerContext } from "@/hooks/workspace";
import { useWorkspaceHubTemplateQuery, useWorkspaceHubTemplatesQuery } from "@/hooks/workspace/workspaceQueries";
import type { WorkspaceControllerReady } from "@/hooks/workspace/workspaceControllerContract";
import { isVisibleInHubTemplateList, type HubTemplate } from "@/models/hubWorkspace";
import { agenticHubTemplatesURL } from "@/models/agenticHub";
import { isAuthenticated } from "@/models/auth";
import { isComposerKeyboardEventComposing } from "@/models/composer";
import {
  agentAvailabilityStatusLabel,
  agentRoleLabel,
  isAgentAvailable,
  isManagerAgent,
  type AgentLike,
} from "@/models/agents";
import { AgentPlaza, AgentPlazaLayout, CloudAgentDetail } from "./components/AgentPlaza";
import { TemplatesMarket, type TemplatesMarketFilter } from "./components/TemplatesMarket";
import { useCloudAgents } from "@/hooks/workspace/useCloudAgents";
import { filterCloudAgents, type CloudAgent } from "@/models/cloudAgents";
import {
  agentPlazaSearch,
  cloudAgentSearch,
  pathForNewCloudTask,
  pathForPane,
  WorkspacePaneTypes,
} from "@/models/routing";

import styles from "./AgentOverviewPage.module.css";
import { useAgentViewBindings } from "@/hooks/workspace/useAgentViewBindings";
import { AgentOverviewGuide } from "./components";
import { useAgentOverviewListState } from "./useAgentOverviewListState";

const AgentView = lazy(() =>
  import("@/components/business/AgentDetails").then((module) => ({ default: module.AgentView })),
);
const TeamDetailPane = lazy(() =>
  import("@/components/business/TeamDetailPane").then((module) => ({ default: module.TeamDetailPane })),
);
const ConversationView = lazy(() =>
  import("@/components/business/ConversationWorkspace").then((module) => ({ default: module.ConversationView })),
);
const HubDetailPane = lazy(() =>
  import("@/components/business/HubDetailPane").then((module) => ({ default: module.HubDetailPane })),
);

const MARKET_FILTER_PARAMS = new Set<TemplatesMarketFilter>(["local", "official", "third", "mine"]);

function CloudSourceTemplate({
  repoPath,
  hubViewProps,
  renderProfileIntro,
  instanceModel,
}: {
  repoPath: string;
  hubViewProps: WorkspaceControllerReady["hubViewProps"];
  renderProfileIntro: (showModel: boolean) => ReactNode;
  instanceModel?: string;
}) {
  const query = useWorkspaceHubTemplateQuery(repoPath);
  const template = query.data;
  const { onSelectTemplateInPlace, t } = hubViewProps;
  useEffect(() => {
    onSelectTemplateInPlace({ id: repoPath });
  }, [onSelectTemplateInPlace, repoPath]);
  if (query.isError || (template && (template.id !== repoPath || template.source?.kind !== "remote"))) {
    return (
      <>
        {renderProfileIntro(true)}
        <EmptyState
          title={t("agentPlazaTemplateFailed")}
          actions={
            <Button variant="tertiaryGray" size="sm" loading={query.isFetching} onClick={() => void query.refetch()}>
              {t("retry")}
            </Button>
          }
        />
      </>
    );
  }
  const selected = hubViewProps.hub.detailPaneProps;
  if (!template || selected.selectedTemplateId !== repoPath || selected.selectedTemplate?.id !== repoPath) {
    return (
      <>
        {renderProfileIntro(true)}
        <EmptyState title={t("agentPlazaTemplateLoading")} />
      </>
    );
  }
  return (
    <Suspense fallback={renderProfileIntro(true)}>
      <HubDetailPane
        {...hubViewProps}
        inlineTemplateDetail
        hideInlineTemplateHeader
        inlineTemplateProfileIntro={renderProfileIntro(false)}
        inlineTemplateInstanceModel={instanceModel}
      />
    </Suspense>
  );
}

export function AgentOverviewPage() {
  const controller = useWorkspaceControllerContext();
  const agentViewProps = useAgentViewBindings();
  const location = useLocation();
  const navigate = useNavigate();
  const searchParams = new URLSearchParams(location.search);
  const requestedTab = searchParams.get("tab");
  const plazaTab = requestedTab === "plaza";
  const cloudID = searchParams.get("cloud") || "";
  const pins = usePinnedEntities(controller.sidebarProps?.currentUserID ?? "");
  const plaza = useCloudAgents(controller.sidebarProps?.authStatus, true, undefined, plazaTab);
  const selectedCloudAgent = plaza.agents.find((agent) => agent.id === cloudID);
  const templatesTab = requestedTab === "templates" || requestedTab === "market";
  const requestedTemplateID = templatesTab ? searchParams.get("template") || "" : "";
  const activeID = controller.ready ? controller.activePane.id : "";
  const marketFilterParam = searchParams.get("filter") || "";

  const marketFilter: TemplatesMarketFilter =
    marketFilterParam === "personal"
      ? "mine"
      : MARKET_FILTER_PARAMS.has(marketFilterParam as TemplatesMarketFilter)
        ? (marketFilterParam as TemplatesMarketFilter)
        : "all";
  const setMarketFilter = (value: TemplatesMarketFilter) => {
    const params = new URLSearchParams(location.search);
    if (value === "all") params.delete("filter");
    else params.set("filter", value);
    params.delete("template");
    navigate({ search: params.toString() }, { state: location.state });
  };
  const [listOpen, setListOpen] = useState(false);
  const [pinnedExpanded, setPinnedExpanded] = useState(true);
  const { query, filter, setListState, composing, searchInput } = useAgentOverviewListState((value) => {
    if (value.trim()) setPinnedExpanded(true);
  });
  const listToggleRef = useRef<HTMLButtonElement>(null);
  const closeList = () => {
    setListOpen(false);
    if (listOpen) listToggleRef.current?.focus();
  };
  useEffect(() => {
    if (!listOpen) return;
    const onKeyDown = (event: KeyboardEvent) => {
      const activeComposition = composing.current && !composing.current.cancelled;
      if (event.key === "Escape" && !activeComposition && !isComposerKeyboardEventComposing(event)) {
        setListOpen(false);
        listToggleRef.current?.focus();
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [composing, listOpen]);
  const templatesQuery = useWorkspaceHubTemplatesQuery({
    enabled: templatesTab,
    refreshWhenVisible: true,
  });
  const templates = useMemo(
    () => (templatesQuery.data ?? []).filter(isVisibleInHubTemplateList),
    [templatesQuery.data],
  );
  const hubViewProps = controller.ready ? controller.hubViewProps : undefined;
  const currentTemplateID = hubViewProps?.hub.detailPaneProps.selectedTemplateId;
  const currentResourceType = hubViewProps?.hub.detailPaneProps.selectedResourceType;
  const onSelectTemplateInPlace = hubViewProps?.onSelectTemplateInPlace;
  const templateTriggerRef = useRef<HTMLElement | null>(null);
  const templateSearchRef = useRef<HTMLInputElement>(null);
  useEffect(() => {
    if (!requestedTemplateID || (requestedTemplateID === currentTemplateID && currentResourceType === "template"))
      return;
    const template = templates.find((item) => item.id === requestedTemplateID);
    if (template) onSelectTemplateInPlace?.(template);
  }, [requestedTemplateID, currentTemplateID, currentResourceType, templates, onSelectTemplateInPlace]);
  if (!controller.ready || !controller.sidebarProps) return null;
  const props = controller.sidebarProps;
  const { t } = props;
  const authed = isAuthenticated(props.authStatus) && !props.authExpired;
  const selectedTemplateID = templates.some((item) => item.id === requestedTemplateID) ? requestedTemplateID : "";
  const matches = (name: string) => name.toLocaleLowerCase().includes(query.trim().toLocaleLowerCase());
  const agents = props.workerAgentItems.filter((agent) => matches(agent.name || agent.id || ""));
  const teams = props.teams.filter((team) => matches(team.title));
  const templateUsername = authed ? props.authStatus?.user_id : "";
  const filterCounts: Record<string, number> = {
    all: props.workerAgentItems.length + props.teams.length + plaza.agents.length,
    cloud: plaza.agents.length,
    agents: props.workerAgentItems.length,
    teams: props.teams.length,
  };
  const templatesURL = agenticHubTemplatesURL(
    authed ? props.authStatus?.opencsg_base_url || props.authStatus?.base_url || "" : "",
  );
  const templatesLoading = templatesQuery.isLoading && !templates.length;
  const renderCloudTemplate = (
    agent: CloudAgent,
    repoPath: string,
    renderProfileIntro: (showModel: boolean) => ReactNode,
  ) => (
    <CloudSourceTemplate
      repoPath={repoPath}
      hubViewProps={controller.hubViewProps}
      renderProfileIntro={renderProfileIntro}
      instanceModel={agent.modelID}
    />
  );
  const openTemplate = (item: HubTemplate) => {
    templateTriggerRef.current = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    onSelectTemplateInPlace?.(item);
    const params = new URLSearchParams(location.search);
    params.set("template", item.id || "");
    navigate({ search: params.toString() }, { state: location.state });
  };
  const useTemplate = (item: HubTemplate) => {
    controller.hubViewProps?.onCreateFromTemplate?.(item);
  };
  const closeTemplate = () => {
    const params = new URLSearchParams(location.search);
    params.delete("template");
    navigate({ search: params.toString() }, { replace: true, state: location.state });
  };
  function selectTab(value: string) {
    const params = new URLSearchParams(location.search);
    if (value !== "templates") {
      params.delete("filter");
      params.delete("template");
    }
    if (value === "mine") params.delete("tab");
    else params.set("tab", value === "plaza" ? "plaza" : "templates");
    params.delete("cloud");
    navigate(
      {
        pathname: value === "plaza" ? pathForPane({ type: WorkspacePaneTypes.agent }) : location.pathname,
        search: params.toString(),
      },
      { state: { ...location.state, agentOverviewList: { query: "", filter: "all" } } },
    );
  }
  const chooseAgent = (item: AgentLike) => {
    closeList();
    props.onSelectAgent(item);
  };
  type Row = Pinnable & { name: string; content: ReactNode };
  const agentRows: Row[] =
    !templatesTab && !plazaTab
      ? [
          ...(filter === "all" || filter === "agents"
            ? agents.map(
                (item): Row => ({
                  kind: "agent",
                  id: item.id || "",
                  name: item.display_name || item.name || "",
                  content: (
                    <button
                      type="button"
                      aria-current={activeID === item.id ? "true" : undefined}
                      className={styles.row}
                      onClick={() => chooseAgent(item)}
                    >
                      <span className={styles.avatar}>
                        <AgentAvatarContent avatar={item.avatar} fallback={item.name?.slice(0, 1) || "A"} />
                      </span>
                      <span className={styles.identity}>
                        <span className={styles.rowName}>
                          <strong>{item.display_name || item.name}</strong>
                          {isManagerAgent(item) ? (
                            <StatusBadge kind="compact" tone="primary" className="shrink-0">
                              {t("managerRoleBadge")}
                            </StatusBadge>
                          ) : null}
                          <span
                            className={styles.agentStatus}
                            data-available={isAgentAvailable(item)}
                            role="img"
                            aria-label={agentAvailabilityStatusLabel(item, t)}
                            title={agentAvailabilityStatusLabel(item, t)}
                          />
                        </span>
                        <small>{agentRoleLabel(item, t)}</small>
                      </span>
                    </button>
                  ),
                }),
              )
            : []),
          ...(filter === "all" || filter === "cloud"
            ? filterCloudAgents(plaza.agents, query).map(
                (item): Row => ({
                  kind: "cloud",
                  id: item.id,
                  name: item.name,
                  content: (
                    <button
                      type="button"
                      aria-current={cloudID === item.id ? "true" : undefined}
                      className={styles.row}
                      onClick={() => {
                        closeList();
                        navigate({
                          pathname: pathForPane({ type: WorkspacePaneTypes.agent }),
                          search: cloudAgentSearch(item.id),
                        });
                      }}
                    >
                      <span className={styles.avatar}>
                        <AgentAvatarContent avatar={item.avatar} fallback={item.name.slice(0, 1)} />
                      </span>
                      <span className={styles.identity}>
                        <span className={styles.rowName}>
                          <strong>{item.name}</strong>
                          <span
                            className={styles.agentStatus}
                            data-available={item.status === "online"}
                            role="img"
                            aria-label={t(item.status === "online" ? "agentPlazaOnline" : "agentPlazaOffline")}
                          />
                          <StatusBadge kind="tag" tone="primary">
                            {t("agentPlazaCloud")}
                          </StatusBadge>
                        </span>
                        <small>{item.description}</small>
                      </span>
                    </button>
                  ),
                }),
              )
            : []),
          ...(filter === "all" || filter === "teams"
            ? teams.map(
                (item): Row => ({
                  kind: "team",
                  id: item.id,
                  name: item.title,
                  content: (
                    <button
                      type="button"
                      aria-current={activeID === item.id ? "true" : undefined}
                      className={styles.row}
                      onClick={() => {
                        closeList();
                        props.onSelectTeam(item);
                      }}
                    >
                      <RoomAvatar
                        members={resolveTeamAvatarMembers(item, props.workerAgentItems, props.usersById)}
                        size={28}
                        showCountBadge={false}
                      />
                      <span className={styles.identity}>
                        <span className={styles.rowName}>
                          <strong>{item.title}</strong>
                          <span className={styles.teamBadge}>{t("iaAgentsTeamBadge")}</span>
                        </span>
                        <small>
                          {t("iaAgentsTeamSummary", {
                            count: teamMemberIDs(item).length,
                            status: teamStatusLabel(item.status, t),
                          })}
                        </small>
                      </span>
                    </button>
                  ),
                }),
              )
            : []),
        ]
      : [];

  function renderPinned(rows: Row[]) {
    const { pinned, rest } = partitionPinned(rows, pins.order);
    const renderRow = (row: Row, isPinned: boolean) => (
      <EntityPinRow
        key={entityPinKey(row)}
        name={row.name}
        pinned={isPinned}
        t={t}
        onToggle={() => {
          if (!isPinned) setPinnedExpanded(true);
          pins.toggle(row);
        }}
      >
        {row.content}
      </EntityPinRow>
    );
    return [
      ...(pinned.length
        ? [
            <EntityPinHeading
              key="pinned-heading"
              expanded={pinnedExpanded}
              onToggle={() => setPinnedExpanded((expanded) => !expanded)}
              t={t}
            />,
          ]
        : []),
      ...(pinnedExpanded ? pinned.map((row) => renderRow(row, true)) : []),
      ...rest.map((row) => renderRow(row, false)),
    ];
  }

  return (
    <section className={styles.page}>
      <PanelHeader className={styles.header}>
        {!plazaTab && !templatesTab ? (
          <Button
            ref={listToggleRef}
            className={styles.listToggle}
            variant="secondaryGray"
            size="sm"
            aria-expanded={listOpen}
            aria-controls="agent-overview-list"
            onClick={() => setListOpen((open) => !open)}
          >
            <List size={16} />
            {t("iaAgentsToggleList")}
          </Button>
        ) : null}
        <div className={styles.tabs} role="tablist" aria-label={t("agentsTab")}>
          <button role="tab" aria-selected={!templatesTab && !plazaTab} onClick={() => selectTab("mine")}>
            {t("iaAgentsMineTab")} <small>{filterCounts.all}</small>
          </button>
          <button role="tab" aria-selected={templatesTab} onClick={() => selectTab("templates")}>
            {t("iaAgentsMarketTab")} {templatesQuery.data !== undefined ? <small>{templates.length}</small> : null}
          </button>
          <button role="tab" aria-selected={plazaTab} onClick={() => selectTab("plaza")}>
            {t("agentPlazaTitle")}{" "}
            <StatusBadge kind="tag" tone="primary">
              {t("agentPlazaCloud")}
            </StatusBadge>{" "}
            {authed && !plaza.loading && !plaza.error ? <small>{plaza.catalog.length}</small> : null}
          </button>
        </div>
        {!templatesTab && !plazaTab ? (
          <div className={styles.actions}>
            <Button variant="secondaryGray" size="sm" onClick={() => void props.onCreateCustomAgent()}>
              <Plus size={14} />
              {t("iaAgentsCreateAgent")}
            </Button>
            <Button variant="secondaryGray" size="sm" onClick={props.onOpenCreateTeam}>
              <Plus size={14} />
              {t("taskEntryCreateTeam")}
            </Button>
          </div>
        ) : null}
      </PanelHeader>
      {plaza.storageError ? (
        <p role="alert" className={styles.emptyList}>
          {t("agentPlazaStorageError")}
        </p>
      ) : null}
      {plazaTab && (!authed || apiErrorCode(plaza.error) === "relay_login_required") ? (
        <AgentPlazaLayout t={t}>
          <div className={styles.loginGate}>
            <LogIn size={20} strokeWidth={1.8} aria-hidden="true" />
            <p>{t("agentPlazaLoginRequired")}</p>
            <Button
              variant="primary"
              size="md"
              disabled={props.authBusy || props.authPending}
              onClick={() => {
                if (props.onRequireOpenCSGAuthentication?.() !== false) void props.onLogin();
              }}
            >
              {t("modelProviderOpenCSGAuthorize")}
            </Button>
          </div>
        </AgentPlazaLayout>
      ) : plazaTab && plaza.loading ? (
        <EmptyState title={t("agentPlazaLoading")} />
      ) : plazaTab && plaza.error ? (
        <EmptyState title={t("agentPlazaLoadFailed")} actions={<Button onClick={plaza.refresh}>{t("retry")}</Button>} />
      ) : plazaTab ? (
        <AgentPlaza
          agents={plaza.catalog}
          probeAvailability
          loginKey={props.authStatus?.logged_in_at || ""}
          renderTemplate={renderCloudTemplate}
          addedIDs={plaza.addedIDs}
          t={t}
          onAdd={(id) => {
            void plaza.add(id);
          }}
          onOpen={(id) =>
            navigate({ pathname: pathForPane({ type: WorkspacePaneTypes.agent }), search: cloudAgentSearch(id) })
          }
        />
      ) : templatesTab ? (
        <>
          <TemplatesMarket
            templates={templates}
            t={t}
            username={templateUsername || ""}
            authed={authed}
            templatesURL={templatesURL}
            query={query}
            searchInput={searchInput}
            searchRef={templateSearchRef}
            filter={marketFilter}
            onFilterChange={setMarketFilter}
            loading={templatesLoading}
            failed={templatesQuery.isError}
            fetching={templatesQuery.isFetching}
            onRetry={() => void templatesQuery.refetch()}
            onOpen={openTemplate}
            onUse={useTemplate}
            renderSignIn={
              <section className={styles.cloudSignIn} aria-label={t("iaTemplateCloudSignIn")}>
                <Cloud className={styles.cloudSignInIcon} size={16} aria-hidden="true" />
                <div>
                  <strong>{t("iaTemplateCloudSignIn")}</strong>
                  <p>{t("iaTemplateCloudSignInHint")}</p>
                </div>
                <Button
                  variant="secondaryGray"
                  size="sm"
                  disabled={props.authBusy || props.authPending}
                  onClick={() => {
                    if (props.onRequireOpenCSGAuthentication?.() !== false) void props.onLogin();
                  }}
                >
                  {t("iaTemplateCloudSignInAction")}
                </Button>
              </section>
            }
          />
          <DialogRoot
            open={Boolean(selectedTemplateID)}
            onOpenChange={(open) => {
              if (!open) closeTemplate();
            }}
          >
            <DialogContent
              className={styles.templatePanel}
              aria-describedby={undefined}
              scrollBody
              overlayClassName={styles.templatePanelBackdrop}
              onCloseAutoFocus={(event) => {
                event.preventDefault();
                const trigger = templateTriggerRef.current;
                templateTriggerRef.current = null;
                if (trigger?.isConnected) trigger.focus();
                else templateSearchRef.current?.focus();
              }}
            >
              <DialogHeader className={styles.templatePanelBar}>
                <DialogCloseButton label={t("close")} title="" variant="tertiaryGray" iconOnly />
                <DialogTitle className={styles.templatePanelTitle}>{t("templateDetailPanel")}</DialogTitle>
              </DialogHeader>
              <DialogBody className={styles.templatePanelBody}>
                {selectedTemplateID === currentTemplateID && currentResourceType === "template" ? (
                  <Suspense fallback={<EmptyState title={t("agentPlazaTemplateLoading")} />}>
                    <HubDetailPane {...controller.hubViewProps} inlineTemplateDetail />
                  </Suspense>
                ) : null}
              </DialogBody>
            </DialogContent>
          </DialogRoot>
        </>
      ) : (
        <div className={styles.split}>
          {listOpen ? (
            <button type="button" className={styles.listBackdrop} aria-label={t("close")} onClick={closeList} />
          ) : null}
          <aside id="agent-overview-list" className={`${styles.list} ${listOpen ? styles.listOpen : ""}`}>
            <div className={styles.listControls}>
              <label className={styles.search}>
                <Search size={15} />
                <TextInput
                  variant="plain"
                  size="sm"
                  aria-label={t("taskEntrySearchTarget")}
                  placeholder={t("taskEntrySearchTarget")}
                  {...searchInput}
                />
              </label>
              <nav className={styles.filters} aria-label={t("agentsTab")}>
                {["all", "agents", "cloud", "teams"].map((value) => (
                  <button
                    key={value}
                    type="button"
                    aria-pressed={filter === value}
                    onClick={() => setListState((state) => ({ ...state, filter: value }))}
                  >
                    {t(value === "agents" ? "agentPlazaLocalAgents" : `taskEntryOverview_${value}`)}{" "}
                    <small>{filterCounts[value]}</small>
                  </button>
                ))}
              </nav>
            </div>
            <div className={styles.listEntries}>{renderPinned(agentRows)}</div>
          </aside>
          <div className={styles.detail}>
            {selectedCloudAgent ? (
              <CloudAgentDetail
                key={`${selectedCloudAgent.connectionID}:${selectedCloudAgent.id}`}
                agent={selectedCloudAgent}
                t={t}
                requestedProfileTab={requestedTab === "connectors" ? "apps" : (requestedTab ?? "profile")}
                onProfileTabChange={(section) => {
                  const next = new URLSearchParams(location.search);
                  if (section === "profile") next.delete("tab");
                  else next.set("tab", section === "apps" ? "connectors" : section);
                  navigate({ pathname: location.pathname, search: `?${next}` });
                }}
                renderTemplate={(repoPath, renderProfileIntro) =>
                  renderCloudTemplate(selectedCloudAgent, repoPath, renderProfileIntro)
                }
                onNewTask={() => navigate(pathForNewCloudTask(selectedCloudAgent.id))}
                onRemove={async () => {
                  if (await plaza.remove(selectedCloudAgent.id))
                    navigate({ pathname: pathForPane({ type: WorkspacePaneTypes.agent }), search: "" });
                }}
              />
            ) : cloudID ? (
              <EmptyState
                title={t("agentPlazaNotAdded")}
                actions={
                  <Button
                    onClick={() =>
                      navigate({
                        pathname: pathForPane({ type: WorkspacePaneTypes.agent }),
                        search: agentPlazaSearch(),
                      })
                    }
                  >
                    {t("agentPlazaTitle")}
                  </Button>
                }
              />
            ) : activeID && controller.activePane.type === "agent" ? (
              <Suspense fallback={null}>
                {agentViewProps ? (
                  <AgentView {...agentViewProps} />
                ) : (
                  <ConversationView {...controller.conversationViewProps} />
                )}
              </Suspense>
            ) : activeID && controller.activePane.type === "team" ? (
              <Suspense fallback={null}>
                <TeamDetailPane {...controller.teamViewProps} />
              </Suspense>
            ) : (
              <AgentOverviewGuide t={t} />
            )}
          </div>
        </div>
      )}
    </section>
  );
}
