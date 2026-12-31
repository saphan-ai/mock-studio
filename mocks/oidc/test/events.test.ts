import assert from "node:assert/strict";
import { after, before, describe, test } from "node:test";
import { basic, codeFlow, ctl, openRun, pkce, REDIRECT, secretOf, setSettings, startMock, tokenCall, authorize } from "./support.js";
import type { Run } from "./support.js";

let m: Awaited<ReturnType<typeof startMock>>;
let run: Run;
const events: any[] = [];

before(async () => {
  m = await startMock();
  const sub = m.mock.bus.subscribe(null);
  sub.wake = () => events.push(...sub.queue.splice(0).map((l) => JSON.parse(l)));
  run = await openRun(m);
});
after(() => m.mock.stop());

const EVENT_KEYS = new Set(["schema", "event_id", "at", "run_id", "correlation_id", "correlation_source", "mock", "kind", "direction", "protocol", "summary", "outcome", "fault", "latency_ms", "payload"]);
const KINDS = new Set(["request.received", "response.sent", "message.delivered", "callout.sent", "fault.injected", "scenario.set", "scope.opened", "scope.reset", "scope.closed", "scope.mismatch"]);

describe("events", () => {
  test("every call emits a request and a response in the mocks.event/v1 envelope with the run's id", async () => {
    events.length = 0;
    await codeFlow(run);
    await setSettings(run, { token_delay_ms: 0 });
    assert.equal(events.length, 5, "two calls, each a request and a response, and one scenario.set");
    for (const e of events) {
      assert.equal(e.schema, "mocks.event/v1");
      assert.equal(e.run_id, run.runId);
      assert.match(e.event_id, /^[A-Za-z0-9._:-]{8,128}$/);
      assert.match(e.at, /^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{3}Z$/);
      assert.match(e.correlation_id, /^[0-9a-f]{32}$/);
      assert.notEqual(e.correlation_id, "0".repeat(32));
      assert.deepEqual(e.mock, { name: "oidc-mock", version: "0.1.0", contract: "mocks.adapter/v1" });
      assert.ok(KINDS.has(e.kind), e.kind);
      assert.ok(e.summary.length >= 1 && e.summary.length <= 512);
      for (const k of Object.keys(e)) assert.ok(EVENT_KEYS.has(k), `unexpected key ${k}`);
    }
    const paths = events.filter((e) => e.kind === "request.received").map((e) => e.payload.fields.path);
    assert.deepEqual(paths, ["/authorize", "/token"]);
    assert.equal(events.filter((e) => e.kind === "response.sent").length, 2);
    assert.ok(events.some((e) => e.kind === "scenario.set"));
  });

  test("a traceparent becomes the correlation id, and one without becomes a fresh id for each call", async () => {
    events.length = 0;
    const trace = "0af7651916cd43dd8448eb211c80319c";
    await fetch(`${run.issuer}/jwks.json`, { headers: { traceparent: `00-${trace}-b7ad6b7169203331-01` } });
    await fetch(`${run.issuer}/jwks.json`);
    await fetch(`${run.issuer}/jwks.json`);
    const requests = events.filter((e) => e.kind === "request.received");
    assert.equal(requests[0].correlation_id, trace);
    assert.equal(requests[0].correlation_source, "traceparent");
    assert.equal(requests[1].correlation_source, "generated");
    assert.notEqual(requests[1].correlation_id, requests[2].correlation_id);
    const response = events.filter((e) => e.kind === "response.sent")[0];
    assert.equal(response.correlation_id, trace, "the answer carries the call's id");
  });

  test("a call whose baggage names another run is served and recorded as scope.mismatch under this run", async () => {
    events.length = 0;
    const res = await fetch(`${run.issuer}/jwks.json`, { headers: { baggage: "mocks.run=other-run-1" } });
    assert.equal(res.status, 200);
    const mismatch = events.find((e) => e.kind === "scope.mismatch");
    assert.equal(mismatch.run_id, run.runId);
    assert.match(mismatch.summary, /other-run-1/);
  });

  test("a refused call is recorded with outcome refused and the safe fields only", async () => {
    events.length = 0;
    await tokenCall(run, { grant_type: "client_credentials", scope: "a b", client_secret: "not-for-events" }, basic("test-client", "wrong"));
    const request = events.find((e) => e.kind === "request.received");
    assert.deepEqual(request.payload, { redacted: false, fields: { method: "POST", path: "/token", grant_type: "client_credentials", scope: "a b" } });
    assert.equal(events.find((e) => e.kind === "response.sent").outcome, "refused");
  });
});

describe("no secret in an event or a log line", () => {
  test("a whole flow leaves no secret, code, verifier, token or Authorization value in any event or log line", async () => {
    events.length = 0;
    m.lines.length = 0;
    const { verifier, challenge } = pkce();
    const res = await authorize(run, challenge);
    const code = new URL(res.headers.get("location") as string).searchParams.get("code") as string;
    const secret = secretOf(run);
    const token = await tokenCall(run, { grant_type: "authorization_code", code, redirect_uri: REDIRECT, code_verifier: verifier }, basic("test-client", secret));
    const body: any = await token.json();
    await tokenCall(run, { grant_type: "refresh_token", refresh_token: body.refresh_token }, basic("test-client", secret));
    await tokenCall(run, { grant_type: "client_credentials", client_id: "test-client", client_secret: secret });
    await fetch(`${run.issuer}/userinfo`, { headers: { Authorization: `Bearer ${body.access_token}` } });
    await fetch(`${run.issuer}/userinfo`, { headers: { Authorization: "Bearer sentinel-bearer-value-123456" } });
    assert.ok(events.length >= 10);
    const everything = JSON.stringify(events) + "\n" + m.lines.join("\n");
    const forbidden = [
      secret, code, verifier, challenge, body.access_token, body.id_token, body.refresh_token,
      Buffer.from(`test-client:${secret}`).toString("base64"), "sentinel-bearer-value-123456",
    ];
    for (const value of forbidden) assert.ok(!everything.includes(value), `leaked ${value.slice(0, 6)}…`);
    assert.ok(m.lines.length >= 5, "the mock did log");
    assert.ok(m.lines.every((l) => !l.includes("?")), "no query string reaches the log");
  });
});

describe("the end of a run's events", () => {
  const DELAY_MS = 5000;

  function watch(runId: string, on: (event: any) => void = () => {}): { seen: any[]; stop: () => void } {
    const seen: any[] = [];
    const sub = m.mock.bus.subscribe(runId);
    sub.wake = () => {
      for (const event of sub.queue.splice(0).map((l) => JSON.parse(l))) {
        seen.push(event);
        on(event);
      }
    };
    return { seen, stop: () => m.mock.bus.unsubscribe(sub) };
  }

  test("scope.closed is the last event of a run closed while a token call waits", async () => {
    const own = await openRun(m, "closing");
    await setSettings(own, { token_delay_ms: DELAY_MS });
    let waiting = (): void => {};
    const delayed = new Promise<void>((done) => (waiting = done));
    const events = watch(own.runId, (e) => e.kind === "fault.injected" && waiting());
    const started = Date.now();
    const call = assert.rejects(tokenCall(own, { grant_type: "client_credentials" }, basic("test-client", secretOf(own))), "the delayed call gets no answer, so no token");
    await delayed;
    assert.equal((await ctl(own.control, "DELETE", `/scopes/${own.runId}`)).status, 204);
    await call;
    events.stop();
    assert.ok(Date.now() - started < DELAY_MS / 2, `closed after ${Date.now() - started} ms`);
    assert.equal(events.seen.at(-1).kind, "scope.closed", events.seen.map((e) => e.kind).join(" "));
  });

  test("a run closed just before a token call starts its delay does not wait for the delay", async () => {
    const mine = await startMock();
    const own = await openRun(mine, "early");
    await setSettings(own, { token_delay_ms: DELAY_MS });
    const seen: string[] = [];
    let stopped: Promise<void> | undefined;
    const sub = mine.mock.bus.subscribe(own.runId);
    sub.wake = () => {
      for (const kind of sub.queue.splice(0).map((l) => JSON.parse(l).kind as string)) {
        seen.push(kind);
        if (kind === "request.received") stopped = mine.mock.stop(); // closes the run before the handler runs
      }
    };
    const started = Date.now();
    await assert.rejects(tokenCall(own, { grant_type: "client_credentials" }, basic("test-client", secretOf(own))));
    await stopped;
    assert.ok(Date.now() - started < DELAY_MS / 2, `closed after ${Date.now() - started} ms`);
    assert.equal(seen.at(-1), "scope.closed", seen.join(" "));
  });
});
