// Shared helpers of the tests: a mock in this process, a run, and the calls a relying party makes.
import { createHash, randomBytes } from "node:crypto";
import { Mock } from "../src/control.js";
import { s256 } from "../src/crypto.js";

export const REDIRECT = "http://127.0.0.1:8080/callback";

export interface Run {
  mock: Mock;
  control: string;
  runId: string;
  issuer: string;
  clients: Record<string, { client_id: string; client_secret: string }>;
  lines: string[];
}

let counter = 0;

/** One mock for a test file. `lines` collects every log line the mock writes. */
export async function startMock(): Promise<{ mock: Mock; control: string; lines: string[] }> {
  const lines: string[] = [];
  const mock = new Mock((line) => lines.push(line));
  const control = await mock.serve("127.0.0.1", 0);
  return { mock, control, lines };
}

export async function ctl(control: string, method: string, path: string, body?: unknown): Promise<{ status: number; body: any }> {
  const res = await fetch(control + "/_mock/v1" + path, {
    method,
    headers: { "Content-Type": "application/json" },
    ...(body === undefined ? {} : { body: JSON.stringify(body) }),
  });
  const text = await res.text();
  return { status: res.status, body: text === "" ? undefined : JSON.parse(text) };
}

export async function openRun(m: { mock: Mock; control: string; lines: string[] }, name = "run"): Promise<Run> {
  const runId = `${name}-${Date.now().toString(36)}-${counter++}`;
  const res = await ctl(m.control, "POST", "/scopes", { run_id: runId, listener: { protocol: "http", host: "127.0.0.1", port: 0 } });
  if (res.status !== 201) throw new Error(`open failed: ${JSON.stringify(res.body)}`);
  const l = res.body.listener;
  return { mock: m.mock, control: m.control, runId, issuer: `http://${l.host}:${l.port}`, clients: res.body.clients, lines: m.lines };
}

export function setSettings(run: Run, settings: Record<string, unknown>): Promise<{ status: number; body: any }> {
  return ctl(run.control, "PUT", `/scopes/${run.runId}/settings`, settings);
}

/** Setting `clients` makes new secrets; this reads them back from the control surface, the only place that hands them out. */
export async function refreshClients(run: Run): Promise<void> {
  run.clients = (await ctl(run.control, "GET", `/scopes/${run.runId}/clients`)).body.clients;
}

export function pkce(): { verifier: string; challenge: string } {
  const verifier = randomBytes(32).toString("base64url");
  return { verifier, challenge: s256(verifier) };
}

export function basic(id: string, secret: string): string {
  return "Basic " + Buffer.from(`${id}:${secret}`).toString("base64");
}

export async function authorize(run: Run, challenge: string, extra: Record<string, string> = {}): Promise<Response> {
  const q = new URLSearchParams({
    response_type: "code",
    client_id: "test-client",
    redirect_uri: REDIRECT,
    scope: "openid profile email offline_access",
    state: "st-1",
    nonce: "n-1",
    code_challenge: challenge,
    code_challenge_method: "S256",
    ...extra,
  });
  for (const [k, v] of [...q]) if (v === "") q.delete(k);
  return fetch(`${run.issuer}/authorize?${q}`, { redirect: "manual" });
}

export async function getCode(run: Run, challenge: string, extra: Record<string, string> = {}): Promise<string> {
  const res = await authorize(run, challenge, extra);
  const location = res.headers.get("location");
  if (res.status !== 302 || location === null) throw new Error(`authorize answered ${res.status}`);
  const code = new URL(location).searchParams.get("code");
  if (code === null) throw new Error(`no code in ${location.split("?")[0]}`);
  return code;
}

export function tokenCall(run: Run, form: Record<string, string>, authorization?: string, headers: Record<string, string> = {}): Promise<Response> {
  return fetch(`${run.issuer}/token`, {
    method: "POST",
    headers: { "Content-Type": "application/x-www-form-urlencoded", ...(authorization ? { Authorization: authorization } : {}), ...headers },
    body: new URLSearchParams(form),
  });
}

export function secretOf(run: Run, id = "test-client"): string {
  return (run.clients[id] as { client_secret: string }).client_secret;
}

/** Sign in and redeem the code: the whole authorization code flow with PKCE. */
export async function codeFlow(run: Run, extra: Record<string, string> = {}): Promise<{ status: number; body: any; verifier: string; code: string }> {
  const { verifier, challenge } = pkce();
  const code = await getCode(run, challenge, extra);
  const res = await tokenCall(run, { grant_type: "authorization_code", code, redirect_uri: REDIRECT, code_verifier: verifier }, basic("test-client", secretOf(run)));
  return { status: res.status, body: await res.json(), verifier, code };
}

export function decode(jwt: string): { header: any; claims: any } {
  const [h, c] = jwt.split(".") as [string, string];
  return { header: JSON.parse(Buffer.from(h, "base64url").toString()), claims: JSON.parse(Buffer.from(c, "base64url").toString()) };
}

export function digest(text: string): string {
  return createHash("sha256").update(text).digest("hex");
}
