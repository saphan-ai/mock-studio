// The control surface (/_mock/v1, spec section 4) and the mock that owns the scopes.
import http from "node:http";
import type { IncomingMessage, ServerResponse } from "node:http";
import net from "node:net";
import { SigningKey } from "./crypto.js";
import { EventBus } from "./events.js";
import { Refusal } from "./errors.js";
import { openListener } from "./listener.js";
import { isLoopback } from "./loopback.js";
import type { Logger } from "./listener.js";
import * as manifest from "./manifest.js";
import { Scope, validateSettings } from "./scope.js";

const BASE = "/_mock/v1";
const RUN_ID = /^[a-z0-9][a-z0-9._-]{2,63}$/;
const MAX_CONTROL_BODY = 64 * 1024;
const KEEPALIVE_MS = 5000;
const SCOPE_PATH = new RegExp(`^${BASE}/scopes/([^/]+)(/reset|/settings|/clients)?$`);

interface Open {
  scope: Scope;
  server: http.Server;
}

export class Mock {
  readonly bus = new EventBus();
  readonly key = new SigningKey();
  private readonly scopes = new Map<string, Open>();
  private controlUrl = manifest.DEFAULT_CONTROL_URL;
  private httpd: http.Server | undefined;

  constructor(readonly log: Logger = () => {}) {}

  /** Start the control endpoint on a loopback host:port (port 0 picks one) and return its URL. */
  async serve(host: string, port: number): Promise<string> {
    if (!isLoopback(host)) {
      throw new Error(`The control address ${host} is not a loopback address and was refused; this mock serves loopback only, use 127.0.0.1.`);
    }
    const httpd = http.createServer((req, res) => {
      this.route(req, res).catch((err: unknown) => {
        this.log(`oidc control error: ${(err as Error).name}`);
        res.destroy();
      });
    });
    this.httpd = httpd;
    await new Promise<void>((resolve, reject) => {
      httpd.once("error", reject);
      httpd.listen(port, host, resolve);
    });
    const address = httpd.address() as net.AddressInfo;
    this.controlUrl = `http://${host.includes(":") ? `[${host}]` : host}:${address.port}`;
    return this.controlUrl;
  }

  async stop(): Promise<void> {
    for (const run of [...this.scopes.keys()]) await this.closeScope(run);
    const httpd = this.httpd;
    if (httpd === undefined) return;
    httpd.closeAllConnections();
    await new Promise<void>((resolve) => httpd.close(() => resolve()));
  }

  // -- scopes -----------------------------------------------------------------------------

  private find(run: string): Open {
    const open = this.scopes.get(run);
    if (open === undefined) throw new Refusal(404, "run-unknown", `No scope is open for run "${run}" and the request was refused; open it first.`);
    return open;
  }

  private async openScope(body: unknown): Promise<Record<string, unknown>> {
    const req = (body ?? {}) as { run_id?: unknown; listener?: { protocol?: unknown; host?: unknown; port?: unknown } };
    const runId = req.run_id;
    if (typeof runId !== "string" || !RUN_ID.test(runId)) {
      throw new Refusal(422, "run-id-invalid", `The run_id ${JSON.stringify(runId)} does not match ^[a-z0-9][a-z0-9._-]{2,63}$ and was refused; send a conforming id.`);
    }
    const l = req.listener ?? {};
    if (l.protocol !== "http") {
      throw new Refusal(422, "listener-protocol-unsupported", `The listener protocol ${JSON.stringify(l.protocol)} is not one this mock serves and was refused; use one of the allowed protocols.`, ["http"]);
    }
    if (typeof l.host !== "string" || !isLoopback(l.host)) {
      throw new Refusal(409, "listener-unavailable", `The listener host ${JSON.stringify(l.host)} is not a loopback address and the scope was refused; this mock serves loopback only, assign 127.0.0.1.`);
    }
    if (typeof l.port !== "number" || !Number.isInteger(l.port) || l.port < 0 || l.port > 65535) {
      throw new Refusal(422, "request-invalid", "The listener port is not an integer from 0 to 65535 and the scope was refused; assign a port.");
    }
    if (this.scopes.has(runId)) {
      throw new Refusal(409, "run-already-open", `The run "${runId}" is already open and the second open was refused; close it first or pick another run_id.`);
    }
    const scope = new Scope(runId, l.host, l.port, this.bus);
    let server: http.Server;
    try {
      server = await openListener(scope, this.key, this.log);
    } catch (err) {
      throw new Refusal(409, "listener-unavailable", `The listener ${l.host}:${l.port} could not be opened and the scope was refused (${(err as NodeJS.ErrnoException).code ?? "error"}); assign a free port.`);
    }
    if (this.scopes.has(runId)) {
      server.close(); // two opens of one run raced; the first wins
      throw new Refusal(409, "run-already-open", `The run "${runId}" is already open and the second open was refused; close it first or pick another run_id.`);
    }
    this.scopes.set(runId, { scope, server });
    scope.emit("scope.opened", "internal", `scope opened for run ${runId}`);
    // The client secrets are handed out here and on the clients endpoint, the control plane, and nowhere else.
    return { run_id: runId, listener: { protocol: "http", host: scope.host, port: scope.port }, clients: scope.clientSnapshot() };
  }

  private async closeScope(run: string): Promise<void> {
    const { scope, server } = this.find(run);
    this.scopes.delete(run);
    scope.closing.abort();
    server.closeAllConnections();
    await new Promise<void>((resolve) => server.close(() => resolve()));
    await Promise.allSettled(scope.calls); // a call still being served records its events before the last one
    scope.emit("scope.closed", "internal", `scope closed for run ${run}`);
  }

  // -- routing ----------------------------------------------------------------------------

  private async route(req: IncomingMessage, res: ServerResponse): Promise<void> {
    const method = req.method ?? "GET";
    try {
      let url: URL;
      try {
        url = new URL(req.url ?? "/", "http://control.invalid");
      } catch {
        throw new Refusal(400, "request-invalid", "The request target could not be read and nothing was done; send a path that starts with a single slash.");
      }
      if (url.pathname === `${BASE}/health` && method === "GET") return json(res, 200, { status: "ok" });
      if (url.pathname === `${BASE}/manifest` && method === "GET") return json(res, 200, manifest.build(this.controlUrl));
      if (url.pathname === `${BASE}/events` && method === "GET") return this.stream(req, res, url.searchParams.get("run_id"));
      if (url.pathname === `${BASE}/scopes` && method === "POST") return json(res, 201, await this.openScope(await body(req)));
      const m = SCOPE_PATH.exec(url.pathname);
      if (m === null) throw new Refusal(404, "not-found", `The path ${url.pathname} is not part of the control surface and nothing was done; see spec section 4 for the paths.`);
      let run: string;
      try {
        run = decodeURIComponent(m[1] as string);
      } catch {
        throw new Refusal(422, "run-id-invalid", `The run id in the path ${url.pathname} cannot be decoded and the request was refused; send a conforming id.`);
      }
      const tail = m[2];
      if (tail === undefined && method === "DELETE") {
        await this.closeScope(run);
        return empty(res, 204);
      }
      if (tail === "/reset" && method === "POST") {
        this.find(run).scope.reset();
        return empty(res, 204);
      }
      if (tail === "/settings" && method === "PUT") {
        const { scope } = this.find(run);
        return json(res, 200, { settings: scope.apply(validateSettings(await body(req))) });
      }
      if (tail === "/clients" && method === "GET") return json(res, 200, { clients: this.find(run).scope.clientSnapshot() });
      throw new Refusal(405, "method-not-allowed", `${method} is not allowed on ${url.pathname} and nothing was done; use the method the spec lists for this path.`);
    } catch (err) {
      if (err instanceof Refusal) return json(res, err.status, err.document());
      this.log(`oidc control error: ${(err as Error).message}`);
      json(res, 500, { message: "The control request failed and nothing was done; see the mock's own log.", reason_code: "internal-error" });
    }
  }

  private stream(req: IncomingMessage, res: ServerResponse, run: string | null): void {
    const sub = this.bus.subscribe(run);
    res.writeHead(200, { "Content-Type": "text/event-stream", "Cache-Control": "no-cache", Connection: "close" });
    res.write(": connected\n\n");
    const flush = (): void => {
      for (let line = sub.queue.shift(); line !== undefined; line = sub.queue.shift()) res.write(`data: ${line}\n\n`);
    };
    sub.wake = flush;
    const timer = setInterval(() => res.write(": keep-alive\n\n"), KEEPALIVE_MS);
    req.on("close", () => {
      clearInterval(timer);
      this.bus.unsubscribe(sub);
    });
  }
}

async function body(req: IncomingMessage): Promise<unknown> {
  const chunks: Buffer[] = [];
  let size = 0;
  for await (const chunk of req) {
    size += (chunk as Buffer).length;
    if (size > MAX_CONTROL_BODY) throw new Refusal(413, "request-too-large", `The request body is larger than ${MAX_CONTROL_BODY} bytes and was refused; send less.`);
    chunks.push(chunk as Buffer);
  }
  const raw = Buffer.concat(chunks).toString("utf8");
  if (raw === "") return undefined;
  try {
    return JSON.parse(raw);
  } catch {
    throw new Refusal(400, "request-invalid", "The request body is not valid JSON and nothing was done; send a JSON object.");
  }
}

function json(res: ServerResponse, status: number, doc: unknown): void {
  const data = JSON.stringify(doc);
  res.writeHead(status, { "Content-Type": "application/json", "Content-Length": Buffer.byteLength(data) });
  res.end(data);
}

function empty(res: ServerResponse, status: number): void {
  res.writeHead(status, { "Content-Length": 0 });
  res.end();
}
