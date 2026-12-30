import styles from "./MessageSelectionMenu.module.css";
import { Check } from "lucide-react";
import { QuoteIcon } from "@/components/business/Icons";
import { useEffect, useRef, useState } from "react";
import type { RefObject } from "react";
import { writeTextToClipboard } from "@/shared/lib/clipboard";
import type { TranslateFn } from "@/models/conversations";
import { CopyMessageIcon } from "../MessageActionIcons";
import type { MessageSelection, MessageSelectionMenuState } from "./useMessageSelectionMenu";

export type MessageSelectionMenuProps = {
  menu: MessageSelectionMenuState | null;
  menuRef: RefObject<HTMLDivElement | null>;
  /** Omitted when the surface has no composer to quote into. */
  onQuote?: (selection: MessageSelection) => void;
  onDismiss: () => void;
  t: TranslateFn;
};

type CopyState = "idle" | "busy" | "copied" | "failed";

const copyFeedbackMs = 900;

/**
 * Visual layer for the selection menu; the owner hook computes the transform.
 *
 * The menu starts hidden through CSS and is revealed by the first measurement,
 * so React never owns the inline style it would otherwise reset on re-render.
 * Buttons keep a fixed width on purpose: a label that grows would need a
 * re-measure while the menu is open, so copy confirmation is an icon swap plus a
 * live-region announcement instead.
 *
 * `group` semantics rather than `menu`: this popover never takes focus, so
 * claiming menu keyboard behaviour would promise more than the UI delivers.
 */
export function MessageSelectionMenu({ menu, menuRef, onQuote, onDismiss, t }: MessageSelectionMenuProps) {
  const [copyState, setCopyState] = useState<CopyState>("idle");
  const timerRef = useRef<number | null>(null);
  const selectionText = menu?.copyText ?? menu?.selection.text ?? "";
  // Identity of the selection, not of its text: the same words picked elsewhere
  // are a new selection, and the previous confirmation (with its timer) must not
  // follow it over and close the menu the user is now looking at.
  const selectionKey = menu?.key ?? null;
  // Latest identity for async continuations: the closure captured at click time
  // holds the first-frame key, so an await-resumed copy must read this ref rather
  // than the stale closure value.
  const selectionKeyRef = useRef(selectionKey);
  selectionKeyRef.current = selectionKey;

  // Feedback belongs to one selection; a new one starts clean, and unmounting
  // must not leave a timer running.
  useEffect(() => {
    setCopyState("idle");
    return () => {
      if (timerRef.current != null) window.clearTimeout(timerRef.current);
      timerRef.current = null;
    };
  }, [selectionKey]);

  if (!menu) return null;

  const copy = async () => {
    if (copyState === "busy" || !selectionText) return;
    const capturedKey = selectionKeyRef.current;
    const capturedText = selectionText;
    setCopyState("busy");
    const copied = await writeTextToClipboard(capturedText);
    // The selection changed while the clipboard call was pending: this continuation
    // belongs to a menu that no longer exists, so leave the new one untouched.
    if (selectionKeyRef.current !== capturedKey) return;
    if (!copied) {
      setCopyState("failed");
      return;
    }
    if (timerRef.current != null) {
      window.clearTimeout(timerRef.current);
      timerRef.current = null;
    }
    setCopyState("copied");
    timerRef.current = window.setTimeout(() => {
      timerRef.current = null;
      setCopyState("idle");
      onDismiss();
    }, copyFeedbackMs);
  };

  return (
    <div
      ref={menuRef}
      className={styles.menu}
      role="group"
      aria-label={t("selectionMenuLabel")}
      onMouseDown={(event) => {
        // Keep the text selected: losing it would let the browser collapse the
        // range and close the menu before the click lands.
        event.preventDefault();
      }}
    >
      {onQuote ? (
        <button
          type="button"
          className={styles.item}
          onClick={() => {
            onQuote(menu.selection);
            onDismiss();
          }}
        >
          <QuoteIcon aria-hidden="true" className={styles.icon} />
          <span>{t("selectionQuote")}</span>
        </button>
      ) : null}
      <button type="button" className={styles.item} disabled={copyState === "busy"} onClick={() => void copy()}>
        {copyState === "copied" ? <Check aria-hidden="true" className={styles.icon} /> : <CopyMessageIcon />}
        <span>{t("copyToClipboard")}</span>
      </button>
      <span className="sr-only" role="status">
        {copyState === "copied" ? t("copiedToClipboard") : copyState === "failed" ? t("copyTextFailed") : ""}
      </span>
    </div>
  );
}
