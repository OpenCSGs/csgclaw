import { act, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";

import { PendingMessageQueue } from "./PendingMessageQueue";
import styles from "./PendingMessageQueue.module.css";
import {
  deleteParticipantQueueItem,
  downloadQueueItemAttachments,
  getParticipantQueue,
  sendParticipantQueueItemNow,
  withdrawParticipantQueueItem,
} from "@/api/participantQueue";
import { announcePendingQueueItem } from "@/shared/pendingQueueEvents";

vi.mock("@/api/participantQueue", () => ({
  getParticipantQueue: vi.fn(),
  withdrawParticipantQueueItem: vi.fn(),
  deleteParticipantQueueItem: vi.fn(),
  sendParticipantQueueItemNow: vi.fn(),
  downloadQueueItemAttachments: vi.fn(),
}));

const item = {
  id: "message-1",
  room_id: "room-1",
  text: "restore this draft exactly",
  state: "queued" as const,
  created_at: "2026-12-11T00:00:00Z",
};

function translate(key: string, params?: Record<string, string | number>) {
  if (key === "pendingMessagesCount") return `待发送 ${params?.count ?? 0}`;
  if (key === "pendingMessagesHint") return "当前任务结束后按顺序发送";
  if (key === "withdrawPendingMessage") return "撤回";
  if (key === "withdrawingPendingMessage") return "撤回中…";
  if (key === "deletePendingMessage") return "删除";
  if (key === "deletingPendingMessage") return "删除中…";
  if (key === "sendPendingMessageNow") return "立即发送";
  if (key === "sendingPendingMessage") return "发送中…";
  if (key === "pendingMessageReplaceDraftConfirm")
    return "输入框已有内容（包括已添加的附件）。撤回后将用它替换当前草稿和附件，是否继续？";
  if (key === "pendingMessageReplaceDraftAction") return "替换并撤回";
  if (key === "cancel") return "取消";
  if (key === "pendingMessageBuffered") return "等待智能体接入，暂不可操作";
  return key;
}

describe("PendingMessageQueue", () => {
  it("shows queued work and restores the withdrawn payload", async () => {
    vi.mocked(getParticipantQueue).mockResolvedValue({ participant_id: "pt-1", items: [item] });
    vi.mocked(withdrawParticipantQueueItem).mockResolvedValue({ item });
    const onRestore = vi.fn();
    const user = userEvent.setup();
    render(<PendingMessageQueue participantID="pt-1" roomID="room-1" t={translate} onRestore={onRestore} />);

    expect(await screen.findByText(item.text)).toBeTruthy();
    await user.click(screen.getByRole("button", { name: "撤回" }));

    await waitFor(() => expect(onRestore).toHaveBeenCalledWith(item, [], null));
    expect(withdrawParticipantQueueItem).toHaveBeenCalledWith("pt-1", "room-1", "", "message-1");
    expect(screen.queryByText(item.text)).toBeNull();
  });

  it("downloads the attachment while the row still owns it, then withdraws", async () => {
    const attachmentItem = {
      ...item,
      attachments: [
        {
          id: "att-1",
          name: "spec.pdf",
          media_type: "application/pdf",
          kind: "file",
          size_bytes: 3,
          sha256: "sha-1",
          created_at: "2026-12-11T00:00:00Z",
          download_url: "/api/v1/attachments/att-1",
        },
      ],
    };
    const file = new File(["pdf"], "spec.pdf", { type: "application/pdf" });
    const order: string[] = [];
    vi.mocked(getParticipantQueue).mockResolvedValue({ participant_id: "pt-1", items: [attachmentItem] });
    vi.mocked(downloadQueueItemAttachments).mockImplementation(async () => {
      order.push("download");
      return [file];
    });
    vi.mocked(withdrawParticipantQueueItem).mockImplementation(async () => {
      order.push("withdraw");
      return { item: attachmentItem };
    });
    const onRestore = vi.fn();
    const user = userEvent.setup();
    render(<PendingMessageQueue participantID="pt-1" roomID="room-1" t={translate} onRestore={onRestore} />);

    expect(await screen.findByText(attachmentItem.text)).toBeTruthy();
    await user.click(screen.getByRole("button", { name: "撤回" }));

    await waitFor(() => expect(onRestore).toHaveBeenCalledWith(attachmentItem, [file], null));
    // The blob is only reachable while the pending row references it, so the
    // download has to happen before the withdraw deletes that row.
    expect(order).toEqual(["download", "withdraw"]);
  });

  it("keeps the queued item when the composer draft replacement is declined", async () => {
    vi.mocked(getParticipantQueue).mockResolvedValue({ participant_id: "pt-1", items: [item] });
    vi.mocked(withdrawParticipantQueueItem).mockClear();
    const onBeforeRestore = vi.fn(() => ({ needsConfirmation: true, capturedDraft: null }));
    const user = userEvent.setup();
    render(
      <PendingMessageQueue participantID="pt-1" roomID="room-1" t={translate} onBeforeRestore={onBeforeRestore} />,
    );

    expect(await screen.findByText(item.text)).toBeTruthy();
    await user.click(screen.getByRole("button", { name: "撤回" }));

    expect(onBeforeRestore).toHaveBeenCalledWith(item);
    expect(withdrawParticipantQueueItem).not.toHaveBeenCalled();
    expect(
      screen.getByText("输入框已有内容（包括已添加的附件）。撤回后将用它替换当前草稿和附件，是否继续？"),
    ).toBeTruthy();
    await user.click(screen.getByRole("button", { name: "取消" }));
    expect(
      screen.queryByText("输入框已有内容（包括已添加的附件）。撤回后将用它替换当前草稿和附件，是否继续？"),
    ).toBeNull();
    expect(screen.getByText(item.text)).toBeTruthy();
  });

  it("withdraws after the inline replacement confirmation", async () => {
    vi.mocked(getParticipantQueue).mockResolvedValue({ participant_id: "pt-1", items: [item] });
    vi.mocked(withdrawParticipantQueueItem).mockClear();
    vi.mocked(withdrawParticipantQueueItem).mockResolvedValue({ item });
    const onRestore = vi.fn();
    const user = userEvent.setup();
    render(
      <PendingMessageQueue
        participantID="pt-1"
        roomID="room-1"
        t={translate}
        onRestore={onRestore}
        onBeforeRestore={() => ({ needsConfirmation: true, capturedDraft: null })}
      />,
    );

    expect(await screen.findByText(item.text)).toBeTruthy();
    await user.click(screen.getByRole("button", { name: "撤回" }));
    expect(withdrawParticipantQueueItem).not.toHaveBeenCalled();
    await user.click(screen.getByRole("button", { name: "替换并撤回" }));

    await waitFor(() => expect(withdrawParticipantQueueItem).toHaveBeenCalledWith("pt-1", "room-1", "", "message-1"));
    await waitFor(() => expect(onRestore).toHaveBeenCalledWith(item, [], null));
  });

  it("hands each withdrawal its own draft snapshot when two overlap", async () => {
    const itemA = { ...item, id: "message-a", text: "first queued message" };
    const itemB = { ...item, id: "message-b", text: "second queued message" };
    const draftA = { content: [{ type: "text", text: "typed before A" }], attachments: [] };
    const draftB = { content: [{ type: "text", text: "typed before B" }], attachments: [] };
    const onRestore = vi.fn();

    // A's withdraw stays in flight while the second panel mounts and withdraws B,
    // which is what a remount during the attachment download looks like.
    let releaseA: (() => void) | undefined;
    const pendingA = new Promise<{ item: typeof itemA }>((resolve) => {
      releaseA = () => resolve({ item: itemA });
    });
    vi.mocked(getParticipantQueue).mockResolvedValueOnce({ participant_id: "pt-1", items: [itemA] });
    vi.mocked(withdrawParticipantQueueItem).mockReturnValueOnce(pendingA);

    const user = userEvent.setup();
    const first = render(
      <PendingMessageQueue
        participantID="pt-1"
        roomID="room-1"
        t={translate}
        onRestore={onRestore}
        onBeforeRestore={() => ({ needsConfirmation: false, capturedDraft: draftA })}
      />,
    );
    expect(await screen.findByText(itemA.text)).toBeTruthy();
    await user.click(screen.getByRole("button", { name: "撤回" }));
    first.unmount();

    vi.mocked(getParticipantQueue).mockResolvedValueOnce({ participant_id: "pt-1", items: [itemB] });
    vi.mocked(withdrawParticipantQueueItem).mockResolvedValueOnce({ item: itemB });
    render(
      <PendingMessageQueue
        participantID="pt-1"
        roomID="room-1"
        t={translate}
        onRestore={onRestore}
        onBeforeRestore={() => ({ needsConfirmation: true, capturedDraft: draftB })}
      />,
    );
    expect(await screen.findByText(itemB.text)).toBeTruthy();
    await user.click(screen.getByRole("button", { name: "撤回" }));
    await user.click(screen.getByRole("button", { name: "替换并撤回" }));
    await waitFor(() => expect(onRestore).toHaveBeenCalledWith(itemB, [], draftB));

    await act(async () => {
      releaseA?.();
      await pendingA;
    });

    // A must compare against the draft its own confirmation captured, not B's.
    await waitFor(() => expect(onRestore).toHaveBeenCalledWith(itemA, [], draftA));
    expect(onRestore.mock.calls.filter((call) => call[0].id === itemA.id)).toEqual([[itemA, [], draftA]]);
  });

  it("does not show another room's backlog", async () => {
    vi.mocked(getParticipantQueue).mockResolvedValue({
      participant_id: "pt-1",
      items: [{ ...item, room_id: "room-2" }],
    });
    const { container } = render(<PendingMessageQueue participantID="pt-1" roomID="room-1" t={translate} />);

    await waitFor(() => expect(getParticipantQueue).toHaveBeenCalled());
    expect(container.querySelector("section")).toBeNull();
  });

  it("does not show another thread's backlog", async () => {
    vi.mocked(getParticipantQueue).mockResolvedValue({
      participant_id: "pt-1",
      items: [{ ...item, thread_root_id: "other-root" }],
    });
    const { container } = render(
      <PendingMessageQueue participantID="pt-1" roomID="room-1" threadRootID="root" t={translate} />,
    );

    await waitFor(() => expect(getParticipantQueue).toHaveBeenCalled());
    expect(container.querySelector("section")).toBeNull();
  });

  it("uses the thread layout only when inThread is set", async () => {
    vi.mocked(getParticipantQueue).mockResolvedValue({ participant_id: "pt-1", items: [item] });
    render(<PendingMessageQueue participantID="pt-1" roomID="room-1" t={translate} inThread />);

    const panel = await screen.findByLabelText("pendingMessages");
    expect(panel.className).toContain(styles.threadPanel);
    expect(panel.className).not.toContain(styles.mainPanel);
  });

  it("uses the main layout by default", async () => {
    vi.mocked(getParticipantQueue).mockResolvedValue({ participant_id: "pt-1", items: [item] });
    render(<PendingMessageQueue participantID="pt-1" roomID="room-1" t={translate} />);

    const panel = await screen.findByLabelText("pendingMessages");
    expect(panel.className).toContain(styles.mainPanel);
    expect(panel.className).not.toContain(styles.threadPanel);
  });

  it("keeps the item and explains when the turn already started", async () => {
    vi.mocked(getParticipantQueue).mockResolvedValue({ participant_id: "pt-1", items: [item] });
    vi.mocked(withdrawParticipantQueueItem).mockRejectedValue({ status: 409, message: "queue_item_active" });
    const user = userEvent.setup();
    render(<PendingMessageQueue participantID="pt-1" roomID="room-1" t={translate} />);

    expect(await screen.findByText(item.text)).toBeTruthy();
    await user.click(screen.getByRole("button", { name: "撤回" }));

    expect(await screen.findByText("pendingMessageAlreadyStarted")).toBeTruthy();
    expect(screen.getByText(item.text)).toBeTruthy();
  });

  it("keeps the item and explains when it is held by another operation", async () => {
    vi.mocked(getParticipantQueue).mockResolvedValue({ participant_id: "pt-1", items: [item] });
    vi.mocked(withdrawParticipantQueueItem).mockRejectedValue({ status: 409, message: "queue_item_held" });
    const user = userEvent.setup();
    render(<PendingMessageQueue participantID="pt-1" roomID="room-1" t={translate} />);

    expect(await screen.findByText(item.text)).toBeTruthy();
    await user.click(screen.getByRole("button", { name: "撤回" }));

    expect(await screen.findByText("pendingMessageHeld")).toBeTruthy();
    expect(screen.getByText(item.text)).toBeTruthy();
  });

  it("keeps the panel visible when a configuration lookup returns 404", async () => {
    vi.mocked(getParticipantQueue).mockResolvedValue({ participant_id: "pt-1", items: [item] });
    vi.mocked(withdrawParticipantQueueItem).mockRejectedValue({ status: 404, message: "participant not found" });
    const user = userEvent.setup();
    render(<PendingMessageQueue participantID="pt-1" roomID="room-1" t={translate} />);

    expect(await screen.findByText(item.text)).toBeTruthy();
    await user.click(screen.getByRole("button", { name: "撤回" }));

    expect(await screen.findByText("pendingMessageWithdrawFailed")).toBeTruthy();
    expect(screen.getByText(item.text)).toBeTruthy();
  });

  it("explains when another window already promoted the item", async () => {
    vi.mocked(getParticipantQueue).mockResolvedValue({ participant_id: "pt-1", items: [item] });
    vi.mocked(withdrawParticipantQueueItem).mockRejectedValue({ status: 409, message: "queue_item_promoting" });
    const user = userEvent.setup();
    render(<PendingMessageQueue participantID="pt-1" roomID="room-1" t={translate} />);

    expect(await screen.findByText(item.text)).toBeTruthy();
    await user.click(screen.getByRole("button", { name: "撤回" }));

    expect(await screen.findByText("pendingMessagePromoting")).toBeTruthy();
  });

  it("removes the row when the queue item disappeared on the server", async () => {
    vi.mocked(getParticipantQueue).mockResolvedValue({ participant_id: "pt-1", items: [item] });
    vi.mocked(deleteParticipantQueueItem).mockRejectedValue({ status: 404, message: "queue_item_not_found" });
    const user = userEvent.setup();
    render(<PendingMessageQueue participantID="pt-1" roomID="room-1" t={translate} />);

    expect(await screen.findByText(item.text)).toBeTruthy();
    await user.click(screen.getByRole("button", { name: "删除" }));

    await waitFor(() => expect(screen.queryByText(item.text)).toBeNull());
  });

  it("sends queued work immediately without restoring a draft", async () => {
    vi.mocked(getParticipantQueue).mockResolvedValue({ participant_id: "pt-1", items: [item] });
    vi.mocked(sendParticipantQueueItemNow).mockResolvedValue({ item: { ...item, state: "promoting" } });
    const onRestore = vi.fn();
    const user = userEvent.setup();
    render(<PendingMessageQueue participantID="pt-1" roomID="room-1" t={translate} onRestore={onRestore} />);

    expect(await screen.findByText(item.text)).toBeTruthy();
    await user.click(screen.getByRole("button", { name: "立即发送" }));

    expect(screen.queryByRole("dialog")).toBeNull();
    expect(sendParticipantQueueItemNow).toHaveBeenCalledTimes(1);
    await waitFor(() => expect(sendParticipantQueueItemNow).toHaveBeenCalledWith("pt-1", "room-1", "", "message-1"));
    expect(screen.queryByText(item.text)).toBeNull();
    expect(onRestore).not.toHaveBeenCalled();
  });

  it.each(["", "thread-1"])(
    "only offers expansion when the text exceeds the available width (thread=%s)",
    async (threadRootID) => {
      const user = userEvent.setup();
      const entry = { ...item, thread_root_id: threadRootID, text: "Review the report" };
      vi.mocked(getParticipantQueue).mockResolvedValue({ participant_id: "pt-1", items: [entry] });
      let resize = () => {};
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
      try {
        render(
          <PendingMessageQueue
            participantID="pt-1"
            roomID="room-1"
            threadRootID={threadRootID}
            inThread={Boolean(threadRootID)}
            t={translate}
          />,
        );
        const label = await screen.findByText(entry.text);
        const host = label.parentElement!;
        let width = 120;
        Object.defineProperty(host, "clientWidth", { get: () => width });
        const measure = () => {
          Object.defineProperty(screen.getByText(entry.text), "scrollWidth", { configurable: true, value: 120 });
          act(() => resize());
        };
        measure();
        expect(host.querySelector("summary,svg")).toBeNull();
        await user.click(label);
        expect(host.querySelector("details")).toBeNull();
        width = 80;
        measure();
        await user.click(screen.getByText(entry.text));
        expect(host.querySelector("details")?.open).toBe(true);
        measure();
        expect(host.querySelector("details")?.open).toBe(true);
        width = 120;
        measure();
        expect(host.querySelector("summary,svg")).toBeNull();
      } finally {
        vi.unstubAllGlobals();
      }
    },
  );

  it.each(["", "thread-1"])(
    "sends and retries the selected long message in one click per action (thread=%s)",
    async (threadRootID) => {
      const prefix = "same beginning ".repeat(100);
      const first = { ...item, thread_root_id: threadRootID, text: prefix + "A" };
      const second = { ...item, thread_root_id: threadRootID, id: "message-2", text: prefix + "B" };
      const load = vi.mocked(getParticipantQueue).mockResolvedValue({ participant_id: "pt-1", items: [first, second] });
      const send = vi
        .mocked(sendParticipantQueueItemNow)
        .mockClear()
        .mockRejectedValueOnce({ status: 504, message: "turn_stop_timed_out" })
        .mockResolvedValueOnce({ item: second });
      const user = userEvent.setup();
      const interval = vi.spyOn(window, "setInterval");
      render(
        <PendingMessageQueue
          participantID="pt-1"
          roomID="room-1"
          threadRootID={threadRootID}
          inThread={Boolean(threadRootID)}
          t={translate}
        />,
      );
      const poll = interval.mock.calls.find(([, ms]) => ms === 2000)?.[0];
      interval.mockRestore();
      if (typeof poll !== "function") throw new Error("Missing queue poll");
      await screen.findByText(second.text);
      await user.click(screen.getAllByRole("button", { name: "立即发送" })[1]);
      expect(send).toHaveBeenCalledWith("pt-1", "room-1", threadRootID, second.id);
      expect(screen.queryByRole("dialog")).toBeNull();
      expect((await screen.findByRole("alert")).textContent).toBe("pendingMessageStopTimedOut");
      load.mockClear();
      await act(async () => {
        poll();
      });
      expect(load).toHaveBeenCalled();
      expect(screen.getByRole("alert").textContent).toBe("pendingMessageStopTimedOut");
      await user.click(screen.getByRole("button", { name: "pendingRetrySend" }));
      expect(screen.queryByRole("dialog")).toBeNull();
      expect(send.mock.calls).toEqual(Array(2).fill(["pt-1", "room-1", threadRootID, second.id]));
      expect(screen.queryByRole("alert")).toBeNull();
      expect(screen.queryByText(second.text)).toBeNull();
      expect(screen.getByText(first.text)).toBeTruthy();
    },
  );

  it("deletes queued work without restoring a draft", async () => {
    vi.mocked(getParticipantQueue).mockResolvedValue({ participant_id: "pt-1", items: [item] });
    vi.mocked(deleteParticipantQueueItem).mockResolvedValue(undefined);
    const onRestore = vi.fn();
    const user = userEvent.setup();
    render(<PendingMessageQueue participantID="pt-1" roomID="room-1" t={translate} onRestore={onRestore} />);

    expect(await screen.findByText(item.text)).toBeTruthy();
    await user.click(screen.getByRole("button", { name: "删除" }));

    await waitFor(() => expect(deleteParticipantQueueItem).toHaveBeenCalledWith("pt-1", "room-1", "", "message-1"));
    expect(screen.queryByText(item.text)).toBeNull();
    expect(onRestore).not.toHaveBeenCalled();
  });

  it("paints a freshly queued item before the next poll and keeps demo action order", async () => {
    vi.mocked(getParticipantQueue).mockResolvedValue({ participant_id: "pt-1", items: [] });
    render(<PendingMessageQueue participantID="pt-1" roomID="room-1" t={translate} />);

    await waitFor(() => expect(getParticipantQueue).toHaveBeenCalled());
    expect(screen.queryByText("fresh outbox row")).toBeNull();

    act(() => {
      announcePendingQueueItem("pt-1", { ...item, id: "message-2", text: "fresh outbox row" });
    });

    expect(await screen.findByText("fresh outbox row")).toBeTruthy();
    expect(screen.getByText("当前任务结束后按顺序发送")).toBeTruthy();
    expect(screen.getAllByRole("button").map((button) => button.textContent)).toEqual(["撤回", "删除", "立即发送"]);
  });

  it("keeps freshly queued messages in send order", async () => {
    vi.mocked(getParticipantQueue).mockResolvedValue({ participant_id: "pt-1", items: [] });
    render(<PendingMessageQueue participantID="pt-1" roomID="room-1" t={translate} />);

    await waitFor(() => expect(getParticipantQueue).toHaveBeenCalled());
    act(() => {
      announcePendingQueueItem("pt-1", { ...item, id: "message-1", text: "first outbox row" });
      announcePendingQueueItem("pt-1", { ...item, id: "message-2", text: "second outbox row" });
    });

    await screen.findByText("second outbox row");
    expect(screen.getAllByRole("listitem").map((row) => row.querySelector(`.${styles.text}`)?.textContent)).toEqual([
      "first outbox row",
      "second outbox row",
    ]);
  });

  it("shows a bridge-buffered item without offering queue actions", async () => {
    const buffered = { ...item, id: "message-buffered", text: "buffered in bridge", read_only: true };
    vi.mocked(getParticipantQueue).mockResolvedValue({ participant_id: "pt-1", items: [buffered] });
    render(<PendingMessageQueue participantID="pt-1" roomID="room-1" t={translate} />);

    expect(await screen.findByText("buffered in bridge")).toBeTruthy();
    expect(screen.getByText("等待智能体接入，暂不可操作")).toBeTruthy();
    for (const name of ["撤回", "删除", "立即发送"]) {
      expect((screen.getByRole("button", { name }) as HTMLButtonElement).disabled).toBe(true);
    }
  });
});
