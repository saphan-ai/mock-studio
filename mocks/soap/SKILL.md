---
name: soap-mock
description: Test a SOAP client against a free SOAP 1.1 and 1.2 mock driven by a WSDL 1.1 document instead of a real service. Use when code, a connector or an agent must call SOAP operations, check SOAPAction or Body routing, or see how a client copes with a declared SOAP fault such as an insufficient balance, or with a slow answer.
license: Apache-2.0
compatibility: Go 1.26 or newer to build and run (standard library only); curl for the examples. Loopback networking must be permitted on the host.
metadata:
  saphan.origin: mock-studio
  saphan.mock: soap-mock
  saphan.contract: mocks.adapter/v1
---

# SOAP mock

A SOAP service that serves a bundled neutral example WSDL (`examples/charge.wsdl`): a `Charge` and a
`QueryCharge` operation, SOAP 1.1 and SOAP 1.2 bindings, and an `InsufficientBalance` fault declared on
`Charge`. It keeps no data; every answer is the example message in the WSDL. All names are fictional.

## Use when

- A SOAP client or connector needs a server that answers by its WSDL.
- You must prove a client sends the right Body element or `SOAPAction`, in SOAP 1.1 and in SOAP 1.2.
- You want a scripted failure: the declared insufficient-balance fault, or a delay.

## Do not use when

- You need to serve your own WSDL from the command line: the command line serves the bundled one only
  (the Go `Config.WSDL` field takes another document).
- You need WS-Security, MTOM attachments, rpc-style or encoded bindings, or schema validation of requests:
  none is implemented. Only document/literal operations whose messages have one element part are served.
- You need real authentication or a real balance: any request is answered the same way.

## Start it

From `mocks/soap` in the mock-studio repository (loopback addresses only):

<!-- example serve from=skill -->
```
go run ./cmd/soap-mock serve --control 127.0.0.1:9100
```

Open one run on a port you choose. The run is the listener: every call to that port belongs to that run.

<!-- example open-a-scope ports=18080 -->
```
curl -sf -X POST http://127.0.0.1:9100/_mock/v1/scopes -H 'Content-Type: application/json' -d '{"run_id":"acme-example-run-1","listener":{"protocol":"http","host":"127.0.0.1","port":18080}}'
```

Close it when done: `curl -s -X DELETE http://127.0.0.1:9100/_mock/v1/scopes/acme-example-run-1`.

## Call it

`GET http://127.0.0.1:18080/?wsdl` returns the WSDL, its service addresses pointed at this listener. A SOAP
call is a `POST` to any path (the WSDL names `/soap`).

<!-- example call-charge ports=18080 -->
```
curl -sf http://127.0.0.1:18080/soap -H 'Content-Type: text/xml; charset=utf-8' -H 'SOAPAction: "urn:example:charge:v1/Charge"' -d '<soapenv:Envelope xmlns:soapenv="http://schemas.xmlsoap.org/soap/envelope/"><soapenv:Body><c:ChargeRequest xmlns:c="urn:example:charge:v1"><c:accountRef>acct-example-1</c:accountRef><c:amount>4.50</c:amount><c:currency>EUR</c:currency></c:ChargeRequest></soapenv:Body></soapenv:Envelope>'
```

- The SOAP version is the one the envelope's namespace names, and the answer uses the same version:
  `text/xml` for 1.1, `application/soap+xml` for 1.2.
- The operation is the one whose input element is the first child of the Body. When none matches, the
  `SOAPAction` header (or the `action` parameter of a SOAP 1.2 `Content-Type`) names it.
- A call no operation matches, or an envelope that is not well-formed, is answered with a `Client` (1.2:
  `Sender`) fault and HTTP 500. An envelope in an unknown namespace gets a `VersionMismatch` fault.
- If the WSDL has no binding for the version used, the call is refused with a fault saying so.

## Script a failure

Settings are set per run through the control surface; the next SOAP call obeys them.

<!-- example script-a-failure ports=18080 -->
```
curl -sf -X PUT http://127.0.0.1:9100/_mock/v1/scopes/acme-example-run-1/settings -H 'Content-Type: application/json' -d '{"insufficient_balance":true}' > /dev/null
curl -s -o "${TMPDIR:-/tmp}/soap-fault.xml" -w '%{http_code}\n' http://127.0.0.1:18080/soap -H 'Content-Type: text/xml; charset=utf-8' -H 'SOAPAction: "urn:example:charge:v1/Charge"' -d '<soapenv:Envelope xmlns:soapenv="http://schemas.xmlsoap.org/soap/envelope/"><soapenv:Body><c:ChargeRequest xmlns:c="urn:example:charge:v1"><c:accountRef>acct-example-1</c:accountRef><c:amount>4.50</c:amount><c:currency>EUR</c:currency></c:ChargeRequest></soapenv:Body></soapenv:Envelope>'
grep -q InsufficientBalance "${TMPDIR:-/tmp}/soap-fault.xml"
curl -sf -X POST http://127.0.0.1:9100/_mock/v1/scopes/acme-example-run-1/reset > /dev/null
```

```output
500
```

The call is answered with HTTP 500 and the declared fault (the block fails if the fault is not in the answer).

| setting | meaning | off |
|---|---|---|
| `insufficient_balance` | every operation that declares an `InsufficientBalance` fault answers it: HTTP 500; SOAP 1.1 `faultcode`, `faultstring` and `detail`; SOAP 1.2 `Code` (with a `Subcode` naming the fault), `Reason` and `Detail`. An operation that declares no such fault, here `QueryCharge`, is answered normally | `false` |
| `latency_ms` | every call waits this long first (up to 10000) | `0` |

The fault's code, reason and detail come from the `ex:fault` element of the WSDL (the mock's own extension, in
namespace `urn:mock-studio:wsdl-example:v1`, next to the `ex:example` elements that hold each success answer).
Reset the run to defaults with `curl -s -X POST http://127.0.0.1:9100/_mock/v1/scopes/acme-example-run-1/reset`.
Each injected failure emits a `fault.injected` event.

## See what happened

The event stream never ends by itself, so the plain command is not run by the skill check:

```
curl -s -N 'http://127.0.0.1:9100/_mock/v1/events?run_id=acme-example-run-1'
```

To look for one call and stop, bound the stream with `-m` and let `grep -m1` end it at the first line it wants. The
block ends with the status of that `grep`, so a call that never arrives fails it:

<!-- example see-the-call ports=18080 -->
```
curl -s -N -m 5 'http://127.0.0.1:9100/_mock/v1/events?run_id=acme-example-run-1' | grep -m1 '"kind":"request.received"' > /dev/null &
sleep 1
curl -sf 'http://127.0.0.1:18080/?wsdl' > /dev/null
wait $!
```

Close the run when done:

<!-- example close-the-run -->
```
curl -sf -X DELETE http://127.0.0.1:9100/_mock/v1/scopes/acme-example-run-1
```

One `mocks.event/v1` JSON object per `data:` line: `request.received`, `response.sent`, `fault.injected`,
`scenario.set`, `scope.*`. Payloads carry only the declared safe fields: `method`, `path`, `soap_version`,
`operation`, `parameters`. `parameters` holds the leaf elements of the Body, and the value of an element whose
name is a credential name (password, token, key, secret, pin, signature and the like) is `[redacted]`. The
SOAP Header and every HTTP header are never read into an event or the log. Other element values are
exported as sent (cut at 256 characters), so send fictional values.

## Prove the mock still conforms

From the repository root:

```
go -C conformance run ./cmd/mocks-conformance --manifest ../mocks/soap/mocks.manifest.json
```

It must end with `fail=0`. Run it while the mock serves on `127.0.0.1:9100`. The manifest's probe is a
`Charge` call that carries no `Content-Type` and no `SOAPAction`; the mock answers it by its Body element.

## Limits

- The setting `insufficient_balance` names one fault, `InsufficientBalance`; a WSDL that names its fault
  differently needs that name changed in `scope.go`.
- Answers are the WSDL's example messages; the request is not checked against the schema.
- Settings cannot be set from SOAP calls; only the control surface changes them.
