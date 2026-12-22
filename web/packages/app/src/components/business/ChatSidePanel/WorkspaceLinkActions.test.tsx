import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen } from "@testing-library/react";
import { linkedWorkspacePath } from "@/models/fileReferences";
import { WorkspaceLinkActions } from "./WorkspaceLinkActions";
import { fetchFileLocation } from "@/api/chatFiles";
vi.mock("@/api/chatFiles", () => ({ fetchFileLocation: vi.fn(), openFileLocation: vi.fn() }));
test("only accepts relative workspace files and decodes escaped names once", () => {
  expect(linkedWorkspacePath("./docs/a%20b%23.md")).toBe("docs/a b#.md");
  for (const path of [
    "/tmp/a",
    "file:///etc/hosts",
    "https://example.org",
    "./%2E%2E/out",
    "./%2Fetc/hosts",
    "./C:/foo",
    "./bad%",
    "./x%5cy",
  ]) {
    expect(linkedWorkspacePath(path)).toBeUndefined();
  }
});
test("right-clicking an output resolves its location within the current chat", async () => {
  vi.mocked(fetchFileLocation).mockResolvedValue({
    absolute_path: "/test/name 1.md",
    directory: false,
    open_targets: [{ id: "system" }],
  });
  render(
    <QueryClientProvider client={new QueryClient()}>
      <div className="chat-panel">
        <WorkspaceLinkActions scope={{ roomID: "r", userID: "u", agents: [], defaultAgentID: "a" }} t={(key) => key} />
        <div className="message-content">
          <a href="./name%201.md">result</a>
        </div>
      </div>
    </QueryClientProvider>,
  );
  expect(fetchFileLocation).not.toHaveBeenCalled();
  fireEvent.contextMenu(screen.getByRole("link"));
  expect(await screen.findByRole("menuitem", { name: "chatCopyContents" })).toBeVisible();
  expect(fetchFileLocation).toHaveBeenCalledWith(
    "r",
    expect.objectContaining({ agent_id: "a", path: "name 1.md" }),
    "",
    expect.any(AbortSignal),
    "",
  );
});

test("group links use the author workspace even when a different agent is selected", async () => {
  vi.mocked(fetchFileLocation)
    .mockReset()
    .mockResolvedValue({ absolute_path: "/builder/result.txt", directory: false, open_targets: [] });
  render(
    <QueryClientProvider client={new QueryClient()}>
      <div className="chat-panel">
        <WorkspaceLinkActions
          scope={{
            roomID: "group",
            direct: false,
            userID: "u",
            defaultAgentID: "manager",
            agents: [
              { id: "manager", name: "manager" },
              { id: "builder", name: "builder" },
            ],
          }}
          t={(key) => key}
        />
        <div data-message-id="m" data-file-agent-id="builder">
          <div className="message-content">
            <a href="./result.txt">worker output</a>
          </div>
        </div>
      </div>
    </QueryClientProvider>,
  );
  fireEvent.click(screen.getByRole("link", { name: "worker output" }));
  expect(await screen.findByRole("menuitem", { name: "chatCopyContents" })).toBeVisible();
  expect(fetchFileLocation).toHaveBeenCalledWith(
    "group",
    expect.objectContaining({ agent_id: "builder", path: "result.txt" }),
    "",
    expect.any(AbortSignal),
    "",
  );
});
