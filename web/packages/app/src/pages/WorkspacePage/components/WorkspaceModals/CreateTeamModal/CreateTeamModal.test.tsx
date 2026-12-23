import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { CreateTeamModal } from "./CreateTeamModal";
import styles from "./CreateTeamModal.module.css";
import type { TranslateFn } from "@/models/conversations";

const t: TranslateFn = (key) => key;

describe("CreateTeamModal", () => {
  it("forwards the optional team description", () => {
    const onTeamDescriptionChange = vi.fn();
    render(
      <CreateTeamModal
        candidates={[]}
        onClose={() => {}}
        onCreate={async () => {}}
        onTeamMemberIDsChange={() => {}}
        onTeamTitleChange={() => {}}
        onTeamDescriptionChange={onTeamDescriptionChange}
        submitError=""
        t={t}
        teamActionBusy={false}
        teamMemberIDs={[]}
        teamDescription=""
        teamTitle=""
      />,
    );
    fireEvent.change(screen.getByPlaceholderText("teamDescriptionPlaceholder"), { target: { value: "发布团队" } });
    expect(onTeamDescriptionChange).toHaveBeenCalledWith("发布团队");
  });

  it("forwards Windows and IME-compatible team name change events", () => {
    const onTeamTitleChange = vi.fn();
    const onTeamDescriptionChange = vi.fn();
    render(
      <CreateTeamModal
        candidates={[]}
        onClose={() => {}}
        onCreate={async () => {}}
        onTeamMemberIDsChange={() => {}}
        onTeamTitleChange={onTeamTitleChange}
        submitError=""
        t={t}
        teamActionBusy={false}
        teamMemberIDs={[]}
        teamDescription=""
        onTeamDescriptionChange={onTeamDescriptionChange}
        teamTitle=""
      />,
    );

    fireEvent.change(screen.getByPlaceholderText("teamNamePlaceholder"), {
      target: { value: "Windows 测试团队" },
    });

    expect(onTeamTitleChange).toHaveBeenCalledWith("Windows 测试团队");
    fireEvent.change(screen.getByRole("textbox", { name: "teamDescriptionLabel" }), { target: { value: "回归测试" } });
    expect(onTeamDescriptionChange).toHaveBeenCalledWith("回归测试");
  });

  it("uses a named modal, focuses the name, traps keyboard focus and closes with Escape", async () => {
    const user = userEvent.setup();
    const onClose = vi.fn();
    render(
      <CreateTeamModal
        candidates={[{ id: "worker", name: "Worker", role: "worker" }]}
        teamDescription=""
        onTeamDescriptionChange={vi.fn()}
        teamTitle="Team"
        onTeamTitleChange={vi.fn()}
        teamMemberIDs={["worker"]}
        onTeamMemberIDsChange={vi.fn()}
        submitError=""
        teamActionBusy={false}
        onClose={onClose}
        onCreate={vi.fn()}
        t={t}
      />,
    );
    const dialog = screen.getByRole("dialog", { name: "teamCreate" });
    expect(dialog).toHaveAttribute("aria-modal", "true");
    await waitFor(() => expect(screen.getByRole("textbox", { name: "teamNameLabel" })).toHaveFocus());
    within(dialog).getByRole("button", { name: "teamCreate" }).focus();
    await user.tab();
    expect(within(dialog).getByRole("button", { name: "close" })).toHaveFocus();
    await user.tab();
    expect(screen.getByRole("textbox", { name: "teamNameLabel" })).toHaveFocus();
    await user.keyboard("{Escape}");
    expect(onClose).toHaveBeenCalledOnce();
  });

  it("uses the shared scrollable dialog shell for the team form", () => {
    render(
      <CreateTeamModal
        candidates={[{ id: "worker", name: "Worker", role: "worker" }]}
        teamDescription=""
        onTeamDescriptionChange={vi.fn()}
        teamTitle="Team"
        onTeamTitleChange={vi.fn()}
        teamMemberIDs={["worker"]}
        onTeamMemberIDsChange={vi.fn()}
        submitError=""
        teamActionBusy={false}
        onClose={vi.fn()}
        onCreate={vi.fn()}
        t={t}
      />,
    );

    const dialog = screen.getByRole("dialog", { name: "teamCreate" });
    const body = dialog.querySelector(".csg-dialog-body");
    expect(dialog).toHaveAttribute("data-scroll-body");
    expect(body).toHaveClass(styles.body, styles.compact);
    expect(body).not.toHaveClass(styles.withError);
  });

  it("renders submit errors inside the shared scroll body", () => {
    const props = {
      candidates: [{ id: "worker", name: "Worker", role: "worker" }],
      teamDescription: "",
      onTeamDescriptionChange: vi.fn(),
      teamTitle: "Team",
      onTeamTitleChange: vi.fn(),
      teamMemberIDs: ["worker"],
      onTeamMemberIDsChange: vi.fn(),
      submitError: "",
      teamActionBusy: false,
      onClose: vi.fn(),
      onCreate: vi.fn(),
      t,
    };
    const { rerender } = render(<CreateTeamModal {...props} />);

    const dialog = screen.getByRole("dialog", { name: "teamCreate" });
    const body = dialog.querySelector(".csg-dialog-body");
    expect(dialog).toHaveAttribute("data-scroll-body");
    expect(body).not.toHaveClass(styles.withError);

    const scrollIntoView = vi.spyOn(HTMLElement.prototype, "scrollIntoView").mockImplementation(() => undefined);
    rerender(<CreateTeamModal {...props} submitError="Could not save team" />);

    const alert = within(dialog).getByRole("alert");
    expect(body).toHaveClass(styles.body, styles.withError);
    expect(alert).toHaveTextContent("Could not save team");
    expect(alert.closest(".csg-dialog-body")).toBe(body);
    expect(scrollIntoView).toHaveBeenCalledWith({ block: "nearest" });
    scrollIntoView.mockRestore();
  });

  it("keeps a pending team save open and prevents changes", async () => {
    const user = userEvent.setup();
    const onClose = vi.fn();
    render(
      <CreateTeamModal
        candidates={[{ id: "worker", name: "Worker", role: "worker" }]}
        teamDescription=""
        onTeamDescriptionChange={vi.fn()}
        teamTitle="Team"
        onTeamTitleChange={vi.fn()}
        teamMemberIDs={["worker"]}
        onTeamMemberIDsChange={vi.fn()}
        submitError=""
        teamActionBusy
        onClose={onClose}
        onCreate={vi.fn()}
        t={t}
      />,
    );
    expect(screen.getByRole("textbox", { name: "teamNameLabel" })).toBeDisabled();
    expect(screen.getByRole("textbox", { name: "teamDescriptionLabel" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "cancel" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "close" })).toBeDisabled();
    expect(screen.getAllByRole("checkbox").every((checkbox) => checkbox.hasAttribute("disabled"))).toBe(true);
    await user.keyboard("{Escape}");
    expect(onClose).not.toHaveBeenCalled();
  });

  it("asks before saving selected members and skips confirmation for default members", async () => {
    const user = userEvent.setup();
    const onClose = vi.fn();
    const saveDraft = vi.fn(() => true as const);
    const discardDraft = vi.fn(() => true);
    function Harness() {
      const [members, setMembers] = useState(["manager"]);
      return (
        <CreateTeamModal
          candidates={[
            { id: "manager", name: "Manager", role: "manager" },
            { id: "worker", name: "Worker", role: "worker" },
          ]}
          lockedTeamMemberIDs={["manager"]}
          t={t}
          teamTitle=""
          teamDescription=""
          teamMemberIDs={members}
          onTeamMemberIDsChange={setMembers}
          onTeamTitleChange={vi.fn()}
          onTeamDescriptionChange={vi.fn()}
          submitError=""
          teamActionBusy={false}
          onClose={onClose}
          draftExit={{ content: () => ({ filled: members.length > 1 }), save: saveDraft, discard: discardDraft }}
          onCreate={vi.fn()}
        />
      );
    }

    render(<Harness />);
    await user.click(screen.getByRole("checkbox", { name: /Worker/ }));
    const description = screen.getByRole("textbox", { name: "teamDescriptionLabel" });
    await user.click(description);
    description.blur();
    await user.click(document.querySelector(".csg-dialog-overlay")!);
    expect(screen.getByRole("alertdialog")).toHaveAccessibleDescription("creationExitDescription");
    expect(saveDraft).not.toHaveBeenCalled();
    expect(onClose).not.toHaveBeenCalled();
    await user.click(screen.getByRole("button", { name: "creationExitContinue" }));
    await waitFor(() => expect(description).toHaveFocus());
    expect(screen.getByRole("checkbox", { name: /Worker/ })).toBeChecked();
    await user.click(screen.getByRole("checkbox", { name: /Worker/ }));
    await user.keyboard("{Escape}");
    expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument();
    expect(onClose).toHaveBeenCalledOnce();
    expect(saveDraft).not.toHaveBeenCalled();
    expect(discardDraft).toHaveBeenCalledOnce();

    await user.click(screen.getByRole("checkbox", { name: /Worker/ }));
    await user.click(screen.getByRole("button", { name: "cancel" }));
    await user.click(screen.getByRole("button", { name: "creationExitSave" }));
    expect(saveDraft).toHaveBeenCalledOnce();
    expect(onClose).toHaveBeenCalledTimes(2);
  });

  it("keeps locked team members selected when toggling all members", () => {
    function Harness() {
      const [teamMemberIDs, setTeamMemberIDs] = useState(["agent-manager"]);
      return (
        <CreateTeamModal
          candidates={[
            { id: "agent-manager", name: "manager", display_name: "Atlas", role: "manager" },
            { id: "agent-worker", name: "Worker", role: "worker" },
          ]}
          lockedTeamMemberIDs={["agent-manager"]}
          onClose={() => {}}
          onCreate={async () => {}}
          onTeamMemberIDsChange={setTeamMemberIDs}
          onTeamTitleChange={() => {}}
          submitError=""
          t={t}
          teamActionBusy={false}
          teamMemberIDs={teamMemberIDs}
          teamDescription=""
          onTeamDescriptionChange={vi.fn()}
          teamTitle="Team"
        />
      );
    }

    render(<Harness />);
    const [allMembers, manager, worker] = screen.getAllByRole("checkbox");

    expect(manager).toHaveAccessibleName(/Atlas/);
    expect(manager).toBeChecked();
    expect(manager).toBeDisabled();
    expect(worker).not.toBeChecked();

    fireEvent.click(allMembers);
    expect(worker).toBeChecked();

    fireEvent.click(allMembers);
    expect(manager).toBeChecked();
    expect(worker).not.toBeChecked();
  });
});
