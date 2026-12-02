import assert from "node:assert/strict";
import test from "node:test";
import type { Session, WebContents } from "electron";
import { installPermissionPolicy } from "./permissionPolicy";

test("allows fullscreen only for the desktop backend origin", () => {
  const origin = "http://127.0.0.1:18080";
  const externalOrigin = "https://example.com";
  type RequestHandler = NonNullable<
    Parameters<Session["setPermissionRequestHandler"]>[0]
  >;
  type CheckHandler = NonNullable<
    Parameters<Session["setPermissionCheckHandler"]>[0]
  >;
  let requestHandler: RequestHandler | null = null;
  let checkHandler: CheckHandler | null = null;
  const session = {
    setPermissionRequestHandler(handler: RequestHandler | null) {
      requestHandler = handler;
    },
    setPermissionCheckHandler(handler: CheckHandler | null) {
      checkHandler = handler;
    },
  };
  installPermissionPolicy(session as Session, origin);
  assert.ok(requestHandler);
  assert.ok(checkHandler);

  const webContents = { getURL: () => origin } as WebContents;
  const request = requestHandler as RequestHandler;
  const check = checkHandler as CheckHandler;
  for (const [requestingOrigin, expected] of [
    [origin, true],
    [externalOrigin, false],
  ] as const) {
    let granted: boolean | undefined;
    request(
      webContents,
      "fullscreen",
      (allowed) => {
        granted = allowed;
      },
      {
        requestingUrl: `${requestingOrigin}/`,
        isMainFrame: expected,
      },
    );
    assert.equal(granted, expected);
    assert.equal(
      check(webContents, "fullscreen", requestingOrigin, {
        isMainFrame: expected,
      }),
      expected,
    );
  }
});
