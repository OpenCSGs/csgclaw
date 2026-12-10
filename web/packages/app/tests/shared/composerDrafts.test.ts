import { createAttachmentDrafts } from "@/models/attachments";
import {
  acknowledgeComposerDraftSaveFailure,
  clearComposerDraftIfMatches,
  composerDraftKey,
  composerDraftSaveFailed,
  discardAcknowledgedComposerDraft,
  flushComposerDraft,
  getComposerDraft,
  linkCopiedDraft,
  releaseCopiedDrafts,
  releaseSentDraft,
  saveComposerDraft,
  startTaskDraftKey,
  subscribeToComposerDraft,
} from "@/shared/storage/composerDrafts";
import { COMPOSER_DRAFT_COPY_STORAGE_PREFIX } from "@/shared/storage/keys";
import { clearTestComposerDrafts } from "../helpers/composerDrafts";

afterEach(() => {
  vi.restoreAllMocks();
  clearTestComposerDrafts();
  vi.useRealTimers();
});

it("debounces writes and persists only attachment metadata", () => {
  vi.useFakeTimers();
  const key = composerDraftKey("test-user", "room");
  const [attachment] = createAttachmentDrafts([new File(["contents"], "example.txt", { type: "text/plain" })]);
  saveComposerDraft(key, { text: "old" }, [attachment]);
  vi.advanceTimersByTime(200);
  saveComposerDraft(key, { text: "latest" }, [attachment]);
  vi.advanceTimersByTime(200);
  expect(localStorage.getItem(key)).toBeNull();

  vi.advanceTimersByTime(100);
  const { file, ...meta } = attachment;
  expect(file).toBeInstanceOf(File);
  expect(JSON.parse(localStorage.getItem(key) ?? "{}")).toEqual({ text: "latest", attachments: [meta] });
});

it("cancels the pending write when clearing a draft", () => {
  vi.useFakeTimers();
  const key = composerDraftKey("test-user", "room");
  saveComposerDraft(key, { text: "unsent" }, []);
  saveComposerDraft(key, null, []);
  vi.runAllTimers();
  window.dispatchEvent(new Event("pagehide"));
  expect(localStorage.getItem(key)).toBeNull();
});

it("ignores malformed data and scopes storage by user and room", () => {
  const key = composerDraftKey("other-user", "room");
  localStorage.setItem(key, "{");
  expect(getComposerDraft(key)).toEqual({ content: {}, attachments: [] });
  expect(new Set([key, composerDraftKey("test-user", "room"), composerDraftKey("test-user")]).size).toBe(3);
});

it("retains a failed write after leaving and retries only the latest draft", () => {
  vi.useFakeTimers();
  const key = composerDraftKey("test-user", "failed-write");
  const storage = vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
    throw new DOMException("Storage is full", "QuotaExceededError");
  });
  const leave = subscribeToComposerDraft(key, vi.fn());
  saveComposerDraft(key, { text: "first edit" }, []);
  const firstEdit = getComposerDraft(key);
  leave();
  vi.advanceTimersByTime(250);
  expect(composerDraftSaveFailed(key)).toBe(true);
  expect(getComposerDraft(key)).toBe(firstEdit);

  const listener = vi.fn();
  const leaveAgain = subscribeToComposerDraft(key, listener);
  saveComposerDraft(key, { text: "latest edit" }, []);
  const latestEdit = getComposerDraft(key);
  expect(composerDraftSaveFailed(key)).toBe(true);
  storage.mockRestore();
  listener.mockClear();
  flushComposerDraft(key);
  expect(composerDraftSaveFailed(key)).toBe(false);
  expect(listener).toHaveBeenCalledOnce();
  expect(getComposerDraft(key)).toBe(latestEdit);
  expect(JSON.parse(localStorage.getItem(key) ?? "{}")).toMatchObject({ text: "latest edit" });
  leaveAgain();
});

it.each([
  ["a newer draft", { text: "newer draft" }],
  ["a cleared draft", null],
])("does not overwrite %s from another tab on pagehide", (_description, replacement) => {
  const key = composerDraftKey("test-user", "cross-tab");
  const storage = vi.spyOn(Storage.prototype, "setItem").mockImplementationOnce(() => {
    throw new DOMException("Storage is full", "QuotaExceededError");
  });
  saveComposerDraft(key, { text: "older unsaved draft" }, []);
  flushComposerDraft(key);
  expect(composerDraftSaveFailed(key)).toBe(true);

  storage.mockRestore();
  const persisted = replacement === null ? null : JSON.stringify(replacement);
  localStorage.setItem(key, JSON.stringify({ text: "draft saved in another tab" }));
  if (persisted === null) localStorage.removeItem(key);
  else localStorage.setItem(key, persisted);
  try {
    window.dispatchEvent(new Event("pagehide"));
    expect(localStorage.getItem(key)).toBe(persisted);
    expect(composerDraftSaveFailed(key)).toBe(true);
    expect(getComposerDraft(key).content).toEqual({ text: "older unsaved draft" });
  } finally {
    saveComposerDraft(key, null, []);
  }
});

it("flushes a fresh edit on pagehide after the previous write fails", () => {
  vi.useFakeTimers();
  const key = composerDraftKey("test-user", "fresh-edit-on-exit");
  localStorage.setItem(key, JSON.stringify({ text: "previously saved" }));
  const storage = vi.spyOn(Storage.prototype, "setItem").mockImplementationOnce(() => {
    throw new DOMException("Storage is full", "QuotaExceededError");
  });
  saveComposerDraft(key, { text: "failed edit" }, []);
  vi.advanceTimersByTime(250);
  expect(composerDraftSaveFailed(key)).toBe(true);

  saveComposerDraft(key, { text: "fresh edit" }, []);
  expect(composerDraftSaveFailed(key)).toBe(true);
  expect(storage).toHaveBeenCalledTimes(1);
  window.dispatchEvent(new Event("pagehide"));
  vi.advanceTimersByTime(250);

  expect(storage).toHaveBeenCalledTimes(2);
  expect(composerDraftSaveFailed(key)).toBe(false);
  expect(JSON.parse(localStorage.getItem(key) ?? "{}")).toMatchObject({ text: "fresh edit" });
});

it("keeps an explicit clear when storage removal fails instead of restoring stale text", () => {
  const key = composerDraftKey("test-user", "failed-clear");
  localStorage.setItem(key, JSON.stringify({ text: "previously saved" }));
  const storage = vi.spyOn(Storage.prototype, "removeItem").mockImplementation(() => {
    throw new DOMException("Storage is blocked", "SecurityError");
  });
  const leave = subscribeToComposerDraft(key, vi.fn());
  saveComposerDraft(key, null, []);
  expect(composerDraftSaveFailed(key)).toBe(true);
  leave();
  expect(getComposerDraft(key).content).toEqual({});

  storage.mockRestore();
  const newerDraft = JSON.stringify({ text: "saved in another tab" });
  localStorage.setItem(key, newerDraft);
  window.dispatchEvent(new Event("pagehide"));
  expect(localStorage.getItem(key)).toBe(newerDraft);
  expect(getComposerDraft(key).content).toEqual({});
  expect(composerDraftSaveFailed(key)).toBe(true);

  flushComposerDraft(key);
  expect(composerDraftSaveFailed(key)).toBe(false);
  expect(localStorage.getItem(key)).toBeNull();
});

it("keeps acknowledged text in the current editor and discards it on leaving", () => {
  const key = composerDraftKey("test-user", "dismiss");
  localStorage.setItem(key, JSON.stringify({ text: "previously saved" }));
  const storage = vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
    throw new DOMException("Storage is full", "QuotaExceededError");
  });
  const leave = subscribeToComposerDraft(key, vi.fn());
  saveComposerDraft(key, { text: "unsaved edit" }, []);
  flushComposerDraft(key);
  acknowledgeComposerDraftSaveFailure(key);
  expect(composerDraftSaveFailed(key)).toBe(false);
  expect(getComposerDraft(key).content).toEqual({ text: "unsaved edit" });

  discardAcknowledgedComposerDraft(key);
  leave();
  expect(getComposerDraft(key).content).toEqual({});
  expect(localStorage.getItem(key)).toBeNull();
  expect(storage).toHaveBeenCalledOnce();
});

it.each(["route exit", "pagehide"])("preserves a newer draft from another tab on %s after dismissal", (exit) => {
  const key = composerDraftKey("test-user", `dismiss-${exit}`);
  localStorage.setItem(key, JSON.stringify({ text: "previously saved" }));
  const leave = subscribeToComposerDraft(key, vi.fn());
  expect(getComposerDraft(key).content).toEqual({ text: "previously saved" });
  const savedInOtherTab = JSON.stringify({ text: "newer draft in another tab" });
  if (exit === "route exit") localStorage.setItem(key, savedInOtherTab);

  vi.spyOn(Storage.prototype, "setItem").mockImplementationOnce(() => {
    throw new DOMException("Storage is full", "QuotaExceededError");
  });
  saveComposerDraft(key, { text: "unsaved edit" }, []);
  flushComposerDraft(key);
  acknowledgeComposerDraftSaveFailure(key);

  if (exit === "pagehide") localStorage.setItem(key, savedInOtherTab);
  if (exit === "pagehide") window.dispatchEvent(new Event("pagehide"));
  else discardAcknowledgedComposerDraft(key);

  expect(localStorage.getItem(key)).toBe(savedInOtherTab);
  expect(getComposerDraft(key).content).toEqual({ text: "newer draft in another tab" });
  expect(composerDraftSaveFailed(key)).toBe(false);
  leave();
});

it("saves new edits made after acknowledging a failure", () => {
  const key = composerDraftKey("test-user", "edit-after-dismiss");
  const storage = vi.spyOn(Storage.prototype, "setItem").mockImplementationOnce(() => {
    throw new DOMException("Storage is full", "QuotaExceededError");
  });
  saveComposerDraft(key, { text: "unsaved edit" }, []);
  flushComposerDraft(key);
  acknowledgeComposerDraftSaveFailure(key);
  saveComposerDraft(key, { text: "later edit" }, []);
  discardAcknowledgedComposerDraft(key);
  flushComposerDraft(key);

  expect(storage).toHaveBeenCalledTimes(2);
  expect(composerDraftSaveFailed(key)).toBe(false);
  expect(getComposerDraft(key).content).toEqual({ text: "later edit" });
});

describe("copied drafts", () => {
  const copyKeys = () => Object.keys(localStorage).filter((key) => key.startsWith(COMPOSER_DRAFT_COPY_STORAGE_PREFIX));
  const source = startTaskDraftKey("test-user", "agent:u", "", "/a");
  const target = startTaskDraftKey("test-user", "agent:u", "", "/b");

  it("clears the untouched draft on both sides when the copy is released", () => {
    saveComposerDraft(source, { text: "copy me" }, []);
    saveComposerDraft(target, { text: "copy me" }, []);
    linkCopiedDraft(source, target);
    expect(copyKeys()).toHaveLength(2);

    releaseCopiedDrafts(target);

    expect(getComposerDraft(source).content).toEqual({});
    expect(getComposerDraft(target).content).toEqual({ text: "copy me" });
    expect(copyKeys()).toHaveLength(0);
  });

  it("keeps a draft that was edited after it was copied", () => {
    saveComposerDraft(source, { text: "copy me" }, []);
    saveComposerDraft(target, { text: "copy me" }, []);
    linkCopiedDraft(source, target);
    saveComposerDraft(source, { text: "edited here" }, []);

    releaseCopiedDrafts(target);

    expect(getComposerDraft(source).content).toEqual({ text: "edited here" });
    expect(getComposerDraft(target).content).toEqual({ text: "copy me" });
  });

  it("keeps a newer saved draft from another tab when the copy is released", () => {
    const [attachment] = createAttachmentDrafts([new File(["contents"], "example.txt", { type: "text/plain" })]);
    saveComposerDraft(source, { text: "copy me" }, [attachment]);
    flushComposerDraft(source);
    saveComposerDraft(target, { text: "copy me" }, []);
    flushComposerDraft(target);
    linkCopiedDraft(source, target);

    const savedInAnotherTab = JSON.stringify({ text: "newer draft in another tab" });
    localStorage.setItem(source, savedInAnotherTab);

    releaseCopiedDrafts(target);

    expect(localStorage.getItem(source)).toBe(savedInAnotherTab);
  });

  it("keeps a newer saved draft when the peer still has a stale pending copy", () => {
    saveComposerDraft(source, { text: "copy me" }, []);
    saveComposerDraft(target, { text: "copy me" }, []);
    linkCopiedDraft(source, target);

    const savedInAnotherTab = JSON.stringify({ text: "newer draft in another tab" });
    localStorage.setItem(target, savedInAnotherTab);

    releaseCopiedDrafts(source);

    expect(localStorage.getItem(target)).toBe(savedInAnotherTab);
    expect(getComposerDraft(target).content).toEqual({ text: "newer draft in another tab" });
  });

  it("follows repeated copies back to the first draft", () => {
    const third = startTaskDraftKey("test-user", "agent:u", "", "/c");
    saveComposerDraft(source, { text: "copy me" }, []);
    saveComposerDraft(target, { text: "copy me" }, []);
    linkCopiedDraft(source, target);
    saveComposerDraft(third, { text: "copy me" }, []);
    linkCopiedDraft(target, third);

    releaseCopiedDrafts(third);

    expect(getComposerDraft(target).content).toEqual({});
    expect(getComposerDraft(source).content).toEqual({});
    expect(getComposerDraft(third).content).toEqual({ text: "copy me" });
  });

  it("does not inherit an older link after the middle draft was replaced", () => {
    const third = startTaskDraftKey("test-user", "agent:u", "", "/c");
    saveComposerDraft(source, { text: "copy me" }, []);
    saveComposerDraft(target, { text: "copy me" }, []);
    linkCopiedDraft(source, target);

    saveComposerDraft(target, { text: "unrelated task" }, []);
    saveComposerDraft(third, { text: "unrelated task" }, []);
    linkCopiedDraft(target, third);

    releaseCopiedDrafts(third);

    expect(getComposerDraft(source).content).toEqual({ text: "copy me" });
    expect(getComposerDraft(target).content).toEqual({});
  });

  it("does not clear the source when the copy was edited before sending", () => {
    saveComposerDraft(source, { text: "copy me" }, []);
    saveComposerDraft(target, { text: "copy me" }, []);
    linkCopiedDraft(source, target);

    saveComposerDraft(target, { text: "edited here" }, []);

    releaseCopiedDrafts(target);

    expect(getComposerDraft(source).content).toEqual({ text: "copy me" });
  });

  it("keeps the links of the copy it keeps", () => {
    const third = startTaskDraftKey("test-user", "agent:u", "", "/c");
    saveComposerDraft(source, { text: "copy me" }, []);
    saveComposerDraft(target, { text: "copy me" }, []);
    linkCopiedDraft(source, target);
    saveComposerDraft(third, { text: "copy me" }, []);
    linkCopiedDraft(target, third);

    saveComposerDraft(target, { text: "edited here" }, []);

    releaseCopiedDrafts(third);

    expect(getComposerDraft(target).content).toEqual({ text: "edited here" });
    expect(getComposerDraft(source).content).toEqual({ text: "copy me" });
    expect(localStorage.getItem(COMPOSER_DRAFT_COPY_STORAGE_PREFIX + target)).not.toBeNull();
  });

  it("does not bring back a copy another tab cleared", () => {
    saveComposerDraft(source, { text: "copy me" }, []);
    saveComposerDraft(target, { text: "copy me" }, []);
    linkCopiedDraft(source, target);
    localStorage.removeItem(source);

    releaseCopiedDrafts(target);

    expect(localStorage.getItem(source)).toBeNull();
    expect(getComposerDraft(source).content).toEqual({});
  });

  it("keeps a saved draft when clearing only asks to drop this tab's value", () => {
    saveComposerDraft(source, { text: "copy me" }, []);
    const sent = getComposerDraft(source);
    const savedInAnotherTab = JSON.stringify({ text: "newer draft" });
    localStorage.setItem(source, savedInAnotherTab);

    expect(releaseSentDraft(source, sent)).toBe(false);

    expect(localStorage.getItem(source)).toBe(savedInAnotherTab);
    expect(getComposerDraft(source).content).toEqual({ text: "newer draft" });
  });

  it("releases the sent draft and its copies", () => {
    saveComposerDraft(source, { text: "copy me" }, []);
    saveComposerDraft(target, { text: "copy me" }, []);
    linkCopiedDraft(source, target);

    expect(releaseSentDraft(target, getComposerDraft(target))).toBe(true);

    expect(localStorage.getItem(target)).toBeNull();
    expect(getComposerDraft(source).content).toEqual({});
  });

  it("keeps a draft another tab saved while the copy was being sent", () => {
    saveComposerDraft(source, { text: "copy me" }, []);
    saveComposerDraft(target, { text: "copy me" }, []);
    linkCopiedDraft(source, target);
    const sent = getComposerDraft(target);
    const savedInAnotherTab = JSON.stringify({ text: "newer draft" });
    localStorage.setItem(target, savedInAnotherTab);

    expect(releaseSentDraft(target, sent)).toBe(false);

    expect(localStorage.getItem(target)).toBe(savedInAnotherTab);
    expect(getComposerDraft(target).content).toEqual({ text: "newer draft" });
    expect(getComposerDraft(source).content).toEqual({ text: "copy me" });
  });

  it("keeps a draft another tab saved between the match and removal", () => {
    saveComposerDraft(target, { text: "copy me" }, []);
    flushComposerDraft(target);
    const sent = getComposerDraft(target);
    const savedInAnotherTab = JSON.stringify({ text: "newer draft" });
    const readStored = Storage.prototype.getItem;
    let targetReads = 0;
    vi.spyOn(Storage.prototype, "getItem").mockImplementation(function (this: Storage, key: string) {
      if (key === target) {
        targetReads += 1;
        // The first read is the match; the second lands after another tab saved.
        if (targetReads === 2) {
          localStorage.setItem(target, savedInAnotherTab);
          return savedInAnotherTab;
        }
      }
      return readStored.call(this, key);
    });

    expect(releaseSentDraft(target, sent)).toBe(false);

    expect(localStorage.getItem(target)).toBe(savedInAnotherTab);
    expect(getComposerDraft(target).content).toEqual({ text: "newer draft" });
  });

  it("keeps the draft this tab edited while sending", () => {
    saveComposerDraft(target, { text: "copy me" }, []);
    const sent = getComposerDraft(target);
    saveComposerDraft(target, { text: "edited while sending" }, []);

    expect(releaseSentDraft(target, sent)).toBe(false);
    expect(getComposerDraft(target).content).toEqual({ text: "edited while sending" });
  });

  it("keeps a pending draft another tab replaced", () => {
    saveComposerDraft(target, { text: "typed before the agent loaded" }, []);
    const pendingDraft = getComposerDraft(target);
    const savedInAnotherTab = JSON.stringify({ text: "newer draft" });
    localStorage.setItem(target, savedInAnotherTab);

    expect(clearComposerDraftIfMatches(target, pendingDraft)).toBe(false);

    expect(localStorage.getItem(target)).toBe(savedInAnotherTab);
    expect(getComposerDraft(target).content).toEqual({ text: "newer draft" });
  });
});
