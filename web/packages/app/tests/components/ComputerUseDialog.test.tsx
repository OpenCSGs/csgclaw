import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ComputerUseDialog, WindowApproval } from "@/components/business/ChatSidePanel/ComputerUseDialog";
import { ActionCard } from "@/components/business/MessageContent/ActionCard";
import type { ActionCardPayload } from "@/components/business/MessageContent/types";
import { createTranslator } from "@/shared/i18n";
import {
  ACTION_CONFIRM_COMPUTER_USE,
  ACTION_DENY_COMPUTER_USE,
  ACTION_RETRY_COMPUTER_USE,
} from "@/shared/constants/messages";
import { createQueryWrapper } from "../helpers/queryClient";

const approvalCard: ActionCardPayload = {
  kind: "action_card",
  title: "Desktop access request",
  actions: [
    { id: ACTION_CONFIRM_COMPUTER_USE, label: "Share desktop" },
    { id: ACTION_DENY_COMPUTER_USE, label: "Decline" },
  ],
};

function approvalMessage(expiresAt: number) {
  return {
    id: "message",
    metadata: {
      csgclaw: {
        computer_use_request: {
          room_id: "room",
          agent_id: "agent-dev",
          request_id: "approval",
          status: "pending",
          expires_at: expiresAt,
        },
      },
    },
  };
}

it("extends a desktop approval from the open picker without losing the selected window", async () => {
  const expiresAt = Date.now() + 25_000;
  const calls: unknown[] = [];
  vi.stubGlobal("fetch", async (_: RequestInfo | URL, options?: RequestInit) => {
    if (options?.method !== "POST") return Response.json({ enabled: true, can_remember: false });
    const command = JSON.parse(String(options.body));
    calls.push(command);
    if (command.action === "list_windows")
      return Response.json([{ id: 8, title: "Notes", app: "Notes", selection: "selection" }]);
    if (command.action === "extend_approval") return Response.json({ expires_at: expiresAt + 60_000 });
    return Response.json({ shared: true, share_id: "active", window_id: 8 });
  });
  try {
    const { wrapper } = createQueryWrapper();
    const user = userEvent.setup();
    render(
      <ActionCard
        data={approvalCard}
        message={approvalMessage(expiresAt)}
        onAction={vi.fn()}
        t={createTranslator("en")}
      />,
      { wrapper },
    );
    expect(screen.getByRole("timer")).toHaveTextContent(/Time left to approve 0:2/);
    await user.click(screen.getByRole("button", { name: "Choose a window" }));
    const dialog = within(screen.getByRole("dialog"));
    await user.click(await dialog.findByRole("combobox"));
    await user.click(await screen.findByRole("option", { name: /Notes/ }));
    await user.click(dialog.getByRole("button", { name: "Add 1 minute" }));
    expect(await dialog.findByText(/Time left to approve 1:2/)).toBeVisible();
    expect(dialog.queryByRole("button", { name: "Add 1 minute" })).not.toBeInTheDocument();
    await user.click(dialog.getByRole("button", { name: "Share selected window" }));
    expect(calls).toEqual([
      { action: "list_windows" },
      { action: "extend_approval", approval_id: "approval" },
      { action: "share", approval_id: "approval", window_id: 8, window_selection: "selection" },
    ]);
  } finally {
    vi.unstubAllGlobals();
  }
});

it("keeps the picker open at expiry and offers a draft action after closing it", async () => {
  const now = Date.now();
  const clock = vi.spyOn(Date, "now").mockReturnValue(now);
  vi.stubGlobal("fetch", async (_: RequestInfo | URL, options?: RequestInit) =>
    options?.method === "POST"
      ? Response.json([{ id: 8, title: "Notes", selection: "selection" }])
      : Response.json({ enabled: true }),
  );
  try {
    const { wrapper } = createQueryWrapper();
    const user = userEvent.setup();
    const message = approvalMessage(now + 120_000);
    const onAction = vi.fn();
    render(<ActionCard data={approvalCard} message={message} onAction={onAction} t={createTranslator("en")} />, {
      wrapper,
    });
    expect(screen.getByRole("timer")).toHaveTextContent("2:00");
    await user.click(screen.getByRole("button", { name: "Choose a window" }));
    const dialog = within(screen.getByRole("dialog"));
    await user.click(await dialog.findByRole("combobox"));
    await screen.findByRole("option", { name: /Notes/ });
    clock.mockReturnValue(now + 121_000);
    expect(await dialog.findByText(/^This request has expired/)).toBeVisible();
    expect(dialog.getByRole("button", { name: "Share selected window" })).toBeDisabled();
    await user.click(dialog.getByRole("button", { name: "Close" }));
    const retry = await screen.findByRole("button", { name: "Draft a retry" });
    await user.click(retry);
    expect(onAction).toHaveBeenCalledWith({ id: ACTION_RETRY_COMPUTER_USE, label: "Draft a retry" }, message);
    expect(screen.queryByRole("button", { name: "Share desktop" })).not.toBeInTheDocument();
  } finally {
    vi.unstubAllGlobals();
    clock.mockRestore();
  }
});

it("lets an operator stop sharing while screenshot requests are reconnecting", async () => {
  const fetchDesktop = vi.fn(async (input: RequestInfo | URL, options?: RequestInit) => {
    if (options?.method === "POST") {
      const command = JSON.parse(String(options.body));
      if (command.action === "share") {
        return Response.json({ shared: true, controlled: false, share_id: "active-share" });
      }
      expect(command.action).toBe("stop");
      expect(new Headers(options.headers).get("X-CSGClaw-Desktop-Share")).toBe("active-share");
      return Response.json({ shared: false, controlled: false });
    }
    if (String(input).includes("?frame=1")) return new Response(null, { status: 503 });
    return Response.json({ enabled: true });
  });
  vi.stubGlobal("fetch", fetchDesktop);
  try {
    const { wrapper } = createQueryWrapper();
    const user = userEvent.setup();
    render(<ComputerUseDialog room="room" t={createTranslator("en")} />, { wrapper });

    await user.click(await screen.findByRole("button", { name: "Computer Use" }));
    const dialog = within(screen.getByRole("dialog"));
    await user.click(dialog.getByRole("radio", { name: /Entire desktop/ }));
    await user.click(dialog.getByRole("button", { name: "Share entire desktop" }));
    await screen.findByText("Connection interrupted. Reconnecting to the desktop…");
    await user.click(screen.getByRole("button", { name: "Stop sharing" }));
    expect(await screen.findByRole("button", { name: "Start sharing" })).toBeDisabled();
  } finally {
    vi.unstubAllGlobals();
  }
});

it("disables Cancel while sharing is pending and restores it after a failed request", async () => {
  let finish!: (response: Response) => void;
  const pending = new Promise<Response>((resolve) => {
    finish = resolve;
  });
  const actions: string[] = [];
  vi.stubGlobal("fetch", async (_: RequestInfo | URL, options?: RequestInit) => {
    if (options?.method !== "POST") return Response.json({ enabled: true });
    actions.push(JSON.parse(String(options.body)).action);
    return pending;
  });
  try {
    const { wrapper } = createQueryWrapper();
    const user = userEvent.setup();
    render(<ComputerUseDialog room="room" t={createTranslator("en")} />, { wrapper });
    await user.click(await screen.findByRole("button", { name: "Computer Use" }));
    const dialog = within(screen.getByRole("dialog"));
    const cancel = dialog.getByRole("button", { name: "Cancel" });
    expect(cancel).toBeEnabled();
    await user.click(dialog.getByRole("radio", { name: /Entire desktop/ }));
    await user.click(dialog.getByRole("button", { name: "Share entire desktop" }));
    expect(cancel).toBeDisabled();
    await user.click(cancel);
    expect(screen.getByRole("dialog")).toBeVisible();
    finish(Response.json({}, { status: 403 }));
    expect(await dialog.findByRole("alert")).toBeVisible();
    expect(cancel).toBeEnabled();
    await user.click(cancel);
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(actions).toEqual(["share"]);
  } finally {
    vi.unstubAllGlobals();
  }
});

it("keeps the preview read-only, closes without stopping and stops the existing share explicitly", async () => {
  const actions: string[] = [];
  const fetchDesktop = vi.fn(async (input: RequestInfo | URL, options?: RequestInit) => {
    if (options?.method === "POST") {
      const { action } = JSON.parse(String(options.body));
      actions.push(action);
      return Response.json({ shared: action !== "stop", controlled: false, share_id: "active-share" });
    }
    if (String(input).includes("?frame=1")) {
      expect(String(input)).toContain("view=agent");
      return new Response("preview", {
        headers: {
          "X-CSGClaw-Agent-Preview": JSON.stringify({
            revision: 1,
            app: encodeURIComponent("备忘录"),
            windowID: 8,
            warning: "click",
            actions: [{ action: "click", at: 1000, windowID: 8, point: [1, 2] }],
            controlled: false,
          }),
        },
      });
    }
    return Response.json({
      enabled: true,
      state: actions.at(-1) === "share" ? { shared: true, share_id: "active-share" } : undefined,
    });
  });
  const originalCreateURL = URL.createObjectURL;
  const originalRevokeURL = URL.revokeObjectURL;
  let frameURL = 0;
  URL.createObjectURL = () => `blob:preview-${++frameURL}`;
  URL.revokeObjectURL = () => {};
  vi.stubGlobal("fetch", fetchDesktop);
  try {
    const { wrapper } = createQueryWrapper();
    const user = userEvent.setup();
    render(<ComputerUseDialog room="room" t={createTranslator("en")} />, { wrapper });
    await user.click(await screen.findByRole("button", { name: "Computer Use" }));
    const dialog = within(screen.getByRole("dialog"));
    await user.click(dialog.getByRole("radio", { name: /Entire desktop/ }));
    await user.click(dialog.getByRole("button", { name: "Share entire desktop" }));
    await user.click(await screen.findByRole("img"));
    expect(screen.getByText("Screenshot from 备忘录")).toBeVisible();
    expect(screen.getByText(/Repeated clicks/)).toBeVisible();
    expect(screen.getByText(/Click · Window 8/)).toBeVisible();
    expect(screen.queryByRole("button", { name: /Take control|Live view/ })).toBeNull();
    expect(screen.queryByRole("textbox")).toBeNull();
    await user.keyboard("{Escape}");
    expect(actions).toEqual(["share"]);
    await user.click(await screen.findByRole("button", { name: "Sharing screen" }));
    await screen.findByRole("img");
    await user.click(screen.getByRole("button", { name: "Stop sharing" }));
    await screen.findByRole("button", { name: "Start sharing" });
    expect(screen.queryByRole("img")).toBeNull();
    expect(actions).toEqual(["share", "stop"]);
  } finally {
    URL.createObjectURL = originalCreateURL;
    URL.revokeObjectURL = originalRevokeURL;
    vi.unstubAllGlobals();
  }
});

it.each([
  ["desktop_screen_permission", "Open Screen Recording settings", "open_screen_settings"],
  ["desktop_input_permission", "Open Accessibility settings", "open_input_settings"],
])("only opens local settings on explicit click for %s", async (code, label, action) => {
  const actions: string[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn(async (_url: RequestInfo | URL, options?: RequestInit) => {
      if (options?.method !== "POST") return Response.json({ enabled: true });
      const cmd = JSON.parse(String(options.body)).action;
      actions.push(cmd);
      if (cmd === "permission_help") return Response.json({ can_open: true, host: "iTerm2" });
      if (cmd === action) return Response.json({ opened: true });
      return Response.json({ error: { code, message: "permission denied" } }, { status: 422 });
    }),
  );
  try {
    const { wrapper } = createQueryWrapper();
    const user = userEvent.setup();
    render(<ComputerUseDialog room="room" t={createTranslator("en")} />, { wrapper });
    await user.click(await screen.findByRole("button", { name: "Computer Use" }));
    await user.click(await screen.findByRole("radio", { name: /Entire desktop/ }));
    await user.click(screen.getByRole("button", { name: "Share entire desktop" }));
    const button = await screen.findByRole("button", { name: label });
    expect(screen.getByRole("alert")).toHaveTextContent("iTerm2");
    expect(actions).toEqual(["share", "permission_help"]);
    await user.click(button);
    await screen.findByText(/Grant access in System Settings/);
    expect(actions).toEqual(["share", "permission_help", action]);
  } finally {
    vi.unstubAllGlobals();
  }
});

it.each(["window", "desktop"])(
  "confirms the chosen %s scope without silently sharing another window",
  async (scope) => {
    const commands: unknown[] = [];
    vi.stubGlobal(
      "fetch",
      vi.fn(async (_url: RequestInfo | URL, options?: RequestInit) => {
        if (options?.method !== "POST") return Response.json({ enabled: true });
        const command = JSON.parse(String(options.body));
        commands.push(command);
        if (command.action === "list_windows")
          return Response.json([
            { id: 1, title: "Browser", selection: "one" },
            { id: 2, title: "Notes", selection: "two" },
          ]);
        return Response.json({ shared: false, controlled: false });
      }),
    );
    try {
      const { wrapper } = createQueryWrapper();
      const user = userEvent.setup();
      render(<ComputerUseDialog room="room" t={createTranslator("zh")} />, { wrapper });
      await user.click(await screen.findByRole("button", { name: "电脑操作" }));
      expect(screen.getByRole("button", { name: "开始共享" })).toBeDisabled();
      await user.click(screen.getByRole("radio", { name: "单个窗口" }));
      expect(screen.getByRole("button", { name: "共享指定窗口" })).toBeDisabled();
      await user.click(screen.getByRole("combobox"));
      await user.click(await screen.findByRole("option", { name: /Notes/ }));
      expect(commands).toEqual([{ action: "list_windows" }]);
      if (scope === "desktop") {
        await user.click(screen.getByRole("radio", { name: /全部窗口/ }));
        expect(screen.queryByRole("combobox")).not.toBeInTheDocument();
        await user.click(screen.getByRole("button", { name: "共享整个桌面" }));
        expect(commands[1]).toEqual({ action: "share" });
      } else {
        await user.click(screen.getByRole("button", { name: "共享指定窗口" }));
        expect(commands[1]).toEqual({ action: "share", window_id: 2, window_selection: "two" });
      }
    } finally {
      vi.unstubAllGlobals();
    }
  },
);

it("shows an active share on the toolbar and stops it without fetching the screen", async () => {
  const calls: string[] = [];
  vi.stubGlobal("fetch", async (url: RequestInfo | URL, options?: RequestInit) => {
    if (options?.method === "POST") {
      calls.push(JSON.parse(String(options.body)).action);
      expect(new Headers(options.headers).get("X-CSGClaw-Desktop-Share")).toBe("active");
      return Response.json({ shared: false });
    }
    expect(String(url)).not.toContain("frame=");
    return Response.json({
      enabled: true,
      state: { shared: true, share_id: "active", expires_at: Date.now() + 600000 },
    });
  });
  try {
    const { wrapper } = createQueryWrapper();
    render(<ComputerUseDialog room="room" t={createTranslator("en")} />, { wrapper });
    await screen.findByRole("button", { name: "Sharing screen" });
    expect(screen.queryByTitle("Time left")).not.toBeInTheDocument();
    expect(screen.queryByText(/^\d{2}:\d{2}$/)).not.toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Stop sharing" }));
    await screen.findByRole("button", { name: "Computer Use" });
    expect(calls).toEqual(["stop"]);
  } finally {
    vi.unstubAllGlobals();
  }
});
it.each([
  [true, false],
  [true, true],
  [false, false],
])("binds the requested window with remember=%s and match=%s", async (remember, match) => {
  const calls: unknown[] = [];
  vi.stubGlobal("fetch", async (_: RequestInfo | URL, options?: RequestInit) => {
    if (options?.method !== "POST") return Response.json({ enabled: true, can_remember: true });
    const command = JSON.parse(String(options?.body));
    calls.push(command);
    if (command.action === "list_windows")
      return Response.json([
        { id: 8, title: "Notes", app: "Notes", selection: "selection" },
        { id: 9, title: "Other", app: "Other", selection: "other" },
      ]);
    return Response.json({ shared: true, share_id: "active", window_id: 8 });
  });
  try {
    const { wrapper, client } = createQueryWrapper();
    const user = userEvent.setup();
    render(<WindowApproval app="Notes" room="room" t={createTranslator("zh")} requestID="card" disabled={false} />, {
      wrapper,
    });
    await user.click(screen.getByRole("button", { name: "选择窗口" }));
    expect(screen.queryByRole("radio")).toBeNull();
    await user.click(await screen.findByRole("combobox"));
    const notes = await screen.findByRole("option", { name: /Notes/ });
    expect(screen.queryByRole("option", { name: /Other/ })).toBeNull();
    await user.click(notes);
    const checkbox = await screen.findByRole("checkbox", { name: /Notes/ });
    expect(checkbox).not.toBeChecked();
    if (remember) {
      await user.click(checkbox);
      const matchBox = screen.getByRole("checkbox", { name: /多个窗口/ });
      expect(matchBox).not.toBeChecked();
      if (match) await user.click(matchBox);
    }
    await user.click(screen.getByRole("button", { name: "共享指定窗口" }));
    expect(client.getQueryData(["computer-use-available", "room"])).toMatchObject({
      can_remember: true,
      state: { shared: true },
    });
    expect(calls).toEqual([
      { action: "list_windows" },
      {
        action: "share",
        window_id: 8,
        window_selection: "selection",
        approval_id: "card",
        ...(remember ? { remember: true } : {}),
        ...(match ? { match_windows: true } : {}),
      },
    ]);
  } finally {
    vi.unstubAllGlobals();
  }
});

it("rechecks input access on the active share without granting permission or starting a share", async () => {
  let allowed = false;
  vi.stubGlobal("fetch", async (url: RequestInfo | URL, options?: RequestInit) => {
    if (String(url).includes("?frame=1"))
      return new Response(null, {
        status: 204,
        headers: { "X-CSGClaw-Agent-Preview": JSON.stringify({ revision: 0, actions: [] }) },
      });
    const state = () => ({ shared: true, share_id: "current", input_allowed: allowed });
    if (options?.method === "POST") {
      const { action } = JSON.parse(String(options.body));
      if (action === "permission_help") return Response.json({ can_open: true });
      expect(action).toBe("recheck_input");
      expect(new Headers(options.headers).get("X-CSGClaw-Desktop-Share")).toBe("current");
      allowed = true;
      return Response.json(state());
    }
    return Response.json({ enabled: true, state: state() });
  });
  try {
    const { wrapper } = createQueryWrapper();
    const user = userEvent.setup();
    render(<ComputerUseDialog room="room" t={createTranslator("en")} />, { wrapper });
    await user.click(await screen.findByRole("button", { name: "Sharing screen" }));
    await user.click(await screen.findByRole("button", { name: "Check permissions again" }));
    expect(await screen.findByText("Mouse and keyboard access granted")).toBeVisible();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  } finally {
    vi.unstubAllGlobals();
  }
});

it.each([
  [{ operating: true }, "Operating Notes"],
  [{ idle_warning: true }, "Disconnecting soon"],
  [{}, "Sharing Notes"],
])("shows window activity %o without capturing a frame", async (extra, label) => {
  vi.stubGlobal("fetch", async (url: RequestInfo | URL) => {
    expect(String(url)).not.toContain("frame=");
    return Response.json({
      enabled: true,
      state: { shared: true, share_id: "restored", window_id: 8, app: "Notes", ...extra },
    });
  });
  try {
    const { wrapper } = createQueryWrapper();
    render(<ComputerUseDialog room="room" t={createTranslator("en")} />, { wrapper });
    expect(await screen.findByRole("button", { name: label })).toBeVisible();
    expect(screen.getByRole("button", { name: "Stop sharing" })).toBeEnabled();
  } finally {
    vi.unstubAllGlobals();
  }
});
