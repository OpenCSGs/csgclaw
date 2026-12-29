import { createRef, type KeyboardEvent, type ReactNode } from "react";
import { act, renderHook } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, expect, it, vi } from "vitest";
import * as scionRooms from "@/api/scionRooms";
import { useTaskPromptMentions } from "./useTaskPromptMentions";

afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
});

it("hides an unmatched # in the task prompt and allows Enter", async () => {
  vi.useFakeTimers();
  const reference: scionRooms.ScionReference = {
    repository: "acme/demo",
    object_type: "issue",
    object_id: "42",
    label: "issue · #42 · Example",
    url: "https://scion.opencsg.com/acme/demo/issues/42",
  };
  vi.spyOn(scionRooms, "searchScionReferences").mockImplementation(async (_repo, query) => ({
    references: query === "42" ? [reference] : [],
  }));
  const editor = document.createElement("textarea");
  document.body.append(editor);
  const editorRef = createRef<HTMLTextAreaElement>();
  editorRef.current = editor;
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const wrapper = ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={client}>{children}</QueryClientProvider>
  );
  const { result, unmount } = renderHook(
    () =>
      useTaskPromptMentions({
        value: "",
        chosen: [],
        onChange: vi.fn(),
        directFiles: false,
        members: [],
        editorRef,
        workspaceAgentID: "",
        disabled: false,
        scionRepository: "acme/demo",
      }),
    { wrapper },
  );
  const type = (value: string) => {
    editor.value = value;
    editor.setSelectionRange(value.length, value.length);
    act(() => result.current.sync(editor));
  };
  type("#你好呀");
  expect(result.current.scionOpen).toBe(false);
  await act(() => vi.advanceTimersByTimeAsync(250));
  expect(result.current.scionOpen).toBe(false);
  const preventDefault = vi.fn();
  expect(
    result.current.keyDown({
      key: "Enter",
      shiftKey: false,
      nativeEvent: { isComposing: false },
      currentTarget: editor,
      preventDefault,
    } as unknown as KeyboardEvent<HTMLTextAreaElement>),
  ).toBe(false);
  expect(preventDefault).not.toHaveBeenCalled();
  type("#42");
  await act(() => vi.advanceTimersByTimeAsync(250));
  expect(result.current.scionOpen).toBe(true);
  expect(result.current.scionCandidates).toEqual([reference]);
  unmount();
  editor.remove();
});
