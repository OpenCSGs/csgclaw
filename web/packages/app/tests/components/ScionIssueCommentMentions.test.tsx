import { ScionIssueDetail } from "@/components/business/ConversationWorkspace/RoomTaskPanel/ScionIssueDetail";
import { postScionIssueComment, scionIssue, type ScionComment, type ScionIssue } from "@/api/scionRooms";
import { createTranslator } from "@/shared/i18n";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ComponentProps } from "react";
import { createQueryWrapper } from "../helpers/queryClient";

vi.mock("@/api/scionRooms", async (original) => ({
  ...(await original<typeof import("@/api/scionRooms")>()),
  scionIssue: vi.fn(),
  postScionIssueComment: vi.fn(),
}));

it("keeps mention ids when a member is picked right after CJK text", async () => {
  const t = createTranslator("en");
  vi.mocked(scionIssue).mockResolvedValue({
    number: 7,
    title: "Mention ids",
    state: "open",
    body: "",
    comment_list: [],
    timeline: [],
  } as unknown as ScionIssue);
  vi.mocked(postScionIssueComment).mockResolvedValue({ id: 1 } as unknown as ScionComment);

  const { wrapper } = createQueryWrapper();
  const trigger = document.createElement("button");
  document.body.append(trigger);
  const agents = [{ id: "u-1", name: "张三" }] as unknown as NonNullable<
    ComponentProps<typeof ScionIssueDetail>["agents"]
  >;
  const user = userEvent.setup();
  render(
    <ScionIssueDetail
      room="room"
      repository="user/acme/demo"
      trigger={trigger}
      issue={{ number: 7, title: "Mention ids" }}
      url="https://scion.opencsg.com/acme/demo/issues/7"
      agents={agents}
      t={t}
      onClose={() => {}}
    />,
    { wrapper },
  );

  const editor = await screen.findByRole("textbox", { name: t("scionWriteComment") });
  await user.type(editor, "你好@张");
  await user.keyboard("{Enter}");
  await waitFor(() => expect(editor).toHaveValue("你好 @张三 "));

  const form = editor.closest("form");
  expect(form).not.toBeNull();
  await screen.findByRole("button", { name: t("scionIssueClose") });
  fireEvent.submit(form as HTMLFormElement);
  await waitFor(() => expect(postScionIssueComment).toHaveBeenCalledWith("room", 7, "你好 @张三", ["u-1"]));
});
