import DOMPurify from "dompurify";
import { Marked, marked } from "marked";
import { parseCitationDocument, type CitationSource } from "@/models/citations";
import type { MessageAttachment } from "@/models/attachments";
import type { MessageMention } from "@/models/conversations";
import { resolveImageAttachmentURL } from "./imageAttachments";
import { decorateMentionMarkup, decorateResolvedMentionText } from "./messageMentionMarkup";
import { decorateReport, reportRenderer, scionReference } from "./report";
import { escapeHTML } from "./mentions";

marked.setOptions({
  breaks: true,
  gfm: true,
});
marked.use({ extensions: [scionReference] });

export function renderMarkdown(content: unknown): string {
  return renderMarkdownWithCitations(content).html;
}

export type RenderedCitation = CitationSource & { number: number };

export type RenderedMarkdown = {
  html: string;
  cited: RenderedCitation[];
  byID: Map<string, RenderedCitation>;
};

export function renderMarkdownWithCitations(
  content: unknown,
  citationLabel: (title: string) => string = (title) => `查看引用：${title}`,
  attachments: readonly MessageAttachment[] | null = null,
  mentions?: readonly MessageMention[] | null,
  agentReport = false,
  agentFormatting = false,
): RenderedMarkdown {
  const citationDocument = parseCitationDocument(String(content ?? ""));
  const cited: RenderedCitation[] = [];
  const byID = new Map<string, RenderedCitation>();
  const formatAgent = agentReport || agentFormatting;
  const parser = formatAgent || citationDocument.sources.size ? new Marked({ breaks: true, gfm: true }) : null;
  parser?.use({ extensions: [scionReference] });
  if (formatAgent) parser?.use({ renderer: reportRenderer });
  const citationParser = citationDocument.sources.size ? parser : null;
  citationParser?.use({
    extensions: [
      {
        name: "csgclawCitation",
        level: "inline",
        start(source) {
          const numbered = source.indexOf("([");
          return numbered < 0 ? undefined : numbered;
        },
        tokenizer(source) {
          const numbered = /^\(\[([^\]\n]{1,300})\]\[([1-9]\d{0,5})\]\)/.exec(source);
          if (!numbered) return;
          return { type: "csgclawCitation", raw: numbered[0], id: numbered[2], title: numbered[1] };
        },
        renderer(token) {
          const id = String(token.id ?? "");
          const source = citationDocument.sources.get(id);
          if (!source) return escapeHTML(token.raw);
          let reference = byID.get(id);
          if (!reference) {
            reference = {
              ...source,
              title: String(token.title ?? source.title).trim(),
              number: Number(id),
            };
            cited.push(reference);
            byID.set(id, reference);
          }
          return `<button type="button" class="message-citation-link" data-citation-id="${escapeHTML(id)}" aria-label="${escapeHTML(citationLabel(reference.title))}">${escapeHTML(reference.title)}</button>`;
        },
      },
    ],
  });
  const source = agentReport && !citationDocument.sources.size ? String(content ?? "") : citationDocument.body;
  const raw = (parser ?? marked).parse(decorateMentionMarkup(source)) as string;
  const template = document.createElement("template");
  template.innerHTML = raw;
  if (attachments?.length) {
    template.content.querySelectorAll("img[src]").forEach((image) => {
      const url = resolveImageAttachmentURL(image.getAttribute("src") || "", attachments);
      if (url) image.setAttribute("src", url);
    });
  }
  template.innerHTML = DOMPurify.sanitize(template.innerHTML, {
    ADD_ATTR: ["target", "rel", "class", "data-user-id", "data-citation-id", "aria-label"],
    // Messages and reasoning share the application document, including while streaming.
    FORBID_TAGS: ["style", "link"],
    FORBID_ATTR: ["style"],
    USE_PROFILES: { html: true },
  });
  if (mentions?.length) decorateResolvedMentionText(template.content, mentions);
  template.content.querySelectorAll("a[href]").forEach((link) => {
    // A scheduling receipt stays inside the current workspace.
    if (/^#\/scheduled-tasks\?task=[\w%-]+$/.test(link.getAttribute("href") ?? "")) {
      link.setAttribute("target", "_self");
      return;
    }
    link.setAttribute("target", "_blank");
    link.setAttribute("rel", "noopener noreferrer");
  });
  if (formatAgent) decorateReport(template.content);
  return { html: template.innerHTML, cited, byID };
}
