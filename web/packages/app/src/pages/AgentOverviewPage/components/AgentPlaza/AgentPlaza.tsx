import { ScionPlaza } from "./ScionPlaza";
import { useScionAgents } from "@/hooks/useScionAgents";
import { matchesScionAgent } from "@/models/scion";
import { CloudRuntimeProfile, cloudRuntimeProfileSections, type CloudProfileSection } from "./CloudRuntimeProfile";
import { RecommendationBadge } from "@/components/business/RecommendationBadge";
import { EntityAvatar, EntityPane } from "@/components/business/EntityDetail";
import { AgentProfileHeader } from "@/components/business/AgentDetails";
import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { useQueries, useQuery } from "@tanstack/react-query";
import { fetchCloudAgentTemplate, fetchCloudProfile, fetchRelayCatalog } from "@/api/relay";
import { Check, Cloud, MoreHorizontal, Plus, Search, Sparkles } from "lucide-react";
import { AgentAvatarContent } from "@/components/business/AgentAvatar";
import {
  SegmentedControl,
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

export function AgentPlazaLayout({ t, children }: { t: TranslateFn; children: ReactNode }) {
  return (
    <div className={styles.page}>
      <section className={styles.intro}>
        <h1>
          <Sparkles size={21} />
          {t("agentPlazaTitle")}
        </h1>
        <strong>{t("agentPlazaTagline")}</strong>
        <p>{t("agentPlazaDescription")}</p>
      </section>
      {children}
    </div>
  );
}

type Props = {
  agents: readonly CloudAgent[];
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
    <div className={styles.description}>
      <p ref={previewRef} className={styles.descriptionPreview}>
        {content || t("agentPlazaNoDescription")}
      </p>
      {content && truncated ? (
        <DialogRoot>
          <DialogTrigger asChild>
            <Button className={styles.cardAction} size="sm" variant="linkColor">
              {t("agentPlazaReadDescription")}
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
    </div>
  );
}

type PlazaScope = "all" | "public" | "mine";

export function AgentPlaza({ agents, addedIDs, t, onAdd, onOpen, probeAvailability, loginKey, renderTemplate }: Props) {
  const [query, setQuery] = useState("");
  const [scope, setScope] = useState<PlazaScope>("all");
  const [previewID, setPreviewID] = useState("");
  const previewTrigger = useRef<HTMLButtonElement>(null);
  const plazaSearchRef = useRef<HTMLInputElement>(null);

  function openPreview(id: string, trigger: HTMLButtonElement) {
    previewTrigger.current = trigger;
    setPreviewID(id);
  }

  const scion = useScionAgents();
  const remote = scion.data?.agents ?? [];
  const mine = (a: (typeof remote)[number]) => a.created_by === scion.data?.owner;
  const filtered = remote.filter(
    (a) => (scope === "all" || mine(a) === (scope === "mine")) && matchesScionAgent(a, query),
  );
  const counts: Record<PlazaScope, number> = {
    all: agents.length + remote.length,
    public: agents.filter((agent) => !agent.ownedByCurrentUser).length + remote.filter((a) => !mine(a)).length,
    mine: agents.filter((agent) => agent.ownedByCurrentUser).length + remote.filter(mine).length,
  };
  const scopedAgents = agents.filter((agent) => {
    if (scope === "mine") return agent.ownedByCurrentUser;
    if (scope === "public") return !agent.ownedByCurrentUser;
    return true;
  });
  const matches = filterCloudAgents(scopedAgents, query);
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
  }, [hasMore, limit, scope, query]);
  const sections = useMemo(() => {
    if (scope === "mine") return [{ key: "mine" as const, titleKey: "agentPlazaOwned", agents: shown }];
    if (scope === "public") return [{ key: "public" as const, titleKey: "agentPlazaOthers", agents: shown }];
    return [
      {
        key: "public" as const,
        titleKey: "agentPlazaOthers",
        agents: shown.filter((agent) => !agent.ownedByCurrentUser),
      },
      {
        key: "mine" as const,
        titleKey: "agentPlazaOwned",
        agents: shown.filter((agent) => agent.ownedByCurrentUser),
      },
    ];
  }, [scope, shown]);

  const preview = previewID && (availability.get(previewID) ?? agents.find((agent) => agent.id === previewID));

  return (
    <AgentPlazaLayout t={t}>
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
      <ScionPlaza agents={filtered} t={t} error={scion.error} retry={() => void scion.refetch()} />
      {shown.length ? (
        <div className={styles.sections}>
          {sections.map((section) =>
            section.agents.length ? (
              <section key={section.key} className={styles.section} aria-label={t(section.titleKey)}>
                <h2>
                  {t(section.titleKey)}
                  <StatusBadge kind="tag" className={profileStyles.badge}>
                    {section.agents.length}
                  </StatusBadge>
                </h2>
                <div className={gridStyles.grid}>
                  {section.agents.map((item) => {
                    const agent = availability.get(item.id) ?? item;
                    const added = addedIDs.includes(agent.id);
                    return (
                      <article className={styles.card} key={agent.id}>
                        <header>
                          <span className={styles.avatar}>
                            <AgentAvatarContent avatar={agent.avatar} fallback={agent.name.slice(0, 1)} />
                          </span>
                          <div className={styles.identity}>
                            <h2>
                              <button
                                type="button"
                                className={styles.cardPreview}
                                aria-haspopup="dialog"
                                onClick={(event) => openPreview(agent.id, event.currentTarget)}
                              >
                                <span className={styles.cardTitle}>{agent.name}</span>
                              </button>
                              {agent.recommended ? <RecommendationBadge label={t("resourceRecommended")} /> : null}
                            </h2>
                          </div>
                          <StatusBadge
                            tone={agent.status === "online" ? "positive" : "neutral"}
                            className={profileStyles.badge}
                          >
                            {t(agent.status === "online" ? "agentPlazaOnline" : "agentPlazaOffline")}
                          </StatusBadge>
                        </header>
                        <div className={styles.tags}>
                          <StatusBadge kind="tag" tone="primary" className={profileStyles.badge}>
                            <Cloud size={12} aria-hidden="true" />
                            {t("agentPlazaCloud")}
                          </StatusBadge>
                          <StatusBadge kind="tag" className={profileStyles.badge}>
                            {t(
                              agent.visibility === "public"
                                ? "agentPlazaVisibilityPublic"
                                : "agentPlazaVisibilityPrivate",
                            )}
                          </StatusBadge>
                          {added ? (
                            <StatusBadge kind="tag" tone="positive" className={profileStyles.badge}>
                              <Check size={12} aria-hidden="true" />
                              {t("agentPlazaAdded")}
                            </StatusBadge>
                          ) : null}
                        </div>
                        <AgentCardDescription description={agent.description} name={agent.name} t={t} />
                        <AgentPlazaMetadata agent={agent} t={t} />
                        <footer>
                          {!added ? (
                            <Button
                              variant="secondaryGray"
                              size="sm"
                              className={styles.cardAction}
                              aria-haspopup="dialog"
                              onClick={(event) => openPreview(agent.id, event.currentTarget)}
                            >
                              {t("agentPlazaPreview")}
                            </Button>
                          ) : null}
                          <Button
                            className={styles.cardAction}
                            variant={added ? "secondaryGray" : "primary"}
                            size="sm"
                            onClick={() => (added ? onOpen(agent.id) : onAdd(agent.id))}
                          >
                            {added ? <Check size={14} aria-hidden="true" /> : <Plus size={14} aria-hidden="true" />}
                            {t(added ? "agentPlazaOpen" : "agentPlazaAdd")}
                          </Button>
                        </footer>
                      </article>
                    );
                  })}
                </div>
              </section>
            ) : null,
          )}
        </div>
      ) : null}
      {hasMore ? (
        <div ref={loadMoreRef}>
          <Button size="sm" variant="secondaryGray" onClick={() => setLimit((current) => current + plazaBatchSize)}>
            {t("agentPlazaLoadMore")}
          </Button>
        </div>
      ) : null}
      {!shown.length && !filtered.length && !scion.isPending ? (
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
      <AgentOverviewDrawer
        open={Boolean(preview)}
        onClose={() => setPreviewID("")}
        title={t("agentProfileTab")}
        closeLabel={t("close")}
        triggerRef={previewTrigger}
        fallbackFocusRef={plazaSearchRef}
        bodyClassName={profileStyles.previewBody}
      >
        {preview ? (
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
