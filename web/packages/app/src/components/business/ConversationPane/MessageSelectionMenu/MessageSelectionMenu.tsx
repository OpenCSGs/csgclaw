import styles from "./MessageSelectionMenu.module.css";
import { Quote } from "lucide-react";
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
  onQuote?: (selection: MessageSelection) => boolean | Promise<boolean>;
  onDismiss: () => void;
  t: TranslateFn;
};

type Feedback = "idle" | "busy" | "copied" | "failed";

/** Shared object identity: React must not re-apply this on every render. */
const hiddenUntilPositioned = { visibility: "hidden" } as const;

/**
 * Visual layer for the selection menu. Positioning is computed by the owner hook
 * and applied as a transform inside the scroll container, so the menu travels
 * with the quoted sentence instead of floating over the viewport.
 *
 * `group` semantics rather than `menu`: this popover never takes focus, so
 * claiming menu keyboard behaviour would promise more than the UI delivers.
 */
export function MessageSelectionMenu({ menu, menuRef, onQuote, onDismiss, t }: MessageSelectionMenuProps) {
  const [feedback, setFeedback] = useState<Feedback>("idle");
  const timerRef = useRef<number | null>(null);
  const selectionText = menu?.selection.text ?? "";

  // A copy confirmation belongs to one selection; it must not survive the next.
  useEffect(() => {
    if (menu) return;
    setFeedback("idle");
    if (timerRef.current != null) {
      window.clearTimeout(timerRef.current);
      timerRef.current = null;
    }
  }, [menu]);

  useEffect(
    () => () => {
      if (timerRef.current != null) window.clearTimeout(timerRef.current);
    },
    [],
  );

  if (!menu) return null;

  const busy = feedback === "busy";

  const copy = async () => {
    if (busy || !selectionText) return;
    setFeedback("busy");
    const ok = await writeTextToClipboard(selectionText);
    if (!ok) {
      setFeedback("failed");
      return;
    }
    setFeedback("copied");
    timerRef.current = window.setTimeout(onDismiss, 900);
  };

  const quote = async () => {
    if (busy || !onQuote) return;
    setFeedback("busy");
    if (await onQuote(menu.selection)) {
      onDismiss();
      return;
    }
    setFeedback("failed");
  };

  return (
    <div
      ref={menuRef}
      className={styles.menu}
      role="group"
      aria-label={t("selectionMenuLabel")}
      // Constant identity: the hook owns transform/visibility, and React must
      // never re-apply (and thereby reset) them on a re-render.
      style={hiddenUntilPositioned}
      onMouseDown={(event) => {
        // Keep the text selected: losing it would let the browser collapse the
        // range and close the menu before the click lands.
        event.preventDefault();
      }}
    >
      {onQuote ? (
        <button type="button" className={styles.item} disabled={busy} onClick={() => void quote()}>
          <Quote aria-hidden="true" className={styles.icon} />
          <span>{t("selectionQuote")}</span>
        </button>
      ) : null}
      <button type="button" className={styles.item} disabled={busy} onClick={() => void copy()}>
        <CopyMessageIcon />
        <span>{feedback === "copied" ? t("copiedToClipboard") : t("copyToClipboard")}</span>
      </button>
      {feedback === "failed" ? (
        <span className={styles.error} role="status">
          {t("selectionActionFailed")}
        </span>
      ) : null}
    </div>
  );
}
