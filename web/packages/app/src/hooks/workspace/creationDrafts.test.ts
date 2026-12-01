import { creationDraftKey, discardCreationDraft, saveCreationDraft, teamCreationDraft } from "./creationDrafts";

const key = creationDraftKey("concurrent-draft-user", "team");
const memberIDs = ["manager"];
const draft = (title: string) => teamCreationDraft(title, "", memberIDs, "manager");

afterEach(() => {
  vi.restoreAllMocks();
  localStorage.removeItem(key);
});

it("skips writes for unchanged forms even when the stored draft has been normalized", () => {
  const stored = JSON.stringify({ title: "Original", description: "", memberIDs: [] });
  localStorage.setItem(key, stored);
  const session = { key, stored, savedContent: draft("Original") };
  const setItem = vi.spyOn(Storage.prototype, "setItem");

  expect(saveCreationDraft(session, draft("Original"))).toBe(true);
  expect(setItem).not.toHaveBeenCalled();
  expect(localStorage.getItem(key)).toBe(stored);
});

it("preserves a newer draft when the older form is saved or discarded", () => {
  const original = draft("Original");
  const saved = JSON.stringify(original);
  localStorage.setItem(key, saved);
  const older = { key, stored: saved, savedContent: original };
  const newer = { ...older };

  expect(saveCreationDraft(newer, draft("Newer"))).toBe(true);
  expect(saveCreationDraft(older, original)).toBe(true);
  expect(saveCreationDraft(older, draft("Older edits"))).toBe("creationDraftConflict");
  expect(discardCreationDraft(older)).toBe(true);
  expect(JSON.parse(localStorage.getItem(key) ?? "null")).toEqual(draft("Newer"));
});

it("does not recreate a draft that another tab discarded", () => {
  const original = draft("Original");
  const saved = JSON.stringify(original);
  localStorage.setItem(key, saved);
  const older = { key, stored: saved, savedContent: original };

  expect(discardCreationDraft({ ...older })).toBe(true);
  expect(saveCreationDraft(older, draft("Older edits"))).toBe("creationDraftConflict");
  expect(localStorage.getItem(key)).toBeNull();
});

it("keeps the save snapshot available for retry after a quota failure", () => {
  const original = draft("Original");
  const stored = JSON.stringify(original);
  localStorage.setItem(key, stored);
  const session = { key, stored, savedContent: original };
  const localEdits = draft("Local edits");
  const setItem = vi.spyOn(Storage.prototype, "setItem").mockImplementationOnce(() => {
    throw new DOMException("Storage quota exhausted", "QuotaExceededError");
  });

  expect(saveCreationDraft(session, localEdits)).toBe("creationDraftSaveFailed");
  expect(localStorage.getItem(key)).toBe(stored);
  expect(session).toEqual({ key, stored, savedContent: original });

  expect(saveCreationDraft(session, localEdits)).toBe(true);
  expect(localStorage.getItem(key)).toBe(JSON.stringify(localEdits));
  expect(saveCreationDraft(session, localEdits)).toBe(true);
  expect(setItem).toHaveBeenCalledTimes(2);
});
