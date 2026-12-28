import { createHighlighterCore, type HighlighterCore } from "@shikijs/core";
import { createJavaScriptRegexEngine } from "@shikijs/engine-javascript";
import type { SyntaxLanguage } from "./syntaxLanguages";
import { syntaxLanguages } from "./syntaxLanguages";

let highlighterPromise: Promise<HighlighterCore> | null = null;
const languageLoads = new Map<SyntaxLanguage, Promise<void>>();

function highlighter() {
  highlighterPromise ??= createHighlighterCore({
    engine: createJavaScriptRegexEngine(),
    langs: [],
    themes: [import("@shikijs/themes/github-light"), import("@shikijs/themes/github-dark")],
  });
  return highlighterPromise;
}

export async function syntaxHighlighter(language: SyntaxLanguage) {
  const instance = await highlighter();
  if (!instance.getLoadedLanguages().includes(language)) {
    let load = languageLoads.get(language);
    if (!load) {
      load = syntaxLanguages[language]().then((module) => instance.loadLanguage(module.default));
      languageLoads.set(language, load);
    }
    await load;
  }
  return instance;
}
