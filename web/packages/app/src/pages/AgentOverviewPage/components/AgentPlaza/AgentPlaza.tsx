import { CloudRuntimeProfile, cloudRuntimeProfileSections, type CloudProfileSection } from "./CloudRuntimeProfile";
import { RecommendationBadge } from "@/components/business/RecommendationBadge";
import { EntityAvatar, EntityPane } from "@/components/business/EntityDetail";
import { AgentProfileHeader } from "@/components/business/AgentDetails";
import { useEffect, useRef, useState, type ReactNode } from "react";
import { useQueries, useQuery } from "@tanstack/react-query";
import { fetchCloudAgentTemplate, fetchCloudProfile, fetchRelayCatalog } from "@/api/relay";
import { Check, Cloud, MoreHorizontal, Plus, Search, Sparkles } from "lucide-react";
import { AgentAvatarContent } from "@/components/business/AgentAvatar";
import {
  StatusBadge,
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
import styles from "./AgentPlaza.module.css";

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
};
const plazaBatchSize = 12;
const plazaScopes = {
  all: "taskEntryOverview_all",
  public: "agentPlazaPublishedByOthers",
  mine: "agentPlazaPublishedByMe",
} as const;
type PlazaScope = keyof typeof plazaScopes;

function agentScope(agent: CloudAgent) {
  return agent.ownedByCurrentUser ? "mine" : "public";
}

function AgentCardDescription({ description, name, t }: { description: string; name: string; t: TranslateFn }) {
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
            <Button size="sm" variant="linkColor">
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

export function AgentPlaza({ agents, addedIDs, t, onAdd, onOpen, probeAvailability, loginKey }: Props) {
  const [query, setQuery] = useState("");
  const [scope, setScope] = useState<PlazaScope>("all");
  const mineCount = agents.filter((agent) => agentScope(agent) === "mine").length;
  const counts = { all: agents.length, public: agents.length - mineCount, mine: mineCount };
  const scopedAgents = scope === "all" ? agents : agents.filter((agent) => agentScope(agent) === scope);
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
  const sections = (scope === "all" ? (["public", "mine"] as const) : [scope]).map((value) => ({
    scope: value,
    agents: scope === "all" ? shown.filter((agent) => agentScope(agent) === value) : shown,
  }));
  return (
    <AgentPlazaLayout t={t}>
      <div className={styles.toolbar}>
        <label className={styles.search}>
          <Search size={15} aria-hidden="true" />
          <TextInput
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
        <nav className={styles.filters} aria-label={t("agentPlazaScope")}>
          {(["all", "public", "mine"] as const).map((value) => (
            <button
              key={value}
              type="button"
              aria-pressed={scope === value}
              onClick={() => {
                setScope(value);
                setLimit(plazaBatchSize);
              }}
            >
              {t(plazaScopes[value])} <small>{counts[value]}</small>
            </button>
          ))}
        </nav>
      </div>
      <div className={styles.sections}>
        {sections
          .filter((section) => section.agents.length)
          .map((section) => (
            <section key={section.scope} className={styles.section} aria-label={t(plazaScopes[section.scope])}>
              <h2>
                {t(plazaScopes[section.scope])} <small>{section.agents.length}</small>
              </h2>
              <div className={styles.grid}>
                {section.agents.map((item) => {
                  const agent = availability.get(item.id) ?? item;
                  return (
                    <article className={styles.card} key={agent.id}>
                      <header>
                        <span className={styles.avatar}>
                          <AgentAvatarContent avatar={agent.avatar} fallback={agent.name.slice(0, 1)} />
                        </span>
                        <div className={styles.identity}>
                          <h3>
                            {agent.name}
                            {agent.recommended ? <RecommendationBadge label={t("resourceRecommended")} /> : null}
                          </h3>
                        </div>
                        <span className={styles.status} data-online={agent.status === "online"}>
                          {t(agent.status === "online" ? "agentPlazaOnline" : "agentPlazaOffline")}
                        </span>
                      </header>
                      <div className={styles.tags}>
                        <span>
                          <Cloud size={12} />
                          {t("agentPlazaCloud")}
                        </span>
                        <span>
                          {t(agent.visibility === "public" ? "agentPlazaVisibilityPublic" : "agentPlazaPrivate")}
                        </span>
                        {addedIDs.includes(agent.id) ? (
                          <span>
                            <Check size={12} />
                            {t("agentPlazaAdded")}
                          </span>
                        ) : null}
                      </div>
                      <AgentCardDescription description={agent.description} name={agent.name} t={t} />
                      <AgentPlazaMetadata agent={agent} t={t} />
                      <footer>
                        <Button
                          variant={addedIDs.includes(agent.id) ? "secondaryGray" : "primary"}
                          size="sm"
                          onClick={() => (addedIDs.includes(agent.id) ? onOpen(agent.id) : onAdd(agent.id))}
                        >
                          {addedIDs.includes(agent.id) ? <Check size={14} /> : <Plus size={14} />}
                          {t(addedIDs.includes(agent.id) ? "agentPlazaOpen" : "agentPlazaAdd")}
                        </Button>
                      </footer>
                    </article>
                  );
                })}
              </div>
            </section>
          ))}
      </div>
      {hasMore ? (
        <div ref={loadMoreRef}>
          <Button size="sm" variant="secondaryGray" onClick={() => setLimit((current) => current + plazaBatchSize)}>
            {t("agentPlazaLoadMore")}
          </Button>
        </div>
      ) : null}
      {!shown.length ? (
        <EmptyState
          title={t("workspaceSearchNoResults")}
          description={t(scope === "mine" && !query ? "agentPlazaMineEmpty" : "agentPlazaSearchHint")}
          actions={
            scope === "mine" ? (
              <Button
                variant="primary"
                size="md"
                onClick={() => {
                  setScope("public");
                  setLimit(plazaBatchSize);
                  setQuery("");
                }}
              >
                {t("agentPlazaBrowseOthers")}
              </Button>
            ) : undefined
          }
        />
      ) : null}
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
  onNewTask: () => void;
  onRemove: () => void;
  renderTemplate: (repoPath: string, renderProfileIntro: (showModel: boolean) => ReactNode) => ReactNode;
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
    enabled: !runtimeProfile && agent.publisher === "Agentichub" && !agent.templateRepoPath,
    staleTime: 60_000,
    retry: false,
  });
  const repoPath = runtimeProfile ? undefined : agent.templateRepoPath || template.data?.repo_path;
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
              <h1 className={styles.profileTitle} title={agent.name}>
                {agent.name}
              </h1>
              <span className={`agent-status-dot ${online ? "online" : ""}`} aria-hidden="true" />
              <StatusBadge tone={online ? "positive" : "neutral"} className={`${online ? "online" : ""}`}>
                {t(online ? "agentPlazaOnline" : "agentPlazaOffline")}
              </StatusBadge>
              <span className={styles.cloudLabel}>
                <Cloud size={14} aria-hidden="true" />
                {t("agentPlazaCloud")}
              </span>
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
            <h2 className={`agent-profile-section-tab active ${styles.profileLabel}`}>{t("agentProfileTab")}</h2>
          </div>
        ) : null}
      </div>
      <div className="agent-profile-scroll-region">
        {runtimeProfile ? (
          <CloudRuntimeProfile agent={agent} t={t} section={section} />
        ) : repoPath ? (
          renderTemplate(repoPath, renderProfileIntro)
        ) : (
          <>
            {renderProfileIntro(true)}
            {agent.publisher === "Agentichub" && template.isPending ? (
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
