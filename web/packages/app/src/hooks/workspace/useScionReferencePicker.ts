import { useEffect, useState, type KeyboardEvent, type RefObject } from "react";
import { useQuery } from "@tanstack/react-query";
import { scionRepositories, searchScionReferences, type ScionReference } from "@/api/scionRooms";
import {
  getComposerScionReferenceState,
  replaceScionReferenceQueryWithToken,
  type ComposerSegment,
} from "@/models/composer";
import type { TranslateFn } from "@/models/conversations";
import { scionRepositoryChoices } from "@/models/scion";
import { localizeAPIError } from "@/shared/i18n";

export function useScionReferencePicker({
  roomID,
  roomRepository,
  editorRef,
  onSync,
  t,
}: {
  roomID: string;
  roomRepository?: string | null;
  editorRef: RefObject<HTMLElement | null>;
  onSync: () => void;
  t: TranslateFn;
}) {
  const [query, setQuery] = useState<string | null>(null);
  const [dismissed, setDismissed] = useState(false);
  const [chosenRepository, setChosenRepository] = useState("");
  const [index, setIndex] = useState(0);
  const [references, setReferences] = useState<ScionReference[]>([]);
  const [completedSearch, setCompletedSearch] = useState<{ repository: string; query: string } | null>(null);
  const [error, setError] = useState("");
  const open = Boolean(roomID && query !== null && !dismissed);

  useEffect(() => {
    setQuery(null);
    setChosenRepository("");
    setDismissed(false);
  }, [roomID]);

  const repositories = useQuery({
    queryKey: ["scion-repositories", "references", roomID],
    queryFn: ({ signal }) => scionRepositories(signal),
    enabled: open && !roomRepository,
    retry: false,
    staleTime: 60_000,
  });
  const repos = repositories.data?.repos ?? [];
  const repository = roomRepository || chosenRepository || (repos.length === 1 ? repos[0] : "");
  const searching =
    open && Boolean(repository) && (completedSearch?.repository !== repository || completedSearch.query !== query);
  const choices =
    open && !repository ? scionRepositoryChoices(repos, undefined, [], "", true).map(({ repo }) => repo) : [];

  useEffect(() => {
    setReferences([]);
    setIndex(0);
    setError("");
    setCompletedSearch(null);
    if (!open || query === null || !repository) return;
    const controller = new AbortController();
    const timer = window.setTimeout(async () => {
      try {
        const result = await searchScionReferences(repository, query, controller.signal);
        if (!controller.signal.aborted) setReferences(result.references ?? []);
      } catch (err) {
        if (!controller.signal.aborted) setError(localizeAPIError(err, t, t("scionReferenceUnavailable")));
      } finally {
        if (!controller.signal.aborted) setCompletedSearch({ repository, query });
      }
    }, 140);
    return () => {
      window.clearTimeout(timer);
      controller.abort();
    };
  }, [open, query, repository, t]);

  function sync() {
    const next = roomID ? (getComposerScionReferenceState(editorRef.current)?.query ?? null) : null;
    if (next === query) return;
    setDismissed(false);
    setQuery(next);
  }

  function apply(reference: ScionReference) {
    const editor = editorRef.current;
    const state = getComposerScionReferenceState(editor);
    if (!state || state.query !== query || reference.repository !== repository) return;
    const inserted = replaceScionReferenceQueryWithToken(editor, state, {
      type: "scion-reference",
      repository: reference.repository,
      objectType: reference.object_type,
      objectID: reference.object_id,
      ...(reference.revision ? { revision: reference.revision } : {}),
      label: reference.label,
      url: reference.url,
    });
    if (inserted) onSync();
  }

  function onKeyDown(event: KeyboardEvent<HTMLElement>) {
    if (!open) return false;
    const count = references.length || choices.length;
    if (event.key === "Escape") {
      setDismissed(true);
    } else if (count && (event.key === "ArrowDown" || event.key === "ArrowUp")) {
      setIndex((current) => (current + (event.key === "ArrowDown" ? 1 : -1) + count) % count);
    } else if (event.key === "Enter" && !event.shiftKey) {
      if (references[index]) apply(references[index]);
      else if (choices[index]) setChosenRepository(choices[index]);
    } else {
      return false;
    }
    event.preventDefault();
    return true;
  }

  const repositoryError = repositories.isError
    ? localizeAPIError(repositories.error, t, t("scionReferenceUnavailable"))
    : repositories.isSuccess && !repos.length
      ? t("scionReferenceNoRepositories")
      : "";
  return {
    sync,
    clear: () => setQuery(null),
    onKeyDown,
    props: {
      scionReferenceOpen: open,
      scionReferences: references,
      scionReferenceRepositories: choices,
      scionReferenceRepository: repository,
      scionReferenceIndex: index,
      scionReferenceLoading: repository ? searching : repositories.isFetching,
      scionReferenceError: repository ? error : repositoryError,
      onSelectScionReferenceRepository: setChosenRepository,
      onSwitchScionReferenceRepository: chosenRepository ? () => setChosenRepository("") : undefined,
      onApplyScionReference: apply,
    },
  };
}

export async function validateScionReferences(
  segments: readonly ComposerSegment[],
  signal: AbortSignal,
  t: TranslateFn,
) {
  const checks = new Map<string, Promise<{ references: ScionReference[] }>>();
  for (const reference of segments) {
    if (reference.type !== "scion-reference") continue;
    const key = JSON.stringify([reference.repository, reference.objectID]);
    let request = checks.get(key);
    if (!request) {
      request = searchScionReferences(reference.repository, reference.objectID, signal);
      checks.set(key, request);
    }
    const result = await request.catch((error: unknown) =>
      localizeAPIError(error, t, t("scionReferenceValidationFailed")),
    );
    if (typeof result === "string") return result;
    const { references } = result;
    const matches = references.filter(
      (item) => item.object_type === reference.objectType && item.object_id === reference.objectID,
    );
    if (matches.some((item) => (item.revision || "") === (reference.revision || ""))) continue;
    return t(
      reference.objectType === "review" && matches.length
        ? "scionReferenceRevisionChanged"
        : "scionReferenceNoLongerAvailable",
    );
  }
  return "";
}
