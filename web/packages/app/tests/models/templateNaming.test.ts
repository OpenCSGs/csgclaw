import { defaultTemplateName, isValidTemplateName } from "@/models/templateNaming";

describe("template naming", () => {
  it("generates independent names even when the clock is fixed", () => {
    vi.useFakeTimers();
    try {
      const names = Array.from({ length: 100 }, () => defaultTemplateName("u-worker"));
      expect(new Set(names).size).toBe(names.length);
      expect(names.every((name) => name.startsWith("u-worker-"))).toBe(true);
    } finally {
      vi.useRealTimers();
    }
  });

  it.each(["a".repeat(80), "123-worker", "中文助手", "", "worker / test"])("generates a valid name from %s", (id) => {
    const name = defaultTemplateName(id);
    expect(name.length).toBeLessThanOrEqual(32);
    expect(isValidTemplateName(name)).toBe(true);
    expect(name).toMatch(/-[a-f0-9]{12}$/);
  });

  it("accepts 32 characters and rejects 33 characters", () => {
    expect(isValidTemplateName("a".repeat(32))).toBe(true);
    expect(isValidTemplateName("a".repeat(33))).toBe(false);
  });
});
