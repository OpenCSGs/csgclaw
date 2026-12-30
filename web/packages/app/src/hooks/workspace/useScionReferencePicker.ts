import { scionBrowse } from "@/api/scionRooms";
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
import { showScionReferenceResults, useScionReferenceSearch } from "./useScionReferenceSearch";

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
  const { references, loading, error } = useScionReferenceSearch(repository, open ? query : null, roomID);
  const choices =
    open && !repository ? scionRepositoryChoices(repos, undefined, [], "", "all").map(({ repo }) => repo) : [];
  const repositoryError = repositories.isError
    ? localizeAPIError(repositories.error, t, t("scionReferenceUnavailable"))
    : repositories.isSuccess && !repos.length
      ? t("scionReferenceNoRepositories")
      : "";
  const visible =
    open &&
    (repository
      ? showScionReferenceResults(query, loading, references.length, error)
      : repositories.isFetching || Boolean(repositoryError) || choices.length > 0);

  useEffect(() => {
    setIndex(0);
  }, [open, query, repository]);

  function sync() {
    const next = roomID ? (getComposerScionReferenceState(editorRef.current)?.query ?? null) : null;
    if (next === query) return;
    setDismissed(false);
    setQuery(next);
  }

  function apply(reference: ScionReference) {
    const editor = editorRef.current;
    const state = getComposerScionReferenceState(editor);
    if (loading || !state || state.query !== query || reference.repository !== repository) return;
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
    if (!visible) return false;
    const count = loading ? 0 : references.length || choices.length;
    if (event.key === "Escape") {
      setDismissed(true);
    } else if (count && (event.key === "ArrowDown" || event.key === "ArrowUp")) {
      setIndex((current) => (current + (event.key === "ArrowDown" ? 1 : -1) + count) % count);
    } else if (event.key === "Enter" && !event.shiftKey) {
      if (!loading && count === 0) return false;
      if (!loading && references[index]) apply(references[index]);
      else if (choices[index]) setChosenRepository(choices[index]);
    } else {
      return false;
    }
    event.preventDefault();
    return true;
  }

  return {
    sync,
    clear: () => setQuery(null),
    onKeyDown,
    props: {
      scionReferenceOpen: visible,
      scionReferences: references,
      scionReferenceRepositories: choices,
      scionReferenceRepository: repository,
      scionReferenceIndex: index,
      scionReferenceLoading: repository ? loading : repositories.isFetching,
      scionReferenceError: repository
        ? error
          ? localizeAPIError(error, t, t("scionReferenceUnavailable"))
          : ""
        : repositoryError,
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
  room?: { id: string; scion_repository?: string } | null,
) {
  const checks = new Map<string, Promise<{ references: ScionReference[] }>>();
  for (const reference of segments) {
    if (reference.type !== "scion-reference") continue;
    if (reference.objectType === "file") {
      if (
        !room ||
        room.scion_repository !== reference.repository ||
        !reference.revision ||
        !/^[a-f0-9]{40,128}$/.test(reference.revision)
      )
        return t("scionReferenceNoLongerAvailable");
      try {
        const file = await scionBrowse(room.id, reference.revision, reference.objectID, "read", signal);
        if (file.path !== reference.objectID) return t("scionReferenceNoLongerAvailable");
      } catch (error) {
        return localizeAPIError(error, t, t("scionReferenceValidationFailed"));
      }
      continue;
    }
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
