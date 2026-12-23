import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { AgentBrowserTab } from "./AgentBrowserTab";
import {
  browserCommand,
  fetchBrowserFrame,
  releaseBrowserControl,
  takeBrowserControl,
  type BrowserSession,
} from "@/api/browser";
import { getDesktopBridge, type DesktopBridge, type DesktopBrowserState } from "@/shared/platform/desktopBridge";
import { createTranslator } from "@/shared/i18n";

vi.mock("@/api/browser", async (original) => ({
  ...(await original<typeof import("@/api/browser")>()),
  browserCommand: vi.fn(),
  takeBrowserControl: vi.fn(),
  releaseBrowserControl: vi.fn(),
  fetchBrowserFrame: vi.fn(),
}));
vi.mock("@/shared/platform/desktopBridge", async (original) => ({
  ...(await original<object>()),
  getDesktopBridge: vi.fn(),
}));

const t = createTranslator("en");
const session: BrowserSession = {
  id: "shared",
  room_id: "room",
  title: "Form",
  url: "https://example.test/form",
  revision: 1,
  width: 1280,
  height: 800,
  can_go_back: true,
  can_go_forward: true,
  host: "desktop",
};
let listener: (state: DesktopBrowserState) => void;
const command = vi.fn().mockResolvedValue(null);
const unsubscribe = vi.fn();

function bridge(): DesktopBridge {
  return {
    getFilePath: vi.fn(),
    getRuntimeInfo: vi.fn(),
    openOAuth: vi.fn(),
    checkForUpdates: vi.fn(),
    installDownloadedUpdate: vi.fn(),
    restartSidecar: vi.fn(),
    showWindow: vi.fn(),
    showTurnNotification: vi.fn(),
    onTurnNotificationClick: vi.fn(),
    setUpdateChannel: vi.fn(),
    setThemeSource: vi.fn(),
    setLocale: vi.fn(),
    onUpdateStatus: vi.fn(),
    getWindowState: vi.fn(),
    onWindowState: vi.fn(),
    driveDownload: vi.fn(),
    getUpdateStorage: vi.fn(),
    cleanUpdateStorage: vi.fn(),
    restoreFocusAfterDialog: vi.fn(),
    notifyRendererReady: vi.fn(),
    browserCommand: command,
    onBrowserState: (callback) => {
      listener = callback;
      return unsubscribe;
    },
  };
}

function mutatingBridgeCalls() {
  return command.mock.calls.filter(([req]) =>
    ["navigate", "reload", "back", "forward"].includes((req as { action?: string })?.action ?? ""),
  );
}

beforeEach(() => {
  vi.clearAllMocks();
  command.mockReset().mockResolvedValue(null);
  unsubscribe.mockReset();
  vi.stubGlobal(
    "ResizeObserver",
    class {
      observe() {}
      disconnect() {}
    },
  );
  vi.mocked(getDesktopBridge).mockReturnValue(bridge());
  vi.mocked(takeBrowserControl).mockResolvedValue({ session, token: "test-control" });
  vi.mocked(releaseBrowserControl).mockResolvedValue(session);
  vi.mocked(browserCommand).mockImplementation(async (_room, _id, cmd) => ({
    ...session,
    url: cmd.url ?? session.url,
  }));
});
afterEach(() => vi.unstubAllGlobals());

it("drives layout via desktop bridge, routes controlled toolbar actions through Go API, and keeps the view alive on unmount", async () => {
  const user = userEvent.setup();
  const view = render(<AgentBrowserTab roomID="room" session={session} active t={t} />);
  expect(screen.getByText("The Agent is operating this page. Take control to interact yourself.")).toBeInTheDocument();
  expect(fetchBrowserFrame).not.toHaveBeenCalled();
  expect(screen.queryByRole("textbox", { name: "Type into the selected field on the page" })).toBeNull();
  // Before takeover, every page-mutating toolbar control stays disabled.
  expect(screen.getByRole("button", { name: "Back" })).toBeDisabled();
  expect(screen.getByRole("button", { name: "Forward" })).toBeDisabled();
  expect(screen.getByRole("button", { name: "Refresh" })).toBeDisabled();
  expect(screen.getByRole("textbox", { name: "Web address" })).toBeDisabled();

  await waitFor(() =>
    expect(command).toHaveBeenCalledWith(expect.objectContaining({ id: "shared", action: "sync", adoptOnly: true })),
  );
  await user.click(screen.getByRole("button", { name: "Take control" }));
  await waitFor(() => expect(takeBrowserControl).toHaveBeenCalledWith("room", "shared"));
  await waitFor(() =>
    expect(screen.getByText("You have control of this page; the Agent waits until you return it.")).toBeInTheDocument(),
  );

  await user.click(screen.getByRole("button", { name: "Refresh" }));
  await waitFor(() =>
    expect(browserCommand).toHaveBeenCalledWith("room", "shared", { action: "reload" }, "test-control"),
  );
  await user.click(screen.getByRole("button", { name: "Back" }));
  await waitFor(() =>
    expect(browserCommand).toHaveBeenCalledWith("room", "shared", { action: "back" }, "test-control"),
  );
  await user.click(screen.getByRole("button", { name: "Forward" }));
  await waitFor(() =>
    expect(browserCommand).toHaveBeenCalledWith("room", "shared", { action: "forward" }, "test-control"),
  );
  const address = screen.getByRole("textbox", { name: "Web address" });
  await user.clear(address);
  await user.type(address, "example.org/next{Enter}");
  await waitFor(() =>
    expect(browserCommand).toHaveBeenCalledWith(
      "room",
      "shared",
      { action: "navigate", url: "https://example.org/next" },
      "test-control",
    ),
  );
  // Navigation never bypasses the Go lease check via direct Electron bridge IPC.
  expect(mutatingBridgeCalls()).toEqual([]);

  act(() =>
    listener({ id: "shared", url: "https://example.org/next", loading: false, canGoBack: true, canGoForward: false }),
  );
  expect(address).toHaveValue("https://example.org/next");
  command.mockClear();
  view.unmount();
  await waitFor(() =>
    expect(command).toHaveBeenCalledWith(expect.objectContaining({ id: "shared", action: "sync", visible: false })),
  );
  expect(command).not.toHaveBeenCalledWith(expect.objectContaining({ action: "close" }));
  expect(releaseBrowserControl).toHaveBeenCalledWith("room", "shared", "test-control");
});

it.each([
  { label: "Agent-controlled", overrides: { user_controlled: false }, takeDisabled: false },
  { label: "other-user-controlled", overrides: { user_controlled: true }, takeDisabled: true },
])("blocks all mutating toolbar commands while $label without a local lease", async ({ overrides, takeDisabled }) => {
  render(<AgentBrowserTab roomID="room" session={{ ...session, ...overrides }} active t={t} />);
  const take = screen.getByRole("button", { name: "Take control" });
  if (takeDisabled) expect(take).toBeDisabled();
  else expect(take).toBeEnabled();

  const back = screen.getByRole("button", { name: "Back" });
  const forward = screen.getByRole("button", { name: "Forward" });
  const refresh = screen.getByRole("button", { name: "Refresh" });
  const address = screen.getByRole("textbox", { name: "Web address" });

  expect(back).toBeDisabled();
  expect(forward).toBeDisabled();
  expect(refresh).toBeDisabled();
  expect(address).toBeDisabled();

  // Even forced DOM events must not dispatch any page-mutating command.
  fireEvent.click(back);
  fireEvent.click(forward);
  fireEvent.click(refresh);
  fireEvent.change(address, { target: { value: "https://attacker.example/" } });
  fireEvent.submit(address.closest("form")!);

  // A load error banner also keeps its retry action locked without control.
  act(() =>
    listener({
      id: "shared",
      url: session.url,
      loading: false,
      error: "load_-105",
      canGoBack: true,
      canGoForward: true,
    }),
  );
  const retry = screen.getByRole("button", { name: "Retry loading" });
  expect(retry).toBeDisabled();
  fireEvent.click(retry);

  expect(browserCommand).not.toHaveBeenCalled();
  expect(mutatingBridgeCalls()).toEqual([]);
});

it("reports an expired control lease when the session leaves user control", async () => {
  const user = userEvent.setup();
  const view = render(<AgentBrowserTab roomID="room" session={{ ...session, user_controlled: false }} active t={t} />);
  await user.click(screen.getByRole("button", { name: "Take control" }));
  await waitFor(() =>
    expect(screen.getByText("You have control of this page; the Agent waits until you return it.")).toBeInTheDocument(),
  );
  view.rerender(<AgentBrowserTab roomID="room" session={{ ...session, user_controlled: true }} active t={t} />);
  view.rerender(<AgentBrowserTab roomID="room" session={{ ...session, user_controlled: false }} active t={t} />);
  await waitFor(() => expect(screen.getByText("Your control expired; the Agent has resumed.")).toBeInTheDocument());
  expect(screen.getByRole("button", { name: "Refresh" })).toBeDisabled();
});

it("falls back to the streaming panel with a notice when the desktop bridge is missing", async () => {
  vi.mocked(getDesktopBridge).mockReturnValue(null);
  vi.mocked(fetchBrowserFrame).mockResolvedValue({
    blob: new Blob(["png"], { type: "image/png" }),
    revision: "1",
  });
  vi.stubGlobal(
    "URL",
    Object.assign(URL, { createObjectURL: vi.fn(() => "blob:browser-frame"), revokeObjectURL: vi.fn() }),
  );
  render(<AgentBrowserTab roomID="room" session={session} active t={t} />);
  expect(
    screen.getByText("This environment has no desktop browser view, so the page is shown as a screenshot stream."),
  ).toBeInTheDocument();
  await waitFor(() => expect(fetchBrowserFrame).toHaveBeenCalled());
});

it("keeps another user's control read-only", () => {
  render(<AgentBrowserTab roomID="room" session={{ ...session, user_controlled: true }} active t={t} />);
  expect(screen.getByText("Another user controls this page.")).toBeInTheDocument();
  expect(screen.getByRole("button", { name: "Take control" })).toBeDisabled();
  expect(screen.getByRole("button", { name: "Refresh" })).toBeDisabled();
  expect(screen.getByRole("textbox", { name: "Web address" })).toBeDisabled();
});

it("retries a failed toolbar navigation without releasing user control", async () => {
  const user = userEvent.setup();
  vi.mocked(browserCommand)
    .mockRejectedValueOnce(new Error("navigation failed"))
    .mockResolvedValueOnce({ ...session, url: "https://example.org/recovered" });

  render(<AgentBrowserTab roomID="room" session={session} active t={t} />);
  await user.click(screen.getByRole("button", { name: "Take control" }));
  await waitFor(() =>
    expect(screen.getByText("You have control of this page; the Agent waits until you return it.")).toBeInTheDocument(),
  );

  await user.click(screen.getByRole("button", { name: "Refresh" }));
  expect(await screen.findByRole("alert")).toHaveTextContent("Browser operation failed");

  await user.click(screen.getByRole("button", { name: "Retry loading" }));
  await waitFor(() => expect(browserCommand).toHaveBeenCalledTimes(2));
  expect(browserCommand).toHaveBeenLastCalledWith("room", "shared", { action: "reload" }, "test-control");
  expect(releaseBrowserControl).not.toHaveBeenCalled();
  expect(screen.getByRole("button", { name: "Return control" })).toBeInTheDocument();
});

it("clears a stale address validation error after toolbar navigation and after returning control", async () => {
  const user = userEvent.setup();
  render(<AgentBrowserTab roomID="room" session={session} active t={t} />);
  await user.click(screen.getByRole("button", { name: "Take control" }));
  const address = screen.getByRole("textbox", { name: "Web address" });
  await waitFor(() => expect(address).toBeEnabled());

  await user.clear(address);
  await user.type(address, "javascript:alert(1){Enter}");
  expect(address).toHaveAttribute("aria-invalid", "true");
  expect(screen.getByRole("alert")).toBeInTheDocument();

  await user.click(screen.getByRole("button", { name: "Refresh" }));
  await waitFor(() => expect(address).toHaveAttribute("aria-invalid", "false"));
  expect(screen.queryByRole("alert")).toBeNull();

  await user.clear(address);
  await user.type(address, "javascript:alert(1){Enter}");
  expect(address).toHaveAttribute("aria-invalid", "true");
  await user.click(screen.getByRole("button", { name: "Return control" }));
  await waitFor(() => expect(screen.getByRole("button", { name: "Take control" })).toBeInTheDocument());
  expect(address).toHaveAttribute("aria-invalid", "false");
  expect(screen.queryByRole("alert")).toBeNull();
});

it("ignores popupURL events from Agent browser views instead of opening a Mode-1 tab or external window", () => {
  const openSpy = vi.spyOn(window, "open").mockImplementation(() => null);
  try {
    render(<AgentBrowserTab roomID="room" session={session} active t={t} />);
    act(() =>
      listener({
        id: "shared",
        url: "https://example.test/form",
        loading: false,
        canGoBack: false,
        canGoForward: false,
        popupURL: "https://example.org/escape",
      }),
    );
    expect(openSpy).not.toHaveBeenCalled();
    expect(mutatingBridgeCalls()).toEqual([]);
  } finally {
    openSpy.mockRestore();
  }
});
