import {
  type ComposerSegment,
  composerSegmentsFromMessageContent,
  getComposerMentionState,
  getComposerSlashQueryAtSelection,
  getComposerSlashState,
  getCollapsedSelectionTextOffset,
  getMentionCandidates,
  indexComposerMentionNames,
  createSlashTokenElement,
  insertComposerLineBreak,
  insertPlainTextAtSelection,
  isComposerKeyboardEventComposing,
  mentionQueryBeforeCursor,
  mentionTokenSeparator,
  normalizeComposerSegments,
  normalizeComposerSegmentsForDisplay,
  normalizeTextMentions,
  parseComposerSegments,
  renderComposerSegments,
  removeAdjacentMentionToken,
  replaceComposerSlashWithSegments,
  replaceMentionQueryWithToken,
  segmentsToPlainText,
  serializeComposerSegments,
  splitTextSegmentByMentions,
  updateDrafts,
} from "@/models/composer";

function createComposerRoot() {
  const root = document.createElement("div");
  root.contentEditable = "true";
  document.body.append(root);
  return root;
}

it("restores serialized mention markup as composer segments", () => {
  const content = 'look <at user_id="user-1">Alice</at> now';
  const segments = composerSegmentsFromMessageContent(content, new Map());

  expect(segments).toEqual([
    { type: "text", text: "look " },
    { type: "mention", userId: "user-1", userName: "Alice" },
    { type: "text", text: " now" },
  ]);
  expect(serializeComposerSegments(segments)).toBe(content);
});

it.each([
  { type: "slash", text: "/Create Agent" },
  {
    type: "resource",
    text: "summarize",
    resource: { source: "skill", id: "summarize", type: "skill", name: "summarize" },
  },
] satisfies ComposerSegment[])("deletes an entire $type shortcut after its spacer", (shortcut) => {
  const root = createComposerRoot();
  renderComposerSegments(root, [shortcut, { type: "text", text: " Keep this draft." }]);
  const selection = window.getSelection()!;
  selection.collapse(root.lastChild, 1);

  expect(removeAdjacentMentionToken(root, "backward")).toBe(true);
  expect(parseComposerSegments(root)).toEqual([{ type: "text", text: "Keep this draft." }]);
  expect(selection.anchorOffset).toBe(0);
  root.remove();
});

function placeCaret(textNode: Text, offset = textNode.textContent?.length ?? 0) {
  const selection = window.getSelection();
  const range = document.createRange();
  range.setStart(textNode, offset);
  range.collapse(true);
  selection?.removeAllRanges();
  selection?.addRange(range);
}

describe("composer model helpers", () => {
  afterEach(() => {
    document.body.replaceChildren();
    window.getSelection()?.removeAllRanges();
  });

  it("renders and parses text, line breaks, and mention tokens", () => {
    const root = createComposerRoot();
    renderComposerSegments(root, [
      { type: "text", text: "Hello\n" },
      { type: "mention", userId: "u-1", userName: "Alice" },
      { type: "text", text: " welcome" },
    ]);

    expect(root.querySelector("[data-user-id='u-1']")).toHaveTextContent("@Alice");
    expect(parseComposerSegments(root)).toEqual([
      { type: "text", text: "Hello\n" },
      { type: "mention", userId: "u-1", userName: "Alice" },
      { type: "text", text: " welcome" },
    ]);
    expect(segmentsToPlainText(parseComposerSegments(root))).toBe("Hello\n@Alice welcome");
  });

  it("inserts a visible trailing line break with one Shift+Enter action", () => {
    const root = createComposerRoot();
    const text = document.createTextNode("first");
    root.append(text);
    placeCaret(text);

    insertComposerLineBreak(root);

    expect(root.querySelectorAll("br:not([data-composer-caret-anchor])")).toHaveLength(1);
    expect(root.querySelectorAll('[data-composer-caret-anchor="true"]')).toHaveLength(1);
    insertPlainTextAtSelection("second");
    expect(parseComposerSegments(root)).toEqual([{ type: "text", text: "first\nsecond" }]);
  });

  it("keeps repeated trailing line breaks distinct without accumulating caret anchors", () => {
    const root = createComposerRoot();
    const text = document.createTextNode("first");
    root.append(text);
    placeCaret(text);

    insertComposerLineBreak(root);
    insertComposerLineBreak(root);

    expect(root.querySelectorAll("br:not([data-composer-caret-anchor])")).toHaveLength(2);
    expect(root.querySelectorAll('[data-composer-caret-anchor="true"]')).toHaveLength(1);
    insertPlainTextAtSelection("third");
    expect(parseComposerSegments(root)).toEqual([{ type: "text", text: "first\n\nthird" }]);
  });

  it("inserts one line break in the middle of existing text", () => {
    const root = createComposerRoot();
    const text = document.createTextNode("firstsecond");
    root.append(text);
    placeCaret(text, 5);

    insertComposerLineBreak(root);
    insertPlainTextAtSelection("middle");

    expect(root.querySelector("[data-composer-caret-anchor]")).toBeNull();
    expect(parseComposerSegments(root)).toEqual([{ type: "text", text: "first\nmiddlesecond" }]);
  });

  it("normalizes adjacent text segments and trims trailing line breaks", () => {
    expect(
      normalizeComposerSegments([
        { type: "text", text: "Hello" },
        null,
        { type: "text", text: " world\n\n" },
        { type: "mention", userId: "", userName: "Ignored" },
      ]),
    ).toEqual([{ type: "text", text: "Hello world" }]);
  });

  it("keeps typed slash queries editable until a picker candidate is applied", () => {
    expect(normalizeComposerSegmentsForDisplay([{ type: "text", text: "/review existing prompt" }])).toEqual([
      { type: "text", text: "/review existing prompt" },
    ]);
    expect(
      normalizeComposerSegmentsForDisplay([
        { type: "slash", text: "/review" },
        { type: "text", text: " existing prompt" },
      ]),
    ).toEqual([
      { type: "slash", text: "/review" },
      { type: "text", text: " existing prompt" },
    ]);
  });

  it("serializes mention segments into server markup", () => {
    expect(
      serializeComposerSegments([
        { type: "text", text: "Ping " },
        { type: "mention", userId: "u-1", userName: "Alice" },
      ]),
    ).toBe('Ping <at user_id="u-1">Alice</at>');
  });

  it("splits plain text mentions using the mentionable user map", () => {
    const users = new Map([["alice", { id: "u-1", name: "Alice" }]]);

    expect(splitTextSegmentByMentions("Hi @alice and @missing", users)).toEqual([
      { type: "text", text: "Hi " },
      { type: "mention", userId: "u-1", userName: "Alice" },
      { type: "text", text: " and @missing" },
    ]);
    expect(normalizeTextMentions([{ type: "text", text: "Hi @alice" }], users)).toEqual([
      { type: "text", text: "Hi " },
      { type: "mention", userId: "u-1", userName: "Alice" },
    ]);
  });

  it("resolves unique aliases and leaves ambiguous names as text in pasted messages", () => {
    const text = "@Atlas @Worker @İpek @Team Lead";
    const users = indexComposerMentionNames([
      { id: "manager", name: "Manager", display_name: "Atlas" },
      { id: "worker", name: "Worker" },
      { id: "other", name: "Other", display_name: "worker" },
      { id: "designer", name: "İpek", display_name: "Team Lead" },
    ]);

    expect(normalizeTextMentions([{ type: "text", text }], users)).toEqual([
      { type: "mention", userId: "manager", userName: "Atlas" },
      { type: "text", text: " @Worker " },
      { type: "mention", userId: "designer", userName: "İpek" },
      { type: "text", text: " " },
      { type: "mention", userId: "designer", userName: "Team Lead" },
    ]);
  });

  it("mentions an agent with spaces, punctuation and emoji without selecting its shorter prefix", () => {
    const users = indexComposerMentionNames([
      { id: "user-qa", name: "QA" },
      { id: "user-team", name: "QA 团队 (v2) 🚀" },
    ]);

    expect(serializeComposerSegments(splitTextSegmentByMentions("问 @qa 团队 (v2) 🚀，再问 @QA", users))).toBe(
      '问 <at user_id="user-team">QA 团队 (v2) 🚀</at>，再问 <at user_id="user-qa">QA</at>',
    );
  });

  it("keeps all room mention candidates visible for an empty mention query", () => {
    const users = [
      { id: "u-admin", name: "Admin" },
      { id: "u-manager", name: "manager" },
      { id: "u-dev", name: "dev" },
      { id: "u-ux", name: "ux" },
      { id: "u-qa", name: "qa" },
      { id: "u-sales", name: "sales" },
    ];

    expect(getMentionCandidates(users, "")).toEqual(users);
    expect(getMentionCandidates(users, "s")).toEqual([users[5]]);
  });

  it("finds Manager by either name and serializes the selected display name with the same user ID", () => {
    const manager = { id: "user-manager", name: "manager", display_name: "小管家" };
    const users = [manager, { id: "user-worker", name: "worker" }];
    const root = createComposerRoot();
    const text = document.createTextNode("@小管");
    root.append(text);
    const range = document.createRange();
    range.setStart(text, text.length);
    range.collapse(true);
    window.getSelection()?.removeAllRanges();
    window.getSelection()?.addRange(range);

    const state = getComposerMentionState(root);
    const [candidate] = getMentionCandidates(users, state?.query);
    expect(candidate).toBe(manager);
    expect(getMentionCandidates(users, "manager")).toEqual([manager]);
    expect(replaceMentionQueryWithToken(root, state!, candidate)).toBe(true);
    expect(serializeComposerSegments(parseComposerSegments(root)).trim()).toBe(
      '<at user_id="user-manager">小管家</at>',
    );
  });

  it("updates draft maps only when normalized segments change", () => {
    const current: Record<string, ComposerSegment[]> = { room1: [{ type: "text", text: "Hello" }] };

    expect(updateDrafts(current, "room1", [{ type: "text", text: "Hello" }])).toBe(current);
    expect(updateDrafts(current, "room1", [])).toEqual({});
    expect(updateDrafts(current, "room2", [{ type: "text", text: "Hi" }])).toEqual({
      room1: [{ type: "text", text: "Hello" }],
      room2: [{ type: "text", text: "Hi" }],
    });
  });

  it("detects keyboard events owned by text composition", () => {
    expect(isComposerKeyboardEventComposing({ isComposing: true })).toBe(true);
    expect(isComposerKeyboardEventComposing({ nativeEvent: { isComposing: true } })).toBe(true);
    expect(isComposerKeyboardEventComposing({ keyCode: 229 })).toBe(true);
    expect(isComposerKeyboardEventComposing({ nativeEvent: { which: 229 } })).toBe(true);
    expect(isComposerKeyboardEventComposing({ key: "Enter", keyCode: 13 })).toBe(false);
  });

  it("detects and replaces the active mention query", () => {
    const root = createComposerRoot();
    const text = document.createTextNode("Hello @ali");
    root.append(text);
    placeCaret(text);

    const state = getComposerMentionState(root);
    expect(state).toMatchObject({ query: "ali", startOffset: 6, endOffset: 10 });
    expect(replaceMentionQueryWithToken(root, state, { id: "u-1", name: "Alice" })).toBe(true);

    expect(parseComposerSegments(root)).toEqual([
      { type: "text", text: "Hello " },
      { type: "mention", userId: "u-1", userName: "Alice" },
      { type: "text", text: " " },
    ]);
  });

  it("replaces the current slash query at caret without resetting the leading content", () => {
    const root = createComposerRoot();
    const text = document.createTextNode("Hi /bas ");
    root.append(text);
    const caret = window.getSelection();
    const range = document.createRange();
    range.setStart(text, 7);
    range.collapse(true);
    caret?.removeAllRanges();
    caret?.addRange(range);

    const state = getComposerSlashState(root);
    expect(state).toMatchObject({ query: "bas", startOffset: 3, endOffset: 7 });
    const replaced = replaceComposerSlashWithSegments(root, [{ type: "text", text: "/basics " }]);

    expect(replaced).toBe(true);
    expect(parseComposerSegments(root)).toEqual([{ type: "text", text: "Hi /basics " }]);
    const selection = window.getSelection();
    expect(selection?.rangeCount).toBe(1);
    expect(selection?.getRangeAt(0).startContainer.nodeType).toBe(Node.TEXT_NODE);
  });

  it("reads a slash query at the caret before trailing draft text", () => {
    const root = createComposerRoot();
    const text = document.createTextNode("/revexisting prompt");
    root.append(text);
    placeCaret(text, 4);

    expect(getComposerSlashQueryAtSelection(root)).toBe("rev");

    text.textContent = "prefix /rev";
    placeCaret(text);
    expect(getComposerSlashQueryAtSelection(root)).toBeNull();
  });

  it("replaces the current slash query when the caret is placed next to a slash token", () => {
    const root = createComposerRoot();
    root.append(createSlashTokenElement("bas"));
    const range = document.createRange();
    range.setStart(root, 1);
    range.collapse(true);
    const caret = window.getSelection();
    caret?.removeAllRanges();
    caret?.addRange(range);

    const state = getComposerSlashState(root);
    expect(state).toMatchObject({ query: "bas", startOffset: 0, endOffset: 3 });
    const replaced = replaceComposerSlashWithSegments(root, [{ type: "text", text: "/basis " }]);

    expect(replaced).toBe(true);
    expect(parseComposerSegments(root)).toEqual([{ type: "text", text: "/basis " }]);
  });

  it.each([
    ["@", ""],
    [" @", ""],
    ["你好，@张", "张"],
    ["你好。@张", "张"],
    ["Hello,@a", "a"],
    ["（@张三", "张三"],
    ["你好@张三", "张三"],
    ["😀@Dev", "Dev"],
    ["a.@Dev", "Dev"],
    ["a-@Dev", "Dev"],
    ["@src/models/composer.ts", "src/models/composer.ts"],
    ["@Dev hello @QA", "QA"],
  ])("opens a mention query for %s without a leading space", (textBeforeCursor, query) => {
    const root = createComposerRoot();
    const text = document.createTextNode(textBeforeCursor);
    root.append(text);
    placeCaret(text);

    expect(getComposerMentionState(root)).toMatchObject({
      query,
      startOffset: textBeforeCursor.length - query.length - 1,
      endOffset: textBeforeCursor.length,
    });
    root.remove();
  });

  it.each([
    "@ ",
    "@Dev hello",
    "@张三\u3000请看",
    "$skill next",
    "a@b",
    "foo@bar",
    "mail@example.com",
    "@@Dev",
    "@@@Dev",
    " @@Dev",
    "v1@x",
    "a_@Dev",
    "foo_bar@x",
    "＠Dev",
    "/@Dev",
    "https://x.com/@handle",
    "docs/@team",
    "docs\\@team",
  ])("keeps %s out of the mention picker", (textBeforeCursor) => {
    const root = createComposerRoot();
    const text = document.createTextNode(textBeforeCursor);
    root.append(text);
    placeCaret(text);

    expect(getComposerMentionState(root)).toBeNull();
    root.remove();
  });

  it.each([
    ["@", ""],
    ["你好，@张", "张"],
    ["你好@张三", "张三"],
    ["Hello,@a", "a"],
    ["@src/models/composer.ts", "src/models/composer.ts"],
    ["a@b", null],
    ["mail@example.com", null],
    ["@@Dev", null],
    ["/@Dev", null],
    ["https://x.com/@handle", null],
  ])("reads the mention query before the caret in %s", (textBeforeCursor, query) => {
    expect(mentionQueryBeforeCursor(textBeforeCursor as string)).toBe(query);
  });

  it("keeps an inserted plain-text mention parseable after word characters", () => {
    const names = indexComposerMentionNames([{ id: "u-1", name: "张三" }]);
    expect(mentionTokenSeparator("你好")).toBe(" ");
    expect(mentionTokenSeparator("a.")).toBe(" ");
    expect(mentionTokenSeparator("你好，")).toBe("");
    expect(mentionTokenSeparator("")).toBe("");

    for (const before of ["你好", "a.", "你好，"]) {
      const draft = `${before}${mentionTokenSeparator(before)}@张三 `;
      expect(splitTextSegmentByMentions(draft, names)).toEqual(
        expect.arrayContaining([{ type: "mention", userId: "u-1", userName: "张三" }]),
      );
    }
  });

  it("reads the collapsed caret offset across slash tokens", () => {
    const root = createComposerRoot();
    renderComposerSegments(root, [
      { type: "slash", text: "/skill" },
      { type: "text", text: " test" },
    ]);

    const range = document.createRange();
    range.setStart(root, root.childNodes.length);
    range.collapse(true);
    const selection = window.getSelection();
    selection?.removeAllRanges();
    selection?.addRange(range);

    expect(getCollapsedSelectionTextOffset(root)).toBe("/skill test".length);
  });
});
