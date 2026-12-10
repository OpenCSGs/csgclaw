import { describe, expect, it } from "vitest";
import { nativeBrowserBounds } from "./useNativeBrowser";

function rect(left: number, top: number, right: number, bottom: number): DOMRect {
  return {
    x: left,
    y: top,
    left,
    top,
    right,
    bottom,
    width: right - left,
    height: bottom - top,
    toJSON: () => ({}),
  } as DOMRect;
}

describe("nativeBrowserBounds", () => {
  it("keeps whole-pixel bounds unchanged", () => {
    expect(nativeBrowserBounds(rect(100, 10, 400, 300))).toEqual({ x: 100, y: 10, width: 300, height: 290 });
  });

  it("snaps fractional bounds inward so the native view cannot cover the chat column", () => {
    expect(nativeBrowserBounds(rect(100.6, 10.4, 400.4, 300.9))).toEqual({
      x: 101,
      y: 10,
      width: 299,
      height: 290,
    });
  });

  it("never returns a negative size", () => {
    expect(nativeBrowserBounds(rect(100.2, 10.2, 100.8, 10.8))).toEqual({
      x: 101,
      y: 10,
      width: 0,
      height: 0,
    });
  });
});
