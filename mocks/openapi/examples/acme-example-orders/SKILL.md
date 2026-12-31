---
name: acme-example-orders
description: "Use when code under test calls the Acme Example Orders API (operations: listOrders, createOrder, getOrder) and you need a stand-in that answers from the API's own OpenAPI document, fails on demand (a forced status, a delay, a failure rate) and records what it was sent. A mock, not the real system."
license: Apache-2.0
metadata:
  saphan.origin: mock-studio/mocks/openapi
  saphan.contract: mocks.adapter/v1
  saphan.mock: acme-example-orders
  saphan.generated-from: examples/acme-example-orders/openapi.yaml
  saphan.generated-digest: sha256:a9bc1a82d2818981aa394a0746231066353efad803bcd48346842e717c41c3d2
---

# Acme Example Orders (mock)

A mock of the Acme Example Orders API, version 1.0.0, served from its OpenAPI document by `openapi-mock`: it validates every request
against the document, answers from the document's examples or schemas, records every call as an event and takes
scenario settings that force failures. It is not the real system. This file is generated from the document and the
manifest (`examples/acme-example-orders/openapi.yaml`); the Flows and Pitfalls sections are written by hand and kept.

## Serve it

From the repository root. The first command stays in the foreground; the second opens a run whose API is then on
`http://127.0.0.1:18080`:

<!-- example serve -->
```
go -C mocks/openapi run ./cmd/openapi-mock serve --spec examples/acme-example-orders/openapi.yaml --name acme-example-orders --control 127.0.0.1:9100
```

<!-- example open-a-run ports=18080 -->
```
curl -s -X POST http://127.0.0.1:9100/_mock/v1/scopes -H 'Content-Type: application/json' -d '{"run_id":"demo-run","listener":{"protocol":"http","host":"127.0.0.1","port":18080}}'
```

```output
{"listener":{"protocol":"http","host":"127.0.0.1","port":18080},"run_id":"demo-run"}
```

Close it with `DELETE http://127.0.0.1:9100/_mock/v1/scopes/demo-run`.

## Operations

| operation | method and path | what it does | answers |
|---|---|---|---|
| `listOrders` | `GET /orders` | List orders (answers from the document's examples) | 200 |
| `createOrder` | `POST /orders` | Place an order (the request body is validated) | 201 |
| `getOrder` | `GET /orders/{orderId}` | Fetch one order (answers from its schema, no example) | 200 |

### `listOrders`

`GET /orders` — List orders (answers from the document's examples)

| parameter | in | required | rules |
|---|---|---|---|
| `limit` | query | no | integer, 1 to 100 |

Answers `200` `application/json`, from the document's example.
`operation_status.list_orders` forces another status for this operation only.
The document declares no error response for it; the errors every operation can give are under "Errors and what to do".

Worked call (exits 0 only when the mock answers 2xx):

<!-- example call-list-orders -->
```
curl -sf http://127.0.0.1:18080/orders
```

```output
[{"id":1001,"quantity":2,"sku":"acme-widget","status":"placed"}]
```

### `createOrder`

`POST /orders` — Place an order (the request body is validated)

Request body (required): `application/json`. A request that breaks a rule below is refused `400` `request-invalid`, naming the field.

| field | required | rules |
|---|---|---|
| `sku` | yes | string, at least 3 characters |
| `quantity` | yes | integer, 1 to 1000 |

Fields not listed are refused (`additionalProperties: false`).

Answers `201` `application/json`, generated from its schema (the same bytes every time).
`operation_status.create_order` forces another status for this operation only.
The document declares no error response for it; the errors every operation can give are under "Errors and what to do".

Worked call (exits 0 only when the mock answers 2xx):

<!-- example call-create-order -->
```
curl -sf -X POST -H 'Content-Type: application/json' -d '{"quantity":1,"sku":"string"}' http://127.0.0.1:18080/orders
```

```output
{"id":1,"quantity":1,"sku":"string","status":"placed"}
```

### `getOrder`

`GET /orders/{orderId}` — Fetch one order (answers from its schema, no example)

| parameter | in | required | rules |
|---|---|---|---|
| `orderId` | path | yes | integer, at least 1 |

Answers `200` `application/json`, generated from its schema (the same bytes every time).
`operation_status.get_order` forces another status for this operation only.
The document declares no error response for it; the errors every operation can give are under "Errors and what to do".

Worked call (exits 0 only when the mock answers 2xx):

<!-- example call-get-order -->
```
curl -sf http://127.0.0.1:18080/orders/1
```

```output
{"id":1,"quantity":1,"sku":"string","status":"placed"}
```

<!-- hand:begin flows -->
## Flows

Each flow runs against the run opened above.

**Your client sends an order the document refuses.** The answer names the field by its JSON pointer and the rule it
broke, and lists every field that broke one; the first is also at the top level:

<!-- example refuse-a-bad-order -->
```
curl -s -X POST -H 'Content-Type: application/json' -d '{"sku":"ab","quantity":0}' http://127.0.0.1:18080/orders
```

```output
{"message":"The request field /body/quantity breaks the rule \"minimum\" of the OpenAPI document and the request was refused; correct that field and send the request again.","reason_code":"request-invalid","pointer":"/body/quantity","rule":"minimum","violations":[{"pointer":"/body/quantity","rule":"minimum"},{"pointer":"/body/sku","rule":"minLength"}]}
```

**Your client uses a method the path does not have.** The answer is `405` and lists the methods that exist:

<!-- example refuse-a-method -->
```
curl -s -X DELETE http://127.0.0.1:18080/orders/1
```

```output
{"message":"The path /orders/{orderId} does not declare the method DELETE and the request was refused; use one of the allowed methods.","reason_code":"method-not-allowed","allowed":["GET"]}
```

**Your client meets a rate limit.** Force `429` on every call, read the answer, and set it back:

<!-- example see-a-429 -->
```
curl -s -X PUT http://127.0.0.1:9100/_mock/v1/scopes/demo-run/settings -H 'Content-Type: application/json' -d '{"status_code":429}' > /dev/null
curl -s http://127.0.0.1:18080/orders
curl -s -X PUT http://127.0.0.1:9100/_mock/v1/scopes/demo-run/settings -H 'Content-Type: application/json' -d '{"status_code":0}' > /dev/null
```

```output
{"message":"The mock answered 429 because the setting \"status_code\" forces it; set it back to 0 to see the document's answer.","reason_code":"fault-injected"}
```
<!-- hand:end flows -->

## Errors and what to do

The mock itself answers these, whatever the document declares:

| status | `reason_code` | what to do |
|---|---|---|
| 404 | `route-unknown` | the path matches no operation of the document: fix the path |
| 405 | `method-not-allowed` | the path exists, the method does not: use one in the `Allow` header |
| 400 | `request-invalid` | the body names the field's JSON `pointer` (`/path/…`, `/query/…`, `/header/…`, `/body/…`) and the `rule` it broke: fix that field; the value is never echoed |
| the forced status | `fault-injected` | a setting forced it (see the settings below); it is the scenario, not a defect |

What a client does about a status it meets, by its class:

| status | what to do |
|---|---|
| `400` | the request is invalid: change what the answer names and send it again; the same request gets the same answer |
| `401` | the credential is missing or wrong: refresh it and retry once; the mock enforces no security scheme, so you see this only by forcing it |
| `403` | the caller may not do this: do not retry; change the caller or the grant |
| `404` | the thing asked for does not exist: do not retry; check the identifier |
| `409` | the request conflicts with the current state: read the current state again, then decide; do not retry unchanged |
| `429` | rate limited: wait for the `Retry-After` seconds when the answer carries it, else back off 1 s, 2 s, 4 s with jitter, then retry |
| `500` | the server failed: retry with exponential backoff (1 s, 2 s, 4 s with jitter) and give up after a few tries |

A forced status is answered with the operation's declared response for it when there is one, else with the refusal document.
The mock sends no response header the document declares (it sets `Content-Type`, and `Allow` on a 405), so a client
that needs `Retry-After` or a rate-limit header from the mock will not see one.

## Pagination

- `listOrders` declares the paging parameters `limit`.

The mock checks a paging parameter against its rules and does not page: every call to an operation gets the same answer, and it sends no paging header.
A client loop that stops on an empty page or a missing cursor needs a document example that ends the list.

## Rate limits and backoff

The document declares no rate limit.

To see how a client copes with one, force `429` with `status_code` (or `operation_status.list_orders` for one operation): the mock answers with the
operation's declared `429` response when there is one, else the refusal document, and no `Retry-After` header either way.
A client backs off by waiting `Retry-After` seconds when the answer carries the header, else 1 s, 2 s, 4 s with jitter, and stops after a few tries.

## Scenario settings and how to assert them

Set them per run with `PUT http://127.0.0.1:9100/_mock/v1/scopes/demo-run/settings` and a JSON object; the request is all-or-nothing.
`POST http://127.0.0.1:9100/_mock/v1/scopes/demo-run/reset` returns every setting to its default.

| setting | type, default | range | effect |
|---|---|---|---|
| `status_code` | integer, 0 | 0 to 599 | Answer every call that reaches an operation with this HTTP status; 0 turns it off. Values from 1 to 199 are not final statuses and act as 0. |
| `delay_ms` | integer, 0 | 0 to 60000 | Wait this many milliseconds before answering any call; 0 turns it off. |
| `fail_rate` | number, 0 | 0 to 1 | The share of calls, from 0 to 1, answered 503 and recorded as fault.injected; 0 turns it off. |
| `operation_status.list_orders` | integer, 0 | 0 to 599 | Answer GET /orders (operationId listOrders) with this HTTP status; 0 turns it off. It wins over status_code. |
| `operation_example.list_orders` | string, reset |  | Answer GET /orders (operationId listOrders) with the named example set here instead of the first; reset answers as the document does. Examples: first-page, no-orders. |
| `operation_status.create_order` | integer, 0 | 0 to 599 | Answer POST /orders (operationId createOrder) with this HTTP status; 0 turns it off. It wins over status_code. |
| `operation_status.get_order` | integer, 0 | 0 to 599 | Answer GET /orders/{orderId} (operationId getOrder) with this HTTP status; 0 turns it off. It wins over status_code. |

A call whose answer a setting changed has `outcome: fault` and `fault: <setting name>` on its `response.sent` event, and one `fault.injected` event.
Read the events with `GET http://127.0.0.1:9100/_mock/v1/events?run_id=demo-run`: a live server-sent stream, one `mocks.event/v1` object per `data:` line, so connect before the call.

Force `503` on `listOrders`, see it, and undo it:

<!-- example force-a-status -->
```
curl -s -X PUT http://127.0.0.1:9100/_mock/v1/scopes/demo-run/settings -H 'Content-Type: application/json' -d '{"operation_status.list_orders":503}' > /dev/null
curl -s -o /dev/null -w '%{http_code}\n' http://127.0.0.1:18080/orders
curl -s -X POST http://127.0.0.1:9100/_mock/v1/scopes/demo-run/reset
```

```output
503
```

Assert it from the event stream. This block exits 0 only if the `fault.injected` event arrives within five seconds (`grep -m1` stops at the first match, and `wait $!` returns the status of that `grep`, 1 when no event matched):

<!-- example assert-the-fault-event -->
```
curl -s -N -m 5 'http://127.0.0.1:9100/_mock/v1/events?run_id=demo-run' | grep -m1 '"kind":"fault.injected"' > /dev/null &
sleep 1
curl -s -X PUT http://127.0.0.1:9100/_mock/v1/scopes/demo-run/settings -H 'Content-Type: application/json' -d '{"operation_status.list_orders":503}' > /dev/null
curl -s http://127.0.0.1:18080/orders -o /dev/null
curl -s -X POST http://127.0.0.1:9100/_mock/v1/scopes/demo-run/reset
wait $!
```

## Check the mock

With the mock serving on `127.0.0.1:9100`; it exits 0 when every check passes:

<!-- example conformance -->
```
go -C conformance run ./cmd/mocks-conformance --control http://127.0.0.1:9100
```

<!-- hand:begin pitfalls -->
## Pitfalls

- **Nothing is stored.** `createOrder` answers the same generated order whatever it was sent, and `listOrders` answers the
  document's example: a `GET` after a `POST` does not show what was posted. Assert on the request the mock recorded
  (`request.received`), not on a later read.
- **`limit` is checked, not honoured.** `listOrders` refuses `limit=0` or `limit=101` and otherwise answers the same list.
- **A forced status beats a bad request.** With `status_code` or `operation_status.*` set, a request that also breaks the
  document gets the forced status, not `400`.
- **Do not assert on generated values.** `getOrder` answers a value generated from the schema (`"sku":"string"`); it is
  stable, but it is not data. Use the document's `examples` where a test needs a particular value.
<!-- hand:end pitfalls -->
