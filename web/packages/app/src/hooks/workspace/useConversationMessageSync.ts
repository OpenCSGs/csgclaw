import { useCallback, useEffect, useRef, useState } from "react";
import { fetchMessageOutline, fetchTranscriptPage } from "@/api/im";
import {
  summarizeConversation,
  mergeConversationMessageSnapshot,
  type IMConversation,
  type IMData,
  type MessageOutlineEntry,
} from "@/models/conversations";
import type { WorkspaceQuerySetter } from "./types";

type Page = NonNullable<Awaited<ReturnType<typeof fetchTranscriptPage>>>;
type WindowActions = {
  invalidate: (id?: string, cleared?: boolean) => void;
  refresh: () => Promise<void>;
  older: (preserve?: () => void) => Promise<boolean>;
  retry: () => Promise<void>;
  locate: (id: string, signal?: AbortSignal) => Promise<void>;
};

const reconcileInterval = 30_000;
const historyCheckInterval = 5 * 60_000;

// SSE writes into the shared conversation immediately. HTTP owns transcript order,
// repairs missed events, and reads only the pages the user opened in this view.
export function useConversationMessageSync(
  roomID: string,
  setData: WorkspaceQuerySetter<IMData | null>,
  conversation?: IMConversation | null,
  beforePrepend?: () => void,
) {
  const setter = useRef(setData);
  setter.current = setData;
  const onPrepend = useRef(beforePrepend);
  onPrepend.current = beforePrepend;
  const current = useRef(conversation);
  current.current = conversation;
  const actions = useRef<WindowActions | null>(null);
  const [hasOlder, setHasOlder] = useState(false);
  const [outline, setOutline] = useState<{ roomID: string; entries: MessageOutlineEntry[] }>();
  const [failed, setFailed] = useState(false);

  useEffect(() => {
    setOutline(undefined);
    setHasOlder(false);
    setFailed(false);
    if (!roomID) return;
    const update: typeof setData = (value) => setter.current(value);
    const controller = new AbortController();
    const { signal } = controller;
    let pages: Page[] = [];
    let oldestRequested: string | undefined;
    let generation = 0;
    let validateAll = false;
    let lastHistoryCheck = 0;
    let outlineBoundary: string | undefined;
    let preserveOtherPane: (() => void) | undefined;
    let failedOlder = false;
    let loadingOlder: Promise<boolean> | undefined;
    let flight: Promise<void> | undefined;
    let retryAfterFlight = false;
    let timer: ReturnType<typeof setTimeout>;

    function publish(next: Page[], baseline: IMConversation["messages"] | undefined, version: number, older: boolean) {
      const snapshot = older
        ? next[next.length - 1].messages
        : next
            .slice()
            .reverse()
            .flatMap((p) => p.messages);
      update((data) => {
        if (signal.aborted || version !== generation) return data;
        if (older && data) {
          // A historical page cannot remove or rewind messages already delivered over SSE.
          return {
            ...data,
            rooms: data.rooms.map((room) => {
              if (room.id !== roomID) return room;
              const loaded = new Set(room.messages.map((m) => m.id));
              return { ...room, messages: [...snapshot.filter((m) => !loaded.has(m.id)), ...room.messages] };
            }),
          };
        }
        const merged = mergeConversationMessageSnapshot(data, roomID, snapshot, baseline);
        if (!merged || merged.rooms.find((r) => r.id === roomID)?.historyLoaded) return merged;
        return { ...merged, rooms: merged.rooms.map((r) => (r.id === roomID ? { ...r, historyLoaded: true } : r)) };
      });
    }

    async function read(older: boolean, checkHistory: boolean) {
      const baseline = current.current?.id === roomID ? current.current.messages : undefined;
      const version = generation;
      const next = older ? pages.slice() : [];
      // Page boundaries can move while new events arrive. Validate each cursor
      // against its own cached representation, never against its ordinal position.
      const cached = new Map<string, Page>();
      let cursor = "";
      for (const page of pages) {
        cached.set(cursor, page);
        cursor = page.messages[0]?.id ?? "";
      }
      let before = older ? cursor : "";
      const count = older ? 1 : Math.max(pages.length, 1);
      const floor = older ? undefined : oldestRequested;
      const force = validateAll && !older;
      for (let i = 0; ; i++) {
        const prior = cached.get(before);
        const page = (await fetchTranscriptPage(roomID, before, prior?.etag ?? "", signal)) ?? prior;
        if (signal.aborted || document.hidden || version !== generation) return;
        if (!page) throw new Error("Missing cached message page");
        if (page.cursor_missing) {
          // A room clear or deletion invalidated the exclusive cursor.
          pages = [];
          oldestRequested = undefined;
          retryAfterFlight = true;
          return;
        }
        // When the tail is unchanged, ordinary idle checks do not walk old pages.
        if (
          i === 0 &&
          !older &&
          page === prior &&
          !force &&
          !checkHistory &&
          (outlineBoundary !== undefined || !pages.at(-1)?.has_more) &&
          Date.now() - lastHistoryCheck < historyCheckInterval
        ) {
          setFailed(false);
          return;
        }
        next.push(page);
        if (!page.has_more || !page.messages[0]?.id) break;
        const first = page.messages[0];
        const stillAboveFloor = floor && first.created_at && Date.parse(first.created_at) > Date.parse(floor);
        if (i + 1 >= count && !stillAboveFloor) break;
        if (!first.id || first.id === before) throw new Error("Message cursor did not advance");
        before = first.id;
      }
      if (older) {
        oldestRequested = next.at(-1)?.messages[0]?.created_at;
        onPrepend.current?.();
        preserveOtherPane?.();
      }
      if (force || next.length !== pages.length || next.some((page, i) => page !== pages[i]))
        publish(next, baseline, version, older);
      const boundary = next[0]?.messages[0]?.id;
      const needOutline =
        !older &&
        next.at(-1)?.has_more &&
        (outlineBoundary !== boundary ||
          checkHistory ||
          force ||
          Date.now() - lastHistoryCheck >= historyCheckInterval);
      if (!older) {
        validateAll = false;
        lastHistoryCheck = Date.now();
      }
      pages = next;
      setHasOlder(Boolean(pages.at(-1)?.has_more));
      if (!pages.at(-1)?.has_more) {
        outlineBoundary = undefined;
        setOutline(undefined);
      } else if (needOutline) {
        outlineBoundary = undefined;
        const entries = await fetchMessageOutline(roomID, signal);
        if (signal.aborted || version !== generation) return;
        outlineBoundary = boundary;
        setOutline({ roomID, entries });
      }
      failedOlder = false;
      setFailed(false);
    }

    function run(older = false, checkHistory = false): Promise<void> {
      if (signal.aborted || document.hidden) return Promise.resolve();
      if (flight) return flight;
      clearTimeout(timer);
      flight = read(older, checkHistory)
        .catch(() => {
          if (!signal.aborted) {
            failedOlder = older;
            setFailed(true);
          }
        })
        .finally(() => {
          flight = undefined;
          if (signal.aborted) return;
          if (retryAfterFlight) {
            retryAfterFlight = false;
            void run(false, true);
          } else {
            timer = setTimeout(() => void run(), reconcileInterval);
          }
        });
      return flight;
    }

    async function loadOlder() {
      if (flight) await flight;
      if (signal.aborted || document.hidden || !pages.at(-1)?.has_more) return false;
      const tail = pages.at(-1);
      await run(true);
      return pages.at(-1) !== tail;
    }

    function recover() {
      if (document.hidden) {
        clearTimeout(timer);
        return;
      }
      if (flight) retryAfterFlight = true;
      else void run(false, true);
    }
    actions.current = {
      invalidate(id, cleared) {
        if (id && roomID !== id) return;
        generation++;
        if (cleared) {
          pages = [];
          oldestRequested = undefined;
          outlineBoundary = undefined;
          setOutline(undefined);
          setHasOlder(false);
        }
        // The event is already visible. Reconcile even an unchanged cached page on the next read.
        validateAll = true;
      },
      refresh: () => {
        if (flight) retryAfterFlight = true;
        return run(false, true);
      },
      retry: () => run(failedOlder, true),
      older: (preserve) => {
        if (!loadingOlder) {
          preserveOtherPane = preserve;
          loadingOlder = loadOlder().finally(() => {
            loadingOlder = undefined;
            preserveOtherPane = undefined;
          });
        }
        return loadingOlder;
      },
      async locate(id, searchSignal) {
        if (!pages.length) await run();
        while (
          !signal.aborted &&
          !searchSignal?.aborted &&
          !pages.some((page) => page.messages.some((m) => m.id === id))
        ) {
          if (!(await loadOlder())) break;
        }
      },
    };
    if (current.current?.id === roomID && current.current.historyLoaded === false)
      update((data) => {
        if (!data?.rooms.some((room) => room.id === roomID && room.historyLoaded === false)) return data;
        return {
          ...data,
          rooms: data.rooms.map((room) => (room.id === roomID ? { ...room, historyLoaded: true } : room)),
        };
      });
    void run();
    document.addEventListener("visibilitychange", recover);
    window.addEventListener("online", recover);
    return () => {
      controller.abort();
      clearTimeout(timer);
      actions.current = null;
      // Release the mounted transcript on navigation; the room list only needs its preview.
      update((data) => {
        if (!data?.rooms.some((r) => r.id === roomID && r.historyLoaded)) return data;
        return {
          ...data,
          rooms: data.rooms.map((r) => (r.id === roomID ? summarizeConversation(r) : r)),
        };
      });
      document.removeEventListener("visibilitychange", recover);
      window.removeEventListener("online", recover);
    };
  }, [roomID]);

  const invalidate = useCallback((id?: string, cleared?: boolean) => actions.current?.invalidate(id, cleared), []);
  const refresh = useCallback(() => actions.current?.refresh(), []);
  const loadOlder = useCallback((preserve?: () => void) => actions.current?.older(preserve), []);
  const retry = useCallback(() => actions.current?.retry(), []);
  const locate = useCallback(async (id: string, signal?: AbortSignal) => {
    await actions.current?.locate(id, signal);
  }, []);
  return {
    hasOlder,
    failed,
    invalidate,
    refresh,
    retry,
    loadOlder,
    locate,
    outline: outline?.roomID === roomID ? outline.entries : undefined,
  };
}
