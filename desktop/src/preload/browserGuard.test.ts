import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import test from "node:test";
import {
  BrowserInputBlockedEvents,
  BrowserInputChannel,
} from "../shared/browserControl";

test("sandboxed browser guard preload has no local runtime dependencies and matches shared contract", () => {
  const compiled = fs.readFileSync(path.join(__dirname, "browserGuard.js"), "utf8");

  assert.doesNotMatch(compiled, /require\(["']\.\.\//);
  assert.match(compiled, new RegExp(BrowserInputChannel.lock));
  assert.match(compiled, new RegExp(BrowserInputChannel.lockAck));
  for (const eventName of BrowserInputBlockedEvents) {
    assert.match(compiled, new RegExp(`["']${eventName}["']`));
  }
});
