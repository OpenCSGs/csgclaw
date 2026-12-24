import assert from "node:assert/strict";
import { EventEmitter } from "node:events";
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

  const webContents = Object.assign(new EventEmitter(), { getURL: () => origin, isDestroyed: () => false }) as WebContents;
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

  const directory = {
    requestingUrl: origin + "/",
    isMainFrame: true,
    fileAccessType: "readable" as const,
    filePath: "/selected",
    isDirectory: true,
  };
  const recheck = { ...directory, isMainFrame: false };
  assert.equal(check(null, "fileSystem", origin, recheck), false);
  for (const denied of [
    { requestingUrl: externalOrigin }, { isMainFrame: false }, { fileAccessType: "writable" as const },
    { isDirectory: false }, { filePath: "" },
  ]) {
    request(webContents, "fileSystem", (granted) => assert.equal(granted, false), { ...directory, ...denied });
  }
  assert.equal(check(null, "fileSystem", origin, recheck), false);
  request(webContents, "fileSystem", (granted) => assert.equal(granted, true), directory);
  assert.equal(check(null, "fileSystem", origin + "/", recheck), true);
  assert.equal(check(webContents, "fileSystem", origin, directory), true);
  assert.equal(check(webContents, "fileSystem", origin, recheck), false);
  assert.equal(check(null, "fileSystem", externalOrigin, recheck), false);
  assert.equal(check(null, "fileSystem", origin, { ...recheck, filePath: "/other" }), false);
  assert.equal(check(null, "fileSystem", origin, { ...recheck, fileAccessType: "writable" }), false);
  assert.equal(check(null, "fileSystem", origin, { ...recheck, isDirectory: false }), false);
  webContents.emit("destroyed");
  assert.equal(check(null, "fileSystem", origin, recheck), false);
});
