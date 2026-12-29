import { matchAgentSkillShorthand } from "@/api/agentResources";
import { SidebarChevronIcon } from "@/components/business/Icons";
import { useComposerCompact } from "@/shared/layout/useComposerCompact";
import { usePersistedComposerDraft } from "@/hooks/usePersistedComposerDraft";
import { ComposerDraftSaveNotice } from "@/components/business/ComposerDraftSaveNotice";
import {
  clearComposerDraftIfMatches,
  forgetDraftCopy,
  getComposerDraft,
  linkCopiedDraft,
  releaseSentDraft,
  saveComposerDraft,
  startTaskDraftKey,
  subscribeToComposerDraft,
} from "@/shared/storage/composerDrafts";
import { isResourceSnapshot } from "@/models/agentResources";
import {
  scionRecipientIDs,
  scionCloudAgent,
  scionChatAgentID,
  scionChatUserID,
  scionAgentStatus,
  scionAgentAvatar,
} from "@/models/scion";
import { useScionAgents } from "@/hooks/useScionAgents";
import { useQuery } from "@tanstack/react-query";
import { scionRepositories } from "@/api/scionRooms";
import { isStoredTaskPromptMention, type TaskPromptMention, withoutTaskPromptFiles } from "./taskPromptMentions";
import conversationSendButtonStyles from "@/components/business/ConversationPane/ConversationSendButton.module.css";
import { CloudPrivacyDialog } from "@/components/business/CloudPrivacyDialog";
import { useCloudSendConsent } from "@/hooks/workspace/useCloudSendConsent";
import { usePersonalDrive } from "@/hooks/workspace/usePersonalDrive";
import { useCloudAgents } from "@/hooks/workspace/useCloudAgents";
import { createUUID } from "@/shared/lib/uuid";
import { ResourceTag } from "@/components/business/ResourceTag";
import {
  effectiveConversationProfile,
  matchesTaskDrive,
  supportsTaskConfiguration,
  type TaskConfiguration,
} from "@/models/taskConfiguration";
import { useCallback, useEffect, useId, useMemo, useRef, useState } from "react";
import { useSearchParams, useLocation, useNavigate } from "react-router-dom";
import {
  ArrowUp,
  Eraser,
  BookOpen,
  ClipboardCheck,
  FileText,
  Presentation,
  Search,
  RotateCcw,
  Square,
  Undo2,
  Users,
  X,
} from "lucide-react";
import {
  Button,
  Combobox,
  DismissibleInlineError,
  PopoverAnchor,
  PopoverContent,
  PopoverRoot,
  Tooltip,
} from "@/components/ui";
import { ChatSidePanel, useChatSidePanel } from "@/components/business/ChatSidePanel";
import { closeChatSideTab } from "@/models/chatSidePanel";
import { fileReferenceKey } from "@/models/fileReferences";
import { useWorkspaceControllerContext } from "@/hooks/workspace";
import { sendMessageRequest } from "@/api/im";
import { errorMessage } from "@/api/client";
import { localizeAPIError } from "@/shared/i18n";
import {
  agentRuntimeOptions,
  isManagerAgent,
  normalizeAuthProviderName,
  providerNeedsAuth,
  resolveAgentChannelUserID,
} from "@/models/agents";
import { modelProviderConfigUsesOpenCSG } from "@/models/modelProviders";
import { taskConversationTitle } from "@/models/taskConversations";
import { localIdentitiesMatch, RoomTypes, type IMConversation } from "@/models/conversations";
import styles from "./StartTaskPage.module.css";
import { TargetPicker } from "./components/TargetPicker";
import { parseTaskTarget, squadMembers, taskTargetKey, withoutRemoteMembers } from "./taskTarget";
import { teamMemberIDs, type WorkspaceTeam } from "@/models/tasks";
import {
  MentionPicker,
  SlashPicker,
  handleSlashPickerNavigation,
  type MentionPickerUser,
} from "@/components/business/ConversationPane";
import { AttachmentDraftStrip } from "@/components/business/ConversationPane/ConversationAttachments";
import { dataTransferHasFiles, filesFromDataTransfer } from "@/components/business/ConversationPane/attachmentFiles";
import { isComposerKeyboardEventComposing } from "@/models/composer";
import {
  attachmentSelectionError,
  createAttachmentDrafts,
  selectComposerAttachmentFiles,
  hasAttachmentFile,
  mergeComposerAttachments,
  type ComposerAttachmentDraft,
} from "@/models/attachments";
import { localFileResolver, markDirectFiles, prepareDirectFiles } from "@/models/directFiles";
import {
  builtinSlashCommandNames,
  composerActionSuggestions,
  matchComposerCommand,
  isManagementSlashCommand,
  normalizeSlashShorthandForPayload,
  suggestedSlashCommandNames,
  slashCommandLabel,
  slashShorthandCandidate,
} from "@/models/slashCommands";
import {
  buildSlashPickerState,
  slashCommandInputText,
  slashPickerQueryForDraft,
} from "@/hooks/workspace/useConversationController";
import { useInfiniteAgentSkills } from "@/hooks/workspace/useInfiniteAgentSkills";
import { useSlashSelection } from "@/hooks/workspace/useSlashSelection";
import { workspaceAccess } from "@/hooks/workspace/useWorkspaceDirectory";
import { useTaskPromptMentions } from "./useTaskPromptMentions";
import { TaskPromptEditor } from "./components/TaskPromptEditor";
import {
  ConversationResourcePicker,
  useComposerResourcePicker,
} from "@/components/business/ConversationResourcePicker";
import { ComposerSpeech } from "@/components/business/ConversationPane/ComposerSpeech";
import { ComposerAddMenu } from "@/components/business/ConversationPane/ComposerAddMenu";
import { isCSGClawPublishedAgent } from "@/models/cloudAgents";
import { cloudResourceScope } from "@/models/cloudResourceScope";
import {
  resourceMessageInput,
  resourceSegment,
  canSendResources,
  uniqueResources,
  resourceKey,
  type ResourceSnapshot,
} from "@/models/conversationResources";
import { TaskConfigurationToolbar } from "@/components/business/TaskConfigurationToolbar";
import { useWorkspaceDialogs } from "@/hooks/workspace/useWorkspaceDialogs";
import { relativeDriveFolder } from "@/shared/storage/taskDirectories";
import { TASK_EXAMPLES_HIDDEN_STORAGE_KEY } from "@/shared/storage/keys";
import "@/components/business/ConversationPane/ConversationPane.css";

function readStartDraft(stored: Record<string, unknown>) {
  return {
    text: typeof stored.text === "string" ? stored.text : "",
    resources: Array.isArray(stored.resources) ? stored.resources.filter(isResourceSnapshot) : [],
    mentions: Array.isArray(stored.mentions) ? stored.mentions.filter(isStoredTaskPromptMention) : [],
  };
}

const emptyStartDraft = readStartDraft({});

function serializeStartDraft(content: typeof emptyStartDraft) {
  return content.text || content.resources.length ? content : null;
}

export function StartTaskPage() {
  const location = useLocation();
  const [params] = useSearchParams();
  const initialTarget = params.get("cloud")
    ? `cloud:${params.get("cloud")}`
    : params.get("team")
      ? `team:${params.get("team")}`
      : params.get("agent")
        ? `agent:${params.get("agent")}`
        : "";
  return (
    <StartTaskForm
      key={JSON.stringify([location.pathname, initialTarget, location.state?.configuration?.workspace_dir])}
      initialTarget={location.state?.draftSelection?.target ?? initialTarget}
      initialConfiguration={location.state?.draftSelection?.configuration ?? location.state?.configuration}
    />
  );
}

function StartTaskForm({
  initialTarget,
  initialConfiguration,
}: {
  initialTarget: string;
  initialConfiguration?: TaskConfiguration;
}) {
  const controller = useWorkspaceControllerContext();
  const location = useLocation();
  const navigate = useNavigate();
  const [scionRepo, setScionRepo] = useState<string>(location.state?.draftSelection?.scionRepo || "");
  const rememberSelection = useCallback(
    (target: string, configuration: TaskConfiguration, repo = scionRepo) => {
      void navigate(
        { pathname: location.pathname, search: location.search, hash: location.hash },
        {
          replace: true,
          state: { ...location.state, draftSelection: { target, configuration, ...(repo ? { scionRepo: repo } : {}) } },
        },
      );
    },
    [location, navigate, scionRepo],
  );
  const cloud = useCloudAgents(controller.sidebarProps?.authStatus);
  const { openSettings } = useWorkspaceDialogs();
  const personalDrive = usePersonalDrive(controller.sidebarProps?.authStatus);
  const [draftConfiguration, setConfiguration] = useState<TaskConfiguration>(initialConfiguration || {});
  const configuration = useMemo(() => {
    if (!draftConfiguration.drive_id) return draftConfiguration;
    const drive = personalDrive.data;
    if (
      drive &&
      matchesTaskDrive(drive, draftConfiguration.drive_id) &&
      relativeDriveFolder(drive.mount_point, draftConfiguration.workspace_dir ?? "") !== undefined
    ) {
      return { ...draftConfiguration, drive_id: drive.drive_id };
    }
    return { ...draftConfiguration, drive_id: drive?.drive_id, workspace_dir: drive?.mount_point };
  }, [draftConfiguration, personalDrive.data]);
  const resolvingDrive = Boolean(
    draftConfiguration.drive_id &&
    controller.sidebarProps?.authStatus?.authenticated &&
    !personalDrive.data &&
    !personalDrive.unavailable,
  );
  const [{ target: targetOverride, revision, savedTeam }, setTarget] = useState<{
    target: string;
    revision: number;
    savedTeam?: WorkspaceTeam;
  }>({ target: initialTarget, revision: 0 });
  const target = targetOverride || location.state?.draftSelection?.target || "";
  const [openScionRequest, setOpenScionRequest] = useState<{ trigger: HTMLButtonElement; revision: number }>();
  const [openSquadRequest, setOpenSquadRequest] = useState(0);

  const [examplesHidden, setExamplesHidden] = useState(() => {
    try {
      return sessionStorage.getItem(TASK_EXAMPLES_HIDDEN_STORAGE_KEY) === "true";
    } catch {
      return false;
    }
  });
  const [removed, setRemoved] = useState<{
    key: string;
    attachments: { draft: ComposerAttachmentDraft; index: number }[];
  } | null>(null);
  const [attachmentWarning, setAttachmentWarning] = useState("");
  const [uploadProgress, setUploadProgress] = useState<number | null>(null);
  const [uploadFailed, setUploadFailed] = useState(false);
  const [slashQuery, setSlashQuery] = useState<string | null>(null);
  const [slashIndex, setSlashIndex] = useState(0);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const created = useRef<IMConversation | null>(null);
  const createdDraftKey = useRef<string | null>(null);
  const requestID = useRef(createUUID());
  const targetRevision = useRef(0);
  const sendID = useRef({ fingerprint: "", id: "" });
  const inFlight = useRef(false);
  const composing = useRef(false);
  const upload = useRef<AbortController | null>(null);
  const fileInput = useRef<HTMLInputElement>(null);
  const mentionRetryRef = useRef<HTMLButtonElement>(null);
  const editorRef = useRef<HTMLTextAreaElement>(null);
  const inlineSkillShortcut = useRef("");
  const composerBoxRef = useRef<HTMLDivElement>(null);
  const composerRowRef = useRef<HTMLDivElement>(null);
  useComposerCompact(composerBoxRef, composerRowRef, controller.ready && Boolean(controller.taskEntry));
  const pageRef = useRef<HTMLElement>(null);
  const panelTrigger = useRef<HTMLButtonElement>(null);
  const panelID = useId();
  const sidebar = controller.ready ? controller.sidebarProps : null;
  const sidePanel = useChatSidePanel(sidebar?.currentUserID ?? "", `start-task-${panelID}`, false);
  const agents = useMemo(() => sidebar?.workerAgentItems ?? [], [sidebar?.workerAgentItems]);
  const teams = useMemo(() => {
    const list = sidebar?.teams ?? [];
    return savedTeam && !list.some((team) => team.id === savedTeam.id) ? [savedTeam, ...list] : list;
  }, [sidebar?.teams, savedTeam]);
  const manager = agents.find(isManagerAgent);
  const selected = target || `agent:${manager?.id || agents[0]?.id || ""}`;
  const consent = useCloudSendConsent(selected);
  const remote = useScionAgents();
  const recipient = useMemo(() => parseTaskTarget(selected), [selected]);
  const remoteIDs = useMemo(
    () => (recipient.kind === "squad" ? recipient.members.filter((id) => id.startsWith("scion_remote:")) : []),
    [recipient],
  );
  const cloudAgents = [
    ...cloud.agents,
    ...(remote.data?.agents ?? [])
      .filter(
        (agent) =>
          agent.favorite ||
          selected === "cloud:scion_remote:" + agent.agent_id ||
          remoteIDs.includes("scion_remote:" + agent.agent_id),
      )
      .map(scionCloudAgent),
  ];
  const selectedCloud = cloudAgents.find((agent) => selected === `cloud:${agent.id}`);
  const scionChat = selectedCloud?.scion;
  const scope = scionChat?.repo_scope_policy;
  const namespaceRepos = useQuery({
    queryKey: ["scion-repositories", "chat", remote.data?.owner, scionChat?.namespace],
    enabled: scope?.mode === "namespace_all",
    queryFn: ({ signal }) => scionRepositories(signal),
    retry: false,
  });
  const chatRepos =
    scope?.mode === "namespace_all"
      ? (namespaceRepos.data?.repos ?? []).filter((repo) =>
          repo.replace(/^user\//, "").startsWith((scionChat?.namespace ?? "").replace(/^user\//, "") + "/"),
        )
      : (scope?.repos ?? []).map((item) => item.repo);
  const chatRepo = chatRepos.length === 1 ? chatRepos[0] : chatRepos.includes(scionRepo) ? scionRepo : "";
  const chatNeedsRepo = !!scionChat && scope?.mode !== "no_repo" && !chatRepo;
  const scionChatBusy = !!scionChat && scionAgentStatus(scionChat) !== "scionAvailable";
  const selectedAgent = agents.find((agent) => selected === `agent:${agent.id}`);
  const managerDirect = Boolean(manager && selectedAgent?.id === manager.id);
  const selectedTeam = teams.find((team) => selected === `team:${team.id}`);
  const scion = !!scionRepo && !selected.startsWith("cloud:");
  const isGroup = Boolean(selectedTeam) || recipient.kind === "solo" || recipient.kind === "squad";
  const groupAgentIDs = useMemo(() => {
    const ids =
      recipient.kind === "squad"
        ? squadMembers(recipient, manager?.id).filter((id) => !id.startsWith("scion_remote:"))
        : selectedTeam
          ? teamMemberIDs(selectedTeam)
          : [];
    if (manager?.id && isGroup && (!scion || recipient.kind === "solo" || ids.includes(manager.id))) {
      return [...new Set([manager.id, ...ids])];
    }
    return ids;
  }, [recipient, selectedTeam, manager?.id, scion, isGroup]);
  const scionConfiguration = {
    ...configuration,
    workspace_dir: undefined,
    drive_id: undefined,
    scion_repository: undefined,
  };
  const leaderID = recipient.kind === "squad" ? recipient.leader : selectedTeam?.lead_agent_id;
  const coordinator = scion && leaderID ? agents.find((agent) => localIdentitiesMatch(agent.id, leaderID)) : manager;
  const peerRoom = isGroup && scion;
  const requiresScion = remoteIDs.length > 0 && !scion;
  const cloudTarget = selected.startsWith("cloud:");
  const speechAgentID = cloudTarget ? "" : (selectedAgent ?? coordinator)?.id || "";
  const cloudRecipientUnavailable = cloudTarget && !selectedCloud;
  const workspaceDir =
    !cloudTarget && !scion && (!selectedAgent || supportsTaskConfiguration(selectedAgent))
      ? configuration.workspace_dir
      : undefined;
  const access = workspaceAccess(
    controller.sidebarProps?.authStatus,
    scion ? undefined : (configuration.drive_id ?? draftConfiguration.drive_id),
    personalDrive.isSuccess ? personalDrive.data : undefined,
  );
  const automaticWorkspace = !cloudTarget && !selectedAgent && !workspaceDir;
  const workspaceAgent = cloudTarget || scion || automaticWorkspace ? undefined : (selectedAgent ?? manager);
  const workspaceAgentID = workspaceAgent?.id || "";
  const userID = sidebar?.currentUserID ?? "";
  const awaitingAgent = selected.startsWith("agent:") && !selectedAgent;
  const pendingDraftKey = startTaskDraftKey(userID, `pending:${target || "default"}`, "", workspaceDir);
  const draftKey =
    createdDraftKey.current ??
    (awaitingAgent
      ? pendingDraftKey
      : startTaskDraftKey(
          userID,
          selected,
          selectedCloud?.connectionID ?? "",
          scionChat
            ? "scion://" + chatRepo
            : scion
              ? "scion://" + scionRepo
              : workspaceDir ||
                (selectedAgent ? String(agentRuntimeOptions(selectedAgent).local_workspace_dir || "") : ""),
        ));

  function draftKeyForWorkspace(dir: string | undefined, recipientKey = selected) {
    if (awaitingAgent && recipientKey === selected) {
      return startTaskDraftKey(userID, `pending:${target || "default"}`, "", dir);
    }
    const agent =
      recipientKey === selected ? selectedAgent : agents.find((item) => recipientKey === `agent:${item.id}`);
    return startTaskDraftKey(
      userID,
      recipientKey,
      selectedCloud?.connectionID ?? "",
      dir || (agent ? String(agentRuntimeOptions(agent).local_workspace_dir || "") : ""),
    );
  }
  const removedAttachments = removed?.key === draftKey ? removed.attachments : [];
  const {
    draft: startDraft,
    update: updateStartDraft,
    retrySave: retrySaveStartDraft,
    dismissSaveError: dismissStartDraftSaveError,
  } = usePersistedComposerDraft(draftKey, readStartDraft, serializeStartDraft);
  useEffect(() => {
    if (!selectedAgent || !pendingDraftKey || createdDraftKey.current) return;
    const pending = readStartDraft(getComposerDraft(pendingDraftKey).content);
    if (!pending.text) return;
    const current = getComposerDraft(draftKey);
    const content = readStartDraft(current.content);
    const text = content.text ? `${content.text}\n\n${pending.text}` : pending.text;
    saveComposerDraft(draftKey, { ...content, text }, current.attachments);
    // Only drop the draft this tab read; another tab may have saved since.
    clearComposerDraftIfMatches(pendingDraftKey, getComposerDraft(pendingDraftKey));
    if (!target) rememberSelection(selected, configuration);
  }, [configuration, draftKey, pendingDraftKey, rememberSelection, selected, selectedAgent, target]);
  const {
    content: { text: draft, resources: storedResources, mentions },
    attachments,
  } = startDraft;
  const attachmentOnly = Boolean(
    scionChat || (selectedCloud && isCSGClawPublishedAgent(selectedCloud) && !selectedCloud.relayResourceQuery),
  );
  const resources = attachmentOnly ? [] : storedResources;
  const selectedAttachments = attachments.filter(hasAttachmentFile);
  const resolvePath = localFileResolver(
    window.csgclawDesktop?.getFilePath,
    cloudTarget,
    selectedAgent ? [selectedAgent] : isGroup ? groupAgentIDs.map((id) => agents.find((item) => item.id === id)) : [],
  );
  const directFiles = Boolean(resolvePath);
  const missingAttachments = attachments.length !== selectedAttachments.length;

  function setDraft(text: string, mentions: TaskPromptMention[] = []) {
    updateStartDraft(draftKey, (current) => ({ ...current, content: { ...current.content, text, mentions } }));
    if (text && !target && selectedAgent) rememberSelection(selected, configuration);
  }

  function carryDraftTo(nextKey: string, changingRepository = false) {
    if (!draftKey || !nextKey || nextKey === draftKey) return;
    const targetDraft = getComposerDraft(nextKey);
    const existing = readStartDraft(targetDraft.content);
    if (existing.text || existing.resources.length || targetDraft.attachments.length) return;
    const sourceDraft = getComposerDraft(draftKey);
    const source = readStartDraft(sourceDraft.content);
    if (!source.text && !source.resources.length && !sourceDraft.attachments.length) return;
    // Text, resources, and uploaded attachments belong to the draft, not the
    // directory. File mentions are workspace paths, so strip those below.
    const next = withoutTaskPromptFiles(source.text, source.mentions);
    const mentions = changingRepository
      ? next.mentions.filter((item) => "userId" in item && !scionChatAgentID(item.userId))
      : next.mentions;
    saveComposerDraft(
      nextKey,
      serializeStartDraft({ text: next.text, resources: source.resources, mentions }),
      sourceDraft.attachments,
    );
    linkCopiedDraft(draftKey, nextKey);
  }

  function changeRepository(value: string) {
    if (created.current || inFlight.current || value === scionRepo) return;
    const nextTarget =
      remoteIDs.length && recipient.kind === "squad"
        ? taskTargetKey(withoutRemoteMembers(recipient, manager?.id))
        : selected;
    const nextConfiguration: TaskConfiguration =
      nextTarget === selected ? { ...configuration, scion_repository: undefined } : {};
    const nextKey = draftKeyForWorkspace(value ? "scion://" + value : nextConfiguration.workspace_dir, nextTarget);
    carryDraftTo(nextKey, true);
    promptMentions.reset();
    resetFilePanel(!!value, true);
    setRemoved(null);
    setAttachmentWarning("");
    setUploadFailed(false);
    setSlashQuery(null);
    if (nextTarget !== selected) setTarget({ target: nextTarget, revision: ++targetRevision.current });
    setConfiguration(nextConfiguration);
    rememberSelection(nextTarget, nextConfiguration, value);
    setScionRepo(value);
    requestID.current = createUUID();
  }

  function setResources(change: ResourceSnapshot[] | ((current: ResourceSnapshot[]) => ResourceSnapshot[])) {
    updateStartDraft(draftKey, (current) => ({
      ...current,
      content: {
        ...current.content,
        resources: typeof change === "function" ? change(current.content.resources) : change,
      },
    }));
  }

  function setAttachments(attachments: ComposerAttachmentDraft[]) {
    updateStartDraft(draftKey, (current) => ({ ...current, attachments }));
    if (attachments.length && !target && selectedAgent) rememberSelection(selected, configuration);
  }

  const mentionMembers = useMemo(() => {
    const ids = new Set(groupAgentIDs);
    return agents
      .filter((agent) => (selectedAgent ? agent.id === selectedAgent.id : isGroup && ids.has(agent.id || "")))
      .map(
        (agent): MentionPickerUser => ({
          id: resolveAgentChannelUserID(agent) || agent.id || "",
          name: agent.name || agent.user_name || agent.id,
          display_name: agent.display_name || undefined,
          avatar: agent.avatar,
          role: agent.role,
        }),
      )
      .concat(
        (remote.data?.agents ?? [])
          .filter((agent) => remoteIDs.includes("scion_remote:" + agent.agent_id))
          .map(
            (agent): MentionPickerUser => ({
              id: scionChatUserID(agent.agent_id),
              name: agent.display_name,
              display_name: agent.display_name + " · Scion",
              role: "cloud",
              avatar: scionAgentAvatar(agent.agent_id, agent.avatar),
            }),
          ),
      );
  }, [agents, selectedAgent, isGroup, groupAgentIDs, remote.data, remoteIDs]);
  const resourceAgentID = selectedCloud
    ? attachmentOnly
      ? undefined
      : cloudResourceScope(selectedCloud.id, selectedCloud.connectionID)
    : supportsTaskConfiguration(selectedAgent)
      ? selectedAgent?.id || undefined
      : undefined;
  const [speechActive, setSpeechActive] = useState(false);
  const resourcePicker = useComposerResourcePicker({
    resourceAgentID,
    onPickResources: (items) => setResources((current) => uniqueResources([...current, ...items])),
    editorRef,
    selected: resources,
    disabled: busy,
  });
  const promptMentions = useTaskPromptMentions({
    directFiles,
    value: draft,
    onChange: setDraft,
    chosen: mentions,
    workspaceAccess: access,
    members: mentionMembers,
    editorRef,
    workspaceAgentID,
    workspaceDir,
    scionRepository: scion ? scionRepo : undefined,
    disabled: busy || resourcePicker.active,
  });
  const slashAgentID = cloudTarget ? "" : (selectedAgent || coordinator)?.id || "";
  const slashEnabled = !busy && !resourcePicker.active;
  const skills = useInfiniteAgentSkills(
    slashAgentID,
    slashQuery,
    Boolean(slashAgentID && slashEnabled),
    Boolean(resourceAgentID),
  );
  const slashState = useMemo(
    () =>
      buildSlashPickerState({
        draftText: draft,
        enabled: slashEnabled,
        canManage: managerDirect,
        query: slashQuery,
        skillOptions: skills.items,
        t: sidebar?.t,
      }),
    [draft, managerDirect, sidebar?.t, slashEnabled, slashQuery, skills.items],
  );
  useSlashSelection(slashState.candidates, slashIndex, setSlashIndex, JSON.stringify([slashAgentID, slashQuery]));
  if (!controller.ready || !sidebar || !controller.taskEntry) return null;
  const readySidebar = sidebar;
  const { t } = sidebar;
  const entry = controller.taskEntry;
  function recipientProfiles(prompt: string) {
    if (selectedCloud) return [];
    let recipients = [selectedAgent ?? manager];
    if (scion && !selectedAgent) {
      const addressed = scionRecipientIDs(
        promptMentions.serialize(prompt),
        mentionMembers,
        resolveAgentChannelUserID(coordinator) || coordinator?.id,
      );
      recipients = agents.filter((agent) =>
        addressed.some(
          (id) => localIdentitiesMatch(id, resolveAgentChannelUserID(agent)) || localIdentitiesMatch(id, agent.id),
        ),
      );
    }
    return recipients.flatMap((agent) =>
      agent
        ? [effectiveConversationProfile(agent, selectedAgent ? configuration : undefined, controller.modelProviders)]
        : [],
    );
  }
  const missingModel = (profile: ReturnType<typeof effectiveConversationProfile>) =>
    profile?.profile_complete === false || !profile?.model_id;
  const modelMissing = recipientProfiles(draft).some(missingModel);
  const targetName =
    selectedCloud?.name ||
    selectedAgent?.name ||
    selectedTeam?.title ||
    (recipient.kind === "squad"
      ? t("iaSquadChip", { count: groupAgentIDs.length + remoteIDs.length })
      : t("taskEntrySolo"));

  function resetFilePanel(nextCloud = cloudTarget, clearDrafts = false) {
    sidePanel.patch((current) => {
      const next = current.tabs.reduce(
        (state, tab) =>
          (tab.kind === "file" && (!tab.draft || clearDrafts)) || (nextCloud && tab.kind === "files")
            ? closeChatSideTab(state, tab.id)
            : state,
        current,
      );
      return { tabs: next.tabs, activeID: next.activeID, directory: "", agentID: "" };
    });
  }

  function messageInput(prompt: string, matchedSkill = "") {
    if (selectedCloud && !resources.length) return { content: prompt.trim(), resource_refs: [] };
    if (selectedCloud)
      return resourceMessageInput(
        resources.map((resource) => resourceSegment(resource)),
        prompt.trim(),
      );
    const content = promptMentions.serialize(prompt).trim();
    return supportsTaskConfiguration(selectedAgent)
      ? resourceMessageInput(
          resources.map((resource) => resourceSegment(resource)),
          content,
          matchedSkill,
        )
      : { content: normalizeSlashShorthandForPayload(content, matchedSkill), resource_refs: [] };
  }
  const actionSuggestions = resourcePicker.active ? [] : composerActionSuggestions(draft, managerDirect);
  const composerHelpId = `${panelID}-composer-help`;
  const draftInput = messageInput(draft);
  const draftFileCount = promptMentions.fileReferences(draft).length;
  const cloudOffline = Boolean(selectedCloud && selectedCloud.status !== "online");
  const cannotSend =
    requiresScion ||
    speechActive ||
    (!scion && resolvingDrive) ||
    busy ||
    (awaitingAgent && !target) ||
    cloudRecipientUnavailable ||
    chatNeedsRepo ||
    scionChatBusy ||
    (scionChat && attachments.length > 0) ||
    cloudOffline ||
    missingAttachments ||
    resourcePicker.active ||
    !canSendResources(draftInput.content, draftInput.resource_refs, attachments.length + draftFileCount) ||
    Boolean(modelMissing);
  const sendLabel = t(uploadProgress !== null ? "stopSending" : peerRoom ? "send" : "taskEntryStart");

  function syncSlash(editor: HTMLTextAreaElement) {
    const query =
      !composing.current && editor.selectionStart === editor.selectionEnd
        ? slashPickerQueryForDraft(editor.value.slice(0, editor.selectionStart))
        : null;
    if (query === slashQuery) return;
    setSlashQuery(query);
    setSlashIndex(0);
  }

  function applySlashCandidate(name: string) {
    const editor = editorRef.current;
    if (!editor || !name || (!managerDirect && suggestedSlashCommandNames.includes(name))) return;
    const start = editor.value.length - editor.value.trimStart().length;
    const command = matchComposerCommand(editor.value);
    const end =
      command?.[0].length ??
      (editor.value.trimStart().startsWith("/")
        ? start + (editor.value.slice(start).match(/^\S+/u)?.[0].length ?? 0)
        : editor.value.length);
    const isCommand = builtinSlashCommandNames.includes(name) || suggestedSlashCommandNames.includes(name);
    inlineSkillShortcut.current = isCommand || resourceAgentID ? "" : slashCommandInputText(name).trimEnd();
    if (!isCommand && resourceAgentID) {
      setResources((current) => uniqueResources([...current, { source: "skill", id: name, name, type: "skill" }]));
      editor.setRangeText("", 0, end, "end");
    } else {
      editor.setRangeText(
        slashCommandInputText(slashCommandLabel(name, t)).trimEnd() + (end === editor.value.length ? " " : ""),
        start,
        end,
        "end",
      );
    }
    promptMentions.change(editor);
    setSlashQuery(null);
    editor.focus();
  }

  function startCreationWithManager(kind: "agent" | "team") {
    if (!manager?.id) {
      setError(t("taskEntryManagerMissing"));
      return false;
    }
    const managerTarget = `agent:${manager.id}`;
    const command = kind === "team" ? "创建智能体团队" : "创建智能体";
    const commandLine = `/${slashCommandLabel(command, t)}\n`;
    const templates = { agent: t("slashCreateAgentPromptTemplate"), team: t("slashCreateTeamPromptTemplate") };
    const template = templates[kind];
    const supplementPrefix = t("slashCreationSupplement", { text: "" });
    const userText = (value: string) => {
      const text = value.trim();
      if (!isManagementSlashCommand(text)) return text;
      const body = text.slice(matchComposerCommand(text)?.[0].length).trim();
      for (const starter of Object.values(templates)) {
        if (body === starter) return "";
        const prefix = `${starter}\n\n${supplementPrefix}`;
        if (body.startsWith(prefix)) return body.slice(prefix.length);
      }
      return body;
    };
    const typed = managerDirect ? "" : userText(draft);
    const managerDraftKey = startTaskDraftKey(
      userID,
      managerTarget,
      "",
      String(agentRuntimeOptions(manager).local_workspace_dir || ""),
    );
    if (!managerDirect) {
      targetRevision.current++;
      requestID.current = createUUID();
      promptMentions.reset();
      resetFilePanel(false, true);
      setRemoved(null);
      setAttachmentWarning("");
      setUploadFailed(false);
      setScionRepo("");
      setTarget({ target: managerTarget, revision: targetRevision.current });
      setConfiguration({});
      rememberSelection(managerTarget, {}, "");
    }
    const destination = managerDirect ? draftKey : managerDraftKey;
    updateStartDraft(destination, (current) => {
      const previous = userText(current.content.text);
      const alreadyIncluded = typed && `\n\n${previous}\n\n`.includes(`\n\n${typed}\n\n`);
      const supplement = [alreadyIncluded ? "" : typed, previous].filter(Boolean).join("\n\n");
      const body = supplement ? `${template}\n\n${t("slashCreationSupplement", { text: supplement })}` : template;
      const text = commandLine + body;
      // The existing Manager text is the suffix of both drafts, after trimming trailing whitespace.
      const previousEnd = current.content.text.trimEnd().length;
      const shift = text.length - previousEnd;
      return {
        ...current,
        content: {
          ...current.content,
          text,
          mentions: current.content.mentions
            .filter((mention) => mention.start >= previousEnd - previous.length && mention.end <= previousEnd)
            .map((mention) => ({ ...mention, start: mention.start + shift, end: mention.end + shift })),
        },
      };
    });
    inlineSkillShortcut.current = "";
    setSlashQuery(null);
    setError("");
    requestAnimationFrame(() => {
      const editor = editorRef.current;
      if (!editor) return;
      editor.focus();
      editor.setSelectionRange(commandLine.length, commandLine.length);
      editor.scrollTop = 0;
    });
    return true;
  }

  function insertSuggestedCommand(name: string) {
    const editor = editorRef.current;
    if (!editor || !managerDirect) return;
    editor.setRangeText(`${slashCommandInputText(slashCommandLabel(name, t)).trimEnd()}\n`, 0, 0, "preserve");
    promptMentions.change(editor);
    setSlashQuery(null);
    editor.focus();
  }

  function removePromptShortcut(editor: HTMLTextAreaElement): boolean {
    const caret = editor.selectionStart;
    if (caret !== editor.selectionEnd) return false;

    const command = matchComposerCommand(editor.value);
    const skill = inlineSkillShortcut.current;
    const trimmed = editor.value.trimStart();
    const matchesSkill = skill && trimmed.startsWith(skill) && /^(?:\s|$)/u.test(trimmed.slice(skill.length));
    const start = command?.[1].length ?? editor.value.length - trimmed.length;
    const end = command?.[0].length ?? (matchesSkill ? start + skill.length : start);
    const separator = /^[ \n]/u.test(editor.value.slice(end)) ? 1 : 0;
    if (end > start && caret > start && caret <= end + separator) {
      editor.setRangeText("", start, end + separator, "end");
      inlineSkillShortcut.current = "";
      promptMentions.change(editor);
      syncSlash(editor);
      return true;
    }

    if (caret === 0 && resources.at(-1)?.type === "skill") {
      setResources((current) => current.slice(0, -1));
      return true;
    }
    return false;
  }

  function resetDraftUI() {
    setRemoved(null);
    setAttachmentWarning("");
    setUploadFailed(false);
    setSlashQuery(null);
    setError("");
    promptMentions.reset();
    resetFilePanel(cloudTarget, true);
  }

  function clearDraft() {
    forgetDraftCopy(draftKey);
    updateStartDraft(draftKey, () => ({ content: emptyStartDraft, attachments: [] }));
    resetDraftUI();
  }

  function addAttachments(files: File[]) {
    if (busy || awaitingAgent || cloudRecipientUnavailable || !files.length) return;
    if (scionChat) {
      setAttachmentWarning(t("scionChatTextOnly"));
      return;
    }
    const selection = selectComposerAttachmentFiles(files, attachments);
    setAttachmentWarning(attachmentSelectionError(selection, t));
    if (!selection.files.length) return;
    setAttachments(mergeComposerAttachments(attachments, createAttachmentDrafts(selection.files)));
    setRemoved(null);
    setUploadFailed(false);
  }

  function removeAttachment(id: string) {
    const index = attachments.findIndex((item) => item.id === id);
    if (busy || index < 0) return;
    setAttachments(attachments.filter((item) => item.id !== id));
    setRemoved({ key: draftKey, attachments: [...removedAttachments, { draft: attachments[index], index }] });
    setAttachmentWarning("");
    setUploadFailed(false);
  }

  function undoRemoveAttachments() {
    const next = [...attachments];
    for (const { draft, index } of [...removedAttachments].reverse()) next.splice(index, 0, draft);
    setAttachments(next);
    setRemoved(null);
  }

  async function start(empty = false, prompt = draft, confirmed = false, submittedDraft = getComposerDraft(draftKey)) {
    if (speechActive || requiresScion || chatNeedsRepo || scionChatBusy || (scionChat && attachments.length)) return;
    if (!empty && !managerDirect && isManagementSlashCommand(prompt)) {
      setError(t("slashManagerOnly"));
      return;
    }
    const draftInput = messageInput(prompt);
    const fileReferences = selectedCloud ? [] : promptMentions.fileReferences(prompt);
    if (
      inFlight.current ||
      (!scion && resolvingDrive) ||
      (awaitingAgent && !target) ||
      cloudRecipientUnavailable ||
      cloudOffline ||
      (!empty &&
        (missingAttachments ||
          !canSendResources(draftInput.content, draftInput.resource_refs, attachments.length + fileReferences.length)))
    )
      return;
    if (!selectedCloud && !selectedAgent && !isGroup) {
      setError(t("taskEntryMissingTarget"));
      return;
    }
    if (selectedCloud && selectedCloud.status !== "online") {
      setError(t("cloudChatOffline"));
      return;
    }
    if (
      !empty &&
      selectedCloud &&
      !confirmed &&
      consent.request(() => void start(false, prompt, true, submittedDraft), attachments.length > 0)
    )
      return;
    inFlight.current = true;
    setBusy(true);
    setError("");
    const releaseDraft = subscribeToComposerDraft(draftKey, () => {});
    try {
      const files = prepareDirectFiles(
        selectedAttachments.map(({ file }) => file),
        resolvePath,
      );
      if (!empty && !files) throw new Error(t("attachmentReselect"));
      const profiles = recipientProfiles(prompt);
      if (profiles.some(missingModel)) throw new Error(t("taskEntryModelMissing"));
      const matchedSkill =
        !empty && slashAgentID && slashShorthandCandidate(draftInput.content)?.name === "use-skill"
          ? await matchAgentSkillShorthand(draftInput.content, slashAgentID, Boolean(resourceAgentID)).catch(() => "")
          : "";
      const input = matchedSkill ? messageInput(prompt, matchedSkill) : draftInput;
      if (
        matchedSkill &&
        !canSendResources(input.content, input.resource_refs, attachments.length + fileReferences.length)
      ) {
        setError(t("composerResourceMessageInvalid"));
        return;
      }
      if (!empty) {
        if (profiles.some(modelProviderConfigUsesOpenCSG) && !readySidebar.onRequireOpenCSGAuthentication?.()) return;
        if (
          profiles.some((profile) => {
            const provider = normalizeAuthProviderName(profile?.provider);
            return (
              providerNeedsAuth(provider) &&
              controller.agentViewProps?.authStatuses?.[provider]?.authenticated === false
            );
          })
        )
          throw new Error(t("authRequired"));
      }
      let room = created.current;
      if (!room) {
        const members = selectedCloud
          ? []
          : selectedAgent
            ? [resolveAgentChannelUserID(selectedAgent) || selectedAgent.id || ""]
            : Array.from(
                new Set(
                  groupAgentIDs.map((id) => resolveAgentChannelUserID(agents.find((item) => item.id === id)) || id),
                ),
              ).filter(Boolean);
        if (!selectedCloud && !selectedAgent && !coordinator) throw new Error(t("taskEntryManagerMissing"));
        if (
          (recipient.kind === "squad" &&
            (groupAgentIDs.length + remoteIDs.length < 2 || !groupAgentIDs.includes(coordinator?.id || ""))) ||
          groupAgentIDs.some((id) => !agents.some((agent) => agent.id === id))
        ) {
          throw new Error(t(recipient.kind === "squad" ? "iaSquadMembersMissing" : "taskEntryMembersMissing"));
        }
        room = await entry.create({
          auto_title: Boolean(selectedAgent && !selectedCloud),
          title: taskConversationTitle(prompt, `${targetName} · ${new Date().toLocaleString(readySidebar.locale)}`),
          member_ids: members,
          cloud_agent: scionChat
            ? { provider: "scion", agent_id: scionChat.agent_id, connection_id: "", repository: chatRepo }
            : selectedCloud
              ? { agent_id: selectedCloud.id, connection_id: selectedCloud.connectionID }
              : undefined,
          type: selectedAgent || selectedCloud ? RoomTypes.free : scion ? RoomTypes.scion : RoomTypes.onDemand,
          ...(isGroup && scion && coordinator
            ? { coordinator_id: resolveAgentChannelUserID(coordinator) || coordinator.id || undefined }
            : {}),
          ...(remoteIDs.length
            ? { scion_remote_members: remoteIDs.map((id) => ({ agent_id: id.slice("scion_remote:".length) })) }
            : {}),
          ...(scion ? { scion_repository: scionRepo } : {}),
          is_direct: Boolean(selectedAgent || selectedCloud),
          configuration:
            selectedCloud || (scion && !selectedAgent)
              ? undefined
              : selectedAgent
                ? supportsTaskConfiguration(selectedAgent)
                  ? scion
                    ? scionConfiguration
                    : configuration
                  : undefined
                : empty && !configuration.workspace_dir && !configuration.drive_id
                  ? undefined
                  : { workspace_dir: configuration.workspace_dir, drive_id: configuration.drive_id },
          source_team_id: selectedTeam?.id,
          manager_id:
            isGroup && (!scion || groupAgentIDs.includes(manager?.id || ""))
              ? resolveAgentChannelUserID(manager) || manager?.id || undefined
              : undefined,
          client_request_id: requestID.current,
          locale: readySidebar.locale,
        });
        created.current = room;
        createdDraftKey.current = draftKey;
        if (room.configuration) {
          if (room.configuration.workspace_dir !== workspaceDir) resetFilePanel();
          setConfiguration(room.configuration);
        }
      }
      if (!empty && files) {
        const content = files.content(input.content);
        const fingerprint = JSON.stringify([
          content,
          input.resource_refs,
          fileReferences,
          selectedAttachments.map(({ file }) => [file.name, file.size, file.lastModified]),
        ]);
        if (sendID.current.fingerprint !== fingerprint) sendID.current = { fingerprint, id: createUUID() };
        const messageFiles = files.attachments;
        const payload = {
          room_id: room.id,
          sender_id: readySidebar.currentUserID,
          content,
          metadata: files.metadata,
          resource_refs: input.resource_refs,
          ...(fileReferences.length ? { file_references: fileReferences } : {}),
          attachments: messageFiles,
          client_message_id: sendID.current.id,
          locale: readySidebar.locale,
        };
        if (messageFiles.length) {
          upload.current = new AbortController();
          setUploadProgress(0);
          setUploadFailed(false);
        }
        const message = upload.current
          ? await sendMessageRequest(payload, { signal: upload.current.signal, onUploadProgress: setUploadProgress })
          : await sendMessageRequest(payload);
        releaseSentDraft(draftKey, submittedDraft);
        // The send owns the persistent removal; this is only the local UI reset.
        // A second unconditional clear here would delete a draft another tab
        // saved between releaseSentDraft's compare and this line.
        resetDraftUI();
        entry.onMessage(room.id, message);
      }
      entry.open(room);
    } catch (cause) {
      if (!upload.current?.signal.aborted) {
        setUploadFailed(Boolean(upload.current));
        setError(localizeAPIError(cause, t, errorMessage(cause, t("sendFailed"))));
      }
    } finally {
      releaseDraft();
      upload.current = null;
      setUploadProgress(null);
      inFlight.current = false;
      setBusy(false);
    }
  }

  const examples =
    selectedAgent || selectedCloud
      ? [
          { key: "knowledgeCard", icon: BookOpen },
          { key: "meetingNotes", icon: FileText },
          { key: "aiTrends", icon: Presentation },
        ]
      : [
          { key: "members", icon: Users },
          { key: "research", icon: Search },
          { key: "review", icon: ClipboardCheck },
        ];
  return (
    <section className={styles.page} ref={pageRef}>
      {selectedCloud && consent.dialog ? (
        <CloudPrivacyDialog scion={!!scionChat} agentName={selectedCloud.name} confirmation={consent.dialog} t={t} />
      ) : null}
      <div className={styles.main}>
        {!sidePanel.state.open ? (
          <Tooltip content={t("chatSideExpand")}>
            <Button
              ref={panelTrigger}
              className={styles.panelToggle}
              iconOnly
              size="sm"
              variant="tertiaryGray"
              aria-label={t("chatSideExpand")}
              onClick={() => sidePanel.patch({ open: true })}
            >
              <SidebarChevronIcon direction="left" />
            </Button>
          </Tooltip>
        ) : null}
        <div className={styles.inner}>
          <header className={styles.head}>
            <h1>{t("iaStartTitle")}</h1>
            <p>
              {scionChat
                ? t("scionChatHint")
                : selectedAgent || selectedCloud
                  ? t("iaStartSubtitleDirect", { name: manager?.display_name || t("managerRoleBadge") })
                  : scion
                    ? t("scionStartCoordinator", {
                        name: coordinator?.display_name || coordinator?.name || t("managerRoleBadge"),
                      })
                    : leaderID && !localIdentitiesMatch(leaderID, manager?.id)
                      ? t("scionLocalLeaderHint", {
                          name: manager?.display_name || manager?.name || t("managerRoleBadge"),
                        })
                      : t("iaStartSubtitleRooms")}
            </p>
          </header>
          <div className={styles.pane}>
            <TargetPicker
              agents={agents}
              cloudAgents={cloudAgents}
              teams={teams}
              usersById={sidebar.usersById}
              currentUserID={sidebar.currentUserID}
              value={recipient}
              repository={scionRepo}
              openSquadRequest={openSquadRequest}
              onCreateTeam={readySidebar.onCreateTeam}
              teamActionBusy={readySidebar.teamActionBusy}
              onChange={(value, savedTeam, selectedRepo) => {
                targetRevision.current++;
                requestID.current = createUUID();
                promptMentions.reset();
                resetFilePanel(value.kind === "cloud", true);
                setRemoved(null);
                setAttachmentWarning("");
                setUploadFailed(false);
                setSlashQuery(null);
                const nextTarget = taskTargetKey(value);
                const nextRepo = value.kind === "cloud" ? "" : (selectedRepo ?? scionRepo);
                setScionRepo(nextRepo);
                setTarget({ target: nextTarget, revision: targetRevision.current, savedTeam });
                rememberSelection(nextTarget, {}, nextRepo);
                setConfiguration({});
              }}
              locked={busy || Boolean(created.current)}
              t={t}
              onCreateWithManager={startCreationWithManager}
            />
            {scionChat && scope?.mode !== "no_repo" && (
              <div className={styles.scionChatScope}>
                {chatRepos.length === 1 ? (
                  <span>
                    {t("scionRepo")} · {chatRepo}
                  </span>
                ) : (
                  <Combobox
                    value={chatRepo}
                    placeholder={t("scionChatRepoRequired")}
                    triggerProps={{ "aria-label": t("scionRepo") }}
                    searchPlaceholder={t("scionSearch")}
                    emptyLabel={t("scionNoRepos")}
                    loading={namespaceRepos.isPending && scope?.mode === "namespace_all"}
                    disabled={busy || !!created.current}
                    options={chatRepos.map((repo) => ({ label: repo, value: repo }))}
                    onValueChange={(repo) => {
                      setScionRepo(repo);
                      rememberSelection(selected, {}, repo);
                      requestID.current = createUUID();
                    }}
                  />
                )}
              </div>
            )}
            {scionChatBusy && scionChat && <p role="status">{t(scionAgentStatus(scionChat))}</p>}
            {!selectedCloud && (modelMissing || !agents.length) ? (
              <div className={styles.setup} role="status">
                <strong>{t("iaStartNeedsModelTitle")}</strong>
                <p>{t(modelMissing ? "taskEntryModelMissing" : "taskEntryNoAgents")}</p>
                <Button
                  variant="primary"
                  size="sm"
                  onClick={() =>
                    selectedAgent ? void controller.openAgentSettings(selectedAgent) : openSettings("models")
                  }
                >
                  {t("iaStartNeedsModelAction")}
                </Button>
              </div>
            ) : null}
            <div className={styles.composerGroup}>
              <ComposerDraftSaveNotice
                onRetry={retrySaveStartDraft}
                onDismiss={
                  dismissStartDraftSaveError &&
                  (() => {
                    dismissStartDraftSaveError();
                    editorRef.current?.focus({ preventScroll: true });
                  })
                }
                t={t}
              />
              <div
                ref={composerBoxRef}
                className={styles.composer}
                onDragOver={(event) => {
                  if (!dataTransferHasFiles(event.dataTransfer)) return;
                  event.preventDefault();
                  event.dataTransfer.dropEffect = busy ? "none" : "copy";
                }}
                onDrop={(event) => {
                  const dropped = filesFromDataTransfer(event.dataTransfer);
                  if (!dropped.length) return;
                  event.preventDefault();
                  addAttachments(dropped);
                }}
              >
                <AttachmentDraftStrip
                  drafts={markDirectFiles(attachments, directFiles)}
                  progress={uploadProgress ?? 0}
                  status={uploadProgress !== null ? "uploading" : uploadFailed ? "failed" : "idle"}
                  t={t}
                  onRemove={removeAttachment}
                  onPreviewAttachment={({ items, index }) => {
                    const item = items[index];
                    if (!item) return;
                    sidePanel.openTab({
                      id: `draft:${item.id}`,
                      kind: "file",
                      name: item.name,
                      sizeBytes: item.sizeBytes,
                      mediaType: item.mediaType,
                      draft: item,
                    });
                  }}
                />
                {resourcePicker.pickerProps ? (
                  <ConversationResourcePicker
                    key={`${resourceAgentID}:${resourcePicker.pickerProps.kind}`}
                    {...resourcePicker.pickerProps}
                    t={t}
                    className={styles.resourceSearch}
                  />
                ) : null}
                <div className={styles.draft} hidden={resourcePicker.active}>
                  <TaskPromptEditor
                    ref={editorRef}
                    autoFocus
                    leading={
                      resources.length
                        ? resources.map((resource) => (
                            <ResourceTag
                              key={resourceKey(resource)}
                              resource={resource}
                              removal={{
                                label: t("remove"),
                                disabled: busy,
                                onRemove: () =>
                                  setResources((current) =>
                                    current.filter((item) => resourceKey(item) !== resourceKey(resource)),
                                  ),
                              }}
                            />
                          ))
                        : null
                    }
                    mentionRanges={promptMentions.mentionRanges}
                    aria-label={t(peerRoom ? "inputPlaceholder" : "taskEntryPrompt")}
                    aria-describedby={composerHelpId}
                    placeholder={
                      resources.length || attachments.length || draft.length
                        ? ""
                        : t(
                            selectedCloud
                              ? "cloudChatPlaceholder"
                              : peerRoom
                                ? "inputPlaceholder"
                                : selectedTeam || recipient.kind === "squad"
                                  ? "iaStartPlaceholderTeam"
                                  : "iaStartComposerPlaceholder",
                          )
                    }
                    value={draft}
                    onChange={(event) => {
                      promptMentions.change(event.currentTarget);
                      syncSlash(event.currentTarget);
                      if (error) setError("");
                    }}
                    onSelect={(event) => {
                      promptMentions.sync(event.currentTarget);
                      syncSlash(event.currentTarget);
                    }}
                    onBlur={(event) => {
                      if (event.relatedTarget === mentionRetryRef.current && mentionRetryRef.current) return;
                      promptMentions.dismiss();
                      setSlashQuery(null);
                    }}
                    onCompositionStart={() => {
                      composing.current = true;
                      promptMentions.compositionStart();
                      setSlashQuery(null);
                    }}
                    onCompositionEnd={(event) => {
                      composing.current = false;
                      promptMentions.compositionEnd(event.currentTarget);
                      syncSlash(event.currentTarget);
                    }}
                    onPaste={(event) => {
                      const pasted = filesFromDataTransfer(event.clipboardData);
                      const text = event.clipboardData.getData("text/plain");
                      if (pasted.length) {
                        event.preventDefault();
                        addAttachments(pasted);
                      }
                      if (text && (!cloudTarget || pasted.length)) {
                        event.preventDefault();
                        promptMentions.pasteText(event.currentTarget, text);
                        syncSlash(event.currentTarget);
                      }
                    }}
                    disabled={busy || cloudRecipientUnavailable}
                    onKeyDown={(event) => {
                      if (composing.current || isComposerKeyboardEventComposing(event)) return;
                      if (event.key === "Tab" && !event.shiftKey && mentionRetryRef.current) {
                        event.preventDefault();
                        mentionRetryRef.current.focus();
                        return;
                      }
                      if (promptMentions.keyDown(event)) return;
                      if (event.key === "Backspace" && removePromptShortcut(event.currentTarget)) {
                        event.preventDefault();
                        return;
                      }
                      if (
                        handleSlashPickerNavigation({
                          event,
                          candidates: slashState.candidates,
                          activeIndex: slashIndex,
                          continuation: skills.continuation,
                          pickerOpen: slashState.active,
                          onIndexChange: setSlashIndex,
                          onApply: applySlashCandidate,
                          onDismiss: () => setSlashQuery(null),
                        })
                      )
                        return;
                      if (event.key === "Enter" && !event.shiftKey) {
                        event.preventDefault();
                        if (!cannotSend) void start();
                      }
                    }}
                  />
                </div>
                {promptMentions.scionOpen ||
                promptMentions.candidates.length ||
                promptMentions.directoryStatus ||
                slashState.active ? (
                  <PopoverRoot
                    open
                    onOpenChange={(open) => {
                      if (!open) {
                        promptMentions.dismiss();
                        setSlashQuery(null);
                      }
                    }}
                  >
                    <PopoverAnchor asChild>
                      <span className={styles.mentionAnchor} aria-hidden="true" />
                    </PopoverAnchor>
                    <PopoverContent
                      side="top"
                      align="start"
                      role="presentation"
                      className={`${styles.mentionPopover} ${
                        promptMentions.scionOpen || promptMentions.candidates.length || promptMentions.directoryStatus
                          ? ""
                          : styles.slashPopover
                      }`}
                      onOpenAutoFocus={(event) => event.preventDefault()}
                      onCloseAutoFocus={(event) => event.preventDefault()}
                      onInteractOutside={(event) => {
                        if (event.target === editorRef.current) event.preventDefault();
                      }}
                    >
                      {promptMentions.scionOpen ? (
                        <div
                          className={`${styles.mentions} ${styles.scionReferenceList}`}
                          role="listbox"
                          aria-label={t("scionReferencePickerLabel")}
                        >
                          {promptMentions.scionLoading ? (
                            <div className={styles.mentionStatus} role="status">
                              {t("loading")}
                            </div>
                          ) : null}
                          {promptMentions.scionError ? (
                            <div className={styles.mentionStatus} role="alert">
                              {t("scionReferenceUnavailable")}
                            </div>
                          ) : null}
                          {!promptMentions.scionLoading &&
                          !promptMentions.scionError &&
                          !promptMentions.scionCandidates.length ? (
                            <div className={styles.mentionStatus} role="status">
                              {t("scionReferenceEmpty")}
                            </div>
                          ) : null}
                          {promptMentions.scionCandidates.map((reference, index) => (
                            <button
                              key={`${reference.repository}:${reference.object_type}:${reference.object_id}:${reference.revision ?? ""}`}
                              type="button"
                              role="option"
                              aria-selected={index === promptMentions.scionIndex}
                              className={`${styles.scionReferenceOption} ${index === promptMentions.scionIndex ? styles.scionReferenceOptionActive : ""}`}
                              onMouseDown={(event) => event.preventDefault()}
                              onClick={() => promptMentions.chooseScion(reference)}
                            >
                              <span className={styles.scionReferenceTitle}>{reference.label}</span>
                              <span className={styles.scionReferenceRepository}>{reference.repository}</span>
                            </button>
                          ))}
                        </div>
                      ) : promptMentions.candidates.length || promptMentions.directoryStatus ? (
                        <>
                          {promptMentions.candidates.length ? (
                            <MentionPicker
                              groupPeopleAndFiles
                              showRole={false}
                              className={`${styles.mentions} ${styles.peopleAndFiles}`}
                              users={promptMentions.candidates}
                              activeIndex={promptMentions.activeIndex}
                              onSelect={promptMentions.choose}
                              t={t}
                            />
                          ) : null}
                          {promptMentions.directoryStatus ? (
                            <div className={styles.mentionStatus}>
                              <div role="status">
                                {promptMentions.directoryStatus.path ? (
                                  <div>{promptMentions.directoryStatus.path}/</div>
                                ) : null}
                                {t(promptMentions.directoryStatus.message)}
                              </div>
                              {promptMentions.directoryStatus.retry ? (
                                <Button
                                  ref={mentionRetryRef}
                                  size="sm"
                                  variant="tertiaryGray"
                                  onBlur={(event) => {
                                    if (event.relatedTarget !== editorRef.current) promptMentions.dismiss();
                                  }}
                                  onClick={() => {
                                    editorRef.current?.focus();
                                    promptMentions.directoryStatus?.retry?.();
                                  }}
                                >
                                  {t("retry")}
                                </Button>
                              ) : null}
                            </div>
                          ) : null}
                        </>
                      ) : (
                        <SlashPicker
                          className={styles.mentions}
                          candidates={slashState.candidates}
                          activeIndex={slashIndex}
                          continuation={skills.continuation}
                          loading={skills.loading}
                          onSelect={applySlashCandidate}
                          t={t}
                        />
                      )}
                    </PopoverContent>
                  </PopoverRoot>
                ) : null}
                {actionSuggestions.length ? (
                  <div className={styles.actionSuggestions} role="group" aria-label={t("suggestedActions")}>
                    <span>{t("suggestedActions")}</span>
                    {actionSuggestions.map((suggestion) => (
                      <Button
                        key={suggestion.name}
                        size="sm"
                        variant="secondaryColor"
                        className={styles.suggestionButton}
                        disabled={busy || suggestion.disabled}
                        onClick={() => insertSuggestedCommand(suggestion.name)}
                      >
                        / {slashCommandLabel(suggestion.name, t)}
                        {suggestion.disabled ? ` (${t("slashManagerOnly")})` : ""}
                      </Button>
                    ))}
                    <span>{t("taskEntryInsertSuggestedCommand")}</span>
                  </div>
                ) : null}
                <span id={composerHelpId} className="sr-only">
                  {t("composerTip")}
                </span>
                <div
                  ref={composerRowRef}
                  className={selectedCloud ? `${styles.actions} ${styles.cloudActions}` : styles.actions}
                >
                  {!scionChat && (
                    <>
                      <input
                        type="file"
                        multiple
                        ref={fileInput}
                        className="sr-only"
                        aria-label={t("addAttachment")}
                        disabled={busy || awaitingAgent || cloudRecipientUnavailable}
                        onChange={(event) => {
                          addAttachments(Array.from(event.currentTarget.files ?? []));
                          event.currentTarget.value = "";
                        }}
                      />
                      <ComposerAddMenu
                        resourcesDisabled={speechActive}
                        onOpenResourcePicker={resourcePicker.open}
                        disabled={busy || awaitingAgent || cloudRecipientUnavailable}
                        t={t}
                        buttonClassName={`composer-add-button ${styles.addButton}`}
                        onAddFiles={() => fileInput.current?.click()}
                      />
                    </>
                  )}
                  {!selectedCloud ? (
                    <>
                      <TaskConfigurationToolbar
                        repository={scionRepo}
                        openScionRequest={openScionRequest}
                        onRepositoryChange={changeRepository}
                        configuration={scion && !created.current ? scionConfiguration : configuration}
                        onChange={async (value) => {
                          if (targetRevision.current !== revision || inFlight.current) return;
                          if (created.current) await entry.patch(created.current.id, { configuration: value });
                          else requestID.current = createUUID();
                          if (value.workspace_dir !== configuration.workspace_dir) {
                            setError("");
                            const nextDraftKey = draftKeyForWorkspace(value.workspace_dir);
                            carryDraftTo(nextDraftKey);
                            promptMentions.reset();
                            resetFilePanel(cloudTarget, true);
                            setRemoved(null);
                            setAttachmentWarning("");
                            setUploadFailed(false);
                            setSlashQuery(null);
                          }
                          setConfiguration(value);
                          if (!created.current) rememberSelection(awaitingAgent ? target : selected, value);
                        }}
                        directoryLocked={Boolean(created.current)}
                        directoryMode={selectedAgent ? "agent" : "collaboration"}
                        agent={selectedAgent || manager}
                        showModel={Boolean(selectedAgent)}
                        showDirectory
                        showScion={Boolean(selectedAgent)}
                        personalDrive={personalDrive}
                        disabled={busy}
                      />
                    </>
                  ) : null}
                  {busy ? (
                    <span role="status" aria-live="polite">
                      {uploadProgress === null
                        ? t("sending")
                        : t("sendingWithProgress", { progress: Math.round(uploadProgress) })}
                    </span>
                  ) : null}
                  {draft || resources.length || attachments.length || removedAttachments.length ? (
                    <Tooltip content={t("clearDraft")}>
                      <Button
                        aria-label={t("clearDraft")}
                        disabled={busy}
                        iconOnly
                        size="sm"
                        variant="tertiaryGray"
                        onClick={clearDraft}
                      >
                        <Eraser aria-hidden="true" size={16} />
                      </Button>
                    </Tooltip>
                  ) : null}
                  {speechAgentID ? (
                    <ComposerSpeech
                      key={JSON.stringify([draftKey, speechAgentID])}
                      onActiveChange={setSpeechActive}
                      agentID={speechAgentID}
                      disabled={busy || awaitingAgent || resourcePicker.active}
                      onInsert={(text) => {
                        updateStartDraft(draftKey, (current) => ({
                          ...current,
                          content: {
                            ...current.content,
                            text: current.content.text.trim() ? `${current.content.text}\n${text}` : text,
                          },
                        }));
                        if (!target && selectedAgent) rememberSelection(selected, configuration);
                        editorRef.current?.focus();
                      }}
                      t={t}
                    />
                  ) : null}
                  <Tooltip content={sendLabel}>
                    <span>
                      <Button
                        className={`composer-send-button ${conversationSendButtonStyles["composer-send-button"]}`}
                        variant={uploadProgress !== null ? "danger" : "primary"}
                        iconOnly
                        size="sm"
                        aria-label={sendLabel}
                        disabled={uploadProgress === null && cannotSend}
                        onClick={() => (upload.current ? upload.current.abort() : void start())}
                      >
                        {uploadProgress !== null ? (
                          <Square aria-hidden="true" size={14} fill="currentColor" />
                        ) : (
                          <ArrowUp aria-hidden="true" size={17} strokeWidth={1.5} />
                        )}
                      </Button>
                    </span>
                  </Tooltip>
                </div>
              </div>
              {removedAttachments.length ? (
                <div className={styles.attachmentFeedback} role="status">
                  <span>
                    {removedAttachments.length === 1
                      ? t("attachmentRemoved", { name: removedAttachments[0].draft.name })
                      : t("attachmentsRemoved", { count: removedAttachments.length })}
                  </span>
                  <Button size="sm" variant="secondaryGray" disabled={busy} onClick={undoRemoveAttachments}>
                    <Undo2 aria-hidden="true" size={14} />
                    {t("undo")}
                  </Button>
                </div>
              ) : null}
              {attachmentWarning ? (
                <DismissibleInlineError messageKey={attachmentWarning} closeLabel={t("close")}>
                  <span role="alert">{attachmentWarning}</span>
                </DismissibleInlineError>
              ) : null}
            </div>
            {cloudRecipientUnavailable ? (
              <p role="status">{t(cloud.loading ? "loading" : "taskEntryMissingTarget")}</p>
            ) : cloudOffline ? (
              <p role="status">{t("cloudChatOffline")}</p>
            ) : null}
            {error ? (
              <p role="alert" className={styles.error}>
                {error}
                {created.current ? ` ${t("taskEntryRetryCreated")}` : ""}
                {created.current && !cannotSend ? (
                  <Button size="sm" variant="secondaryGray" onClick={() => void start()}>
                    <RotateCcw aria-hidden="true" size={14} />
                    {t("retrySend")}
                  </Button>
                ) : null}
              </p>
            ) : null}
            {!selectedCloud && (
              <div className={styles.emptyRoom}>
                {!isGroup && !scion && (
                  <Button
                    variant="secondaryGray"
                    size="sm"
                    disabled={busy || !!created.current}
                    onClick={(event) =>
                      setOpenScionRequest({
                        trigger: event.currentTarget,
                        revision: (openScionRequest?.revision ?? 0) + 1,
                      })
                    }
                  >
                    <img src="icons/csgscion.svg" width={16} height={16} alt="" />
                    {t("taskQuickScion")}
                  </Button>
                )}
                <Button
                  variant="secondaryGray"
                  size="sm"
                  disabled={busy || !manager || !!created.current}
                  onClick={() => setOpenSquadRequest((n) => n + 1)}
                >
                  <Users size={16} aria-hidden="true" />
                  {t("taskQuickTeam")}
                </Button>
                {isGroup && (
                  <Button
                    variant="secondaryGray"
                    size="sm"
                    disabled={busy || speechActive || !coordinator || requiresScion}
                    title={t(requiresScion ? "scionGroupRequired" : "taskEntryEmptyRoomHint")}
                    onClick={() => void start(true)}
                  >
                    {t("taskEntryEmptyRoom")}
                  </Button>
                )}
              </div>
            )}
          </div>
          {!examplesHidden && !cloudRecipientUnavailable && !modelMissing && (agents.length || selectedCloud) ? (
            <div className={styles.examples}>
              <span>{t("iaStartExamples")}</span>
              <div className={styles.chips}>
                {examples.map(({ key, icon: Icon }) => (
                  <button
                    key={key}
                    type="button"
                    disabled={busy}
                    className={styles.chip}
                    onClick={() => {
                      const prompt = t(`iaStartExample_${key}_prompt`);
                      promptMentions.clearFiles(true);
                      setDraft(prompt);
                      void start(false, prompt);
                    }}
                  >
                    <Icon size={15} />
                    <span className="min-w-0">{t(`iaStartExample_${key}_title`)}</span>
                  </button>
                ))}
              </div>
              <button
                type="button"
                className={styles.examplesClose}
                aria-label={t("iaStartExamplesHide")}
                onClick={() => {
                  setExamplesHidden(true);
                  try {
                    sessionStorage.setItem(TASK_EXAMPLES_HIDDEN_STORAGE_KEY, "true");
                  } catch {
                    /* Storage may be unavailable. */
                  }
                }}
              >
                <X size={16} />
              </button>
            </div>
          ) : null}
        </div>
      </div>
      <ChatSidePanel
        controller={sidePanel}
        fileScope={{
          workspaceAccess: access,
          roomID: "",
          direct: Boolean(selectedAgent),
          sharedWorkspace: Boolean(workspaceDir && !selectedAgent),
          workspaceDir,
          automaticWorkspace,
          userID: readySidebar.currentUserID,
          agents: workspaceAgentID ? [{ id: workspaceAgentID, name: workspaceAgent?.name || workspaceAgentID }] : [],
          defaultAgentID: workspaceAgentID,
        }}
        agents={agents}
        usersById={readySidebar.usersById}
        locale={readySidebar.locale}
        t={t}
        toolKinds={cloudTarget || scion ? ["browser"] : ["files", "browser"]}
        onPreview={(item) => {
          if (!item.reference) return;
          sidePanel.openTab({
            id: fileReferenceKey(item.reference),
            kind: "file",
            name: item.name,
            sizeBytes: item.sizeBytes,
            mediaType: item.mediaType,
            reference: item.reference,
            originTabID: "files",
          });
        }}
        onReference={(reference) => {
          if (
            pageRef.current?.querySelector(
              '[data-chat-side-panel]:is([data-layout="overlay"], [data-layout="maximized"])',
            )
          ) {
            sidePanel.patch({ open: false });
            requestAnimationFrame(() => editorRef.current?.focus({ preventScroll: true }));
          }
          promptMentions.referenceFile(reference);
        }}
        onCollapse={() => {
          sidePanel.patch({ open: false });
          requestAnimationFrame(() => panelTrigger.current?.focus());
        }}
      />
    </section>
  );
}
