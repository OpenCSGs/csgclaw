import { act, renderHook } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { fetchBrowserSessions, type BrowserSession } from "@/api/browser";
import { useRoomBrowsers } from "./useRoomBrowsers";

vi.mock("@/api/browser", () => ({ fetchBrowserSessions: vi.fn() }));

afterEach(() => vi.useRealTimers());

it("keeps unchanged inventories stable and still publishes browser changes and recovery", async () => {
  vi.useFakeTimers();
  const browser: BrowserSession = {
    id: "browser",
    room_id: "room",
    url: "https://example.test/",
    title: "Example",
    revision: 1,
    width: 800,
    height: 600,
    can_go_back: false,
    can_go_forward: false,
  };
  const fetch = vi.mocked(fetchBrowserSessions);
  fetch
    .mockResolvedValueOnce([])
    .mockResolvedValueOnce([])
    .mockResolvedValueOnce([browser])
    .mockResolvedValueOnce([{ ...browser }])
    .mockResolvedValueOnce([{ ...browser, url: "https://example.test/next", revision: 2 }])
    .mockRejectedValueOnce(new Error("offline"))
    .mockRejectedValueOnce(new Error("still offline"))
    .mockResolvedValueOnce([{ ...browser, url: "https://example.test/next", revision: 2 }])
    .mockResolvedValueOnce([]);
  const poll = () => act(() => vi.advanceTimersByTimeAsync(2000));
  const { result } = renderHook(() => useRoomBrowsers("room"));
  await act(async () => {});
  const empty = result.current;
  expect(empty.data).toEqual([]);

  await poll();
  expect(result.current).toBe(empty);

  await poll();
  const opened = result.current;
  expect(opened.data).toEqual([browser]);

  await poll();
  expect(result.current).toBe(opened);

  await poll();
  const navigated = result.current;
  expect(navigated.data?.[0]?.url).toBe("https://example.test/next");

  await poll();
  const offline = result.current;
  expect(offline.error).toBe(true);
  expect(offline.data).toBe(navigated.data);

  await poll();
  expect(result.current).toBe(offline);

  await poll();
  expect(result.current.error).toBeFalsy();
  expect(result.current.data).toEqual(navigated.data);

  await poll();
  expect(result.current.data).toEqual([]);
  expect(fetch).toHaveBeenCalledTimes(9);
});
