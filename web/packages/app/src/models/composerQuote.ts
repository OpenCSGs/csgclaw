import { insertPlainTextAtSelection, placeCaretAtEnd } from "./composer";

/**
 * Append text to the message composer at the caret end.
 *
 * The menu sits on top of the transcript, so the composer caret is stale by the
 * time the user clicks: appending is the only position that cannot split a
 * sentence the user did not point at. Programmatic insertion emits no DOM input
 * event, so one is dispatched to keep the composer's draft state in sync — the
 * same handshake `useChatTools` uses when it inserts a reference into the draft.
 */
export function insertComposerText(editor: HTMLElement | null, text: string): boolean {
  if (!editor || !text) return false;
  if (editor.getAttribute("contenteditable") === "false") return false;
  editor.focus({ preventScroll: true });
  placeCaretAtEnd(editor);
  insertPlainTextAtSelection(text);
  editor.dispatchEvent(new Event("input", { bubbles: true }));
  return true;
}
