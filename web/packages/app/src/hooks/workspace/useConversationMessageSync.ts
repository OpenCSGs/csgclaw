import { useCallback, useEffect, useRef, useState } from "react";
import { fetchMessageOutline, fetchTranscriptPage } from "@/api/im";
import {
  summarizeConversation,
  prepareTimelinePage,
  mergeConversationMessageSnapshot,
  newerConversationMessage,
  type IMMessage,
  type IMConversation,
  type IMData,
  type MessageOutlineEntry,
} from "@/models/conversations";
import { emptyTranscriptWindow, readTranscriptWindow } from "./transcriptWindow";
import type { WorkspaceQuerySetter } from "./types";
type LiveDelivery = { message: IMMessage; moved: boolean };

type WindowActions = {
  invalidate: (id?: string, cleared?: boolean) => void;
  recordDelivery: (room: string, message: IMMessage, moved: boolean) => void;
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
    let transcript = emptyTranscriptWindow();
    let inFlightDeliveries: Map<string, LiveDelivery> | undefined;
    let generation = 0;
    let validateAll = false;
    let lastHistoryCheck = 0;
    let outlineLoaded = false;
    let outlineGeneration = 0;

    // Older labels are independent of the transcript request. Do not hold
    // message reconciliation or scrolling behind a multi-megabyte directory.
    async function extendOutline(recent: MessageOutlineEntry[], token: number) {
      const pages = [recent];
      const seen = new Set<string>();
      let before = recent[0]?.id;
      while (before && !seen.has(before)) {
        seen.add(before);
        await new Promise<void>((resolve) => setTimeout(resolve, 32));
        if (signal.aborted || token !== outlineGeneration) return;
        const entries = await fetchMessageOutline(roomID, signal, before);
        if (signal.aborted || token !== outlineGeneration) return;
        if (!entries.length || entries[0].id === before) break;
        pages.push(prepareTimelinePage(entries));
        if (entries.length !== 1000) break;
        before = entries[0].id;
      }
      if (pages.length > 1) setOutline({ roomID, entries: pages.reverse().flat() });
    }
    let preserveOtherPane: (() => void) | undefined;
    let failedOlder = false;
    let loadingOlder: Promise<boolean> | undefined;
    let flight: Promise<void> | undefined;
    let retryAfterFlight = false;
    let timer: ReturnType<typeof setTimeout>;

    async function read(older: boolean, checkHistory: boolean) {
      const baseline = current.current?.id === roomID ? current.current.messages : undefined;
      const version = generation;
      const recover = !older && (checkHistory || validateAll || Date.now() - lastHistoryCheck >= historyCheckInterval);
      const deliveries = new Map<string, LiveDelivery>();
      inFlightDeliveries = deliveries;
      const result = await readTranscriptWindow(transcript, older, recover, async (before, etag) => {
        const page = await fetchTranscriptPage(roomID, before, etag, signal);
        if (signal.aborted || document.hidden || version !== generation)
          throw new DOMException("Cancelled", "AbortError");
        return page;
      });
      if (signal.aborted || version !== generation || document.hidden) return;
      if (!result) {
        // Restart from the latest page and recover to the previously displayed floor.
        const head = transcript.pages.get("");
        transcript = {
          ...transcript,
          ids: older ? transcript.ids.slice(1) : transcript.ids,
          pages: head ? new Map([["", head]]) : new Map(),
        };
        retryAfterFlight = true;
        return;
      }
      const { window: next, messages, changed } = result;
      if (changed || validateAll) {
        if (older) {
          onPrepend.current?.();
          preserveOtherPane?.();
        }
        const received = new Map(messages.map((m) => [m.id, m]));
        update((data) => {
          if (signal.aborted || version !== generation || !data) return data;
          const room = data.rooms.find((r) => r.id === roomID);
          if (!room) return data;
          const local = new Map(room.messages.map((m) => [m.id, m]));
          const ordered = next.ids.flatMap((id) => {
            const row = received.get(id) ?? local.get(id);
            if (!row) return [];
            const live = deliveries.get(id);
            if (live?.moved) return [];
            return [live ? newerConversationMessage(row, live.message) : row];
          });
          // Append concurrent deliveries in the order already established by SSE,
          // including an explicit move interleaved with a brand-new message.
          if (deliveries.size) {
            const placed = new Set(ordered.map((m) => m.id));
            for (const m of room.messages) {
              if (m.id && deliveries.has(m.id) && !placed.has(m.id)) ordered.push(m);
            }
          }
          // A historical read has no authority over live messages beyond its page.
          const merged = mergeConversationMessageSnapshot(data, roomID, ordered, older ? undefined : baseline);
          if (!merged || merged.rooms.find((r) => r.id === roomID)?.historyLoaded) return merged;
          return { ...merged, rooms: merged.rooms.map((r) => (r.id === roomID ? { ...r, historyLoaded: true } : r)) };
        });
      }
      transcript = next;
      setHasOlder(next.hasOlder);
      if (recover) {
        validateAll = false;
        lastHistoryCheck = Date.now();
      }
      if (!next.hasOlder) {
        outlineGeneration++;
        outlineLoaded = false;
        setOutline(undefined);
      } else if (!older && (!outlineLoaded || recover)) {
        const token = ++outlineGeneration;
        outlineLoaded = false;
        const entries = await fetchMessageOutline(roomID, signal);
        if (signal.aborted || version !== generation) return;
        outlineLoaded = true;
        const recent = prepareTimelinePage(entries);
        setOutline({ roomID, entries: recent });
        if (recent.length === 200)
          void extendOutline(recent, token).catch(() => {
            if (!signal.aborted && token === outlineGeneration) {
              outlineLoaded = false;
              setFailed(true);
            }
          });
      }
      failedOlder = false;
      setFailed(false);
    }

    function run(older = false, checkHistory = false): Promise<void> {
      if (signal.aborted || document.hidden) return Promise.resolve();
      if (flight) return flight;
      clearTimeout(timer);
      flight = read(older, checkHistory)
        .catch((error) => {
          if (!signal.aborted && error?.name !== "AbortError") {
            failedOlder = older;
            setFailed(true);
          }
        })
        .finally(() => {
          flight = undefined;
          inFlightDeliveries = undefined;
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
      if (signal.aborted || document.hidden || !transcript.hasOlder) return false;
      const first = transcript.ids[0];
      await run(true);
      return transcript.ids[0] !== first;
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
          transcript = emptyTranscriptWindow();
          outlineGeneration++;
          outlineLoaded = false;
          setOutline(undefined);
          setHasOlder(false);
        }
        // The event is already visible. Reconcile even an unchanged cached page on the next read.
        validateAll = true;
      },
      recordDelivery(room, message, moved) {
        if (room === roomID && message.id && inFlightDeliveries) {
          const previous = inFlightDeliveries.get(message.id);
          inFlightDeliveries.set(message.id, {
            message: previous ? newerConversationMessage(previous.message, message) : message,
            moved: moved || Boolean(previous?.moved),
          });
        }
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
        if (!transcript.pages.size) await run();
        while (!signal.aborted && !searchSignal?.aborted && !transcript.ids.includes(id)) {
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
  const recordDelivery = useCallback(
    (room: string, m: IMMessage, moved: boolean) => actions.current?.recordDelivery(room, m, moved),
    [],
  );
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
    recordDelivery,
    refresh,
    retry,
    loadOlder,
    locate,
    outline: outline?.roomID === roomID ? outline.entries : undefined,
  };
}
