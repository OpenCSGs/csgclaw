import { quoteScionComment, scionCommentThreads } from "@/models/scionCommentThreads";

it("groups saved issue quotes and native review replies without losing the individual reply target", () => {
  const original = { id: 1, author: "dev", body: "First line\nSecond line" };
  const reply = { id: 3, author: "qa", body: quoteScionComment(original) + "Please check" };
  const { threads, items } = scionCommentThreads([
    original,
    { id: 2, author: "other", body: "Unrelated" },
    reply,
    { id: 4, parent: 1, author: "me", body: "Done" },
    { id: 5, parent: 1, author: "me", body: quoteScionComment({ ...reply, body: "Please check" }) + "OK" },
  ]);
  expect(threads.map((thread) => thread.map(({ id }) => id))).toEqual([[1, 3, 4, 5], [2]]);
  expect(items.get(3)).toMatchObject({ parentID: 1, quote: original.body, body: "Please check" });
  expect(items.get(5)).toMatchObject({ parentID: 3, quote: "Please check", body: "OK" });
});

it("preserves ordinary quotes, missing parents, and cyclic references", () => {
  const body = "> other · #2\n> Quote\n\nReply";
  const { threads, items } = scionCommentThreads([
    { id: 1, author: "a", body, parent: 9 },
    { id: 2, author: "b", body: "Original", parent: 3 },
    { id: 3, author: "c", body: "Reply", parent: 2 },
  ]);
  expect(items.get(1)?.body).toBe(body);
  expect(
    threads
      .flat()
      .map(({ id }) => id)
      .sort(),
  ).toEqual([1, 2, 3]);
});
