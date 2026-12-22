import DOMPurify from "dompurify";
import { Marked } from "marked";
import { escapeHTML } from "@/components/business/MessageContent/mentions";

// Repository documents use GFM without the chat mention or citation transforms.
const markdown = new Marked({
  gfm: true,
  renderer: {
    // The file browser exposes blobs, not raw images. Don't fetch third-party
    // resources on the user's behalf when opening a repository document.
    image({ href, text }) {
      return `<a href="${escapeHTML(href)}">${escapeHTML(text || href)}</a>`;
    },
  },
});

export function renderScionMarkdown(text: string, source: string) {
  const template = document.createElement("template");
  template.innerHTML = DOMPurify.sanitize(markdown.parse(text, { async: false }), {
    ALLOWED_TAGS: [
      "a",
      "blockquote",
      "br",
      "code",
      "del",
      "details",
      "em",
      "h1",
      "h2",
      "h3",
      "h4",
      "h5",
      "h6",
      "hr",
      "input",
      "kbd",
      "li",
      "ol",
      "p",
      "pre",
      "strong",
      "sub",
      "summary",
      "sup",
      "table",
      "tbody",
      "td",
      "th",
      "thead",
      "tr",
      "ul",
    ],
    ALLOWED_ATTR: ["align", "checked", "href", "start", "title"],
    ALLOW_DATA_ATTR: false,
    ALLOW_ARIA_ATTR: false,
  });
  for (const input of template.content.querySelectorAll("input")) {
    input.type = "checkbox";
    input.disabled = true;
  }
  for (const link of template.content.querySelectorAll<HTMLAnchorElement>("a[href]")) {
    // Resolve sibling docs against the same repository snapshot, never the app URL.
    const href = link.getAttribute("href") ?? "";
    const url = URL.canParse(href, source) ? new URL(href, source) : null;
    if (!url || !["https:", "http:", "mailto:"].includes(url.protocol)) {
      link.removeAttribute("href");
      continue;
    }
    link.href = url.href;
    link.target = "_blank";
    link.rel = "noopener noreferrer";
  }
  for (const table of template.content.querySelectorAll("table")) {
    const scroll = document.createElement("div");
    table.replaceWith(scroll);
    scroll.append(table);
  }
  return template.innerHTML;
}
