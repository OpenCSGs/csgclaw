import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { useCallback } from "react";
import { createTranslator } from "@/shared/i18n";
import {
  deleteParticipantQueueMessageRequest,
  dispatchParticipantQueueMessageRequest,
  getParticipantQueueRequest,
  type ParticipantQueueSnapshot,
} from "@/api/participants";
import { composerDraftKey, getComposerDraft, saveComposerDraft } from "@/shared/storage/composerDrafts";
import { usePersistedComposerDraft } from "@/hooks/usePersistedComposerDraft";
import { ParticipantQueuePanel } from "./ParticipantQueuePanel";

vi.mock("@/api/participants", () => ({
  getParticipantQueueRequest: vi.fn(),
  deleteParticipantQueueMessageRequest: vi.fn(),
  dispatchParticipantQueueMessageRequest: vi.fn(),
}));

const t = createTranslator("zh");
const getQueue = vi.mocked(getParticipantQueueRequest);
const deleteMessage = vi.mocked(deleteParticipantQueueMessageRequest);
const dispatch = vi.mocked(dispatchParticipantQueueMessageRequest);

const USER_ID = "user-admin";
const ROOM_ID = "room-1";

function snapshotWith(items: ParticipantQueueSnapshot["items"], running: ParticipantQueueSnapshot["running"] = []) {
  return { participant_id: "pt-worker", running, items };
}

function queued(messageID: string, text: string, position: number): ParticipantQueueSnapshot["items"][number] {
  return {
    message_id: messageID,
    room_id: ROOM_ID,
    text,
    state: "queued",
    position,
    queued_at: new Date().toISOString(),
  };
}

function renderPanel(onRestoreDraft?: (text: string) => void) {
  return render(<ParticipantQueuePanel participantID="pt-worker" onRestoreDraft={onRestoreDraft} t={t} />);
}

// The composer reads the room draft through this hook; a test composer proves
// the withdrawn text really lands in the input box instead of only in storage.
function ComposerHarness({ onRestoreDraft }: { onRestoreDraft: (text: string) => void }) {
  return (
    <>
      <ParticipantQueuePanel participantID="pt-worker" onRestoreDraft={onRestoreDraft} t={t} />
      <TestComposer />
    </>
  );
}

function TestComposer() {
  const read = useCallback((stored: Record<string, unknown>) => {
    const segments = Array.isArray(stored.segments) ? stored.segments : [];
    return segments
      .filter((segment): segment is { type: string; text: string } => Boolean(segment) && segment.type === "text")
      .map((segment) => segment.text)
      .join("");
  }, []);
  const serialize = useCallback((text: string) => (text ? { segments: [{ type: "text", text }] } : null), []);
  const { draft } = usePersistedComposerDraft(
    composerDraftKey(USER_ID, ROOM_ID),
    useCallback((stored: Record<string, unknown>) => ({ text: read(stored) }), [read]),
    useCallback((content: { text: string }) => serialize(content.text), [serialize]),
  );
  return <textarea aria-label="composer" value={draft.content.text} readOnly />;
}

function restoreViaComposer(onRestoreDraftRef: { current?: (text: string) => void }) {
  return (text: string) => {
    const key = composerDraftKey(USER_ID, ROOM_ID);
    const existing = getComposerDraft(key);
    const segments = Array.isArray(existing.content.segments) ? existing.content.segments : [];
    saveComposerDraft(key, { segments: [...segments, { type: "text", text }] }, existing.attachments);
    onRestoreDraftRef.current?.(text);
  };
}

describe("ParticipantQueuePanel", () => {
  beforeEach(() => {
    getQueue.mockReset();
    deleteMessage.mockReset();
    dispatch.mockReset();
  });

  it("队列为空时整个面板不渲染", async () => {
    getQueue.mockResolvedValue(snapshotWith([]));
    const { container } = renderPanel();
    await waitFor(() => expect(getQueue).toHaveBeenCalledWith("pt-worker"));
    expect(screen.queryByTestId("participant-queue-panel")).toBeNull();
    expect(container.firstChild).toBeNull();
  });

  it("展开后按 position 顺序列出待发送消息", async () => {
    const user = userEvent.setup();
    getQueue.mockResolvedValue(snapshotWith([queued("m-1", "第一句", 1), queued("m-2", "第二句", 2)]));
    renderPanel();
    const summary = await screen.findByRole("button", { name: /待发送 2/ });
    expect(summary.textContent).toContain("上一轮结束后自动发出，也可以逐条处理");
    await user.click(summary);
    const previews = screen.getAllByText(/第.句/).map((node) => node.textContent);
    expect(previews).toEqual(["第一句", "第二句"]);
  });

  it("撤回调用 DELETE、该行消失，并把原文交回调用方", async () => {
    const user = userEvent.setup();
    const restored: string[] = [];
    getQueue.mockResolvedValue(snapshotWith([queued("m-1", "要撤的", 1), queued("m-2", "留下的", 2)]));
    deleteMessage.mockResolvedValue({ state: "deleted", message_id: "m-1", text: "要撤的", attachments: [] });
    renderPanel((text) => restored.push(text));
    await user.click(await screen.findByRole("button", { name: /待发送 2/ }));
    await user.click(screen.getAllByRole("button", { name: "撤回" })[0]);
    expect(deleteMessage).toHaveBeenCalledWith("pt-worker", "m-1");
    await waitFor(() => expect(screen.queryByText("要撤的")).toBeNull());
    expect(screen.getByText("留下的")).toBeTruthy();
    await waitFor(() => expect(restored).toEqual(["要撤的"]));
  });

  it("删除先确认，确认后同样调用 DELETE 但不回填", async () => {
    const user = userEvent.setup();
    const restored: string[] = [];
    getQueue.mockResolvedValue(snapshotWith([queued("m-1", "要删的", 1)]));
    deleteMessage.mockResolvedValue({ state: "deleted", message_id: "m-1", text: "要删的", attachments: [] });
    renderPanel((text) => restored.push(text));
    await user.click(await screen.findByRole("button", { name: /待发送 1/ }));
    await user.click(screen.getByRole("button", { name: "删除" }));
    expect(deleteMessage).not.toHaveBeenCalled();
    expect(await screen.findByText("删除这条待发送消息？")).toBeTruthy();
    await user.click(within(screen.getByRole("dialog")).getByRole("button", { name: "删除" }));
    await waitFor(() => expect(deleteMessage).toHaveBeenCalledWith("pt-worker", "m-1"));
    await waitFor(() => expect(screen.queryByText("要删的")).toBeNull());
    expect(restored).toEqual([]);
  });

  it("DELETE 返 409 时就地显示原因且行还在", async () => {
    const user = userEvent.setup();
    getQueue.mockResolvedValue(snapshotWith([queued("m-1", "已经开始", 1)]));
    deleteMessage.mockRejectedValue({ status: 409, message: "message_already_dispatched" });
    renderPanel();
    await user.click(await screen.findByRole("button", { name: /待发送 1/ }));
    await user.click(screen.getByRole("button", { name: "撤回" }));
    expect(await screen.findByText("已经开始，无法撤回")).toBeTruthy();
    expect(screen.getByText("已经开始")).toBeTruthy();
  });

  it("有回合在跑时列出立即发送，点击调用 dispatch", async () => {
    const user = userEvent.setup();
    getQueue.mockResolvedValue(
      snapshotWith(
        [queued("m-2", "插队这条", 1)],
        [{ message_id: "m-1", room_id: ROOM_ID, state: "dispatching", position: 0, queued_at: new Date().toISOString() }],
      ),
    );
    dispatch.mockResolvedValue({
      message_id: "m-2",
      room_id: ROOM_ID,
      promoted: true,
      stop_requested: true,
      stop_confirmed: true,
    });
    renderPanel();
    await user.click(await screen.findByRole("button", { name: /待发送 1/ }));
    await user.click(screen.getByRole("button", { name: "立即发送" }));
    expect(dispatch).toHaveBeenCalledWith("pt-worker", "m-2");
    await waitFor(() => expect(screen.queryByText("插队这条")).toBeNull());
  });

  it("撤回之后输入框里真的出现原文，删除之后输入框仍然为空", async () => {
    const user = userEvent.setup();
    getQueue.mockResolvedValue(snapshotWith([queued("m-1", "这句话要回到输入框", 1), queued("m-2", "这句直接删掉", 2)]));
    deleteMessage.mockImplementation(async (_participantID, messageID) => ({
      state: "deleted",
      message_id: messageID,
      text: messageID === "m-1" ? "这句话要回到输入框" : "这句直接删掉",
      attachments: [],
    }));

    const ref: { current?: (text: string) => void } = {};
    render(<ComposerHarness onRestoreDraft={restoreViaComposer(ref)} />);
    const composer = screen.getByLabelText("composer") as HTMLTextAreaElement;
    await user.click(await screen.findByRole("button", { name: /待发送 2/ }));

    await user.click(screen.getAllByRole("button", { name: "撤回" })[0]);
    await waitFor(() => expect(composer.value).toContain("这句话要回到输入框"));

    // 删除 routes through the confirmation, and must not touch the composer.
    const before = composer.value;
    await user.click(screen.getAllByRole("button", { name: "删除" })[0]);
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText("删除这条待发送消息？")).toBeTruthy();
    await user.click(within(dialog).getByRole("button", { name: "删除" }));
    await waitFor(() => expect(deleteMessage).toHaveBeenCalledWith("pt-worker", "m-2"));
    await waitFor(() => expect(screen.queryByText("这句直接删掉")).toBeNull());
    expect(composer.value).toBe(before);
    expect(composer.value).not.toContain("这句直接删掉");
  });
});
