import { createRef } from "react";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { createTranslator } from "@/shared/i18n";
import { ConversationComposer } from "./ConversationComposer";
import { ConversationWorkingActions, type ConversationWorkingParticipant } from "./types";

function defaultTranslate(key: string, params?: Record<string, unknown>) {
  if (key === "composerAddContent") return "添加内容";
  if (key === "composerAdd") return "添加";
  if (key === "addAttachment") return "添加附件";
  if (key === "connectorGitHub") return "GitHub";
  if (key === "connectorGitLab") return "GitLab";
  if (key === "connectorNotConnected") return "未连接";
  if (key === "connectorConnect") return "连接";
  if (key === "connectorEdit") return "编辑";
  if (key === "connectorDisconnect") return "断开";
  if (key === "connectorSave") return "保存";
  if (key === "connectorGitLabBaseURL") return "GitLab 地址";
  if (key === "connectorGitLabToken") return "Personal Access Token";
  if (key === "connectorGitLabSaveSuccess") return "GitLab 连接配置已保存。";
  if (key === "connectorGitLabSaveFailed") return "保存 GitLab 连接器失败。请检查地址和 Token。";
  if (key === "cancel") return "取消";
  if (key === "close") return "关闭";
  if (key === "connectorConnected") return "已连接";
  if (key === "conversationWorkingOpenActivity") return `查看 ${params?.name} 的活动记录`;
  if (key === "steerCurrentTurn") return "引导当前回合";
  return key;
}

function renderConversationComposer(overrideProps: Partial<React.ComponentProps<typeof ConversationComposer>> = {}) {
  const composer = (props: typeof overrideProps) => (
    <ConversationComposer
      authBusyProvider=""
      authStatuses={{}}
      composerDisabled={false}
      composerError=""
      draftSegments={[]}
      draftText=""
      editorRef={createRef<HTMLDivElement>()}
      managerProvider=""
      mentionCandidates={[]}
      mentionIndex={0}
      mentionableUsersByName={new Map()}
      slashCandidates={[]}
      slashIndex={0}
      slashPickerLoading={false}
      slashPickerOpen={false}
      t={defaultTranslate}
      onAddAttachments={vi.fn()}
      onApplyMention={vi.fn()}
      onApplySlashCandidate={vi.fn()}
      onComposerCompositionEnd={vi.fn()}
      onComposerCompositionStart={vi.fn()}
      onComposerKeyDown={vi.fn()}
      onProviderLogin={vi.fn()}
      onSendMessage={vi.fn()}
      onSyncComposer={vi.fn()}
      {...overrideProps}
      {...props}
    />
  );
  const view = render(composer({}));
  return { ...view, rerenderComposer: (props: typeof overrideProps) => view.rerender(composer(props)) };
}

describe("ConversationComposer working activity", () => {
  it.each(["zh", "en"])("shows workspace-specific composer shortcuts (%s)", (locale) => {
    const t = createTranslator(locale);
    const { rerenderComposer } = renderConversationComposer({ t });
    expect(screen.getByRole("textbox")).toHaveAccessibleName(t("inputPlaceholder"));
    rerenderComposer({
      fileScope: { roomID: "room", userID: "admin", agents: [], defaultAgentID: "", scionRepository: "acme/demo" },
    });
    expect(screen.getByRole("textbox")).toHaveAccessibleName(t("scionInputPlaceholder"));
    expect(screen.getByText(t("scionInputPlaceholder"))).toHaveTextContent(/\/.*@.*#/);
    rerenderComposer({ textOnly: true });
    expect(screen.getByRole("textbox")).toHaveAccessibleName(t("cloudChatPlaceholder"));
  });

  it("shows a person's name and role in the room picker without exposing the routing ID", () => {
    const person = { id: "user-bgsd5a", name: "bgsd5a", display_name: "产品经理 1.0", role: "worker" };
    renderConversationComposer({
      mentionCandidates: [person],
      fileScope: { roomID: "room", userID: "user-admin", agents: [], defaultAgentID: "", scionRepository: "acme/demo" },
      t: (key: string) => (key === "roles.worker" ? "执行智能体" : key),
    });
    const option = screen.getByRole("option", { name: /@产品经理 1.0/ });
    expect(screen.getByRole("listbox").parentElement).toContainElement(screen.getByRole("textbox"));
    expect(option).toHaveTextContent("执行智能体");
    expect(option).not.toHaveTextContent(person.id);
  });

  it("shows a search status for the current repository instead of an empty result", () => {
    const t = createTranslator("zh");
    renderConversationComposer({
      t,
      scionReferenceOpen: true,
      scionReferenceRepository: "acme/demo",
      scionReferenceLoading: true,
    });
    expect(screen.getByRole("listbox")).toHaveAttribute("aria-busy", "true");
    expect(screen.getByRole("status")).toHaveTextContent(t("scionReferenceSearching"));
    expect(screen.queryByText(t("scionReferenceEmpty"))).toBeNull();
    expect(screen.queryByText(t("loading"))).toBeNull();
  });

  it("shows Scion reference results and applies the selected object", async () => {
    const user = userEvent.setup();
    const onApplyScionReference = vi.fn();
    const reference = {
      repository: "demo/project",
      object_type: "review" as const,
      object_id: "32",
      revision: "2",
      state: "landed",
      label: "review · #32 · 2 · release · landed",
      url: "https://scion.opencsg.com/demo/project/reviews/32?revision=2",
    };
    const { rerenderComposer } = renderConversationComposer({
      scionReferenceOpen: true,
      scionReferences: [reference],
      onApplyScionReference,
      t: createTranslator("zh"),
    });
    expect(screen.getByRole("listbox").parentElement).toContainElement(screen.getByRole("textbox"));
    const results = screen.getByRole("option").parentElement;
    expect(screen.getByRole("listbox")).toContainElement(screen.getByText("demo/project"));
    expect(results).not.toContainElement(screen.getByText("demo/project"));
    rerenderComposer({ scionReferenceLoading: true });
    expect(screen.getByRole("option")).toBeDisabled();
    expect(screen.queryByText("正在搜索…")).toBeNull();
    await user.click(screen.getByRole("option"));
    expect(onApplyScionReference).not.toHaveBeenCalled();
    rerenderComposer({ scionReferenceLoading: false });
    await user.click(screen.getByRole("option", { name: /release 评审 · #32 · v2 · 已合入/ }));
    expect(onApplyScionReference).toHaveBeenCalledWith(reference);
    expect(screen.getByRole("option", { name: /release 评审 · #32/ })).not.toHaveTextContent("demo/project");
  });

  it("offers repository switching after a repository is selected", async () => {
    const user = userEvent.setup();
    const onSwitchScionReferenceRepository = vi.fn();
    renderConversationComposer({
      scionReferenceOpen: true,
      scionReferenceRepository: "acme/demo",
      scionReferences: [],
      onSwitchScionReferenceRepository,
    });
    expect(screen.getByText("acme/demo")).toBeVisible();
    await user.click(screen.getByRole("button", { name: "scionReferenceSwitchRepository" }));
    expect(onSwitchScionReferenceRepository).toHaveBeenCalledOnce();
  });

  it("shows composer errors in the standard dismissible error style", async () => {
    const user = userEvent.setup();
    const { container } = renderConversationComposer({ composerError: "Failed to fetch" });

    expect(screen.getByRole("alert")).toHaveTextContent("Failed to fetch");
    expect(container.querySelector(".composer-error")).toHaveClass("form-error");

    await user.click(screen.getByRole("button", { name: "关闭" }));
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("offers mid-turn guidance only when the shared selector resolved a target", async () => {
    const user = userEvent.setup();
    const onSteerMessage = vi.fn();
    const worker: ConversationWorkingParticipant = {
      id: "u-worker",
      name: "worker",
      participantID: "pt-worker",
    };
    const { rerenderComposer } = renderConversationComposer({
      draftText: "先修失败的测试",
      workingParticipants: [worker],
      steerTarget: worker,
      onSteerMessage,
    });
    await user.click(screen.getByRole("button", { name: "引导当前回合" }));
    expect(onSteerMessage).toHaveBeenCalledTimes(1);

    // Candidate filtering lives in models/steerTarget; the composer only
    // reflects whether a target exists.
    rerenderComposer({ draftText: "先修失败的测试", workingParticipants: [worker], steerTarget: undefined });
    expect(screen.queryByRole("button", { name: "引导当前回合" })).not.toBeInTheDocument();

    rerenderComposer({
      draftText: "先修失败的测试",
      workingParticipants: [worker],
      steerTarget: worker,
      onSteerMessage,
    });
    expect(screen.getByRole("button", { name: "引导当前回合" })).toBeInTheDocument();
  });

  it("shows the latest activity instead of a generic working label and opens that activity", async () => {
    const user = userEvent.setup();
    const participant: ConversationWorkingParticipant = {
      activity: {
        action: ConversationWorkingActions.replying,
        entryID: "manager:message-7",
        summary: "正在检查可用的 agent",
      },
      id: "u-manager",
      name: "manager",
    };
    const toolParticipant: ConversationWorkingParticipant = {
      activity: {
        action: ConversationWorkingActions.running,
        entryID: "dev:tool-8",
        summary: "csgclaw-cli participant list --channel csgclaw",
        toolName: "exec_command",
      },
      id: "u-dev",
      name: "dev",
    };
    const onWorkingAction = vi.fn();

    const { container } = render(
      <ConversationComposer
        authBusyProvider=""
        authStatuses={{}}
        composerDisabled={false}
        composerError=""
        draftSegments={[]}
        draftText=""
        editorRef={createRef<HTMLDivElement>()}
        managerProvider=""
        mentionCandidates={[]}
        mentionIndex={0}
        mentionableUsersByName={new Map()}
        slashCandidates={[]}
        slashIndex={0}
        slashPickerLoading={false}
        slashPickerOpen={false}
        t={(key, params) => {
          if (key === "conversationWorkingReplying") return "正在回复";
          if (key === "conversationWorkingRunning") return "正在运行";
          if (key === "conversationWorkingOpenActivity") return `查看 ${params?.name} 的活动记录`;
          return key;
        }}
        workingParticipants={[participant, toolParticipant]}
        onApplyMention={vi.fn()}
        onApplySlashCandidate={vi.fn()}
        onComposerCompositionEnd={vi.fn()}
        onComposerCompositionStart={vi.fn()}
        onComposerKeyDown={vi.fn()}
        onProviderLogin={vi.fn()}
        onSendMessage={vi.fn()}
        onSyncComposer={vi.fn()}
        onWorkingAction={onWorkingAction}
      />,
    );

    const activity = screen.getByRole("button", { name: "查看 manager 的活动记录" });
    expect(activity).toHaveTextContent("manager");
    expect(activity).toHaveTextContent("正在回复");
    expect(activity).toHaveTextContent("正在检查可用的 agent");
    expect(screen.getByText("exec_command")).toBeInTheDocument();
    expect(screen.getByText("csgclaw-cli participant list --channel csgclaw")).toBeInTheDocument();
    expect(screen.queryByText("正在运行")).not.toBeInTheDocument();
    expect(screen.queryByText("manager 正在工作")).not.toBeInTheDocument();
    expect(container.querySelector(".composer > .composer-working")).toBeInTheDocument();
    expect(container.querySelector(".composer-box .composer-working")).not.toBeInTheDocument();

    await user.click(activity);
    expect(onWorkingAction).toHaveBeenCalledWith(participant);
  });

  it("shows only the latest thinking line inline and stops the exact lease", async () => {
    const user = userEvent.setup();
    const participant: ConversationWorkingParticipant = {
      canStop: true,
      id: "user-worker",
      leaseID: "lease-2",
      name: "worker",
      participantID: "pt-worker",
      requestID: "message-2",
      roomID: "room-1",
      thinkingText: "<b>checking</b>\nnext",
      thinkingTruncated: true,
    };
    const emptyReasoning: ConversationWorkingParticipant = {
      id: "user-preparing",
      name: "preparing-worker",
      thinkingText: "",
      workStage: "thinking",
    };
    const onStop = vi.fn();

    const { container } = render(
      <ConversationComposer
        authBusyProvider=""
        authStatuses={{}}
        composerDisabled={false}
        composerError=""
        draftSegments={[]}
        draftText=""
        editorRef={createRef<HTMLDivElement>()}
        managerProvider=""
        mentionCandidates={[]}
        mentionIndex={0}
        mentionableUsersByName={new Map()}
        slashCandidates={[]}
        slashIndex={0}
        slashPickerLoading={false}
        slashPickerOpen={false}
        t={(key, params) => {
          if (key === "conversationWorkingStop") return "停止";
          if (key === "conversationWorkingStopAria") return `停止 ${params?.name} 的当前请求`;
          if (key === "conversationWorkingThinking") return "正在思考";
          if (key === "conversationWorkingPreparingReply") return "正在准备回复";
          return key;
        }}
        workingParticipants={[participant, emptyReasoning]}
        onApplyMention={vi.fn()}
        onApplySlashCandidate={vi.fn()}
        onComposerCompositionEnd={vi.fn()}
        onComposerCompositionStart={vi.fn()}
        onComposerKeyDown={vi.fn()}
        onProviderLogin={vi.fn()}
        onSendMessage={vi.fn()}
        onStopWorkingTurn={onStop}
        onSyncComposer={vi.fn()}
      />,
    );

    const thinkingLatest = screen.getByText("next");
    const stopButton = screen.getByRole("button", { name: "停止 worker 的当前请求" });
    expect(thinkingLatest).toHaveClass("composer-thinking-latest");
    expect(stopButton.nextElementSibling).toBe(thinkingLatest);
    expect(stopButton).not.toHaveTextContent(/\S/);
    expect(stopButton.querySelector(".composer-working-stop-icon")).toBeInTheDocument();
    expect(screen.queryByText(/<b>checking<\/b>/)).not.toBeInTheDocument();
    expect(screen.getByText("正在准备回复")).toBeInTheDocument();
    expect(container.querySelectorAll(".composer-thinking-latest")).toHaveLength(1);
    await user.hover(stopButton);
    expect(await screen.findByRole("tooltip")).toHaveTextContent("停止");
    await user.click(stopButton);
    expect(onStop).toHaveBeenCalledWith(participant);
  });
});

describe("ConversationComposer attachment menu", () => {
  it("does not expose the retired connector actions", async () => {
    const user = userEvent.setup();
    renderConversationComposer();
    await user.click(screen.getByRole("button", { name: "添加内容" }));
    expect(screen.queryByText("GitHub")).not.toBeInTheDocument();
    expect(screen.queryByText("GitLab")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "连接" })).not.toBeInTheDocument();
  });
});

it("uses the send slot for stopping a single turn only while the composer is empty", async () => {
  const user = userEvent.setup();
  const participant = { id: "worker", name: "Worker", canStop: true, leaseID: "lease-2" };
  const onStopWorkingTurn = vi.fn();
  const onSendMessage = vi.fn();
  const { rerenderComposer } = renderConversationComposer({
    stoppableParticipant: participant,
    onStopWorkingTurn,
    onSendMessage,
  });

  await user.click(screen.getByRole("button", { name: "conversationWorkingStopAria" }));
  expect(onStopWorkingTurn).toHaveBeenCalledWith(participant);
  rerenderComposer({ stoppableParticipant: { ...participant, stopping: true } });
  expect(screen.getByRole("button", { name: "conversationWorkingStopAria" })).toBeDisabled();

  rerenderComposer({ draftText: "Follow up", draftSegments: [{ type: "text", text: "Follow up" }] });
  expect(screen.queryByRole("button", { name: "conversationWorkingStopAria" })).not.toBeInTheDocument();
  await user.click(screen.getByRole("button", { name: "send" }));
  expect(onSendMessage).toHaveBeenCalledOnce();

  rerenderComposer({});
  expect(screen.getByRole("button", { name: "conversationWorkingStopAria" })).toBeEnabled();
  rerenderComposer({ stoppableParticipant: undefined });
  expect(screen.getByRole("button", { name: "send" })).toBeDisabled();
});
