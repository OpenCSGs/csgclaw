import { randomBytes, timingSafeEqual } from "node:crypto";
import {
  createServer,
  type IncomingMessage,
  type Server,
  type ServerResponse,
} from "node:http";
import { BrowserControlMethod } from "../shared/browserControl";
import { loopbackProxyURL } from "./browserPolicy";

export type EnsureViewOptions = {
  url?: string;
  proxyURL?: string;
};

// The desktop browser control plane. The Go sidecar drives a browser view by
// talking to this loopback HTTP server instead of exposing CDP to a renderer.
export type BrowserControlHost = {
  ensureView(id: string, options?: EnsureViewOptions): Promise<void>;
  execCDP(id: string, method: string, params?: unknown): Promise<unknown>;
  setInputLock(id: string, locked: boolean): Promise<void>;
  destroyView(id: string): Promise<void>;
};

export type BrowserControlServerOptions = {
  // Resolved per request so the server can start before the desktop window
  // exists and so a closed browser manager fails closed instead of crashing.
  resolveHost: () => BrowserControlHost | null;
  log?: (message: string, detail?: unknown) => void;
  createToken?: () => Buffer;
  bodyLimitBytes?: number;
  // A stuck CDP session must fail the request instead of leaving the sidecar
  // waiting for its own deadline (the sidecar only sees a 40s timeout).
  commandTimeoutMs?: number;
};

export type BrowserControlEndpoint = { origin: string; token: string };

const DEFAULT_BODY_LIMIT_BYTES = 1024 * 1024;
const DEFAULT_COMMAND_TIMEOUT_MS = 15_000;
const MAX_VIEW_ID_LENGTH = 128;
const MAX_URL_LENGTH = 8192;
const VIEW_ID_PATTERN = /^[A-Za-z0-9._-]+$/;
const ALLOWED_CDP_METHODS = new Set<string>([
  "Page.navigate",
  "Page.reload",
  "Page.getNavigationHistory",
  "Page.navigateToHistoryEntry",
  "Page.getFrameTree",
  "Page.getLayoutMetrics",
  "Page.captureScreenshot",
  "DOM.resolveNode",
  "DOM.scrollIntoViewIfNeeded",
  "DOM.getBoxModel",
  "DOM.focus",
  "Accessibility.getFullAXTree",
  "Runtime.evaluate",
  "Runtime.callFunctionOn",
  "Input.dispatchMouseEvent",
  "Input.dispatchKeyEvent",
  "Input.insertText",
  BrowserControlMethod.click,
  BrowserControlMethod.key,
]);
const BEARER_PATTERN = /^Bearer ([0-9a-f]{64})$/;
const POST_ROUTES = new Set(["/v1/exec", "/v1/lock", "/v1/close"]);

class ControlRequestError extends Error {
  constructor(
    readonly status: number,
    message: string,
  ) {
    super(message);
  }
}

function describeError(error: unknown): string {
  return error instanceof Error ? error.message : "Browser control failure.";
}

// Resolves with `work` unless it stalls, then rejects after logging so a hung
// CDP session surfaces as a bounded failure instead of a 40s sidecar timeout.
function withCommandTimeout<T>(
  work: Promise<T>,
  timeoutMs: number,
  onTimeout: () => void,
): Promise<T> {
  return new Promise<T>((resolve, reject) => {
    const timer = setTimeout(() => {
      onTimeout();
      reject(new Error(`Browser command timed out after ${timeoutMs}ms.`));
    }, timeoutMs);
    work.then(
      (value) => {
        clearTimeout(timer);
        resolve(value);
      },
      (error) => {
        clearTimeout(timer);
        reject(error);
      },
    );
  });
}

export class BrowserControlServer {
  private server: Server | undefined;
  private originValue = "";
  private tokenValue = "";
  private disposed = false;

  constructor(private readonly options: BrowserControlServerOptions) {}

  get origin(): string {
    return this.originValue;
  }

  get token(): string {
    return this.tokenValue;
  }

  async start(): Promise<BrowserControlEndpoint> {
    if (this.server) return { origin: this.originValue, token: this.tokenValue };
    if (this.disposed)
      throw new Error("Browser control server has been disposed.");
    const token = (this.options.createToken?.() ?? randomBytes(32)).toString(
      "hex",
    );
    const server = createServer((request, response) => {
      void this.handle(server, request, response);
    });
    await new Promise<void>((resolve, reject) => {
      const onError = (error: Error) => reject(error);
      server.once("error", onError);
      server.listen(0, "127.0.0.1", () => {
        server.removeListener("error", onError);
        resolve();
      });
    });
    const address = server.address();
    if (!address || typeof address === "string") {
      server.close();
      throw new Error("Browser control server did not bind a TCP port.");
    }
    this.server = server;
    this.tokenValue = token;
    this.originValue = `http://127.0.0.1:${address.port}`;
    server.on("error", (error) =>
      this.options.log?.("browser-control-server-error", error),
    );
    return { origin: this.originValue, token };
  }

  dispose(): void {
    this.disposed = true;
    this.server?.close();
    this.server?.closeAllConnections();
    this.server = undefined;
    // The token dies with the listener so a restarted sidecar cannot reuse it.
    this.originValue = "";
    this.tokenValue = "";
  }

  private async handle(
    server: Server,
    request: IncomingMessage,
    response: ServerResponse,
  ): Promise<void> {
    const address = server.address();
    const expectedHost =
      address && typeof address !== "string"
        ? `127.0.0.1:${address.port}`
        : "";
    // Reject DNS-rebinding style requests that reach loopback through a name.
    if (!expectedHost || request.headers.host !== expectedHost) {
      this.respond(response, 403, {
        error: "Browser control requires the loopback Host header.",
      });
      return;
    }
    let pathname: string;
    try {
      pathname = new URL(request.url ?? "/", "http://127.0.0.1").pathname;
    } catch {
      this.respond(response, 400, { error: "Rejected request target." });
      return;
    }
    if (pathname === "/v1/health") {
      if (request.method !== "GET") {
        response.setHeader("Allow", "GET");
        this.respond(response, 405, { error: "Health is GET only." });
        return;
      }
      this.respond(response, 200, { ok: true });
      return;
    }
    if (!POST_ROUTES.has(pathname)) {
      this.respond(response, 404, { error: "Unknown browser control endpoint." });
      return;
    }
    if (request.method !== "POST") {
      response.setHeader("Allow", "POST");
      this.respond(response, 405, { error: "Browser control endpoints are POST only." });
      return;
    }
    if (!this.authorized(request)) {
      this.respond(response, 401, { error: "Browser control token is invalid." });
      return;
    }
    const limit = this.options.bodyLimitBytes ?? DEFAULT_BODY_LIMIT_BYTES;
    const body = await this.readBody(request, limit);
    if (body === null) {
      this.respond(response, 413, { error: "Request body exceeds 1 MiB." });
      return;
    }
    let payload: unknown;
    try {
      payload = JSON.parse(body);
    } catch {
      this.respond(response, 400, { error: "Request body must be a JSON object." });
      return;
    }
    const host = this.options.resolveHost();
    if (!host) {
      this.respond(response, 503, { error: "Browser control is not available." });
      return;
    }
    try {
      const object = requireObject(payload);
      const result =
        pathname === "/v1/exec"
          ? await this.exec(host, object)
          : pathname === "/v1/lock"
            ? await this.lock(host, object)
            : await this.closeView(host, object);
      this.respond(response, 200, result);
    } catch (error) {
      if (error instanceof ControlRequestError) {
        this.respond(response, error.status, { error: error.message });
        return;
      }
      this.options.log?.("browser-control-command-failed", error);
      this.respond(response, 502, { error: describeError(error) });
    }
  }

  private async exec(
    host: BrowserControlHost,
    payload: Record<string, unknown>,
  ): Promise<unknown> {
    const id = requireViewID(payload.id);
    const method = requireCDPMethod(payload.method);
    const params = optionalParams(payload.params);
    const url = optionalURL(payload.url);
    const proxyURL = optionalProxyURL(payload.proxy);
    const timeout = this.options.commandTimeoutMs ?? DEFAULT_COMMAND_TIMEOUT_MS;
    const started = Date.now();
    const run = async (): Promise<unknown> => {
      // Page.navigate carries its own destination; still ensure the view and
      // its isolated session + egress proxy exist before dispatching CDP,
      // without pre-loading `url` twice.
      const navigatesItself =
        method === "Page.navigate" &&
        typeof (params as Record<string, unknown> | undefined)?.url === "string";
      const ensureOptions: EnsureViewOptions = {};
      if (!navigatesItself && url !== undefined) ensureOptions.url = url;
      if (proxyURL !== undefined) ensureOptions.proxyURL = proxyURL;
      await host.ensureView(
        id,
        Object.keys(ensureOptions).length > 0 ? ensureOptions : undefined,
      );
      return { result: await host.execCDP(id, method, params) };
    };
    try {
      return await withCommandTimeout(run(), timeout, () => {
        this.options.log?.("browser-control-command-timeout", {
          id,
          method,
          url,
          timeoutMs: timeout,
          elapsedMs: Date.now() - started,
        });
      });
    } catch (error) {
      this.options.log?.("browser-control-command-failed", {
        id,
        method,
        url,
        elapsedMs: Date.now() - started,
        errorName: error instanceof Error ? error.name : "Error",
        errorMessage: describeError(error),
        errorStack: error instanceof Error ? error.stack : undefined,
      });
      throw new ControlRequestError(502, describeError(error));
    }
  }

  private async lock(
    host: BrowserControlHost,
    payload: Record<string, unknown>,
  ): Promise<unknown> {
    const id = requireViewID(payload.id);
    if (typeof payload.locked !== "boolean")
      throw new ControlRequestError(400, "locked must be a boolean.");
    await host.setInputLock(id, payload.locked);
    return {};
  }

  private async closeView(
    host: BrowserControlHost,
    payload: Record<string, unknown>,
  ): Promise<unknown> {
    const id = requireViewID(payload.id);
    await host.destroyView(id);
    return {};
  }

  private authorized(request: IncomingMessage): boolean {
    const header = request.headers.authorization;
    if (typeof header !== "string" || !this.tokenValue) return false;
    const match = BEARER_PATTERN.exec(header);
    if (!match?.[1]) return false;
    const provided = Buffer.from(match[1], "hex");
    const expected = Buffer.from(this.tokenValue, "hex");
    return (
      provided.length === expected.length && timingSafeEqual(provided, expected)
    );
  }

  private readBody(
    request: IncomingMessage,
    limit: number,
  ): Promise<string | null> {
    return new Promise((resolve) => {
      const chunks: Buffer[] = [];
      let total = 0;
      let settled = false;
      const finish = (value: string | null) => {
        if (settled) return;
        settled = true;
        resolve(value);
      };
      request.on("data", (chunk: Buffer) => {
        if (settled) return;
        total += chunk.length;
        if (total > limit) {
          finish(null);
          request.resume();
          return;
        }
        chunks.push(chunk);
      });
      request.on("end", () => finish(Buffer.concat(chunks).toString("utf8")));
      request.on("error", () => finish(null));
      request.on("aborted", () => finish(null));
    });
  }

  private respond(
    response: ServerResponse,
    status: number,
    payload: unknown,
  ): void {
    const body = JSON.stringify(payload);
    response.writeHead(status, {
      "Content-Type": "application/json; charset=utf-8",
      "Cache-Control": "no-store",
      "X-Content-Type-Options": "nosniff",
      "Content-Length": Buffer.byteLength(body),
    });
    response.end(body);
  }
}

function requireObject(value: unknown): Record<string, unknown> {
  if (!value || typeof value !== "object" || Array.isArray(value))
    throw new ControlRequestError(400, "Request body must be a JSON object.");
  return value as Record<string, unknown>;
}

function requireViewID(value: unknown): string {
  if (
    typeof value !== "string" ||
    value.length === 0 ||
    value.length > MAX_VIEW_ID_LENGTH ||
    !VIEW_ID_PATTERN.test(value)
  )
    throw new ControlRequestError(400, "id must be a browser view identifier.");
  return value;
}

function requireCDPMethod(value: unknown): string {
  if (typeof value !== "string" || !ALLOWED_CDP_METHODS.has(value))
    throw new ControlRequestError(400, "method is not an allowed CDP method.");
  return value;
}

function optionalProxyURL(value: unknown): string | undefined {
  if (value === undefined) return undefined;
  try {
    return loopbackProxyURL(value);
  } catch (error) {
    throw new ControlRequestError(400, describeError(error));
  }
}

function optionalParams(value: unknown): Record<string, unknown> | undefined {
  if (value === undefined) return undefined;
  if (!value || typeof value !== "object" || Array.isArray(value))
    throw new ControlRequestError(400, "params must be a JSON object.");
  return value as Record<string, unknown>;
}

function optionalURL(value: unknown): string | undefined {
  if (value === undefined) return undefined;
  if (typeof value !== "string" || value.length > MAX_URL_LENGTH)
    throw new ControlRequestError(400, "url must be an http(s) URL.");
  let url: URL;
  try {
    url = new URL(value);
  } catch {
    throw new ControlRequestError(400, "url must be an http(s) URL.");
  }
  if (
    (url.protocol !== "http:" && url.protocol !== "https:") ||
    url.username ||
    url.password
  )
    throw new ControlRequestError(400, "url must be an http(s) URL.");
  return url.href;
}
