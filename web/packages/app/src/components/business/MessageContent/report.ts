import type { RendererObject, Token, TokenizerAndRendererExtension } from "marked";
import { escapeHTML } from "./mentions";
import styles from "./MessageContent.module.css";

// Parse only prose. Marked consumes fenced and inline code before looking inside it.
export const scionReference: TokenizerAndRendererExtension = {
  name: "scionReference",
  level: "inline",
  start(source) {
    const index = source.indexOf("<scion_ref>");
    return index < 0 ? undefined : index;
  },
  tokenizer(source) {
    const match = /^<scion_ref>([^<]*)<\/scion_ref>/.exec(source);
    if (!match) return;
    return { type: "scionReference", raw: match[0], payload: match[1] };
  },
  renderer(token) {
    try {
      const reference = JSON.parse(token.payload) as Record<string, unknown> | null;
      const repository = String(reference?.repository ?? "");
      const kind = String(reference?.type ?? "");
      const objectID = String(reference?.id ?? "");
      const revision = String(reference?.revision ?? "");
      const label = String(reference?.label ?? "");
      const url = new URL(String(reference?.url ?? ""));
      if (
        url.protocol !== "https:" ||
        url.origin !== "https://scion.opencsg.com" ||
        url.username ||
        url.password ||
        !repository ||
        !kind ||
        !objectID ||
        !label.trim()
      ) {
        return escapeHTML(`#${objectID || "?"}`);
      }
      const detail = [repository, kind, objectID, revision].filter(Boolean).join(" · ");
      return `<a class="message-scion-reference" href="${escapeHTML(url.href)}" target="_blank" rel="noopener noreferrer" title="${escapeHTML(detail)}">#${escapeHTML(label)}</a>`;
    } catch {
      return escapeHTML("Scion reference");
    }
  },
};

// Keep Markdown's inline parser (including links and citations) inside each
// line. Literal separators survive Range.toString without adding visible rows.
export const reportRenderer: RendererObject = {
  space({ raw }) {
    // The paragraph margin accounts for one blank line. Keep any extra
    // blank lines visible as well as present in the selection.
    const extra = raw.match(/\n{3,}/)?.[0];
    if (!extra) return escapeHTML(raw);
    return escapeHTML(raw).replace(extra, '\n\n<div class="' + styles.blankLines + '">' + extra.slice(2) + "</div>");
  },
  paragraph({ raw, text, tokens }) {
    const lines: Token[][] = [[]];
    for (const token of tokens) {
      const line = lines[lines.length - 1];
      if (token.type !== "br") {
        line.push(token);
        continue;
      }
      const spaces = token.raw.match(/^[ \t]+/)?.[0];
      if (spaces) line.push({ type: "text", raw: spaces, text: spaces });
      lines.push([]);
    }
    const blocks: string[] = [];
    const diagram: string[] = [];
    const flushDiagram = () => {
      if (!diagram.length) return;
      blocks.push("<pre><code>" + escapeHTML(diagram.join("\n")) + "</code></pre>");
      diagram.length = 0;
    };
    for (const line of lines) {
      const source = line.map((token) => token.raw).join("");
      if (/^\s*(?:[┌┐│├┼└┘─┬┴┤╭╰╔║╚]|[+][-+]{2,})/.test(source)) {
        diagram.push(source);
        continue;
      }
      flushDiagram();
      const html = this.parser.parseInline(line);
      // Split packed plain-text summaries visually, without adding newlines.
      const items =
        line.length === 1 && line[0].type === "text" && marker.test(source) ? html.split(/(?=[①-⑳])/u) : [html];
      blocks.push(items.map((item) => '<div data-report-line class="' + styles.line + '">' + item + "</div>").join(""));
    }
    flushDiagram();
    return '<div class="' + styles.paragraph + '">' + blocks.join("\n") + "</div>" + escapeHTML(raw.slice(text.length));
  },
};

// Report summaries have a small, known vocabulary of section headings. A
// generic Han-run-before-colon rule also catches ordinary prose such as
// "注意：…", so keep the whitelist explicit.
const section = /^(?:各项结果|工作区现状|待验证项|归档路径)(?:（\p{Script=Han}{1,12}）)?(?=：)/u;
const marker = /^[①-⑳][ \t]*/;
const maxUnbreakableIdentifierLength = 16;
const inline =
  /(?:https?:\/\/|www\.)[^\s，。；]+|(?:[A-Za-z]:[\\/]|\/)(?:[\w.-]+[\\/])+[\w.-]+|(?<![A-Za-z0-9_-])[A-Za-z0-9_]+(?:-[A-Za-z0-9_]+)+|→/g;

function span(className: string, text: string) {
  const element = document.createElement("span");
  element.className = className;
  element.textContent = text;
  return element;
}

function decorateLine(line: Element) {
  const first = line.firstChild;
  if (!(first instanceof Text)) return;
  const prefix = marker.exec(first.data)?.[0];
  if (prefix) {
    line.classList.add(styles.item);
    first.before(span(styles.marker, prefix));
    first.deleteData(0, prefix.length);
  } else if (section.test(first.data)) {
    line.classList.add(styles.section);
  } else {
    return;
  }
  const label = (prefix ? /^(?!https?:|\d{1,2}:)[^：:\n]{1,48}(?=[：:])/ : section).exec(first.data)?.[0];
  if (label) {
    first.before(span(styles.label, label));
    first.deleteData(0, label.length);
  }
}

function decorateText(node: Text) {
  const fragment = document.createDocumentFragment();
  let cursor = 0;
  for (const match of node.data.matchAll(inline)) {
    const value = match[0];
    if (/^(?:https?:\/\/|www\.)/.test(value)) continue;
    const path = value.includes("/") || value.includes("\\");
    if (!path && value.length > maxUnbreakableIdentifierLength) continue;
    const style = path ? styles.path : value === "→" ? styles.arrow : styles.identifier;
    fragment.append(node.data.slice(cursor, match.index), span(style, value));
    cursor = match.index + value.length;
  }
  if (cursor) {
    fragment.append(node.data.slice(cursor));
    node.replaceWith(fragment);
  }
}

export function decorateReport(root: DocumentFragment) {
  root.querySelectorAll("." + styles.line).forEach(decorateLine);
  const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT);
  const nodes: Text[] = [];
  for (let node = walker.nextNode(); node; node = walker.nextNode()) {
    if (node instanceof Text && !node.parentElement?.closest("pre, code, a, button, .message-mention"))
      nodes.push(node);
  }
  nodes.forEach(decorateText);
  root.querySelectorAll("table").forEach((table) => {
    const scroll = document.createElement("div");
    scroll.className = styles.tableScroll;
    table.replaceWith(scroll);
    scroll.append(table);
  });
}
