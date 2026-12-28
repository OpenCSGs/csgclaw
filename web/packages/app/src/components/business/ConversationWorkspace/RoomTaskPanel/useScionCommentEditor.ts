import { useLayoutEffect, useRef, useState, type KeyboardEvent } from "react";
import { useMutation } from "@tanstack/react-query";
import type { ScionComment } from "@/api/scionRooms";
import type { MentionPickerUser } from "@/components/business/ConversationPane/types";
import {
  getMentionCandidates,
  indexComposerMentionNames,
  mentionQueryBeforeCursor,
  mentionTokenSeparator,
  splitTextSegmentByMentions,
} from "@/models/composer";
import type { IMUser } from "@/models/conversations";

type CommentInput = { body: string; ids: string[]; replyTo?: number };
type Reply = ScionComment & { replyTo: number; quote: boolean };

export function focusScionComment(item: HTMLElement) {
  item.focus({ preventScroll: true });
  item.scrollIntoView?.({ block: "center", inline: "nearest", behavior: "instant" });
}

export function useScionCommentEditor({
  agents,
  post,
  onSuccess,
  onError,
  onMutate,
}: {
  agents: IMUser[];
  post: (input: CommentInput) => Promise<ScionComment>;
  onSuccess: (comment: ScionComment, input: CommentInput) => void;
  onError: () => void;
  onMutate: () => Promise<void>;
}) {
  const [mode, setMode] = useState<"write" | "preview">("write");
  const [draft, setDraft] = useState("");
  const [reply, setReply] = useState<Reply>();
  const [postedID, setPostedID] = useState<number>();
  const [mention, setMention] = useState<{ start: number; end: number; query: string }>();
  const [active, setActive] = useState(0);
  const editor = useRef<HTMLTextAreaElement>(null);
  const replyButton = useRef<HTMLButtonElement>(null);
  const sending = useRef(false);
  useLayoutEffect(() => {
    if (!reply) return;
    editor.current?.focus({ preventScroll: true });
    editor.current?.form?.scrollIntoView?.({ block: "nearest" });
  }, [reply]);
  const pendingCaret = useRef<number | null>(null);
  useLayoutEffect(() => {
    const caret = pendingCaret.current;
    if (caret === null) return;
    pendingCaret.current = null;
    editor.current?.focus();
    editor.current?.setSelectionRange(caret, caret);
  }, [draft]);
  const names = indexComposerMentionNames(agents);
  for (const agent of agents) names.set(agent.id.toLowerCase(), { id: agent.id, name: agent.id });
  const candidates = mention ? (getMentionCandidates(agents, mention.query) as MentionPickerUser[]) : [];
  const mentionIDs = [
    ...new Set(
      splitTextSegmentByMentions(draft, names).flatMap((item) => (item.type === "mention" ? [item.userId] : [])),
    ),
  ];

  const send = useMutation({
    mutationFn: post,
    retry: false,
    onMutate,
    onError,
    onSuccess: (comment, input) => {
      onSuccess(comment, input);
      setPostedID(comment.id);
      setMode("write");
      setDraft("");
      setReply(undefined);
      setMention(undefined);
    },
    onSettled: () => {
      sending.current = false;
    },
  });

  function submit(body: string) {
    if (sending.current) return;
    sending.current = true;
    send.mutate({ body, ids: mentionIDs, replyTo: reply?.replyTo });
  }
  function syncMention(input: HTMLTextAreaElement) {
    const end = input.selectionStart;
    const query = mentionQueryBeforeCursor(input.value.slice(0, end));
    setMention(
      query !== null && end === input.selectionEnd ? { start: end - 1 - query.length, end, query } : undefined,
    );
    setActive(0);
  }

  function chooseAgent(agent: MentionPickerUser) {
    if (!mention || send.isPending) return;
    const name = agent.display_name || agent.name || agent.id;
    const label = names.get(name.toLowerCase())?.id === agent.id ? name : agent.id;
    const token = mentionTokenSeparator(draft.slice(0, mention.start)) + "@" + label + " ";
    const caret = mention.start + token.length;
    pendingCaret.current = caret;
    setDraft(draft.slice(0, mention.start) + token + draft.slice(mention.end));
    setMention(undefined);
  }

  function editorKeys(event: KeyboardEvent<HTMLTextAreaElement>) {
    if (event.nativeEvent.isComposing || event.keyCode === 229) return;
    if (event.key === "Enter" && (event.metaKey || event.ctrlKey) && !event.shiftKey && !event.altKey) {
      event.preventDefault();
      if (!event.repeat) event.currentTarget.form?.requestSubmit();
      return;
    }
    if (!candidates.length) return;
    if (event.key === "Escape") {
      event.stopPropagation();
      setMention(undefined);
    } else if (event.key === "ArrowDown" || event.key === "ArrowUp") {
      event.preventDefault();
      const direction = event.key === "ArrowDown" ? 1 : -1;
      setActive((index) => (index + direction + candidates.length) % candidates.length);
    } else if (event.key === "Enter" && !event.shiftKey) {
      event.preventDefault();
      chooseAgent(candidates[active] ?? candidates[0]);
    }
  }

  function startReply(comment: Reply, button: HTMLButtonElement) {
    replyButton.current = button;
    send.reset();
    setMention(undefined);
    setReply(comment);
    setMode("write");
  }

  function showComment(id: number) {
    setPostedID(id);
  }

  function cancelReply() {
    setReply(undefined);
    setMention(undefined);
    setMode("write");
    replyButton.current?.focus();
  }

  function onEscapeKeyDown(event: globalThis.KeyboardEvent) {
    if (mention) {
      event.preventDefault();
      setMention(undefined);
    }
  }

  return {
    send,
    submit,
    postedID,
    showComment,
    cancelReply,
    startReply,
    onEscapeKeyDown,
    mode,
    setMode,
    draft,
    setDraft,
    reply,
    editor,
    setMention,
    candidates,
    active,
    chooseAgent,
    syncMention,
    editorKeys,
  };
}
