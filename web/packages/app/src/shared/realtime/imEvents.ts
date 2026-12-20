import { ApiEndpoints, IM_EVENTS_SHARED_WORKER_PATH } from "@/shared/constants/api";
import { streamTextDecoder } from "./streamText";
import type { IMServerEvent } from "@/models/conversations";

let connected = true;
const connectionListeners = new Set<() => void>();
export const imEventsConnected = () => connected;
export function subscribeIMConnection(listener: () => void) {
  connectionListeners.add(listener);
  return () => {
    connectionListeners.delete(listener);
  };
}
function updateConnection(value: boolean) {
  if (value !== connected) {
    connected = value;
    connectionListeners.forEach((listener) => listener());
  }
}

const sharedWorkerURL = import.meta.env.DEV ? "/src/shared/realtime/sseSharedWorker.ts" : IM_EVENTS_SHARED_WORKER_PATH;

function createSharedWorker() {
  // Older tabs cannot decode suffixes. A separate name prevents switching
  // their existing worker to the incremental endpoint during an upgrade.
  const name = "csgclaw-im-text-v1";
  if (import.meta.env.DEV) {
    return new SharedWorker(sharedWorkerURL, { name, type: "module" });
  }
  return new SharedWorker(sharedWorkerURL, { name });
}

type SharedWorkerEnvelope = {
  data?: string;
  type?: string;
};

export function safeParseEventData(raw: string): IMServerEvent | null {
  try {
    return JSON.parse(raw) as IMServerEvent;
  } catch (error) {
    console.warn("Failed to parse IM event payload", error);
    return null;
  }
}

export function resolveIMEventsEndpoint(baseURI: string): string {
  return new URL(ApiEndpoints.imEvents, baseURI).toString();
}

export function subscribeIMEvents(onEvent: (payload: IMServerEvent) => void): () => void {
  const endpoint = resolveIMEventsEndpoint(document.baseURI) + "?text_delta=1";
  const decode = streamTextDecoder();
  function receive(raw: string) {
    const parsed = safeParseEventData(raw);
    const full = decode(parsed ?? { type: "connection.open" });
    if (full) onEvent(full);
  }
  function opened() {
    updateConnection(true);
    decode({ type: "connection.open" });
    onEvent({ type: "connection.open" });
  }

  if (typeof window.SharedWorker === "function") {
    try {
      const worker = createSharedWorker();
      const port = worker.port;
      const handleMessage = ({ data }: MessageEvent<SharedWorkerEnvelope>) => {
        if (data?.type === "open") {
          opened();
          return;
        }
        if (data?.type === "error") {
          updateConnection(false);
          return;
        }
        if (!data || data.type !== "message") {
          return;
        }
        receive(String(data.data ?? ""));
      };

      port.addEventListener("message", handleMessage);
      port.start();
      port.postMessage({ type: "subscribe", endpoint });

      return () => {
        port.postMessage({ type: "close" });
        port.removeEventListener("message", handleMessage);
        port.close();
      };
    } catch (error) {
      console.warn("SharedWorker SSE unavailable, falling back to EventSource", error);
    }
  }

  const source = new EventSource(endpoint);
  source.onopen = opened;
  source.onerror = () => updateConnection(false);
  source.onmessage = (event) => receive(event.data);

  return () => source.close();
}
