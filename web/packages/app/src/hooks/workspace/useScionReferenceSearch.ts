import { useEffect, useState } from "react";
import { searchScionReferences, type ScionReference } from "@/api/scionRooms";

type SearchResult = {
  roomID: string;
  repository: string;
  query: string;
  references: ScionReference[];
  error?: unknown;
};

// Empty, numeric, and branch queries are likely intentional lookups; keep
// their loading state visible. Free text stays unobtrusive until it has matches or an error.
export function showScionReferenceResults(query: string | null, loading: boolean, count: number, error: unknown) {
  return (
    query !== null &&
    Boolean(error || (loading ? query === "" || /^\d+$/u.test(query) || /^branch:\S+$/iu.test(query) : count > 0))
  );
}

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
  const references = query !== null ? (previous?.references ?? []) : [];
  return {
    references:
      query && /^\d+$/u.test(query)
        ? references.filter((reference) => reference.object_id.startsWith(query))
        : references,
    loading,
    error: previous?.query === query ? previous.error : undefined,
  };
}
