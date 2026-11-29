# soap-mock

A free SOAP 1.1 and 1.2 mock for testing SOAP clients without a real service. It reads a WSDL 1.1 document,
routes each call to the operation it names, and answers from the example messages in that document. It speaks
`mocks.adapter/v1`; standard library only; Apache-2.0.

- Bundled neutral example: [examples/charge.wsdl](examples/charge.wsdl), a `Charge` and a `QueryCharge`
  operation, with SOAP 1.1 and SOAP 1.2 bindings and a declared `InsufficientBalance` fault.
- Scenario settings per run: `insufficient_balance` (the declared SOAP fault, HTTP 500) and `latency_ms`.
- Credential-named elements (a token, a password, a key) are redacted in events; headers are never read into one.

From this directory: `go run ./cmd/soap-mock serve --control 127.0.0.1:9100` and `go test -count=1 ./...`.

How to drive it: [SKILL.md](SKILL.md). Conformance, from the repository root:
`go -C conformance run ./cmd/mocks-conformance --manifest ../mocks/soap/mocks.manifest.json` (the suite runs inside `conformance/`, so the path starts with `../`).
