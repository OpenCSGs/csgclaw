import { act, renderHook } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import * as memoryAPI from "@/api/agents";
import { useConversationMemory } from "./useConversationMemory";

afterEach(() => {
  vi.restoreAllMocks();
  vi.useRealTimers();
});

it("keeps identical marks stable, applies changed sources, and ignores older revisions", async () => {
  vi.useFakeTimers();
  let marks: memoryAPI.AgentMemoryMarks = {
    available: true,
    enabled: true,
    revision: 1,
    sources: [{ room_id: "room", message_id: "first" }],
  };
  const fetch = vi.spyOn(memoryAPI, "fetchAgentMemoryMarks").mockImplementation(async () => structuredClone(marks));
  const poll = () => act(() => vi.advanceTimersByTimeAsync(2000));
  const { result } = renderHook(() => useConversationMemory("agent", "room"));
  await act(async () => {});
  const initial = result.current;
  expect(initial.sourceFor({ id: "first", content: "" })).toBe("first");
  const fetches = fetch.mock.calls.length;

  await poll();
  expect(fetch).toHaveBeenCalledTimes(fetches + 1);
  expect(result.current).toBe(initial);

  marks = { ...marks, revision: 2, sources: [{ room_id: "room", message_id: "second" }] };
  await poll();
  expect(fetch).toHaveBeenCalledTimes(fetches + 1);
  await poll(); // Unchanged revisions back off to four seconds.
  expect(fetch).toHaveBeenCalledTimes(fetches + 2);
  const updated = result.current;
  expect(updated.sourceFor({ id: "first", content: "" })).toBe("");
  expect(updated.sourceFor({ id: "second", content: "" })).toBe("second");

  marks = { ...marks, revision: 1, sources: [] };
  await poll();
  expect(result.current).toBe(updated);
});
