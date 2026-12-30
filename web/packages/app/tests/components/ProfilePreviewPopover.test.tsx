import { createRef } from "react";
import { render, screen, within } from "@testing-library/react";
import { ProfilePreviewPopover } from "@/pages/WorkspacePage/components/ProfilePreviewPopover";

const labels: Record<string, string> = {
  agentDelete: "Delete",
  agentStateDeleted: "Deleted",
  agentStatusUnknown: "Unknown",
  agentStatusChecking: "Checking",
  agentPlazaOnline: "Online",
  agentPlazaOffline: "Offline",
  close: "Close",
  offline: "Offline",
  online: "Online",
  openDM: "DM",
  openProfile: "Open",
  profileCompleteBadge: "Complete",
  profileLocalProvider: "CSGClaw",
  profileLocalRuntime: "Local",
  profileModel: "Model",
  profilePreview: "Profile preview",
  profileProvider: "Provider",
  profileReasoningMedium: "Medium",
  profileRestartRequired: "Restart required",
  profileRuntimeKind: "Runtime",
  roleLabel: "Role",
  runtimeCodexCLI: "Codex CLI",
  runtimeDSH: "DeepSeek Harness",
  personProfile: "Person profile",
  status: "Status",
  userIDLabel: "User ID",
  "roles.admin": "admin",
  "roles.worker": "Worker",
  "roles.cloud": "Cloud",
};

function t(key: string): string {
  return labels[key] ?? key;
}

describe("ProfilePreviewPopover", () => {
  it("shows the manager's updated display name in the avatar preview", () => {
    const props = {
      previewRef: createRef<HTMLElement>(),
      agent: { id: "agent-manager", name: "manager", role: "manager" },
      user: { id: "user-manager", name: "manager" },
      anchorRect: { top: 20, right: 80, bottom: 60, left: 40 },
      t,
      onClose: vi.fn(),
      onOpenAgent: vi.fn(),
      onOpenDM: vi.fn(),
    };
    const view = render(<ProfilePreviewPopover {...props} />);
    expect(screen.getByText("manager", { exact: true })).toBeVisible();

    view.rerender(<ProfilePreviewPopover {...props} agent={{ ...props.agent, display_name: "测试经理" }} />);
    expect(screen.getByText("测试经理")).toBeVisible();
    expect(screen.queryByText("manager", { exact: true })).not.toBeInTheDocument();
  });

  it("shows a cloud user's actual offline status and localized role", () => {
    render(
      <ProfilePreviewPopover
        previewRef={createRef<HTMLElement>()}
        agent={null}
        user={{ id: "user-relay-example", name: "Cloud assistant", role: "cloud", is_online: false }}
        anchorRect={{ top: 20, right: 80, bottom: 60, left: 40 }}
        t={t}
        onClose={vi.fn()}
        onOpenAgent={vi.fn()}
        onOpenDM={vi.fn()}
      />,
    );
    expect(screen.getByText("Offline")).toBeVisible();
    expect(screen.queryByText("Online")).not.toBeInTheDocument();
    expect(screen.getByText("Cloud", { exact: true })).toBeVisible();
  });

  it("shows a deleted sender's saved avatar and name without active-agent actions", () => {
    render(
      <ProfilePreviewPopover
        previewRef={createRef<HTMLElement>()}
        agent={null}
        user={{ id: "user-old", name: "worker", avatar: "avatar/3D-1.png", agent_state: "deleted" }}
        anchorRect={{ top: 20, right: 80, bottom: 60, left: 40 }}
        t={t}
        onClose={vi.fn()}
        onOpenAgent={vi.fn()}
        onOpenDM={vi.fn()}
      />,
    );
    expect(screen.getByText("worker")).toBeVisible();
    expect(screen.getByText("Deleted")).toBeVisible();
    expect(document.querySelector(".preview-avatar img")).toHaveAttribute("src", "avatar/3D-1.png");
    expect(screen.queryByRole("button", { name: "Open" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "DM" })).not.toBeInTheDocument();
  });

  it("keeps the preview outside its anchor in normal viewport coordinates", () => {
    const anchorRect = { top: 120, right: 502, bottom: 152, left: 470 };

    render(
      <ProfilePreviewPopover
        previewRef={createRef<HTMLElement>()}
        agent={{ id: "agent-1", name: "Builder", role: "worker", status: "running" }}
        user={{ id: "u-builder" }}
        anchorRect={anchorRect}
        t={t}
        onClose={vi.fn()}
        onOpenAgent={vi.fn()}
        onOpenDM={vi.fn()}
      />,
    );

    const preview = screen.getByRole("dialog", { name: "Profile preview" });
    const left = Number.parseFloat(preview.style.left);
    const top = Number.parseFloat(preview.style.top);

    expect(left).toBe(anchorRect.right + 12);
    expect(top).toBe(anchorRect.top - 12);
    expect(left).toBeGreaterThan(anchorRect.right);
  });

  it("keeps actions inside the viewport for a long name at the bottom right", () => {
    const anchorRect = {
      top: window.innerHeight - 32,
      right: window.innerWidth,
      bottom: window.innerHeight,
      left: window.innerWidth - 32,
    };
    const onOpenAgent = vi.fn();
    render(
      <ProfilePreviewPopover
        previewRef={createRef<HTMLElement>()}
        agent={{ id: "agent-1", name: "Builder".repeat(40), role: "worker", status: "running" }}
        user={{ id: "u-builder" }}
        anchorRect={anchorRect}
        t={t}
        onClose={vi.fn()}
        onOpenAgent={onOpenAgent}
        onOpenDM={vi.fn()}
      />,
    );

    const preview = screen.getByRole("dialog", { name: "Profile preview" });
    expect(parseFloat(preview.style.left) + parseFloat(preview.style.width)).toBeLessThan(anchorRect.left);
    expect(parseFloat(preview.style.top)).toBeLessThanOrEqual(window.innerHeight - 420 - 16);
    within(preview).getByRole("button", { name: "Open" }).click();
    expect(onOpenAgent).toHaveBeenCalledOnce();
  });

  it("shows compact agent runtime/provider/model fields with reasoning in model", () => {
    render(
      <ProfilePreviewPopover
        previewRef={createRef<HTMLElement>()}
        agent={{
          id: "agent-1",
          name: "Builder",
          role: "worker",
          status: "running",
          provider: "api",
          model_id: "gpt-5.5",
          reasoning_effort: "medium",
          runtime_kind: "codex",
        }}
        user={{ id: "u-builder" }}
        anchorRect={{ top: 20, right: 80, bottom: 60, left: 40 }}
        t={t}
        onClose={vi.fn()}
        onOpenAgent={vi.fn()}
        onOpenDM={vi.fn()}
      />,
    );

    expect(screen.getByText("Online").closest(".preview-presence")).toBeInTheDocument();
    const fields = screen.getByText("RUNTIME").closest(".preview-fields");
    expect(fields).toBeInTheDocument();
    expect(within(fields as HTMLElement).getByText("RUNTIME")).toBeInTheDocument();
    expect(within(fields as HTMLElement).getByText("PROVIDER")).toBeInTheDocument();
    expect(within(fields as HTMLElement).getByText("MODEL")).toBeInTheDocument();
    expect(within(fields as HTMLElement).getByText("Codex CLI")).toBeInTheDocument();
    expect(within(fields as HTMLElement).getByText("OpenAI API")).toBeInTheDocument();
    expect(within(fields as HTMLElement).getByText("gpt-5.5(Medium)")).toBeInTheDocument();
    expect(within(fields as HTMLElement).queryByText("Reasoning")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Open" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "DM" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Delete" })).not.toBeInTheDocument();
  });

  it("shows DM for manager agent previews", () => {
    render(
      <ProfilePreviewPopover
        previewRef={createRef<HTMLElement>()}
        agent={{
          id: "u-manager",
          name: "manager",
          role: "manager",
          status: "running",
          provider: "api",
          model_id: "gpt-5.5",
          runtime_kind: "codex",
        }}
        user={{ id: "u-manager" }}
        anchorRect={{ top: 20, right: 80, bottom: 60, left: 40 }}
        t={t}
        onClose={vi.fn()}
        onOpenAgent={vi.fn()}
        onOpenDM={vi.fn()}
      />,
    );

    expect(screen.getByRole("button", { name: "Open" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "DM" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Delete" })).not.toBeInTheDocument();
  });

  it("shows an unavailable running agent as offline", () => {
    render(
      <ProfilePreviewPopover
        previewRef={createRef<HTMLElement>()}
        agent={{
          id: "agent-1",
          name: "Builder",
          role: "worker",
          status: "running",
          runtime_kind: "dsh",
          runtime: {
            kind: "dsh",
            state: "running",
            availability: { state: "degraded", reason: "control_plane_unavailable" },
          },
        }}
        user={{ id: "u-builder" }}
        anchorRect={{ top: 20, right: 80, bottom: 60, left: 40 }}
        t={t}
        onClose={vi.fn()}
        onOpenAgent={vi.fn()}
        onOpenDM={vi.fn()}
      />,
    );

    const presence = screen.getByText("Offline").closest(".preview-presence");
    expect(presence).toBeInTheDocument();
    expect(presence).not.toHaveClass("online");
  });

  it("uses agent-style metadata fields for local admin users", () => {
    render(
      <ProfilePreviewPopover
        previewRef={createRef<HTMLElement>()}
        agent={null}
        user={{
          accent_hex: "#dc2626",
          avatar: "LU",
          id: "u-admin",
          name: "Local user",
          role: "admin",
        }}
        anchorRect={{ top: 20, right: 80, bottom: 60, left: 40 }}
        t={t}
        onClose={vi.fn()}
        onOpenAgent={vi.fn()}
        onOpenDM={vi.fn()}
      />,
    );

    expect(screen.getByText("Profile preview")).toBeInTheDocument();
    expect(screen.queryByText("Person profile")).not.toBeInTheDocument();

    expect(screen.getByText("Online").closest(".preview-presence")).toBeInTheDocument();
    const fields = screen.getByText("RUNTIME").closest(".preview-fields");
    expect(fields).toBeInTheDocument();
    expect(within(fields as HTMLElement).getByText("RUNTIME")).toBeInTheDocument();
    expect(within(fields as HTMLElement).getByText("PROVIDER")).toBeInTheDocument();
    expect(within(fields as HTMLElement).getByText("MODEL")).toBeInTheDocument();
    expect(within(fields as HTMLElement).getByText("Local")).toBeInTheDocument();
    expect(within(fields as HTMLElement).getByText("CSGClaw")).toBeInTheDocument();
    expect(within(fields as HTMLElement).getByText("admin")).toBeInTheDocument();
    expect(within(fields as HTMLElement).queryByText("ROLE")).not.toBeInTheDocument();
    expect(within(fields as HTMLElement).queryByText("HANDLE")).not.toBeInTheDocument();
    expect(within(fields as HTMLElement).queryByText("USER ID")).not.toBeInTheDocument();
  });
});
