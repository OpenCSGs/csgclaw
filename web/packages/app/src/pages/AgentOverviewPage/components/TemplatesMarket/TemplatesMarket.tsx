import { AgentAvatarImage } from "@/components/business/AgentAvatar";
import { RecommendationBadge } from "@/components/business/RecommendationBadge";
import { Button, EmptyState, InlineError, LinkButton, SegmentedControl, StatusBadge, TextInput } from "@/components/ui";
import { formatRuntimeKindLabel } from "@/models/agents";
import type { TranslateFn } from "@/models/conversations";
import type { HubTemplate } from "@/models/hubWorkspace";
import { isCloudTemplate, templateAvatar, templateCategory, type TemplateCategory } from "@/models/templateGroups";
import { defaultAgentAvatar } from "@/shared/avatarOptions";
import { Cloud, ExternalLink, Layers, LoaderCircle, Search, Sparkles } from "lucide-react";
import { useMemo, type ComponentProps, type ReactNode, type Ref } from "react";
import gridStyles from "../AgentDiscoveryGrid.module.css";
import styles from "./TemplatesMarket.module.css";

export type TemplatesMarketFilter = "all" | "official" | "third" | "mine" | "local";

const TEMPLATES_MARKET_FILTERS: readonly TemplatesMarketFilter[] = ["all", "official", "third", "mine", "local"];

const filterLabelKeys: Record<TemplatesMarketFilter, string> = {
  all: "taskEntryOverview_all",
  local: "templatesMarketFilterLocal",
  official: "templatesMarketFilterOfficial",
  third: "templatesMarketFilterThird",
  mine: "templatesMarketFilterMine",
};

const categoryLabelKeys: Record<TemplateCategory, string> = {
  local: "templatesMarketFilterLocal",
  cloudOfficial: "templatesMarketFilterOfficial",
  cloudThird: "templatesMarketFilterThird",
  cloudMine: "templatesMarketFilterMine",
};

const sectionOrder: readonly TemplateCategory[] = ["cloudOfficial", "cloudThird", "cloudMine", "local"];

const sectionTitleKeys: Record<TemplateCategory, string> = {
  local: "templatesMarketSectionLocal",
  cloudOfficial: "templatesMarketSectionCloudOfficial",
  cloudThird: "templatesMarketSectionCloudThird",
  cloudMine: "templatesMarketSectionCloudMine",
};

function matchesFilter(template: HubTemplate, filter: TemplatesMarketFilter, username: string): boolean {
  const category = templateCategory(template, username);
  switch (filter) {
    case "local":
      return category === "local";
    case "official":
      return category === "cloudOfficial";
    case "third":
      return category === "cloudThird";
    case "mine":
      return category === "cloudMine";
    default:
      return true;
  }
}

function templateTags(template: HubTemplate): string[] {
  return [...new Set((template.tags ?? []).map((tag) => tag.trim()).filter(Boolean))];
}

function TemplateCard({
  template,
  username,
  t,
  onOpen,
  onUse,
}: {
  template: HubTemplate;
  username: string;
  t: TranslateFn;
  onOpen: () => void;
  onUse: () => void;
}) {
  const name = template.display_name?.trim() || template.name || template.id || "";
  const category = templateCategory(template, username);
  const tags = templateTags(template).slice(0, 3);
  return (
    <article className={styles.card} data-category={category}>
      <button type="button" className={styles.cardMain} onClick={onOpen}>
        <span className={styles.avatar} aria-hidden="true">
          <AgentAvatarImage avatar={templateAvatar(template) || defaultAgentAvatar()} />
        </span>
        <span className={styles.identity}>
          <span className={styles.titleRow}>
            <strong>{name}</strong>
            {template.recommended ? <RecommendationBadge label={t("resourceRecommended")} /> : null}
          </span>
          <span className={styles.description}>{template.description || t("agentPlazaNoDescription")}</span>
        </span>
      </button>
      <div className={styles.meta}>
        <StatusBadge kind="tag" tone={category === "local" ? "neutral" : "primary"} className={styles.badge}>
          {isCloudTemplate(template) ? <Cloud size={12} aria-hidden="true" /> : <Layers size={12} aria-hidden="true" />}
          {t(categoryLabelKeys[category])}
        </StatusBadge>
        <StatusBadge kind="tag" className={styles.badge}>
          {template.template_type === "team" ? t("templateTypeTeam") : formatRuntimeKindLabel(template.runtime_kind, t)}
        </StatusBadge>
        {tags.map((tag) => (
          <StatusBadge key={tag} kind="tag" className={styles.badge}>
            {tag}
          </StatusBadge>
        ))}
      </div>
      <footer className={styles.cardFooter}>
        <Button size="sm" variant="secondaryGray" onClick={onOpen}>
          {t("templatesMarketDetail")}
        </Button>
        <Button size="sm" variant="primary" onClick={onUse}>
          {t(template.template_type === "team" ? "templatesMarketCreateTeam" : "templatesMarketCreate")}
        </Button>
      </footer>
    </article>
  );
}

function Banner({ t }: { t: TranslateFn }) {
  return (
    <section className={styles.banner} aria-label={t("iaAgentsMarketTab")}>
      <h1>
        <Sparkles size={21} aria-hidden="true" />
        {t("iaAgentsMarketTab")}
      </h1>
      <strong>{t("templatesMarketTagline")}</strong>
      <p>{t("templatesMarketDescription")}</p>
    </section>
  );
}

type Props = {
  templates: readonly HubTemplate[];
  t: TranslateFn;
  username: string;
  authed: boolean;
  templatesURL: string;
  query: string;
  searchRef: Ref<HTMLInputElement>;
  searchInput: Pick<ComponentProps<typeof TextInput>, "value" | "onChange" | "onCompositionStart" | "onCompositionEnd">;
  filter: TemplatesMarketFilter;
  onFilterChange: (value: TemplatesMarketFilter) => void;
  loading: boolean;
  failed: boolean;
  fetching: boolean;
  onRetry: () => void;
  onOpen: (template: HubTemplate) => void;
  onUse: (template: HubTemplate) => void;
  renderSignIn?: ReactNode;
};

export function TemplatesMarket({
  templates,
  t,
  username,
  authed,
  templatesURL,
  query,
  searchRef,
  searchInput,
  filter,
  onFilterChange,
  loading,
  failed,
  fetching,
  onRetry,
  onOpen,
  onUse,
  renderSignIn,
}: Props) {
  const counts = useMemo(() => {
    const counts: Record<TemplatesMarketFilter, number> = { all: 0, official: 0, third: 0, mine: 0, local: 0 };
    for (const template of templates) {
      counts.all += 1;
      for (const key of TEMPLATES_MARKET_FILTERS) {
        if (key !== "all" && matchesFilter(template, key, username)) counts[key] += 1;
      }
    }
    return counts;
  }, [templates, username]);

  const keyword = query.trim().toLowerCase();
  const shown = useMemo(
    () =>
      templates.filter((template) => {
        if (!matchesFilter(template, filter, username)) return false;
        if (!keyword) return true;
        return [
          template.display_name,
          template.name,
          template.id,
          template.description,
          template.runtime_kind,
          ...templateTags(template),
        ]
          .filter(Boolean)
          .join(" ")
          .toLowerCase()
          .includes(keyword);
      }),
    [templates, filter, keyword, username],
  );

  const grouped = useMemo(() => {
    const map = new Map<TemplateCategory, HubTemplate[]>();
    for (const template of shown) {
      const category = templateCategory(template, username);
      const list = map.get(category) ?? [];
      list.push(template);
      map.set(category, list);
    }
    return map;
  }, [shown, username]);

  return (
    <div className={styles.page}>
      <Banner t={t} />

      <div className={styles.toolbar}>
        <label className={styles.search}>
          <Search size={15} aria-hidden="true" />
          <TextInput
            ref={searchRef}
            variant="plain"
            size="sm"
            aria-label={t("templatesMarketSearch")}
            placeholder={t("templatesMarketSearch")}
            {...searchInput}
          />
        </label>
        <SegmentedControl
          className={styles.filters}
          label={t("iaAgentsMarketTab")}
          size="sm"
          variant="pill"
          value={filter}
          onChange={onFilterChange}
          options={TEMPLATES_MARKET_FILTERS.map((value) => ({
            value,
            disabled: value === "mine" && !authed,
            label: (
              <>
                {t(filterLabelKeys[value])} <small>{counts[value]}</small>
              </>
            ),
          }))}
        />
        <div className={styles.toolbarActions}>
          {fetching && !loading ? (
            <span className={styles.refreshing} role="status">
              <LoaderCircle size={13} aria-hidden="true" />
              {t("iaTemplatesRefreshing")}
            </span>
          ) : null}
          {templatesURL ? (
            <LinkButton
              variant="linkColor"
              size="sm"
              href={templatesURL}
              target="_blank"
              rel="noopener noreferrer"
              title={t("iaTemplateManageOnHubHint")}
            >
              <ExternalLink size={14} aria-hidden="true" />
              {t("iaTemplateManageOnHub")}
            </LinkButton>
          ) : null}
        </div>
      </div>

      {failed && templates.length ? (
        <InlineError className={styles.errorStrip} role="alert">
          <span>{t("iaTemplatesRefreshFailed")}</span>
          <Button size="sm" onClick={onRetry}>
            {t("retry")}
          </Button>
        </InlineError>
      ) : null}

      {failed && !templates.length ? (
        <EmptyState
          title={t("iaTemplatesLoadFailed")}
          description={t("iaTemplatesRetryHint")}
          actions={
            <Button size="sm" onClick={onRetry}>
              {t("retry")}
            </Button>
          }
        />
      ) : loading && !templates.length ? (
        <div className={gridStyles.grid} aria-busy="true" role="status">
          <span className="sr-only">{t("iaTemplatesLoading")}</span>
          {[0, 1, 2, 3, 4, 5].map((index) => (
            <span key={index} className={styles.skeletonCard} />
          ))}
        </div>
      ) : !shown.length && !fetching ? (
        <EmptyState
          title={keyword ? t("workspaceSearchNoResults") : t("templatesMarketEmpty")}
          description={keyword ? t("iaTemplatesSearchHint") : t("templatesMarketEmptyHint")}
        />
      ) : (
        <div className={styles.sections}>
          {sectionOrder.map((category) => {
            const items = grouped.get(category) ?? [];
            if (!items.length) return null;
            return (
              <section key={category} className={styles.section} aria-label={t(sectionTitleKeys[category])}>
                <h2>
                  {t(sectionTitleKeys[category])}
                  <StatusBadge kind="tag" className={styles.badge}>
                    {items.length}
                  </StatusBadge>
                </h2>
                <div className={gridStyles.grid}>
                  {items.map((template) => (
                    <TemplateCard
                      key={template.id}
                      template={template}
                      username={username}
                      t={t}
                      onOpen={() => onOpen(template)}
                      onUse={() => onUse(template)}
                    />
                  ))}
                </div>
              </section>
            );
          })}
        </div>
      )}

      {!authed && filter !== "local" ? <div className={styles.signInWrap}>{renderSignIn}</div> : null}
    </div>
  );
}
