import { useEffect, useState } from "react";
import { searchScionReferences, type ScionReference } from "@/api/scionRooms";

type SearchResult = {
  roomID: string;
  repository: string;
  query: string;
  references: ScionReference[];
  error?: unknown;
};

export function useScionReferenceSearch(repository: string | undefined, query: string | null, roomID = "") {
  const [result, setResult] = useState<SearchResult | null>(null);
  useEffect(() => {
    if (!repository || query === null) {
      setResult(null);
      return;
    }
    const controller = new AbortController();
    const timer = window.setTimeout(async () => {
      try {
        const response = await searchScionReferences(repository, query, controller.signal);
        if (!controller.signal.aborted) {
          setResult({ roomID, repository, query, references: response.references ?? [] });
        }
      } catch (error) {
        if (!controller.signal.aborted) setResult({ roomID, repository, query, references: [], error });
      }
    }, 250);
    return () => {
      window.clearTimeout(timer);
      controller.abort();
    };
  }, [roomID, repository, query]);

  // Keep the last list visible while typing, but only within the same room and repository.
  const previous = result?.roomID === roomID && result.repository === repository ? result : null;
  const loading = Boolean(repository && query !== null && previous?.query !== query);
  return {
    references: query !== null ? (previous?.references ?? []) : [],
    loading,
    error: previous?.query === query ? previous.error : undefined,
  };
}
