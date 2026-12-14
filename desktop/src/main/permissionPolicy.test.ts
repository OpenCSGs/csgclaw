import assert from "node:assert/strict";
import test from "node:test";
import type { Session, WebContents } from "electron";
import { installPermissionPolicy } from "./permissionPolicy";

test("restricts desktop permissions to the app origin and microphone to its main frame", () => {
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

  for (const [requestingOrigin, isMainFrame, mediaType, expected] of [
    [origin, true, "audio", true],
    [origin, true, "video", false],
    [origin, false, "audio", false],
    [externalOrigin, true, "audio", false],
  ] as const) {
    const details = { requestingUrl: requestingOrigin, isMainFrame, mediaTypes: [mediaType] };
    request(webContents, "media", (allowed) => assert.equal(allowed, expected), details);
    assert.equal(check(webContents, "media", requestingOrigin, { isMainFrame, mediaType }), expected);
  }
});
