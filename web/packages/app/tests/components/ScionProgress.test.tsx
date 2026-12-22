import { ConversationThreadPanel } from "@/components/business/ConversationPane/ConversationThreadPanel";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createQueryWrapper } from "../helpers/queryClient";
import { ScionProgress } from "@/components/business/ConversationWorkspace/ScionProgress";
import { scionGraph } from "@/api/scionRooms";
import { createTranslator } from "@/shared/i18n";
vi.mock("@/api/scionRooms", async (original) => ({
  ...(await original<typeof import("@/api/scionRooms")>()),
  scionGraph: vi.fn(),
}));

it("shows a scoped retry and links only the confirmed revision in a personal repo", async () => {
  const revision = "b".repeat(66);
  vi.mocked(scionGraph).mockResolvedValue({
    nodes: [
      {
        number: 12,
        linked_to_room: true,
        scope_paths: ["docs/Intro A.md"],
        workspace_commit: revision,
        title: "Intro",
        state: "open",
        board_lane: "review",
        layer: 0,
        critical: false,
      },
    ],
    truncated: false,
  });
  const { wrapper } = createQueryWrapper();
  const prepareRetry = vi.fn();
  const activity = vi.fn();
  const user = userEvent.setup();
  render(
    <ScionProgress
      users={new Map()}
      currentUserID="human"
      activity={activity}
      prepareRetry={prepareRetry}
      t={createTranslator("en")}
      room={{
        id: "room",
        members: ["dev"],
        scion_repository: "user/acme/demo",
        messages: [
          {
            id: "failed",
            sender_id: "dev",
            content: "",
            metadata: { csgclaw: { runtime_error: true, error_code: "rate_limit_exceeded" } },
          },
        ],
      }}
    />,
    { wrapper },
  );
  await user.click(await screen.findByText("Collaboration"));
  await screen.findByRole("button", { name: "#12" });
  const refresh = screen.getByRole("button", { name: "Refresh collaboration progress" });
  await user.hover(refresh);
  expect(await screen.findByRole("tooltip", {}, { timeout: 2000 })).toHaveTextContent("Refresh collaboration progress");
  await user.unhover(refresh);
  expect(screen.getAllByRole("link").map((el) => el.getAttribute("href"))).toEqual(
    expect.arrayContaining([
      "https://scion.opencsg.com/acme/demo/blob/" + revision + "/docs/Intro%20A.md",
      "https://scion.opencsg.com/acme/demo/commit/" + revision,
    ]),
  );
  await user.click(screen.getByRole("button", { name: "Draft retry request" }));
  expect(prepareRetry).toHaveBeenCalledWith("dev");
  await user.click(screen.getByRole("button", { name: "View activity" }));
  expect(activity).toHaveBeenCalledWith("dev", undefined, undefined, "failed");
});

it("drafts a thread-only retry for upstream 429 without resending or replacing an existing draft", async () => {
  const user = userEvent.setup();
  const onSend = vi.fn();
  const onDraftChange = vi.fn();
  const props = {
    disabled: false,
    error: "",
    loading: false,
    locale: "zh" as const,
    theme: "light" as const,
    onClose: vi.fn(),
    onPreviewUser: vi.fn(),
    onSend,
    onDraftChange,
    collaboration: true,
    t: createTranslator("zh"),
    showToolCalls: false,
    usersById: new Map([["dev", { id: "dev", name: "Dev" }]]),
    scionRoom: { id: "room", scion_repository: "owner/repo", members: ["dev"], messages: [] },
    thread: {
      room_id: "room",
      root: { id: "root", sender_id: "human", content: "Task" },
      replies: [
        {
          id: "failed",
          sender_id: "dev",
          content: "\u200b",
          metadata: {
            csgclaw: {
              runtime_error: true,
              error_code: "internal_error",
              turn_progress: {
                id: "turn",
                revision: 1,
                items: [],
                started_at: "2026-12-15T00:00:00Z",
                status: "failed",
                model_request: { state: "failed", category: "rate_limit", source: "upstream", http_status: 429 },
              },
            },
          },
        },
      ],
    },
  };
  const { rerender } = render(<ConversationThreadPanel {...props} draftSegments={[]} />, {
    wrapper: createQueryWrapper().wrapper,
  });
  const retry = { name: "填写重试请求" };
  await user.click(screen.getByRole("button", retry));
  expect(onDraftChange).toHaveBeenCalledWith([
    { type: "mention", userId: "dev", userName: "Dev" },
    { type: "text", text: " " + props.t("scionResumeStep") },
  ]);
  expect(onSend).not.toHaveBeenCalled();
  rerender(<ConversationThreadPanel {...props} draftSegments={[{ type: "text", text: "existing" }]} />);
  expect(screen.queryByRole("button", retry)).not.toBeInTheDocument();
  rerender(<ConversationThreadPanel {...props} draftSegments={[]} scionRoom={undefined} />);
  expect(screen.queryByRole("button", retry)).not.toBeInTheDocument();
});
