import styles from "./ComposerQuoteChips.module.css";
import { X } from "lucide-react";
import type { TranslateFn } from "@/models/conversations";
import type { QuoteChip } from "@/models/composerQuotes";

export type ComposerQuoteChipsProps = {
  chips: readonly QuoteChip[];
  onRemove: (id: string) => void;
  t: TranslateFn;
};

/**
 * Quoted excerpts waiting above the composer, newest first.
 *
 * Read-only rows: quoting is not a navigation affordance, so only the dismiss
 * control is interactive. The row itself never wraps — a long excerpt is
 * ellipsised and the full text still travels with the message.
 */
export function ComposerQuoteChips({ chips, onRemove, t }: ComposerQuoteChipsProps) {
  if (chips.length === 0) return null;
  return (
    <div className={styles.list} role="group" aria-label={t("selectionQuoteList")}>
      {chips.map((chip) => (
        <div key={chip.id} className={styles.chip}>
          <span className={styles.label}>{t("selectionQuote")}</span>
          {chip.author ? <span className={styles.author}>{chip.author}</span> : null}
          {chip.time ? <span className={styles.time}>{`· ${chip.time}`}</span> : null}
          <span className={styles.preview}>{chip.preview}</span>
          <button
            type="button"
            className={styles.remove}
            aria-label={t("selectionQuoteRemove")}
            onClick={() => onRemove(chip.id)}
          >
            <X aria-hidden="true" />
          </button>
        </div>
      ))}
    </div>
  );
}
