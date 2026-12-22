import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ConversationMessageActions } from "@/components/business/ConversationPane/ConversationMessageActions";
import { createTranslator } from "@/shared/i18n";
import { fetchFileLocation, openFileLocation } from "@/api/chatFiles";
import { createQueryWrapper } from "../helpers/queryClient";

vi.mock("@/api/chatFiles", async (original) => ({
  ...(await original<typeof import("@/api/chatFiles")>()),
  fetchFileLocation: vi.fn(),
  openFileLocation: vi.fn(),
}));

const file = (name: string, type = "text/html") => ({
  id: name,
  name,
  media_type: type,
  kind: "file",
  download_url: `api/v1/rooms/r/attachments/${name}?token=cap-${name}`,
  size_bytes: 1234,
  sha256: "",
  created_at: "",
});
const t = createTranslator("en");
beforeEach(() => {
  vi.mocked(fetchFileLocation)
    .mockReset()
    .mockResolvedValue({
      directory: false,
      absolute_path: "/files/index.html",
      open_targets: [{ id: "system" }, { id: "app:Code", label: "Visual Studio Code", default: true }],
    });
  vi.mocked(openFileLocation).mockReset().mockResolvedValue(undefined);
});
it("opens the shared file actions beside copy and reply and uses this attachment's capability", async () => {
  const user = userEvent.setup();
  const reply = vi.fn();
  render(
    <ConversationMessageActions
      roomID="r"
      attachments={[file("index.html")]}
      t={t}
      content="HTML"
      onOpenThread={reply}
    />,
    { wrapper: createQueryWrapper().wrapper },
  );
  const trigger = screen.getByRole("button", { name: "File actions for index.html" });
  const controls = within(trigger.closest(".message-action-controls") as HTMLElement);
  expect(controls.getByRole("button", { name: t("copyToClipboard") })).toBeVisible();
  expect(controls.getByRole("button", { name: t("replyInThread") })).toBeVisible();
  expect(fetchFileLocation).not.toHaveBeenCalled();
  await user.click(trigger);
  expect(await screen.findByRole("menuitem", { name: "Save as…" })).toBeVisible();
  expect(screen.getByRole("menuitem", { name: "Copy file contents" })).toBeVisible();
  await user.click(screen.getByRole("menuitem", { name: "Open in VS Code" }));
  expect(openFileLocation).toHaveBeenCalledWith(
    "r",
    expect.objectContaining({ source: "attachment", attachment_id: "index.html" }),
    "app:Code",
    "cap-index.html",
    "",
  );
  expect(reply).not.toHaveBeenCalled();
});
it("keeps a file-only message actionable and resolves only the file chosen from a mixed message", async () => {
  const user = userEvent.setup();
  render(
    <ConversationMessageActions
      roomID="r"
      attachments={[file("a.html"), file("b.html"), file("img.png", "image/png"), file("movie.mp4", "video/mp4")]}
      t={t}
    />,
    { wrapper: createQueryWrapper().wrapper },
  );
  await user.click(screen.getByRole("button"));
  expect(screen.getByRole("menuitem", { name: "a.html" })).toBeVisible();
  expect(screen.queryByText("img.png")).toBeNull();
  expect(screen.queryByText("movie.mp4")).toBeNull();
  expect(fetchFileLocation).not.toHaveBeenCalled();
  const item = screen.getByRole("menuitem", { name: "b.html" });
  await user.click(item);
  await waitFor(() =>
    expect(fetchFileLocation).toHaveBeenCalledWith(
      "r",
      expect.objectContaining({ attachment_id: "b.html" }),
      "cap-b.html",
      expect.any(AbortSignal),
      "",
    ),
  );
  expect(fetchFileLocation).toHaveBeenCalledTimes(1);
});
it("does not add a file menu to photos or video", () => {
  render(
    <ConversationMessageActions
      roomID="r"
      attachments={[file("img.png", "image/png"), file("movie.mp4", "video/mp4")]}
      t={t}
    />,
  );
  expect(screen.queryByRole("button")).toBeNull();
});
it("keeps attachment downloads available when local applications are unavailable", async () => {
  vi.mocked(fetchFileLocation).mockRejectedValue({ code: "workspace_open_denied" });
  const user = userEvent.setup();
  render(<ConversationMessageActions roomID="r" attachments={[file("index.html")]} t={t} />, {
    wrapper: createQueryWrapper().wrapper,
  });
  await user.click(screen.getByRole("button"));
  expect(await screen.findByRole("menuitem", { name: "Save as…" })).toBeVisible();
  expect(screen.queryByRole("menuitem", { name: "Copy absolute path" })).toBeNull();
  expect(screen.queryByRole("menuitem", { name: "Open file" })).toBeNull();
});

it("leaves focus at an outside click but restores the file trigger on Escape", async () => {
  const user = userEvent.setup();
  render(
    <>
      <ConversationMessageActions roomID="r" attachments={[file("index.html")]} t={t} />
      <input aria-label="Reply" />
    </>,
    { wrapper: createQueryWrapper().wrapper },
  );
  const trigger = screen.getByRole("button", { name: "File actions for index.html" });
  const reply = screen.getByRole("textbox");
  await user.click(trigger);
  await screen.findByRole("menu");
  await user.click(reply);
  await waitFor(() => expect(screen.queryByRole("menu")).toBeNull());
  expect(reply).toHaveFocus();
  await user.tab({ shift: true });
  expect(trigger).toHaveFocus();
  await user.keyboard("{Enter}");
  await screen.findByRole("menu");
  await user.keyboard("{Escape}");
  await waitFor(() => expect(trigger).toHaveFocus());
});
