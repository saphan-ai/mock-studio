# ucp-mock

A free SMS centre mock that speaks EMI-UCP 4.6 over raw TCP (`mocks.adapter/v1`), standard library only.

One scope is one loopback port. A client opens a session (operation 60), submits short messages (51), signals
alerts (31) and, when the run says so, receives delivery notifications (53). Every frame is an event.

- Start: `go run ./cmd/ucp-mock serve --control 127.0.0.1:9101` (from this directory).
- Use it: see [SKILL.md](SKILL.md) — send, force a declared rejection, delay answers, assert a frame.
- Test it: `go test -count=1 ./...`; the suite: `go -C ../../conformance run ./cmd/mocks-conformance --manifest ../mocks/ucp/mocks.manifest.json`.
- It is the first mock the suite drives through a framed tcp probe (`framing` in [the standard](../../spec/MOCK_ADAPTER_V1.md), §2.2).
- No secret in a log or an event: a session's password, the numbers and the text of a message are never written.
- The codec follows the public EMI-UCP specification as its author read it; it was not checked against the document.
- License: Apache-2.0.
