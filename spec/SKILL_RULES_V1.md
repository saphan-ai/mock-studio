# Skill rules, version 1

Every mock ships a `SKILL.md`: the page an agent reads to learn the mock at once. A skill that names a
setting the mock lacks, or shows a command that fails, teaches an agent something false. `mocks-skillcheck`
(`conformance/cmd/mocks-skillcheck`) refuses such a skill by name. This page is the rules it enforces.

```
go -C conformance run ./cmd/mocks-skillcheck --root <repository root> --all        # every mocks/*/SKILL.md and mocks/*/examples/*/SKILL.md
go -C conformance run ./cmd/mocks-skillcheck --root <repository root> --dir <mock directory> [--manifest <path>] [-v]
```

It prints one line per refusal, `REFUSED <code> [<name>] SKILL.md:<line> - <what was measured, what is refused, what to do next>`,
and ends with `skills=<n> refused=<n> unrun=<n>`. Key on the `<code>`, never on the sentence.
Exit codes: `0` every skill passed · `1` a skill is refused · `2` usage or an unreadable file · `3` nothing is
refused but an example could not run on this host (`UNRUN` is reported and is not a pass).

The manifest is `<dir>/mocks.manifest.json`; where a directory holds none and exactly one `<dir>/examples/*/mocks.manifest.json`,
that one (the OpenAPI mock's skill describes the mock built from its example document). `--manifest` overrides both.

## Rule A — the front matter

The skill starts with a YAML front matter block between two `---` lines. A field that is missing is refused as
`front-matter-field-missing`, one that is wrong as `front-matter-field-wrong`, a block that cannot be read as
`front-matter-unreadable`; each names the field.

| field | must be |
|---|---|
| `name` | lower-case words joined by hyphens, 2 to 63 characters (an empty string is refused) |
| `description` | a non-empty string of at most 1024 characters |
| `license` | `Apache-2.0` (an empty string is refused) |
| `metadata` | a mapping holding `saphan.origin`, a non-empty string |
| `metadata.saphan.contract`, `metadata.mock.contract` | when present, the manifest's `contract` |
| `metadata.saphan.mock`, `metadata.mock.name` | when present, the manifest's `name` |

## Rule B — the names the skill uses

A Markdown table whose first column is headed `setting` lists settings; one headed `operation` lists operations.
The first cell of each row names them in code spans (`` `error_status` ``).

- A setting row naming a setting the manifest does not declare is refused as `setting-not-declared`. A name with a
  template part (`operation_status.<id>`) is declared when the manifest declares a setting that begins with the text before `<`;
  that text must be non-empty and end with `.` or `_`, else the row is refused as `setting-not-declared` (`<x>` or `s<x>` would
  otherwise document every setting that begins with it).
- A setting the manifest declares and no settings table lists is refused as `setting-undocumented`: an agent cannot use what it
  was never told.
- An operation row is declared when the manifest has an `x-operations` entry of that name or the setting
  `operation_status.<snake_case name>` (`listOrders` is `operation_status.list_orders`); otherwise it is refused as
  `operation-not-declared`. A table of operations of a system whose manifest declares none is therefore not headed `operation`.

## Rule C — the worked examples

A fenced block is a worked example when the line directly above its opening fence is an HTML comment:

```
<!-- example <name> [from=skill] [ports=<port>[,<port>…]] [requires=<program>[,<program>…]] -->
```

`serve` takes the place of `<name>` for the one block that starts the mock. Names are lower-case words joined by hyphens and
unique in the skill. A marker the check does not understand is refused as `example-marker-invalid`, naming it.

- **The serve block** is a shell block that starts the mock and stays in the foreground. The check runs it in the background and
  waits for `GET /_mock/v1/health` on the manifest's control port. A skill with no serve block is refused as
  `example-serve-missing`; one with a serve block and no other example as `example-failed` naming `(none)`; a serve block that
  ends or never answers as `example-serve-failed`.
- **The examples** run in file order against that one mock, so one may use what an earlier one opened. A block is `sh` (a fence
  with no language, `sh`, `bash`, `shell` or `console`), `python` (run with `python3 -I`, the standard library only) or `steps`
  (below). Any other block with a marker is refused as `example-marker-invalid`. A block runs from the repository root;
  `from=skill` runs it from the directory of `SKILL.md`.
- **Ports.** Every port the skill writes for the control surface (the manifest's `control.url`) and every port named by a `ports=`
  attribute anywhere in the skill is replaced by a free loopback port, in every command and every shown output, as a whole number
  (`\b18080\b`). The sockets the check itself opens (the free ports, the health probe, the `steps` calls it makes against the
  ports it assigned) are loopback. The check does not confine what an example's own commands dial: an example may reach
  another host if its text says so, and `steps` URLs are not restricted. Skills are repository-authored text; the check does
  not defend against a hostile one.
- **Environment.** A block runs with the environment `PATH`, `HOME`, `TMPDIR`, `LANG` and the go toolchain's own variables
  (`GOCACHE`, `GOMODCACHE`, `GOPATH`, `GOFLAGS`, `GOROOT`, `GOTOOLCHAIN`, `GOPROXY`, `GOSUMDB`, `GOWORK`, `GOENV`, `GOTMPDIR`) when the checker
  has them set, and nothing else of the checker's: a block cannot read a token the checker was started with. No mock declares
  a variable of its own today; one that does adds it to this list. A shell block writes `${TMPDIR:-/tmp}`, because an
  ordinary login may not set `TMPDIR`; any other use of it is refused as `example-tmpdir-without-default`.
- **Exit code.** A shell block runs as `sh -e`, so every command in it must succeed: the first command that fails ends the
  block with its status, and a block that does not exit `0` within 90 seconds is refused as `example-failed`. (`curl` exits `0`
  on an error status unless it has `-f`; an example that must fail on one says so, or shows the status in an output block.)
  A command sent to the background with `&` is outside `-e`: a block that backgrounds a check ends with `wait $!`, the status of
  that job (a bare `wait` returns `0` whatever the job returned and proves nothing).
- **Shown output.** A fence with the language `output` directly after an example (blank lines allowed between) is what its
  standard output must be. Trailing spaces and surrounding blank lines are ignored; a line that is exactly `...` stands for any
  run of lines; when there is no `...` and both sides are one JSON value, they are compared as JSON, so key order and layout
  do not matter. An empty `output` block is what an example that prints nothing prints, and matches nothing else. A mismatch is
  refused as `example-output-mismatch`, naming the example and the first difference. An `output`
  block that follows nothing is refused as `example-marker-invalid`.
- **`requires=`** names programs the example needs on the host. If one is missing, no block runs (a later example builds on the mock
  and the examples before it) and every block of the skill is counted `UNRUN` (exit `3`), never a pass.
  If the host refuses a loopback socket every example is `UNRUN` for the same reason.
- **`steps`** is a script of HTTP calls and stream reads for what a shell says badly (a watch opened before the call that changes
  what it sees). One step per line: `POST|PUT|GET|DELETE <url> [json]` (must answer 2xx; a `GET` records
  `metadata.resourceVersion` as `$RV`), `WATCH <url>`, `EXPECT <TYPE> <name>`, `EXPECT END`, and `EVENT <kind> <fault>` (an event of
  the run opened by the first `POST …/_mock/v1/scopes`). `$CONTROL`, `$SCOPE` and `$PORT` are the mock's addresses.
- Text outside a marked block is prose and is not run. A command a skill shows for a person to adapt (a `<placeholder>`, a tool
  the host may lack) is not marked.

## Rule D — no secret in a log

An example may send a credential. The shapes the check recognises, and no others, are: a bearer token; a quoted `"name": "value"`
or `name = "value"` pair; a `name=value` pair in a query or form, with any prefix before the name (`GITHUB_TOKEN=`); an
`Authorization` header; an unquoted `<name>: <value>` line whose name ends in `key`, `token`, `secret`, `password` or `passwd`
(`X-Api-Key:`, `Client-Secret:`); `curl -u user:password`; `https://user:password@host`; a `.login(user, password)` call. The names
that count as a credential's are `password`, `passwd`, `passphrase`, `secret`, `secret_key`, `secret_access_key`, `client_secret`, `token`, `access_token`,
`refresh_token`, `api_key`, `credential` and `authorization`. A credential in another shape (a value in a name this list does not
hold, a binary blob) is not recognised and can reach the report. The check never prints the text of an example command. It prints the name of the example, its line, and
for a passing example with `-v` the **names** of the credentials it sends (`sends credentials: password`), never a value. Every byte
it writes also passes through a redactor that replaces each credential value found in the skill's blocks, and each credential-shaped
pair in what a process printed, by `<secret NAME>`, so a mock that echoes a credential back into an error cannot carry it into the report.
A text is redacted whole before it is cut to the length of a message and before it is quoted, so a credential that straddles a cut is
never printed in part; where the check's own capture of a process's output hit its cap, the last bytes the longest known credential
could fill are withheld.

## Generated skills

A mock built from an OpenAPI document has its skill written by `openapi-mock skill --spec <document> --manifest <manifest> --out <SKILL.md>`
(`mocks/openapi`): the operations with their parameters and request fields, the errors each declares and what to do about each,
pagination and rate limits and backoff where the document declares them (and a plain statement where it does not), the scenario
settings and how to assert them, and worked examples derived from the document and run by the rules above. The input is the document and
the manifest, nothing else; a manifest that is not the one the document produces is refused. The same inputs give the same bytes.
Text a person writes goes between `<!-- hand:begin flows -->` / `<!-- hand:end flows -->` (and `pitfalls`); the generator copies it
byte for byte (CRLF line ends are read as LF, so a file saved with them is written back with LF), and refuses, naming the file and
the line, any line that mentions `hand:begin` or `hand:end` and is not exactly one of those markers (a capital, a missing or extra
space, an indent), a hand section it does not know, and one that is unclosed or twice, rather than dropping the text. A hand
section therefore cannot quote a marker, not even in a code fence. `--check` writes nothing and exits `1`
when the file is not what the inputs now produce.
