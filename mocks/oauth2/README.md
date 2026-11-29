# oauth2-mock

A free OAuth 2.0 token-endpoint mock (RFC 6749 client credentials) for testing sign-in without a real identity
provider. It speaks `mocks.adapter/v1`; standard library only; Apache-2.0.

- A token endpoint that issues ES256 JWT access tokens, signed with a key made in memory when the mock starts, and a
  JWKS endpoint that publishes the public half. No key, secret or token is stored in this repository or written to disk.
- A wrong or unknown client gets `invalid_client`, the same answer for both: `401` with a `WWW-Authenticate: Basic` header when the client authenticated with the `Authorization` header, `400` when it sent its secret in the form body (RFC 6749 section 5.2).
- Header enrichment: with the `header_enrichment` setting on, an `X-Enriched-Subject` header on the token request
  becomes the token's `sub`. The client must still prove its secret.
- Test clients are named in the `clients` setting. Their secrets are made fresh for each run and handed out only by the
  control surface.
- Scenario settings per run: `header_enrichment`, `clients`, `error_status`, `latency_ms`. Secrets and tokens never
  reach a log or an event.

From this directory: `go run ./cmd/oauth2-mock serve --control 127.0.0.1:9100` and `go test -count=1 ./...`.

How to drive it: [SKILL.md](SKILL.md). Conformance, from the repository root:
`go -C conformance run ./cmd/mocks-conformance --manifest ../mocks/oauth2/mocks.manifest.json` (the suite runs inside
`conformance/`, so the path starts with `../`). The test suite runs it too and requires `fail=0`.
