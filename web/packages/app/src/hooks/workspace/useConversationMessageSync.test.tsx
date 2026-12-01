import { act, renderHook } from "@testing-library/react";
import { useCallback, useState } from "react";
import { fetchMessageOutline, fetchTranscriptPage } from "@/api/im";
import type { IMData, IMMessage } from "@/models/conversations";
import { useConversationMessageSync } from "./useConversationMessageSync";

vi.mock("@/api/im", () => ({ fetchMessageOutline: vi.fn().mockResolvedValue([]), fetchTranscriptPage: vi.fn() }));
const fetchMessages = vi.fn<() => Promise<IMMessage[]>>();
const message = (id: string): IMMessage => ({ id, sender_id: "agent", content: id });
function setup() {
  return renderHook(
    ({ roomID }) => {
      const [data, setData] = useState<IMData | null>({
        users: [],
        rooms: ["one", "two"].map((id) => ({ id, members: [], messages: [] })),
      });
      const update = useCallback((value: Parameters<typeof setData>[0]) => setData(value), []);
      const sync = useConversationMessageSync(
        roomID,
        update,
        data?.rooms.find((room) => room.id === roomID),
      );
      return { data, setData, ...sync };
    },
    { initialProps: { roomID: "one" } },
  );
}
beforeEach(() => {
  vi.useFakeTimers();
  fetchMessages.mockReset().mockResolvedValue([]);
  vi.mocked(fetchTranscriptPage)
    .mockReset()
    .mockImplementation(async () => ({
      messages: await fetchMessages(),
      has_more: false,
      etag: '"test"',
    }));
});
afterEach(() => vi.useRealTimers());

it("recovers the first prompt and later replies without SSE, preserving messages received during a fetch", async () => {
  fetchMessages.mockResolvedValueOnce([message("prompt")]);
  const { result, unmount } = setup();
  await act(async () => {});
  expect(result.current.data?.rooms[0].messages.map((item) => item.id)).toEqual(["prompt"]);
  let finish!: (messages: IMMessage[]) => void;
  fetchMessages.mockImplementationOnce(
    () =>
      new Promise((resolve) => {
        finish = resolve;
      }),
  );
  await act(async () => {
    await vi.advanceTimersByTimeAsync(30000);
  });
  act(() =>
    result.current.setData(
      (data) =>
        data && {
          ...data,
          rooms: data.rooms.map((room) =>
            room.id === "one" ? { ...room, messages: [...room.messages, message("live")] } : room,
          ),
        },
    ),
  );
  await act(async () => {
    finish([message("prompt"), message("reply")]);
  });
  expect(result.current.data?.rooms[0].messages.map((item) => item.id)).toEqual(["prompt", "reply", "live"]);
  unmount();
  await act(async () => {
    await vi.advanceTimersByTimeAsync(4000);
  });
  expect(fetchMessages).toHaveBeenCalledTimes(2);
});

it("ignores a late response after switching rooms and retries after a transient error", async () => {
  let resolve!: (messages: IMMessage[]) => void;
  fetchMessages.mockImplementationOnce(
    () =>
      new Promise((done) => {
        resolve = done;
      }),
  );
  const { result, rerender } = setup();
  fetchMessages.mockRejectedValueOnce(new Error("offline"));
  rerender({ roomID: "two" });
  await act(async () => {
    resolve([message("old")]);
  });
  expect(result.current.data?.rooms[0].messages).toEqual([]);
  fetchMessages.mockResolvedValueOnce([message("recovered")]);
  await act(async () => {
    await vi.advanceTimersByTimeAsync(30000);
  });
  expect(result.current.data?.rooms[1].messages[0].id).toBe("recovered");
});

it("advances a single reply from running to completed without letting stale snapshots rewind it", async () => {
  const progress = (revision: number, status: string): IMMessage => ({
    ...message("turn"),
    content: status === "completed" ? "Full reply" : "",
    metadata: {
      csgclaw: {
        turn_progress: {
          id: "turn",
          revision,
          status,
          started_at: "2026-10-21T00:00:00Z",
          items: [],
        },
      },
    },
  });
  fetchMessages.mockResolvedValueOnce([progress(1, "running")]);
  const { result } = setup();
  await act(async () => {});
  expect(result.current.data?.rooms[0].messages[0].content).toBe("");
  fetchMessages.mockResolvedValueOnce([progress(3, "completed")]);
  await act(async () => {
    await vi.advanceTimersByTimeAsync(30000);
  });
  expect(result.current.data?.rooms[0].messages).toHaveLength(1);
  expect(result.current.data?.rooms[0].messages[0].content).toBe("Full reply");
  fetchMessages.mockResolvedValueOnce([progress(2, "running")]);
  await act(async () => {
    await vi.advanceTimersByTimeAsync(30000);
  });
  expect(result.current.data?.rooms[0].messages[0].content).toBe("Full reply");
});

it("discards a snapshot from before a clear and continues syncing new replies", async () => {
  let finish!: (messages: IMMessage[]) => void;
  fetchMessages.mockImplementationOnce(
    () =>
      new Promise((resolve) => {
        finish = resolve;
      }),
  );
  const { result } = setup();
  act(() => {
    result.current.invalidate("one");
    result.current.setData((data) => data && { ...data, rooms: data.rooms.map((room) => ({ ...room, messages: [] })) });
  });
  await act(async () => {
    finish([message("deleted")]);
  });
  expect(result.current.data?.rooms[0].messages).toEqual([]);
  fetchMessages.mockResolvedValueOnce([message("new")]);
  await act(async () => {
    await vi.advanceTimersByTimeAsync(30000);
  });
  expect(result.current.data?.rooms[0].messages.map((item) => item.id)).toEqual(["new"]);
});

it("restores server order when an older message was missed by SSE", async () => {
  fetchMessages.mockResolvedValueOnce([]);
  const { result } = setup();
  await act(async () => {});
  act(() =>
    result.current.setData(
      (data) =>
        data && {
          ...data,
          rooms: data.rooms.map((room) => (room.id === "one" ? { ...room, messages: [message("newer")] } : room)),
        },
    ),
  );
  fetchMessages.mockResolvedValueOnce([message("older"), message("newer")]);
  await act(async () => {
    await vi.advanceTimersByTimeAsync(30000);
  });
  expect(result.current.data?.rooms[0].messages.map((item) => item.id)).toEqual(["older", "newer"]);
});

it("retains a live thread update but accepts a lower count on the following poll", async () => {
  const root = { ...message("root"), thread: { root_id: "root", reply_count: 1 } };
  fetchMessages.mockResolvedValueOnce([root]);
  const { result } = setup();
  await act(async () => {});
  let finish!: (messages: IMMessage[]) => void;
  fetchMessages.mockImplementationOnce(
    () =>
      new Promise((resolve) => {
        finish = resolve;
      }),
  );
  await act(async () => {
    await vi.advanceTimersByTimeAsync(30000);
  });
  act(() =>
    result.current.setData(
      (current) =>
        current && {
          ...current,
          rooms: current.rooms.map((room) =>
            room.id === "one"
              ? { ...room, messages: [{ ...root, thread: { root_id: "root", reply_count: 2 } }] }
              : room,
          ),
        },
    ),
  );
  await act(async () => {
    finish([root]);
  });
  expect(result.current.data?.rooms[0].messages[0].thread?.reply_count).toBe(2);
  fetchMessages.mockResolvedValueOnce([root]);
  await act(async () => {
    await vi.advanceTimersByTimeAsync(30000);
  });
  expect(result.current.data?.rooms[0].messages[0].thread?.reply_count).toBe(1);
});

it("globally invalidates old snapshots on participant deletion and resumes with authoritative state", async () => {
  let finish!: (messages: IMMessage[]) => void;
  fetchMessages.mockImplementationOnce(
    () =>
      new Promise((resolve) => {
        finish = resolve;
      }),
  );
  const { result } = setup();
  act(() => result.current.invalidate());
  await act(async () => {
    finish([message("deleted-user-message")]);
  });
  expect(result.current.data?.rooms[0].messages).toEqual([]);
  fetchMessages.mockResolvedValueOnce([message("remaining-user-message")]);
  await act(async () => {
    await vi.advanceTimersByTimeAsync(30000);
  });
  expect(result.current.data?.rooms[0].messages.map((item) => item.id)).toEqual(["remaining-user-message"]);
});

it("converges to an empty transcript after missing a room clear event", async () => {
  fetchMessages.mockResolvedValueOnce([message("old")]);
  const { result } = setup();
  await act(async () => {});
  expect(result.current.data?.rooms[0].messages).toHaveLength(1);
  fetchMessages.mockResolvedValue([]);
  await act(async () => {
    await vi.advanceTimersByTimeAsync(30000);
  });
  expect(result.current.data?.rooms[0].messages).toEqual([]);
  await act(async () => {
    await vi.advanceTimersByTimeAsync(30000);
  });
  expect(result.current.data?.rooms[0].messages).toEqual([]);
});

it("checks only mounted pages, sends their validators and waits while hidden", async () => {
  const api = vi.mocked(fetchTranscriptPage);
  const sameTime = (id: string) => ({ ...message(id), created_at: "2026-11-30T09:00:00Z" });
  api.mockResolvedValueOnce({ messages: [sameTime("recent")], etag: '"new"', has_more: true });
  const { result } = setup();
  await act(async () => {});
  expect(result.current.hasOlder).toBe(true);
  await act(async () => {
    await vi.advanceTimersByTimeAsync(10000);
  });
  expect(api).toHaveBeenCalledTimes(1);
  api.mockResolvedValueOnce({ messages: [sameTime("old")], etag: '"old"', has_more: false });
  await act(async () => {
    await result.current.loadOlder();
  });
  expect(result.current.data?.rooms[0].messages.map((m) => m.id)).toEqual(["old", "recent"]);
  const original = result.current.data;
  api.mockResolvedValue(null);
  await act(async () => {
    await vi.advanceTimersByTimeAsync(30000);
  });
  expect(api).toHaveBeenCalledTimes(3);
  expect(api.mock.calls.at(-1)?.slice(0, 3)).toEqual(["one", "", '"new"']);
  const hidden = vi.spyOn(document, "hidden", "get").mockReturnValue(true);
  try {
    document.dispatchEvent(new Event("visibilitychange"));
    await act(async () => {
      await vi.advanceTimersByTimeAsync(60000);
    });
    expect(api).toHaveBeenCalledTimes(3);
    hidden.mockReturnValue(false);
    await act(async () => {
      document.dispatchEvent(new Event("visibilitychange"));
    });
    expect(api.mock.calls.slice(3).map((args) => args.slice(0, 3))).toEqual([
      ["one", "", '"new"'],
      ["one", "recent", '"old"'],
    ]);
    expect(result.current.data).toBe(original);
  } finally {
    hidden.mockRestore();
  }
});

it("loads the full-room outline without fetching older bodies or repeating the outline on an idle check", async () => {
  const entries = [{ id: "earliest", sender_id: "human", created_at: "2026-01-01", label: "Old prompt" }];
  const api = vi.mocked(fetchTranscriptPage);
  vi.mocked(fetchMessageOutline).mockClear().mockResolvedValue(entries);
  api.mockResolvedValueOnce({ messages: [message("tail")], has_more: true, etag: '"tail"' }).mockResolvedValue(null);
  const { result } = setup();
  await act(async () => {});
  expect(result.current.outline).toEqual(entries);
  expect(result.current.data?.rooms[0].messages.map((m) => m.id)).toEqual(["tail"]);
  await act(() => vi.advanceTimersByTimeAsync(30000));
  expect(fetchMessageOutline).toHaveBeenCalledTimes(1);
  expect(api.mock.calls.map((args) => args[1])).toEqual(["", ""]);
  act(() => result.current.invalidate("one", true));
  expect(result.current.outline).toBeUndefined();
  expect(result.current.hasOlder).toBe(false);
});
