// A run's listener: every call on it belongs to the run. It records the call, applies the scenario settings, answers
// it through oidc.ts and records the answer. Nothing in a call can change the run.
import http from "node:http";
import type { IncomingMessage, ServerResponse } from "node:http";
import { clearPayload, correlation } from "./events.js";
import { jsonReply, protocolError } from "./errors.js";
import type { Reply } from "./errors.js";
import { handle } from "./oidc.js";
import type { Call, Ctx } from "./oidc.js";
import type { SigningKey } from "./crypto.js";
import type { Scope } from "./scope.js";

export const MAX_BODY_BYTES = 1 << 16;

export interface Logger {
  (line: string): void;
}

function baggageRun(header: string | undefined): string {
  for (const member of (header ?? "").split(",")) {
    const [k, v] = member.trim().split("=");
    if (k === "mocks.run" && v) return v;
  }
  return "";
}

async function readBody(req: IncomingMessage): Promise<{ text: string; oversize: boolean }> {
  const chunks: Buffer[] = [];
  let size = 0;
  for await (const chunk of req) {
    size += (chunk as Buffer).length;
    if (size > MAX_BODY_BYTES) return { text: "", oversize: true };
    chunks.push(chunk as Buffer);
  }
  return { text: Buffer.concat(chunks).toString("utf8"), oversize: false };
}

function write(res: ServerResponse, reply: Reply): void {
  res.writeHead(reply.status, { ...reply.headers, "Content-Length": Buffer.byteLength(reply.body) });
  res.end(reply.body);
}

/** The safe fields of a call: what the manifest allows in clear, and never a code, a token, a secret or a verifier. */
function safeFields(call: Call): Record<string, string> {
  const fields: Record<string, string> = { method: call.method, path: call.path };
  const grant = call.form.get("grant_type");
  if (grant !== null) fields.grant_type = grant;
  const client = call.form.get("client_id") ?? call.query.get("client_id");
  if (client !== null) fields.client_id = client.slice(0, 64);
  const scope = call.form.get("scope") ?? call.query.get("scope");
  if (scope !== null) fields.scope = scope.slice(0, 128);
  return fields;
}

export function openListener(scope: Scope, key: SigningKey, log: Logger): Promise<http.Server> {
  const server = http.createServer((req, res) => void serve(scope, key, log, req, res));
  server.headersTimeout = 5000;
  return new Promise((resolve, reject) => {
    server.once("error", reject);
    server.listen(scope.port, scope.host, () => {
      server.off("error", reject);
      const address = server.address();
      if (address && typeof address === "object") scope.port = address.port;
      resolve(server);
    });
  });
}

/** The one entry of the listener: whatever a call does, the rejection stays here and the server goes on. */
async function serve(scope: Scope, key: SigningKey, log: Logger, req: IncomingMessage, res: ServerResponse): Promise<void> {
  const call = serveCall(scope, key, log, req, res);
  scope.calls.add(call);
  try {
    await call;
  } catch (err) {
    if (res.writableEnded || res.destroyed || res.socket?.destroyed) return; // the client is gone: nobody to answer
    log(`oidc run=${scope.runId} call failed: ${(err as Error).name}`);
    try {
      if (res.headersSent) res.destroy();
      else write(res, protocolError({ status: 500, error: "server_error", description: "The provider failed on this request and nothing was done; see the mock's own log." }));
    } catch {
      res.destroy();
    }
  } finally {
    scope.calls.delete(call);
  }
}

async function serveCall(scope: Scope, key: SigningKey, log: Logger, req: IncomingMessage, res: ServerResponse): Promise<void> {
  const started = Date.now();
  const trace = correlation(req.headers.traceparent as string | undefined);
  const common = { correlation_id: trace.id, correlation_source: trace.source };
  const other = baggageRun(req.headers.baggage as string | undefined);
  if (other !== "" && other !== scope.runId) {
    scope.emit("scope.mismatch", "internal", `call on run ${scope.runId} endpoint carried baggage for run ${other}`, common);
  }
  let url: URL;
  try {
    url = new URL(req.url ?? "/", "http://listener.invalid");
  } catch {
    log(`oidc run=${scope.runId} unreadable request target -> 400 corr=${trace.id}`);
    write(res, protocolError({ status: 400, error: "invalid_request", description: "The request target could not be read and the request was refused; send a path that starts with a single slash." }));
    return;
  }
  const body = await readBody(req);
  const call: Call = {
    method: req.method ?? "GET",
    path: url.pathname,
    query: url.searchParams,
    form: new URLSearchParams(body.oversize ? "" : body.text),
    authorization: req.headers.authorization,
  };
  scope.emit("request.received", "inbound", `${call.method} ${call.path}`, { ...common, payload: clearPayload(safeFields(call)) });

  let faultName: string | undefined;
  const ctx: Ctx = {
    scope,
    key,
    fault(setting, summary) {
      faultName = setting;
      scope.emit("fault.injected", "internal", summary, { ...common, outcome: "fault", fault: setting });
    },
    sleep(ms) {
      return new Promise((done) => {
        const signal = scope.closing.signal;
        if (signal.aborted) return done(); // the run closed before the wait began: no abort event will come
        const stop = (): void => (clearTimeout(timer), done());
        const timer = setTimeout(() => (signal.removeEventListener("abort", stop), done()), ms);
        signal.addEventListener("abort", stop, { once: true });
      });
    },
  };

  let reply: Reply;
  const forced = scope.num("error_status");
  if (body.oversize) {
    reply = protocolError({ status: 413, error: "invalid_request", description: `The request body is larger than ${MAX_BODY_BYTES} bytes and the request was refused; send a smaller body.` });
  } else if (forced > 0) {
    ctx.fault("error_status", `answering ${forced} as scenario setting error_status says`);
    reply = jsonReply(forced, { error: "server_error", error_description: `The scenario setting error_status makes this mock answer ${forced} to every request; set it to 0 to turn it off.` });
  } else {
    try {
      reply = await handle(ctx, call);
    } catch (err) {
      // The name only: a message may carry a value of the call.
      log(`oidc run=${scope.runId} call failed: ${(err as Error).name} corr=${trace.id}`);
      reply = protocolError({ status: 500, error: "server_error", description: "The provider failed on this request and nothing was done; see the mock's own log." });
    }
  }
  const outcome = faultName !== undefined ? "fault" : reply.status >= 400 || reply.error !== undefined ? "refused" : "ok";
  scope.emit("response.sent", "outbound", `response ${reply.status}${reply.error ? " " + reply.error : ""}`, {
    ...common,
    outcome,
    ...(faultName !== undefined ? { fault: faultName } : {}),
    latency_ms: Date.now() - started,
  });
  log(`oidc run=${scope.runId} ${call.method} ${call.path} -> ${reply.status} corr=${trace.id}`);
  write(res, reply);
}
