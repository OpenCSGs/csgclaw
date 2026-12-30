import { EntityPane } from "@/components/business/EntityDetail";
import { QueryClientContext } from "@tanstack/react-query";
import { useContext, useCallback, useEffect, useRef, useState } from "react";
import { useLocation, useNavigate, useParams, useSearchParams } from "react-router-dom";
import { CircleAlert, Plus } from "lucide-react";
import {
  createAppResource,
  deleteAppResource,
  fetchAppDefinitions,
  fetchAppResources,
  probeAppResource,
  updateAppResource,
  type AppDefinition,
  type AppInstallation,
} from "@/api/apps";
import {
  InlineError,
  Button,
  DialogFooter,
  DialogRoot,
  DialogContent,
  DialogHeader,
  DialogTitle,
  DialogDescription,
  DialogBody,
  DialogCloseButton,
  DismissibleAlert,
  Switch,
} from "@/components/ui";
import { localizeAPIError } from "@/shared/i18n";
import { errorMessage } from "@/api/client";
import type { TranslateFn } from "@/models/conversations";
import { pathForPane } from "@/models/routing";
import { CLIDialog } from "./CLIDialog";
import { AppSettingsDialog } from "./AppSettingsDialog";
import { AppIcon } from "./AgentAppsPanel";
import { appName, appDescription, connectorDisplayName } from "./appForm";
import { appStatus, appConnectionError, appConnectionPending, appAuthorizationSummary } from "./appStatus";
import styles from "./AgentAppsPanel.module.css";

export function GlobalAppsPanel({
  t,
  embedded = false,
  search = "",
  catalogOpen,
  onCatalogOpenChange,
  onCountChange,
  showHeading = true,
}: {
  t: TranslateFn;
  embedded?: boolean;
  search?: string;
  catalogOpen?: boolean;
  onCatalogOpenChange?: (open: boolean) => void;
  onCountChange?: (count: number) => void;
  showHeading?: boolean;
}) {
  const queryClient = useContext(QueryClientContext);
  const [items, setItems] = useState<AppInstallation[]>([]);
  const [definitions, setDefinitions] = useState<AppDefinition[]>([]);
  const [adding, setAdding] = useState<AppDefinition | null>(null);
  const [localCatalog, setLocalCatalog] = useState(false);
  const catalog = catalogOpen ?? localCatalog;
  const setCatalog = onCatalogOpenChange ?? setLocalCatalog;
  const [error, setError] = useState<unknown>(null);
  const [removing, setRemoving] = useState<AppInstallation | null>(null);
  const [busy, setBusy] = useState(false);
  const [loaded, setLoaded] = useState(false);
  const seq = useRef(0);
  const navigate = useNavigate();
  const location = useLocation();
  const [localEditingID, setLocalEditingID] = useState("");
  useEffect(() => {
    onCountChange?.(items.length);
  }, [items.length, onCountChange]);
  const { resourceId } = useParams();
  const [searchParams] = useSearchParams();
  const requestedResourceID = embedded ? searchParams.get("app_resource") : null;
  const reload = useCallback(
    async (signal?: AbortSignal) => {
      const request = ++seq.current;
      try {
        const [resources, catalog] = await Promise.all([fetchAppResources(signal), fetchAppDefinitions(signal)]);
        if (!signal?.aborted && request === seq.current) {
          setItems(resources);
          setDefinitions(catalog);
          setLoaded(true);
          setError(null);
          if (resourceId && !resources.some((item) => item.installation_id === resourceId)) {
            void navigate(pathForPane({ type: "apps", id: "" }), {
              replace: true,
              state: { missingConnectorId: resourceId },
            });
          }
        }
      } catch (e) {
        if (!signal?.aborted && request === seq.current) setError(e);
      }
    },
    [navigate, resourceId],
  );
  useEffect(() => {
    const abort = new AbortController();
    void reload(abort.signal);
    const interval = setInterval(() => {
      if (!document.hidden) void reload(abort.signal);
    }, 2500);
    return () => {
      abort.abort();
      seq.current += 1;
      clearInterval(interval);
    };
  }, [reload]);
  useEffect(() => {
    if (!loaded || !requestedResourceID || items.some((item) => item.installation_id === requestedResourceID)) return;
    const next = new URLSearchParams(location.search);
    next.delete("app_resource");
    void navigate({ search: next.toString() }, { replace: true });
  }, [items, loaded, location.search, navigate, requestedResourceID]);
  const editing = adding
    ? null
    : items.find((item) => item.installation_id === (requestedResourceID ?? resourceId ?? localEditingID)) || null;
  const editingError = editing ? appConnectionError(editing, t) : "";
  const availableDefinitions = definitions.filter(
    (definition) =>
      definition.app_id !== "llm-wiki" &&
      !(definition.kind === "cli" && items.some((item) => item.kind === "cli" && item.app_id === definition.app_id)),
  );
  const definition =
    adding ||
    (editing
      ? definitions.find((d) => d.app_id === editing.app_id)
      : availableDefinitions.find((d) => d.app_id === searchParams.get("add_connector")));
  const close = () => {
    setAdding(null);
    setLocalEditingID("");
    void reload();
    if (requestedResourceID) {
      const next = new URLSearchParams(location.search);
      next.delete("app_resource");
      void navigate({ search: next.toString() }, { replace: true });
    } else if (resourceId || !embedded) void navigate(pathForPane({ type: "apps", id: "" }));
  };
  async function mutate(operation: () => Promise<unknown>) {
    setBusy(true);
    setError(null);
    try {
      await operation();
      await reload();
      await queryClient?.invalidateQueries({
        predicate: (query) => query.queryKey[1] === "agent-mcp-servers" && query.queryKey[3] === "conversation",
      });
      return true;
    } catch (failure) {
      setError(failure);
      return false;
    } finally {
      setBusy(false);
    }
  }
  const query = search.trim().toLocaleLowerCase();
  const matches = (name: string, description: string) =>
    !query || `${name} ${description}`.toLocaleLowerCase().includes(query);
  const describe = (item: AppInstallation) => {
    const entry = definitions.find((candidate) => candidate.app_id === item.app_id);
    return entry ? appDescription(entry, t) : item.config.url || item.config.command || appName(item.app_id, t);
  };
  const description = (item: AppInstallation) => {
    return appConnectionPending(item)
      ? appStatus(item, t)
      : appConnectionError(item, t) || appAuthorizationSummary(item, t) || describe(item);
  };
  const matchesFeishu =
    availableDefinitions.some((item) => item.kind === "cli" && item.app_id === "feishu") &&
    matches(appName("feishu", t), t("feishuCLIIntro"));
  const hasInstalledApp = (appID: string) => items.some((item) => item.app_id === appID);
  // CLI connectors have always been visible without a search; newer connectors opt into the same default slot with pinned.
  const showsByDefault = (item: AppDefinition) => item.kind === "cli" || item.pinned === true;
  const matchingSuggestions = availableDefinitions.filter(
    (item) =>
      item.app_id !== "feishu" &&
      ((showsByDefault(item) && (item.kind === "cli" || !hasInstalledApp(item.app_id))) ||
        (query !== "" && !hasInstalledApp(item.app_id))) &&
      matches(item.name, appName(item.app_id, t) + " " + appDescription(item, t)),
  );
  const suggestions = matchingSuggestions.filter((item) => !item.pinned);
  const pinnedSuggestions = matchingSuggestions.filter((item) => item.pinned === true);
  const suggestionCard = (item: AppDefinition) => {
    const title = appName(item.app_id, t, item.name);
    const summary = appDescription(item, t);
    return (
      <button
        key={item.app_id}
        type="button"
        className={`${styles.connectorCard} ${styles.connectorOpen}`}
        onClick={() => setAdding(item)}
      >
        <span className={styles.connectorIcon}>
          <AppIcon appID={item.app_id} />
        </span>
        <span className={styles.connectorCopy}>
          <span className={styles.connectorTitle} title={title}>
            {title}
          </span>
          <span className={styles.connectorDescription} title={summary}>
            {summary}
          </span>
        </span>
        <span className={styles.status}>{t("appStatusNeedsConfiguration")}</span>
      </button>
    );
  };
  const filteredItems = items.filter((item) =>
    matches(
      connectorDisplayName(item),
      `${appName(item.app_id, t)} ${describe(item)} ${item.config.url || item.config.command || ""}`,
    ),
  );
  const Panel = embedded ? "section" : EntityPane;
  return (
    <Panel className={embedded ? styles.applicationSection : styles.resourcePage}>
      {embedded ? (
        showHeading ? (
          <h2 className={styles.sectionTitle}>{t("connectorsApplications")}</h2>
        ) : null
      ) : (
        <div className={styles.heading}>
          <div>
            <h1>{t("agentAppsTab")}</h1>
            <p className={styles.hint}>{t("appResourcesDescription")}</p>
          </div>
          <Button variant="primary" onClick={() => setCatalog(true)}>
            <Plus size={16} />
            {t("appAdd")}
          </Button>
        </div>
      )}
      {error ? <InlineError role="alert">{localizeAPIError(error, t) || errorMessage(error)}</InlineError> : null}
      {!loaded ? (
        <p role="status" className={styles.hint}>
          {t("connectorsLoading")}
        </p>
      ) : null}
      {loaded && !filteredItems.length && !matchesFeishu && !suggestions.length && !pinnedSuggestions.length ? (
        <p className={styles.hint}>{t(query ? "workspaceSearchNoResults" : "appEmptyTitle")}</p>
      ) : null}
      <div className={styles.applicationGrid}>
        {loaded && matchesFeishu ? (
          <button
            type="button"
            className={`${styles.connectorCard} ${styles.connectorOpen}`}
            onClick={() => setAdding(definitions.find((d) => d.app_id === "feishu") ?? null)}
          >
            <span className={styles.connectorIcon}>
              <AppIcon appID="feishu" />
            </span>
            <span className={styles.connectorCopy}>
              <span className={styles.connectorTitle}>{appName("feishu", t)}</span>
              <span className={styles.connectorDescription}>{t("feishuCLIIntro")}</span>
            </span>
            <span className={styles.status}>{t("appStatusNeedsConfiguration")}</span>
          </button>
        ) : null}
        {loaded && suggestions.map(suggestionCard)}
        {filteredItems.map((app) => {
          const cardDescription = description(app);
          return (
            <article key={app.installation_id} className={`${styles.connectorCard} ${styles.resourceConnectorRow}`}>
              <button
                type="button"
                className={styles.resourceConnectorCard}
                onClick={() =>
                  embedded
                    ? setLocalEditingID(app.installation_id)
                    : void navigate(pathForPane({ type: "apps", id: app.installation_id }))
                }
              >
                <span className={styles.connectorIcon}>
                  <AppIcon appID={app.app_id} />
                </span>
                <span className={styles.connectorCopy}>
                  <span className={styles.connectorTitle} title={connectorDisplayName(app)}>
                    {connectorDisplayName(app)}
                  </span>
                  <span className={styles.connectorDescription} title={cardDescription}>
                    {cardDescription}
                  </span>
                </span>
              </button>
              <span className={styles.status} data-status={app.enabled ? app.status : "disabled"}>
                {appStatus(app, t)}
              </span>
            </article>
          );
        })}
        {loaded && pinnedSuggestions.map(suggestionCard)}
      </div>
      {location.state?.missingConnectorId ? (
        <DismissibleAlert
          className={`${styles.cliError} ${styles.resourceError}`}
          messageKey={location.state.missingConnectorId}
          closeLabel={t("close")}
        >
          <CircleAlert size={16} aria-hidden="true" />
          <span role="alert">{t("appNotFound")}</span>
        </DismissibleAlert>
      ) : null}
      <DialogRoot open={catalog} onOpenChange={setCatalog}>
        <DialogContent className={styles.catalogDialog}>
          <DialogHeader>
            <div>
              <DialogTitle>{t("connectorsAddApplication")}</DialogTitle>
              <DialogDescription>{t("connectorsChooseType")}</DialogDescription>
            </div>
            <DialogCloseButton label={t("close")} variant="tertiaryGray" size="sm" iconOnly />
          </DialogHeader>
          <DialogBody className={styles.catalog}>
            {availableDefinitions.map((definition) => (
              <Button
                key={definition.app_id}
                className={styles.catalogItem}
                onClick={() => {
                  setAdding(definition);
                  setCatalog(false);
                }}
              >
                <span className={styles.catalogIcon}>
                  <AppIcon appID={definition.app_id} />
                </span>
                <span className={styles.catalogCopy}>
                  <strong>{appName(definition.app_id, t, definition.name)}</strong>
                  <span className={styles.catalogDescription}>{appDescription(definition, t)}</span>
                </span>
              </Button>
            ))}
          </DialogBody>
        </DialogContent>
      </DialogRoot>
      {definition && (editing?.kind === "cli" || (!editing && definition.kind === "cli")) ? (
        <CLIDialog
          key={editing?.installation_id || definition.app_id}
          definition={definition}
          existing={editing}
          t={t}
          onClose={close}
          onChanged={reload}
          onManualSetup={
            definition.app_id === "github"
              ? () =>
                  setAdding({
                    ...definition,
                    kind: "mcp",
                    name: "GitHub (PAT)",
                    interface: { ...definition.interface, displayName: "GitHub (PAT)" },
                    auth_methods: ["bearer"],
                    oauth_supported: false,
                  })
              : undefined
          }
        />
      ) : definition ? (
        <AppSettingsDialog
          key={editing?.installation_id || definition.app_id}
          globalResource
          showCancel={editing?.kind === "cli" || !editing}
          definition={definition}
          existing={adding ? null : editing}
          headerActions={
            editing && !adding ? (
              <Switch
                aria-label={t("appEnable")}
                checked={editing.enabled}
                disabled={busy}
                onCheckedChange={(enabled) =>
                  void mutate(() => updateAppResource(editing.installation_id, { enabled }))
                }
              />
            ) : undefined
          }
          savedConnectionStatus={
            editing && !adding ? (
              <div className={styles.resourceDetails}>
                <p className={styles.hint}>{appStatus(editing, t)}</p>
                {editingError ? (
                  <p role="alert" className={styles.cardError}>
                    {editingError}
                  </p>
                ) : null}
              </div>
            ) : undefined
          }
          resourceDetails={
            editing && !adding ? (
              <div className={styles.resourceDetails}>
                <p className={styles.hint}>{t("appResourceUsers", { count: editing.bindings?.length || 0 })}</p>
                <ul className={styles.bindingList}>
                  {editing.bindings?.map((binding) => (
                    <li key={binding.installation_id}>
                      <a
                        href={`#/agents/${encodeURIComponent(binding.agent_id)}?tab=connectors&connector=${encodeURIComponent(binding.installation_id)}`}
                      >
                        {binding.agent_name || binding.agent_id}
                      </a>
                      <span>{appStatus({ ...editing, enabled: binding.enabled, status: binding.status }, t)}</span>
                    </li>
                  ))}
                </ul>
              </div>
            ) : undefined
          }
          t={t}
          onRemove={editing && editing.kind !== "cli" ? () => setRemoving(editing) : undefined}
          onClose={close}
          onProbe={(payload) =>
            probeAppResource({
              config: payload.config,
              credentials: payload.credentials,
              app_id: definition.app_id,
              installation_id: adding ? undefined : editing?.installation_id,
            })
          }
          onSave={async (payload) => {
            if (editing && !adding)
              await updateAppResource(editing.installation_id, payload, definition.app_id === "gitlab");
            else await createAppResource({ ...payload, app_id: definition.app_id, connect: false, kind: "mcp" });
            await reload();
            await queryClient?.invalidateQueries({
              predicate: (query) => query.queryKey[1] === "agent-mcp-servers" && query.queryKey[3] === "conversation",
            });
          }}
        />
      ) : null}
      <DialogRoot
        open={!!removing}
        onOpenChange={(open) => {
          if (!open) setRemoving(null);
        }}
      >
        <DialogContent className={styles.catalogDialog}>
          <DialogHeader>
            <div>
              <DialogTitle>
                {t("appRemoveConfirmTitle", { name: removing ? connectorDisplayName(removing) : "" })}
              </DialogTitle>
              <DialogDescription>{t("appDeleteResourceDescription")}</DialogDescription>
            </div>
            <DialogCloseButton label={t("close")} variant="tertiaryGray" size="sm" iconOnly />
          </DialogHeader>
          <DialogBody>
            <p>{t("appResourceUsers", { count: removing?.bindings?.length || 0 })}</p>
            <ul>
              {removing?.bindings?.map((binding) => (
                <li key={binding.installation_id}>{binding.agent_name || binding.agent_id}</li>
              ))}
            </ul>
          </DialogBody>
          <DialogFooter>
            <Button disabled={busy} onClick={() => setRemoving(null)}>
              {t("cancel")}
            </Button>
            <Button
              variant="danger"
              disabled={busy}
              onClick={() => {
                if (removing)
                  void mutate(() => deleteAppResource(removing.installation_id)).then((ok) => {
                    if (ok) {
                      setRemoving(null);
                      close();
                    }
                  });
              }}
            >
              {t("appRemove")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </DialogRoot>
    </Panel>
  );
}
