import { useLayoutEffect, useRef, useState, type KeyboardEvent, type RefObject } from "react";
import type { MentionPickerUser } from "@/components/business/ConversationPane";
import type { ScionReference } from "@/api/scionRooms";
import { showScionReferenceResults, useScionReferenceSearch } from "@/hooks/workspace/useScionReferenceSearch";
import { useWorkspaceDirectory, type WorkspaceAccess } from "@/hooks/workspace/useWorkspaceDirectory";
import { fileReferenceKey, type ComposerFileReference } from "@/models/fileReferences";
import {
  getMentionCandidates,
  indexComposerMentionNames,
  mentionQueryBeforeCursor,
  scionReferenceQueryBeforeCursor,
  splitTextSegmentByMentions,
} from "@/models/composer";
import {
  serializeTaskPromptMentions,
  taskPromptFileReferences,
  updateTaskPromptMentions,
  withoutTaskPromptFiles,
  type TaskPromptMention,
} from "./taskPromptMentions";

export function useTaskPromptMentions({
  value,
  onChange,
  chosen,
  directFiles,
  members,
  editorRef,
  workspaceAgentID,
  workspaceDir,
  workspaceAccess,
  disabled,
  scionRepository,
}: {
  value: string;
  onChange: (value: string, mentions: TaskPromptMention[]) => void;
  chosen: TaskPromptMention[];
  directFiles: boolean;
  members: MentionPickerUser[];
  editorRef: RefObject<HTMLTextAreaElement | null>;
  disabled: boolean;
  scionRepository?: string;
  workspaceAgentID: string;
  workspaceDir?: string;
  workspaceAccess?: WorkspaceAccess;
}) {
  const [mention, setMention] = useState<{ start: number; end: number; query: string } | null>(null);
  const [scionMention, setScionMention] = useState<{ start: number; end: number; query: string } | null>(null);
  const {
    references: scionCandidates,
    loading: scionLoading,
    error: scionError,
  } = useScionReferenceSearch(scionRepository, disabled ? null : (scionMention?.query ?? null));
  const scionOpen = Boolean(
    scionRepository &&
    !disabled &&
    showScionReferenceResults(scionMention?.query ?? null, scionLoading, scionCandidates.length, scionError),
  );
  const [activeIndex, setActiveIndex] = useState(0);
  const [directory, setDirectory] = useState("");
  const pendingCaret = useRef<number | null>(null);
  const latestDraft = useRef({ value, chosen });
  const composing = useRef(false);
  const listing = useWorkspaceDirectory(
    { workspaceDir, workspaceAccess },
    workspaceAgentID,
    directory,
    Boolean(mention && !disabled),
  );
  const directAgentID = directFiles ? workspaceAgentID : undefined;
  const scopedMentions = chosen.filter((item) =>
    "scionReference" in item
      ? item.scionReference.repository === scionRepository
      : !("reference" in item) ||
        (item.reference.source === "workspace" && item.reference.agent_id === workspaceAgentID),
  );
  const candidates: MentionPickerUser[] =
    mention && !disabled
      ? [
          ...(!directory ? getMentionCandidates(members, mention.query, { limit: members.length }) : []),
          ...(workspaceAgentID
            ? (listing.data?.entries ?? [])
                .filter((entry) =>
                  (entry.name || entry.path).toLocaleLowerCase().includes(mention.query.toLocaleLowerCase()),
                )
                .slice(0, 20)
                .map((entry) => {
                  const fileReference: ComposerFileReference = {
                    source: "workspace",
                    agent_id: workspaceAgentID,
                    path: entry.path,
                    label: entry.path + (entry.type === "dir" ? "/" : ""),
                    name: entry.name || entry.path,
                  };
                  return { id: fileReferenceKey(fileReference), name: fileReference.name, fileReference };
                })
            : []),
        ]
      : [];
  useLayoutEffect(() => {
    latestDraft.current = { value, chosen };
  }, [value, chosen]);
  useLayoutEffect(() => {
    if (pendingCaret.current === null) return;
    editorRef.current?.focus();
    editorRef.current?.setSelectionRange(pendingCaret.current, pendingCaret.current);
    pendingCaret.current = null;
  }, [value, editorRef]);

  function sync(editor: HTMLTextAreaElement) {
    const beforeCursor = editor.value.slice(0, editor.selectionStart);
    const canSearch = !disabled && !composing.current && editor.selectionStart === editor.selectionEnd;
    const query = canSearch ? mentionQueryBeforeCursor(beforeCursor) : null;
    const next =
      query === null ? null : { start: editor.selectionStart - query.length - 1, end: editor.selectionStart, query };
    const scionQuery = canSearch && scionRepository ? scionReferenceQueryBeforeCursor(beforeCursor) : null;
    const nextScion =
      scionQuery !== null && (beforeCursor.match(/`/g)?.length ?? 0) % 2 === 0
        ? { start: editor.selectionStart - scionQuery.length - 1, end: editor.selectionStart, query: scionQuery }
        : null;
    if (
      next?.start === mention?.start &&
      next?.end === mention?.end &&
      next?.query === mention?.query &&
      nextScion?.start === scionMention?.start &&
      nextScion?.end === scionMention?.end &&
      nextScion?.query === scionMention?.query
    )
      return;
    if (!next || next.start !== mention?.start) setDirectory("");
    setMention(next);
    setScionMention(nextScion);
    setActiveIndex(0);
  }

  function change(editor: HTMLTextAreaElement) {
    const next = editor.value;
    onChange(next, updateTaskPromptMentions(value, next, chosen));
    sync(editor);
  }

  function pasteText(editor: HTMLTextAreaElement, text: string) {
    const names = indexComposerMentionNames(members);
    const start = editor.selectionStart;
    const end = editor.selectionEnd;
    let pasted = "";
    const inserted: TaskPromptMention[] = [];
    for (const segment of splitTextSegmentByMentions(text.replace(/\r\n?/gu, "\n"), names)) {
      if (segment.type === "mention") {
        const mentionStart = start + pasted.length;
        pasted += `@${segment.userName}`;
        inserted.push({ ...segment, start: mentionStart, end: start + pasted.length });
      } else if (segment.type === "text") {
        pasted += segment.text;
      }
    }
    editor.setRangeText(pasted, start, end, "end");
    const next = editor.value;
    const shift = pasted.length - (end - start);
    onChange(next, [
      ...chosen.flatMap((item) => {
        if (item.end <= start) return [item];
        if (item.start >= end) return [{ ...item, start: item.start + shift, end: item.end + shift }];
        return [];
      }),
      ...inserted,
    ]);
    pendingCaret.current = editor.selectionStart;
    sync(editor);
  }

  function insert(
    selection: { start: number; end: number },
    item:
      | { reference: ComposerFileReference }
      | { scionReference: ScionReference }
      | { userId: string; userName: string },
  ) {
    const name =
      "scionReference" in item ? item.scionReference.label : "reference" in item ? item.reference.label : item.userName;
    const prefix = selection.start > 0 && !/\s/u.test(value[selection.start - 1]) ? " " : "";
    const text = `${"scionReference" in item ? "#" : "@"}${name}`;
    const next = value.slice(0, selection.start) + prefix + text + " " + value.slice(selection.end);
    const start = selection.start + prefix.length;
    onChange(next, [...updateTaskPromptMentions(value, next, chosen), { ...item, start, end: start + text.length }]);
    pendingCaret.current = start + text.length + 1;
    setMention(null);
    setScionMention(null);
    setDirectory("");
  }

  function choose(member: MentionPickerUser) {
    if (!mention || disabled) return;
    insert(
      mention,
      member.fileReference
        ? { reference: member.fileReference }
        : { userId: member.id, userName: member.display_name || member.name || member.id },
    );
  }

  function chooseScion(reference: ScionReference) {
    if (!scionMention || scionLoading || disabled || reference.repository !== scionRepository) return;
    insert(scionMention, { scionReference: reference });
  }

  function referenceFile(reference: ComposerFileReference) {
    const editor = editorRef.current;
    if (!editor || disabled || reference.source !== "workspace" || reference.agent_id !== workspaceAgentID) return;
    insert({ start: editor.selectionStart, end: editor.selectionEnd }, { reference });
  }

  function reset() {
    setMention(null);
    setScionMention(null);
    setDirectory("");
  }

  function clearFiles(clearPeople = false) {
    const draft = latestDraft.current;
    const next = withoutTaskPromptFiles(draft.value, draft.chosen);
    reset();
    if (draft.chosen.length) onChange(next.text, clearPeople ? [] : next.mentions);
  }

  function keyDown(event: KeyboardEvent<HTMLTextAreaElement>) {
    if (composing.current || event.nativeEvent.isComposing || event.keyCode === 229) return false;
    const editor = event.currentTarget;
    if (editor.selectionStart === editor.selectionEnd && (event.key === "Backspace" || event.key === "Delete")) {
      const caret = editor.selectionStart;
      const adjacent = scopedMentions.find((item) =>
        event.key === "Backspace" ? item.end === caret : item.start === caret,
      );
      if (adjacent) {
        event.preventDefault();
        editor.setRangeText("", adjacent.start, adjacent.end, "end");
        pendingCaret.current = adjacent.start;
        change(editor);
        return true;
      }
    }
    if (scionOpen) {
      if (event.key === "Escape") {
        event.preventDefault();
        setScionMention(null);
        return true;
      }
      if (scionLoading && event.key === "Enter" && !event.shiftKey) {
        event.preventDefault();
        return true;
      }
      if (scionLoading) return false;
      if (scionCandidates.length && (event.key === "ArrowDown" || event.key === "ArrowUp")) {
        event.preventDefault();
        setActiveIndex(
          (index) => (index + (event.key === "ArrowDown" ? 1 : -1) + scionCandidates.length) % scionCandidates.length,
        );
        return true;
      }
      if (scionCandidates.length && (event.key === "Enter" || event.key === "Tab") && !event.shiftKey) {
        event.preventDefault();
        chooseScion(scionCandidates[activeIndex] || scionCandidates[0]);
        return true;
      }
    }
    if (!mention) return false;
    if (event.key === "ArrowLeft" && directory && !mention.query) {
      event.preventDefault();
      setDirectory(directory.split("/").slice(0, -1).join("/"));
      setActiveIndex(0);
      return true;
    }
    if (event.key === "Escape") {
      event.preventDefault();
      setMention(null);
      setDirectory("");
      return true;
    }
    if (!candidates.length) {
      if (!directory || event.key !== "Enter" || event.shiftKey) return false;
      event.preventDefault();
      return true;
    }
    if (event.key === "ArrowDown" || event.key === "ArrowUp") {
      event.preventDefault();
      setActiveIndex((index) => (index + (event.key === "ArrowDown" ? 1 : -1) + candidates.length) % candidates.length);
      return true;
    }
    if ((event.key === "Enter" || event.key === "Tab") && !event.shiftKey) {
      event.preventDefault();
      const candidate = candidates[activeIndex] || candidates[0];
      const file = candidate.fileReference;
      if (event.key === "Tab" && file?.source === "workspace" && file.label.endsWith("/")) {
        editor.setRangeText("@", mention.start, mention.end, "end");
        pendingCaret.current = mention.start + 1;
        change(editor);
        setDirectory(file.path.replace(/\/$/u, ""));
        setActiveIndex(0);
      } else {
        choose(candidate);
      }
      return true;
    }
    return false;
  }

  return {
    candidates,
    scionCandidates,
    scionOpen,
    scionLoading,
    scionError,
    scionIndex: activeIndex,
    chooseScion,
    directoryStatus:
      mention && !disabled && workspaceAgentID && (listing.errorLabel || !candidates.some((item) => item.fileReference))
        ? {
            path: directory,
            message:
              listing.errorLabel ??
              (listing.loading
                ? ("agentWorkspaceLoading" as const)
                : listing.data?.entries?.length
                  ? ("workspaceSearchNoResults" as const)
                  : ("agentWorkspaceEmpty" as const)),
            retry: listing.retry,
          }
        : null,
    mentionRanges: scopedMentions
      .filter((item) => {
        const label =
          "scionReference" in item
            ? `#${item.scionReference.label}`
            : "reference" in item
              ? `@${item.reference.label}`
              : `@${item.userName}`;
        return value.slice(item.start, item.end) === label;
      })
      .sort((a, b) => a.start - b.start),
    activeIndex,
    choose,
    referenceFile,
    clearFiles,
    reset,
    fileReferences: (text: string) =>
      taskPromptFileReferences(text, text === value ? scopedMentions : [], directAgentID),
    change,
    pasteText,
    sync,
    keyDown,
    dismiss: () => {
      setMention(null);
      setScionMention(null);
      setDirectory("");
    },
    compositionStart: () => {
      composing.current = true;
      setMention(null);
      setScionMention(null);
    },
    compositionEnd: (editor: HTMLTextAreaElement) => {
      composing.current = false;
      sync(editor);
    },
    serialize: (text: string) =>
      serializeTaskPromptMentions(
        text,
        text === value ? scopedMentions : [],
        new Set(members.map((member) => member.id)),
        directAgentID,
      ),
  };
}
