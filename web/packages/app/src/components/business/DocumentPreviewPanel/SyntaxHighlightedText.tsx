import documentPreviewPanelStyles from "./DocumentPreviewPanel.module.css";
import { useEffect, useState } from "react";
import DOMPurify from "dompurify";
import type { SyntaxLanguage } from "./syntaxLanguages";
import { syntaxHighlighter } from "./syntaxHighlighter";

async function highlight(text: string, language: SyntaxLanguage) {
  const instance = await syntaxHighlighter(language);
  return instance.codeToHtml(text, {
    defaultColor: "light",
    lang: language,
    themes: { dark: "github-dark", light: "github-light" },
  });
}

export function SyntaxHighlightedText({
  language,
  scale,
  text,
  t,
}: {
  language: SyntaxLanguage;
  scale: number;
  text: string;
  t: (key: string) => string;
}) {
  const [html, setHTML] = useState("");
  const [failed, setFailed] = useState(false);

  useEffect(() => {
    let cancelled = false;
    setHTML("");
    setFailed(false);
    void highlight(text, language)
      .then((result) => {
        if (!cancelled) {
          setHTML(DOMPurify.sanitize(result));
        }
      })
      .catch(() => {
        if (!cancelled) {
          setFailed(true);
        }
      });
    return () => {
      cancelled = true;
    };
  }, [language, text]);

  if (failed) {
    return (
      <pre className={documentPreviewPanelStyles["document-preview-text"]} style={{ fontSize: `${scale}em` }}>
        {text}
      </pre>
    );
  }
  if (!html) {
    return <div className={documentPreviewPanelStyles["document-preview-status"]}>{t("attachmentPreviewLoading")}</div>;
  }
  return (
    <div
      className={documentPreviewPanelStyles["document-preview-shiki"]}
      data-language={language}
      style={{ fontSize: `${scale}em` }}
      dangerouslySetInnerHTML={{ __html: html }}
    />
  );
}
