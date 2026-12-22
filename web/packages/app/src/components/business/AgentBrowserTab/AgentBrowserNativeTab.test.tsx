import { act, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { AgentBrowserTab } from "./AgentBrowserTab";
import {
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
  can_go_forward: false,
  host: "desktop",
};
let listener: (state: DesktopBrowserState) => void;
const command = vi.fn().mockResolvedValue(null);
const unsubscribe = vi.fn();

function bridge(): DesktopBridge {
  return {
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
    onUpdateStatus: vi.fn(),
    getWindowState: vi.fn(),
    onWindowState: vi.fn(),
    browserCommand: command,
    onBrowserState: (callback) => {
      listener = callback;
      return unsubscribe;
    },
  };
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
});
afterEach(() => vi.unstubAllGlobals());

it("drives the native view through the desktop bridge and keeps the view alive on unmount", async () => {
  const user = userEvent.setup();
  const view = render(<AgentBrowserTab roomID="room" session={session} active t={t} />);
  expect(screen.getByText("The Agent is operating this page. Take control to interact yourself.")).toBeInTheDocument();
  expect(fetchBrowserFrame).not.toHaveBeenCalled();
  expect(screen.queryByRole("textbox", { name: "Type into the selected field on the page" })).toBeNull();
  await waitFor(() =>
    expect(command).toHaveBeenCalledWith(expect.objectContaining({ id: "shared", action: "sync" })),
  );
  await user.click(screen.getByRole("button", { name: "Take control" }));
  await waitFor(() => expect(takeBrowserControl).toHaveBeenCalledWith("room", "shared"));
  await waitFor(() =>
    expect(
      screen.getByText("You have control of this page; the Agent waits until you return it."),
    ).toBeInTheDocument(),
  );
  await user.click(screen.getByRole("button", { name: "Refresh" }));
  await waitFor(() => expect(command).toHaveBeenCalledWith({ id: "shared", action: "reload" }));
  await user.click(screen.getByRole("button", { name: "Back" }));
  await waitFor(() => expect(command).toHaveBeenCalledWith({ id: "shared", action: "back" }));
  const address = screen.getByRole("textbox", { name: "Web address" });
  await user.clear(address);
  await user.type(address, "example.org/next{Enter}");
  await waitFor(() =>
    expect(command).toHaveBeenCalledWith({ id: "shared", action: "navigate", url: "https://example.org/next" }),
  );
  act(() => listener({ id: "shared", url: "https://example.org/next", loading: false, canGoBack: true, canGoForward: false }));
  expect(address).toHaveValue("https://example.org/next");
  command.mockClear();
  view.unmount();
  await waitFor(() =>
    expect(command).toHaveBeenCalledWith(expect.objectContaining({ id: "shared", action: "sync", visible: false })),
  );
  expect(command).not.toHaveBeenCalledWith(expect.objectContaining({ action: "close" }));
  expect(releaseBrowserControl).toHaveBeenCalledWith("room", "shared", "test-control");
});

it("reports an expired control lease when the session leaves user control", async () => {
  const user = userEvent.setup();
  const view = render(
    <AgentBrowserTab roomID="room" session={{ ...session, user_controlled: false }} active t={t} />,
  );
  await user.click(screen.getByRole("button", { name: "Take control" }));
  await waitFor(() =>
    expect(
      screen.getByText("You have control of this page; the Agent waits until you return it."),
    ).toBeInTheDocument(),
  );
  view.rerender(
    <AgentBrowserTab roomID="room" session={{ ...session, user_controlled: true }} active t={t} />,
  );
  view.rerender(
    <AgentBrowserTab roomID="room" session={{ ...session, user_controlled: false }} active t={t} />,
  );
  await waitFor(() =>
    expect(screen.getByText("Your control expired; the Agent has resumed.")).toBeInTheDocument(),
  );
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
  render(
    <AgentBrowserTab roomID="room" session={{ ...session, user_controlled: true }} active t={t} />,
  );
  expect(screen.getByText("Another user controls this page.")).toBeInTheDocument();
  expect(screen.getByRole("button", { name: "Take control" })).toBeDisabled();
});
