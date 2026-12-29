import { beforeEach, describe, expect, it, vi } from "vitest";
import { get } from "@/api/client";
import { searchScionReferences } from "./scionRooms";

vi.mock("@/api/client", () => ({ get: vi.fn(), patch: vi.fn(), post: vi.fn() }));

beforeEach(() => vi.mocked(get).mockReset());

describe("Scion reference search parameters", () => {
  it.each([
    ["", "", null],
    ["3", "3", null],
    ["Security", "Security", null],
    ["修复", "修复", null],
    ["branch:feature/example", "", "feature/example"],
    ["BRANCH:main", "", "main"],
  ])("passes %s to the reference endpoint", (input, query, branch) => {
    const signal = new AbortController().signal;
    searchScionReferences("acme/demo", input, signal);
    const [url, options] = vi.mocked(get).mock.calls[0];
    const parsed = new URL(url, "http://localhost");
    expect(parsed.pathname).toBe("/api/v1/connectors/scion/references");
    expect(parsed.searchParams.get("repository")).toBe("acme/demo");
    expect(parsed.searchParams.get("query")).toBe(query);
    expect(parsed.searchParams.get("branch")).toBe(branch);
    expect(options?.signal).toBe(signal);
  });
});
