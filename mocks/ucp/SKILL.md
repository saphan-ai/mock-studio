---
name: ucp-mock
description: Test code that sends SMS through an EMI-UCP 4.6 short message centre without a real one. Use when code under test opens a UCP session, submits short messages over raw TCP, handles negative acknowledgements and error codes, or waits for delivery notifications, and you need declared rejections and a record of every frame.
license: Apache-2.0
compatibility: Go 1.26 toolchain; loopback networking. Standard library only.
metadata:
  saphan.origin: mock-studio
  saphan.mock: ucp-mock
  saphan.contract: mocks.adapter/v1
---

# ucp-mock

A free SMS centre mock that speaks EMI-UCP 4.6 over raw TCP. One scope is one loopback port for one run.
A message is one frame, `STX TRN/LEN/O|R/OT/fields…/checksum ETX`, with no line feed. Every command below
runs from the `mocks/ucp` directory. It follows the public EMI-UCP specification as its author read it; it
was not checked against the specification document, so check an unusual field against yours.

## 1. Start it

<!-- example serve from=skill -->
```
go run ./cmd/ucp-mock serve --control 127.0.0.1:9101
```

Leave it running (it prints `control=http://127.0.0.1:9101`). Check it: `go run ./cmd/ucp-mock call --control http://127.0.0.1:9101 GET /_mock/v1/health`.
Every client command below names the control address (`--control`): without it a command goes to `127.0.0.1:9101`,
whatever listens there.

## 2. Open a scope (one run, one port)

`call` prints `HTTP <status>` and exits 0 whatever the status, so the example reads the status line:

<!-- example open-a-scope from=skill ports=15101 -->
```
go run ./cmd/ucp-mock call --control http://127.0.0.1:9101 POST /_mock/v1/scopes '{"run_id":"demo-run-1","listener":{"protocol":"tcp","host":"127.0.0.1","port":15101}}' | grep -q '^HTTP 201'
```

Expect `HTTP 201`. `protocol` is `tcp`. A taken port is `409 listener-unavailable`: pick another.

## 3. Send

<!-- example send-a-message from=skill ports=15101 -->
```
go run ./cmd/ucp-mock send --server 127.0.0.1:15101 --op 60 --password demo-pass
go run ./cmd/ucp-mock send --server 127.0.0.1:15101 --op 51 --to 0000000001 --text "hello" | grep -q 'fields=\["A"'
```

Prints the answer as `R op=51 trn=01 fields=["A" "" "0000000001:171126123456"]`. A positive acknowledgement
starts with `A`; a negative one is `N`, the error code and its text. Your own client speaks the same frames:
see `ucpmsg` (`Message.Pack`, `Unpack`, `ReadFrame`) for the codec this mock uses.

| operation | the mock | answers |
|---|---|---|
| 60 session management | accepts any session | `A` |
| 51 submit short message | validates address, message type and length | `A` with the address and a time stamp, or `N` |
| 31 alert | accepts | `A` |
| 53 delivery notification | sends it after an accepted submission, when the run asks | expects a result `R/53`, says nothing back |
| anything else | refuses | `N` 03 |

A frame that is damaged is answered, not dropped: a wrong checksum is `N` 01 on the sender's transaction
number, a frame that is not UCP at all is `N` 02, and an oversize frame is answered with `N` 02 on its
transaction number, with an event recorded by its size alone and no content. The connection is closed after the oversize answer. A frame that is begun and never
finished is the one exception: a connection that stays silent for 30 seconds is closed, and a half-sent frame
goes with it. The mock answers nothing, publishes no event for it and writes one log line saying the
connection was dropped as idle. Send the whole frame in one write, or expect the connection to be gone.

An unreadable frame is recorded by its size alone, because it may hold a password the mock could not
place; its `payload.digest` is the fixed digest of no bytes and says nothing about the frame.

## 4. Force a rejection

<!-- example force-a-rejection from=skill ports=15101 -->
```
go run ./cmd/ucp-mock set --control http://127.0.0.1:9101 --run demo-run-1 --reject-submit 06
go run ./cmd/ucp-mock send --server 127.0.0.1:15101 --op 51 --to 0000000001 --text "hello" | grep -q 'fields=\["N" "06"'
go run ./cmd/ucp-mock call --control http://127.0.0.1:9101 POST /_mock/v1/scopes/demo-run-1/reset | grep -q '^HTTP 204'
```

| setting | effect |
|---|---|
| `reject_submit` | every submission is answered `N` with this code: 01 checksum, 02 syntax, 03 operation not supported, 04 operation not allowed, 05 call barring active, 06 address invalid, 07 authentication failure, 08 legitimisation code failure, 23 message type not supported, 24 message too long; `none` accepts |
| `latency_ms` | every acknowledgement is held back (0 to 10000) |
| `delivery_notification` | `delivered` or `not-delivered`: after an accepted submission the mock sends operation 53 on the same connection; `off` sends none |

An unknown code is `422 setting-out-of-range` with the allowed list, and nothing is applied. An injected
rejection emits `fault.injected`.

## 5. Assert a frame

Every frame is an event: `request.received` (inbound), `response.sent` (outbound), and `message.delivered`
for a notification. Payload fields are `operation`, `role` (`O` or `R`), `session_type`, `text_length`,
`ack`, `error_code` and `delivery_status`. Start `events` first, then send from another terminal. `--for` ends the
stream, so it is bounded; the example keeps it in the background and reads what it caught:

<!-- example assert-a-frame from=skill ports=15101 -->
```
go run ./cmd/ucp-mock events --control http://127.0.0.1:9101 --run demo-run-1 --for 8s > "${TMPDIR:-/tmp}/ucp-events.txt" &
watcher=$!
sleep 3
go run ./cmd/ucp-mock send --server 127.0.0.1:15101 --op 60 --password demo-pass
wait $watcher
grep -q 'request.received' "${TMPDIR:-/tmp}/ucp-events.txt"
```

## 6. Close

<!-- example close-the-run from=skill -->
```
go run ./cmd/ucp-mock call --control http://127.0.0.1:9101 DELETE /_mock/v1/scopes/demo-run-1 | grep -q '^HTTP 204'
```

## What it never does

- It never contacts a real centre or a handset, and it never checks a password or a legitimisation code.
- The password and new password of a session, the numbers and the text of a message are in no event and no log; the log shows `<withheld>` in their place, and an event gives only the length of the text.
- It does not speak the other UCP operations (alert variants, list management, message modification, inquiry), TLS, or the SMPP protocol.
- It binds loopback only.

## Check the mock itself

```
go -C ../../conformance run ./cmd/mocks-conformance --manifest ../mocks/ucp/mocks.manifest.json
```

The suite drives the mock through its framed tcp probe: it sends the probe frame as bytes and reads one frame
back. `go test ./...` in this directory also runs the suite and requires `fail=0`.
