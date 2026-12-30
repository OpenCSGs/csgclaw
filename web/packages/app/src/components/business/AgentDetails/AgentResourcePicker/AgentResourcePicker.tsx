import { RecommendationBadge } from "@/components/business/RecommendationBadge";
import { useRef, useState } from "react";
import { Plus } from "lucide-react";
import { InlineError, Button, Checkbox, DialogRoot, SegmentedControl, TextInput } from "@/components/ui";
import { SkillUploadDialog } from "@/components/business/SkillUploadDialog";
import { MCPServerCreateDialog } from "@/components/business/HubDetailPane";
import { useAgentResourcePicker, type AgentResourcePickerKind } from "@/hooks/workspace/useAgentResourcePicker";
import { useWorkspaceDialogs } from "@/hooks/workspace/useWorkspaceDialogs";
import { knowledgeBaseMCPServer } from "@/models/knowledgeBases";
import { isRemoteMCPInstalled, mcpManagedKnowledgeBaseSource, mcpServerDisplayName } from "@/models/mcp";
import type { SkillSummary } from "@/models/skillhub";
import { skillMetadataLabel } from "@/models/skillLibrary";
import { ResourceFeaturedIcon } from "@/components/business/ResourceListCard";
import { SidebarMcpIcon, SidebarPuzzlePiece02Icon } from "@/components/business/Icons";
import { ConnectorLogo } from "@/components/business/ConnectorLogo/ConnectorLogo";
import { SkillMarketPreview } from "./SkillMarketPreview";
import { SkillUpdateDialog } from "@/components/business/SkillUpdateDialog";
import { useSkillUpdatePrompt } from "@/hooks/workspace/useSkillUpdates";
import { useOptionalWorkspaceControllerContext } from "@/hooks/workspace/useWorkspaceControllerContext";
import type { TranslateFn } from "@/models/conversations";
import { localizeAPIError } from "@/shared/i18n";
import { errorMessage } from "@/api/client";
import type { AgentSkillInstallOptions } from "@/api/agents";
import {
  ResourcePicker,
  ResourcePickerList,
  ResourcePickerRow,
  ResourcePickerCopy,
  ResourcePickerActions,
} from "@/components/business/ResourcePicker";

export function AgentResourcePicker({
  agentID,
  kind,
  authenticated,
  error,
  onAdd,
  onClose,
  onLogin,
  portalContainer,
  t,
}: {
  agentID: string;
  kind: AgentResourcePickerKind;
  authenticated: boolean;
  error?: string;
  onAdd: (names: string[], options?: AgentSkillInstallOptions) => Promise<boolean> | boolean;
  onClose: () => void;
  onLogin?: () => boolean;
  portalContainer?: HTMLElement | null;
  t: TranslateFn;
}) {
  const controller = useOptionalWorkspaceControllerContext();
  const updatePrompt = useSkillUpdatePrompt();
  const requestSkillUpdate = controller?.hubViewProps?.hub?.requestSkillUpdates ?? updatePrompt.requestSkillUpdates;
  const picker = useAgentResourcePicker({ agentID, kind, authenticated, onAdd, t, requestSkillUpdate });
  const { openSettings } = useWorkspaceDialogs();
  const [selected, setSelected] = useState<string[]>([]);
  const [uploading, setUploading] = useState(false);
  const [creating, setCreating] = useState(false);
  const [preview, setPreview] = useState<SkillSummary | null>(null);
  const previewTrigger = useRef<HTMLButtonElement | null>(null);
  const title = t(kind === "skill" ? "agentSkillAdd" : kind === "mcp" ? "agentMCPAdd" : "agentKnowledgeAdd");
  const busy = Boolean(picker.busy);
  const marketQuery = kind === "skill" ? picker.skillMarket : kind === "mcp" ? picker.mcpMarket : picker.knowledge;
  const loadError = picker.libraryError || ((picker.market || kind === "knowledge") && marketQuery.error);
  const failure = picker.error || error || (loadError ? localizeAPIError(loadError, t, errorMessage(loadError)) : "");
  const knowledgeReady = kind !== "knowledge" || picker.libraryReady;
  const showLibraryLoading =
    kind === "knowledge" ? !picker.libraryReady && !picker.libraryError : picker.libraryLoading;
  const match = (name: string, description = "") =>
    `${name} ${description}`.toLowerCase().includes(picker.search.trim().toLowerCase());
  const library =
    kind === "skill"
      ? picker.skills
          .filter((skill) => !picker.enabledNames.has(skill.name))
          .map((skill) => ({
            name: skill.name,
            label: skill.name,
            description: skill.error ? t("agentSkillMetadataUnavailable") : skill.description,
            metadata: skillMetadataLabel(skill, t),
            unavailable: Boolean(skill.error),
          }))
      : picker.globalServers
          .filter((server) => Boolean(mcpManagedKnowledgeBaseSource(server.config)) === (kind === "knowledge"))
          .map((server) => ({
            name: server.name,
            label: mcpServerDisplayName(server),
            description: server.description,
            metadata: undefined,
            unavailable: false,
          }));
  const visibleLibrary = knowledgeReady ? library.filter((item) => match(item.label, item.description)) : [];
  async function finish(operation: Promise<boolean>) {
    const added = await operation;
    if (added) onClose();
    return added;
  }
  function select(name: string, checked: boolean) {
    setSelected((current) => (checked ? [...current, name] : current.filter((item) => item !== name)));
  }
  function skillActionLabel(skill: SkillSummary) {
    return t(picker.skillAction(skill) === "replace" ? "skillUpdatesReview" : "resourcesSkillRemoteInstallAction");
  }
  const remoteRows =
    kind === "skill"
      ? (picker.skillMarket.data?.pages.flatMap((page) => page.items) ?? []).map((skill) => ({
          id: skill.remotePath || skill.name,
          open: (trigger: HTMLButtonElement) => {
            previewTrigger.current = trigger;
            setPreview(skill);
          },
          name: skill.name,
          recommended: skill.recommended,
          description: skill.description,
          metadata: skillMetadataLabel(skill, t),
          installed: false,
          actionLabel: skillActionLabel(skill),
          update: picker.skillAction(skill) === "replace",
          unavailable: false,
          add: () => picker.installSkill(skill),
        }))
      : kind === "mcp"
        ? (picker.mcpMarket.data?.pages.flatMap((page) => page.items) ?? []).map((server) => ({
            id: server.id,
            open: undefined,
            name: server.name,
            recommended: server.recommended,
            description: server.description,
            metadata: undefined,
            installed: picker.globalServers.some(
              (item) => picker.enabledNames.has(item.name) && isRemoteMCPInstalled([item], server),
            ),
            actionLabel: undefined,
            unavailable: false,
            add: () => picker.installMCP(server),
          }))
        : picker.knowledgeItems
            .filter((item) => !knowledgeBaseMCPServer(item, picker.globalServers))
            .map((item) => ({
              id: item.id,
              open: undefined,
              name: item.name,
              recommended: item.recommended,
              description: item.unavailableReason || item.description,
              metadata: undefined,
              installed: false,
              actionLabel: undefined,
              unavailable: item.availability !== "available",
              add: () => picker.connectKnowledge(item),
            }));
  const marketLabel = t(kind === "skill" ? "profileSkillMarket" : "profileMCPMarket");
  const searchLabel = t(
    kind === "skill"
      ? picker.market
        ? "iaSkillsMarketSearchPlaceholder"
        : "resourcesSkillSearchPlaceholder"
      : "profileMCPSearchPlaceholder",
  );
  return (
    <>
      <DialogRoot
        open
        onOpenChange={(open) => {
          if (!open && !busy) onClose();
        }}
      >
        <ResourcePicker
          fixedHeight={kind === "knowledge"}
          title={title}
          description={t(
            kind === "skill"
              ? "profileSkillPickerHint"
              : kind === "mcp"
                ? "profileMCPPickerHint"
                : "profileKnowledgePickerHint",
          )}
          closeLabel={t("close")}
          busy={busy}
          portalContainer={portalContainer}
          actions={
            <>
              {kind === "skill" ? (
                <Button size="sm" disabled={busy} onClick={() => setUploading(true)}>
                  <Plus size={14} />
                  {t("resourcesSkillUpload")}
                </Button>
              ) : kind === "mcp" ? (
                <Button size="sm" disabled={busy} onClick={() => setCreating(true)}>
                  <Plus size={15} />
                  {t("resourcesMCPCreateTitle")}
                </Button>
              ) : null}
              <Button
                size="sm"
                variant="linkColor"
                disabled={busy}
                onClick={() => {
                  onClose();
                  openSettings(kind === "skill" ? "skills" : kind === "mcp" ? "connectors" : "knowledge");
                }}
              >
                {t(
                  kind === "skill"
                    ? "profileManageSkills"
                    : kind === "mcp"
                      ? "profileManageMCP"
                      : "profileManageKnowledge",
                )}
              </Button>
            </>
          }
          footer={
            <>
              <Button size="sm" disabled={busy} onClick={onClose}>
                {t(picker.market ? "close" : "cancel")}
              </Button>
              {!picker.market ? (
                <Button
                  size="sm"
                  variant="primary"
                  loading={picker.busy === "library"}
                  disabled={busy || !knowledgeReady || !selected.length || Boolean(picker.libraryError)}
                  onClick={() => void finish(picker.add(selected))}
                >
                  {title}
                </Button>
              ) : null}
            </>
          }
        >
          {kind !== "knowledge" ? (
            <SegmentedControl
              variant="underline"
              label={title}
              value={picker.market ? "market" : "library"}
              onChange={(value) => {
                picker.setMarket(value === "market");
                picker.setSearch("");
              }}
              options={[
                { value: "library", label: t("profileResourceLibrary") },
                { value: "market", label: marketLabel },
              ]}
            />
          ) : null}
          {kind !== "knowledge" ? (
            <TextInput
              type="search"
              value={picker.search}
              aria-label={searchLabel}
              placeholder={searchLabel}
              onChange={(event) => picker.setSearch(event.currentTarget.value)}
            />
          ) : null}
          {failure ? (
            <InlineError role="alert">
              {failure}
              {loadError ? (
                <Button
                  size="sm"
                  onClick={() => {
                    void picker.retryLibrary();
                    void marketQuery.refetch();
                  }}
                >
                  {t("retry")}
                </Button>
              ) : null}
            </InlineError>
          ) : null}
          <ResourcePickerList>
            {!picker.market ? (
              <>
                {showLibraryLoading ? (
                  <p role="status">{t(kind === "knowledge" ? "profileKnowledgeLoading" : "loading")}</p>
                ) : null}
                {visibleLibrary.map((item) => {
                  const enabled = picker.enabledNames.has(item.name);
                  return (
                    <ResourcePickerRow selectable key={item.name}>
                      <Checkbox
                        checked={enabled || selected.includes(item.name)}
                        disabled={busy || enabled || Boolean(picker.libraryError) || Boolean(item.unavailable)}
                        onCheckedChange={(checked) => select(item.name, checked === true)}
                        aria-label={item.label}
                      />
                      <ResourcePickerCopy
                        name={item.label + (enabled ? ` · ${t("profileResourceEnabled")}` : "")}
                        description={item.description}
                        metadata={item.metadata}
                      />
                    </ResourcePickerRow>
                  );
                })}
                {!visibleLibrary.length && !picker.libraryLoading && !picker.libraryError && kind !== "knowledge" ? (
                  <p>{t("profileResourceLibraryEmpty")}</p>
                ) : null}
              </>
            ) : null}
            {picker.market || (kind === "knowledge" && knowledgeReady) ? (
              <>
                {!authenticated ? (
                  <ResourcePickerActions>
                    <span>
                      {t(
                        kind === "skill"
                          ? "iaSkillsMarketLoginRequired"
                          : kind === "mcp"
                            ? "iaMCPMarketLoginRequired"
                            : "resourcesKnowledgeBasesLoginRequired",
                      )}
                    </span>
                    <Button onClick={() => onLogin?.()}>{t("resourcesKnowledgeBasesLogin")}</Button>
                  </ResourcePickerActions>
                ) : (
                  <>
                    {marketQuery.isFetching &&
                    !marketQuery.isFetchingNextPage &&
                    (kind !== "knowledge" || !marketQuery.data) ? (
                      <p role="status">{t(kind === "knowledge" ? "resourcesKnowledgeBasesLoading" : "loading")}</p>
                    ) : null}
                    {remoteRows.map((item) => (
                      <ResourcePickerRow key={item.id}>
                        {kind === "knowledge" ? (
                          <Checkbox disabled checked={false} aria-label={item.name} />
                        ) : (
                          <ResourceFeaturedIcon>
                            {kind === "skill" ? (
                              <SidebarPuzzlePiece02Icon size={16} />
                            ) : (
                              <ConnectorLogo
                                name={item.name}
                                identity={item.id}
                                fallback={<SidebarMcpIcon size={16} />}
                              />
                            )}
                          </ResourceFeaturedIcon>
                        )}
                        <ResourcePickerCopy
                          name={item.name}
                          titleBadge={
                            item.recommended ? <RecommendationBadge label={t("resourceRecommended")} /> : null
                          }
                          description={item.description}
                          metadata={item.metadata}
                          onOpen={item.open}
                        />
                        <Button
                          size="sm"
                          variant={
                            kind === "knowledge" || ("update" in item && item.update) ? "secondaryGray" : "primary"
                          }
                          loading={picker.busy === item.id}
                          disabled={
                            busy ||
                            item.installed ||
                            item.unavailable ||
                            picker.libraryLoading ||
                            Boolean(picker.libraryError)
                          }
                          onClick={() => void (kind === "skill" ? item.add() : finish(item.add()))}
                        >
                          {item.actionLabel ||
                            t(
                              item.installed
                                ? "profileResourceEnabled"
                                : item.unavailable
                                  ? "resourcesKnowledgeBaseUnavailable"
                                  : kind === "knowledge"
                                    ? "profileKnowledgeConnectEnable"
                                    : "resourcesSkillRemoteInstallAction",
                            )}
                        </Button>
                      </ResourcePickerRow>
                    ))}
                    {!marketQuery.isFetching &&
                    !marketQuery.error &&
                    !remoteRows.length &&
                    (picker.market || !visibleLibrary.length) ? (
                      <p>{t("workspaceSearchNoResults")}</p>
                    ) : null}
                    {marketQuery.hasNextPage ? (
                      <Button
                        size="sm"
                        disabled={marketQuery.isFetching}
                        onClick={() => void marketQuery.fetchNextPage()}
                      >
                        {t("resourceLoadMore")}
                      </Button>
                    ) : null}
                  </>
                )}
              </>
            ) : null}
          </ResourcePickerList>
        </ResourcePicker>
      </DialogRoot>
      {preview ? (
        <SkillMarketPreview
          skill={preview}
          t={t}
          busy={busy}
          actionLabel={skillActionLabel(preview)}
          update={picker.skillAction(preview) === "replace"}
          installDisabled={picker.libraryLoading || Boolean(picker.libraryError)}
          error={failure}
          onClose={() => setPreview(null)}
          onAfterClose={() => previewTrigger.current?.focus()}
          onInstall={() => void picker.installSkill(preview)}
          portalContainer={portalContainer}
        />
      ) : null}
      {updatePrompt.skillUpdateNames.length ? (
        <SkillUpdateDialog
          key={updatePrompt.skillUpdateNames.join("\u0000")}
          names={updatePrompt.skillUpdateNames}
          locale={controller?.sidebarProps?.locale}
          t={t}
          onClose={updatePrompt.finishSkillUpdates}
        />
      ) : null}
      <SkillUploadDialog
        open={uploading}
        zipOnly
        onOpenChange={setUploading}
        busy={busy}
        error={failure}
        installedSkills={picker.skills}
        onSubmit={(file) => finish(picker.upload(file))}
        remoteInstallBusy=""
        remoteInstallError=""
        remoteSkills={[]}
        remoteSkillsError=""
        remoteSkillsHasMore={false}
        remoteSkillsLoading={false}
        remoteSkillsLoadingMore={false}
        remoteSkillsSearch=""
        t={t}
      />
      <MCPServerCreateDialog
        open={creating}
        manualOnly
        onOpenChange={setCreating}
        busy={busy}
        createError={failure}
        initialDocument=""
        onCreate={(payload) => finish(picker.createMCP(payload))}
        remote={{
          error: "",
          hasMore: false,
          installBusy: "",
          installedServers: [],
          items: [],
          loading: false,
          loadingMore: false,
          search: "",
        }}
        t={t}
      />
    </>
  );
}
