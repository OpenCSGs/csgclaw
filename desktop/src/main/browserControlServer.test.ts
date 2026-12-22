import assert from "node:assert/strict";
import { request } from "node:http";
import test from "node:test";
import {
  BrowserControlServer,
  type BrowserControlHost,
} from "./browserControlServer";

const token = "a".repeat(64);

function stubHost(): BrowserControlHost & { calls: string[] } {
  const calls: string[] = [];
  return {
    calls,
    async ensureView() {
      calls.push("ensureView");
    },
    async execCDP(id, method, params) {
      calls.push(`exec:${id}:${method}:${JSON.stringify(params ?? null)}`);
      return { ok: true };
    },
    async setInputLock(id, locked) {
      calls.push(`lock:${id}:${locked}`);
    },
    async destroyView(id) {
      calls.push(`close:${id}`);
    },
  };
}

async function post(
  server: BrowserControlServer,
  path: string,
  body: unknown,
  options: { token?: string; host?: string; method?: string } = {},
): Promise<{ status: number; body: string }> {
  const url = new URL(path, server.origin);
  return await new Promise((resolve, reject) => {
    const payload = JSON.stringify(body);
    const req = request(
      {
        hostname: url.hostname,
        port: url.port,
        path: url.pathname,
        method: options.method ?? "POST",
        headers: {
          host: options.host ?? url.host,
          "content-type": "application/json",
          authorization: `Bearer ${options.token ?? token}`,
          "content-length": Buffer.byteLength(payload),
        },
      },
      (res) => {
        let text = "";
        res.on("data", (chunk) => (text += chunk));
        res.on("end", () => resolve({ status: res.statusCode ?? 0, body: text }));
      },
    );
    req.on("error", reject);
    req.end(payload);
  });
}

async function startServer(host: BrowserControlHost | null) {
  const server = new BrowserControlServer({
    resolveHost: () => host,
    createToken: () => Buffer.from(token, "hex"),
  });
  await server.start();
  return server;
}

test("rejects requests whose Host header is not the loopback endpoint", async (t) => {
  const host = stubHost();
  const server = await startServer(host);
  t.after(() => server.dispose());
  const response = await post(server, "/v1/exec", { id: "s1", method: "Page.navigate" }, { host: "attacker.example" });
  assert.equal(response.status, 403);
  assert.deepEqual(host.calls, []);
});

test("requires the control token", async (t) => {
  const host = stubHost();
  const server = await startServer(host);
  t.after(() => server.dispose());
  const response = await post(server, "/v1/exec", { id: "s1", method: "Page.navigate" }, { token: "b".repeat(64) });
  assert.equal(response.status, 401);
  assert.deepEqual(host.calls, []);
});

test("rejects unknown routes, methods and CDP methods", async (t) => {
  const host = stubHost();
  const server = await startServer(host);
  t.after(() => server.dispose());
  assert.equal((await post(server, "/v1/nope", {})).status, 404);
  assert.equal((await post(server, "/v1/exec", {}, { method: "GET" })).status, 405);
  assert.equal(
    (await post(server, "/v1/exec", { id: "s1", method: "Runtime.evaluate;rm" })).status,
    400,
  );
  assert.equal(
    (await post(server, "/v1/exec", { id: "../escape", method: "Page.reload" })).status,
    400,
  );
  assert.deepEqual(host.calls, []);
});

test("fails closed while no host is available", async (t) => {
  const server = await startServer(null);
  t.after(() => server.dispose());
  assert.equal((await post(server, "/v1/exec", { id: "s1", method: "Page.reload" })).status, 503);
});

test("forwards exec, lock and close to the host", async (t) => {
  const host = stubHost();
  const server = await startServer(host);
  t.after(() => server.dispose());
  const exec = await post(server, "/v1/exec", {
    id: "s1",
    method: "CsgClaw.click",
    params: { x: 4, y: 5 },
    url: "https://example.com/",
  });
  assert.equal(exec.status, 200);
  const lock = await post(server, "/v1/lock", { id: "s1", locked: true });
  assert.equal(lock.status, 200);
  const close = await post(server, "/v1/close", { id: "s1" });
  assert.equal(close.status, 200);
  assert.deepEqual(host.calls, [
    "ensureView",
    "exec:s1:CsgClaw.click:{\"x\":4,\"y\":5}",
    "lock:s1:true",
    "close:s1",
  ]);
});

test("reports a dead token after dispose", async (t) => {
  const host = stubHost();
  const server = await startServer(host);
  const origin = server.origin;
  server.dispose();
  await assert.rejects(
    post({ origin } as BrowserControlServer, "/v1/lock", { id: "s1", locked: false }),
  );
  assert.deepEqual(host.calls, []);
});
