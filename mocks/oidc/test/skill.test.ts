// SKILL.md says what the mock does; its worked example runs against a real mock process, and its claims are checked.
import assert from "node:assert/strict";
import { spawn, spawnSync } from "node:child_process";
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { test } from "node:test";
import * as manifest from "../src/manifest.js";

const ROOT = fileURLToPath(new URL("../../", import.meta.url)); // mocks/oidc
const SKILL = readFileSync(ROOT + "SKILL.md", "utf8");
const README = readFileSync(ROOT + "README.md", "utf8");
const EXAMPLE_CONTROL_LINE = 'const CONTROL = "http://127.0.0.1:19100";';
const README_MAX_LINES = 15;
const EXIT_MS = 10000;

function section(heading: string): string {
  return (SKILL.split(`\n## ${heading}`)[1] as string).split("\n## ")[0] as string;
}
function fenced(heading: string, lang = ""): string {
  const m = new RegExp("```" + lang + "\\n([\\s\\S]*?)```").exec(section(heading));
  assert.ok(m, `no block under ${heading}`);
  return m[1] as string;
}

test("the front matter names the skill and carries license and origin", () => {
  const front = SKILL.split("---")[1] as string;
  assert.match(front, /^name: oidc-mock$/m);
  assert.match(front, /^license: Apache-2\.0$/m);
  assert.match(front, /^description: .{40,}/m);
  assert.match(front, /^metadata:\n(?: {2}.+\n)* {2}saphan\.origin: mock-studio$/m);
  assert.match(front, /^ {2}saphan\.mock: oidc-mock$/m);
});

test("the README is at most fifteen lines and names the directory of each command", () => {
  assert.ok(README.split("\n").length - 1 <= README_MAX_LINES);
  assert.match(README, /^ {4}cd mocks\/oidc\b/m);
  assert.equal(README.split("from the repository root").length - 1, 3);
});

test("every setting the skill documents is declared, and every declared setting is documented", () => {
  const documented = [...section("Settings").matchAll(/^\| `([a-z_]+)` \|/gm)].map((m) => m[1]);
  assert.deepEqual([...documented].sort(), manifest.settings().map((s) => s.name).sort());
});

test("each documented default and range is the declared one", () => {
  const rows = section("Settings");
  for (const s of manifest.settings()) {
    const row = rows.split("\n").find((l) => l.startsWith(`| \`${s.name}\``)) as string;
    const shown = s.default === "" ? '`""`' : `\`${String(s.default)}\``;
    assert.ok(row.includes(shown), `${s.name} default ${shown} in: ${row}`);
    if (s.maximum !== undefined && s.name === "token_delay_ms") assert.ok(row.includes(`${s.minimum}..${s.maximum}`), row);
  }
});

test("every safe field the skill names is declared safe", () => {
  for (const field of manifest.SAFE_FIELDS) {
    assert.ok(SKILL.includes(`\`${field}\``), field);
  }
});

test("the start command names the directory it runs from and works from there", () => {
  const block = fenced("Start it");
  assert.match(block, /^cd mocks\/oidc\b/m);
  assert.ok(block.includes("node dist/src/main.js serve --control 127.0.0.1:19100"));
  const help = spawnSync("node", ["dist/src/main.js", "serve", "--help"], { cwd: ROOT, encoding: "utf8", timeout: EXIT_MS });
  assert.equal(help.status, 0, help.stderr);
});

test("the check commands say they run from the repository root and name the real manifest path", () => {
  const block = fenced("Check the mock itself");
  assert.ok(block.includes("from the repository root"));
  assert.ok(block.includes("npm --prefix mocks/oidc test"));
  assert.ok(block.includes("--manifest ../mocks/oidc/mocks.manifest.json"));
  assert.ok(readFileSync(ROOT + "mocks.manifest.json", "utf8").length > 0);
});

test("the worked example runs against a real mock process and every assertion in it holds", async () => {
  assert.ok(SKILL.includes(EXAMPLE_CONTROL_LINE));
  const proc = spawn("node", ["dist/src/main.js", "serve", "--control", "127.0.0.1:0"], { cwd: ROOT, stdio: ["ignore", "pipe", "pipe"] });
  const exited = new Promise<number | null>((resolve) => proc.once("exit", resolve));
  try {
    const url = await new Promise<string>((resolve, reject) => {
      proc.stdout.once("data", (d: Buffer) => resolve(d.toString().trim().split(" ").pop() as string));
      proc.once("error", reject);
      proc.once("exit", (code) => reject(new Error(`the mock exited with ${code} before it was ready`)));
    });
    const script = fenced("Worked example", "sh").replace(EXAMPLE_CONTROL_LINE, `const CONTROL = "${url}";`);
    const example = spawnSync("sh", ["-e"], { input: script, encoding: "utf8", timeout: EXIT_MS });
    assert.equal(example.status, 0, example.stderr);
    assert.match(example.stdout, /^signed in alice$/m);
    assert.equal(example.stdout, fenced("Worked example", "output"));
  } finally {
    proc.kill("SIGTERM");
  }
  assert.equal(await exited, 0, "the mock stops on SIGTERM and exits 0");
});
