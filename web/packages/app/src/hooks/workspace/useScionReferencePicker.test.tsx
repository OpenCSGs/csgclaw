import { createRef, type KeyboardEvent, type ReactNode } from "react";
import { act, renderHook } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, describe, expect, it, vi } from "vitest";
import * as scionRooms from "@/api/scionRooms";
import { roomReference, parseRoomLink } from "@/models/scionRoomReference";
import { useScionReferencePicker, validateScionReferences } from "./useScionReferencePicker";
import { showScionReferenceResults } from "./useScionReferenceSearch";

afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
});

describe("Scion reference suggestions", () => {
  it.each([
    [null, true, 0, undefined, false],
    ["", true, 0, undefined, true],
    ["3", true, 0, undefined, true],
    ["branch:main", true, 0, undefined, true],
    ["你好呀", true, 0, undefined, false],
    ["你好呀", false, 0, undefined, false],
    ["你好呀", false, 1, undefined, true],
    ["你好呀", false, 0, new Error("unavailable"), true],
    ["branch:missing", false, 0, undefined, false],
  ])("determines visibility for %s (loading %s, matches %s)", (query, loading, count, error, visible) => {
    expect(showScionReferenceResults(query, loading, count, error)).toBe(visible);
  });
  it("hides unmatched text, lets Enter through, and reopens for a matching query", async () => {
    vi.useFakeTimers();
    const reference: scionRooms.ScionReference = {
      repository: "acme/demo",
      object_type: "issue",
      object_id: "42",
      label: "issue · #42 · Example",
      url: "https://scion.opencsg.com/acme/demo/issues/42",
    };
    vi.spyOn(scionRooms, "searchScionReferences").mockImplementation(async (_repo, query) => ({
      references: query === "42" ? [reference, { ...reference, object_id: "78" }] : [],
    }));
    const editor = document.createElement("div");
    document.body.append(editor);
    const editorRef = createRef<HTMLElement>();
    editorRef.current = editor;
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={client}>{children}</QueryClientProvider>
    );
    const sync = vi.fn();
    const { result, unmount } = renderHook(
      () =>
        useScionReferencePicker({
          roomID: "room",
          roomRepository: "acme/demo",
          editorRef,
          onSync: sync,
          t: (key) => key,
        }),
      { wrapper },
    );
    const type = (value: string) => {
      editor.textContent = value;
      window.getSelection()!.collapse(editor.firstChild, value.length);
      act(() => result.current.sync());
    };
    type("#你好呀");
    expect(result.current.props.scionReferenceOpen).toBe(false);
    await act(() => vi.advanceTimersByTimeAsync(250));
    expect(result.current.props.scionReferenceOpen).toBe(false);
    const preventDefault = vi.fn();
    expect(
      result.current.onKeyDown({
        key: "Enter",
        shiftKey: false,
        preventDefault,
      } as unknown as KeyboardEvent<HTMLElement>),
    ).toBe(false);
    expect(preventDefault).not.toHaveBeenCalled();
    type("#42");
    expect(result.current.props.scionReferenceOpen).toBe(true);
    expect(result.current.props.scionReferenceLoading).toBe(true);
    await act(() => vi.advanceTimersByTimeAsync(250));
    expect(result.current.props.scionReferenceOpen).toBe(true);
    expect(result.current.props.scionReferences).toEqual([reference]);
    act(() =>
      result.current.onKeyDown({
        key: "Enter",
        shiftKey: false,
        preventDefault,
      } as unknown as KeyboardEvent<HTMLElement>),
    );
    expect(sync).toHaveBeenCalledOnce();
    expect(editor.querySelector("[data-composer-scion-reference]")).not.toBeNull();
    type("#99");
    expect(result.current.props.scionReferenceOpen).toBe(true);
    await act(() => vi.advanceTimersByTimeAsync(250));
    expect(result.current.props.scionReferenceOpen).toBe(false);
    unmount();
    editor.remove();
  });
});

it("validates a pinned file in its own room and opens only canonical links", async () => {
  const room = { id: "test", scion_repository: "acme/demo" };
  const path = "docs/验证 #1.png";
  const revision = "c1" + "a".repeat(64);
  const ref = roomReference(room.scion_repository, { path, revision, branch: "main" });
  const signal = new AbortController().signal;
  const read = vi.spyOn(scionRooms, "scionBrowse").mockResolvedValue({ path, binary: true });
  expect(parseRoomLink(room.scion_repository, ref.url)).toEqual({ path, revision });
  expect(parseRoomLink("acme/other", ref.url)).toBeUndefined();
  expect(parseRoomLink(room.scion_repository, ref.url + "/%2e%2e")).toBeUndefined();
  expect(await validateScionReferences([ref], signal, (k) => k, room)).toBe("");
  expect(read).toHaveBeenCalledWith("test", revision, path, "read", signal);
  expect(await validateScionReferences([ref], signal, (k) => k, { ...room, scion_repository: "other" })).toBe(
    "scionReferenceNoLongerAvailable",
  );
  expect(read).toHaveBeenCalledTimes(1);
});
