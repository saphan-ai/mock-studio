// One bad call must not stop the mock. A crash test runs the mock as a child process: a crash inside this process
// would end the test runner instead of failing one test.
import { after, describe, it } from "node:test";
import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import type { ChildProcess } from "node:child_process";
import net from "node:net";
import { fileURLToPath } from "node:url";
import { basic, ctl, openRun, secretOf, startMock, tokenCall } from "./support.js";

const MAIN = fileURLToPath(new URL("../src/main.js", import.meta.url));
const children: ChildProcess[] = [];

after(() => {
  for (const child of children) child.kill("SIGKILL");
});

interface Child {
  proc: ChildProcess;
  control: string;
  stderr: () => string;
}

function startChild(): Promise<Child> {
  return new Promise((resolve, reject) => {
    const proc = spawn(process.execPath, [MAIN, "serve", "--control", "127.0.0.1:0"], { stdio: ["ignore", "pipe", "pipe"] });
    children.push(proc);
    let err = "";
    proc.stderr?.on("data", (d: Buffer) => (err += d.toString()));
    let out = "";
    proc.stdout?.on("data", (d: Buffer) => {
      out += d.toString();
      const m = /(http:\/\/127\.0\.0\.1:\d+)/.exec(out.split("\n")[0] ?? "");
      if (m !== null && out.includes("\n")) resolve({ proc, control: m[1] as string, stderr: () => err });
    });
    proc.once("exit", (code) => reject(new Error(`the mock ended before it printed its control URL (exit ${code}): ${err}`)));
  });
}

/** Write raw bytes to a port and collect the answer until the peer closes or `after` says stop. */
function rawCall(port: number, bytes: string, mode: "answer" | "hang-up"): Promise<string> {
  return new Promise((resolve) => {
    const sock = net.connect(port, "127.0.0.1", () => {
      sock.write(bytes);
      if (mode === "hang-up") setTimeout(() => sock.destroy(), 50);
    });
    let got = "";
    sock.on("data", (d) => (got += d.toString()));
    sock.on("error", () => {});
    sock.on("close", () => resolve(got));
    setTimeout(() => sock.destroy(), 1500);
  });
}

async function lives(child: Child): Promise<boolean> {
  if (child.proc.exitCode !== null) return false;
  try {
    const res = await ctl(child.control, "GET", "/health");
    return res.status === 200;
  } catch {
    return false;
  }
}

async function openRunIn(child: Child): Promise<number> {
  const res = await ctl(child.control, "POST", "/scopes", { run_id: "robust-run", listener: { protocol: "http", host: "127.0.0.1", port: 0 } });
  assert.equal(res.status, 201);
  return res.body.listener.port as number;
}

const controlPort = (child: Child): number => Number(new URL(child.control).port);

describe("a call the mock cannot read does not stop it", () => {
  it("an unreadable target on a run's listener is answered 400 invalid_request", async () => {
    const child = await startChild();
    const port = await openRunIn(child);
    const answer = await rawCall(port, "GET // HTTP/1.1\r\nHost: x\r\nConnection: close\r\n\r\n", "answer");
    assert.ok(await lives(child), `the mock ended: ${child.stderr()}`);
    assert.match(answer, /^HTTP\/1\.1 400 /);
    assert.match(answer, /"error":"invalid_request"/);
  });

  it("an unreadable target on the control port is refused 400 with a reason_code", async () => {
    const child = await startChild();
    const answer = await rawCall(controlPort(child), "GET // HTTP/1.1\r\nHost: x\r\nConnection: close\r\n\r\n", "answer");
    assert.ok(await lives(child), `the mock ended: ${child.stderr()}`);
    assert.match(answer, /^HTTP\/1\.1 400 /);
    assert.match(answer, /"reason_code":"[a-z-]+"/);
  });

  it("a client that hangs up in the middle of a body does not stop a run's listener", async () => {
    const child = await startChild();
    const port = await openRunIn(child);
    await rawCall(port, "POST /token HTTP/1.1\r\nHost: x\r\nContent-Type: application/x-www-form-urlencoded\r\nContent-Length: 100\r\n\r\nabc", "hang-up");
    await new Promise((r) => setTimeout(r, 100));
    assert.ok(await lives(child), `the mock ended: ${child.stderr()}`);
  });

  it("a client that hangs up in the middle of a body does not stop the control port", async () => {
    const child = await startChild();
    await rawCall(controlPort(child), "POST /_mock/v1/scopes HTTP/1.1\r\nHost: x\r\nContent-Type: application/json\r\nContent-Length: 100\r\n\r\n{\"a\"", "hang-up");
    await new Promise((r) => setTimeout(r, 100));
    assert.ok(await lives(child), `the mock ended: ${child.stderr()}`);
  });

  it("a body of 300000 bytes is refused 413 on a run's listener and the mock lives", async () => {
    const child = await startChild();
    const port = await openRunIn(child);
    const answer = await rawCall(port, `POST /token HTTP/1.1\r\nHost: x\r\nContent-Length: 300000\r\nConnection: close\r\n\r\n${"a".repeat(300000)}`, "answer");
    assert.match(answer, /^HTTP\/1\.1 413 /);
    assert.ok(await lives(child));
  });

  it("a body of 300000 bytes is refused 413 on the control port and the mock lives", async () => {
    const child = await startChild();
    const answer = await rawCall(controlPort(child), `POST /_mock/v1/scopes HTTP/1.1\r\nHost: x\r\nContent-Length: 300000\r\nConnection: close\r\n\r\n${"a".repeat(300000)}`, "answer");
    assert.match(answer, /^HTTP\/1\.1 413 /);
    assert.ok(await lives(child));
  });

  it("a run id that cannot be decoded is refused 422 run-id-invalid", async () => {
    const child = await startChild();
    const res = await ctl(child.control, "DELETE", "/scopes/%zz");
    assert.equal(res.status, 422);
    assert.equal(res.body.reason_code, "run-id-invalid");
    assert.ok(await lives(child));
  });
});

describe("a failure inside the provider", () => {
  it("is answered 500 server_error, and the log names the error's name and never its message", async () => {
    const m = await startMock();
    try {
      const run = await openRun(m, "broken");
      m.mock.key.signJwt = () => {
        throw new RangeError("recognisable-message-4711");
      };
      const res = await tokenCall(run, { grant_type: "client_credentials" }, basic("test-client", secretOf(run)));
      assert.equal(res.status, 500);
      assert.equal(((await res.json()) as any).error, "server_error");
      assert.equal(m.lines.filter((l) => l.includes("RangeError")).length, 1, m.lines.join("\n"));
      assert.ok(!m.lines.join("\n").includes("recognisable-message-4711"));
    } finally {
      await m.mock.stop();
    }
  });
});
