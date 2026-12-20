import type { IMServerEvent } from "@/models/conversations";

// Only the wire message is incremental. Consumers always receive complete
// immutable snapshots, including after reconnecting to a running SharedWorker.
type Frame = IMServerEvent & { text_sequence?: number; text_base?: number };

export function streamTextDecoder() {
  const frames = new Map<string, { sequence: number; text: string }>();
  const missing = new Set<string>();
  return (event: Frame): IMServerEvent | null => {
    if (event.type === "connection.open") {
      frames.clear();
      missing.clear();
    }
    if (event.type !== "message.created" || !event.message?.id || !event.room_id) return event;
    const { text_sequence, text_base, ...snapshot } = event;
    const key = JSON.stringify([event.room_id, event.message.id]);
    const previous = frames.get(key);
    frames.delete(key);
    let text = event.message.content;
    if (text_base) {
      if (!previous || previous.sequence !== text_base) {
        // A new tab can join mid-answer. Never present the suffix by itself.
        if (missing.has(key)) return null;
        if (missing.size >= 16) missing.clear();
        missing.add(key);
        return { type: "connection.open" };
      }
      text = previous.text + (text ?? "");
      snapshot.message = { ...event.message, content: text };
    }
    missing.delete(key);
    if (text_sequence) {
      if (frames.size >= 16) frames.delete(frames.keys().next().value!);
      frames.set(key, { sequence: text_sequence, text });
    }
    return snapshot;
  };
}
