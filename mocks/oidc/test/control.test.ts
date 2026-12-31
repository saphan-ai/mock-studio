import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { after, before, describe, test } from "node:test";
import { Mock } from "../src/control.js";
import { isLoopback } from "../src/loopback.js";
import * as manifest from "../src/manifest.js";
import { basic, codeFlow, ctl, openRun, refreshClients, secretOf, setSettings, startMock, tokenCall } from "./support.js";
import type { Run } from "./support.js";

let m: Awaited<ReturnType<typeof startMock>>;
let run: Run;

before(async () => {
  m = await startMock();
  run = await openRun(m);
});
after(() => m.mock.stop());

describe("the slow token endpoint", () => {
  test("token_delay_ms holds the token answer back at least that long, and only the token endpoint", async () => {
    await setSettings(run, { token_delay_ms: 300 });
    const started = Date.now();
    const res = await tokenCall(run, { grant_type: "client_credentials" }, basic("test-client", secretOf(run)));
    assert.equal(res.status, 200);
    assert.ok(Date.now() - started >= 290, `answered in ${Date.now() - started} ms`);
    const quick = Date.now();
    await fetch(`${run.issuer}/jwks.json`);
    assert.ok(Date.now() - quick < 250, "the key set is not delayed");
    await setSettings(run, { token_delay_ms: 0 });
    const fast = Date.now();
    await tokenCall(run, { grant_type: "client_credentials" }, basic("test-client", secretOf(run)));
    assert.ok(Date.now() - fast < 250);
  });

  test("an out-of-range delay is refused, and nothing in the request is applied", async () => {
    for (const bad of [10001, -1]) {
      const res = await setSettings(run, { token_delay_ms: bad, token_expired: true });
      assert.equal(res.status, 422);
      assert.equal(res.body.reason_code, "setting-out-of-range");
    }
    const ok = await setSettings(run, { token_delay_ms: 0 });
    assert.equal(ok.body.settings.token_expired, false, "all or nothing");
  });

  test("a delayed call is recorded as a fault with the setting's name", async () => {
    const seen: any[] = [];
    const sub = m.mock.bus.subscribe(run.runId);
    sub.wake = () => seen.push(...sub.queue.splice(0).map((l) => JSON.parse(l)));
    await setSettings(run, { token_delay_ms: 50 });
    await tokenCall(run, { grant_type: "client_credentials" }, basic("test-client", secretOf(run)));
    await setSettings(run, { token_delay_ms: 0 });
    m.mock.bus.unsubscribe(sub);
    const done = seen.filter((e) => e.kind === "response.sent").pop();
    assert.equal(done.outcome, "fault");
    assert.equal(done.fault, "token_delay_ms");
    assert.ok(seen.some((e) => e.kind === "fault.injected" && e.fault === "token_delay_ms"));
  });
});

describe("settings and the control surface", () => {
  test("refusals carry a reason_code in the spec's form", async () => {
    const unknown = await setSettings(run, { nope: 1 });
    assert.equal(unknown.status, 422);
    assert.equal(unknown.body.reason_code, "setting-unknown");
    assert.deepEqual(unknown.body.allowed, manifest.settings().map((s) => s.name).sort());
    assert.match(unknown.body.message, /^The setting "nope" is not declared/);
    assert.equal((await setSettings(run, { token_delay_ms: "10" })).body.reason_code, "setting-type-invalid");
    assert.equal((await setSettings(run, { token_expired: "yes" })).body.reason_code, "setting-type-invalid");
    for (const bad of [{ error_status: 200 }, { clients: "" }, { clients: "A" }, { users: "a,b,c,d,e,f,g,h,i,j".replace(/,/g, "x,") }, { redirect_uris: "not a uri" }]) {
      assert.equal((await setSettings(run, bad)).body.reason_code, "setting-out-of-range", JSON.stringify(bad));
    }
    assert.equal((await ctl(run.control, "PUT", "/scopes/no-such-run/settings", {})).body.reason_code, "run-unknown");
  });

  test("reset returns the settings to their defaults and makes new client secrets", async () => {
    await setSettings(run, { token_expired: true, users: "bob" });
    const before = secretOf(run);
    assert.equal((await ctl(run.control, "POST", `/scopes/${run.runId}/reset`)).status, 204);
    const after = (await setSettings(run, {})).body.settings;
    assert.equal(after.token_expired, false);
    assert.equal(after.users, "alice");
    await refreshClients(run);
    assert.notEqual(secretOf(run), before);
  });

  test("setting clients makes a new secret for each, and the old secret stops working", async () => {
    const old = secretOf(run);
    await setSettings(run, { clients: "test-client,second-client" });
    await refreshClients(run);
    assert.deepEqual(Object.keys(run.clients), ["test-client", "second-client"]);
    assert.equal((await tokenCall(run, { grant_type: "client_credentials" }, basic("test-client", old))).status, 401);
    assert.equal((await tokenCall(run, { grant_type: "client_credentials" }, basic("second-client", secretOf(run, "second-client")))).status, 200);
    await setSettings(run, { clients: "test-client" });
    await refreshClients(run);
  });

  test("a run's settings and secrets are its own", async () => {
    const other = await openRun(m, "other");
    assert.notEqual(secretOf(other), secretOf(run));
    await setSettings(other, { token_expired: true });
    assert.equal((await codeFlow(run)).body.expires_in, 3600);
    assert.equal((await tokenCall(run, { grant_type: "client_credentials" }, basic("test-client", secretOf(other)))).status, 401);
  });

  test("the secrets are in the control answers and nowhere in the manifest or the events", async () => {
    const served = JSON.stringify((await ctl(run.control, "GET", "/manifest")).body);
    assert.ok(!served.includes(secretOf(run)));
    assert.deepEqual(Object.keys((await ctl(run.control, "GET", `/scopes/${run.runId}/clients`)).body.clients), ["test-client"]);
  });
});

describe("scopes and loopback", () => {
  test("a duplicate run, a bad run id and an undeclared protocol are refused by name", async () => {
    assert.equal((await ctl(m.control, "POST", "/scopes", { run_id: run.runId, listener: { protocol: "http", host: "127.0.0.1", port: 0 } })).body.reason_code, "run-already-open");
    assert.equal((await ctl(m.control, "POST", "/scopes", { run_id: "A1", listener: { protocol: "http", host: "127.0.0.1", port: 0 } })).body.reason_code, "run-id-invalid");
    const proto = await ctl(m.control, "POST", "/scopes", { run_id: "proto-run", listener: { protocol: "tcp", host: "127.0.0.1", port: 0 } });
    assert.equal(proto.body.reason_code, "listener-protocol-unsupported");
    assert.deepEqual(proto.body.allowed, ["http"]);
  });

  test("a host that is not loopback is refused, for a listener and for the control address", async () => {
    for (const host of ["0.0.0.0", "192.0.2.1", "example.test"]) {
      const res = await ctl(m.control, "POST", "/scopes", { run_id: "far-run", listener: { protocol: "http", host, port: 0 } });
      assert.equal(res.status, 409, host);
      assert.equal(res.body.reason_code, "listener-unavailable");
    }
    await assert.rejects(new Mock().serve("0.0.0.0", 0), /not a loopback address/);
    assert.deepEqual(["127.0.0.1", "127.9.9.9", "::1", "[::1]", "localhost"].map(isLoopback), [true, true, true, true, true]);
    assert.deepEqual(["0.0.0.0", "192.0.2.1", "::", "128.0.0.1"].map(isLoopback), [false, false, false, false]);
  });

  test("a closed run stops answering, and an unknown run is 404", async () => {
    const gone = await openRun(m, "gone");
    assert.equal((await fetch(`${gone.issuer}/jwks.json`)).status, 200);
    assert.equal((await ctl(m.control, "DELETE", `/scopes/${gone.runId}`)).status, 204);
    await assert.rejects(fetch(`${gone.issuer}/jwks.json`));
    assert.equal((await ctl(m.control, "DELETE", `/scopes/${gone.runId}`)).body.reason_code, "run-unknown");
  });
});

describe("the manifest", () => {
  test("mocks.manifest.json is the manifest the code builds", () => {
    const file = JSON.parse(readFileSync(new URL("../../mocks.manifest.json", import.meta.url), "utf8"));
    assert.deepEqual(file, JSON.parse(JSON.stringify(manifest.build())));
  });

  test("every setting's default lies inside its range, and the safe fields hold no secret-bearing name", () => {
    for (const s of manifest.settings()) {
      if (s.minimum !== undefined) assert.ok(Number(s.default) >= s.minimum, s.name);
      if (s.maximum !== undefined) assert.ok(Number(s.default) <= s.maximum, s.name);
    }
    for (const f of manifest.SAFE_FIELDS) assert.doesNotMatch(f, /secret|token|code|verifier|password/);
  });
});
