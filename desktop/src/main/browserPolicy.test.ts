import assert from "node:assert/strict";
import test from "node:test";
import {
  agentBrowserPartition,
  browserURL,
  clipBrowserBounds,
  loopbackProxyURL,
  parseBrowserRequest,
  htmlPreviewPartition,
} from "./browserPolicy";

test("remote browsing rejects application access, credentials and privileged schemes", () => {
  const origin = "http://127.0.0.1:18080";
  assert.equal(browserURL("https://qq.com", origin), "https://qq.com/");
  assert.equal(
    browserURL("http://localhost:3000", origin),
    "http://localhost:3000/",
  );
  for (const url of [
    origin + "/api/v1/bootstrap",
    "file:///etc/passwd",
    "javascript:alert(1)",
    "data:text/html,hi",
    "https://user:secret@example.org",
    "csgclaw-cli://run",
  ])
    assert.throws(() => browserURL(url, origin));
});
test("browser requests and bounds are validated at the IPC boundary", () => {
  const request = {
    id: "tab",
    action: "sync",
    url: "https://qq.com",
    visible: true,
    bounds: { x: 10, y: 20, width: 500, height: 400 },
  };
  assert.deepEqual(parseBrowserRequest(request), request);
  assert.deepEqual(parseBrowserRequest({ ...request, adoptOnly: true }), { ...request, adoptOnly: true });
  const preview = { id: "html", action: "previewHTML", html: "<script>game()</script>", sourceKey: "file-a" };
  assert.deepEqual(parseBrowserRequest(preview), preview);
  assert.deepEqual(parseBrowserRequest({ id: "html", action: "releaseHTML" }), { id: "html", action: "releaseHTML" });
  for (const value of [
    null,
    {},
    { id: "html", action: "previewHTML", html: 42, sourceKey: "file-a" },
    { id: "html", action: "previewHTML", html: "<html></html>" },
    { id: "html", action: "previewHTML", html: "<html></html>", sourceKey: "" },
    { id: "html", action: "previewHTML", html: "<html></html>", sourceKey: 42 },
    { ...request, action: "executeJavaScript" },
    { ...request, id: "" },
    { ...request, visible: 1 },
    { ...request, adoptOnly: "yes" },
    { ...request, bounds: { ...request.bounds, x: NaN } },
    { ...request, bounds: { ...request.bounds, width: -1 } },
  ])
    assert.throws(() => parseBrowserRequest(value));
  assert.deepEqual(
    clipBrowserBounds({ x: -50, y: 20, width: 200, height: 600 }, 100, 400),
    { x: 0, y: 20, width: 100, height: 380 },
  );
  assert.deepEqual(
    clipBrowserBounds({ x: 300, y: 300, width: 100, height: 100 }, 200, 200),
    { x: 200, y: 200, width: 0, height: 0 },
  );
});

test("HTML storage partitions are stable per source and separate from ordinary browsing", () => {
  const origin = "http://127.0.0.1:18080";
  const first = htmlPreviewPartition(origin, "room-a:file-a");
  assert.equal(htmlPreviewPartition(origin, "room-a:file-a"), first);
  assert.notEqual(htmlPreviewPartition(origin, "room-a:file-b"), first);
  assert.notEqual(htmlPreviewPartition(origin, "room-b:file-a"), first);
  assert.notEqual(htmlPreviewPartition("http://127.0.0.1:18081", "room-a:file-a"), first);
  assert.notEqual(first, "persist:csgclaw-browser");
});


test("ordinary browser tabs allow IPv4 and IPv6 loopback services by default", () => {
  const origin = "http://127.0.0.1:18080";
  for (const address of [
    "http://localhost:3000/",
    "http://127.0.0.1:3000/",
    "http://127.2.3.4:3000/",
    "http://[::1]:3000/",
  ]) {
    assert.equal(browserURL(address, origin), address);
  }
});

test("Agent browser partitions are ephemeral in-memory and distinct per session instance", () => {
  const first = agentBrowserPartition("session-a", 1);
  const second = agentBrowserPartition("session-b", 2);
  const reopened = agentBrowserPartition("session-a", 3);
  assert.equal(first.startsWith("persist:"), false);
  assert.equal(second.startsWith("persist:"), false);
  assert.notEqual(first, "persist:csgclaw-browser");
  assert.notEqual(first, second);
  assert.notEqual(first, reopened);
});

test("loopback proxy URLs accept only local sidecar HTTP proxies", () => {
  assert.equal(loopbackProxyURL("http://127.0.0.1:43210"), "http://127.0.0.1:43210");
  assert.equal(loopbackProxyURL("http://127.0.0.1:43210/"), "http://127.0.0.1:43210");
  for (const bad of [
    "",
    "https://127.0.0.1:43210",
    "http://localhost:43210",
    "http://10.0.0.1:43210",
    "http://127.0.0.1:43210/path",
    "http://user:pass@127.0.0.1:43210",
    "http://127.0.0.1",
  ]) {
    assert.throws(() => loopbackProxyURL(bad));
  }
});
