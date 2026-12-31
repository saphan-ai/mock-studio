---
name: oauth2-mock
description: Test sign-in code against a free OAuth 2.0 token-endpoint mock (RFC 6749 client credentials) instead of a real identity provider. Use when code or an agent must get a signed access token, verify it against a published key set, see how a client copes with a wrong client secret (401 or 400 invalid_client), or test a login where a network adds a subject header to the token request.
license: Apache-2.0
compatibility: Go 1.26 or newer to build and run (standard library only); curl for the examples. Loopback networking must be permitted on the host.
metadata:
  saphan.origin: mock-studio
  saphan.mock: oauth2-mock
  saphan.contract: mocks.adapter/v1
---

# OAuth 2.0 mock

A token endpoint that keeps everything in memory, one isolated set of clients per run. The signing key is made when
the mock starts and is never written anywhere; a restart makes a new key. Client secrets are made for each run and
are shown only by the control surface. All names below are fictional.

## Use when

- A client needs an access token and a key set to check it with.
- You must prove a client handles `invalid_client` (`401` with `WWW-Authenticate` after HTTP Basic, `400` after form fields) and sends its secret the right way (form fields or HTTP Basic).
- You are testing a login where a network adds a header carrying the subscriber, and the token must carry that subject.

## Do not use when

- You need the authorization code flow, refresh tokens, introspection or revocation: they are not implemented.
- You need real security. The mock serves loopback only, and its secrets live as long as the run.

## Start it

From `mocks/oauth2` in the mock-studio repository (loopback addresses only):

<!-- example serve from=skill -->
```
go run ./cmd/oauth2-mock serve --control 127.0.0.1:9100
```

Open one run on a port you choose. The run is the listener. The answer lists the run's clients and their secrets:

<!-- example open-a-scope ports=18081 -->
```
curl -sf -X POST http://127.0.0.1:9100/_mock/v1/scopes -H 'Content-Type: application/json' -d '{"run_id":"acme-example-run-1","listener":{"protocol":"http","host":"127.0.0.1","port":18081}}'
```

The same list is available later with `curl -s http://127.0.0.1:9100/_mock/v1/scopes/acme-example-run-1/clients`.

## Call it

The client's id and the secret come from the control surface. Each command block of this skill is a new shell, so
this one reads them itself (the default client is `test-client`) and puts them in `CLIENT_ID` and `CLIENT_SECRET`:

<!-- example get-a-token ports=18081 -->
```
CLIENT_ID=test-client
CLIENT_SECRET=$(curl -sf http://127.0.0.1:9100/_mock/v1/scopes/acme-example-run-1/clients | sed -n 's/.*"client_secret": *"\([^"]*\)".*/\1/p')
curl -sf -X POST http://127.0.0.1:18081/token -d grant_type=client_credentials -d client_id="$CLIENT_ID" -d client_secret="$CLIENT_SECRET"
```

The key set and the server metadata need no client:

<!-- example read-the-keys ports=18081 -->
```
curl -sf http://127.0.0.1:18081/.well-known/jwks.json
curl -sf http://127.0.0.1:18081/.well-known/oauth-authorization-server
```

- The token is an ES256 JWT with `iss` (the run's base URL), `sub`, `aud`, `client_id`, `iat`, `exp`, `jti` and, if you
  sent one, `scope`. It lasts one hour. Verify it with the key in the JWKS whose `kid` the token header names.
- The client may authenticate with form fields or with HTTP Basic (not both: that is `invalid_request`).
- A wrong secret and an unknown client both get `{"error":"invalid_client"}`, so the answer does not say which. The status follows RFC 6749 section 5.2: `401` with `WWW-Authenticate: Basic realm="oauth2-mock"` when the request carried an `Authorization` header (any scheme), `400` when the secret came in the form body.
- Other errors follow RFC 6749 section 5.2: `invalid_request` (not a form, repeated parameter, no `grant_type`),
  `unsupported_grant_type`, `invalid_scope`. Every token response says `Cache-Control: no-store`.

A wrong secret, once in the form body and once in HTTP Basic, prints the status each gets (the first is `400`, the second `401`):

<!-- example wrong-secret ports=18081 -->
```
curl -s -o /dev/null -w '%{http_code}\n' -X POST http://127.0.0.1:18081/token -d grant_type=client_credentials -d client_id=test-client -d client_secret=wrong-secret-example
curl -s -o /dev/null -w '%{http_code}\n' -X POST http://127.0.0.1:18081/token -u test-client:wrong-secret-example -d grant_type=client_credentials
```

```output
400
401
```

## Header enrichment

Turn it on for the run, then send the header with a token request from a client that authenticates:

<!-- example header-enrichment ports=18081 -->
```
CLIENT_ID=test-client
CLIENT_SECRET=$(curl -sf http://127.0.0.1:9100/_mock/v1/scopes/acme-example-run-1/clients | sed -n 's/.*"client_secret": *"\([^"]*\)".*/\1/p')
curl -sf -X PUT http://127.0.0.1:9100/_mock/v1/scopes/acme-example-run-1/settings -H 'Content-Type: application/json' -d '{"header_enrichment":true}'
curl -sf -X POST http://127.0.0.1:18081/token -H 'X-Enriched-Subject: subscriber-example-1' -d grant_type=client_credentials -d client_id="$CLIENT_ID" -d client_secret="$CLIENT_SECRET"
```

The token's `sub` is then `subscriber-example-1` and it carries `"header_enriched": true`. Without the header, or with the
setting off, `sub` is the client id. The value must be 1 to 128 printable ASCII characters with no space; anything else is
`400 invalid_request`. The header never replaces the secret.

## Script a failure

| setting | meaning | default |
|---|---|---|
| `header_enrichment` | take `sub` from the `X-Enriched-Subject` header | `false` |
| `clients` | comma-separated client names (1 to 8); setting it makes new secrets | `test-client` |
| `error_status` | every call answers this HTTP status (100 to 599) | `0` (off) |
| `latency_ms` | every call waits this long first (up to 10000) | `0` (off) |

Set them with `PUT /_mock/v1/scopes/{run_id}/settings`; reset with `POST /_mock/v1/scopes/{run_id}/reset` (which also
makes new secrets). Each injected failure emits a `fault.injected` event. A run that answers `503` to every call, then
goes back to its defaults (the status of the token call is printed):

<!-- example fail-every-call ports=18081 -->
```
curl -sf -X PUT http://127.0.0.1:9100/_mock/v1/scopes/acme-example-run-1/settings -H 'Content-Type: application/json' -d '{"error_status":503}' > /dev/null
curl -s -o /dev/null -w '%{http_code}\n' -X POST http://127.0.0.1:18081/token -d grant_type=client_credentials -d client_id=test-client -d client_secret=any-secret-example
curl -sf -X POST http://127.0.0.1:9100/_mock/v1/scopes/acme-example-run-1/reset > /dev/null
```

```output
503
```

## See what happened

The event stream never ends by itself, so the plain command is not run by the skill check:

```
curl -s -N 'http://127.0.0.1:9100/_mock/v1/events?run_id=acme-example-run-1'
```

To look for one call and stop, bound the stream with `-m` and let `grep -m1` end it at the first line it wants. The
block ends with the status of that `grep`, so a call that never arrives fails it:

<!-- example see-the-call ports=18081 -->
```
curl -s -N -m 5 'http://127.0.0.1:9100/_mock/v1/events?run_id=acme-example-run-1' | grep -m1 '"path":"/.well-known/jwks.json"' > /dev/null &
sleep 1
curl -sf http://127.0.0.1:18081/.well-known/jwks.json > /dev/null
wait $!
```

One `mocks.event/v1` JSON object per `data:` line. Payloads carry only the declared safe fields: `method`, `path`,
`grant_type`, `client_id`, `scope`. No secret, token or header is exported, and the log never holds one.

## Close the run

<!-- example close-the-run -->
```
curl -sf -X DELETE http://127.0.0.1:9100/_mock/v1/scopes/acme-example-run-1
```

## Prove the mock still conforms

From the repository root:

```
go -C conformance run ./cmd/mocks-conformance --manifest ../mocks/oauth2/mocks.manifest.json
```

It must end with `fail=0`. Run it while the mock serves on `127.0.0.1:9100`.

## Limits

- Only the client credentials grant. The enriched login is that grant with the header, not a second grant.
- The key is ES256 only, and one key serves every run of a process.
- Data lives in memory and ends with the run or the process.
