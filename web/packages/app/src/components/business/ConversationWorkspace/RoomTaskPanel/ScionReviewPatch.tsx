import { useEffect, useMemo, useState } from "react";
import type { ThemedToken } from "@shikijs/core";
import type { ScionReviewFile } from "@/api/scionRooms";
import type { TranslateFn } from "@/models/conversations";
import { parseReviewPatch, unifiedRows, type DiffLine, type DiffRow } from "@/models/scionReviewDiff";
import { syntaxHighlighter, syntaxLanguageForFile } from "@/components/business/DocumentPreviewPanel";
import styles from "./ScionReviewFiles.module.css";

function usePatchTokens(path: string, rows: DiffRow[] | undefined) {
  const [tokens, setTokens] = useState<Map<DiffLine, ThemedToken[]>>();
  useEffect(() => {
    const lang = syntaxLanguageForFile(path, "");
    if (!lang || !rows) return;
    let cancelled = false;
    const lines = rows.flatMap((row) => ("header" in row ? [] : [row.before, row.after]));
    const size = lines.reduce((sum, line) => sum + (line?.text.length ?? 0), 0);
    if (size > 200000) return;
    void syntaxHighlighter(lang)
      .then((highlighter) => {
        if (cancelled) return;
        const theme = document.documentElement.dataset.theme === "dark" ? "github-dark" : "github-light";
        const result = new Map<DiffLine, ThemedToken[]>();
        for (const side of ["before", "after"] as const) {
          const code = rows.flatMap((row) => ("header" in row || !row[side] ? [] : [row[side]]));
          const highlighted = highlighter.codeToTokensBase(code.map((line) => line.text).join("\n"), { lang, theme });
          code.forEach((line, index) => result.set(line, highlighted[index]));
        }
        setTokens(result);
      })
      .catch(() => {
        if (!cancelled) setTokens(undefined);
      });
    return () => {
      cancelled = true;
    };
  }, [path, rows]);
  return tokens;
}

export function ScionReviewPatch({ file, split, t }: { file: ScionReviewFile; split: boolean; t: TranslateFn }) {
  const patch = useMemo(() => (file.patch ? parseReviewPatch(file.patch) : null), [file.patch]);
  const tokens = usePatchTokens(file.path, patch?.rows);
  const rows = useMemo(() => patch && (split ? patch.rows : unifiedRows(patch.rows)), [patch, split]);
  if (!file.patch || file.binary) {
    return <p role="status">{t(file.binary ? "scionReviewBinary" : "scionReviewNoPatch")}</p>;
  }
  if (!patch || !rows)
    return (
      <pre className={styles.raw} tabIndex={0} aria-label={file.path}>
        {file.patch}
      </pre>
    );

  function code(line: DiffLine | undefined, oldNumber?: number) {
    const parts = line && tokens?.get(line);
    return (
      <div className={styles.line} data-change={line?.sign} data-empty={!line}>
        {oldNumber !== undefined && <span className={styles.number}>{oldNumber || ""}</span>}
        <span className={styles.number}>{oldNumber !== undefined && line?.sign === "-" ? "" : line?.number}</span>
        <span className={styles.sign}>{line?.sign}</span>
        <code>
          {parts
            ? parts.map((token, index) => (
                <span key={index} style={{ color: token.color }}>
                  {token.content}
                </span>
              ))
            : line?.text}
        </code>
      </div>
    );
  }

  return (
    <>
      <div className={styles.summary}>
        <span data-change="A">+{patch.additions}</span>
        <span data-change="D">−{patch.deletions}</span>
      </div>
      <div className={styles.patch} data-split={split} role="region" aria-label={file.path} tabIndex={0}>
        {rows.map((row, index) => {
          if ("header" in row)
            return (
              <div key={index} className={styles.range}>
                {row.header}
              </div>
            );
          if (split) {
            return (
              <div key={index} className={styles.diffRow}>
                {code(row.before)}
                {code(row.after)}
              </div>
            );
          }
          return (
            <div key={index} className={styles.diffRow}>
              {code(row.after ?? row.before, row.before?.number ?? 0)}
            </div>
          );
        })}
      </div>
    </>
  );
}
