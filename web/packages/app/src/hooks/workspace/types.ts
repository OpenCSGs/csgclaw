import type { UseQueryResult } from "@tanstack/react-query";
import type { RefObject } from "react";
import type { Location, NavigateFunction } from "react-router-dom";
import type { FetchAgentsOptions } from "@/api/agents";
import type { FetchVersionOptions } from "@/api/app";
import type { AgentDetailPaneProps } from "@/components/business/AgentDetails";
import type { MessageAction, MessageActionFeedback, MessageLike } from "@/components/business/MessageContent/types";
import type { AgentLike, AgentProfileLike, RuntimeBootstrapConfig } from "@/models/agents";
import type { CloudAgent, CloudAgentAvatarMetadata } from "@/models/cloudAgents";
import type { IMConversation, IMData, IMUser, LocaleCode, TranslateFn, UsersById } from "@/models/conversations";
import type { HubTemplate } from "@/models/hubWorkspace";
import type { ModelProviderCatalog } from "@/models/modelProviders";
import type { CollapsedWorkspaceGroups, WorkspacePane, WorkspaceTab } from "@/models/routing";
import type { SkillSummary } from "@/models/skillhub";
import type { UpgradeChannel, UpgradePhase, UpgradeStatus } from "@/models/upgradeStatus";
import type { ThemeMode } from "@/shared/theme/theme";
import type { ConfigSettingsDraft } from "@/models/configSettings";
import type { CLIProxyAuthStatusMap } from "./useCLIProxyAuthStatuses";
import type { ConfigPhase } from "./useConfigController";
import type { WorkspaceUiState } from "./workspaceUiStore";
import type { ParticipantWorkStatus } from "./useParticipantWorkStatus";
import type { OpenCSGAuthGuard } from "./useOpenCSGAuthGuard";

export type WorkspaceQueryData<T> = T | ((current: T) => T);
export type WorkspaceQuerySetter<T> = (value: WorkspaceQueryData<T>) => void;

export type NavigatePaneOptions = {
  replace?: boolean;
  rooms?: IMConversation[];
  search?: string;
  state?: unknown;
};

export type UseWorkspaceNavigationArgs = {
  dataReady: boolean;
  location: Location;
  navigate: NavigateFunction;
  rooms: IMConversation[];
  setActiveConversationId: (id: string) => void;
};

export type WorkspaceNavigationController = {
  selectAgentApps: (agentID: string) => void;
  navigatePane: (pane: WorkspacePane, roomList?: IMConversation[], options?: NavigatePaneOptions) => void;
  selectAgent: (item: { id?: string | null } | null | undefined, options?: NavigatePaneOptions) => void;
  selectComputer: (options?: NavigatePaneOptions) => void;
  selectConversation: (id: string, options?: NavigatePaneOptions) => void;
  selectHuman: (item: { id?: string | null } | null | undefined, options?: NavigatePaneOptions) => void;
  selectHub: (options?: NavigatePaneOptions) => void;
  selectApps: (addAppID?: string) => void;
  selectNotificationSection: (options?: NavigatePaneOptions) => void;
  selectSettings: (options?: NavigatePaneOptions) => void;
  selectModelProvider: (item: { id?: string | null } | null | undefined, options?: NavigatePaneOptions) => void;
  selectTeam: (item: { id?: string | null } | null | undefined, options?: NavigatePaneOptions) => void;
  selectTeamSection: (options?: NavigatePaneOptions) => void;
  selectTasks: (taskID?: string, options?: NavigatePaneOptions) => void;
};

export type UseWorkspaceShellControllerArgs = {
  activeConversationId: string;
  activePane: WorkspacePane;
  collapsedWorkspaceGroups: CollapsedWorkspaceGroups;
  isSidebarCollapsed: boolean;
  locale: LocaleCode;
  navigatePane: WorkspaceNavigationController["navigatePane"];
  rooms: IMConversation[];
  selectComputer: WorkspaceNavigationController["selectComputer"];
  selectConversation: WorkspaceNavigationController["selectConversation"];
  selectHub: WorkspaceNavigationController["selectHub"];
  selectTasks: WorkspaceNavigationController["selectTasks"];
  setCollapsedWorkspaceGroups: WorkspaceUiState["setCollapsedWorkspaceGroups"];
  setIsSidebarCollapsed: WorkspaceUiState["setIsSidebarCollapsed"];
  setWorkspaceTab: WorkspaceUiState["setWorkspaceTab"];
  t: TranslateFn;
  workspaceTab: WorkspaceTab;
};

export type WorkspaceShellController = {
  currentWorkspaceLabel: string;
  showHubNewBadge: boolean;
  selectWorkspaceTab: (tab: WorkspaceTab) => void;
  shellClassName: string;
  toggleWorkspaceGroup: (id: string) => void;
  workspaceTab: WorkspaceTab;
};

export type UseWorkspaceHubSelectionArgs = {
  activePane: WorkspacePane;
  loaded: boolean;
  manualError?: string;
  openCSGAuthGuard: OpenCSGAuthGuard;
  refreshTemplates?: () => Promise<unknown>;
  t: TranslateFn;
  templates: readonly HubTemplate[] | null | undefined;
  templatesQuery?: UseQueryResult<readonly HubTemplate[]>;
};

export type UseWorkspaceHubControllerArgs = {
  activePane: WorkspacePane;
  hubLoaded: boolean;
  hubTemplates: HubTemplate[];
  hubTemplatesQuery: UseQueryResult<HubTemplate[]>;
  onSkillDeleted?: (nextSkill: SkillSummary | null) => void;
  onTemplateDeleteStarted?: (templateID: string) => void;
  openCSGAuthGuard: OpenCSGAuthGuard;
  refreshWorkspaceHubTemplates: () => Promise<HubTemplate[]>;
  t: TranslateFn;
};

export type UpgradeModalControllerProps = {
  appVersion: string;
  onApply: (keepPrevious?: boolean) => Promise<void>;
  onClose: () => void;
  t: TranslateFn;
  upgradeBusy: boolean;
  upgradeError: string;
  upgradePhase: UpgradePhase;
  upgradeStatus: UpgradeStatus | null;
};

export type UseUpgradeControllerArgs = {
  appVersion: string;
  refreshWorkspaceAppVersion: (options?: FetchVersionOptions) => Promise<string>;
  refreshWorkspaceUpgradeStatus: () => Promise<UpgradeStatus | null>;
  setAppVersionData: WorkspaceQuerySetter<string>;
  setUpgradeStatusData: WorkspaceQuerySetter<UpgradeStatus | null>;
  t: TranslateFn;
  upgradeStatus: UpgradeStatus | null;
};

export type UpgradeController = {
  changeUpgradeChannel: (channel: UpgradeChannel) => Promise<boolean>;
  handleUpgradeStatusChange: (payload: unknown) => void;
  openUpgradeModal: () => void;
  refreshUpgradeStatus: () => Promise<UpgradeStatus | null>;
  showUpgradeModal: boolean;
  upgradeBusy: boolean;
  upgradeChannelBusy: boolean;
  upgradeChannelError: string;
  upgradeChannelLocked: boolean;
  upgradeError: string;
  upgradeModalProps: UpgradeModalControllerProps | null;
  upgradePhase: UpgradePhase;
};

export type ConfigModalControllerProps = {
  configBusy: boolean;
  configDraft: ConfigSettingsDraft;
  configError: string;
  configPhase: ConfigPhase;
  hubTemplates: readonly HubTemplate[];
  onClose: () => void;
  onDraftChange: (patch: Partial<ConfigSettingsDraft>) => void;
  onReload: () => void;
  onSaveAndRestart: () => Promise<void>;
  t: TranslateFn;
};

export type UseConfigControllerArgs = {
  hubTemplates?: readonly HubTemplate[];
  refreshWorkspaceAppVersion: (options?: FetchVersionOptions) => Promise<string>;
  t: TranslateFn;
};

export type ConfigController = {
  configModalProps: ConfigModalControllerProps | null;
  openConfigModal: () => void;
  settings: {
    draft: ConfigSettingsDraft;
    hubTemplates: readonly HubTemplate[];
    loading: boolean;
    phase: ConfigPhase;
    error: string;
    onDraftChange: (patch: Partial<ConfigSettingsDraft>) => void;
    onReload: () => void;
    onSaveAndRestart: () => Promise<void>;
    load: () => Promise<void>;
  };
};

export type ProfilePreviewAnchorRect = {
  bottom: number;
  left: number;
  right: number;
  top: number;
};

export type ProfilePreviewControllerProps = {
  agent: AgentLike | null;
  anchorRect: ProfilePreviewAnchorRect;
  onClose: () => void;
  onMouseEnter?: () => void;
  onMouseLeave?: () => void;
  onOpenAgent: (item: AgentLike) => void;
  onOpenDM: (item: AgentLike) => Promise<void>;
  previewRef: RefObject<HTMLElement | null>;
  t: TranslateFn;
  user: IMUser | null;
};

export type UseProfilePreviewControllerArgs = {
  agentItems: AgentLike[];
  scionRepository?: string;
  cloudAgentOnline?: boolean | null;
  cloudAgentUserID?: string;
  closeConversationTools: () => void;
  openAgentDirectMessage: (item: AgentLike | null | undefined) => Promise<void>;
  selectAgent: WorkspaceNavigationController["selectAgent"];
  t: TranslateFn;
  usersById: UsersById;
};

export type ProfilePreviewController = {
  closeProfilePreview: () => void;
  openParticipantPreview: (user: IMUser | null | undefined, anchor: HTMLElement | null | undefined) => void;
  profilePreviewProps: ProfilePreviewControllerProps | null;
  scionProfileProps: {
    agentID: string;
    repository?: string;
    trigger: HTMLElement;
    onClose: () => void;
    t: TranslateFn;
  } | null;
};

export type UseConversationControllerArgs = {
  sharedHistory?: ReturnType<typeof import("./useConversationMessageSync").useConversationMessageSync>;
  modelProviders?: ModelProviderCatalog | null;
  cloudCatalog?: readonly CloudAgent[] | null;
  cloudAvatarMetadata?: readonly CloudAgentAvatarMetadata[];
  scionRegistry?: Pick<ReturnType<typeof import("@/hooks/useScionAgents").useScionAgents>, "data" | "isError">;
  addedCloudAgentIDs?: readonly string[];
  activeConversationId: string;
  activePane: WorkspacePane;
  agents: AgentLike[];
  autoSelectFallbackConversation?: boolean;
  authBusyProvider: string;
  authStatuses: CLIProxyAuthStatusMap;
  data: IMData | null;
  locale: LocaleCode;
  managerProfile: AgentProfileLike | null;
  managerProfileIncomplete: boolean | null;
  managerRuntimeUnavailable?: boolean | null;
  managerRuntimeWarning?: string;
  messageActionBusy: string;
  messageActionFeedback: MessageActionFeedback;
  messageListActive?: boolean;
  workspaceDialogOpen?: boolean;
  hasObservedWorkLease: ParticipantWorkStatus["hasObservedWorkLease"];
  stopWorkingTurn?: ParticipantWorkStatus["stopWorkingTurn"];
  workingParticipantsForRoom: ParticipantWorkStatus["workingParticipantsForRoom"];
  navigatePane: WorkspaceNavigationController["navigatePane"];
  onMessageAction: (
    action: MessageAction | null | undefined,
    message: MessageLike | null | undefined,
  ) => void | Promise<void>;
  onProviderLogin: (provider: string | null | undefined) => Promise<void>;
  openCSGAuthGuard: OpenCSGAuthGuard;
  preferredFallbackConversationId?: string;
  rooms: IMConversation[];
  selectComputer: WorkspaceNavigationController["selectComputer"];
  selectConversation: WorkspaceNavigationController["selectConversation"];
  setActiveConversationId: (id: string) => void;
  setBootstrapData: WorkspaceQuerySetter<IMData | null>;
  setShowToolCalls: WorkspaceUiState["setShowToolCalls"];
  showToolCalls: boolean;
  t: TranslateFn;
  theme: ThemeMode;
};

export type UseAgentControllerArgs = {
  onOpenCSGLogout?: () => Promise<boolean>;
  activePathname: string;
  workingParticipantsForRoom?: ParticipantWorkStatus["workingParticipantsForRoom"];
  activeConversationId: string;
  activePane: WorkspacePane;
  agents: AgentLike[];
  agentsLoaded: boolean;
  agentsQuery: UseQueryResult<AgentLike[]>;
  bootstrapConfig: RuntimeBootstrapConfig | null;
  data: IMData | null;
  hubTemplates: HubTemplate[];
  locale: LocaleCode;
  managerProfile: AgentProfileLike | null;
  modelProviders?: ModelProviderCatalog | null;
  modelProvidersLoaded?: boolean;
  openCSGAuthGuard: OpenCSGAuthGuard;
  onAgentDeleted?: (item: AgentLike) => void;
  onBrowseTemplates?: () => void;
  onTemplatePublished?: (template: HubTemplate) => void;
  profileDetailAgentID?: string;
  redirectToIncompleteManagerProfile?: boolean;
  refreshHubTemplates: (published?: HubTemplate) => Promise<void>;
  refreshWorkspaceAgents: (options?: FetchAgentsOptions) => Promise<AgentLike[]>;
  refreshWorkspaceBootstrap: () => Promise<IMData | null>;
  refreshWorkspaceBootstrapConfig: () => Promise<RuntimeBootstrapConfig | null>;
  refreshWorkspaceManagerProfile: () => Promise<AgentProfileLike | null>;
  refreshWorkspaceModelProviders?: () => Promise<ModelProviderCatalog | null>;
  rooms: IMConversation[];
  navigatePane: WorkspaceNavigationController["navigatePane"];
  selectAgent: WorkspaceNavigationController["selectAgent"];
  selectComputer: WorkspaceNavigationController["selectComputer"];
  selectConversation: WorkspaceNavigationController["selectConversation"];
  selectHub: WorkspaceNavigationController["selectHub"];
  selectModelProvider?: WorkspaceNavigationController["selectModelProvider"];
  setAgentsData: WorkspaceQuerySetter<AgentLike[]>;
  setBootstrapData: WorkspaceQuerySetter<IMData | null>;
  setManagerProfileData: WorkspaceQuerySetter<AgentProfileLike | null>;
  setSelectedHubTemplateId: WorkspaceUiState["setSelectedHubTemplateId"];
  t: TranslateFn;
};

export type AgentDetailSidePanelProps = AgentDetailPaneProps & {
  hasUnsavedDescription?: boolean;
  onClose: (
    restoreFocus?: boolean,
    options?: { skipUnsavedCheck?: boolean },
  ) => boolean | void | Promise<boolean | void>;
};
