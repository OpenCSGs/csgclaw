import type { ParticipantQueueItem } from "@/api/participantQueue";

type QueueListener = (item: ParticipantQueueItem) => void;

const listeners = new Map<string, Set<QueueListener>>();

// The composer and the queue panel are siblings, not parent/child. This tiny
// in-process channel lets the POST response paint the queue row immediately
// instead of waiting for the next 2s poll.
export function announcePendingQueueItem(participantID: string, item: ParticipantQueueItem): void {
  const key = participantID.trim();
  if (!key) return;
  for (const listener of listeners.get(key) ?? []) {
    listener(item);
  }
}

export function subscribePendingQueueItems(participantID: string, listener: QueueListener): () => void {
  const key = participantID.trim();
  if (!key) return () => {};
  let bucket = listeners.get(key);
  if (!bucket) {
    bucket = new Set();
    listeners.set(key, bucket);
  }
  bucket.add(listener);
  return () => {
    bucket?.delete(listener);
    if (bucket?.size === 0) listeners.delete(key);
  };
}
