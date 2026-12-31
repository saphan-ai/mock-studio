---
name: mcp-mock
description: Runs a free mock MCP (Model Context Protocol) server so an agent's tool calls can be tested without a real server. Use when you must declare tools, resources or prompts for an MCP client, make a tool return a chosen result or fail (an isError result or a JSON-RPC error), delay a tool, or assert that a client called a tool.
license: Apache-2.0
compatibility: Go 1.26 to build and run; curl for the control calls shown here. Loopback only; standard library only.
metadata:
  saphan.origin: mock-studio
  saphan.mock: mcp-mock
  saphan.contract: mocks.adapter/v1
  saphan.mcp.revision: "2025-06-18"
---

# mcp-mock

A mock MCP server for testing agents. One run (a scope) gets its own MCP endpoint on a loopback
port you choose; the tools, resources, prompts, results, failures and latency it serves are
**settings** of that run. Everything below is run from the repository root (`mock-studio`).
Names in the examples are fictional.

## Start it

<!-- example serve -->
```
go -C mocks/mcp run ./cmd/mcp-mock serve --control 127.0.0.1:9100
```

It stays in the foreground and logs one line per call: method, tool, argument **names** (only names the scope declares, a method only if the mock serves it;
anything else is `(unknown)`, `(undeclared)` or a count), whether an
`Authorization` header was present, outcome. Never a value. Stop it with Ctrl-C.
Without a control surface, one session over stdio: `go -C mocks/mcp run ./cmd/mcp-mock stdio`
(settings as files: `--tools file.json --resources file.json --prompts file.json`, and
`--tool-error none|result|rpc`, `--tool-latency-ms n`).

## Open a run

<!-- example open-a-scope ports=18080 -->
```
curl -s -X POST http://127.0.0.1:9100/_mock/v1/scopes -d '{"run_id":"demo-run","listener":{"protocol":"http","host":"127.0.0.1","port":18080}}'
```

The MCP endpoint is now `http://127.0.0.1:18080/mcp` (Streamable HTTP, revision 2025-06-18; every
reply is one `application/json` body; no `Accept` or session header is required). Close it with
`curl -s -X DELETE http://127.0.0.1:9100/_mock/v1/scopes/demo-run`.

## Declare tools

The `tools` setting is a JSON **string** holding an array. A tool has `name`, `description`,
`inputSchema` (default `{"type":"object"}`), `result` (the text it returns), optional `structured`
(an object, sent as `structuredContent`), optional `error` and optional `latency_ms`.

<!-- example declare-a-tool -->
```
curl -s -X PUT http://127.0.0.1:9100/_mock/v1/scopes/demo-run/settings -d '{"tools":"[{\"name\":\"get_invoice\",\"description\":\"Fetch a fictional invoice.\",\"inputSchema\":{\"type\":\"object\",\"properties\":{\"id\":{\"type\":\"string\"}},\"required\":[\"id\"]},\"result\":\"Invoice inv-42 is paid.\"}]"}'
```

It answers with every setting of the run. The call below is what proves the tool is declared.

Call it as a client would:

<!-- example call-the-tool -->
```
curl -s http://127.0.0.1:18080/mcp -d '{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_invoice","arguments":{"id":"inv-42"}}}'
```

```output
{"jsonrpc":"2.0","id":1,"result":{"content":[{"type":"text","text":"Invoice inv-42 is paid."}],"isError":false}}
```

An unknown tool is the JSON-RPC error `-32602` ("Unknown tool: ..."), an unknown method `-32601`,
an unknown resource `-32002`, a malformed body `-32700`.
Resources (`resources` setting: `uri`, `name`, `mimeType`, `text`) and prompts (`prompts` setting:
`name`, `arguments`, `messages` with `{{argument}}` placeholders) are declared the same way and
served by `resources/list`, `resources/read`, `prompts/list` and `prompts/get`.

## Set a failure

Per tool, in its declaration: `"error":{"kind":"result","message":"Invoice service is down."}`
reaches the caller as a tool **result** with `isError: true`; `"error":{"kind":"rpc","message":"...","code":-32011}`
reaches it as a JSON-RPC **error** (code defaults to -32000).

For every tool at once, without redeclaring them:

<!-- example fail-every-tool -->
```
curl -s -X PUT http://127.0.0.1:9100/_mock/v1/scopes/demo-run/settings -d '{"tool_error":"rpc"}'
```

Call the tool again and the failure is what comes back (this call has no `-d '…'` last on the line,
so it is shown with its output):

<!-- example see-the-failure -->
```
curl -s http://127.0.0.1:18080/mcp --data '{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"get_invoice","arguments":{"id":"inv-42"}}}'
```

```output
{"jsonrpc":"2.0","id":2,"error":{"code":-32000,"message":"The mock was told to fail every tool call (setting tool_error=rpc)."}}
```

`tool_error` is `none`, `result` or `rpc`. `tool_latency_ms` (0 to 10000) delays every tool call;
a tool's own `latency_ms` delays just that tool. `http_status` (200 to 599) answers every call with
that HTTP status instead, a transport fault. Each injected failure emits a `fault.injected` event.
`POST /_mock/v1/scopes/demo-run/reset` returns every setting to its default, the tools you declared included. To end only the failure and keep the tools:

<!-- example end-the-failure -->
```
curl -sf -X PUT http://127.0.0.1:9100/_mock/v1/scopes/demo-run/settings -d '{"tool_error":"none"}'
```

| setting | effect |
|---|---|
| `tools` | JSON string holding the array of tools the run serves |
| `resources` | JSON string holding the array of resources the run serves |
| `prompts` | JSON string holding the array of prompts the run serves |
| `tool_error` | `none`, `result` or `rpc`: forces every tool call to fail |
| `tool_latency_ms` | milliseconds every tool call waits (0 to 10000) |
| `http_status` | HTTP status every call to the endpoint is answered with (200 to 599) |

## Assert a call

Every call emits `request.received` with the safe fields `method`, `tool` and `http_method`; the
arguments, the body and every header stay out of the event. Follow the stream of one run, and
`grep` for the call you expect:

```
curl -sN 'http://127.0.0.1:9100/_mock/v1/events?run_id=demo-run' | grep --line-buffered '"tool":"get_invoice"'
```

That stream never ends by itself, so the line above is not run by the skill check. To look for one call
and stop, bound the stream with `-m` and let `grep -m1` end it at the first line it wants. The block ends with the
status of that `grep`, so a call that never arrives fails it:

<!-- example assert-the-call -->
```
curl -s -N -m 5 'http://127.0.0.1:9100/_mock/v1/events?run_id=demo-run' | grep -m1 '"tool":"get_invoice"' > /dev/null &
sleep 1
curl -sf http://127.0.0.1:18080/mcp --data '{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"get_invoice","arguments":{"id":"inv-42"}}}' > /dev/null
wait $!
```

A call that never arrives is a line that never appears. The event's `correlation_id` is the
trace-id of the `traceparent` header the client sent, or a generated one.

## Close the run

<!-- example close-the-run -->
```
curl -sf -X DELETE http://127.0.0.1:9100/_mock/v1/scopes/demo-run
```

## Prove the mock to the suite

```
go -C conformance run ./cmd/mocks-conformance --control http://127.0.0.1:9100
```

Exit 0 means every check passed; the suite exercises `ping` and the settings, not your tools. The
tests in `mocks/mcp` (`go -C mocks/mcp test -count=1 ./...`) exercise the tools, errors and the
no-secret rule.

## What it will not do

It is not an MCP client and does not implement sampling, roots, authorization flows, sessions or a
server-initiated stream (`GET /mcp` answers 405). It binds loopback only and refuses any other host.
