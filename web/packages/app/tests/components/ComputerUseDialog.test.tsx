import { fireEvent, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ComputerUseDialog } from "@/components/business/ChatSidePanel/ComputerUseDialog";
import { createTranslator } from "@/shared/i18n";
import { createQueryWrapper } from "../helpers/queryClient";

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
    if (String(input).endsWith("?frame=1")) return new Response(null, { status: 503 });
    return Response.json({ enabled: true });
  });
  vi.stubGlobal("fetch", fetchDesktop);
  try {
    const { wrapper } = createQueryWrapper();
    const user = userEvent.setup();
    render(<ComputerUseDialog room="room" t={createTranslator("en")} />, { wrapper });

    await user.click(await screen.findByRole("button", { name: "Computer Use" }));
    const dialog = within(screen.getByRole("dialog"));
    await user.click(dialog.getByRole("button", { name: "Share desktop" }));
    await dialog.findByText("Connection interrupted. Reconnecting to the desktop…");
    await user.click(dialog.getByRole("button", { name: "Stop sharing" }));
    expect(await dialog.findByRole("button", { name: "Share desktop" })).toBeEnabled();
  } finally {
    vi.unstubAllGlobals();
  }
});

it("shows when a slow frame update is blocking desktop input", async () => {
  let finishFrame: (response: Response) => void = () => {};
  const pendingFrame = new Promise<Response>((resolve) => {
    finishFrame = resolve;
  });
  const fetchDesktop = vi.fn(async (input: RequestInfo | URL, options?: RequestInit) => {
    if (options?.method === "POST") {
      const command = JSON.parse(String(options.body));
      if (command.action === "takeover") return Response.json({ token: "operator" });
      return Response.json({ shared: true, controlled: false, share_id: "active-share" });
    }
    if (String(input).endsWith("?frame=1")) {
      if (new Headers(options?.headers).get("X-CSGClaw-Desktop-Control")) return pendingFrame;
      return new Response("preview", { headers: { "X-CSGClaw-Desktop-Frame": "0" } });
    }
    return Response.json({ enabled: true });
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
    await user.click(dialog.getByRole("button", { name: "Share desktop" }));
    await dialog.findByRole("img");
    await user.click(dialog.getByRole("button", { name: "Take control" }));
    await dialog.findByText("Updating the desktop image. Wait for the new frame before interacting.");
    finishFrame(new Response("new preview", { headers: { "X-CSGClaw-Desktop-Frame": "1" } }));
    const frame = await dialog.findByRole("img");
    fireEvent.load(frame);
    expect(dialog.getByText("You control the desktop.")).toBeVisible();
  } finally {
    URL.createObjectURL = originalCreateURL;
    URL.revokeObjectURL = originalRevokeURL;
    vi.unstubAllGlobals();
  }
});
