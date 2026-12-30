import { ScionContext } from "@/components/business/ScionContext";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { createTranslator } from "@/shared/i18n";
import { RoomMembersPanel, type RoomMembersPanelProps } from "./RoomMembersPanel";

const worker = { id: "worker", name: "Worker", avatar: "avatar/3D-2.png" };
const source = { id: "source", name: "GitLab", participants: [{ id: "p-source", type: "notification" }] };

function props(overrides: Partial<RoomMembersPanelProps> = {}): RoomMembersPanelProps {
  return {
    candidates: [worker, source],
    currentUserID: "admin",
    inviteUserIDs: [],
    members: [{ id: "admin", name: "Admin" }],
    onClose: vi.fn(),
    onInvite: vi.fn(),
    onInviteUserIDsChange: vi.fn(),
    onRemoveMember: vi.fn(),
    onExternalMembershipChange: vi.fn(),
    onManageExternalMessages: vi.fn(),
    t: (key) => key,
    ...overrides,
  };
}

describe("RoomMembersPanel", () => {
  it("uses a single searchable list for local and Scion agents and preserves the cloud label after joining", async () => {
    const user = userEvent.setup();
    const cloud = {
      id: "user-scion-dev",
      name: "Dev",
      avatar: "avatar/3D-2.png",
      role: "cloud",
      scion: { agentID: "dev", creator: "alice", owned: true, access: "scionNoRepositoryAccess" },
    };
    const candidates = [...Array.from({ length: 6 }, (_, i) => ({ id: "local" + i, name: "Local" + i })), cloud];
    const t = createTranslator("zh");
    const onPreviewUser = vi.fn();
    const { rerender } = render(<RoomMembersPanel {...props({ candidates, t, onPreviewUser })} />);
    await user.type(screen.getByRole("searchbox"), "alice scion");
    expect(screen.getByText("1/7")).toBeVisible();
    expect(screen.getByRole("checkbox", { name: "Dev · 云端" })).toBeVisible();
    expect(screen.getByText("我发布的 · CSGScion")).toBeVisible();
    await user.click(screen.getByRole("button", { name: "清空搜索" }));
    expect(screen.getByText("7/7")).toBeVisible();
    rerender(
      <RoomMembersPanel {...props({ members: [cloud], candidates: candidates.slice(0, 6), t, onPreviewUser })} />,
    );
    const avatar = screen.getByRole("button", { name: `${t("scionRemoteProfile")} Dev` });
    await user.click(avatar);
    expect(onPreviewUser).toHaveBeenCalledWith(cloud, avatar);
    expect(screen.getByText("云端")).toBeVisible();
    expect(screen.getByText("暂无 Scion 仓库权限")).toBeVisible();
    expect(screen.getByText("我发布的 · CSGScion")).toBeVisible();
    expect(screen.queryByRole("checkbox", { name: "Dev · 云端" })).toBeNull();
  });

  it("displays member and invitee display names while removing by the original user ID", async () => {
    const user = userEvent.setup();
    const onRemoveMember = vi.fn();
    render(
      <RoomMembersPanel
        {...props({
          members: [{ id: "user-manager", name: "manager", display_name: "小管家" }],
          candidates: [{ ...worker, display_name: "Reviewer" }],
          onRemoveMember,
        })}
      />,
    );

    expect(screen.getByText("小管家")).toBeVisible();
    expect(screen.getByText("user-manager")).toBeVisible();
    expect(screen.getByRole("checkbox", { name: "Reviewer" })).toBeVisible();
    await user.click(screen.getByRole("button", { name: "memberActions" }));
    await user.click(screen.getByRole("menuitem", { name: "removeMemberTitle" }));
    expect(onRemoveMember).toHaveBeenCalledWith("user-manager");
  });

  it("selects regular candidates without adding external sources to the invitation", async () => {
    const user = userEvent.setup();
    function Harness() {
      const [selected, setSelected] = useState<string[]>([]);
      return <RoomMembersPanel {...props({ inviteUserIDs: selected, onInviteUserIDsChange: setSelected })} />;
    }
    render(<Harness />);
    const regular = screen.getByRole("region", { name: "addMembers" });
    expect(within(regular).queryByText("GitLab")).not.toBeInTheDocument();
    await user.click(screen.getByRole("checkbox", { name: "allMembers" }));
    expect(screen.getByRole("checkbox", { name: "Worker" })).toBeChecked();
    expect(screen.getByRole("switch", { name: "GitLab · externalMessagesDisconnected" })).not.toBeChecked();
    expect(screen.getByRole("button", { name: "inviteSelectedMembers" })).toBeEnabled();
    expect(document.querySelector(".agent-avatar-image")).toHaveAttribute("src", worker.avatar);
  });

  it("updates source membership immediately and opens its existing settings", async () => {
    const user = userEvent.setup();
    const panelProps = props();
    const { rerender } = render(<RoomMembersPanel {...panelProps} />);
    await user.click(screen.getByRole("switch", { name: "GitLab · externalMessagesDisconnected" }));
    expect(panelProps.onExternalMembershipChange).toHaveBeenCalledWith("source", true);
    expect(panelProps.onInvite).not.toHaveBeenCalled();
    rerender(<RoomMembersPanel {...panelProps} candidates={[worker]} members={[source]} />);
    await user.click(screen.getByRole("switch", { name: "GitLab · externalMessagesConnected" }));
    expect(panelProps.onExternalMembershipChange).toHaveBeenCalledWith("source", false);
    await user.click(screen.getByRole("button", { name: "externalMessagesManage" }));
    expect(panelProps.onManageExternalMessages).toHaveBeenCalledOnce();
  });

  it("keeps mutations unavailable while a request is pending and displays failures", () => {
    render(<RoomMembersPanel {...props({ memberActionBusyID: "source", memberActionError: "Request failed" })} />);
    expect(screen.getByRole("switch")).toBeDisabled();
    expect(screen.getByRole("checkbox", { name: "Worker" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "inviteSelectedMembers" })).toBeDisabled();
    expect(screen.getByRole("alert")).toHaveTextContent("Request failed");
    expect(screen.queryByRole("button", { name: "memberActions" })).not.toBeInTheDocument();
  });

  it("makes the covered chat unavailable while preserving settings dialog Escape handling", async () => {
    const user = userEvent.setup();
    const panelProps = props();
    const { container, unmount } = render(
      <div>
        <button type="button" data-testid="chat-action">
          Chat action
        </button>
        <RoomMembersPanel {...panelProps} />
      </div>,
    );
    const chatAction = screen.getByTestId("chat-action");
    expect(chatAction.inert).toBe(true);
    const settingsDialog = document.createElement("div");
    settingsDialog.setAttribute("role", "dialog");
    document.body.append(settingsDialog);
    await user.keyboard("{Escape}");
    expect(panelProps.onClose).not.toHaveBeenCalled();
    settingsDialog.remove();
    await user.keyboard("{Escape}");
    expect(panelProps.onClose).toHaveBeenCalledOnce();
    expect(container.querySelector("aside")).toHaveAttribute("data-overlay", "true");
    unmount();
    expect(chatAction.inert).toBe(false);
  });
});

it("confirms the appointment before moving the leader badge", async () => {
  const user = userEvent.setup();
  const onChange = vi.fn().mockRejectedValueOnce(new Error("Update failed")).mockResolvedValue(undefined);
  const dev = { id: "dev", name: "Developer", role: "worker" };
  const qa = { id: "qa", name: "QA", role: "worker" };
  const t = createTranslator("zh");
  function Harness() {
    const [id, setLeader] = useState("dev");
    return (
      <RoomMembersPanel
        {...props({
          members: [dev, qa],
          t,
          coordinator: {
            id,
            onChange: async (next) => {
              await onChange(next);
              setLeader(next);
            },
          },
        })}
      />
    );
  }
  render(<Harness />);
  const badge = () => screen.getByText(t("scionLeader"), { exact: true });
  expect(badge().parentElement?.parentElement).toHaveTextContent("Developer");
  expect(screen.getByText(/先在 Scion 议题评论里记录交付结果，再回到原任务话题 @ 下一位接手人/)).toBeVisible();
  const appoint = async () => {
    await user.click(screen.getByRole("button", { name: t("memberActions", { name: "QA" }) }));
    const menu = within(screen.getByRole("menu"));
    expect(menu.getByRole("menuitem", { name: t("removeMemberTitle") })).toBeVisible();
    await user.click(menu.getByRole("menuitem", { name: t("scionMakeLeader") }));
    return within(screen.getByRole("dialog", { name: t("scionLeaderConfirmTitle", { name: "QA" }) }));
  };
  let dialog = await appoint();
  expect(onChange).not.toHaveBeenCalled();
  await user.click(dialog.getByRole("button", { name: t("cancel") }));
  expect(onChange).not.toHaveBeenCalled();
  expect(badge().parentElement?.parentElement).toHaveTextContent("Developer");
  dialog = await appoint();
  await user.click(dialog.getByRole("button", { name: t("scionMakeLeader") }));
  expect(onChange).toHaveBeenCalledWith("qa");
  expect(dialog.getByRole("alert")).toHaveTextContent(t("scionLeaderSaveFailed"));
  expect(badge().parentElement?.parentElement).toHaveTextContent("Developer");
  await user.click(dialog.getByRole("button", { name: t("scionMakeLeader") }));
  expect(onChange).toHaveBeenCalledTimes(2);
  expect(badge().parentElement?.parentElement).toHaveTextContent("QA");
  expect(screen.queryByRole("button", { name: t("memberActions", { name: "QA" }) })).not.toBeInTheDocument();
});

it("edits the current leader's room instructions and restores the server default", async () => {
  const user = userEvent.setup();
  const onSave = vi.fn();
  const t = createTranslator("zh");
  const defaultValue = "在议题里直接 @ 接手人。";
  function Harness() {
    const [value, setValue] = useState("");
    return (
      <RoomMembersPanel
        {...props({
          members: [{ id: "dev", name: "Developer", role: "worker" }, worker],
          t,
          coordinator: {
            id: "dev",
            instructions: {
              defaultValue,
              value,
              onSave: async (next) => {
                await onSave(next);
                setValue(next);
              },
            },
          },
        })}
      />
    );
  }
  render(<Harness />);
  expect(screen.queryByRole("textbox")).not.toBeInTheDocument();
  const trigger = screen.getByRole("button", { name: t("memberActions", { name: "Developer" }) });
  await user.click(trigger);
  await user.click(screen.getByRole("menuitem", { name: t("scionLeaderInstructions") }));
  const dialog = screen.getByRole("dialog", { name: t("scionLeaderInstructions") });
  const editor = within(dialog).getByRole("textbox", { name: t("scionLeaderInstructions") });
  expect(editor).toHaveValue(defaultValue);
  await user.clear(editor);
  await user.type(editor, "汇报通过验收的议题。");
  const save = within(dialog).getByRole("button", { name: t("save") });
  await user.click(save);
  expect(onSave).toHaveBeenCalledWith("汇报通过验收的议题。");
  expect(await within(dialog).findByRole("status")).toHaveTextContent(t("scionLeaderInstructionsSaved"));
  await user.click(within(dialog).getByRole("button", { name: t("scionLeaderInstructionsReset") }));
  expect(editor).toHaveValue(defaultValue);
  expect(onSave).toHaveBeenCalledTimes(1);
  await user.click(save);
  expect(onSave).toHaveBeenLastCalledWith("");
  await user.keyboard("{Escape}");
  expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  expect(trigger).toHaveFocus();
});

it("keeps room settings useful without invite candidates or edit permission", async () => {
  const user = userEvent.setup();
  const options = props({
    candidates: [],
    collaborationGuide: { value: "" },
    coordinator: { id: "worker" },
    members: [
      { id: "admin", name: "Admin" },
      { ...worker, role: "agent" },
    ],
  });
  render(
    <ScionContext.Provider
      value={{ cite: vi.fn(), selected: () => false, receipt: () => null, binary: () => undefined }}
    >
      <RoomMembersPanel {...options} />
    </ScionContext.Provider>,
  );
  expect(screen.getByText("scionLeader")).toBeVisible();
  expect(screen.getByText("externalMessagesEmpty")).toBeVisible();
  expect(screen.queryByText("inviteSelectedMembers")).toBeNull();
  expect(screen.queryByText("addMembers")).toBeNull();
  await user.click(screen.getByRole("radio", { name: "teamGuideTab" }));
  expect(screen.getByText("scionGuideReadOnly")).toBeVisible();
  expect(screen.getByText("scionGuideEmpty")).toBeVisible();
  expect(screen.queryByRole("textbox")).toBeNull();
});

it("keeps selections after an invite failure and clears them when the dialog closes", async () => {
  const user = userEvent.setup();
  function Harness() {
    const [selected, setSelected] = useState<string[]>([]);
    const [error, setError] = useState("");
    const options = props({
      candidates: [worker, { id: "qa", name: "QA" }],
      inviteUserIDs: selected,
      onInviteUserIDsChange: setSelected,
      onInvite: () => setError("Please retry"),
      submitError: error,
      collaborationGuide: { value: "" },
    });
    return (
      <ScionContext.Provider
        value={{ cite: vi.fn(), selected: () => false, receipt: () => null, binary: () => undefined }}
      >
        <RoomMembersPanel {...options} />
      </ScionContext.Provider>
    );
  }
  render(<Harness />);
  const trigger = screen.getByRole("button", { name: "addMembers" });
  await user.click(trigger);
  const dialog = within(screen.getByRole("dialog"));
  await user.type(dialog.getByRole("searchbox"), "Worker");
  const workerOption = dialog.getByRole("checkbox", { name: "Worker" });
  await user.click(workerOption);
  await user.click(dialog.getByRole("button", { name: "roomInviteAction" }));
  expect(dialog.getByRole("alert")).toHaveTextContent("Please retry");
  expect(workerOption).toBeChecked();
  await user.keyboard("{Escape}");
  expect(dialog.getByRole("searchbox")).toHaveValue("");
  await user.keyboard("{Escape}");
  expect(screen.queryByRole("dialog")).toBeNull();
  await user.click(trigger);
  expect(screen.getByRole("checkbox", { name: "Worker" })).not.toBeChecked();
  expect(screen.queryByRole("alert")).toBeNull();
});
