import { describe, expect, it } from "vitest";
import { formatFileSize } from "@/shared/lib/fileSize";

describe("human-readable file sizes", () => {
  it.each([
    [0, "0 B"],
    [999, "999 B"],
    [1000, "1 KB"],
    [23882, "23.9 KB"],
    [999949, "999.9 KB"],
    [999950, "1 MB"],
    [1000000, "1 MB"],
    [2500000000, "2.5 GB"],
    [10 ** 12, "1 TB"],
    [10 ** 15, "1 PB"],
  ])("formats %s bytes as %s", (bytes, expected) => {
    expect(formatFileSize(bytes)).toBe(expected);
  });

  it.each([
    [1023, "1023 B"],
    [1024, "1 KiB"],
    [1536, "1.5 KiB"],
    [1024 ** 2 - 1, "1 MiB"],
    [50 * 1024 ** 3, "50 GiB"],
  ])("formats %s bytes in binary units as %s", (bytes, expected) => {
    expect(formatFileSize(bytes, "binary")).toBe(expected);
  });

  it.each([null, undefined, -1, Number.NaN, Number.POSITIVE_INFINITY])(
    "handles invalid or missing size %s",
    (bytes) => {
      expect(formatFileSize(bytes)).toBe("0 B");
    },
  );
});
