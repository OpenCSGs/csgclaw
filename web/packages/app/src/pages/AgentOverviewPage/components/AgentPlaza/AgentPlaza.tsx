import { ScionFavorite, ScionProfile, ScionProfileDialog } from "@/components/business/ScionProfile";
import { apiErrorCode } from "@/api/client";
import type { useScionAgents } from "@/hooks/useScionAgents";
import { matchesScionAgent, scionAgentStatus, scionCloudAgent } from "@/models/scion";
import { CloudRuntimeProfile, cloudRuntimeProfileSections, type CloudProfileSection } from "./CloudRuntimeProfile";
import { RecommendationBadge } from "@/components/business/RecommendationBadge";
import { EntityAvatar, EntityPane } from "@/components/business/EntityDetail";
import { AgentProfileHeader } from "@/components/business/AgentDetails";
import { useEffect, useRef, useState, type ReactNode } from "react";
import { useQueries, useQuery } from "@tanstack/react-query";
import { fetchCloudAgentTemplate, fetchCloudProfile, fetchRelayCatalog } from "@/api/relay";
import { Check, Cloud, MoreHorizontal, Plus, Search } from "lucide-react";
import { AgentAvatarContent } from "@/components/business/AgentAvatar";
import {
  SegmentedControl,
  Select,
  InlineError,
  StatusBadge,
  StatusDot,
  Button,
  DialogBody,
  DialogCloseButton,
  DialogContent,
  DialogHeader,
  DialogRoot,
  DialogTitle,
  DialogTrigger,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuRoot,
  DropdownMenuTrigger,
  EmptyState,
  TextInput,
} from "@/components/ui";
import { filterCloudAgents, type CloudAgent } from "@/models/cloudAgents";
import type { TranslateFn } from "@/models/conversations";
import { AgentOverviewDrawer } from "../AgentOverviewDrawer";
import gridStyles from "../AgentDiscoveryGrid.module.css";
import styles from "./AgentPlaza.module.css";
import profileStyles from "@/components/business/ScionProfile/ScionProfile.module.css";

export function AgentPlazaLayout({
  t,
  children,
  browsing,
}: {
  t: TranslateFn;
  children: ReactNode;
  browsing?: boolean;
}) {
  return (
    <div className={styles.page}>
      <section className={browsing ? styles.summary : styles.intro}>
        <h1>{t("agentPlazaTitle")}</h1>
        {!browsing && <strong>{t("agentPlazaTagline")}</strong>}
        <p>{t("agentPlazaDescription")}</p>
      </section>
      {children}
    </div>
  );
}

type Props = {
  agents: readonly CloudAgent[];
  scion: Pick<ReturnType<typeof useScionAgents>, "data" | "error" | "isPending" | "refetch">;
  probeAvailability?: boolean;
  loginKey?: string;
  addedIDs: readonly string[];
  t: TranslateFn;
  onAdd: (id: string) => void;
  onOpen: (id: string) => void;
  renderTemplate?: (
    agent: CloudAgent,
    repoPath: string,
    renderProfileIntro: (showModel: boolean) => ReactNode,
  ) => ReactNode;
};
const plazaBatchSize = 12;

export function AgentCardDescription({ description, name, t }: { description: string; name: string; t: TranslateFn }) {
  const previewRef = useRef<HTMLParagraphElement>(null);
  const [truncated, setTruncated] = useState(false);
  const content = description.trim();

  useEffect(() => {
    const preview = previewRef.current;
    if (!preview) return;
    const measure = () => setTruncated(preview.scrollHeight > preview.clientHeight);
    measure();
    if (typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(measure);
    observer.observe(preview);
    return () => observer.disconnect();
  }, [content]);

  return (
    <>
      <p ref={previewRef} className={styles.descriptionPreview}>
        {content || t("agentPlazaNoDescription")}
      </p>
      {content && truncated ? (
        <DialogRoot>
          <DialogTrigger asChild>
            <Button
              className={styles.readMore}
              size="sm"
              variant="linkColor"
              aria-label={t("agentPlazaReadDescription")}
              title={t("agentPlazaReadDescription")}
            >
              {t("agentPlazaReadMore")}
            </Button>
          </DialogTrigger>
          <DialogContent aria-describedby={undefined}>
            <DialogHeader>
              <DialogTitle className={styles.descriptionTitle}>{name}</DialogTitle>
              <DialogCloseButton label={t("close")} size="sm" variant="tertiaryGray" iconOnly />
            </DialogHeader>
            <DialogBody>
              <p className={styles.fullDescription}>{content}</p>
            </DialogBody>
          </DialogContent>
        </DialogRoot>
      ) : null}
    </>
  );
}

function AgentPlazaCard({
  agent,
  added,
  t,
  onPreview,
  onAdd,
  onOpen,
}: Pick<Props, "t" | "onAdd" | "onOpen"> & {
  agent: CloudAgent;
  added: boolean;
  onPreview: (trigger: HTMLButtonElement) => void;
}) {
  const remote = agent.scion;
  const status = remote
    ? scionAgentStatus(remote)
    : agent.status === "online"
      ? "agentPlazaOnline"
      : "agentPlazaOffline";
  const available = status === "scionAvailable" || status === "agentPlazaOnline";
  const publisher = remote
    ? [remote.created_by, remote.namespace].filter(Boolean).join(" · ")
    : [agent.creatorName, agent.publisher].filter(Boolean).join(" · ");
  const scope = remote?.repo_scope_policy;
  const open = (event: React.MouseEvent<HTMLButtonElement>) => onPreview(event.currentTarget);

  return (
    <article className={styles.card}>
      <header>
        <span className={styles.avatar}>
          <AgentAvatarContent avatar={agent.avatar} fallback={agent.name.slice(0, 1)} />
        </span>
        <div className={styles.identity}>
          <h2>
            <Button size="sm" variant="linkGray" className={styles.cardPreview} aria-haspopup="dialog" onClick={open}>
              <span className={styles.cardTitle} title={agent.name}>
                {agent.name}
              </span>
            </Button>
            {agent.recommended && <RecommendationBadge label={t("resourceRecommended")} />}
          </h2>
          <span className={styles.publisher} title={publisher}>
            {publisher}
          </span>
        </div>
        <StatusBadge kind="tag" tone={available ? "positive" : "neutral"} className={styles.status}>
          {t(status)}
        </StatusBadge>
      </header>
      <div className={styles.tags}>
        <StatusBadge kind="tag" tone="primary" className={styles.tag}>
          {remote ? "CSGScion" : t("agentPlazaCloud")}
        </StatusBadge>
        {remote && scope ? (
          <>
            <StatusBadge
              kind="tag"
              className={styles.tag}
              title={scope.mode === "namespace_all" ? t("scionScopeAll") : undefined}
            >
              {scope.mode === "selected_repos"
                ? t("scionRemoteRepoCount", { count: scope.repos?.length ?? 0 })
                : t(scope.mode === "namespace_all" ? "agentPlazaNamespaceRepos" : "scionScopeNone")}
            </StatusBadge>
            <StatusBadge kind="tag" className={styles.tag} title={t("scionAvailableSlots")}>
              {t("scionSlots", { count: remote.capacity.schedulable_slots })}
            </StatusBadge>
          </>
        ) : (
          <>
            <StatusBadge kind="tag" className={styles.tag}>
              {t(agent.visibility === "public" ? "agentPlazaVisibilityPublic" : "agentPlazaVisibilityPrivate")}
            </StatusBadge>
            {added && (
              <StatusBadge kind="tag" tone="positive" className={styles.tag}>
                {t("agentPlazaAdded")}
              </StatusBadge>
            )}
          </>
        )}
      </div>
      <AgentCardDescription description={agent.description} name={agent.name} t={t} />
      <footer>
        <Button variant="secondaryGray" size="sm" aria-haspopup="dialog" onClick={open}>
          {t("agentPlazaPreview")}
        </Button>
        {remote ? (
          <ScionFavorite agent={remote} t={t} compact />
        ) : (
          <Button
            variant={added ? "secondaryGray" : "primary"}
            size="sm"
            onClick={() => (added ? onOpen(agent.id) : onAdd(agent.id))}
          >
            {added ? <Check size={14} aria-hidden="true" /> : <Plus size={14} aria-hidden="true" />}
            {t(added ? "agentPlazaOpen" : "agentPlazaAdd")}
          </Button>
        )}
      </footer>
    </article>
  );
}

type PlazaScope = "all" | "public" | "mine";
type PlazaSource = "all" | "scion" | "cloud";

export function AgentPlaza({
  agents,
  scion,
  addedIDs,
  t,
  onAdd,
  onOpen,
  probeAvailability,
  loginKey,
  renderTemplate,
}: Props) {
  const [query, setQuery] = useState("");
  const [scope, setScope] = useState<PlazaScope>("all");
  const [source, setSource] = useState<PlazaSource>("all");
  const [previewID, setPreviewID] = useState("");
  const previewTrigger = useRef<HTMLButtonElement>(null);
  const plazaSearchRef = useRef<HTMLInputElement>(null);

  function openPreview(id: string, trigger: HTMLButtonElement) {
    previewTrigger.current = trigger;
    setPreviewID(id);
  }

  const remote = source === "cloud" ? [] : (scion.data?.agents ?? []);
  const cloud = source === "scion" ? [] : agents;
  const mine = (agent: (typeof remote)[number]) => agent.created_by === scion.data?.owner;
  const ownCount = cloud.filter((agent) => agent.ownedByCurrentUser).length + remote.filter(mine).length;
  const total = cloud.length + remote.length;
  const counts = { all: total, public: total - ownCount, mine: ownCount };
  const inScope = (own: boolean) => scope === "all" || own === (scope === "mine");
  const remoteMatches = remote.filter((agent) => inScope(mine(agent)) && matchesScionAgent(agent, query));
  const matches = filterCloudAgents(
    cloud.filter((agent) => inScope(Boolean(agent.ownedByCurrentUser))),
    query,
  );
  const [limit, setLimit] = useState(plazaBatchSize);
  const shown = probeAvailability ? matches.slice(0, limit) : matches;
  const hasMore = Boolean(probeAvailability && matches.length > limit);
  const loadMoreRef = useRef<HTMLDivElement>(null);
  const batches = [];
  if (probeAvailability) {
    for (let i = 0; i < shown.length; i += plazaBatchSize) {
      batches.push(shown.slice(i, i + plazaBatchSize).map((agent) => agent.id));
    }
  }
  const probes = useQueries({
    queries: batches.map((ids) => ({
      queryKey: ["workspace", "plaza-availability", loginKey, shown[0]?.connectionID, ids],
      queryFn: ({ signal }: { signal: AbortSignal }) => fetchRelayCatalog(signal, undefined, ids),
      staleTime: 30_000,
      refetchInterval: 30_000,
      retry: false,
    })),
  });
  const availability = new Map(
    probes.flatMap((probe) => (probe.data ?? []).map((agent) => [agent.id, agent] as const)),
  );
  useEffect(() => {
    const element = loadMoreRef.current;
    if (!hasMore || !element || typeof IntersectionObserver === "undefined") return;
    const observer = new IntersectionObserver(([entry]) => {
      if (entry?.isIntersecting) {
        observer.disconnect();
        setLimit((current) => current + plazaBatchSize);
      }
    });
    observer.observe(element);
    return () => observer.disconnect();
  }, [hasMore, limit, scope, query, source]);
  const listings = [
    ...remoteMatches.map(scionCloudAgent),
    ...shown.map((agent) => availability.get(agent.id) ?? agent),
  ];
  const preview = listings.find((agent) => agent.id === previewID);
  const scionError = source !== "cloud" && scion.error;
  const scionLoading = source !== "cloud" && scion.isPending;
  return (
    <AgentPlazaLayout t={t} browsing>
      <div className={styles.toolbar}>
        <label className={styles.search}>
          <Search size={15} aria-hidden="true" />
          <TextInput
            ref={plazaSearchRef}
            variant="plain"
            size="sm"
            aria-label={t("agentPlazaSearch")}
            placeholder={t("agentPlazaSearch")}
            value={query}
            onChange={(event) => {
              setQuery(event.target.value);
              setLimit(plazaBatchSize);
            }}
          />
        </label>
        <Select
          size="sm"
          value={source}
          triggerClassName={styles.source}
          triggerProps={{ "aria-label": t("agentPlazaSource") }}
          options={[
            { value: "all", label: t("agentPlazaAllSources") },
            { value: "scion", label: "CSGScion" },
            { value: "cloud", label: "AgenticHub" },
          ]}
          onValueChange={(value) => {
            setSource(value as PlazaSource);
            setLimit(plazaBatchSize);
          }}
        />
        <SegmentedControl
          className={styles.filters}
          label={t("agentPlazaScope")}
          size="sm"
          variant="pill"
          value={scope}
          onChange={(value) => {
            setScope(value);
            setLimit(plazaBatchSize);
          }}
          options={(
            [
              ["all", "taskEntryOverview_all"],
              ["public", "agentPlazaOthers"],
              ["mine", "agentPlazaOwned"],
            ] as const
          ).map(([value, key]) => ({
            value,
            label: (
              <>
                {t(key)} <small>{counts[value]}</small>
              </>
            ),
          }))}
        />
      </div>
      {scionError ? (
        <div className={styles.registryNotice}>
          <InlineError>
            {t(apiErrorCode(scionError) === "scion_account_required" ? "scionLoginHint" : "scionRegistryFailed")}
          </InlineError>
          <Button size="sm" onClick={() => void scion.refetch()}>
            {t("retry")}
          </Button>
        </div>
      ) : null}
      {listings.length > 0 && (
        <div className={gridStyles.grid}>
          {listings.map((agent) => (
            <AgentPlazaCard
              key={agent.id}
              agent={agent}
              added={agent.scion?.favorite ?? addedIDs.includes(agent.id)}
              t={t}
              onPreview={(trigger) => openPreview(agent.id, trigger)}
              onAdd={onAdd}
              onOpen={onOpen}
            />
          ))}
        </div>
      )}
      {scionLoading && <p role="status">{t("loading")}</p>}
      {hasMore ? (
        <div ref={loadMoreRef}>
          <Button size="sm" variant="secondaryGray" onClick={() => setLimit((current) => current + plazaBatchSize)}>
            {t("agentPlazaLoadMore")}
          </Button>
        </div>
      ) : null}
      {!listings.length && !scionLoading && !scionError ? (
        <EmptyState
          title={t("workspaceSearchNoResults")}
          description={t(scope === "mine" && !query ? "agentPlazaMineEmpty" : "agentPlazaSearchHint")}
          actions={
            scope === "mine" ? (
              <Button
                variant="primary"
                size="md"
                onClick={() => {
                  setScope("all");
                  setSource("all");
                  setLimit(plazaBatchSize);
                  setQuery("");
                }}
              >
                {t("agentPlazaBrowsePublic")}
              </Button>
            ) : undefined
          }
        />
      ) : null}
      {preview?.scion && (
        <ScionProfileDialog open onClose={() => setPreviewID("")} trigger={previewTrigger.current ?? undefined} t={t}>
          <ScionProfile agent={preview.scion} t={t} />
        </ScionProfileDialog>
      )}
      <AgentOverviewDrawer
        open={Boolean(preview && !preview.scion)}
        onClose={() => setPreviewID("")}
        title={t("agentProfileTab")}
        closeLabel={t("close")}
        triggerRef={previewTrigger}
        fallbackFocusRef={plazaSearchRef}
        bodyClassName={profileStyles.previewBody}
      >
        {preview && !preview.scion ? (
          <CloudAgentDetail
            key={preview.id}
            agent={preview}
            t={t}
            renderTemplate={renderTemplate ? (repoPath, intro) => renderTemplate(preview, repoPath, intro) : undefined}
          />
        ) : null}
      </AgentOverviewDrawer>
    </AgentPlazaLayout>
  );
}

export function AgentPlazaMetadata({
  agent,
  t,
  showModel = true,
}: {
  agent: CloudAgent;
  t: TranslateFn;
  showModel?: boolean;
}) {
  return (
    <dl className={styles.metadata}>
      {agent.creatorName ? (
        <div>
          <dt>{t("agentPlazaSource")}</dt>
          <dd>{agent.creatorName}</dd>
        </div>
      ) : null}
      <div>
        <dt>{t("agentPlazaPublisher")}</dt>
        <dd>{agent.publisher}</dd>
      </div>
      {showModel && agent.modelID ? (
        <div>
          <dt>{t("agentPlazaInstanceModel")}</dt>
          <dd>{agent.modelID}</dd>
        </div>
      ) : null}
    </dl>
  );
}

export function CloudAgentDetail({
  agent,
  t,
  requestedProfileTab,
  onProfileTabChange,
  onNewTask,
  onRemove,
  renderTemplate,
}: {
  agent: CloudAgent;
  t: TranslateFn;
  requestedProfileTab?: string;
  onProfileTabChange?: (section: CloudProfileSection) => void;
  onNewTask?: () => void;
  onRemove?: () => void;
  renderTemplate?: (repoPath: string, renderProfileIntro: (showModel: boolean) => ReactNode) => ReactNode;
}) {
  const [activeSection, setActiveSection] = useState<CloudProfileSection>("profile");
  const section =
    cloudRuntimeProfileSections.find((item) => item.id === (requestedProfileTab ?? activeSection))?.id ?? "profile";
  const online = agent.status === "online";
  const runtimeProfile =
    agent.cloudReadAvailable === true && ["csgclaw", "csgclaw-workspace"].includes(agent.type ?? "");
  const liveProfile = useQuery({
    queryKey: ["cloud-runtime-profile", agent.connectionID, agent.id],
    queryFn: ({ signal }) => fetchCloudProfile(agent, signal),
    enabled: runtimeProfile && (section === "profile" || section === "instructions"),
    retry: false,
  });
  const description = runtimeProfile && liveProfile.isSuccess ? liveProfile.data.description : agent.description;
  const template = useQuery({
    queryKey: ["cloud-agent-template", agent.connectionID, agent.id],
    queryFn: ({ signal }) => fetchCloudAgentTemplate(agent, signal),
    enabled: Boolean(renderTemplate) && !runtimeProfile && agent.publisher === "Agentichub" && !agent.templateRepoPath,
    staleTime: 60_000,
    retry: false,
  });
  const repoPath = runtimeProfile || !renderTemplate ? undefined : agent.templateRepoPath || template.data?.repo_path;
  const renderProfileIntro = (showModel: boolean) => (
    <div className="profile-editor-shell agent-page-editor">
      {agent.description ? (
        <section className={styles.profileDescription} aria-labelledby="cloud-agent-description-heading">
          <h3 id="cloud-agent-description-heading">{t("agentDescription")}</h3>
          <p>{agent.description}</p>
        </section>
      ) : null}
      <p className={styles.cloudHint}>{t("agentPlazaCloudHint")}</p>
      <AgentPlazaMetadata agent={agent} t={t} showModel={showModel} />
    </div>
  );
  return (
    <EntityPane className={"agent-detail-pane"}>
      <div className="agent-profile-fixed-header">
        <AgentProfileHeader
          avatar={
            <EntityAvatar>
              <AgentAvatarContent avatar={agent.avatar} fallback={agent.name.slice(0, 1)} />
            </EntityAvatar>
          }
          title={
            <>
              <h1 className={profileStyles.profileTitle} title={agent.name}>
                {agent.name}
              </h1>
              <StatusDot online={online} className={profileStyles.availabilityDot} />
              <StatusBadge tone={online ? "positive" : "neutral"} className={profileStyles.badge}>
                {t(online ? "agentPlazaOnline" : "agentPlazaOffline")}
              </StatusBadge>
              <StatusBadge kind="tag" tone="primary" className={profileStyles.badge}>
                <Cloud size={14} aria-hidden="true" />
                {t("agentPlazaCloud")}
              </StatusBadge>
            </>
          }
          description={
            description ? (
              <div className="entity-description-display-copy" title={description}>
                {description}
              </div>
            ) : null
          }
          actions={
            onNewTask && onRemove ? (
              <>
                <Button variant="primary" size="md" onClick={onNewTask}>
                  {t("agentStartTask")}
                </Button>
                <DropdownMenuRoot>
                  <DropdownMenuTrigger asChild>
                    <Button variant="secondaryGray" size="md" className="agent-actions-menu-trigger">
                      <MoreHorizontal aria-hidden="true" size={18} strokeWidth={2} />
                      <span>{t("agentMoreActions")}</span>
                    </Button>
                  </DropdownMenuTrigger>
                  <DropdownMenuContent aria-label={t("agentMoreActions")}>
                    <DropdownMenuItem onSelect={onRemove}>{t("agentPlazaRemove")}</DropdownMenuItem>
                  </DropdownMenuContent>
                </DropdownMenuRoot>
              </>
            ) : undefined
          }
        />
        {runtimeProfile ? (
          <nav className="agent-profile-section-nav" aria-label={t("agentProfileSectionNavLabel")}>
            {cloudRuntimeProfileSections.map((tab) => (
              <button
                key={tab.id}
                type="button"
                className={`agent-profile-section-tab ${section === tab.id ? "active" : ""}`.trim()}
                aria-current={section === tab.id ? "location" : undefined}
                aria-controls={`agent-profile-${tab.id}`}
                onClick={() => {
                  setActiveSection(tab.id);
                  onProfileTabChange?.(tab.id);
                }}
              >
                {t(tab.label)}
              </button>
            ))}
          </nav>
        ) : !repoPath ? (
          <div className="agent-profile-section-nav">
            <h2 className={`agent-profile-section-tab active ${profileStyles.profileLabel}`}>{t("agentProfileTab")}</h2>
          </div>
        ) : null}
      </div>
      <div className="agent-profile-scroll-region">
        {runtimeProfile ? (
          <CloudRuntimeProfile agent={agent} t={t} section={section} />
        ) : repoPath && renderTemplate ? (
          renderTemplate(repoPath, renderProfileIntro)
        ) : (
          <>
            {renderProfileIntro(true)}
            {renderTemplate && agent.publisher === "Agentichub" && template.isPending ? (
              <p role="status">{t("agentPlazaTemplateLoading")}</p>
            ) : template.isError ? (
              <p>
                {t("agentPlazaTemplateFailed")}{" "}
                <Button variant="tertiaryGray" size="sm" onClick={() => void template.refetch()}>
                  {t("retry")}
                </Button>
              </p>
            ) : null}
          </>
        )}
      </div>
    </EntityPane>
  );
}
