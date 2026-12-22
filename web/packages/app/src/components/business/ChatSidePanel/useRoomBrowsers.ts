import { replaceEqualDeep } from "@tanstack/react-query";
import { useCallback, useEffect, useState } from "react";
import { fetchBrowserSessions, type BrowserSession } from "@/api/browser";

// Keep the live browser inventory scoped to its mounted chat. Browser sessions
// are ephemeral and should not be restored from a stale query or localStorage.
export function useRoomBrowsers(roomID: string, visible = true) {
  const [snapshot, setSnapshot] = useState<{ roomID: string; data?: BrowserSession[]; error?: boolean }>({ roomID });
  const [retry, setRetry] = useState(0);
  const refetch = useCallback(() => setRetry((value) => value + 1), []);
  useEffect(() => {
    if (!roomID) return;
    const controller = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    let inFlight = false;
    let delay = 2000;
    async function poll() {
      if (controller.signal.aborted || inFlight || document.hidden) return;
      clearTimeout(timer);
      inFlight = true;
      try {
        const data = await fetchBrowserSessions(roomID, controller.signal);
        if (!Array.isArray(data)) throw new Error("Invalid browser inventory");
        delay = visible || data.length ? 2000 : Math.min(delay * 2, 15000);
        if (!controller.signal.aborted) {
          setSnapshot((current) => {
            if (current.roomID !== roomID) return { roomID, data };
            const nextData = replaceEqualDeep(current.data, data);
            return !current.error && nextData === current.data ? current : { roomID, data: nextData };
          });
        }
      } catch {
        delay = visible ? 2000 : Math.min(delay * 2, 15000);
        if (!controller.signal.aborted) {
          setSnapshot((current) => {
            if (current.roomID !== roomID) return { roomID, error: true };
            return current.error ? current : { ...current, error: true };
          });
        }
      } finally {
        inFlight = false;
        if (!controller.signal.aborted && !document.hidden) timer = setTimeout(() => void poll(), delay);
      }
    }
    document.addEventListener("visibilitychange", poll);
    void poll();
    return () => {
      document.removeEventListener("visibilitychange", poll);
      controller.abort();
      clearTimeout(timer);
    };
  }, [roomID, retry, visible]);
  return {
    data: snapshot.roomID === roomID ? snapshot.data : undefined,
    error: snapshot.roomID === roomID && snapshot.error,
    refetch,
  };
}
