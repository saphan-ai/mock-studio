# mcp-mock

A free mock MCP server (Apache-2.0, Go standard library only) for testing agents' tool calls.
Tools, resources, prompts, tool results, failures and latency are scenario settings of a run.

    go -C mocks/mcp run ./cmd/mcp-mock serve --control 127.0.0.1:9100

Speaks `mocks.adapter/v1` on the control surface and MCP revision 2025-06-18 over Streamable HTTP
(and stdio: `mcp-mock stdio`). Loopback only. A secret in an argument or an `Authorization` header
is never logged or put in an event; only names are.

Test: `go -C mocks/mcp test -count=1 ./...` · Suite: `go -C conformance run ./cmd/mocks-conformance --control http://127.0.0.1:9100`

How to declare tools, set a failure and assert a call: [SKILL.md](SKILL.md).
