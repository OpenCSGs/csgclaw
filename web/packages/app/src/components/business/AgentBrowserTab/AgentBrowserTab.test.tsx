import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { AgentBrowserTab } from "./AgentBrowserTab";
import {
  browserCommand,
  fetchBrowserFrame,
  takeBrowserControl,
  releaseBrowserControl,
  type BrowserSession,
} from "@/api/browser";
import { createTranslator } from "@/shared/i18n";

vi.mock("@/api/browser", async (original) => ({
  ...(await original<typeof import("@/api/browser")>()),
  browserCommand: vi.fn(),
  takeBrowserControl: vi.fn(),
  releaseBrowserControl: vi.fn(),
  fetchBrowserFrame: vi.fn(),
}));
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
};

beforeEach(() => {
  vi.clearAllMocks();
  vi.mocked(browserCommand).mockResolvedValue(session);
  vi.mocked(fetchBrowserFrame).mockResolvedValue({ blob: new Blob(["png"], { type: "image/png" }), revision: "1" });
  vi.mocked(takeBrowserControl).mockResolvedValue({ session, token: "test-control" });
  vi.mocked(releaseBrowserControl).mockResolvedValue(session);
  vi.stubGlobal(
    "URL",
    Object.assign(URL, { createObjectURL: vi.fn(() => "blob:browser-frame"), revokeObjectURL: vi.fn() }),
  );
});
afterEach(() => vi.unstubAllGlobals());

it("shares click coordinates and ordered text entry with the Agent browser session", async () => {
  const user = userEvent.setup();
  const view = render(<AgentBrowserTab roomID="room" session={session} active t={createTranslator("en")} />);
  await user.click(screen.getByRole("button", { name: "Take control" }));
  const image = await screen.findByRole("img", { name: "Interactive browser view" });
  fireEvent.load(image);
  await waitFor(() => expect(image).toHaveAttribute("aria-disabled", "false"));
  Object.defineProperties(image, { naturalWidth: { value: 1280 }, naturalHeight: { value: 800 } });
  image.getBoundingClientRect = () => ({
    left: 10,
    top: 20,
    width: 640,
    height: 400,
    right: 650,
    bottom: 420,
    x: 10,
    y: 20,
    toJSON: () => ({}),
  });
  fireEvent.click(image, { clientX: 170, clientY: 120 });
  await waitFor(() =>
    expect(browserCommand).toHaveBeenCalledWith(
      "room",
      "shared",
      { action: "pointer", x: 320, y: 200 },
      "test-control",
      "1",
    ),
  );
  fireEvent.paste(image, { clipboardData: { getData: () => "用户输入" } });
  await waitFor(() =>
    expect(browserCommand).toHaveBeenCalledWith(
      "room",
      "shared",
      { action: "type", text: "用户输入" },
      "test-control",
      "1",
    ),
  );
  expect(screen.getByRole("link", { name: "Save page screenshot" })).toHaveAttribute(
    "href",
    "api/v1/rooms/room/browsers/shared?full_page=true",
  );
  view.unmount();
  expect(URL.revokeObjectURL).toHaveBeenCalled();
  expect(releaseBrowserControl).toHaveBeenCalledWith("room", "shared", "test-control");
});

it("offers recovery when keyboard input fails", async () => {
  vi.mocked(browserCommand).mockRejectedValue(new Error("Disconnected"));
  const user = userEvent.setup();
  render(<AgentBrowserTab roomID="room" session={session} active t={createTranslator("zh")} />);
  await user.click(screen.getByRole("button", { name: "接管" }));
  fireEvent.load(await screen.findByRole("img", { name: "可操作的网页画面" }));
  await waitFor(() =>
    expect(screen.getByRole("img", { name: "可操作的网页画面" })).toHaveAttribute("aria-disabled", "false"),
  );
  fireEvent.keyDown(screen.getByRole("img", { name: "可操作的网页画面" }), { key: "a" });
  expect(await screen.findByRole("alert")).toHaveTextContent("浏览器操作失败");
  expect(screen.getByRole("button", { name: createTranslator("zh")("chatBrowserRetry") })).toBeEnabled();
});

it("does not capture frames while its tab is hidden", () => {
  render(<AgentBrowserTab roomID="room" session={session} active={false} t={createTranslator("en")} />);
  expect(fetchBrowserFrame).not.toHaveBeenCalled();
});

it("requires takeover and a fresh frame before allowing user input", async () => {
  const user = userEvent.setup();
  let deliver: ((value: { blob: Blob; revision: string }) => void) | undefined;
  vi.mocked(fetchBrowserFrame).mockImplementation((_room, _id, _signal, token) =>
    token
      ? new Promise((resolve) => {
          deliver = resolve;
        })
      : Promise.resolve({ blob: new Blob(["old"]), revision: "1" }),
  );
  render(<AgentBrowserTab roomID="room" session={session} active t={createTranslator("en")} />);
  const old = await screen.findByRole("img");
  fireEvent.click(old);
  expect(browserCommand).not.toHaveBeenCalled();
  expect(old).toHaveAttribute("aria-disabled", "true");
  await user.click(screen.getByRole("button", { name: "Take control" }));
  await waitFor(() => expect(deliver).toBeDefined());
  expect(screen.queryByRole("img")).toBeNull();
  deliver?.({ blob: new Blob(["fresh"]), revision: "2" });
  const image = await screen.findByRole("img");
  fireEvent.load(image);
  await waitFor(() => expect(image).toHaveAttribute("aria-disabled", "false"));
  await user.click(screen.getByRole("button", { name: "Return control" }));
  await waitFor(() => expect(releaseBrowserControl).toHaveBeenCalled());
  expect(screen.getByRole("img", { name: "Interactive browser view" })).toHaveAttribute("aria-disabled", "true");
});

it.each(["hidden", "hidden then shown", "unmounted"])(
  "releases a pending takeover when the original tab becomes %s",
  async (transition) => {
    let resolveControl!: (value: { session: BrowserSession; token: string }) => void;
    vi.mocked(takeBrowserControl).mockImplementation(
      () =>
        new Promise((resolve) => {
          resolveControl = resolve;
        }),
    );
    const user = userEvent.setup();
    const props = { roomID: "room", session, active: true, t: createTranslator("en") };
    const view = render(<AgentBrowserTab {...props} />);
    await user.click(screen.getByRole("button", { name: "Take control" }));
    await waitFor(() => expect(takeBrowserControl).toHaveBeenCalled());
    if (transition === "unmounted") view.unmount();
    else {
      view.rerender(<AgentBrowserTab {...props} active={false} />);
      if (transition === "hidden then shown") view.rerender(<AgentBrowserTab {...props} />);
    }
    await act(async () => {
      resolveControl({ session, token: "late-control" });
    });
    await waitFor(() => expect(releaseBrowserControl).toHaveBeenCalledWith("room", "shared", "late-control"));
    expect(fetchBrowserFrame).not.toHaveBeenCalledWith("room", "shared", expect.anything(), "late-control");
  },
);

it("forwards Space as a key so focused form controls can be activated", async () => {
  const user = userEvent.setup();
  render(<AgentBrowserTab roomID="room" session={session} active t={createTranslator("en")} />);
  await user.click(screen.getByRole("button", { name: "Take control" }));
  const image = await screen.findByRole("img", { name: "Interactive browser view" });
  fireEvent.load(image);
  await waitFor(() => expect(image).toHaveAttribute("aria-disabled", "false"));
  fireEvent.keyDown(image, { key: " " });
  await waitFor(() =>
    expect(browserCommand).toHaveBeenCalledWith("room", "shared", { action: "key", key: "Space" }, "test-control", "1"),
  );
});

it("waits for a frame captured after viewport resizing before accepting input", async () => {
  let resize!: () => void;
  vi.stubGlobal(
    "ResizeObserver",
    class {
      constructor(callback: () => void) {
        resize = callback;
      }
      observe() {}
      disconnect() {}
    },
  );
  let finishResize!: (value: BrowserSession) => void;
  vi.mocked(browserCommand).mockImplementation((_room, _id, command) =>
    command.action === "resize"
      ? new Promise((resolve) => {
          finishResize = resolve;
        })
      : Promise.resolve(session),
  );
  const user = userEvent.setup();
  render(<AgentBrowserTab roomID="room" session={session} active t={createTranslator("en")} />);
  await user.click(screen.getByRole("button", { name: "Take control" }));
  const image = await screen.findByRole("img", { name: "Interactive browser view" });
  fireEvent.load(image);
  await waitFor(() => expect(image).toHaveAttribute("aria-disabled", "false"));
  act(() => resize());
  await waitFor(() => expect(finishResize).toBeDefined());
  expect(image).toHaveAttribute("aria-disabled", "true");
  // A load event from the previously displayed image must not re-enable input.
  fireEvent.load(image);
  expect(image).toHaveAttribute("aria-disabled", "true");
  fireEvent.click(image);
  expect(vi.mocked(browserCommand).mock.calls.some((call) => call[2].action === "pointer")).toBe(false);
  let fresh!: (value: { blob: Blob; revision: string }) => void;
  vi.mocked(fetchBrowserFrame).mockImplementation(
    () =>
      new Promise((resolve) => {
        fresh = resolve;
      }),
  );
  await act(async () => {
    finishResize(session);
  });
  expect(image).toHaveAttribute("aria-disabled", "true");
  await waitFor(() => expect(fresh).toBeDefined(), { timeout: 2000 });
  await act(async () => {
    fresh({ blob: new Blob(["resized"]), revision: "2" });
  });
  fireEvent.load(image);
  await waitFor(() => expect(image).toHaveAttribute("aria-disabled", "false"));
});

it("does not release control when the manual session host arrives", async () => {
  const props = {
    roomID: "room",
    session: { ...session, host: undefined },
    active: true,
    t: createTranslator("en"),
    initialToken: "manual-control",
  };
  const view = render(<AgentBrowserTab {...props} />);
  await screen.findByRole("img", { name: "Interactive browser view" });
  view.rerender(<AgentBrowserTab {...props} session={{ ...session, host: "server" }} />);
  await waitFor(() => expect(fetchBrowserFrame).toHaveBeenCalled());
  expect(releaseBrowserControl).not.toHaveBeenCalled();
});

it("reports the initial manual token consumed after mount", async () => {
  const onInitialTokenConsumed = vi.fn();
  render(
    <AgentBrowserTab
      roomID="room"
      session={session}
      active
      t={createTranslator("en")}
      initialToken="manual-control"
      onInitialTokenConsumed={onInitialTokenConsumed}
    />,
  );
  await waitFor(() => expect(onInitialTokenConsumed).toHaveBeenCalledTimes(1));
  expect(fetchBrowserFrame).toHaveBeenCalledWith("room", "shared", expect.anything(), "manual-control");
});

it("renders server JPEGs, resyncs changed revisions and closes on tab switches", async () => {
  const sockets: Socket[] = [];
  class Socket {
    constructor(public url: URL) {
      sockets.push(this);
    }
    onmessage?: (event: { data: ArrayBuffer }) => void;
    onclose?: () => void;
    close = vi.fn();
    frame(revision: number) {
      const data = new ArrayBuffer(10);
      new DataView(data).setUint32(4, revision);
      this.onmessage?.({ data });
    }
  }
  vi.stubGlobal("WebSocket", Socket);
  const props = { roomID: "room", session: { ...session, host: "server" as const }, t: createTranslator("en") };
  const view = render(<AgentBrowserTab {...props} active />);
  await screen.findByRole("img");
  expect(sockets[0].url.href).toMatch(/\/rooms\/room\/browsers\/shared\?stream=1$/);
  act(() => sockets[0].frame(1));
  await waitFor(() =>
    expect(URL.createObjectURL).toHaveBeenCalledWith(expect.objectContaining({ type: "image/jpeg" })),
  );
  const before = vi.mocked(fetchBrowserFrame).mock.calls.length;
  await act(async () => sockets[0].frame(2));
  expect(fetchBrowserFrame).toHaveBeenCalledTimes(before + 1);
  view.rerender(<AgentBrowserTab {...props} active={false} />);
  expect(sockets[0].close).toHaveBeenCalled();
  view.rerender(<AgentBrowserTab {...props} active />);
  await screen.findByRole("img");
  expect(sockets[1].url.href).toBe(sockets[0].url.href);
  await act(async () => sockets[1].onclose?.());
  expect(fetchBrowserFrame).toHaveBeenCalledTimes(before + 3);
});

it("forwards scaled live pointer movement and releases once outside the frame", async () => {
  vi.stubGlobal(
    "WebSocket",
    class {
      close() {}
    },
  );
  vi.stubGlobal("PointerEvent", MouseEvent);
  const user = userEvent.setup();
  render(<AgentBrowserTab roomID="room" session={{ ...session, host: "server" }} active t={createTranslator("en")} />);
  await user.click(screen.getByRole("button", { name: "Take control" }));
  const image = await screen.findByRole("img");
  fireEvent.load(image);
  Object.defineProperties(image, {
    naturalWidth: { value: 1280 },
    naturalHeight: { value: 800 },
    setPointerCapture: { value: vi.fn() },
  });
  image.getBoundingClientRect = () => new DOMRect(10, 20, 640, 400);
  fireEvent.pointerDown(image, { button: 0, clientX: 20, clientY: 40 });
  fireEvent.pointerMove(image, { clientX: 170, clientY: 120 });
  fireEvent.pointerUp(image, { clientX: 900, clientY: 120 });
  fireEvent.lostPointerCapture(image);
  fireEvent.click(image, { detail: 1 });
  await waitFor(() =>
    expect(vi.mocked(browserCommand).mock.calls.map((call) => call[2])).toEqual([
      { action: "pointer_down", x: 20, y: 40 },
      { action: "pointer_move", x: 320, y: 200 },
      { action: "pointer_up", x: 1279, y: 200 },
    ]),
  );
});
