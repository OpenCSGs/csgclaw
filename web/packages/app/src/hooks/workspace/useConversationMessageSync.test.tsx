import { act, renderHook } from "@testing-library/react";
import { useCallback, useState } from "react";
import { fetchMessageOutline, fetchTranscriptPage } from "@/api/im";
import { applyIMEvent, type IMData, type IMMessage } from "@/models/conversations";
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

// Model the server's exclusive cursor, chronological order and conditional response.
async function openPagedRoom(count: number) {
  const row = (i: number) => ({ ...message(String(i)), created_at: new Date(1_700_000_000_000 + i).toISOString() });
  const rows = Array.from({ length: count }, (_, i) => row(i + 1));
  const requests: { before: string; returned: number }[] = [];
  vi.mocked(fetchTranscriptPage).mockImplementation(async (_room, before, etag) => {
    const end = before ? rows.findIndex((m) => m.id === before) : rows.length;
    if (end < 0) return { messages: [], cursor_missing: true, has_more: false, etag: "" };
    const start = Math.max(0, end - 50);
    const messages = rows.slice(start, end);
    const tag = JSON.stringify(messages);
    requests.push({ before, returned: etag === tag ? 0 : messages.length });
    return etag === tag ? null : { messages, etag: tag, has_more: start > 0 };
  });
  const { result } = setup();
  await act(async () => {});
  const push = (m: IMMessage, operation?: "update" | "move") =>
    act(() => {
      result.current.recordDelivery("one", m, operation === "move");
      result.current.setData((d) =>
        applyIMEvent(d, { type: "message.created", room_id: "one", message: m, message_operation: operation }),
      );
    });
  return { rows, row, requests, push, result, ids: () => result.current.data!.rooms[0].messages.map((m) => m.id) };
}

it("keeps the first visible message when a new delivery shifts the latest page", async () => {
  const h = await openPagedRoom(110);
  h.rows.push(h.row(111));
  h.push(h.row(111));
  await act(() => vi.advanceTimersByTimeAsync(30000));
  expect(h.ids()).toEqual(h.rows.slice(60).map((m) => m.id));
});

it("checks one page on a new delivery after loading ten, then revalidates the original historical cursors", async () => {
  const h = await openPagedRoom(601);
  for (let i = 1; i < 10; i++)
    await act(async () => {
      await h.result.current.loadOlder();
    });
  const before = h.ids();
  expect(before).toHaveLength(500);
  h.requests.length = 0;
  h.rows.push(h.row(602));
  h.push(h.row(602));
  await act(() => vi.advanceTimersByTimeAsync(30000));
  expect(h.requests).toEqual([{ before: "", returned: 50 }]);
  expect(h.ids()).toEqual([...before, "602"]);
  h.requests.length = 0;
  await act(async () => {
    await h.result.current.refresh();
  });
  expect(h.requests).toContainEqual({ before: "552", returned: 0 });
  expect(h.ids()).toEqual([...before, "602"]);
});

it("bridges missed head pages until the old and new windows meet", async () => {
  const h = await openPagedRoom(110);
  for (let i = 111; i <= 231; i++) h.rows.push(h.row(i));
  await act(() => vi.advanceTimersByTimeAsync(30000));
  expect(h.ids()).toEqual(h.rows.slice(60).map((m) => m.id));
  expect(h.requests.slice(1).map((r) => r.before)).toEqual(["", "182", "132"]);
});

it("places a previously unseen edit at its server position and keeps explicit moves at the end", async () => {
  const h = await openPagedRoom(100);
  h.rows[9] = { ...h.rows[9], content: "edited" };
  h.push(h.rows[9], "update");
  expect(h.ids()).not.toContain("10");
  await act(async () => {
    await h.result.current.loadOlder();
  });
  expect(h.ids()).toEqual(h.rows.map((m) => m.id));
  expect(h.result.current.data!.rooms[0].messages[9].content).toBe("edited");
  h.push(h.rows[9], "move");
  expect(h.ids().at(-1)).toBe("10");
});

it("keeps an in-flight edit when an older page arrives with stale content", async () => {
  const h = await openPagedRoom(100);
  const stale = h.rows.slice(0, 50);
  let release!: () => void;
  vi.mocked(fetchTranscriptPage).mockImplementationOnce(async () => {
    await new Promise<void>((resolve) => {
      release = resolve;
    });
    return { has_more: false, messages: stale, etag: "older" };
  });
  const load = h.result.current.loadOlder();
  await act(async () => {});
  h.push({ ...h.row(10), content: "edited during fetch" }, "update");
  expect(h.ids()).not.toContain("10");
  release();
  await act(async () => {
    await load;
  });
  expect(h.ids()).toEqual(h.rows.map((m) => m.id));
  expect(h.result.current.data!.rooms[0].messages[9].content).toBe("edited during fetch");
});

it("revalidates missed edits on the original historical cursor after reconnect", async () => {
  const h = await openPagedRoom(180);
  await act(async () => {
    await h.result.current.loadOlder();
  });
  h.rows.push(h.row(181));
  await act(() => vi.advanceTimersByTimeAsync(30000));
  h.rows[87] = { ...h.rows[87], content: "changed while disconnected" };
  await act(async () => {
    await h.result.current.refresh();
  });
  expect(h.ids()).toEqual(h.rows.slice(80).map((m) => m.id));
  expect(h.result.current.data!.rooms[0].messages.find((m) => m.id === "88")?.content).toBe(
    "changed while disconnected",
  );
});

it("recovers to the next visible ID when the oldest cursor was deleted", async () => {
  const h = await openPagedRoom(230);
  await act(async () => {
    await h.result.current.loadOlder();
  });
  expect(h.ids()[0]).toBe("131");
  h.rows.splice(130, 1);
  await act(async () => {
    await h.result.current.loadOlder();
  });
  expect(h.ids()).toEqual(h.rows.filter((m) => Number(m.id) >= 132).map((m) => m.id));
  await act(async () => {
    await h.result.current.loadOlder();
  });
  expect(h.ids()[0]).toBe("81");
});

it("formats each directory page before merging it, keeping the latest entries interactive", async () => {
  const entry = (id: string) => ({
    id,
    sender_id: "human",
    created_at: "2026-01-01",
    label: "**Prompt**",
    preview: "[Link](https://example.org)",
  });
  const api = vi.mocked(fetchMessageOutline);
  api
    .mockReset()
    .mockResolvedValueOnce(Array.from({ length: 200 }, (_, i) => entry(String(i))))
    .mockResolvedValueOnce([entry("past")]);
  vi.mocked(fetchTranscriptPage).mockResolvedValueOnce({ messages: [message("tail")], has_more: true, etag: '"tail"' });
  const { result } = setup();
  await act(async () => {});
  expect(result.current.outline).toHaveLength(200);
  expect(result.current.outline?.[0]).toMatchObject({ id: "0", label: "Prompt", preview: "Link" });
  await act(() => vi.advanceTimersByTimeAsync(40));
  expect(api.mock.calls[1]?.[2]).toBe("0");
  expect(result.current.outline).toHaveLength(201);
  expect(result.current.outline?.[0]).toMatchObject({ id: "past", label: "Prompt", preview: "Link" });
  api.mockReset().mockResolvedValue([]);
});
