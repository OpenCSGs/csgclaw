import {
  composerSegmentsFromMessageContent,
  getComposerScionReferenceState,
  parseComposerSegments,
  normalizeComposerSegments,
  segmentsToPlainText,
  serializeComposerSegments,
  replaceScionReferenceQueryWithToken,
  renderComposerSegments,
  removeComposerResourceToken,
  type ComposerSegment,
} from "@/models/composer";

const issue: Extract<ComposerSegment, { type: "scion-reference" }> = {
  type: "scion-reference",
  repository: "demo/project",
  objectType: "issue",
  objectID: "32",
  label: "issue · #32 · export | fix",
  url: "https://scion.opencsg.com/demo/project/issues/32",
};

it("keeps same-numbered Scion objects distinct and preserves the exact selected revision", () => {
  const segments: ComposerSegment[] = [
    { type: "text", text: "@dev check " },
    issue,
    { type: "text", text: " and " },
    {
      ...issue,
      objectType: "review",
      revision: "2",
      label: "review · #32 · v2 → release",
      url: "https://scion.opencsg.com/demo/project/reviews/32",
    },
    { type: "text", text: " plus failed run " },
    {
      ...issue,
      objectType: "pipeline",
      objectID: "701",
      label: "pipeline · #701 · failed",
      url: "https://scion.opencsg.com/demo/project/pipelines/701",
    },
  ];
  const serialized = serializeComposerSegments(segments);
  expect(serialized).toContain("<scion_ref>");
  expect(composerSegmentsFromMessageContent(serialized, new Map())).toEqual(normalizeComposerSegments(segments));
  expect(segmentsToPlainText(segments)).toContain("#review · #32 · v2 → release");
});

it("leaves malformed reference markup as readable text", () => {
  expect(composerSegmentsFromMessageContent("<scion_ref>%ZZ</scion_ref>", new Map())).toEqual([
    { type: "text", text: "<scion_ref>%ZZ</scion_ref>" },
  ]);
});

it("opens a query after text and ignores URL fragments and Markdown headings", () => {
  const editor = document.createElement("div");
  editor.contentEditable = "true";
  editor.textContent = "please inspect #32";
  document.body.append(editor);
  const range = document.createRange();
  range.setStart(editor.firstChild!, editor.textContent!.length);
  range.collapse(true);
  window.getSelection()!.removeAllRanges();
  window.getSelection()!.addRange(range);
  expect(getComposerScionReferenceState(editor)?.query).toBe("32");
  editor.textContent = "https://example.test/a#32";
  range.setStart(editor.firstChild!, editor.textContent.length);
  range.collapse(true);
  window.getSelection()!.removeAllRanges();
  window.getSelection()!.addRange(range);
  expect(getComposerScionReferenceState(editor)).toBeNull();
  editor.textContent = "## heading";
  range.setStart(editor.firstChild!, editor.textContent.length);
  range.collapse(true);
  window.getSelection()!.removeAllRanges();
  window.getSelection()!.addRange(range);
  expect(getComposerScionReferenceState(editor)).toBeNull();
  editor.textContent = "`code #32`";
  range.setStart(editor.firstChild!, editor.textContent.length - 1);
  range.collapse(true);
  window.getSelection()!.removeAllRanges();
  window.getSelection()!.addRange(range);
  expect(getComposerScionReferenceState(editor)).toBeNull();
  editor.remove();
});

it("opens the picker for a bare hash with an empty query", () => {
  const editor = document.createElement("div");
  editor.contentEditable = "true";
  editor.innerHTML = "<div>#</div>";
  document.body.append(editor);
  const range = document.createRange();
  // Chromium may report the caret at the contenteditable block boundary.
  range.setStart(editor, 1);
  range.collapse(true);
  window.getSelection()!.removeAllRanges();
  window.getSelection()!.addRange(range);
  expect(getComposerScionReferenceState(editor)?.query).toBe("");
  editor.textContent = "#branch:v3-lightgbm";
  range.setStart(editor.firstChild!, editor.textContent.length);
  range.collapse(true);
  window.getSelection()!.removeAllRanges();
  window.getSelection()!.addRange(range);
  expect(getComposerScionReferenceState(editor)?.query).toBe("branch:v3-lightgbm");
  editor.remove();
});

it.each(["# ", "#32 ", "#32 branch:v3", "#关键词 后续", "#32\u00a0more", "#32\u3000后续", "#32\tmore", "#32\nmore"])(
  "ends the Scion query at whitespace in %s",
  (text) => {
    const editor = document.createElement("div");
    editor.textContent = text;
    document.body.append(editor);
    window.getSelection()!.collapse(editor.firstChild, text.length);
    expect(getComposerScionReferenceState(editor)).toBeNull();
    editor.remove();
  },
);

it("only matches a new hash after the previous query has ended", () => {
  const editor = document.createElement("div");
  editor.textContent = "#32 more #44";
  document.body.append(editor);
  window.getSelection()!.collapse(editor.firstChild, editor.textContent.length);
  expect(getComposerScionReferenceState(editor)).toMatchObject({ query: "44", startOffset: 9, endOffset: 12 });
  editor.remove();
});

it("replaces the active query with a removable structured token", () => {
  const editor = document.createElement("div");
  editor.contentEditable = "true";
  editor.textContent = "please inspect #32";
  document.body.append(editor);
  const range = document.createRange();
  range.setStart(editor.firstChild!, editor.textContent!.length);
  range.collapse(true);
  window.getSelection()!.removeAllRanges();
  window.getSelection()!.addRange(range);
  expect(replaceScionReferenceQueryWithToken(editor, getComposerScionReferenceState(editor), issue)).toBe(true);
  expect(editor.querySelector("[data-composer-scion-reference]")).toBeTruthy();
  expect(parseComposerSegments(editor)).toContainEqual(issue);
  editor.remove();
});

it("provides an accessible remove control for a selected reference", () => {
  const editor = document.createElement("div");
  renderComposerSegments(editor, [issue], "Remove");
  const remove = editor.querySelector<HTMLButtonElement>("[data-composer-scion-reference-remove]");
  expect(remove?.getAttribute("aria-label")).toContain("Remove");
  expect(remove && removeComposerResourceToken(editor, remove)).toBe(true);
  expect(parseComposerSegments(editor)).toEqual([]);
});

it("preserves a repository file at its selected revision alongside a removable issue", () => {
  const file: ComposerSegment = {
    ...issue,
    objectType: "file",
    objectID: "docs/plan.pdf",
    label: "plan.pdf · main@c72e815",
    revision: "c72e815ab6",
    url: "https://scion.opencsg.com/demo/project/blob/c72e815ab6/docs/plan.pdf",
  };
  const draft = [issue, file];
  const editor = document.createElement("div");
  renderComposerSegments(editor, draft, "Remove");
  expect(parseComposerSegments(editor)).toEqual(draft);
  expect(composerSegmentsFromMessageContent(serializeComposerSegments(draft), new Map())).toEqual(draft);
  expect(segmentsToPlainText([file])).toBe(file.label);
  const first = editor.querySelector<HTMLButtonElement>("[data-composer-scion-reference-remove]");
  expect(removeComposerResourceToken(editor, first)).toBe(true);
  expect(parseComposerSegments(editor)).toEqual([file]);
});
