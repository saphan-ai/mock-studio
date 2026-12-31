// Command line: `serve --control host:port`, `manifest`. The log goes to stderr and never holds a secret.
import { Mock } from "./control.js";
import * as manifest from "./manifest.js";

const USAGE = "usage: node dist/src/main.js serve [--control 127.0.0.1:19100] | manifest";

async function main(argv: string[]): Promise<number> {
  const [command, ...rest] = argv;
  if (command === "manifest") {
    process.stdout.write(JSON.stringify(manifest.build(), null, 2) + "\n");
    return 0;
  }
  if (command !== "serve") {
    process.stderr.write(USAGE + "\n");
    return command === "--help" || command === "-h" ? 0 : 2;
  }
  if (rest.includes("--help")) {
    process.stdout.write(USAGE + "\n");
    return 0;
  }
  let control = "127.0.0.1:19100";
  for (let i = 0; i < rest.length; i++) {
    if (rest[i] === "--control") control = rest[++i] ?? "";
  }
  const colon = control.lastIndexOf(":");
  const host = control.slice(0, colon).replace(/^\[|\]$/g, "");
  const port = Number(control.slice(colon + 1));
  if (colon < 1 || !Number.isInteger(port) || port < 0 || port > 65535) {
    process.stderr.write(`The control address "${control}" is not host:port and was refused; use for example 127.0.0.1:19100.\n`);
    return 2;
  }
  const mock = new Mock((line) => process.stderr.write(line + "\n"));
  let url: string;
  try {
    url = await mock.serve(host, port);
  } catch (err) {
    process.stderr.write((err as Error).message + "\n");
    return 2;
  }
  process.stdout.write(`${manifest.NAME} control ${url}\n`);
  await new Promise<void>((resolve) => {
    for (const sig of ["SIGINT", "SIGTERM"] as const) process.once(sig, () => resolve());
  });
  await mock.stop();
  return 0;
}

process.exitCode = await main(process.argv.slice(2));
